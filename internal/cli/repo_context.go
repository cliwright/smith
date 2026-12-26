package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/cache"
	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/lock"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/runner"
	"github.com/cliwright/smith/internal/targetrun"
	"github.com/cliwright/smith/internal/term"
	"github.com/cliwright/smith/internal/trust"
	"github.com/cliwright/smith/internal/typeref"
	"github.com/cliwright/smith/internal/workflow"
)

// execRunner runs target steps; it is a variable so tests can substitute a
// recording fake (the default passes stdio through to the real terminal).
var execRunner targetrun.Runner = runner.Default

// repoContext is everything the repo-scoped commands need from the
// repository: config, discovered projects, workflows, attachments, and
// lazily resolved, lock-verified, composed project types.
type repoContext struct {
	repoRoot        string
	cfg             *config.RepoConfig
	projects        []discovery.Project  // sorted by Dir
	workflows       []*workflow.Workflow // sorted by name
	attachmentsList []discovery.Project  // synthetic manifests, sorted by alias
	lockFile        *lock.Lock
	types           map[string]*targetrun.Resolved // by project ref, resolved lazily
	// cliArgs is the invocation's "--" passthrough (shell-quoted join, ""
	// when absent), captured in dispatch and broadcast to every plan.
	cliArgs string
}

func loadRepoContext() (*repoContext, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("smith: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(filepath.Join(repoRoot, cacheDirName, repoYMLName))
	if err != nil {
		return nil, err
	}
	projects, err := discovery.FindProjects(repoRoot, cfg)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]bool, len(projects))
	for _, p := range projects {
		refs[p.Ref()] = true
	}
	// Workflows load eagerly (a broken workflow file is a load-time error for
	// every repo-scoped command, matching manifest behavior).
	workflows, err := workflow.LoadDir(filepath.Join(repoRoot, workflowsDirName), refs)
	if err != nil {
		return nil, err
	}
	rc := &repoContext{
		repoRoot:  repoRoot,
		cfg:       cfg,
		projects:  projects,
		workflows: workflows,
		types:     map[string]*targetrun.Resolved{},
	}
	// Attachments load eagerly too (a broken repo_targets entry is a
	// load-time error for every repo-scoped command).
	rc.attachmentsList, err = rc.buildAttachments()
	if err != nil {
		return nil, err
	}
	return rc, nil
}

// lock loads and caches .smith/lock.json. A missing lock is a hard error:
// nothing can run without chain of custody.
func (rc *repoContext) lock() (*lock.Lock, error) {
	if rc.lockFile != nil {
		return rc.lockFile, nil
	}
	lockPath := filepath.Join(rc.repoRoot, cacheDirName, lockJSONName)
	lk, err := lock.Load(lockPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no %s found; run smith sync", filepath.Join(cacheDirName, lockJSONName))
		}
		return nil, err
	}
	rc.lockFile = lk
	return lk, nil
}

// typeFor returns the composed project types of a discovered project,
// verifying each installed copy against the lock before use: the ingot must
// hash-match the pin and the unpacked tree must match the ingot. Missing,
// unpinned, or drifted types are hard errors pointing at smith sync; the
// refs must compose (disjoint targets/params/environment, agreeing
// working_dir, depends_on staying within each type) — a conflict is a hard
// error naming the project and the types. Manifest includes resolve the
// same way (lock pin, installed verification) into namespaced copies: every
// target of an included type is registered as <namespace>.<target>, and a
// namespace colliding with a main type's dotted target prefix is a hard
// error.
func (rc *repoContext) typeFor(p discovery.Project) (*targetrun.Resolved, error) {
	if rt, ok := rc.types[p.Ref()]; ok {
		return rt, nil
	}
	lk, err := rc.lock()
	if err != nil {
		return nil, err
	}
	loadType := func(ref typeref.TypeRef) (*projecttype.ProjectType, string, error) {
		pin, ok := lk.Types[ref.String()]
		if !ok {
			return nil, "", fmt.Errorf("type %s is not pinned in %s; run smith sync", ref, filepath.Join(cacheDirName, lockJSONName))
		}
		dir := rc.installedPath(ref)
		if _, err := os.Stat(dir); err != nil {
			return nil, "", fmt.Errorf("installed type %s is missing (%s); run smith sync", ref, dir)
		}
		if err := ingot.VerifyInstalled(dir, pin.Hash); err != nil {
			return nil, "", fmt.Errorf("type %s: %w", ref, err)
		}
		pt, err := projecttype.Load(filepath.Join(dir, "project-type.json"))
		if err != nil {
			return nil, "", fmt.Errorf("installed type %s: %w", ref, err)
		}
		return pt, dir, nil
	}
	rt := &targetrun.Resolved{Dirs: map[string]string{}}
	for _, ref := range p.Manifest.Types {
		pt, dir, err := loadType(ref)
		if err != nil {
			return nil, err
		}
		rt.Types = append(rt.Types, pt)
		rt.Dirs[ref.String()] = dir
	}
	byTarget, byParam, err := projecttype.Compose(rt.Types)
	if err != nil {
		return nil, fmt.Errorf("project %q: %w", p.Ref(), err)
	}
	rt.ByTarget, rt.ByParam = byTarget, byParam

	namespaces := make([]string, 0, len(p.Manifest.Includes))
	for ns := range p.Manifest.Includes {
		namespaces = append(namespaces, ns)
	}
	sort.Strings(namespaces)
	for _, ns := range namespaces {
		for target := range rt.ByTarget {
			if strings.HasPrefix(target, ns+".") {
				return nil, fmt.Errorf("project %q: include namespace %q collides with target %q declared by the main type(s); include namespaces are reserved prefixes",
					p.Ref(), ns, target)
			}
		}
		ref := p.Manifest.Includes[ns].Type
		pt, dir, err := loadType(ref)
		if err != nil {
			return nil, err
		}
		prefixed := projecttype.Prefixed(pt, ns)
		for target := range prefixed.Targets {
			rt.ByTarget[target] = prefixed
		}
		if rt.Includes == nil {
			rt.Includes = map[string]*targetrun.Include{}
		}
		rt.Includes[ns] = &targetrun.Include{Type: prefixed}
		rt.Dirs[ref.String()] = dir
	}
	if err := applyExclusions(p, rt); err != nil {
		return nil, err
	}
	if err := validateCacheTargets(p, rt); err != nil {
		return nil, err
	}
	rc.types[p.Ref()] = rt
	return rt, nil
}

// applyExclusions removes the manifest's exclude entries from the composed
// target set: an excluded target does not exist anywhere targets are named
// (runs, lists, help, workflows). Two hard errors protect the graph:
// excluding a target the composed types do not declare (a typo, or a stale
// entry after a type bump), and excluding one a kept target requires —
// either through the owning type's target wiring, or through a manifest
// depends_on "before" entry, which would become dead wiring.
func applyExclusions(p discovery.Project, rt *targetrun.Resolved) error {
	if len(p.Manifest.Exclude) == 0 {
		return nil
	}
	excluded := map[string]bool{}
	for _, name := range p.Manifest.Exclude {
		if excluded[name] {
			return fmt.Errorf("project %q: exclude lists %q twice", p.Ref(), name)
		}
		if _, ok := rt.ByTarget[name]; !ok {
			return fmt.Errorf("project %q: exclude lists %q, but the composed types declare no such target (targets: %s)",
				p.Ref(), name, strings.Join(sortedKeys(rt.ByTarget), ", "))
		}
		excluded[name] = true
		delete(rt.ByTarget, name)
	}

	// Type-level dangling wiring: no kept target may transitively require
	// an excluded one on its owning type's depends_on graph (composition
	// already confined that graph to the owning type).
	for target, owner := range rt.ByTarget {
		queue := []string{target}
		seen := map[string]bool{target: true}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, dep := range owner.DependsOn[cur] {
				if excluded[dep] {
					return fmt.Errorf("project %q: target %q requires the excluded target %q via the type's target wiring — keep it, or exclude %q too",
						p.Ref(), target, dep, target)
				}
				if !seen[dep] {
					seen[dep] = true
					queue = append(queue, dep)
				}
			}
		}
	}

	// Manifest-level dead wiring: a depends_on "before" entry naming an
	// excluded local target would never fire.
	for _, d := range p.Manifest.DependsOn {
		for _, before := range d.Before {
			if excluded[before] {
				return fmt.Errorf("project %q: dependency on %q runs before the excluded target %q — keep the target, or rewire the dependency",
					p.Ref(), d.Name(), before)
			}
		}
	}
	return nil
}

// validateCacheTargets rejects manifest cache keys naming targets the
// project does not have (typos, or targets removed by exclude), so a
// misspelled opt-out fails loudly instead of silently caching anyway.
func validateCacheTargets(p discovery.Project, rt *targetrun.Resolved) error {
	for _, name := range sortedKeys(p.Manifest.Cache) {
		if _, ok := rt.ByTarget[name]; !ok {
			return fmt.Errorf("project %q: cache names %q, but the project declares no such target (targets: %s)",
				p.Ref(), name, strings.Join(sortedKeys(rt.ByTarget), ", "))
		}
	}
	return nil
}

// typesDir is the repo-local install root for fetched project types:
// .smith/types. Types live inside the repo (checked in by default) so a
// clone builds without a sync step; the lock still pins every type's hash
// and load verifies the installed copy against it.
func typesDir(repoRoot string) string {
	return filepath.Join(repoRoot, cacheDirName, "types")
}

// installedPath resolves the repo-local installed directory of ref under
// .smith/types (<name>@v<N>).
func (rc *repoContext) installedPath(ref typeref.TypeRef) string {
	return filepath.Join(typesDir(rc.repoRoot), installRelDir(ref))
}

// refOf is the canonical "name@version" key under which one resolved type's
// installed directory lives in targetrun.Resolved.Dirs.
func refOf(t *projecttype.ProjectType) string {
	return typeref.TypeRef{Name: t.Name, Version: t.Version}.String()
}

// namespaces are the first path segments of the declared project_roots.
func (rc *repoContext) namespaces() []string {
	return namespacesOf(rc.cfg)
}

// namespacesOf returns the declared namespaces: the first path segments of
// the workspace project_roots, sorted.
func namespacesOf(cfg *config.RepoConfig) []string {
	seen := map[string]bool{}
	var ns []string
	for _, root := range cfg.Workspace.ProjectRoots {
		first := strings.Split(filepath.ToSlash(root.Path), "/")[0]
		if !seen[first] {
			seen[first] = true
			ns = append(ns, first)
		}
	}
	sort.Strings(ns)
	return ns
}

// projectsIn returns the projects under one namespace, sorted by name. A
// project sitting directly at the root dir belongs to that namespace too.
func (rc *repoContext) projectsIn(ns string) []discovery.Project {
	var out []discovery.Project
	for _, p := range rc.projects {
		if p.Namespace == ns {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.Name < out[j].Manifest.Name })
	return out
}

// projectByRef resolves a canonical <namespace>/<name> ref (or repo/<alias>
// for attachments) against the project set.
func projectByRef(projects []discovery.Project, ref string) (discovery.Project, bool) {
	for _, p := range projects {
		if p.Ref() == ref {
			return p, true
		}
	}
	return discovery.Project{}, false
}

func projectRefs(projects []discovery.Project) []string {
	refs := make([]string, len(projects))
	for i, p := range projects {
		refs[i] = p.Ref()
	}
	return refs
}

// attachmentManifest builds the synthetic manifest for one repo_targets
// alias: the repo root as its directory, the reserved "repo" namespace, the
// attachment type as its single ref (attachments stay single-type by
// design). The repo-config schema guarantees the type shape; a parse error
// is reported loudly anyway.
func attachmentManifest(alias string, rt config.RepoTarget) (*manifest.Manifest, error) {
	ref, err := typeref.Parse(rt.Type)
	if err != nil {
		return nil, fmt.Errorf("repo_targets.%s: %w", alias, err)
	}
	return &manifest.Manifest{
		Name:        alias,
		Types:       manifest.TypeRefs{ref},
		Params:      rt.Params,
		Environment: rt.Environment,
	}, nil
}

// buildAttachments models repo-level targets (repo_targets) as synthetic
// projects through attachmentsFor; loadRepoContext calls this once and
// caches the result.
func (rc *repoContext) buildAttachments() ([]discovery.Project, error) {
	return attachmentsFor(rc.cfg)
}

// attachmentsFor models repo-level targets (repo_targets) as synthetic
// projects: an in-memory manifest named by the alias with the repo root as
// its directory and the reserved "repo" namespace, routed through the
// ordinary targetrun machinery. Sorted by alias. A broken repo_targets
// entry is a load-time error.
func attachmentsFor(cfg *config.RepoConfig) ([]discovery.Project, error) {
	aliases := make([]string, 0, len(cfg.RepoTargets))
	for alias := range cfg.RepoTargets {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	out := make([]discovery.Project, 0, len(aliases))
	for _, alias := range aliases {
		m, err := attachmentManifest(alias, cfg.RepoTargets[alias])
		if err != nil {
			return nil, err
		}
		out = append(out, discovery.Project{Dir: ".", Namespace: "repo", Manifest: m})
	}
	return out, nil
}

// attachments returns the cached synthetic attachment manifests built at
// loadRepoContext time.
func (rc *repoContext) attachments() []discovery.Project {
	return rc.attachmentsList
}

// allProjects returns the discovered projects plus the attachment synthetic
// manifests. Root selection always uses the discovered projects, so
// attachments never join repo-wide or namespace-wide runs; they sit in the
// Build project set so a manifest depends_on entry with a repo key (the
// repo_targets alias, carried as repo/<alias>) resolves through the
// ordinary closure.
func (rc *repoContext) allProjects() []discovery.Project {
	if len(rc.attachmentsList) == 0 {
		return rc.projects
	}
	all := make([]discovery.Project, 0, len(rc.projects)+len(rc.attachmentsList))
	all = append(all, rc.projects...)
	return append(all, rc.attachmentsList...)
}

// executePlan runs a built plan: it gates on the trust model (every type
// the plan resolves must carry a valid trust marker, unless
// SMITH_AUTO_TRUST=1), resolves the environment selector, attaches the
// repo's dotenv opt-in, the dirty-cache store, the --force bypass, the
// --silent echo suppression, terminal styling for a TTY, and the
// invocation's "--" passthrough, preflights dotenv loading (a hard error
// before anything runs when a promised file is missing), and executes.
// On success it prints the end-of-run summary — ran/cached counts plus the
// caller's extras clauses (skip reports) and the duration. Every plan path
// (project runs, namespace/repo-wide runs, attachments, workflows) funnels
// through here.
func (rc *repoContext) executePlan(cmd *cobra.Command, plan *targetrun.Plan, extras ...string) error {
	if err := rc.requireTrust(plan); err != nil {
		return err
	}
	env, err := rc.resolveEnv(cmd)
	if err != nil {
		return err
	}
	store, err := cache.Load(cache.Path(rc.repoRoot))
	if err != nil {
		return err
	}
	force, err := cmd.Flags().GetBool("force")
	if err != nil {
		return err
	}
	silent, err := cmd.Flags().GetBool("silent")
	if err != nil {
		return err
	}
	plan.RepoDotenv = rc.cfg.Dotenv
	plan.SmithEnv = env
	plan.CliArgs = rc.cliArgs
	plan.Cache = store
	plan.Force = force
	plan.Silent = silent
	out := stdout(cmd)
	plan.Style = term.For(out)
	if err := plan.PrepareDotenv(rc.repoRoot); err != nil {
		return err
	}
	stats, err := plan.Execute(context.Background(), execRunner, rc.repoRoot, out)
	if err != nil {
		return err
	}
	parts := []string{fmt.Sprintf("ran %d", stats.Ran)}
	if stats.Cached > 0 {
		parts = append(parts, fmt.Sprintf("cached %d", stats.Cached))
	}
	parts = append(parts, extras...)
	fmt.Fprintf(out, "%s\n", plan.Style.Dim(fmt.Sprintf("%s — %s", strings.Join(parts, ", "), term.FormatDuration(stats.Duration))))
	return nil
}

// requireTrust is the execution gate: a plan whose types are not all
// trusted refuses to run, before anything executes. A type is trusted when
// its marker's hash matches the lock pin (custody was already verified
// while the plan resolved, so the pin IS the installed artifact's hash);
// a marker left over from different content reports Stale — trust means "I
// vetted THIS code", not a name. SMITH_AUTO_TRUST=1 short-circuits the
// gate; inspection commands never reach it.
func (rc *repoContext) requireTrust(plan *targetrun.Plan) error {
	if trust.Bypassed() {
		return nil
	}
	lk, err := rc.lock()
	if err != nil {
		return err
	}
	type untrusted struct {
		ref    string
		detail string
	}
	var bad []untrusted
	for _, refKey := range plan.TypeRefs() {
		// TypeRefs are the canonical keys typeFor verified against the
		// lock, so the pin lookup cannot miss; Parse cannot fail either.
		pin := lk.Types[refKey]
		ref, err := typeref.Parse(refKey)
		if err != nil {
			return fmt.Errorf("smith: trust: %w", err)
		}
		status, _, err := trust.Check(rc.repoRoot, ref, pin.Hash)
		if err != nil {
			return fmt.Errorf("smith: trust: %w", err)
		}
		switch status {
		case trust.Untrusted:
			bad = append(bad, untrusted{refKey,
				fmt.Sprintf("(untrusted — installed from %s)", registrySourceLabel(rc.cfg, pin.Registry))})
		case trust.Stale:
			bad = append(bad, untrusted{refKey,
				"(stale — content changed since it was trusted; re-vet and re-trust)"})
		}
	}
	if len(bad) == 0 {
		return nil
	}
	width := 0
	for _, b := range bad {
		if len(b.ref) > width {
			width = len(b.ref)
		}
	}
	lines := make([]string, len(bad))
	for i, b := range bad {
		lines[i] = fmt.Sprintf("  %-*s  %s", width, b.ref, b.detail)
	}
	return fmt.Errorf("smith: refusing to run: %d type(s) not trusted:\n%s\ninspect: smith help <ns> <name>   trust: smith trust <ref>   (or smith trust --all)",
		len(bad), strings.Join(lines, "\n"))
}

// registrySourceLabel names a pin's registry for gate messages:
// "registry \"cliwright\" via github" for git sources, "local registry
// \"local\"" for path sources — or just the quoted name when the registry
// is no longer configured.
func registrySourceLabel(cfg *config.RepoConfig, name string) string {
	for _, reg := range cfg.Registries {
		if reg.Name != name {
			continue
		}
		if reg.Types.Path != "" {
			return fmt.Sprintf("local registry %q", name)
		}
		if reg.Types.Index != "" {
			return fmt.Sprintf("registry %q via index (%s)", name, reg.Types.Index)
		}
		return fmt.Sprintf("registry %q via github", name)
	}
	return fmt.Sprintf("registry %q", name)
}

// warnParallel notes that --parallel is accepted but execution is serial.
func warnParallel(cmd *cobra.Command) {
	if n, err := cmd.Flags().GetInt("parallel"); err == nil && n > 1 {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: parallel execution not implemented yet; running serially")
	}
}

// sortedStringKeys sorts the keys of a string map (shared by the help,
// types, and context views and the test fixtures).
func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
