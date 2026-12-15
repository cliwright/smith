package cli

import (
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/targetrun"
)

// newImpactCmd answers "I changed this project — what cares?": the seed's
// transitive dependents (print form) or a target run over the whole
// downstream line (run form).
//
//	smith impact libs/auth         print the downstream closure, seed first
//	smith impact libs/auth test    run test over the closure
func newImpactCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "impact <ns>/<name> [target]",
		Short: "Print or run over a project's downstream dependency closure",
		Long: `Impact answers the reverse-dependency question: "I changed this
project — what cares?"

With only a project reference, prints the seed plus everything that
transitively depends on it, one ref per line, dependency-first. It loads
no types, so it works even in a repo with nothing installed.

With a target, runs that target over the closure as one ordinary plan:
closure members whose types declare the target become roots (seed first),
the rest are skipped and reported. Everything a normal run gives you
applies unchanged: the trust gate, the environment, fail-fast.`,
		Args:         cobra.RangeArgs(1, 2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImpactDispatch(cmd, args)
		},
	}
}

func runImpactDispatch(cmd *cobra.Command, args []string) error {
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	seed, ok := projectByRef(rc.projects, args[0])
	if !ok {
		return fmt.Errorf("unknown project %q (see \"smith list --projects\")", args[0])
	}
	if len(args) == 1 {
		return rc.printImpact(cmd, seed)
	}
	return rc.runImpact(cmd, seed, args[1])
}

// impactClosure returns the seed plus its transitive dependents, ordered
// dependency-first: the seed, then each dependent after everything in the
// closure it (transitively) depends on. Reverse edges are the manifest
// depends_on graph inverted at load — no new declarations. The repo's
// graph is acyclic (discovery rejects cycles before any command runs), so
// the topological pass cannot stall; a stall is an internal error, not
// user input.
func impactClosure(projects []discovery.Project, seed discovery.Project) ([]discovery.Project, error) {
	byRef := make(map[string]discovery.Project, len(projects))
	dependents := map[string][]string{} // dependency ref -> refs that directly depend on it
	for _, p := range projects {
		byRef[p.Ref()] = p
		seen := map[string]bool{}
		for _, dep := range p.Manifest.DependsOn {
			// Repo attachments are not projects: they are never impact
			// seeds or members (runImpact picks them up through the
			// ordinary targetrun closure instead).
			if dep.Repo != "" {
				continue
			}
			if !seen[dep.Project] {
				seen[dep.Project] = true
				dependents[dep.Project] = append(dependents[dep.Project], p.Ref())
			}
		}
	}

	// members: the seed plus every project reachable from it up the
	// reverse edges.
	members := map[string]bool{seed.Ref(): true}
	queue := []string{seed.Ref()}
	for len(queue) > 0 {
		ref := queue[0]
		queue = queue[1:]
		for _, dependent := range dependents[ref] {
			if !members[dependent] {
				members[dependent] = true
				queue = append(queue, dependent)
			}
		}
	}

	// Kahn's algorithm over the subgraph induced by the members, edge
	// dependency -> dependent: the seed is the unique zero-indegree node
	// (every other member transitively depends on it), so it comes first.
	// The queue is kept sorted for a deterministic order.
	indegree := map[string]int{}
	edges := map[string][]string{}
	for ref := range members {
		indegree[ref] = 0
	}
	for ref := range members {
		seen := map[string]bool{}
		for _, dep := range byRef[ref].Manifest.DependsOn {
			if members[dep.Project] && !seen[dep.Project] {
				seen[dep.Project] = true
				indegree[ref]++
				edges[dep.Project] = append(edges[dep.Project], ref)
			}
		}
	}
	var ready []string
	for ref, n := range indegree {
		if n == 0 {
			ready = append(ready, ref)
		}
	}
	sort.Strings(ready)
	var out []discovery.Project
	for len(ready) > 0 {
		ref := ready[0]
		ready = ready[1:]
		out = append(out, byRef[ref])
		var freed []string
		for _, dependent := range edges[ref] {
			indegree[dependent]--
			if indegree[dependent] == 0 {
				freed = append(freed, dependent)
			}
		}
		if len(freed) > 0 {
			ready = append(ready, freed...)
			sort.Strings(ready)
		}
	}
	if len(out) != len(members) {
		return nil, fmt.Errorf("internal: impact closure stalled: only %d of %d projects ordered (dependency cycle slipped past discovery?)", len(out), len(members))
	}
	return out, nil
}

// printImpact lists the seed's downstream closure, one project ref per
// line, seed first. Inspection never blocks on trust or custody: no types
// are loaded.
func (rc *repoContext) printImpact(cmd *cobra.Command, seed discovery.Project) error {
	closure, err := impactClosure(rc.projects, seed)
	if err != nil {
		return err
	}
	out := stdout(cmd)
	for _, p := range closure {
		fmt.Fprintln(out, p.Ref())
	}
	return nil
}

// runImpact runs target over the seed's downstream closure as one ordinary
// plan: closure members whose composed types declare the target become
// roots (in closure order, so the seed runs first — Build's closure adds
// any cross-project prerequisites), the rest are skipped and reported in
// the run summary. The plan funnels through executePlan like any other
// run, so the trust gate, dotenv preflight, and fail-fast all apply
// unchanged.
func (rc *repoContext) runImpact(cmd *cobra.Command, seed discovery.Project, target string) error {
	warnParallel(cmd)
	closure, err := impactClosure(rc.projects, seed)
	if err != nil {
		return err
	}

	var roots []targetrun.Node
	skipped := 0
	for _, p := range closure {
		rt, err := rc.typeFor(p)
		if err != nil {
			return err
		}
		if _, ok := rt.ByTarget[target]; ok {
			roots = append(roots, targetrun.Node{Project: p.Ref(), Target: target})
		} else {
			skipped++
		}
	}

	if len(roots) == 0 {
		return fmt.Errorf("no project downstream of %q declares target %q", seed.Ref(), target)
	}
	plan, err := targetrun.Build(rc.allProjects(), rc.typeFor, roots, rc.repoRoot, rc.cliArgs)
	if err != nil {
		return err
	}
	var extras []string
	if skipped > 0 {
		extras = append(extras, fmt.Sprintf("skipped %d (type has no '%s' target) downstream of %q",
			skipped, target, seed.Ref()))
	}
	return rc.executePlan(cmd, plan, extras...)
}
