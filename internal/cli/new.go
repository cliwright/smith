package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cliwright/jig"
	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/sync"
	"github.com/cliwright/smith/internal/typeref"
)

// kindRoots maps the kind segment of `smith new <language>/<flavor>/<kind>`
// to the workspace root the scaffolded tree lands under. The "type" kind is
// special: it scaffolds a registry project-type source tree, not a project.
var kindRoots = map[string]string{
	"lib":     "libs",
	"tool":    "tools",
	"service": "services",
	"image":   "images",
	"infra":   "infra",
	"type":    "types",
}

func newNewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "new <language>/<flavor>/<kind>",
		Short: "Scaffold a new project from a jig template",
		Long: `Scaffold a new project from a jig template.

Renders the template <language>/<flavor>/<kind> with jig, walking the
registries in .smith/repo.yml: local path registries first (an in-progress
local type must never be shadowed by the published one), then remote ones
(index, git) in declared order. A local registry's template comes from its
templates.path (the authoring override), else the smelted ingot under
types.path — verified against its checked-in .sha256 sidecar and unpacked
to a temp dir — else an unsmelted source template/ dir, so the authoring
loop works before the first smelt. A remote registry's template comes from
the published ingot: an index registry resolves the version in its catalog
(--version 0, the default, selects the highest published) and verifies the
artifact against the catalog hash; a git registry reads the current version
from the published project-type.json (main-is-truth) and verifies the
ingot against its .sha256 sidecar. The result lands under the root that
kind maps to (lib→libs, tool→tools, service→services, image→images,
infra→infra, type→types).

The template itself ships the project's smith.yml; smith does not generate
one. Variables are prompted for interactively unless --vars-file is given;
--var key=value overrides individual values. On success the root is appended
to workspace.project_roots if missing — except for the "type" kind: a type
source tree is not a project, so types/ is never added.

The kind "type" scaffolds a registry project-type source tree instead of a
project: the rendered <language>/<flavor>/<kind>/project-type.json is
validated against the project-type schema and the registry layout, and the
smelt next step is printed.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runNew(cmd, args[0])
		},
	}
	cmd.Flags().Int("version", 0, "template version to use (default: latest)")
	cmd.Flags().String("vars-file", "", "JSON file of template variable values (non-interactive)")
	cmd.Flags().StringArray("var", nil, "set a template variable (key=value, repeatable)")
	return cmd
}

func runNew(cmd *cobra.Command, arg string) error {
	parts := strings.Split(arg, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return fmt.Errorf("want <language>/<flavor>/<kind> (e.g. python/std/lib), got %q", arg)
	}
	kind := parts[2]
	root, known := kindRoots[kind]
	if !known {
		return fmt.Errorf("unknown kind %q (known kinds: %s)", kind, knownKinds())
	}
	version, err := cmd.Flags().GetInt("version")
	if err != nil {
		return err
	}
	if version < 0 {
		return fmt.Errorf("--version must be a positive integer (0 selects the latest), got %d", version)
	}
	varsFile, err := cmd.Flags().GetString("vars-file")
	if err != nil {
		return err
	}
	varFlags, err := cmd.Flags().GetStringArray("var")
	if err != nil {
		return err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith new: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	cfg, err := config.Load(filepath.Join(repoRoot, cacheDirName, repoYMLName))
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: 30 * time.Second}
	src, err := resolveTemplateSource(cmd.Context(), client, cfg, repoRoot, arg, version)
	if err != nil {
		return err
	}
	defer src.cleanup()
	dir := src.dir
	manifest, err := jig.LoadManifest(filepath.Join(dir, jig.TemplateDirName, jig.ManifestFileName))
	if err != nil {
		return fmt.Errorf("smith new: %w", err)
	}

	rootAbs := filepath.Join(repoRoot, root)
	if err := os.MkdirAll(rootAbs, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", rootAbs, err)
	}

	var before map[string]bool
	if kind == "type" {
		before = snapshotTree(rootAbs)
	}

	var prompt jig.Prompter
	if varsFile == "" {
		prompt = jig.StdinPrompter(cmd.InOrStdin(), cmd.OutOrStdout())
	}
	values, err := jig.ResolveValues(manifest, varsFile, varFlags, prompt)
	if err != nil {
		return fmt.Errorf("smith new: %w", err)
	}
	res, err := jig.Render(dir, rootAbs, values, jig.Options{})
	if err != nil {
		return fmt.Errorf("smith new: %w", err)
	}

	out := stdout(cmd)
	for _, name := range res.Unused {
		fmt.Fprintf(out, "warning: variable %s is declared but never used by the template\n", name)
	}

	if kind == "type" {
		if err := checkScaffoldedType(cmd, repoRoot, rootAbs, before); err != nil {
			return err
		}
	}

	fmt.Fprintf(out, "Created project from %s under %s/\n", src.desc, root)

	// Success only: make sure the new root is declared, preserving comments.
	// The "type" kind is the exception: a type source tree is not a project,
	// so types/ never becomes a project root.
	declared := false
	for _, entry := range cfg.Workspace.ProjectRoots {
		if entry.Path == root {
			declared = true
			break
		}
	}
	if kind != "type" && !declared {
		cfg.Workspace.ProjectRoots = append(cfg.Workspace.ProjectRoots, config.ProjectRoot{Path: root})
		if err := config.Save(filepath.Join(repoRoot, cacheDirName, repoYMLName), cfg); err != nil {
			return err
		}
		fmt.Fprintf(out, "Added %s to workspace.project_roots\n", root)
	}
	return nil
}

// templateSource is a resolved template ready to render: the version dir
// (holding {{.PROJECT_NAME}}/) plus a human description for the success
// line. cleanup releases any temp extraction and is always safe to call.
type templateSource struct {
	dir     string
	desc    string
	cleanup func()
}

// resolveTemplateSource finds the template for <language>/<flavor>/<kind>
// by walking the registries in resolution order: local path registries
// first (an in-progress local type must never be shadowed by the published
// one), then remote ones (index, git) in declared order. A local
// templates.path (the authoring override) wins within its registry;
// otherwise the template comes out of the fetched ingot — sidecar-verified
// for path and git sources, index-hash-verified for index sources — and an
// unsmelted source template/ dir is the local last resort, so the
// type-authoring loop works before the first smelt.
func resolveTemplateSource(ctx context.Context, client *http.Client, cfg *config.RepoConfig, repoRoot, name string, version int) (*templateSource, error) {
	var searched []string
	for _, reg := range cfg.Registries {
		if reg.Types.Path == "" {
			continue
		}
		if reg.Templates.Path != "" {
			dir := reg.Templates.Path
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(repoRoot, dir)
			}
			candidate := filepath.Join(dir, filepath.FromSlash(name))
			searched = append(searched, candidate)
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				vdir, err := jig.ResolveTemplate(dir, name, version)
				if err != nil {
					return nil, fmt.Errorf("smith new: %w", err)
				}
				return &templateSource{
					dir:     vdir,
					desc:    "template " + name + "/" + filepath.Base(vdir),
					cleanup: func() {},
				}, nil
			}
		}
		typesAbs := reg.Types.Path
		if !filepath.IsAbs(typesAbs) {
			typesAbs = filepath.Join(repoRoot, typesAbs)
		}
		searched = append(searched, filepath.Join(typesAbs, filepath.FromSlash(name)))
		src, found, err := ingotTemplateSource(reg.Name, typesAbs, name, version)
		if err != nil {
			return nil, err
		}
		if found {
			return src, nil
		}
	}
	idxCache := map[string]*sync.RegistryIndex{}
	for _, reg := range cfg.Registries {
		var (
			src   *templateSource
			found bool
			err   error
		)
		switch {
		case reg.Types.Index != "":
			searched = append(searched, reg.Types.Index)
			src, found, err = indexTemplateSource(ctx, client, reg.Name, reg.Types.Index, name, version, idxCache)
		case reg.Types.Git != "":
			searched = append(searched, reg.Types.Git)
			src, found, err = gitTemplateSource(ctx, client, reg.Name, reg.Types.Git, name, version)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if found {
			return src, nil
		}
	}
	if len(searched) == 0 {
		return nil, fmt.Errorf("no registries declared in .smith/repo.yml — declare a types source (path, index, or git) for smith new to render from")
	}
	return nil, fmt.Errorf("no template %q found (searched: %s)", name, strings.Join(searched, ", "))
}

// ingotTemplateSource resolves the template packaged inside a type under a
// path-backed registry's types dir. found is false when the type (or its
// template) is not there at all, so the search continues down the registry
// priority list; a smelted ingot that cannot be verified or unpacked is a
// hard error, as is a smelted ingot carrying no template.
func ingotTemplateSource(regName, typesAbs, name string, version int) (src *templateSource, found bool, err error) {
	n, err := resolveTypeVersion(typesAbs, name, version)
	if err != nil {
		return nil, false, nil
	}
	fetched, err := sync.FetchLocal(typesAbs, typeref.TypeRef{Name: name, Version: n})
	switch {
	case err == nil:
		src, err := unpackTemplateSource(fetched, name, n, fmt.Sprintf("ingot %s (registry %q)", ingot.FileName(name, n), regName))
		if err != nil {
			return nil, false, err
		}
		return src, true, nil
	case errors.Is(err, sync.ErrNotFound):
		// Unsmelted dev loop: render straight from the source tree — but
		// the source is always the CURRENT version, so an explicit older
		// --version has nothing to render from when its shelf artifact is
		// missing.
		if current, cerr := currentTypeVersion(typesAbs, name); cerr != nil || n != current {
			return nil, false, nil
		}
		vdir := filepath.Join(typesAbs, filepath.FromSlash(name), "template")
		if info, err := os.Stat(filepath.Join(vdir, jig.TemplateDirName)); err == nil && info.IsDir() {
			return &templateSource{
				dir:     vdir,
				desc:    fmt.Sprintf("template %s@%d (unsmelted source, registry %q)", name, n, regName),
				cleanup: func() {},
			}, true, nil
		}
		return nil, false, nil
	default:
		return nil, false, fmt.Errorf("smith new: %w", err)
	}
}

// indexTemplateSource resolves the template inside an ingot published to a
// static index registry via fetchIndexIngot and unpacks it. found is false
// when the catalog does not hold the type (or the requested version), so the
// search continues down the registry list.
func indexTemplateSource(ctx context.Context, client *http.Client, regName, indexURL, name string, version int, idxCache map[string]*sync.RegistryIndex) (src *templateSource, found bool, err error) {
	fetched, n, found, err := fetchIndexIngot(ctx, client, indexURL, name, version, idxCache)
	if err != nil || !found {
		return nil, found, err
	}
	src, err = unpackTemplateSource(fetched, name, n, fmt.Sprintf("ingot %s (registry %q)", ingot.FileName(name, n), regName))
	if err != nil {
		return nil, false, err
	}
	return src, true, nil
}

// fetchIndexIngot resolves name@version against an index registry's catalog
// (version 0 selects the highest published) and fetches the artifact,
// verified against the catalog hash. found is false when the type (or the
// requested version) is absent from the catalog, so the caller falls through
// to the next registry; a broken index or a hash mismatch is a hard error.
// Shared by smith new (which renders the ingot's template) and smith fork
// (which copies the whole tree).
func fetchIndexIngot(ctx context.Context, client *http.Client, indexURL, name string, version int, idxCache map[string]*sync.RegistryIndex) (fetched *sync.FetchedType, n int, found bool, err error) {
	idx, ok := idxCache[indexURL]
	if !ok {
		idx, err = sync.FetchIndex(ctx, client, indexURL)
		if err != nil {
			return nil, 0, false, err
		}
		idxCache[indexURL] = idx
	}
	n = version
	if n == 0 {
		latest, lerr := latestIndexVersion(idx, name)
		if errors.Is(lerr, sync.ErrNotFound) {
			return nil, 0, false, nil
		}
		if lerr != nil {
			return nil, 0, false, lerr
		}
		n = latest
	}
	entry, err := idx.Lookup(name, n)
	if errors.Is(err, sync.ErrNotFound) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	fetched, err = sync.FetchFromIndex(ctx, client, entry, typeref.TypeRef{Name: name, Version: n})
	if errors.Is(err, sync.ErrNotFound) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	return fetched, n, true, nil
}

// latestIndexVersion picks the highest published version of a type in an
// index catalog — the default when --version is not given. A type absent
// from the catalog (or with no versions) is an ErrNotFound wrap so the
// caller falls through to the next registry; a malformed version key is a
// hard error, matching FetchIndex's broken-index posture.
func latestIndexVersion(idx *sync.RegistryIndex, name string) (int, error) {
	t, ok := idx.Types[name]
	if !ok {
		return 0, fmt.Errorf("type %s: %w", name, sync.ErrNotFound)
	}
	latest := 0
	for key := range t.Versions {
		n, err := strconv.Atoi(key)
		if err != nil {
			return 0, fmt.Errorf("type %s: index version key %q is malformed", name, key)
		}
		if n > latest {
			latest = n
		}
	}
	if latest == 0 {
		return 0, fmt.Errorf("type %s: %w", name, sync.ErrNotFound)
	}
	return latest, nil
}

// gitTemplateSource resolves the template inside an ingot published to a git
// registry via fetchGitIngot and unpacks it. found is false when the registry
// does not hold the type (or version).
func gitTemplateSource(ctx context.Context, client *http.Client, regName, gitURL, name string, version int) (src *templateSource, found bool, err error) {
	fetched, n, found, err := fetchGitIngot(ctx, client, regName, gitURL, name, version)
	if err != nil || !found {
		return nil, found, err
	}
	src, err = unpackTemplateSource(fetched, name, n, fmt.Sprintf("ingot %s (registry %q)", ingot.FileName(name, n), regName))
	if err != nil {
		return nil, false, err
	}
	return src, true, nil
}

// fetchGitIngot resolves and fetches the ingot for name@version from a git
// registry: the version comes from the type's published project-type.json
// (main-is-truth) unless version pins one, then the ingot and its sidecar are
// fetched and verified the way smith sync does. found is false when the
// registry does not hold the type (or version). Shared by smith new and
// smith fork.
func fetchGitIngot(ctx context.Context, client *http.Client, regName, gitURL, name string, version int) (fetched *sync.FetchedType, n int, found bool, err error) {
	base, err := rawBaseURL(gitURL)
	if err != nil {
		return nil, 0, false, fmt.Errorf("registry %q: %w", regName, err)
	}
	n = version
	if n == 0 {
		n, err = sync.FetchProjectTypeVersion(ctx, client, base, name)
		if errors.Is(err, sync.ErrNotFound) {
			return nil, 0, false, nil
		}
		if err != nil {
			return nil, 0, false, err
		}
	}
	fetched, err = sync.Fetch(ctx, client, base, typeref.TypeRef{Name: name, Version: n})
	if errors.Is(err, sync.ErrNotFound) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	return fetched, n, true, nil
}

// unpackTemplateSource unpacks a fetched, hash-verified ingot into a temp
// dir and returns its template/ tree as the render source. An ingot that
// cannot be unpacked, or carries no template, is a hard error.
func unpackTemplateSource(fetched *sync.FetchedType, name string, version int, desc string) (*templateSource, error) {
	tmp, err := unpackIngot(fetched, name, version)
	if err != nil {
		return nil, fmt.Errorf("smith new: %w", err)
	}
	vdir := filepath.Join(tmp, "template")
	if info, err := os.Stat(filepath.Join(vdir, jig.TemplateDirName)); err != nil || !info.IsDir() {
		os.RemoveAll(tmp)
		return nil, fmt.Errorf("smith new: type %s@%d (%s) has no template — nothing to scaffold from", name, version, desc)
	}
	return &templateSource{
		dir:     vdir,
		desc:    desc,
		cleanup: func() { os.RemoveAll(tmp) },
	}, nil
}

// unpackIngot unpacks a fetched, hash-verified ingot into a temp dir and
// returns the tree root; the caller owns cleanup. Shared by smith new (which
// renders the tree's template/) and smith fork (which copies the tree whole).
func unpackIngot(fetched *sync.FetchedType, name string, version int) (string, error) {
	tmp, err := os.MkdirTemp("", "smith-new-*")
	if err != nil {
		return "", err
	}
	if err := ingot.Unpack(fetched.Content, tmp); err != nil {
		os.RemoveAll(tmp)
		return "", fmt.Errorf("unpacking %s: %w", ingot.FileName(name, version), err)
	}
	return tmp, nil
}

// resolveTypeVersion picks the type version to read under typesAbs/<name>.
// The type directory holds the CURRENT source (the version lives in
// project-type.json, not in the path), but its shelf accumulates one ingot
// per published version — so the flag selects any version present on the
// shelf, and the default (0) is the file's current version. A missing file
// means the type is absent here; a version the shelf does not hold falls
// through to the next registry (an error return is "not present" to the
// caller).
func resolveTypeVersion(typesAbs, name string, version int) (int, error) {
	current, err := currentTypeVersion(typesAbs, name)
	if err != nil {
		return 0, err
	}
	if version == 0 || version == current {
		return current, nil
	}
	// An older version: reachable only as a shelf artifact.
	if _, err := os.Stat(filepath.Join(typesAbs, filepath.FromSlash(name), ingot.FileName(name, version))); err != nil {
		return 0, fmt.Errorf("type %s is at version %d here and the shelf holds no v%d artifact", name, current, version)
	}
	return version, nil
}

// currentTypeVersion reads the version of the type source under
// typesAbs/<name> from its project-type.json.
func currentTypeVersion(typesAbs, name string) (int, error) {
	data, err := os.ReadFile(filepath.Join(typesAbs, filepath.FromSlash(name), "project-type.json"))
	if err != nil {
		return 0, err
	}
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return 0, fmt.Errorf("type %s: project-type.json is malformed: %w", name, err)
	}
	return head.Version, nil
}

func knownKinds() string {
	kinds := make([]string, 0, len(kindRoots))
	for kind := range kindRoots {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return strings.Join(kinds, ", ")
}

// snapshotTree records the files under root (relative, slash-separated) so a
// later snapshot can be diffed to find what a scaffold created. A missing
// root yields an empty snapshot.
func snapshotTree(root string) map[string]bool {
	files := map[string]bool{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if rel, rerr := filepath.Rel(root, path); rerr == nil {
			files[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	return files
}

// checkScaffoldedType validates the tree a `smith new ... type` run just
// rendered: exactly one new project-type.json, loadable (schema included) and
// agreeing with its registry position. On success it prints the smelt next
// step. Runs before the success output and the project_roots append, so a
// failed validation leaves repo.yml untouched.
func checkScaffoldedType(cmd *cobra.Command, repoRoot, rootAbs string, before map[string]bool) error {
	var created []string
	for rel := range snapshotTree(rootAbs) {
		if !before[rel] && filepath.Base(rel) == "project-type.json" {
			created = append(created, rel)
		}
	}
	sort.Strings(created)
	switch len(created) {
	case 0:
		fmt.Fprintf(stdout(cmd), "Note: no new project-type.json appeared under %s — validate by hand: smith smelt --type <language/flavor/kind>\n", relForDisplay(repoRoot, rootAbs))
		return nil
	case 1:
	default:
		return fmt.Errorf("expected exactly one new project-type.json under %s, found %d (%s)",
			rootAbs, len(created), strings.Join(created, ", "))
	}

	ptPath := filepath.Join(rootAbs, filepath.FromSlash(created[0]))
	pt, err := projecttype.Load(ptPath)
	if err != nil {
		return fmt.Errorf("scaffolded type is invalid (%s): %w — fix the file, or remove the directory and re-scaffold", created[0], err)
	}
	if err := checkRegistryPosition(filepath.Dir(ptPath), pt); err != nil {
		return fmt.Errorf("scaffolded type failed the registry-layout check: %w", err)
	}
	fmt.Fprintf(stdout(cmd), "Validated %s@%d against the project-type schema and the registry layout\n", pt.Name, pt.Version)
	fmt.Fprintf(stdout(cmd), "next: smith smelt --type %s\n", pt.Name)
	return nil
}

// relForDisplay renders dir relative to root for copy-paste-friendly output;
// on failure it returns dir unchanged.
func relForDisplay(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return dir
	}
	return filepath.ToSlash(rel)
}
