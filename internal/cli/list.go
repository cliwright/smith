package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
)

func newListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the repo's namespaces, projects, or targets",
		Long: `List the repo's namespaces: the workspace.project_roots declared in
.smith/repo.yml, in declaration order, followed by the reserved "repo"
namespace of repo-level targets (repo_targets), each annotated with its
one-line description. Every name is something you can type after "smith".

With --projects (-p), list every discovered project name instead, annotated
with the project's description from its smith.yml when it has one — cheap
discovery only, no type resolution. With --all, list every target in the
workspace as name:target lines (include-owned targets keep their
<namespace>.<target> names, repo attachments appear as alias:target) — the
grep-able workspace index; it resolves the installed types, so it needs a
synced lock like "smith tree".`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runList(cmd)
		},
	}
	cmd.Flags().BoolP("projects", "p", false,
		"list every discovered project name (no type resolution)")
	cmd.Flags().Bool("all", false,
		"list every target in the workspace as name:target (resolves types; needs a synced lock)")
	return cmd
}

func runList(cmd *cobra.Command) error {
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
	if projectsFlag {
		projects, err := discovery.FindProjects(repoRoot, cfg)
		if err != nil {
			return err
		}
		sort.Slice(projects, func(i, j int) bool { return projects[i].Manifest.Name < projects[j].Manifest.Name })
		entries := make([]annotatedEntry, len(projects))
		for i, p := range projects {
			entries[i] = annotatedEntry{name: p.Manifest.Name, desc: p.Manifest.Description}
		}
		fmt.Fprintln(out, "Projects:")
		renderAnnotated(out, entries)
		return nil
	}
	entries := make([]annotatedEntry, 0, len(cfg.Workspace.ProjectRoots)+1)
	for _, root := range cfg.Workspace.ProjectRoots {
		entries = append(entries, annotatedEntry{name: filepath.ToSlash(root.Path), desc: root.Description})
	}
	// The synthetic namespace always exists, even with no repo_targets —
	// dispatching to it prints how to add some.
	entries = append(entries, annotatedEntry{name: "repo", desc: "repo-level targets (repo_targets)"})
	fmt.Fprintln(out, "Project directories:")
	renderAnnotated(out, entries)
	return nil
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

// runListAll lists every target in the workspace as name:target lines,
// sorted by project name then target. It resolves each project's composed
// types through the lock-verified cache (a missing lock is the usual
// "run smith sync" error), so include-owned targets appear with their
// <namespace>.<target> names and repo attachments as alias:target.
func runListAll(cmd *cobra.Command) error {
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	out := stdout(cmd)
	projects := rc.allProjects()
	sort.Slice(projects, func(i, j int) bool { return projects[i].Manifest.Name < projects[j].Manifest.Name })
	for _, p := range projects {
		rt, err := rc.typeFor(p)
		if err != nil {
			return err
		}
		for _, target := range sortedKeys(rt.ByTarget) {
			fmt.Fprintf(out, "%s:%s\n", p.Manifest.Name, target)
		}
	}
	return nil
}
