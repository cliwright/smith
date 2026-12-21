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
	"github.com/cliwright/smith/internal/manifest"
)

// newTreeCmd prints structure, one scope per argument:
//
//	smith tree                  the repo tree (directories and projects)
//	smith tree libs             the libs namespace subtree
//	smith tree libs auth        the dependency tree rooted at auth:
//	                            "what I need"
//	smith tree libs auth --downstream   the reverse: "what needs me"
func newTreeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tree [<namespace> [<project>]]",
		Short: "Print the repo tree, a namespace subtree, or a project's dependency tree",
		Long: `Print structure, one scope per argument.

Bare, prints the discovered project tree: every smith.yml found by
traversing the declared workspace.project_roots, projects annotated with
(type), or (type -> deps) when they have dependencies. Output is sorted
alphabetically.

With a namespace, prints that namespace's directory subtree. With a
namespace and a project, prints the dependency tree rooted at the project —
"what I need". --downstream flips the direction to "what needs me": the
seed plus everything that transitively depends on it (the set "smith run
<ns> <project> <target> --downstream" runs over). Both scoped views are
pure manifest inspection — no types load, so they work with nothing
installed. Repeated subtrees expand once; later occurrences are marked
"(seen above)".

With --show-deps, a Dependencies section after the tree spells out every
depends_on entry with its explicit targets, including defaults (a sugar
dependency renders as "build → build"); scoped to the shown tree. With
--plain on a project view, print the closure as a flat dependency-first
list, one ref per line, instead of the tree.`,
		Args:         cobra.MaximumNArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTree(cmd, args)
		},
	}
	cmd.Flags().Bool("show-deps", false,
		"after the tree, list every depends_on entry with its explicit targets (including defaults)")
	cmd.Flags().Bool("downstream", false,
		"project view: show what depends on the project instead of what it depends on")
	cmd.Flags().Bool("plain", false,
		"project view: print the closure as a flat dependency-first list, one ref per line")
	return cmd
}

func runTree(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith tree: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	cfg, err := config.Load(filepath.Join(repoRoot, ".smith", "repo.yml"))
	if err != nil {
		return err
	}
	projects, err := discovery.FindProjects(repoRoot, cfg)
	if err != nil {
		return err
	}
	showDeps, err := cmd.Flags().GetBool("show-deps")
	if err != nil {
		return err
	}
	downstream, err := cmd.Flags().GetBool("downstream")
	if err != nil {
		return err
	}
	plain, err := cmd.Flags().GetBool("plain")
	if err != nil {
		return err
	}

	out := stdout(cmd)
	switch len(args) {
	case 0:
		if downstream || plain {
			return fmt.Errorf("smith tree: --downstream and --plain need a project scope: \"smith tree <namespace> <project>\"")
		}
		if err := renderTree(out, filepath.Base(repoRoot), cfg, projects); err != nil {
			return err
		}
		if showDeps {
			renderDeps(out, projects)
		}
		return nil
	case 1:
		if downstream || plain {
			return fmt.Errorf("smith tree: --downstream and --plain need a project scope: \"smith tree %s <project>\"", args[0])
		}
		nsProjects, err := requireTreeNamespace(cfg, projects, args[0])
		if err != nil {
			return err
		}
		renderNamespaceTree(out, args[0], cfg, nsProjects)
		if showDeps {
			renderDeps(out, nsProjects)
		}
		return nil
	default:
		nsProjects, err := requireTreeNamespace(cfg, projects, args[0])
		if err != nil {
			return err
		}
		p, ok := projectByRef(projects, args[0]+"/"+args[1])
		if !ok {
			return unknownProjectError(args[0], args[1], nsProjects)
		}
		return runProjectTree(out, cfg, projects, p, downstream, plain, showDeps)
	}
}

// requireTreeNamespace resolves a declared namespace to its projects,
// sorted by name (the tree loads no repoContext, so it validates against
// the config directly).
func requireTreeNamespace(cfg *config.RepoConfig, projects []discovery.Project, ns string) ([]discovery.Project, error) {
	namespaces := namespacesOf(cfg)
	for _, known := range namespaces {
		if known == ns {
			var out []discovery.Project
			for _, p := range projects {
				if p.Namespace == ns {
					out = append(out, p)
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Manifest.Name < out[j].Manifest.Name })
			return out, nil
		}
	}
	return nil, fmt.Errorf("unknown namespace %q (namespaces: %s)", ns, strings.Join(namespaces, ", "))
}

// runProjectTree prints the scoped dependency view of one project: the
// upstream tree ("what I need") or, with downstream, the reverse ("what
// needs me") — as a tree, or with plain as a flat dependency-first list.
// The upstream view's project set carries the repo attachments so a
// depends_on repo entry renders as a leaf.
func runProjectTree(out io.Writer, cfg *config.RepoConfig, projects []discovery.Project, seed discovery.Project, downstream, plain, showDeps bool) error {
	if downstream {
		closure, err := downstreamClosure(projects, []discovery.Project{seed})
		if err != nil {
			return err
		}
		if plain {
			for _, p := range closure {
				fmt.Fprintln(out, p.Ref())
			}
		} else {
			dependents := reverseDependents(projects)
			renderDepTree(out, seed.Ref(), func(ref string) []string {
				return sortedCopy(dependents[ref])
			})
		}
		if showDeps {
			renderDepEdges(out, closureDepEdges(closure))
		}
		return nil
	}

	attachments, err := attachmentsFor(cfg)
	if err != nil {
		return err
	}
	all := append(append([]discovery.Project{}, projects...), attachments...)
	closure, err := upstreamClosure(all, seed)
	if err != nil {
		return err
	}
	if plain {
		for _, p := range closure {
			fmt.Fprintln(out, p.Ref())
		}
	} else {
		byRef := make(map[string]discovery.Project, len(all))
		for _, p := range all {
			byRef[p.Ref()] = p
		}
		renderDepTree(out, seed.Ref(), func(ref string) []string {
			seen := map[string]bool{}
			var kids []string
			for _, dep := range byRef[ref].Manifest.DependsOn {
				name := dep.Name()
				if _, ok := byRef[name]; !ok || seen[name] {
					continue
				}
				seen[name] = true
				kids = append(kids, name)
			}
			sort.Strings(kids)
			return kids
		})
	}
	if showDeps {
		renderDepEdges(out, closureDepEdges(closure))
	}
	return nil
}

// renderDepTree renders a scoped dependency tree: the seed ref as the root
// line, then each reachable project expanded once under the parent it was
// first reached from; later occurrences render as "(seen above)" leaves.
// childrenOf returns a node's sorted, deduplicated child refs (dependents
// downstream, dependencies upstream).
func renderDepTree(w io.Writer, seedRef string, childrenOf func(ref string) []string) {
	fmt.Fprintln(w, seedRef)
	seen := map[string]bool{seedRef: true}
	var walk func(ref, prefix string)
	walk = func(ref, prefix string) {
		kids := childrenOf(ref)
		for i, kid := range kids {
			last := i == len(kids)-1
			connector := "├── "
			childPrefix := prefix + "│   "
			if last {
				connector = "└── "
				childPrefix = prefix + "    "
			}
			if seen[kid] {
				fmt.Fprintln(w, prefix+connector+kid+" (seen above)")
				continue
			}
			seen[kid] = true
			fmt.Fprintln(w, prefix+connector+kid)
			walk(kid, childPrefix)
		}
	}
	walk(seedRef, "")
}

// treeNode is one directory in the rendered tree. project is set when the
// directory holds a smith.yml. synthetic marks the repo node that carries
// repo-level targets (attachments): it sorts after every real root.
type treeNode struct {
	name      string
	project   *discovery.Project
	synthetic bool
	children  map[string]*treeNode
}

func newTreeNode(name string) *treeNode {
	return &treeNode{name: name, children: map[string]*treeNode{}}
}

// renderTree prints the repo tree: the repo directory name, then the
// hierarchy of declared roots and projects, projects annotated as
// "name · type". Children are sorted; sibling annotations align.
func renderTree(w io.Writer, repoName string, cfg *config.RepoConfig, projects []discovery.Project) error {
	root, err := buildDirTree(repoName, "", cfg, projects)
	if err != nil {
		return err
	}
	renderRoot(w, root)
	return nil
}

// renderNamespaceTree prints one namespace's directory subtree: the
// namespace as the root line, its declared roots and projects shown
// relative to it. The synthetic repo node belongs to the repo view only.
func renderNamespaceTree(w io.Writer, ns string, cfg *config.RepoConfig, projects []discovery.Project) error {
	root, err := buildDirTree(ns, ns+"/", cfg, projects)
	if err != nil {
		return err
	}
	renderRoot(w, root)
	return nil
}

// buildDirTree assembles the treeNode hierarchy of declared roots and
// projects. With prefix (the namespace form, "<ns>/"), only the roots
// under that namespace enter, paths insert relative to it, and the
// synthetic repo node is omitted — attachments belong to the repo view.
func buildDirTree(rootName, prefix string, cfg *config.RepoConfig, projects []discovery.Project) (*treeNode, error) {
	root := newTreeNode(rootName)
	getChild := func(parent *treeNode, name string) *treeNode {
		if child, ok := parent.children[name]; ok {
			return child
		}
		child := newTreeNode(name)
		parent.children[name] = child
		return child
	}
	insert := func(path string) *treeNode {
		node := root
		rel := path
		if prefix != "" {
			rel = strings.TrimPrefix(path, prefix)
			if rel == path {
				rel = "" // the namespace directory itself
			}
		}
		if rel != "" {
			for _, segment := range strings.Split(rel, "/") {
				node = getChild(node, segment)
			}
		}
		return node
	}

	for _, projectRoot := range cfg.Workspace.ProjectRoots {
		p := filepath.ToSlash(projectRoot.Path)
		if prefix != "" && p != strings.TrimSuffix(prefix, "/") && !strings.HasPrefix(p, prefix) {
			continue
		}
		insert(p)
	}
	for i := range projects {
		node := insert(projects[i].Dir)
		node.project = &projects[i]
	}

	// Synthetic repo node for repo-level targets (attachments), after the
	// directory roots; omitted when repo_targets is empty.
	if prefix == "" && len(cfg.RepoTargets) > 0 {
		repoNode := insert("repo")
		repoNode.synthetic = true
		for alias, rt := range cfg.RepoTargets {
			m, err := attachmentManifest(alias, rt)
			if err != nil {
				return nil, err
			}
			child := getChild(repoNode, alias)
			child.project = &discovery.Project{Dir: ".", Namespace: "repo", Manifest: m}
		}
	}
	return root, nil
}

// renderRoot prints the root line (annotated when a project sits directly
// at the root dir) and its children.
func renderRoot(w io.Writer, root *treeNode) {
	line := root.name
	if root.project != nil {
		line += "   " + annotation(root.project.Manifest)
	}
	fmt.Fprintln(w, line)
	renderChildren(w, root, "")
}

func renderChildren(w io.Writer, parent *treeNode, prefix string) {
	kids := make([]*treeNode, 0, len(parent.children))
	for _, child := range parent.children {
		kids = append(kids, child)
	}
	sort.Slice(kids, func(i, j int) bool {
		if kids[i].synthetic != kids[j].synthetic {
			return !kids[i].synthetic // synthetic (repo) node sorts last
		}
		return kids[i].name < kids[j].name
	})

	maxLen := 0
	for _, child := range kids {
		if len(child.name) > maxLen {
			maxLen = len(child.name)
		}
	}

	for i, child := range kids {
		last := i == len(kids)-1
		connector := "├── "
		childPrefix := prefix + "│   "
		if last {
			connector = "└── "
			childPrefix = prefix + "    "
		}
		line := prefix + connector + child.name
		if child.project != nil {
			annotation := annotation(child.project.Manifest)
			line += strings.Repeat(" ", maxLen-len(child.name)+3) + annotation
		}
		fmt.Fprintln(w, line)
		renderChildren(w, child, childPrefix)
	}
}

// annotation renders a project's parenthesized type annotation — every
// declared type ref, comma-joined, main types first then includes (one ref
// renders exactly as before) — with a sorted, deduplicated "-> a, b"
// dependency suffix inside the parens when the project has dependencies.
// The annotation uses the ASCII arrow; the --show-deps footer keeps its own
// arrow.
func annotation(m *manifest.Manifest) string {
	inner := allManifestRefs(m).String()
	if deps := depNames(m); len(deps) > 0 {
		inner += " -> " + strings.Join(deps, ", ")
	}
	return "(" + inner + ")"
}

// depNames returns the distinct dependency refs of a manifest (namespaced
// project refs, repo/<alias> for attachments), sorted for deterministic
// output.
func depNames(m *manifest.Manifest) []string {
	seen := map[string]bool{}
	for _, d := range m.DependsOn {
		seen[d.Name()] = true
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// depEdge is one depends_on entry rendered by renderDeps: project depends on
// dep, with dep's targets running before the given local targets.
type depEdge struct {
	project, dep, targets, before string
}

// depEdgesOf collects every depends_on entry of the given projects.
// Unlike the tree annotation, duplicate edges are NOT merged:
// --show-deps exists to show them distinctly.
func depEdgesOf(projects []discovery.Project) []depEdge {
	var edges []depEdge
	for _, p := range projects {
		for _, d := range p.Manifest.DependsOn {
			edges = append(edges, depEdge{
				project: p.Ref(),
				dep:     d.Name(),
				targets: strings.Join(d.Targets, ", "),
				before:  strings.Join(d.Before, ", "),
			})
		}
	}
	return edges
}

// closureDepEdges collects the depends_on entries whose source and target
// both live inside the closure — the edges a scoped tree shows.
func closureDepEdges(closure []discovery.Project) []depEdge {
	members := map[string]bool{}
	for _, p := range closure {
		members[p.Ref()] = true
	}
	var edges []depEdge
	for _, p := range closure {
		for _, d := range p.Manifest.DependsOn {
			if !members[d.Name()] {
				continue
			}
			edges = append(edges, depEdge{
				project: p.Ref(),
				dep:     d.Name(),
				targets: strings.Join(d.Targets, ", "),
				before:  strings.Join(d.Before, ", "),
			})
		}
	}
	return edges
}

// renderDeps spells out every depends_on entry of every project, one line
// per entry — including defaults, so a sugar dependency renders as
// "build → build".
func renderDeps(w io.Writer, projects []discovery.Project) {
	renderDepEdges(w, depEdgesOf(projects))
}

// renderDepEdges prints the Dependencies section for the given edges,
// sorted by project, dependency, and targets; the section is omitted
// entirely when there are none.
func renderDepEdges(w io.Writer, edges []depEdge) {
	if len(edges) == 0 {
		return
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].project != edges[j].project {
			return edges[i].project < edges[j].project
		}
		if edges[i].dep != edges[j].dep {
			return edges[i].dep < edges[j].dep
		}
		if edges[i].targets != edges[j].targets {
			return edges[i].targets < edges[j].targets
		}
		return edges[i].before < edges[j].before
	})

	fmt.Fprintln(w)
	fmt.Fprintln(w, "Dependencies:")
	for _, e := range edges {
		fmt.Fprintf(w, "  %s → %s   %s → %s\n", e.project, e.dep, e.targets, e.before)
	}
}
