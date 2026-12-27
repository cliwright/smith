// Package targetrun builds and executes the make-style target graph: nodes
// are (project, target) pairs, edges are in-project type depends_on entries
// and cross-project manifest depends_on entries. Selection picks roots only;
// the transitive prerequisite closure always runs, each node at most once,
// in deterministic topological order. Execution is serial and fail-fast.
package targetrun

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cliwright/smith/internal/cache"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/dotenv"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/runner"
	"github.com/cliwright/smith/internal/term"
)

// Node is one unit of execution: a named target of a project, addressed by
// its canonical ref (<namespace>/<name>, or repo/<alias> for attachments).
type Node struct {
	Project string
	Target  string
}

func (n Node) String() string { return n.Project + ":" + n.Target }

// less orders nodes deterministically (project, then target).
func (n Node) less(o Node) bool {
	if n.Project != o.Project {
		return n.Project < o.Project
	}
	return n.Target < o.Target
}

// Resolved is a project's composed project types plus the ownership indexes
// the runner needs: SMITH_TYPE_DIR is the OWNING type's installed dir, per
// target (steps, environment) and per param (phase-A rendering), so identity
// is preserved rather than synthesized into one merged type.
type Resolved struct {
	Types    []*projecttype.ProjectType // main types, declaration order
	ByTarget map[string]*projecttype.ProjectType
	ByParam  map[string]*projecttype.ProjectType
	Dirs     map[string]string // "name@version" → absolute installed dir (.smith/types/<name>@v<N>)
	// Includes are the manifest's attached capability types by namespace.
	// Each include's Type is a prefixed copy (every target and depends_on
	// entry namespaced <ns>.<target>), and ByTarget maps those prefixed
	// names to it, so the graph machinery treats namespaced targets
	// uniformly. Params and environment stay unprefixed on the copy: an
	// include renders and runs in its own scope.
	Includes map[string]*Include
}

// Include is one namespaced attached type of a project.
type Include struct {
	Type *projecttype.ProjectType // prefixed copy; Name/Version unchanged
}

// IncludeNamespace returns the include namespace owning target, or "" when
// the target belongs to the main types. A namespace owns exactly the
// targets carrying its "<ns>." prefix; main-type dotted targets colliding
// with an include namespace are rejected at resolution, so the lookup is
// unambiguous.
func (rt *Resolved) IncludeNamespace(target string) string {
	if i := strings.IndexByte(target, '.'); i > 0 {
		if _, ok := rt.Includes[target[:i]]; ok {
			return target[:i]
		}
	}
	return ""
}

// ref is the canonical "name@version" form of a resolved type, keying Dirs.
func ref(t *projecttype.ProjectType) string {
	return t.Name + "@" + strconv.Itoa(t.Version)
}

// refs joins the declaration-order refs as "a@1, b@2" for messages.
func (rt *Resolved) refs() string {
	parts := make([]string, len(rt.Types))
	for i, t := range rt.Types {
		parts[i] = ref(t)
	}
	return strings.Join(parts, ", ")
}

// TypeLabel names the project's types for error messages: "type a@1" when
// the project lists one type, "types a@1, b@2" when it lists several.
func (rt *Resolved) TypeLabel() string {
	if len(rt.Types) == 1 {
		return "type " + ref(rt.Types[0])
	}
	return "types " + rt.refs()
}

// TypeFor resolves (and verifies) the project types of a discovered project.
// The CLI provides an implementation that checks each installed copy against
// the lock and composes the refs; the graph builder only needs the resulting
// Resolved.
type TypeFor func(p discovery.Project) (*Resolved, error)

// Runner is the subprocess seam Execute runs steps through.
type Runner interface {
	Run(ctx context.Context, opts runner.Options, name string, args ...string) error
}

// Plan is a built, topologically ordered target graph ready to execute.
type Plan struct {
	order    []Node
	resolved map[string]*Resolved         // by project ref
	dirs     map[string]string            // project ref → absolute project dir
	projects map[string]discovery.Project // by project ref
	params   map[string]map[string]string // project ref → merged main-type params
	edges    map[Node][]Node              // node → its in-run prerequisites
	// includeParams holds each project's per-namespace merged include
	// params (project ref → namespace → params); a namespaced target
	// renders against its owning include's scope, never the main params.
	includeParams map[string]map[string]map[string]string

	// Dotenv configuration, set by the caller before PrepareDotenv and
	// Execute. RepoDotenv mirrors the dotenv: key of .smith/repo.yml;
	// SmithEnv is the resolved environment selector ("" = none selected);
	// CliArgs is the shell-quoted join of the tokens after the first
	// standalone "--" ("" when absent). Neither affects graph shape — only
	// the step environment and rendering context.
	RepoDotenv bool
	SmithEnv   string
	CliArgs    string

	// Dirty-caching configuration, set by the caller before Execute. A nil
	// Cache disables caching entirely (no hashing happens); Force bypasses
	// cache reads (every node runs, ignoring closure and output checks) while
	// successful runs still record fresh entries. See
	// docs/specs/features/dirty-caching.md.
	Cache *cache.Store
	Force bool

	// Output configuration, set by the caller before Execute. Style carries
	// the terminal styling (zero value = plain output); Silent suppresses
	// the per-step "$ command" echo (headers, status lines, and step output
	// are unaffected).
	Style  term.Style
	Silent bool
	// Parallel caps concurrent node executions in Execute: <= 1 runs the
	// serial fail-fast loop with live stdio; > 1 runs a ready-set worker pool
	// with captured per-node output blocks (docs/specs/features/parallel-execution.md).
	Parallel int

	dotenvRepo     []string            // cached repo-level KEY=VALUE entries
	dotenvProjects map[string][]string // project name → cached project-level entries
}

// Order exposes the plan's nodes in execution order (prerequisites first).
func (p *Plan) Order() []Node { return p.order }

// TypeRefs returns the sorted, deduplicated union of the canonical
// "name@version" refs of every type the plan resolved across all its
// projects — roots and dependency-closure projects alike. It exists for
// the cli's trust gate, which checks one marker per ref; targetrun itself
// stays free of trust policy.
func (p *Plan) TypeRefs() []string {
	seen := map[string]bool{}
	for _, rt := range p.resolved {
		for ref := range rt.Dirs {
			seen[ref] = true
		}
	}
	refs := make([]string, 0, len(seen))
	for ref := range seen {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	return refs
}

// ReservedTemplateVars are the smith-computed template variables available
// in the rendering pipeline: uppercase keys, collision-free with params by
// construction (the param key pattern is lowercase-only). SMITH_TARGET,
// SMITH_ENV, and SMITH_PAGER are deliberately NOT here — they are
// subprocess-env-only runtime selectors, since manifests and params are
// neither target- nor run-scoped. SMITH_CLI_ARGS IS here (and also exported
// to the step env): the passthrough tokens are invocation-scoped but known
// at parse time, so types may template it unconditionally — it is always
// defined, "" when no "--" was given.
var ReservedTemplateVars = []string{"SMITH_REPO_ROOT", "SMITH_PROJECT", "SMITH_NAMESPACE", "SMITH_PROJECT_DIR", "SMITH_TYPE_DIR", "SMITH_CLI_ARGS"}

// ComputedVars builds the reserved template context for one project: the
// bare project name (SMITH_PROJECT — unambiguous inside the project's own
// run) and its namespace (SMITH_NAMESPACE) come from the discovered project;
// typeDir is the absolute installed directory of the project's type
// (.smith/types <name>@v<N>), the anchor for type-shipped scripts and help;
// cliArgs is the shell-quoted "--" passthrough ("" when absent).
func ComputedVars(absRoot string, p discovery.Project, typeDir, cliArgs string) map[string]string {
	return map[string]string{
		"SMITH_REPO_ROOT":   absRoot,
		"SMITH_PROJECT":     p.Manifest.Name,
		"SMITH_NAMESPACE":   p.Namespace,
		"SMITH_PROJECT_DIR": filepath.Join(absRoot, filepath.FromSlash(p.Dir)),
		"SMITH_TYPE_DIR":    typeDir,
		"SMITH_CLI_ARGS":    cliArgs,
	}
}

var missingKeyPattern = regexp.MustCompile(`map has no entry for key "([^"]+)"`)

// phaseAError classifies a failed phase-A render (manifest param value
// against computed vars only): referencing another param gets the dedicated
// message, an unknown var a naming one, anything else the raw error with
// project/key/type context.
func phaseAError(p discovery.Project, t *projecttype.ProjectType, key string, err error) error {
	where := fmt.Sprintf("project %q (type %s@%d) param %q", p.Ref(), t.Name, t.Version, key)
	if m := missingKeyPattern.FindStringSubmatch(err.Error()); m != nil {
		missing := m[1]
		if _, declared := t.Params[missing]; declared {
			return fmt.Errorf("%s: param values may reference computed vars (SMITH_*) only, not other params (references %q)", where, missing)
		}
		return fmt.Errorf("%s: unknown var %q; param values may reference computed vars (%s) only",
			where, missing, strings.Join(ReservedTemplateVars, ", "))
	}
	return fmt.Errorf("%s: %w", where, err)
}

// ResolveParams merges type defaults with rendered manifest overrides for one
// project, for the main types and for each include in its own scope.
// Defaults merge across rt.Types in declaration order (param keys are
// disjoint by composition); each include's defaults stay in that include's
// returned map, keyed by namespace. Phase A (strict): manifest param values
// render against the computed vars ONLY — a value referencing another param
// is a hard error naming project, key, and type. A manifest param no main
// type declares is likewise a hard error naming the project's types, and an
// include override its included type does not declare is a hard error
// naming the namespace; each value renders with SMITH_TYPE_DIR bound to the
// OWNING type's installed dir. cliArgs is the invocation's "--" passthrough
// ("" when absent). Exported for the --context and help views, which
// resolve a single project without building a graph.
func ResolveParams(absRoot string, p discovery.Project, rt *Resolved, cliArgs string) (map[string]string, map[string]map[string]string, error) {
	merged := map[string]string{}
	for _, t := range rt.Types {
		for key, def := range t.Defaults() {
			merged[key] = def
		}
	}
	keys := make([]string, 0, len(p.Manifest.Params))
	for key := range p.Manifest.Params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		owner, declared := rt.ByParam[key]
		if !declared {
			return nil, nil, fmt.Errorf("project %q (%s) sets param %q, which the type does not declare",
				p.Ref(), rt.TypeLabel(), key)
		}
		rendered, err := projecttype.RenderTemplate(p.Manifest.Params[key], ComputedVars(absRoot, p, rt.Dirs[ref(owner)], cliArgs))
		if err != nil {
			return nil, nil, phaseAError(p, owner, key, err)
		}
		merged[key] = rendered
	}

	namespaces := make([]string, 0, len(rt.Includes))
	for ns := range rt.Includes {
		namespaces = append(namespaces, ns)
	}
	sort.Strings(namespaces)
	includes := make(map[string]map[string]string, len(namespaces))
	for _, ns := range namespaces {
		t := rt.Includes[ns].Type
		scoped := t.Defaults()
		entry := p.Manifest.Includes[ns]
		overrides := make([]string, 0, len(entry.Params))
		for key := range entry.Params {
			overrides = append(overrides, key)
		}
		sort.Strings(overrides)
		for _, key := range overrides {
			if _, declared := t.Params[key]; !declared {
				return nil, nil, fmt.Errorf("project %q include %q (type %s) sets param %q, which the type does not declare",
					p.Ref(), ns, ref(t), key)
			}
			rendered, err := projecttype.RenderTemplate(entry.Params[key], ComputedVars(absRoot, p, rt.Dirs[ref(t)], cliArgs))
			if err != nil {
				return nil, nil, phaseAError(p, t, key, err)
			}
			scoped[key] = rendered
		}
		includes[ns] = scoped
	}
	return merged, includes, nil
}

// Build computes the transitive prerequisite closure of roots and returns it
// in topological order. Every referenced (project, target) node must be
// declared by one of its project's types — a dangling target, including one
// named by a manifest depends_on entry, is a hard error naming project,
// target, and type. repoRoot scopes the reserved template vars
// (SMITH_REPO_ROOT, SMITH_PROJECT, SMITH_PROJECT_DIR); the installed type
// dirs (SMITH_TYPE_DIR) ride along in Resolved. cliArgs is the invocation's
// "--" passthrough ("" when absent), needed here because phase-A param
// rendering happens at Build time.
func Build(projects []discovery.Project, typeFor TypeFor, roots []Node, repoRoot, cliArgs string) (*Plan, error) {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving repo root: %w", err)
	}

	byName := make(map[string]discovery.Project, len(projects))
	for _, p := range projects {
		byName[p.Ref()] = p
	}

	resolved := map[string]*Resolved{}
	params := map[string]map[string]string{}
	includeParams := map[string]map[string]map[string]string{}

	resolve := func(name string) (*Resolved, error) {
		if rt, ok := resolved[name]; ok {
			return rt, nil
		}
		p, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("project %q is not part of this repository", name)
		}
		rt, err := typeFor(p)
		if err != nil {
			return nil, err
		}
		for target := range p.Manifest.Cache {
			if _, ok := rt.ByTarget[target]; !ok {
				return nil, fmt.Errorf("project %q: cache names target %q, but the composed types declare no such target (targets: %s)",
					p.Ref(), target, strings.Join(sortedTargetNames(rt.ByTarget), ", "))
			}
		}
		resolved[name] = rt
		merged, includes, err := ResolveParams(absRoot, p, rt, cliArgs)
		if err != nil {
			return nil, err
		}
		params[name] = merged
		includeParams[name] = includes
		return rt, nil
	}

	// prereqs computes the edges feeding node n: in-project depends_on walked
	// on the OWNING type of n.Target only (cross-type wiring is rejected at
	// composition), plus manifest depends_on entries whose "before" list
	// contains n.Target. A manifest entry may name a project or a repo
	// attachment (its repo_targets alias — the attachment's synthetic
	// manifest carries the alias as its name, so both resolve through the
	// same project map).
	prereqs := func(n Node) ([]Node, error) {
		rt, err := resolve(n.Project)
		if err != nil {
			return nil, err
		}
		owner, ok := rt.ByTarget[n.Target]
		if !ok {
			return nil, fmt.Errorf("project %q (%s) has no target %q", n.Project, rt.TypeLabel(), n.Target)
		}
		var pre []Node
		for _, depTarget := range owner.DependsOn[n.Target] {
			if _, ok := owner.Targets[depTarget]; !ok {
				return nil, fmt.Errorf("type %s of project %q depends on target %q before %q, but %q is not a declared target",
					ref(owner), n.Project, depTarget, n.Target, depTarget)
			}
			pre = append(pre, Node{n.Project, depTarget})
		}
		p := byName[n.Project]
		for _, d := range p.Manifest.DependsOn {
			drt, err := resolve(d.Name())
			if err != nil {
				return nil, err
			}
			if !contains(d.Before, n.Target) {
				continue
			}
			for _, depTarget := range d.Targets {
				if _, ok := drt.ByTarget[depTarget]; !ok {
					return nil, fmt.Errorf("manifest of project %q depends on %q with target %q, but %q (%s) declares no such target",
						n.Project, d.Name(), depTarget, d.Name(), drt.TypeLabel())
				}
				pre = append(pre, Node{d.Name(), depTarget})
			}
		}
		sort.Slice(pre, func(i, j int) bool { return pre[i].less(pre[j]) })
		return pre, nil
	}

	plan := &Plan{
		resolved:      resolved,
		dirs:          map[string]string{},
		projects:      byName,
		params:        params,
		includeParams: includeParams,
		edges:         map[Node][]Node{},
	}
	const (
		white = iota // unvisited
		grey         // on the current DFS stack
		black        // done
	)
	color := map[Node]int{}
	var stack []Node

	var visit func(n Node) error
	visit = func(n Node) error {
		switch color[n] {
		case black:
			return nil
		case grey:
			start := 0
			for i, s := range stack {
				if s == n {
					start = i
					break
				}
			}
			cycle := append(append([]Node{}, stack[start:]...), n)
			parts := make([]string, len(cycle))
			for i, c := range cycle {
				parts[i] = c.String()
			}
			return fmt.Errorf("dependency cycle: %s", strings.Join(parts, " -> "))
		}
		color[n] = grey
		stack = append(stack, n)
		pre, err := prereqs(n)
		if err != nil {
			return err
		}
		plan.edges[n] = pre
		for _, p := range pre {
			if err := visit(p); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		plan.order = append(plan.order, n)
		return nil
	}

	for _, root := range roots {
		if _, ok := byName[root.Project]; !ok {
			return nil, fmt.Errorf("project %q is not part of this repository", root.Project)
		}
		if err := visit(root); err != nil {
			return nil, err
		}
	}
	for _, p := range projects {
		plan.dirs[p.Ref()] = p.Dir
	}
	return plan, nil
}

// PrepareDotenv loads the dotenv layers for everything the plan will run and
// caches them for stepEnv, failing loudly before any step runs. Per enabled
// level — the repo (dotenv: in .smith/repo.yml) and then each involved
// project (dotenv: in its smith.yml) — the files dotenv/.env and the selected
// environment's overlay dotenv/.<env>.env load when present (missing files
// are skipped, never an error — ADR 0004), the overlay winning per key within
// that level. A level that did not opt in contributes nothing. When an
// environment is selected but no overlay exists at any enabled level, that is
// a hard error — the selector promised a file.
//
// With the layers loaded, PrepareDotenv also verifies each involved project's
// required.env (ADR 0005, ADR 0006): every variable the manifest or the
// project's types require must be provided by the outside world — the shell
// environment or the dotenv layers — so dotenv files can satisfy
// requirements; all misses aggregate into one error before anything builds.
func (p *Plan) PrepareDotenv(repoRoot string) error {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolving repo root: %w", err)
	}
	p.dotenvRepo = nil
	p.dotenvProjects = map[string][]string{}
	overlays := 0
	enabled := false

	// loadLevel loads one opt-in level via dotenv.LoadStack and flattens its
	// layers into sorted KEY=VALUE entries (base first, overlay winning).
	loadLevel := func(dir string, optedIn bool) ([]string, error) {
		if !optedIn {
			return nil, nil
		}
		enabled = true
		layers, err := dotenv.LoadStack(dir, p.SmithEnv)
		if err != nil {
			return nil, err
		}
		overlays += dotenv.Overlays(layers)
		merged := map[string]string{}
		for _, layer := range layers {
			merged = dotenv.Merge(merged, layer.Vars)
		}
		return dotenv.Entries(merged), nil
	}

	entries, err := loadLevel(absRoot, p.RepoDotenv)
	if err != nil {
		return err
	}
	p.dotenvRepo = entries

	involved := map[string]bool{}
	for _, n := range p.order {
		involved[n.Project] = true
	}
	names := make([]string, 0, len(involved))
	for name := range involved {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !p.projects[name].Manifest.Dotenv {
			continue
		}
		dir := absRoot
		if p.dirs[name] != "." {
			dir = filepath.Join(absRoot, filepath.FromSlash(p.dirs[name]))
		}
		entries, err := loadLevel(dir, true)
		if err != nil {
			return err
		}
		p.dotenvProjects[name] = entries
	}

	if p.SmithEnv != "" && enabled && overlays == 0 {
		return dotenv.NoOverlayError(p.SmithEnv)
	}
	return p.checkRequiredEnv(names)
}

// RequiredEnvVar is one environment variable a project requires, with the
// source that declared it: "smith.yml" for the manifest's required block,
// "type <name>@<version>" for a project type's.
type RequiredEnvVar struct {
	Name        string
	Description string
	Source      string
}

// RequiredEnv merges a project's required environment declarations into one
// deduplicated list: the manifest's required.env first (its project-specific
// wording wins when a type also requires the variable), then each main type
// in declaration order, then each include by namespace. A variable any
// source declares is required; two types needing the same variable is not a
// conflict (unlike environment keys, requiring sets nothing). rt may be nil
// (degraded callers) — the manifest's declarations still apply.
func RequiredEnv(p discovery.Project, rt *Resolved) []RequiredEnvVar {
	var out []RequiredEnvVar
	seen := map[string]bool{}
	add := func(name, description, source string) {
		if seen[name] {
			return
		}
		seen[name] = true
		out = append(out, RequiredEnvVar{Name: name, Description: description, Source: source})
	}
	for _, e := range p.Manifest.Required.Env {
		add(e.Name, e.Description, "smith.yml")
	}
	addType := func(t *projecttype.ProjectType) {
		if t.Required == nil {
			return
		}
		source := fmt.Sprintf("type %s@%d", t.Name, t.Version)
		for _, e := range t.Required.Env {
			add(e.Name, e.Description, source)
		}
	}
	if rt != nil {
		for _, t := range rt.Types {
			addType(t)
		}
		namespaces := make([]string, 0, len(rt.Includes))
		for ns := range rt.Includes {
			namespaces = append(namespaces, ns)
		}
		sort.Strings(namespaces)
		for _, ns := range namespaces {
			addType(rt.Includes[ns].Type)
		}
	}
	return out
}

// checkRequiredEnv verifies that every environment variable an involved
// project requires (required.env — manifest and type declarations merged)
// is provided by the outside world: the shell environment plus the dotenv
// layers loaded above (repo, then project — per project). Runs after the
// dotenv load so dotenv files can satisfy requirements; smith's own config
// layers (type and manifest environment) never satisfy one — anything
// config can set, config should just set. All misses aggregate into one
// error naming project, variable, and description. names is the sorted
// involved-project list PrepareDotenv already computed.
func (p *Plan) checkRequiredEnv(names []string) error {
	var misses []string
	for _, name := range names {
		required := RequiredEnv(p.projects[name], p.resolved[name])
		if len(required) == 0 {
			continue
		}
		for _, e := range requiredEnvMissing(required, p.dotenvRepo, p.dotenvProjects[name]) {
			line := fmt.Sprintf("  %s (%s) requires $%s", name, e.Source, e.Name)
			if e.Description != "" {
				line += " — " + e.Description
			}
			misses = append(misses, line)
		}
	}
	if len(misses) == 0 {
		return nil
	}
	return fmt.Errorf("missing required environment:\n%s\nset these in a dotenv file or your shell/CI environment",
		strings.Join(misses, "\n"))
}

// requiredEnvMissing returns the required entries not provided by the shell
// environment or any of the given dotenv layer entry lists (sorted KEY=VALUE
// strings, as cached by loadLevel). A set-but-empty variable counts as
// provided.
func requiredEnvMissing(required []RequiredEnvVar, layers ...[]string) []RequiredEnvVar {
	provided := map[string]bool{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		provided[key] = true
	}
	for _, entries := range layers {
		for _, entry := range entries {
			key, _, _ := strings.Cut(entry, "=")
			provided[key] = true
		}
	}
	var missing []RequiredEnvVar
	for _, e := range required {
		if !provided[e.Name] {
			missing = append(missing, e)
		}
	}
	return missing
}

// Stats is what one Execute did: how many nodes ran their steps, how many
// were skipped as cached, and the total wall time of the run (cached nodes
// contribute ~zero).
type Stats struct {
	Ran      int
	Cached   int
	Duration time.Duration
}

// Execute runs the plan according to p.Parallel: <= 1 runs serially and
// fail-fast (the first failing step aborts the run immediately, live stdio,
// deterministic topological output); > 1 runs a ready-set worker pool with
// captured per-node output blocks and drain-on-failure semantics
// (docs/specs/features/parallel-execution.md). Errors name
// "project: target" and the exit status (via the runner). Each step runs as
// `sh -c <step>` in the project's directory — or the repo root when the
// OWNING type sets working_dir: repo, unless the manifest overrides it
// (manifest working_dir wins over the type's; composed types must agree on
// working_dir). Steps and environment values are Go templates over the
// merged params (type defaults <- manifest overrides).
// The step environment is, lowest to highest precedence: the process
// environment; the dotenv layers cached by PrepareDotenv (repo dotenv/.env,
// repo dotenv/.<env>.env, project dotenv/.env, project dotenv/.<env>.env);
// each type's environment in declaration order; the manifest's environment;
// then the computed SMITH_REPO_ROOT / SMITH_PROJECT / SMITH_TARGET /
// SMITH_TYPE_DIR (the OWNING type's installed dir), plus SMITH_ENV when an
// environment is selected (appended last, so nothing can shadow them).
// Namespaced (include-owned) targets render and run in their include's
// scope instead: its own merged params, its own environment layers
// (included type, then the include entry's overrides), its own working_dir.
//
// Output: a header per node ("==> project:target", dim " (cached)" when
// skipped), a green "$ <step>" echo before each step (suppressed when
// p.Silent), and a per-node status line with its duration (green "✓" on
// success, red "✗" on failure). Stats carry the counts; the caller renders
// the end-of-run summary.
//
// Dirty caching (docs/specs/features/dirty-caching.md): when p.Cache is
// non-nil and the manifest does not set cache[target] to false, a node whose
// owning target declares inputs is skipped when its closure hash (input
// contents + rendered steps + smith-controlled environment + prerequisite
// closure hashes) matches the hash stored by its last successful run — and,
// if the target declares generates, every generates glob still matches a
// file and their combined content hash matches the stored output hash.
// Force bypasses the read (everything runs) but successful runs still
// record fresh entries. Targets without inputs, and targets opted out in
// manifest cache, are always dirty; their closure hashes still feed
// dependents. Only successful nodes record; an aborted run still persists
// the entries of the nodes that succeeded before the failure.
func (p *Plan) Execute(ctx context.Context, r Runner, repoRoot string, out io.Writer) (Stats, error) {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return Stats{}, fmt.Errorf("resolving repo root: %w", err)
	}
	started := time.Now()
	var stats Stats
	if p.Parallel > 1 {
		stats, err = p.executeParallel(ctx, r, absRoot, out)
	} else {
		stats, err = p.executeSerial(ctx, r, absRoot, out)
	}
	stats.Duration = time.Since(started)
	return stats, err
}

// nodeRun holds one node's rendered steps, environment layers, directories,
// and cacheability — everything needed to run it or decide its cache hit.
type nodeRun struct {
	steps      []string
	layers     []string
	dir        string
	projectDir string
	generates  []string
	cacheable  bool
}

// prepareNode renders one node's steps and environment layers and computes
// its working directory, project directory (input/output base), and
// cacheability. Pure over Plan fields: touches no shared mutable state.
func (p *Plan) prepareNode(n Node, absRoot string) (nodeRun, error) {
	rt := p.resolved[n.Project]
	t := rt.ByTarget[n.Target]
	tgt := t.Targets[n.Target]

	dir := absRoot
	workingDir := t.WorkingDir
	if m := p.projects[n.Project].Manifest.WorkingDir; m != "" {
		workingDir = projecttype.WorkingDir(m)
	}
	projectDir := filepath.Join(absRoot, filepath.FromSlash(p.dirs[n.Project]))
	if workingDir != projecttype.WorkingDirRepo {
		dir = projectDir
	}

	params := p.params[n.Project]
	if ns := rt.IncludeNamespace(n.Target); ns != "" {
		params = p.includeParams[n.Project][ns]
	}
	context := make(map[string]string, len(params)+len(ReservedTemplateVars))
	for key, value := range params {
		context[key] = value
	}
	for key, value := range ComputedVars(absRoot, p.projects[n.Project], rt.Dirs[ref(t)], p.CliArgs) {
		context[key] = value
	}

	var steps []string
	for _, step := range tgt.Steps {
		rendered, err := projecttype.RenderTemplate(step, context)
		if err != nil {
			return nodeRun{}, fmt.Errorf("%s: rendering step: %w", n, err)
		}
		steps = append(steps, rendered)
	}
	layers, err := p.stepLayers(n, rt, t, context)
	if err != nil {
		return nodeRun{}, fmt.Errorf("%s: building environment: %w", n, err)
	}
	return nodeRun{
		steps:      steps,
		layers:     layers,
		dir:        dir,
		projectDir: projectDir,
		generates:  tgt.Generates,
		cacheable:  p.Cache != nil && len(tgt.Inputs) > 0 && manifestCacheEnabled(p.projects[n.Project].Manifest.Cache, n.Target),
	}, nil
}

// computeClosure computes the node's closure hash from its input contents,
// rendered steps, smith-controlled environment, and its prerequisite closure
// hashes (chain[dep]). Returns "" when caching is disabled (p.Cache == nil).
func (p *Plan) computeClosure(n Node, nr nodeRun, absRoot string, chain map[Node]string) (string, error) {
	if p.Cache == nil {
		return "", nil
	}
	inputs := p.resolved[n.Project].ByTarget[n.Target].Targets[n.Target].Inputs
	fingerprint, err := p.fingerprint(n, nr.steps, nr.layers, absRoot, inputs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", n, err)
	}
	parts := []string{fingerprint}
	for _, dep := range p.edges[n] {
		parts = append(parts, chain[dep])
	}
	sort.Strings(parts[1:])
	return cache.Fingerprint(parts...), nil
}

// cacheHit reports whether a warm cache entry exists for n whose closure
// hash matches and whose generates outputs are all present and unchanged.
func (p *Plan) cacheHit(n Node, nr nodeRun, closure string) (bool, error) {
	if !nr.cacheable || p.Force {
		return false, nil
	}
	stored, ok := p.Cache.Get(n.String())
	if !ok || stored.Hash != closure {
		return false, nil
	}
	return outputsIntact(nr.projectDir, nr.generates, stored)
}

func outputsIntact(projectDir string, generates []string, stored cache.Entry) (bool, error) {
	if len(generates) == 0 {
		return true, nil
	}
	outHash, present, err := cache.HashOutputs(projectDir, generates)
	if err != nil {
		return false, err
	}
	return present && outHash == stored.Outputs, nil
}

// buildEntry builds the cache entry to record after a successful run of a
// cacheable node. If a generates pattern is unmatched, Outputs is left empty
// so the entry can never hit as a warm cache entry.
func buildEntry(projectDir string, generates []string, closure string) (cache.Entry, error) {
	entry := cache.Entry{Hash: closure}
	if len(generates) > 0 {
		outHash, present, err := cache.HashOutputs(projectDir, generates)
		if err != nil {
			return cache.Entry{}, err
		}
		if present {
			entry.Outputs = outHash
		}
	}
	return entry, nil
}

// executeSerial runs the plan in topological order with live stdio and
// immediate fail-fast — the original smith execution model.
func (p *Plan) executeSerial(ctx context.Context, r Runner, absRoot string, out io.Writer) (Stats, error) {
	var stats Stats
	chain := map[Node]string{} // closure hashes of processed nodes
	changed := false
	for _, n := range p.order {
		nr, err := p.prepareNode(n, absRoot)
		if err != nil {
			return stats, err
		}
		closure, err := p.computeClosure(n, nr, absRoot, chain)
		if err != nil {
			return stats, err
		}
		hit, err := p.cacheHit(n, nr, closure)
		if err != nil {
			return stats, fmt.Errorf("%s: %w", n, err)
		}
		if hit {
			fmt.Fprintf(out, "%s%s\n", p.Style.Header(fmt.Sprintf("==> %s", n)), p.Style.Dim(" (cached)"))
			chain[n] = closure
			stats.Cached++
			continue
		}

		fmt.Fprintf(out, "%s\n", p.Style.Header(fmt.Sprintf("==> %s", n)))
		env := append(os.Environ(), nr.layers...)
		nodeStart := time.Now()
		runErr := func() error {
			for _, step := range nr.steps {
				if !p.Silent {
					fmt.Fprintf(out, "%s\n", p.Style.Green("$ "+step))
				}
				opts := runner.Interactive()
				opts.Dir = nr.dir
				opts.Env = env
				if err := r.Run(ctx, opts, "sh", "-c", step); err != nil {
					return fmt.Errorf("%s: %w", n, err)
				}
			}
			return nil
		}()
		elapsed := time.Since(nodeStart)
		if runErr != nil {
			fmt.Fprintf(out, "%s\n", p.Style.BoldRed(fmt.Sprintf("✗ %s (%s)", n, term.FormatDuration(elapsed))))
			// Persist what succeeded before the abort; a save failure must
			// not mask the run error.
			if changed {
				_ = p.saveCache(absRoot)
			}
			return stats, runErr
		}
		fmt.Fprintf(out, "%s\n", p.Style.Green(fmt.Sprintf("✓ %s (%s)", n, term.FormatDuration(elapsed))))
		stats.Ran++
		if closure != "" {
			chain[n] = closure
		}
		if nr.cacheable {
			entry, err := buildEntry(nr.projectDir, nr.generates, closure)
			if err != nil {
				return stats, fmt.Errorf("%s: %w", n, err)
			}
			p.Cache.Put(n.String(), entry)
			changed = true
		}
	}
	if changed {
		if err := p.saveCache(absRoot); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// fingerprint builds the own-half of one node's closure hash: the content
// hash of the inputs matched under the project directory, the rendered
// steps, and the smith-controlled environment layers (the process
// environment is deliberately excluded — see the spec).
func (p *Plan) fingerprint(n Node, steps, layers []string, absRoot string, inputs []string) (string, error) {
	inputsHash := ""
	if len(inputs) > 0 {
		dir := filepath.Join(absRoot, filepath.FromSlash(p.dirs[n.Project]))
		h, err := cache.HashInputs(dir, inputs)
		if err != nil {
			return "", err
		}
		inputsHash = h
	}
	return cache.Fingerprint(inputsHash, strings.Join(steps, "\n"), strings.Join(layers, "\n")), nil
}

// saveCache persists the run's recorded hashes and keeps the cache
// gitignored. Called when at least one node recorded a hash this run.
func (p *Plan) saveCache(absRoot string) error {
	if err := p.Cache.Save(); err != nil {
		return err
	}
	if err := cache.EnsureGitignore(absRoot); err != nil {
		return fmt.Errorf("keeping %s gitignored: %w", cache.DirName, err)
	}
	return nil
}

// stepLayers builds the smith-controlled environment of one node, in
// precedence order: the dotenv layers cached by PrepareDotenv (repo, then
// project — see PrepareDotenv), then the type layers, then the rendered
// manifest environment, then the computed SMITH_* variables (appended last
// so they win), plus SMITH_ENV when an environment is selected. The type
// layers depend on ownership: a main target gets each main type's
// environment in declaration order (keys are disjoint by composition); a
// namespaced target gets ONLY its owning include's type environment followed
// by the include entry's environment — main-type environments never leak
// into an include's scope, nor the reverse. The manifest environment is
// project-wide and applies to both. SMITH_PROJECT_DIR is template-only and
// deliberately NOT exported here; SMITH_TYPE_DIR IS — a step shells out to
// $SMITH_TYPE_DIR/scripts/... and should not have to template it; it is the
// OWNING type's dir for this target. SMITH_CLI_ARGS is exported too AND is a
// template var (unlike SMITH_TARGET/SMITH_ENV, which are subprocess-env-
// only): always present, "" when no "--" passthrough was given. This is the
// hashable half of the step environment (the fingerprint excludes
// os.Environ); execution appends the layers after os.Environ().
func (p *Plan) stepLayers(n Node, rt *Resolved, t *projecttype.ProjectType, context map[string]string) ([]string, error) {
	env := append([]string{}, p.dotenvRepo...)
	if projectEntries, ok := p.dotenvProjects[n.Project]; ok {
		env = append(env, projectEntries...)
	}
	appendLayer := func(vars map[string]string) error {
		keys := make([]string, 0, len(vars))
		for key := range vars {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			rendered, err := projecttype.RenderTemplate(vars[key], context)
			if err != nil {
				return fmt.Errorf("rendering %q: %w", key, err)
			}
			env = append(env, key+"="+rendered)
		}
		return nil
	}
	if ns := rt.IncludeNamespace(n.Target); ns != "" {
		if err := appendLayer(rt.Includes[ns].Type.Environment); err != nil {
			return nil, fmt.Errorf("include %q type %s environment: %w", ns, ref(rt.Includes[ns].Type), err)
		}
		if err := appendLayer(p.projects[n.Project].Manifest.Includes[ns].Environment); err != nil {
			return nil, fmt.Errorf("include %q environment: %w", ns, err)
		}
	} else {
		for _, typ := range rt.Types {
			if err := appendLayer(typ.Environment); err != nil {
				return nil, fmt.Errorf("type %s environment: %w", ref(typ), err)
			}
		}
	}
	if err := appendLayer(p.projects[n.Project].Manifest.Environment); err != nil {
		return nil, fmt.Errorf("manifest environment: %w", err)
	}
	env = append(env,
		"SMITH_REPO_ROOT="+context["SMITH_REPO_ROOT"],
		"SMITH_PROJECT="+context["SMITH_PROJECT"],
		"SMITH_NAMESPACE="+context["SMITH_NAMESPACE"],
		"SMITH_TARGET="+n.Target,
		"SMITH_TYPE_DIR="+rt.Dirs[ref(t)],
		"SMITH_CLI_ARGS="+p.CliArgs,
	)
	if p.SmithEnv != "" {
		env = append(env, "SMITH_ENV="+p.SmithEnv)
	}
	return env, nil
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func manifestCacheEnabled(cache map[string]bool, target string) bool {
	enabled, ok := cache[target]
	return !ok || enabled
}

func sortedTargetNames(targets map[string]*projecttype.ProjectType) []string {
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
