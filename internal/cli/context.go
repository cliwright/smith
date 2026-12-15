package cli

// The context command prints the resolved, annotated effective environment
// for an addressed scope instead of running anything. It shares the run's
// resolution machinery — selector resolution, lock-verified types, param
// merging, dotenv loading, the overlay error policy — so what it prints is
// what a step would see. The os environment layer is deliberately excluded:
// `env` shows that, and context is about what smith contributes.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/dotenv"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/targetrun"
)

// envEntry is one annotated line of context output: a KEY=VALUE pair and
// the layer whose value wins.
type envEntry struct {
	kv     string
	source string
}

// smith context                      the repo-level view
// smith context libs/auth            one project's resolved environment
// smith context libs/auth test       one target's view
// smith context repo/schemas         an attachment's view
func newContextCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "context [<ns>/<name> | repo/<alias> [<target>]]",
		Short: "Print the resolved environment for a scope instead of running",
		Long: `Print the resolved, annotated environment a run would see — the
selector, the dotenv layers, type and manifest environment, and the
computed SMITH_* vars — with the layer each winning value came from.

Bare "smith context" shows the repo-level view; a namespaced project
reference (optionally with a target) shows that scope. Shares the run's
resolution machinery, so what it prints is what a step would see.`,
		Args:         cobra.RangeArgs(0, 2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runContext(cmd, args)
		},
	}
}

func runContext(cmd *cobra.Command, args []string) error {
	grammar, passthrough := splitPassthrough(cmd, args)
	args = grammar
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	rc.cliArgs = joinPassthrough(passthrough)
	if len(args) == 0 {
		return rc.printRepoContext(cmd)
	}
	p, ok := projectByRef(rc.allProjects(), args[0])
	if !ok {
		return fmt.Errorf("unknown project %q (projects: %s — see \"smith list --projects\")",
			args[0], strings.Join(projectRefs(rc.allProjects()), ", "))
	}
	target := ""
	if len(args) == 2 {
		rt, err := rc.typeFor(p)
		if err != nil {
			return err
		}
		if _, ok := rt.ByTarget[args[1]]; !ok {
			return fmt.Errorf("project %q (%s) has no target %q (targets: %s)",
				p.Ref(), rt.TypeLabel(), args[1], strings.Join(sortedKeys(rt.ByTarget), ", "))
		}
		target = args[1]
	}
	return rc.printProjectContext(cmd, p, target, false)
}

// resolveEnvOrigin determines the environment selector and where it came
// from ("--env", "$SMITH_ENV", or "repo.yml smith_env.default"). resolveEnv
// wraps it for callers that only need the value.
func (rc *repoContext) resolveEnvOrigin(cmd *cobra.Command) (value, origin string, err error) {
	if flag, _ := cmd.Flags().GetString("env"); flag != "" {
		if !dotenv.ValidName(flag) {
			return "", "", fmt.Errorf("--env %q is not %s", flag, dotenv.NamePatternDesc)
		}
		return flag, "--env", nil
	}
	if v := os.Getenv("SMITH_ENV"); v != "" {
		if !dotenv.ValidName(v) {
			return "", "", fmt.Errorf("$SMITH_ENV=%q is not %s (fix or unset it, or pass --env)", v, dotenv.NamePatternDesc)
		}
		return v, "$SMITH_ENV", nil
	}
	if d := rc.cfg.SmithEnv.Default; d != "" {
		return d, "repo.yml smith_env.default", nil
	}
	return "", "", nil
}

// resolveEnv determines the environment selector for this run; see
// resolveEnvOrigin for the full precedence.
func (rc *repoContext) resolveEnv(cmd *cobra.Command) (string, error) {
	value, _, err := rc.resolveEnvOrigin(cmd)
	return value, err
}

// printRepoContext is the bare `smith context` view: the resolved selector
// and the repo-level dotenv layers, listed literally (keys may repeat across
// base and overlay). No overlay-exists policy here: a project-level file may
// still satisfy a run — this view shows what the repo level actually holds.
func (rc *repoContext) printRepoContext(cmd *cobra.Command) error {
	out := stdout(cmd)
	env, origin, err := rc.resolveEnvOrigin(cmd)
	if err != nil {
		return err
	}
	var entries []envEntry
	if env != "" {
		entries = append(entries, envEntry{"SMITH_ENV=" + env, "selector (" + origin + ")"})
	}
	if rc.cfg.Dotenv {
		absRoot, err := filepath.Abs(rc.repoRoot)
		if err != nil {
			return fmt.Errorf("resolving repo root: %w", err)
		}
		layers, err := dotenv.LoadStack(absRoot, env, ".smith/repo.yml")
		if err != nil {
			return err
		}
		for _, layer := range layers {
			source := relPath(absRoot, layer.Path)
			for _, key := range sortedEnvKeys(layer.Vars) {
				entries = append(entries, envEntry{key + "=" + layer.Vars[key], source})
			}
		}
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "# no environment selected and repo dotenv is not enabled (set dotenv: true in .smith/repo.yml)")
		return nil
	}
	printEntries(out, entries)
	return nil
}

// printProjectContext prints one project's annotated effective environment;
// with header, prefixed by "# <ref> (<refs>)" — every declared type ref,
// comma-joined — for multi-project views.
func (rc *repoContext) printProjectContext(cmd *cobra.Command, p discovery.Project, target string, header bool) error {
	entries, err := rc.projectEnvEntries(cmd, p, target)
	if err != nil {
		return err
	}
	out := stdout(cmd)
	if header {
		fmt.Fprintf(out, "# %s (%s)\n", p.Ref(), p.Manifest.Types.String())
	}
	printEntries(out, entries)
	return nil
}

// projectEnvEntries assembles the annotated effective environment for one
// project: selector, dotenv layers (repo then project), each type's
// environment in declaration order (rendered with SMITH_TYPE_DIR bound to
// that type's own installed dir), and the manifest environment. Later layers
// overwrite earlier ones, and each key carries the source of its winning
// value. Attachment-aware: synthetic repo-dir projects skip the project
// dotenv level. The dotenv error policy matches a real run, including the
// no-overlay-anywhere error.
func (rc *repoContext) projectEnvEntries(cmd *cobra.Command, p discovery.Project, target string) ([]envEntry, error) {
	env, origin, err := rc.resolveEnvOrigin(cmd)
	if err != nil {
		return nil, err
	}
	rt, err := rc.typeFor(p)
	if err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(rc.repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving repo root: %w", err)
	}

	mergedParams, includeParams, err := targetrun.ResolveParams(absRoot, p, rt, rc.cliArgs)
	if err != nil {
		return nil, err
	}
	// A per-target view of a namespaced (include-owned) target shows the
	// include's param scope; every other view shows the main scope.
	ns := ""
	if target != "" {
		ns = rt.IncludeNamespace(target)
	}
	scopeParams := mergedParams
	if ns != "" {
		scopeParams = includeParams[ns]
	}
	// The rendering context for type/manifest environment values mirrors a
	// run: merged params plus the computed vars, with SMITH_TYPE_DIR bound
	// per type — the OWNING type's dir for a per-target view.
	contextFor := func(t *projecttype.ProjectType) map[string]string {
		context := make(map[string]string, len(scopeParams)+len(targetrun.ReservedTemplateVars))
		for key, value := range scopeParams {
			context[key] = value
		}
		for key, value := range targetrun.ComputedVars(absRoot, p, rt.Dirs[refOf(t)], rc.cliArgs) {
			context[key] = value
		}
		return context
	}
	targetOwner := (*projecttype.ProjectType)(nil)
	if target != "" {
		targetOwner = rt.ByTarget[target] // existence checked by the caller
	}
	renderEnv := func(vars map[string]string, context map[string]string) (map[string]string, error) {
		out := make(map[string]string, len(vars))
		for _, key := range sortedEnvKeys(vars) {
			rendered, err := projecttype.RenderTemplate(vars[key], context)
			if err != nil {
				return nil, fmt.Errorf("rendering %q: %w", key, err)
			}
			out[key] = rendered
		}
		return out, nil
	}

	effective := map[string]envEntry{}
	set := func(key, value, source string) {
		effective[key] = envEntry{kv: key + "=" + value, source: source}
	}

	if env != "" {
		set("SMITH_ENV", env, "selector ("+origin+")")
	}

	projEnabled := p.Manifest.Dotenv && p.Dir != "."
	overlays := 0
	if rc.cfg.Dotenv {
		layers, err := dotenv.LoadStack(absRoot, env, ".smith/repo.yml")
		if err != nil {
			return nil, err
		}
		overlays += dotenv.Overlays(layers)
		for _, layer := range layers {
			source := relPath(absRoot, layer.Path)
			for key, value := range layer.Vars {
				set(key, value, source)
			}
		}
	}
	if projEnabled {
		dir := filepath.Join(absRoot, filepath.FromSlash(p.Dir))
		layers, err := dotenv.LoadStack(dir, env, fmt.Sprintf("project %q (smith.yml)", p.Ref()))
		if err != nil {
			return nil, err
		}
		overlays += dotenv.Overlays(layers)
		for _, layer := range layers {
			source := relPath(absRoot, layer.Path)
			for key, value := range layer.Vars {
				set(key, value, source)
			}
		}
	}
	if env != "" && (rc.cfg.Dotenv || projEnabled) && overlays == 0 {
		return nil, dotenv.NoOverlayError(env)
	}

	if ns != "" {
		t := rt.Includes[ns].Type
		typeEnv, err := renderEnv(t.Environment, contextFor(t))
		if err != nil {
			return nil, fmt.Errorf("include %q type %s environment: %w", ns, refOf(t), err)
		}
		typeSource := fmt.Sprintf("include %q type %s environment", ns, refOf(t))
		for _, key := range sortedEnvKeys(typeEnv) {
			set(key, typeEnv[key], typeSource)
		}
		entryEnv, err := renderEnv(p.Manifest.Includes[ns].Environment, contextFor(t))
		if err != nil {
			return nil, fmt.Errorf("include %q environment: %w", ns, err)
		}
		for _, key := range sortedEnvKeys(entryEnv) {
			set(key, entryEnv[key], fmt.Sprintf("include %q environment", ns))
		}
	} else {
		for _, t := range rt.Types {
			typeEnv, err := renderEnv(t.Environment, contextFor(t))
			if err != nil {
				return nil, fmt.Errorf("type %s environment: %w", refOf(t), err)
			}
			typeSource := fmt.Sprintf("type %s environment", refOf(t))
			for _, key := range sortedEnvKeys(typeEnv) {
				set(key, typeEnv[key], typeSource)
			}
		}
	}
	manifestContext := contextFor(rt.Types[0])
	if targetOwner != nil {
		manifestContext = contextFor(targetOwner)
	}
	manifestEnv, err := renderEnv(p.Manifest.Environment, manifestContext)
	if err != nil {
		return nil, fmt.Errorf("manifest environment: %w", err)
	}
	for _, key := range sortedEnvKeys(manifestEnv) {
		set(key, manifestEnv[key], "manifest environment")
	}

	set("SMITH_REPO_ROOT", absRoot, "computed")
	set("SMITH_PROJECT", p.Manifest.Name, "computed")
	set("SMITH_NAMESPACE", p.Namespace, "computed")
	if target != "" {
		set("SMITH_TARGET", target, "computed")
	} else {
		set("SMITH_TARGET", "<per target>", "computed (set per run)")
	}
	set("SMITH_CLI_ARGS", rc.cliArgs, "computed (-- passthrough)")

	keys := make([]string, 0, len(effective))
	for key := range effective {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	entries := make([]envEntry, 0, len(keys))
	for _, key := range keys {
		entries = append(entries, effective[key])
	}
	return entries, nil
}

// printEntries writes entries as aligned, source-annotated KEY=VALUE lines.
func printEntries(out io.Writer, entries []envEntry) {
	width := 0
	for _, e := range entries {
		if len(e.kv) > width {
			width = len(e.kv)
		}
	}
	for _, e := range entries {
		fmt.Fprintf(out, "%-*s  # %s\n", width, e.kv, e.source)
	}
}

// relPath formats path relative to root when possible (dotenv display
// labels), falling back to the absolute path.
func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return path
	}
	return rel
}

func sortedEnvKeys(vars map[string]string) []string {
	keys := make([]string, 0, len(vars))
	for key := range vars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
