package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/targetrun"
	"github.com/cliwright/smith/internal/workflow"
)

// workflowsDirName is the reserved directory holding workflow files:
// arbitrary-named *.yml directly inside it declare workflows.
const workflowsDirName = "workflows"

// newRunCmd is the single door for running targets. The grammar is closed:
// two reserved words in the first position (repo, workflow — both synthetic
// namespaces), everything else resolved by word count:
//
//	smith run <target>                  run the target repo-wide
//	smith run <ns> <target>             run the target across the namespace
//	smith run <ns> <project> <target>   run one project's target
//	smith run repo <alias> <target>     run a repo attachment
//	smith run workflow <name> <target>  run a workflow target
//	smith run workflow <name> graph [target]   preview, run nothing
//
// Everything after the first standalone "--" is captured verbatim and
// broadcast to every step as SMITH_CLI_ARGS (shell-quoted join).
func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run <target> | <ns> <target> | <ns> <project> <target> | repo <alias> <target> | workflow <name> <target>",
		Short: "Run targets: repo-wide, namespace-wide, one project, an attachment, or a workflow",
		Long: `Run targets. Word count after "run" selects the scope:

  smith run test                   every project in the repo
  smith run libs test              every project in the libs namespace
  smith run libs auth test         one project

Two reserved first words address the synthetic namespaces: "repo" runs a
repo attachment (smith run repo schemas sync), "workflow" runs a named
workflow from workflows/*.yml (smith run workflow release ship). Project
references are always namespaced — <namespace>/<name> — in manifests,
workflows, and output.

--downstream flips the fan-out direction: a run normally pulls in what the
addressed scope NEEDS (its manifest prerequisites); with --downstream the
root set expands to what NEEDS the scope — the scope plus everything that
transitively depends on it (preview the set with "smith tree <ns> <project>
--downstream"). At namespace scope that spills into other namespaces; at
repo scope there is nothing outside, and it is an error.

Everything after a standalone "--" is passed to steps as $SMITH_CLI_ARGS.`,
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRun(cmd, args)
		},
	}
	cmd.Flags().Bool("downstream", false,
		"run the target on what depends on the addressed scope, not just what it depends on (project and namespace scopes only)")
	return cmd
}

func runRun(cmd *cobra.Command, args []string) error {
	grammar, passthrough := splitPassthrough(cmd, args)
	args = grammar
	if len(args) == 0 {
		return cmd.Help()
	}
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	rc.cliArgs = joinPassthrough(passthrough)
	downstream, err := cmd.Flags().GetBool("downstream")
	if err != nil {
		return err
	}

	switch args[0] {
	case "repo":
		if downstream {
			return fmt.Errorf("--downstream is not supported for repo attachments: attachments have no downstream projects")
		}
		return rc.runRepo(cmd, args[1:])
	case "workflow":
		if downstream {
			return fmt.Errorf("--downstream is not supported for workflows: a workflow is an explicit step list, not a graph scope")
		}
		return rc.runWorkflowDispatch(cmd, args[1:])
	}

	switch len(args) {
	case 1:
		if downstream {
			return fmt.Errorf("--downstream at repo scope: downstream of the whole repository is the whole repository — run without it")
		}
		// A namespace in the bare position is almost certainly a listing
		// attempt — say so, instead of the bare "no such target" error.
		for _, ns := range rc.namespaces() {
			if ns == args[0] {
				return fmt.Errorf("%q is a namespace — list it with \"smith list %s\", or run a target across it: \"smith run %s <target>\"",
					args[0], args[0], args[0])
			}
		}
		return rc.runTarget(cmd, args[0], rc.projects, "this repository")
	case 2:
		nsProjects, err := rc.requireNamespace(args[0])
		if err != nil {
			return err
		}
		if downstream {
			return rc.runDownstream(cmd, nsProjects, args[1], fmt.Sprintf("namespace %q", args[0]))
		}
		return rc.runTarget(cmd, args[1], nsProjects, fmt.Sprintf("namespace %q", args[0]))
	case 3:
		nsProjects, err := rc.requireNamespace(args[0])
		if err != nil {
			return err
		}
		p, ok := projectByName(nsProjects, args[1])
		if !ok {
			return unknownProjectError(args[0], args[1], nsProjects)
		}
		if downstream {
			return rc.runDownstream(cmd, []discovery.Project{p}, args[2], strconv.Quote(p.Ref()))
		}
		return rc.runSingle(cmd, p, args[2])
	default:
		return fmt.Errorf("too many arguments: %s (grammar: smith run <target> | <ns> <target> | <ns> <project> <target>)", strings.Join(args, " "))
	}
}

// runDownstream runs target over the downstream closure of seeds as one
// ordinary plan: closure members whose composed types declare the target
// become roots (in closure order, so the seeds run first — Build's closure
// adds any cross-project prerequisites), the rest are skipped and reported
// in the run summary. The plan funnels through executePlan like any other
// run, so the trust gate, dotenv preflight, and fail-fast all apply
// unchanged.
func (rc *repoContext) runDownstream(cmd *cobra.Command, seeds []discovery.Project, target, scope string) error {
	warnParallel(cmd)
	closure, err := downstreamClosure(rc.projects, seeds)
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
		return fmt.Errorf("no project downstream of %s declares target %q", scope, target)
	}
	plan, err := targetrun.Build(rc.allProjects(), rc.typeFor, roots, rc.repoRoot, rc.cliArgs)
	if err != nil {
		return err
	}
	var extras []string
	if skipped > 0 {
		extras = append(extras, fmt.Sprintf("skipped %d (type has no '%s' target) downstream of %s",
			skipped, target, scope))
	}
	return rc.executePlan(cmd, plan, extras...)
}

// requireNamespace resolves a declared namespace to its projects.
func (rc *repoContext) requireNamespace(ns string) ([]discovery.Project, error) {
	for _, known := range rc.namespaces() {
		if known == ns {
			return rc.projectsIn(ns), nil
		}
	}
	return nil, fmt.Errorf("unknown namespace %q (namespaces: %s)",
		ns, strings.Join(rc.namespaces(), ", "))
}

func projectByName(projects []discovery.Project, name string) (discovery.Project, bool) {
	for _, p := range projects {
		if p.Manifest.Name == name {
			return p, true
		}
	}
	return discovery.Project{}, false
}

func unknownProjectError(ns, name string, nsProjects []discovery.Project) error {
	if len(nsProjects) == 0 {
		return fmt.Errorf("unknown project %q in namespace %q (no projects in this namespace)", name, ns)
	}
	var names []string
	for _, p := range nsProjects {
		names = append(names, p.Manifest.Name)
	}
	return fmt.Errorf("unknown project %q in namespace %q (projects: %s)",
		name, ns, strings.Join(names, ", "))
}

// runRepo handles "smith run repo <alias> <target>" — the reserved synthetic
// namespace of repo attachments.
func (rc *repoContext) runRepo(cmd *cobra.Command, rest []string) error {
	if len(rest) != 2 {
		return fmt.Errorf("grammar: smith run repo <alias> <target> — list attachments with \"smith list repo\" (repo targets: %s)",
			strings.Join(projectRefs(rc.attachments()), ", "))
	}
	att, ok := projectByRef(rc.attachments(), "repo/"+rest[0])
	if !ok {
		if len(rc.attachments()) == 0 {
			return fmt.Errorf("unknown repo target %q (no repo targets defined; add a repo_targets entry to %s)",
				rest[0], cacheDirName+"/"+repoYMLName)
		}
		return fmt.Errorf("unknown repo target %q (repo targets: %s)",
			rest[0], strings.Join(projectRefs(rc.attachments()), ", "))
	}
	return rc.runSingle(cmd, att, rest[1])
}

// runSingle runs one (project, target) pair. An unknown target is a hard
// error listing what the project's types actually declare.
func (rc *repoContext) runSingle(cmd *cobra.Command, p discovery.Project, target string) error {
	rt, err := rc.typeFor(p)
	if err != nil {
		return err
	}
	if _, ok := rt.ByTarget[target]; !ok {
		return fmt.Errorf("project %q (%s) has no target %q (targets: %s)",
			p.Ref(), rt.TypeLabel(), target, strings.Join(sortedKeys(rt.ByTarget), ", "))
	}
	warnParallel(cmd)
	plan, err := targetrun.Build(rc.allProjects(), rc.typeFor, []targetrun.Node{{Project: p.Ref(), Target: target}}, rc.repoRoot, rc.cliArgs)
	if err != nil {
		return err
	}
	return rc.executePlan(cmd, plan)
}

// runTarget runs target across a scope of projects. Projects whose types do
// not declare the target are skipped and reported in the run summary; if
// nothing can run, that is an error.
func (rc *repoContext) runTarget(cmd *cobra.Command, target string, projects []discovery.Project, scope string) error {
	warnParallel(cmd)

	var roots []targetrun.Node
	skipped := 0
	for _, p := range projects {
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
		return fmt.Errorf("no project in %s has a %q target", scope, target)
	}

	plan, err := targetrun.Build(rc.allProjects(), rc.typeFor, roots, rc.repoRoot, rc.cliArgs)
	if err != nil {
		return err
	}
	var extras []string
	if skipped > 0 {
		extras = append(extras, fmt.Sprintf("skipped %d (type has no '%s' target)", skipped, target))
	}
	return rc.executePlan(cmd, plan, extras...)
}

// runWorkflowDispatch handles "smith run workflow ...":
//
//	smith run workflow                        list workflows
//	smith run workflow <name>                 show the workflow's targets
//	smith run workflow <name> graph <target>  print the execution order, run nothing
//	smith run workflow <name> <target>        run the workflow target
func (rc *repoContext) runWorkflowDispatch(cmd *cobra.Command, rest []string) error {
	out := stdout(cmd)

	if len(rest) == 0 {
		if len(rc.workflows) == 0 {
			fmt.Fprintf(out, "no workflows defined; add a *.yml to the repo's %s/ directory\n", workflowsDirName)
			return nil
		}
		entries := make([]annotatedEntry, len(rc.workflows))
		for i, w := range rc.workflows {
			entries[i] = annotatedEntry{name: w.Name, desc: w.Description}
		}
		fmt.Fprintln(out, "Workflows:")
		renderAnnotated(out, entries)
		return nil
	}

	wf, ok := rc.workflowByName(rest[0])
	if !ok {
		if len(rc.workflows) == 0 {
			return fmt.Errorf("unknown workflow %q (no workflows defined; add a *.yml to the repo's %s/ directory)",
				rest[0], workflowsDirName)
		}
		return fmt.Errorf("unknown workflow %q (workflows: %s)",
			rest[0], strings.Join(rc.workflowNames(), ", "))
	}

	if len(rest) == 1 {
		fmt.Fprintf(out, "workflow %s\n", wf.Name)
		if wf.Description != "" {
			fmt.Fprintf(out, "  %s\n", wf.Description)
		}
		for _, target := range wf.TargetNames() {
			fmt.Fprintf(out, "  %s:\n", target)
			for _, step := range wf.Targets[target] {
				fmt.Fprintf(out, "    %s: [%s]\n", step.Project, strings.Join(step.Targets, ", "))
			}
		}
		return nil
	}

	if rest[1] == "graph" {
		if len(rest) != 3 {
			return fmt.Errorf("grammar: smith run workflow %s graph <target>", wf.Name)
		}
		return rc.graphWorkflowTarget(cmd, wf, rest[2])
	}
	if len(rest) != 2 {
		return fmt.Errorf("too many arguments: %s", strings.Join(rest, " "))
	}
	return rc.runWorkflow(cmd, wf, rest[1])
}

func (rc *repoContext) workflowByName(name string) (*workflow.Workflow, bool) {
	for _, w := range rc.workflows {
		if w.Name == name {
			return w, true
		}
	}
	return nil, false
}

func (rc *repoContext) workflowNames() []string {
	names := make([]string, len(rc.workflows))
	for i, w := range rc.workflows {
		names[i] = w.Name
	}
	return names
}

// workflowPlans resolves a workflow target into one plan per step, in
// declared order: the step's (project, target) pairs are the plan's roots,
// so the ordinary closure applies within the step (deduped, graph-ordered).
// Every step target must be declared by its project — explicit entries make
// a missing target a hard error, never a skip.
func (rc *repoContext) workflowPlans(wf *workflow.Workflow, target string) ([]*targetrun.Plan, error) {
	steps, ok := wf.Targets[target]
	if !ok {
		return nil, fmt.Errorf("workflow %q has no target %q (targets: %s)",
			wf.Name, target, strings.Join(wf.TargetNames(), ", "))
	}
	var plans []*targetrun.Plan
	for _, step := range steps {
		p, ok := projectByRef(rc.projects, step.Project)
		if !ok { // load-time validation guarantees this; stay loud anyway
			return nil, fmt.Errorf("workflow %q lists unknown project %q", wf.Name, step.Project)
		}
		rt, err := rc.typeFor(p)
		if err != nil {
			return nil, err
		}
		var roots []targetrun.Node
		for _, t := range step.Targets {
			if _, ok := rt.ByTarget[t]; !ok {
				return nil, fmt.Errorf("workflow %q target %q: project %q (%s) has no target %q (targets: %s)",
					wf.Name, target, step.Project, rt.TypeLabel(), t, strings.Join(sortedKeys(rt.ByTarget), ", "))
			}
			roots = append(roots, targetrun.Node{Project: step.Project, Target: t})
		}
		plan, err := targetrun.Build(rc.allProjects(), rc.typeFor, roots, rc.repoRoot, rc.cliArgs)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// runWorkflow runs a workflow target: one plan per step, in declared order,
// each funneled through executePlan (trust gate, env, cache, fail-fast).
func (rc *repoContext) runWorkflow(cmd *cobra.Command, wf *workflow.Workflow, target string) error {
	warnParallel(cmd)
	plans, err := rc.workflowPlans(wf, target)
	if err != nil {
		return err
	}
	out := stdout(cmd)
	fmt.Fprintf(out, "workflow %s — %q (%d steps)\n", wf.Name, target, len(plans))
	for i, plan := range plans {
		fmt.Fprintf(out, "-- step %d/%d\n", i+1, len(plans))
		if err := rc.executePlan(cmd, plan); err != nil {
			return err
		}
	}
	return nil
}

// graphWorkflowTarget prints the exact execution order a workflow target
// run would use — the same plans as the run, printed, never executed.
func (rc *repoContext) graphWorkflowTarget(cmd *cobra.Command, wf *workflow.Workflow, target string) error {
	plans, err := rc.workflowPlans(wf, target)
	if err != nil {
		return err
	}
	out := stdout(cmd)
	fmt.Fprintf(out, "workflow %s — %q execution order (%d steps)\n", wf.Name, target, len(plans))
	for i, plan := range plans {
		fmt.Fprintf(out, "step %d:\n", i+1)
		for _, n := range plan.Order() {
			fmt.Fprintf(out, "  %s\n", n)
		}
	}
	return nil
}
