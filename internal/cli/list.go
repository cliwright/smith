package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/targetrun"
	"github.com/cliwright/smith/internal/term"
)

func newListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list [<namespace> [<project>]]",
		Short: "List the repo's namespaces, projects, or a project's targets",
		Long: `List the repo's structure, one level per argument:

  smith list                  namespaces (the declared project roots + repo)
  smith list libs             projects in the libs namespace
  smith list libs auth        targets of the auth project
  smith list repo             repo attachments
  smith list repo schemas     targets of the schemas attachment

Namespaces are annotated with their one-line description from repo.yml,
projects with theirs from smith.yml.

With --projects (-p), list every discovered project as its <ns>/<name> ref —
cheap discovery only, no type resolution. With --all, list every target in
the workspace as ns/name:target lines (include-owned targets keep their
<namespace>.<target> names, repo attachments appear as repo/alias:target) —
the grep-able workspace index; it resolves the installed types, so it needs
a synced lock like "smith tree".`,
		Args:         cobra.MaximumNArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd, args)
		},
	}
	cmd.Flags().BoolP("projects", "p", false,
		"list every discovered project as its <ns>/<name> ref (no type resolution)")
	cmd.Flags().Bool("all", false,
		"list every target in the workspace as ns/name:target (resolves types; needs a synced lock)")
	return cmd
}

func runList(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith list: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	projectsFlag, err := cmd.Flags().GetBool("projects")
	if err != nil {
		return err
	}
	allFlag, err := cmd.Flags().GetBool("all")
	if err != nil {
		return err
	}
	if len(args) > 0 && (projectsFlag || allFlag) {
		return fmt.Errorf("smith list: a scope argument combines with neither --projects nor --all")
	}
	if projectsFlag && allFlag {
		return fmt.Errorf("smith list: --projects and --all are mutually exclusive")
	}
	if allFlag {
		return runListAll(cmd)
	}
	cfg, err := config.Load(filepath.Join(repoRoot, ".smith", "repo.yml"))
	if err != nil {
		return err
	}
	out := stdout(cmd)
	if len(args) > 0 {
		return listScope(cmd, cfg, args)
	}
	if projectsFlag {
		projects, err := discovery.FindProjects(repoRoot, cfg)
		if err != nil {
			return err
		}
		sort.Slice(projects, func(i, j int) bool { return projects[i].Ref() < projects[j].Ref() })
		entries := make([]annotatedEntry, len(projects))
		for i, p := range projects {
			entries[i] = annotatedEntry{name: p.Ref(), desc: p.Manifest.Description}
		}
		fmt.Fprintln(out, "Projects:")
		renderAnnotated(out, entries)
		return nil
	}
	entries := make([]annotatedEntry, 0, len(cfg.Workspace.ProjectRoots)+1)
	for _, root := range cfg.Workspace.ProjectRoots {
		entries = append(entries, annotatedEntry{name: filepath.ToSlash(root.Path), desc: root.Description})
	}
	// The synthetic namespace always exists, even with no repo_targets.
	entries = append(entries, annotatedEntry{name: "repo", desc: "repo-level targets (repo_targets)"})
	fmt.Fprintln(out, "Project directories:")
	renderAnnotated(out, entries)
	return nil
}

// listScope lists one level down: a namespace's projects, a project's
// targets, or the attachment analogs under the reserved "repo" namespace.
func listScope(cmd *cobra.Command, cfg *config.RepoConfig, args []string) error {
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	out := stdout(cmd)

	if args[0] == "repo" {
		if len(args) == 1 {
			attachments := rc.attachments()
			if len(attachments) == 0 {
				fmt.Fprintf(out, "no repo targets defined; add a repo_targets entry to %s\n",
					filepath.Join(cacheDirName, repoYMLName))
				return nil
			}
			entries := make([]annotatedEntry, len(attachments))
			for i, a := range attachments {
				entries[i] = annotatedEntry{name: a.Ref(), desc: a.Manifest.Types.String()}
			}
			fmt.Fprintln(out, "Repo targets:")
			renderAnnotated(out, entries)
			return nil
		}
		att, ok := projectByRef(rc.attachments(), "repo/"+args[1])
		if !ok {
			return fmt.Errorf("unknown repo target %q (repo targets: %s)",
				args[1], strings.Join(projectRefs(rc.attachments()), ", "))
		}
		return rc.listTargets(cmd, att)
	}

	ns := args[0]
	nsProjects := rc.projectsIn(ns)
	if len(nsProjects) == 0 {
		return fmt.Errorf("unknown namespace %q (namespaces: %s)",
			ns, strings.Join(rc.namespaces(), ", "))
	}
	if len(args) == 1 {
		entries := make([]annotatedEntry, len(nsProjects))
		for i, p := range nsProjects {
			entries[i] = annotatedEntry{name: p.Manifest.Name, desc: p.Manifest.Description}
		}
		fmt.Fprintf(out, "Projects in %s:\n", ns)
		renderAnnotated(out, entries)
		return nil
	}
	p, ok := projectByName(nsProjects, args[1])
	if !ok {
		return unknownProjectError(ns, args[1], nsProjects)
	}
	return rc.listTargets(cmd, p)
}

// annotatedEntry is one list line: a name plus its optional one-line
// description.
type annotatedEntry struct {
	name, desc string
}

// renderAnnotated prints indented "name -- description" lines with the
// marker aligned to the longest name; entries without a description print
// bare. Two leading spaces keep the names visually under the heading.
func renderAnnotated(w io.Writer, entries []annotatedEntry) {
	width := 0
	for _, e := range entries {
		if len(e.name) > width {
			width = len(e.name)
		}
	}
	for _, e := range entries {
		if e.desc == "" {
			fmt.Fprintf(w, "  %s\n", e.name)
		} else {
			fmt.Fprintf(w, "  %-*s  -- %s\n", width, e.name, e.desc)
		}
	}
}

// runListAll lists every target in the workspace as ns/name:target lines,
// sorted by project ref then target. It resolves each project's composed
// types through the lock-verified cache (a missing lock is the usual
// "run smith sync" error), so include-owned targets appear with their
// <namespace>.<target> names and repo attachments as repo/alias:target.
func runListAll(cmd *cobra.Command) error {
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	out := stdout(cmd)
	projects := rc.allProjects()
	sort.Slice(projects, func(i, j int) bool { return projects[i].Ref() < projects[j].Ref() })
	for _, p := range projects {
		rt, err := rc.typeFor(p)
		if err != nil {
			return err
		}
		for _, target := range sortedKeys(rt.ByTarget) {
			fmt.Fprintf(out, "%s:%s\n", p.Ref(), target)
		}
	}
	return nil
}

// visibleTargets returns the type's targets that survive composition: the
// composed set is the truth, so manifest exclude entries never list.
func visibleTargets(rt *targetrun.Resolved, t *projecttype.ProjectType) []string {
	var targets []string
	for _, name := range sortedKeys(t.Targets) {
		if _, ok := rt.ByTarget[name]; ok {
			targets = append(targets, name)
		}
	}
	return targets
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
// after the main groups. Groups left empty by manifest exclusions are
// omitted. The banner is bold on a terminal, plain in pipes.
func (rc *repoContext) listTargets(cmd *cobra.Command, p discovery.Project) error {
	rt, err := rc.typeFor(p)
	if err != nil {
		return err
	}
	out := stdout(cmd)
	style := term.For(out)
	listTypeTargets := func(t *projecttype.ProjectType, indent string) {
		targets := visibleTargets(rt, t)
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
		printed := 0
		for _, t := range rt.Types {
			if len(visibleTargets(rt, t)) == 0 {
				continue
			}
			if printed > 0 {
				fmt.Fprintln(out)
			}
			fmt.Fprintf(out, "  %s@%d:\n", t.Name, t.Version)
			listTypeTargets(t, "    ")
			printed++
		}
	}
	for _, ns := range sortedKeys(rt.Includes) {
		t := rt.Includes[ns].Type
		if len(visibleTargets(rt, t)) == 0 {
			continue
		}
		fmt.Fprintf(out, "\n  %s (%s@%d):\n", ns, t.Name, t.Version)
		listTypeTargets(t, "    ")
	}
	return nil
}
