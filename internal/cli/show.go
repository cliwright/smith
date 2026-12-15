package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/term"
)

// newShowCmd is the read-only view of one project: its description and
// targets, the type help document, or one target's help. References are
// always namespaced (<namespace>/<name>); repo attachments are reachable as
// repo/<alias>.
//
//	smith show libs/auth          description + targets
//	smith show libs/auth help     type help (rendered, paged)
//	smith show libs/auth test     target help: rendered steps, vars, docs
func newShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <ns>/<name> [target | help]",
		Short: "Show one project: description, targets, rendered help",
		Long: `Show one project by its namespaced reference:

  smith show libs/auth         banner, description, and its targets
  smith show libs/auth help    the type's help document (vars, env, docs)
  smith show libs/auth test    one target: rendered steps and vars used

Repo attachments are addressable as repo/<alias>. Looking never blocks on
trust — inspecting is part of deciding.`,
		Args:         cobra.RangeArgs(1, 2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runShow(cmd, args)
		},
	}
}

func runShow(cmd *cobra.Command, args []string) error {
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	p, ok := projectByRef(rc.allProjects(), args[0])
	if !ok {
		return fmt.Errorf("unknown project %q (projects: %s — see \"smith list --projects\")",
			args[0], strings.Join(projectRefs(rc.allProjects()), ", "))
	}
	if len(args) == 1 {
		return rc.listTargets(cmd, p)
	}
	if args[1] == "help" {
		// `help` is reserved in the target position: it shadows a target
		// literally named "help".
		return rc.showTypeHelp(cmd, p)
	}
	return rc.showTargetHelp(cmd, p, args[1])
}

// listTargets prints the target names a project's types declare as a roomy
// view: a blank line, a " -- name - description -- " banner (the canonical
// ref; the description comes from the manifest's optional description: key
// and is omitted when absent), a blank line, then a "targets:" section whose
// entries are indented and annotated with each target's short description
// when it carries one (names padded to a common column, described targets
// read "name -- description"). A single-type project lists flat; a
// multi-type project groups targets under per-type "name@version:"
// headings (blank-line separated), the padding rule applied per section.
// Includes append one group per namespace — heading "<namespace>
// (name@version):", targets carrying their <namespace>.<target> names —
// after the main groups. The banner is bold on a terminal, plain in pipes.
func (rc *repoContext) listTargets(cmd *cobra.Command, p discovery.Project) error {
	rt, err := rc.typeFor(p)
	if err != nil {
		return err
	}
	out := stdout(cmd)
	style := term.For(out)
	listTypeTargets := func(t *projecttype.ProjectType, indent string) {
		targets := sortedKeys(t.Targets)
		width := 0
		for _, name := range targets {
			if t.Targets[name].Description != "" && len(name) > width {
				width = len(name)
			}
		}
		for _, name := range targets {
			if desc := t.Targets[name].Description; desc != "" {
				fmt.Fprintf(out, "%s%-*s -- %s\n", indent, width, name, desc)
			} else {
				fmt.Fprintf(out, "%s%s\n", indent, name)
			}
		}
	}
	banner := fmt.Sprintf("-- %s --", p.Ref())
	if p.Manifest.Description != "" {
		banner = fmt.Sprintf("-- %s - %s --", p.Ref(), p.Manifest.Description)
	}
	fmt.Fprintf(out, "\n %s\n\ntargets:\n", style.Bold(banner))
	if len(rt.Types) == 1 {
		listTypeTargets(rt.Types[0], "  ")
	} else {
		for i, t := range rt.Types {
			if i > 0 {
				fmt.Fprintln(out)
			}
			fmt.Fprintf(out, "  %s@%d:\n", t.Name, t.Version)
			listTypeTargets(t, "    ")
		}
	}
	for _, ns := range sortedKeys(rt.Includes) {
		t := rt.Includes[ns].Type
		fmt.Fprintf(out, "\n  %s (%s@%d):\n", ns, t.Name, t.Version)
		listTypeTargets(t, "    ")
	}
	return nil
}

// sortedStringKeys sorts the keys of a string map (shared by the show and
// context views and the test fixtures).
func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
