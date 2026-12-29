package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/targetrun"
)

// The help verb walks the documentation tree: root help, namespace help
// (.smith/help/<namespace>.md), project help (the generated summary plus
// the manifest's help: text plus the type's help/project.md), and target
// help (rendered steps plus the type's help/<target>.md). Everything below
// the root renders as markdown through the display pipeline (glow/pager).

// newHelpCmd walks the documentation tree, one level per argument:
//
//	smith help                         root help (the command tree)
//	smith help libs                    namespace help: .smith/help/libs.md
//	smith help libs auth               project help: smith.yml help: + the
//	                                   generated summary + the type's docs
//	smith help libs auth test          target help: rendered steps, vars, docs
//	smith help repo schemas [target]   attachment help
//
// Everything below the root renders as markdown through displayMarkdown.
func newHelpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "help [<namespace> [<project> [<target>]]]",
		Short: "Show help for the repo, a namespace, a project, or a target",
		Long: `Show help, one level per argument:

  smith help                     the command tree
  smith help libs                namespace help (.smith/help/libs.md)
  smith help libs auth           project help: the smith.yml help: text,
                                 the generated summary, the type's docs
  smith help libs auth test      target help: rendered steps and vars
  smith help repo schemas        attachment help

Namespace help is a markdown file at .smith/help/<namespace>.md; project
help comes from the project's smith.yml help: key; types ship their own
help/*.md. All of it renders through a markdown renderer ($SMITH_MD_PAGER,
default glow when on PATH) and your pager ($SMITH_PAGER, $PAGER, less -R,
more).`,
		Args:         cobra.MaximumNArgs(3),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHelp(cmd, args)
		},
	}
}

func runHelp(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return cmd.Root().Help()
	}
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}

	if args[0] == "repo" {
		if len(args) == 1 {
			return rc.showNamespaceHelp(cmd, "repo")
		}
		att, ok := projectByRef(rc.attachments(), "repo/"+args[1])
		if !ok {
			return fmt.Errorf("unknown repo target %q (repo targets: %s)",
				args[1], strings.Join(projectRefs(rc.attachments()), ", "))
		}
		if len(args) == 2 {
			return rc.showTypeHelp(cmd, att)
		}
		return rc.showTargetHelp(cmd, att, args[2])
	}

	ns := args[0]
	if len(rc.projectsIn(ns)) == 0 {
		return fmt.Errorf("unknown namespace %q (namespaces: %s)",
			ns, strings.Join(rc.namespaces(), ", "))
	}
	if len(args) == 1 {
		return rc.showNamespaceHelp(cmd, ns)
	}
	p, ok := projectByRef(rc.projects, ns+"/"+args[1])
	if !ok {
		return unknownProjectError(ns, args[1], rc.projectsIn(ns))
	}
	if len(args) == 2 {
		return rc.showTypeHelp(cmd, p)
	}
	return rc.showTargetHelp(cmd, p, args[2])
}

// showNamespaceHelp renders .smith/help/<ns>.md when the repo ships one;
// otherwise the namespace's project listing with a hint for adding one.
func (rc *repoContext) showNamespaceHelp(cmd *cobra.Command, ns string) error {
	path := filepath.Join(rc.repoRoot, cacheDirName, "help", ns+".md")
	data, err := os.ReadFile(path)
	if err == nil {
		return displayMarkdown(cmd, string(data))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading namespace help: %w", err)
	}
	out := stdout(cmd)
	fmt.Fprintf(out, "no %s — projects in %s:\n", filepath.Join(cacheDirName, "help", ns+".md"), ns)
	entries := make([]annotatedEntry, 0, len(rc.projectsIn(ns)))
	for _, p := range rc.projectsIn(ns) {
		entries = append(entries, annotatedEntry{name: p.Manifest.Name, desc: p.Manifest.Description})
	}
	renderAnnotated(out, entries)
	return nil
}

// lookPath resolves display tools (glow, less, more); it is a variable so
// tests can substitute a fake.
var lookPath = exec.LookPath

// helpContext is everything needed to compose one help document: the
// project, its custody-verified composed types, the absolute repo root, the
// merged params a real run would use (main scope plus one scope per
// include), and the invocation's "--" passthrough ("" when absent).
// Per-type blocks bind SMITH_TYPE_DIR to that type's installed dir (the
// owning type's dir is what a step would see).
type helpContext struct {
	project       discovery.Project
	resolved      *targetrun.Resolved
	absRoot       string
	params        map[string]string            // merged main-type params
	includeParams map[string]map[string]string // namespace → merged include params
	cliArgs       string
}

func (rc *repoContext) helpContext(p discovery.Project) (*helpContext, error) {
	rt, err := rc.typeFor(p)
	if err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(rc.repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving repo root: %w", err)
	}
	params, includeParams, err := targetrun.ResolveParams(absRoot, p, rt, rc.cliArgs)
	if err != nil {
		return nil, err
	}
	return &helpContext{project: p, resolved: rt, absRoot: absRoot, params: params, includeParams: includeParams, cliArgs: rc.cliArgs}, nil
}

// varsFor returns the rendering context of one type's block in the main
// scope: the merged main params plus the computed vars (including the "--"
// passthrough) with SMITH_TYPE_DIR bound to that type's installed dir.
func (hc *helpContext) varsFor(t *projecttype.ProjectType) map[string]string {
	return hc.varsForScope(t, hc.params)
}

// varsForScope returns the rendering context of one type's block against
// the given param scope (an include's scope for its own blocks).
func (hc *helpContext) varsForScope(t *projecttype.ProjectType, params map[string]string) map[string]string {
	vars := targetrun.ComputedVars(hc.absRoot, hc.project, hc.resolved.Dirs[refOf(t)], hc.cliArgs)
	for key, value := range params {
		vars[key] = value
	}
	return vars
}

// showTypeHelp composes and displays the type-level help document: one
// generated block per type (identity, working_dir, tools, that type's params
// in the vars table, that type's environment, then the type's
// help/project.md — a note replaces the file when the type ships none),
// blocks joined with "---", then one block per include in its own param
// scope. A single-type project without includes renders exactly one block.
func (rc *repoContext) showTypeHelp(cmd *cobra.Command, p discovery.Project) error {
	hc, err := rc.helpContext(p)
	if err != nil {
		return err
	}
	var doc bytes.Buffer
	blocks := 0
	// The manifest's own help text leads: the author's words before the
	// generated facts and the type's shipped docs.
	if p.Manifest.Help != "" {
		doc.WriteString(strings.TrimRight(p.Manifest.Help, "\n") + "\n")
		blocks++
	}
	// Required environment variables document what the outside world must
	// provide before any target runs (ADR 0005, ADR 0006): the manifest's
	// declarations and the types', merged.
	required := targetrun.RequiredEnv(p, hc.resolved)
	if len(required) > 0 {
		if blocks > 0 {
			doc.WriteString("\n---\n\n")
		}
		doc.WriteString("## Required environment\n\n")
		doc.WriteString("These variables must come from your shell or dotenv files — a run fails before any step when one is missing:\n\n")
		for _, e := range required {
			fmt.Fprintf(&doc, "- `$%s`", e.Name)
			if e.Description != "" {
				fmt.Fprintf(&doc, " — %s", e.Description)
			}
			fmt.Fprintf(&doc, " (%s)\n", e.Source)
		}
		blocks++
	}
	for _, t := range hc.resolved.Types {
		if blocks > 0 {
			doc.WriteString("\n---\n\n")
		}
		hc.writeTypeBlock(&doc, t, hc.params, "")
		blocks++
	}
	namespaces := make([]string, 0, len(hc.resolved.Includes))
	for ns := range hc.resolved.Includes {
		namespaces = append(namespaces, ns)
	}
	sort.Strings(namespaces)
	for _, ns := range namespaces {
		if blocks > 0 {
			doc.WriteString("\n---\n\n")
		}
		hc.writeTypeBlock(&doc, hc.resolved.Includes[ns].Type, hc.includeParams[ns], ns)
		blocks++
	}
	return displayMarkdown(cmd, doc.String())
}

// writeTypeBlock renders one type's generated summary against the given
// param scope and appends its help/project.md. ns is the include namespace
// for include blocks ("" for main-type blocks) — the header names it.
func (hc *helpContext) writeTypeBlock(doc *bytes.Buffer, t *projecttype.ProjectType, params map[string]string, ns string) {
	p := hc.project
	vars := hc.varsForScope(t, params)
	if ns != "" {
		fmt.Fprintf(doc, "# %s (include %s: %s@%d)\n\n", p.Ref(), ns, t.Name, t.Version)
	} else {
		fmt.Fprintf(doc, "# %s (type %s@%d)\n\n", p.Ref(), t.Name, t.Version)
	}
	if t.Description != "" {
		fmt.Fprintf(doc, "%s\n\n", t.Description)
	}
	workingDir := string(t.WorkingDir)
	if t.WorkingDir == "" {
		workingDir = string(projecttype.WorkingDirProject)
	}
	if m := p.Manifest.WorkingDir; m != "" {
		fmt.Fprintf(doc, "- working_dir: `%s` (manifest overrides the type's `%s`)\n", m, workingDir)
	} else {
		fmt.Fprintf(doc, "- working_dir: `%s`\n", workingDir)
	}
	fmt.Fprintf(doc, "- tools: %s\n\n", strings.Join(projecttype.ToolNames(t.Tools), ", "))

	doc.WriteString("## Template vars\n\n")
	doc.WriteString(markdownVarsTable(vars, t))

	if len(t.Environment) > 0 {
		doc.WriteString("\n## Environment\n\n```sh\n")
		for _, key := range sortedStringKeys(t.Environment) {
			value, err := projecttype.RenderTemplate(t.Environment[key], vars)
			if err != nil {
				value = t.Environment[key]
			}
			fmt.Fprintf(doc, "%s=%s\n", key, value)
		}
		doc.WriteString("```\n")
	}

	doc.WriteString("\n---\n\n")
	doc.WriteString(helpFile(hc.resolved.Dirs[refOf(t)], "project"))
}

// showTargetHelp composes and displays the target-level help document: the
// target's rendered steps (the command that actually runs), the vars those
// steps reference, then the OWNING type's help/<target>.md (a note replaces
// the file when the type ships none). The header names the owning type's ref
// when the project composes several types.
func (rc *repoContext) showTargetHelp(cmd *cobra.Command, p discovery.Project, targetName string) error {
	hc, err := rc.helpContext(p)
	if err != nil {
		return err
	}
	rt := hc.resolved
	owner, ok := rt.ByTarget[targetName]
	if !ok {
		return fmt.Errorf("project %q (%s) has no target %q (targets: %s)",
			p.Manifest.Name, rt.TypeLabel(), targetName, strings.Join(sortedKeys(rt.ByTarget), ", "))
	}
	target := owner.Targets[targetName]
	ns := rt.IncludeNamespace(targetName)
	vars := hc.varsFor(owner)
	if ns != "" {
		vars = hc.varsForScope(owner, hc.includeParams[ns])
	}

	var doc bytes.Buffer
	fmt.Fprintf(&doc, "# %s:%s", p.Ref(), targetName)
	if ns != "" {
		fmt.Fprintf(&doc, " (include %s: %s@%d)", ns, owner.Name, owner.Version)
	} else if len(rt.Types) > 1 {
		fmt.Fprintf(&doc, " (type %s@%d)", owner.Name, owner.Version)
	}
	doc.WriteString("\n\n")
	if target.Description != "" {
		fmt.Fprintf(&doc, "%s\n\n", target.Description)
	}

	doc.WriteString("## Steps\n\n```sh\n")
	referenced := map[string]bool{}
	for _, step := range target.Steps {
		for _, name := range templateRefs(step) {
			referenced[name] = true
		}
		rendered, err := projecttype.RenderTemplate(step, vars)
		if err != nil {
			return fmt.Errorf("project %q target %q: rendering step: %w", p.Manifest.Name, targetName, err)
		}
		fmt.Fprintf(&doc, "%s\n", rendered)
	}
	doc.WriteString("```\n")

	var used []string
	for name := range referenced {
		used = append(used, name)
	}
	sort.Strings(used)
	if len(used) > 0 {
		doc.WriteString("\n## Vars used\n\n")
		for _, name := range used {
			value, ok := vars[name]
			if !ok {
				value = "<unset>"
			}
			fmt.Fprintf(&doc, "- `%s` = %s\n", name, value)
		}
	}

	doc.WriteString("\n---\n\n")
	// The type ships help/<target>.md under its OWN (unprefixed) target
	// name; strip the include namespace for the lookup.
	helpName := targetName
	if ns != "" {
		helpName = strings.TrimPrefix(targetName, ns+".")
	}
	doc.WriteString(helpFile(rt.Dirs[refOf(owner)], helpName))
	return displayMarkdown(cmd, doc.String())
}

// helpFile returns the contents of one help/<name>.md shipped inside the
// installed type directory typeDir, or a note when the type carries no such
// file — the generated content above always stands alone.
func helpFile(typeDir, name string) string {
	path := filepath.Join(typeDir, "help", name+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("_This type ships no help/%s.md — the summary above is the help._\n", name)
	}
	return strings.TrimRight(string(data), "\n") + "\n"
}

// markdownVarsTable renders the rendering context as a markdown table: type
// params (with descriptions) first, then the computed SMITH_* vars.
func markdownVarsTable(vars map[string]string, t *projecttype.ProjectType) string {
	var b strings.Builder
	b.WriteString("| var | value |\n|---|---|\n")
	for _, key := range sortedStringKeysParams(t.Params) {
		value := vars[key]
		if desc := t.Params[key].Description; desc != "" {
			value += " — " + desc
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", key, value)
	}
	for _, key := range targetrun.ReservedTemplateVars {
		fmt.Fprintf(&b, "| `%s` | %s |\n", key, vars[key])
	}
	return b.String()
}

var templateRefPattern = regexp.MustCompile(`\{\{-?\s*\.([a-zA-Z_][a-zA-Z0-9_]*)\s*-?\}\}`)

// templateRefs extracts the {{.var}} names one template references.
func templateRefs(text string) []string {
	var names []string
	for _, m := range templateRefPattern.FindAllStringSubmatch(text, -1) {
		names = append(names, m[1])
	}
	return names
}

// displayMarkdown shows one composed help document as two sequential
// stages: a markdown RENDERER (default: glow when on PATH) then a PAGER
// (default: $PAGER, then less -R, then more). Each stage resolves
// independently — $SMITH_MD_PAGER overrides the renderer, $SMITH_PAGER
// overrides the pager — and an empty stage is the identity (cat): no
// renderer means the pager gets raw markdown, no pager means the document
// goes straight to stdout. The stages are sequential (render into memory,
// then page it): help documents are small, and no two processes ever share
// the output writer.
func displayMarkdown(cmd *cobra.Command, doc string) error {
	renderer := os.Getenv("SMITH_MD_PAGER")
	if renderer == "" {
		if glowPath, err := lookPath("glow"); err == nil {
			renderer = glowPath
		}
	}
	pager := os.Getenv("SMITH_PAGER")
	if pager == "" {
		pager = os.Getenv("PAGER")
	}
	if pager == "" {
		if _, err := lookPath("less"); err == nil {
			pager = "less -R"
		} else if _, err := lookPath("more"); err == nil {
			pager = "more"
		}
	}

	if renderer != "" {
		r := exec.Command("sh", "-c", renderer)
		r.Stdin = strings.NewReader(doc)
		var buf bytes.Buffer
		r.Stdout = &buf
		r.Stderr = cmd.ErrOrStderr()
		if err := r.Run(); err != nil {
			return fmt.Errorf("renderer %q: %w", renderer, err)
		}
		doc = buf.String()
	}
	if pager == "" {
		fmt.Fprint(stdout(cmd), doc)
		return nil
	}
	page := exec.Command("sh", "-c", pager)
	page.Stdin = strings.NewReader(doc)
	page.Stdout = stdout(cmd)
	page.Stderr = cmd.ErrOrStderr()
	if err := page.Run(); err != nil {
		return fmt.Errorf("pager %q: %w", pager, err)
	}
	return nil
}
