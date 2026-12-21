package cli

// The project dependency graph queries shared by "run --downstream" and the
// scoped tree views. Both directions are pure manifest inspection: no types
// load, so they work in a repo with nothing installed and never touch trust
// or custody.

import (
	"fmt"
	"sort"

	"github.com/cliwright/smith/internal/discovery"
)

// reverseDependents inverts the manifest depends_on graph: dependency ref ->
// refs of projects that directly depend on it. Repo attachments are not
// projects: they are never closure seeds or members on the downstream side
// (run --downstream picks them up through the ordinary targetrun closure
// instead, exactly as a normal run does).
func reverseDependents(projects []discovery.Project) map[string][]string {
	dependents := map[string][]string{}
	for _, p := range projects {
		seen := map[string]bool{}
		for _, dep := range p.Manifest.DependsOn {
			if dep.Repo != "" {
				continue
			}
			if !seen[dep.Project] {
				seen[dep.Project] = true
				dependents[dep.Project] = append(dependents[dep.Project], p.Ref())
			}
		}
	}
	return dependents
}

// downstreamClosure returns the seeds plus every project that transitively
// depends on any of them, ordered dependency-first: the seeds first
// (sorted), then each dependent after everything in the closure it
// (transitively) depends on.
func downstreamClosure(projects []discovery.Project, seeds []discovery.Project) ([]discovery.Project, error) {
	dependents := reverseDependents(projects)
	members := map[string]bool{}
	var queue []string
	for _, seed := range seeds {
		members[seed.Ref()] = true
		queue = append(queue, seed.Ref())
	}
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
	return topoOrder(projects, members)
}

// upstreamClosure returns the seed plus everything it transitively depends
// on — including repo attachments, which the project set must therefore
// carry (pass repoContext.allProjects) — ordered dependency-first: the
// leaf dependencies first, the seed last.
func upstreamClosure(projects []discovery.Project, seed discovery.Project) ([]discovery.Project, error) {
	byRef := make(map[string]discovery.Project, len(projects))
	for _, p := range projects {
		byRef[p.Ref()] = p
	}
	members := map[string]bool{seed.Ref(): true}
	queue := []string{seed.Ref()}
	for len(queue) > 0 {
		ref := queue[0]
		queue = queue[1:]
		for _, dep := range byRef[ref].Manifest.DependsOn {
			name := dep.Name()
			if _, ok := byRef[name]; !ok {
				continue // unresolved refs are discovery's error, reported earlier
			}
			if !members[name] {
				members[name] = true
				queue = append(queue, name)
			}
		}
	}
	return topoOrder(projects, members)
}

// topoOrder sorts the subgraph induced by members dependency-first with
// Kahn's algorithm, edges dependency -> dependent, keeping the ready queue
// sorted for a deterministic order. The repo's graph is acyclic (discovery
// rejects cycles before any command runs), so the pass cannot stall; a
// stall is an internal error, not user input. On the downstream side the
// seeds are exactly the zero-indegree nodes (every other member
// transitively depends on one), so they come first; on the upstream side
// the leaf dependencies come first and the seed last.
func topoOrder(projects []discovery.Project, members map[string]bool) ([]discovery.Project, error) {
	byRef := make(map[string]discovery.Project, len(projects))
	for _, p := range projects {
		byRef[p.Ref()] = p
	}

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
		return nil, fmt.Errorf("internal: closure stalled: only %d of %d projects ordered (dependency cycle slipped past discovery?)", len(out), len(members))
	}
	return out, nil
}
