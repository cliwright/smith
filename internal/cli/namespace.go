package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	"github.com/cliwright/smith/internal/service"
	"github.com/cliwright/smith/internal/targetrun"
	"github.com/cliwright/smith/internal/term"
	"github.com/cliwright/smith/internal/trust"
	"github.com/cliwright/smith/internal/typeref"
)

// nsExecRunner runs target steps; it is a variable so tests can substitute a
// recording fake (the default passes stdio through to the real terminal).
var nsExecRunner targetrun.Runner = runner.Default

// repoContext is everything the namespace dispatcher needs from the
// repository: config, discovered projects, services, attachments, and
// lazily resolved, lock-verified, composed project types.
type repoContext struct {
	repoRoot        string
	cfg             *config.RepoConfig
	projects        []discovery.Project // sorted by Dir
	services        []*service.Service  // sorted by name
	attachmentsList []discovery.Project // synthetic manifests, sorted by alias
	lockFile        *lock.Lock
	types           map[string]*targetrun.Resolved // by project name, resolved lazily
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
	services, err := loadServices(repoRoot, cfg, projects)
	if err != nil {
		return nil, err
	}
	rc := &repoContext{
		repoRoot: repoRoot,
		cfg:      cfg,
		projects: projects,
		services: services,
		types:    map[string]*targetrun.Resolved{},
	}
	// Attachments load eagerly (a broken repo_targets entry is a load-time
	// error for every repo-scoped command, matching service files), and the
	// alias namespace is validated against discovered project names: crispy
	// addressing puts both in one address space.
	rc.attachmentsList, err = rc.buildAttachments()
	if err != nil {
		return nil, err
	}
	if err := validateAttachmentAliases(projects, rc.attachmentsList); err != nil {
		return nil, err
	}
	return rc, nil
}

// loadServices loads the service files from the repo's reserved services/
// project root, when such a root is declared. The root not existing on disk
// (or not being declared) means no services. Component references are
// validated against the discovered projects; a broken service file is a
// load-time error for every repo-scoped command, matching manifest behavior.
func loadServices(repoRoot string, cfg *config.RepoConfig, projects []discovery.Project) ([]*service.Service, error) {
	var services []*service.Service
	projectNames := make(map[string]bool, len(projects))
	for _, p := range projects {
		projectNames[p.Manifest.Name] = true
	}
	for _, root := range cfg.Workspace.ProjectRoots {
		if filepath.ToSlash(root.Path) != servicesRootName {
			continue
		}
		dir := filepath.Join(repoRoot, filepath.FromSlash(root.Path))
		loaded, err := service.LoadDir(dir, projectNames)
		if err != nil {
			return nil, err
		}
		services = append(services, loaded...)
	}
	return services, nil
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
	if rt, ok := rc.types[p.Manifest.Name]; ok {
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
		return nil, fmt.Errorf("project %q: %w", p.Manifest.Name, err)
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
					p.Manifest.Name, ns, target)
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
	rc.types[p.Manifest.Name] = rt
	return rt, nil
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
	seen := map[string]bool{}
	var ns []string
	for _, root := range rc.cfg.Workspace.ProjectRoots {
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
		if p.Dir == ns || strings.HasPrefix(p.Dir, ns+"/") {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.Name < out[j].Manifest.Name })
	return out
}

func projectByName(projects []discovery.Project, name string) (discovery.Project, bool) {
	for _, p := range projects {
		if p.Manifest.Name == name {
			return p, true
		}
	}
	return discovery.Project{}, false
}

func projectNames(projects []discovery.Project) []string {
	names := make([]string, len(projects))
	for i, p := range projects {
		names[i] = p.Manifest.Name
	}
	return names
}

// attachmentManifest builds the synthetic manifest for one repo_targets
// alias: the repo root as its directory, the attachment type as its single
// ref (attachments stay single-type by design). The repo-config schema
// guarantees the type shape; a parse error is reported loudly anyway.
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
// projects: an in-memory manifest named by the alias with the repo root as
// its directory, routed through the ordinary targetrun machinery. Sorted by
// alias. loadRepoContext calls this once and caches the result.
func (rc *repoContext) buildAttachments() ([]discovery.Project, error) {
	aliases := make([]string, 0, len(rc.cfg.RepoTargets))
	for alias := range rc.cfg.RepoTargets {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	out := make([]discovery.Project, 0, len(aliases))
	for _, alias := range aliases {
		m, err := attachmentManifest(alias, rc.cfg.RepoTargets[alias])
		if err != nil {
			return nil, err
		}
		out = append(out, discovery.Project{Dir: ".", Manifest: m})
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
// attachments never run on bare or namespace-wide invocations; they sit in
// the Build project set so a manifest depends_on entry with a repo key
// (the repo_targets alias, which the synthetic manifest carries as its
// name) resolves through the ordinary closure.
func (rc *repoContext) allProjects() []discovery.Project {
	if len(rc.attachmentsList) == 0 {
		return rc.projects
	}
	all := make([]discovery.Project, 0, len(rc.projects)+len(rc.attachmentsList))
	all = append(all, rc.projects...)
	return append(all, rc.attachmentsList...)
}

// validateAttachmentAliases enforces the one-address-space rule of crispy
// attachment addressing: a repo_targets alias may not collide with a
// discovered project name. A collision must never resolve by precedence —
// a `smith new` would silently flip what `smith <name> <target>` runs — so
// it is a hard load-time error for every repo-scoped command, matching
// duplicate project names in discovery.
func validateAttachmentAliases(projects, attachments []discovery.Project) error {
	for _, a := range attachments {
		if p, ok := projectByName(projects, a.Manifest.Name); ok {
			return fmt.Errorf("repo_targets alias %q collides with project %q (%s): attachment aliases and project names share one address space; rename one",
				a.Manifest.Name, p.Manifest.Name, filepath.Join(p.Dir, "smith.yml"))
		}
	}
	return nil
}

// dispatchRepo handles "smith repo ..." — the synthetic namespace backed by
// repo_targets (attachments are not discovered directories):
//
//	smith repo                 list attachments (same as "repo list")
//	smith repo list            list attachments
//	smith repo <name>          list that attachment's targets
//	smith repo <name> list     list that attachment's targets (reserved word, like project namespaces)
//	smith repo <name> <target> run target on the attachment
//
// The per-attachment grammar after the alias is shared with crispy alias
// addressing (`smith <name> ...`, no "repo" selector) via
// dispatchAttachment. Unlike directory namespaces there is no repo-wide
// attachment run (bare `smith <target>` never includes attachments).
func (rc *repoContext) dispatchRepo(cmd *cobra.Command, rest []string) error {
	out := stdout(cmd)
	attachments := rc.attachments()

	if len(rest) == 0 || (rest[0] == "list" && len(rest) == 1) {
		if len(attachments) == 0 {
			fmt.Fprintf(out, "no repo targets defined; add a repo_targets entry to %s\n",
				filepath.Join(cacheDirName, repoYMLName))
			return nil
		}
		entries := make([]annotatedEntry, len(attachments))
		for i, a := range attachments {
			entries[i] = annotatedEntry{name: a.Manifest.Name, desc: a.Manifest.Types.String()}
		}
		fmt.Fprintln(out, "Repo targets:")
		renderAnnotated(out, entries)
		return nil
	}
	if rest[0] == "list" {
		return fmt.Errorf("list takes no further arguments")
	}

	att, ok := projectByName(attachments, rest[0])
	if !ok {
		if len(attachments) == 0 {
			return fmt.Errorf("unknown repo target %q (no repo targets defined; add a repo_targets entry to %s)",
				rest[0], filepath.Join(cacheDirName, repoYMLName))
		}
		return fmt.Errorf("unknown repo target %q (repo targets: %s)",
			rest[0], strings.Join(projectNames(attachments), ", "))
	}

	return rc.dispatchAttachment(cmd, att, rest[1:])
}

// dispatchAttachment runs the per-attachment grammar shared by the reserved
// "repo" namespace (dispatchRepo) and crispy alias addressing
// (dispatchPositional); rest is the args after the alias:
//
//	(empty)          list the attachment's targets
//	list             list the attachment's targets
//	help             type help (help/project.md + vars/env summary)
//	<target>         run the target on the attachment
//	<target> help    target help
func (rc *repoContext) dispatchAttachment(cmd *cobra.Command, att discovery.Project, rest []string) error {
	if len(rest) == 0 {
		return rc.listTargets(cmd, att)
	}
	if len(rest) > 2 {
		return fmt.Errorf("too many arguments: %s", strings.Join(append([]string{att.Manifest.Name}, rest...), " "))
	}
	if len(rest) == 2 {
		if rest[1] == "help" {
			return rc.showTargetHelp(cmd, att, rest[0])
		}
		return fmt.Errorf("too many arguments: %s", strings.Join(append([]string{att.Manifest.Name}, rest...), " "))
	}
	if rest[0] == "list" {
		return rc.listTargets(cmd, att)
	}
	if rest[0] == "help" {
		return rc.showTypeHelp(cmd, att)
	}

	t, err := rc.typeFor(att)
	if err != nil {
		return err
	}
	if _, ok := t.ByTarget[rest[0]]; !ok {
		return fmt.Errorf("repo target %q (%s) has no target %q (targets: %s)",
			att.Manifest.Name, t.TypeLabel(), rest[0], strings.Join(sortedKeys(t.ByTarget), ", "))
	}
	warnParallel(cmd)
	plan, err := targetrun.Build([]discovery.Project{att}, rc.typeFor,
		[]targetrun.Node{{Project: att.Manifest.Name, Target: rest[0]}}, rc.repoRoot, rc.cliArgs)
	if err != nil {
		return err
	}
	return rc.executePlan(cmd, plan)
}

// dispatchDescription handles "smith <name> --description" and "smith <ns>
// <name> --description": print the project's description from its smith.yml.
// One argument reads as a project name (crispy addressing; a namespace wins
// the same-name ambiguity exactly like the run path, so a bare namespace
// reports unknown project). Two arguments are namespace + project name.
// Anything else is an error. A project without a description says how to
// add one; attachments (synthetic manifests) carry none and report the
// same way.
func (rc *repoContext) dispatchDescription(cmd *cobra.Command, args []string) error {
	var p discovery.Project
	var ok bool
	switch len(args) {
	case 1:
		p, ok = projectByName(rc.projects, args[0])
		if !ok {
			p, ok = projectByName(rc.attachmentsList, args[0])
		}
		if !ok {
			return fmt.Errorf("unknown project %q (see \"smith list --projects\")", args[0])
		}
	case 2:
		p, ok = projectByName(rc.projectsIn(args[0]), args[1])
		if !ok {
			return unknownProjectError(args[0], args[1], rc.projectsIn(args[0]))
		}
	default:
		return fmt.Errorf("--description takes a project: \"smith <name> --description\" or \"smith <ns> <name> --description\"")
	}
	if p.Manifest.Description == "" {
		fmt.Fprintf(stdout(cmd), "%s has no description (add a description: to %s)\n",
			p.Manifest.Name, filepath.Join(p.Dir, "smith.yml"))
		return nil
	}
	fmt.Fprintln(stdout(cmd), p.Manifest.Description)
	return nil
}

// projectNamespace is the namespace the namespace-free rewrite dispatches a
// project under: the first path segment of its Dir relative to the repo
// root. A project sitting directly at the repo root has Dir "." and no
// namespace segment; "." is synthesized as its namespace, which is safe
// because the dispatcher uses ns only to scope projectsIn (Dir "." matches
// exactly that one project) and for display strings — listTargets, help, and
// runSingle all operate on the resolved project, not the namespace.
func projectNamespace(p discovery.Project) string {
	return strings.Split(p.Dir, "/")[0]
}

// declaresTarget reports whether any discovered project's composed types
// declare target. Types resolve through the lock-verified cache, so a path
// that goes on to run pays nothing extra.
func (rc *repoContext) declaresTarget(target string) (bool, error) {
	for _, p := range rc.projects {
		rt, err := rc.typeFor(p)
		if err != nil {
			return false, err
		}
		if _, ok := rt.ByTarget[target]; ok {
			return true, nil
		}
	}
	return false, nil
}

// routeKind is how a positional invocation classifies after reserved
// keywords (repo, services) and cobra subcommands are ruled out. The run
// path and the --context view share this classification so both honor the
// same precedence rules.
type routeKind int

const (
	routeUnknown        routeKind = iota // matches nothing known
	routeNamespace                       // namespace-scoped grammar: ns + rest
	routeBareTarget                      // 1 arg: a target declared by some project (repo-wide reading)
	routeBareProject                     // 1 arg: a bare project name (no project declares it as a target)
	routeAttachment                      // 2+ args: arg0 is a repo_targets alias
	routeBareAttachment                  // 1 arg: a bare repo_targets alias
)

// positionalRoute is resolvePositional's result. For routeNamespace, ns and
// rest are the normalized [namespace, args-after...] view: a project match
// rewrites rest to the full args ([name, rest...]) under its directory's
// namespace; a namespace match keeps rest = args[1:]. For the attachment
// routes, project is the resolved synthetic manifest and rest is the args
// after the alias. For the bare 1-arg routes, rest is the single argument.
type positionalRoute struct {
	kind    routeKind
	ns      string            // routeNamespace: the namespace to dispatch under
	rest    []string          // routeNamespace: args after the namespace; attachment routes: args after the alias; bare routes: the single arg
	project discovery.Project // routeBareProject/routeAttachment/routeBareAttachment: the resolved (possibly synthetic) project
}

// resolvePositional classifies a positional invocation (args is non-empty;
// bare `smith` and `smith --context` are handled by the callers before this)
// into a positionalRoute, defining the arg0 precedence in exactly one place
// for the run path and the --context view:
//
//   - 2+ args: an exact PROJECT-name match wins over the NAMESPACE reading
//     of arg0 — PROJECT WINS, symmetric with the TARGET WINS rule inside
//     dispatchNamespace. The rewrite derives the namespace from the
//     project's Dir (first path segment relative to the repo root) and
//     re-dispatches [name, rest...] through the ordinary namespace
//     machinery, so listTargets, help, runSingle, and the context views keep
//     working unchanged. Next the namespace reading; only then does a
//     repo_targets alias match route to the attachment grammar — namespaces
//     are declared alongside aliases in the same repo.yml, so an alias
//     shadowing a namespace would be a self-inflicted config choice, while
//     a project-name collision is a hard load error (a `smith new` must
//     never silently flip what `smith <name> <target>` runs; see
//     validateAttachmentAliases).
//   - 1 arg: a known namespace wins (namespace grammar, e.g. its project
//     listing); next a bare target name keeps its established repo-wide
//     meaning — a project named like a common target (e.g. "build") does
//     NOT shadow it; then a bare project name resolves to that project;
//     last a bare attachment alias. Each path renders the match its own
//     way: the run path lists targets, --context prints the environment.
//
// Matching is exact (project names are unique repo-wide); no fuzzy or
// prefix matching.
func (rc *repoContext) resolvePositional(args []string) (positionalRoute, error) {
	if len(args) >= 2 {
		if p, ok := projectByName(rc.projects, args[0]); ok {
			return positionalRoute{kind: routeNamespace, ns: projectNamespace(p), rest: args}, nil
		}
	}
	if slices.Contains(rc.namespaces(), args[0]) {
		return positionalRoute{kind: routeNamespace, ns: args[0], rest: args[1:]}, nil
	}
	if len(args) >= 2 {
		if att, ok := projectByName(rc.attachmentsList, args[0]); ok {
			return positionalRoute{kind: routeAttachment, ns: ".", rest: args[1:], project: att}, nil
		}
		return positionalRoute{kind: routeUnknown, rest: args}, nil
	}
	has, err := rc.declaresTarget(args[0])
	if err != nil {
		return positionalRoute{}, err
	}
	if has {
		return positionalRoute{kind: routeBareTarget, rest: args}, nil
	}
	if p, ok := projectByName(rc.projects, args[0]); ok {
		return positionalRoute{kind: routeBareProject, rest: args, project: p}, nil
	}
	if att, ok := projectByName(rc.attachmentsList, args[0]); ok {
		return positionalRoute{kind: routeBareAttachment, rest: args, project: att}, nil
	}
	return positionalRoute{kind: routeUnknown, rest: args}, nil
}

// dispatchPositional handles "smith <arg0> ..." once the reserved synthetic
// namespaces (repo, services) and cobra subcommands are ruled out: the run
// path's view of resolvePositional's routes (see there for the precedence
// rules). Namespace routes run through dispatchNamespace unchanged; an
// attachment alias runs through dispatchAttachment (crispy addressing —
// `smith <alias> <target>` byte-identical to `smith repo <alias>
// <target>`); a bare project or attachment name lists its targets; an
// unknown 1-arg name falls through to the repo-wide run so its error stays
// the established one.
func (rc *repoContext) dispatchPositional(cmd *cobra.Command, args []string) error {
	route, err := rc.resolvePositional(args)
	if err != nil {
		return err
	}
	switch route.kind {
	case routeNamespace:
		return rc.dispatchNamespace(cmd, route.ns, route.rest)
	case routeAttachment:
		return rc.dispatchAttachment(cmd, route.project, route.rest)
	case routeBareProject, routeBareAttachment:
		return rc.listTargets(cmd, route.project)
	case routeBareTarget:
		return rc.runTarget(cmd, route.rest[0], rc.projects, "this repository", "")
	default:
		if len(args) == 1 {
			// Preserve the established repo-wide unknown-target error.
			return rc.runTarget(cmd, args[0], rc.projects, "this repository", "")
		}
		return fmt.Errorf("unknown command %q for %q (see \"smith list\" for namespaces)",
			args[0], cmd.CommandPath())
	}
}

// dispatchNamespace handles "smith <ns> ..." — the confirmed grammar:
//
//	smith <ns>                 list projects (same as "<ns> list")
//	smith <ns> list            list projects
//	smith <ns> <name>          TARGET WINS: run <name> on every project in the ns
//	smith <ns> <name> list     list that project's targets
//	smith <ns> <name> help     type help (help/project.md + vars/env summary)
//	smith <ns> <name> impact   print the downstream closure, seed first
//	smith <ns> <name> impact <target>  run target over the downstream closure
//	smith <ns> <name> <target> run target on that project
//	smith <ns> <name> <target> help  target help (help/<target>.md + rendered steps)
//	smith <ns> <target>        run target on every project in the ns that declares it
//
// dispatchPositional also feeds the namespace-free rewrite into this
// dispatcher: [name, rest...] of a uniquely named project re-dispatched
// under its directory's first path segment (see projectNamespace).
func (rc *repoContext) dispatchNamespace(cmd *cobra.Command, ns string, rest []string) error {
	out := stdout(cmd)
	nsProjects := rc.projectsIn(ns)

	if len(rest) == 0 || (rest[0] == "list" && len(rest) == 1) {
		if len(nsProjects) == 0 {
			fmt.Fprintf(out, "no projects in %q\n", ns)
			return nil
		}
		entries := make([]annotatedEntry, len(nsProjects))
		for i, p := range nsProjects {
			entries[i] = annotatedEntry{name: p.Manifest.Name, desc: p.Manifest.Description}
		}
		fmt.Fprintf(out, "Projects in %s:\n", ns)
		renderAnnotated(out, entries)
		return nil
	}
	if rest[0] == "list" {
		return fmt.Errorf("list takes no further arguments")
	}

	name := rest[0]
	_, isProject := projectByName(nsProjects, name)

	if len(rest) == 1 {
		// TARGET WINS over a project name: a lib named "test" does not
		// shadow `smith libs test` (reach it via `smith libs test list`).
		return rc.runTarget(cmd, rest[0], nsProjects, fmt.Sprintf("namespace %q", ns), ns)
	}

	if len(rest) > 2 {
		if len(rest) == 3 && rest[1] == "impact" {
			if !isProject {
				return unknownProjectError(ns, name, nsProjects)
			}
			p, _ := projectByName(nsProjects, name)
			return rc.runImpact(cmd, p, rest[2])
		}
		if len(rest) == 3 && rest[2] == "help" {
			if !isProject {
				return unknownProjectError(ns, name, nsProjects)
			}
			p, _ := projectByName(nsProjects, name)
			return rc.showTargetHelp(cmd, p, rest[1])
		}
		return fmt.Errorf("too many arguments: %s", strings.Join(rest, " "))
	}

	if rest[1] == "list" {
		if !isProject {
			return unknownProjectError(ns, name, nsProjects)
		}
		p, _ := projectByName(nsProjects, name)
		return rc.listTargets(cmd, p)
	}

	if rest[1] == "help" {
		// `help` is reserved: it shadows a target (or project) literally
		// named "help".
		if !isProject {
			return unknownProjectError(ns, name, nsProjects)
		}
		p, _ := projectByName(nsProjects, name)
		return rc.showTypeHelp(cmd, p)
	}

	if rest[1] == "impact" {
		// `impact` is reserved: it shadows a target (or project) literally
		// named "impact".
		if !isProject {
			return unknownProjectError(ns, name, nsProjects)
		}
		p, _ := projectByName(nsProjects, name)
		return rc.printImpact(cmd, p)
	}

	if !isProject {
		return unknownProjectError(ns, name, nsProjects)
	}
	p, _ := projectByName(nsProjects, name)
	return rc.runSingle(cmd, p, rest[1])
}

func unknownProjectError(ns, name string, nsProjects []discovery.Project) error {
	if len(nsProjects) == 0 {
		return fmt.Errorf("unknown project %q in namespace %q (no projects in this namespace)", name, ns)
	}
	return fmt.Errorf("unknown project %q in namespace %q (projects: %s)",
		name, ns, strings.Join(projectNames(nsProjects), ", "))
}

// listTargets prints the target names a project's types declare as a roomy
// view: a blank line, a " -- name - description -- " banner (name verbatim;
// the description comes from the manifest's optional description: key and
// is omitted when absent), a blank line, then a "targets:" section whose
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
	banner := fmt.Sprintf("-- %s --", p.Manifest.Name)
	if p.Manifest.Description != "" {
		banner = fmt.Sprintf("-- %s - %s --", p.Manifest.Name, p.Manifest.Description)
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

// runSingle runs one (project, target) pair. An unknown target is a hard
// error listing what the project's types actually declare.
func (rc *repoContext) runSingle(cmd *cobra.Command, p discovery.Project, target string) error {
	rt, err := rc.typeFor(p)
	if err != nil {
		return err
	}
	if _, ok := rt.ByTarget[target]; !ok {
		return fmt.Errorf("project %q (%s) has no target %q (targets: %s)",
			p.Manifest.Name, rt.TypeLabel(), target, strings.Join(sortedKeys(rt.ByTarget), ", "))
	}
	warnParallel(cmd)
	plan, err := targetrun.Build(rc.allProjects(), rc.typeFor, []targetrun.Node{{Project: p.Manifest.Name, Target: target}}, rc.repoRoot, rc.cliArgs)
	if err != nil {
		return err
	}
	return rc.executePlan(cmd, plan)
}

// runTarget runs target across a scope of projects. Projects whose types do
// not declare the target are skipped and reported in the run summary; if
// nothing can run, that is an error.
func (rc *repoContext) runTarget(cmd *cobra.Command, target string, projects []discovery.Project, scope, ns string) error {
	warnParallel(cmd)

	var roots []targetrun.Node
	skipped := 0
	for _, p := range projects {
		rt, err := rc.typeFor(p)
		if err != nil {
			return err
		}
		if _, ok := rt.ByTarget[target]; ok {
			roots = append(roots, targetrun.Node{Project: p.Manifest.Name, Target: target})
		} else {
			skipped++
		}
	}

	if len(roots) == 0 {
		hint := ""
		if scope != "this repository" {
			if _, isProject := projectByName(projects, target); isProject {
				hint = fmt.Sprintf(" (there is a project named %q; try \"smith %s %s list\" to see its targets)", target, ns, target)
			}
		}
		return fmt.Errorf("no project in %s has a %q target%s", scope, target, hint)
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

// resolveEnv determines the environment selector for this run; see
// resolveEnvOrigin for the full precedence.
func (rc *repoContext) resolveEnv(cmd *cobra.Command) (string, error) {
	value, _, err := rc.resolveEnvOrigin(cmd)
	return value, err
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
// (project runs, namespace/repo-wide runs, attachments, services) funnels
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
	stats, err := plan.Execute(context.Background(), nsExecRunner, rc.repoRoot, out)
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
	return fmt.Errorf("smith: refusing to run: %d type(s) not trusted:\n%s\ninspect: smith <ns> <name> help   trust: smith trust <ref>   (or smith trust --all)",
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

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
