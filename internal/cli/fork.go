package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/sync"
	"github.com/cliwright/smith/internal/typeref"
)

// newForkCmd is `smith fork` — copy a published type into the local registry
// tree as the starting point for authoring (ADR 0003).
func newForkCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fork <language>/<flavor>/<kind>",
		Short: "Copy a published type into the local registry tree",
		Long: `Copy a published type into the local registry tree as the starting
point for authoring.

Resolves <language>/<flavor>/<kind> through the registries in .smith/repo.yml
exactly like smith new — local path registries first, then remote ones
(index, git) in declared order — fetches the hash-verified ingot (an ingot is
the complete type source: project-type.json, scripts/, help/, template/), and
unpacks it whole into the repo's first local path registry. From a path
registry whose shelf lacks the artifact the unsmelted source tree is forked
instead, so the authoring loop works before the first smelt. --version pins
an older published version (default: the latest / current one).

Without --as the tree lands under the fetched name and version, shadowing the
published type in this repo (local registries always resolve first) — the
patch-upstream workflow. With --as the type is renamed: project-type.json is
rewritten to the new name with the version reset to 1 — a new lineage. Either
way the landed tree is validated against the project-type schema and the
registry layout, and fork refuses to overwrite an existing directory.

The forked tree is local and therefore trusted implicitly by smith sync —
review its scripts/ before running targets.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFork(cmd, args[0])
		},
	}
	cmd.Flags().String("as", "", "fork under a new type name (renames the type; version resets to 1)")
	cmd.Flags().Int("version", 0, "type version to fork (default: latest)")
	return cmd
}

func runFork(cmd *cobra.Command, name string) error {
	if err := checkForkName(name); err != nil {
		return err
	}
	as, err := cmd.Flags().GetString("as")
	if err != nil {
		return err
	}
	if as != "" {
		if err := checkForkName(as); err != nil {
			return fmt.Errorf("--as: %w", err)
		}
	}
	version, err := cmd.Flags().GetInt("version")
	if err != nil {
		return err
	}
	if version < 0 {
		return fmt.Errorf("--version must be a positive integer (0 selects the latest), got %d", version)
	}
	target := name
	if as != "" {
		target = as
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith fork: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	cfg, err := config.Load(filepath.Join(repoRoot, cacheDirName, repoYMLName))
	if err != nil {
		return err
	}

	// The fork lands in the repo's first local path registry — the tree every
	// consumer in the repo resolves first.
	var targetRoot string
	for _, reg := range cfg.Registries {
		if reg.Types.Path == "" {
			continue
		}
		targetRoot = reg.Types.Path
		if !filepath.IsAbs(targetRoot) {
			targetRoot = filepath.Join(repoRoot, targetRoot)
		}
		break
	}
	if targetRoot == "" {
		return fmt.Errorf("smith fork: no local path registry declared in %s (types: {path: ...}); fork needs a local registry tree to land in",
			filepath.Join(cacheDirName, repoYMLName))
	}
	targetDir := filepath.Join(targetRoot, filepath.FromSlash(target))
	if _, err := os.Stat(targetDir); err == nil {
		return fmt.Errorf("smith fork: %s already exists — fork refuses to overwrite (remove it, or pick another name with --as)",
			relForDisplay(repoRoot, targetDir))
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("smith fork: checking %s: %w", targetDir, err)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	src, err := resolveForkSource(cmd.Context(), client, cfg, repoRoot, name, version)
	if err != nil {
		return err
	}
	defer src.cleanup()

	// Rename and validate in the fetched tree, before anything lands: a bad
	// source leaves the local registry untouched.
	if as != "" {
		if err := rewriteForkedType(filepath.Join(src.dir, "project-type.json"), target); err != nil {
			return err
		}
	}
	pt, err := projecttype.Load(filepath.Join(src.dir, "project-type.json"))
	if err != nil {
		return fmt.Errorf("smith fork: fetched type is invalid (%s): %w", src.desc, err)
	}
	if err := checkRegistryPosition(targetDir, pt); err != nil {
		return fmt.Errorf("smith fork: %w", err)
	}

	if err := copyTree(src.dir, targetDir); err != nil {
		return fmt.Errorf("smith fork: %w", err)
	}

	out := stdout(cmd)
	fmt.Fprintf(out, "Forked %s@%d from %s into %s\n", name, src.version, src.desc, relForDisplay(repoRoot, targetDir))
	if as != "" {
		fmt.Fprintf(out, "Renamed to %s, version reset to 1\n", target)
	} else {
		fmt.Fprintf(out, "Shadows the published type: this repo now resolves %s from the local tree (local registries win)\n", name)
	}
	fmt.Fprintf(out, "Validated %s@%d against the project-type schema and the registry layout\n", pt.Name, pt.Version)
	if scripts := forkedScripts(targetDir); len(scripts) > 0 {
		fmt.Fprintf(out, "Review the forked scripts before running targets — local types are trusted implicitly:\n")
		for _, s := range scripts {
			fmt.Fprintf(out, "  %s\n", s)
		}
	}
	fmt.Fprintf(out, "next: smith smelt --type %s\n", pt.Name)
	return nil
}

// checkForkName enforces the three-part type name grammar.
func checkForkName(name string) error {
	parts := strings.Split(name, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return fmt.Errorf("want <language>/<flavor>/<kind> (e.g. python/astral/lib), got %q", name)
	}
	return nil
}

// forkSource is a resolved type ready to fork: the unpacked tree root (a temp
// dir; cleanup releases it), the resolved version, and a human description
// for the success line.
type forkSource struct {
	dir     string
	version int
	desc    string
	cleanup func()
}

// resolveForkSource finds the type <language>/<flavor>/<kind> by walking the
// registries in resolution order — local path registries first (an
// in-progress local type must never be shadowed by the published one), then
// remote ones (index, git) in declared order — and unpacks the whole fetched
// tree, where smith new unpacks only its template/.
func resolveForkSource(ctx context.Context, client *http.Client, cfg *config.RepoConfig, repoRoot, name string, version int) (*forkSource, error) {
	var searched []string
	for _, reg := range cfg.Registries {
		if reg.Types.Path == "" {
			continue
		}
		typesAbs := reg.Types.Path
		if !filepath.IsAbs(typesAbs) {
			typesAbs = filepath.Join(repoRoot, typesAbs)
		}
		searched = append(searched, filepath.Join(typesAbs, filepath.FromSlash(name)))
		src, found, err := forkPathSource(reg.Name, typesAbs, name, version)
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
			fetched *sync.FetchedType
			n       int
			found   bool
			err     error
		)
		switch {
		case reg.Types.Index != "":
			searched = append(searched, reg.Types.Index)
			fetched, n, found, err = fetchIndexIngot(ctx, client, reg.Types.Index, name, version, idxCache)
		case reg.Types.Git != "":
			searched = append(searched, reg.Types.Git)
			fetched, n, found, err = fetchGitIngot(ctx, client, reg.Name, reg.Types.Git, name, version)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		tmp, err := unpackIngot(fetched, name, n)
		if err != nil {
			return nil, fmt.Errorf("smith fork: %w", err)
		}
		return &forkSource{
			dir:     tmp,
			version: n,
			desc:    fmt.Sprintf("ingot %s (registry %q)", ingot.FileName(name, n), reg.Name),
			cleanup: func() { os.RemoveAll(tmp) },
		}, nil
	}
	if len(searched) == 0 {
		return nil, fmt.Errorf("no registries declared in .smith/repo.yml — declare a types source (path, index, or git) for smith fork to fetch from")
	}
	return nil, fmt.Errorf("no type %q found (searched: %s)", name, strings.Join(searched, ", "))
}

// forkPathSource resolves a type under a path-backed registry's types dir:
// the smelted, sidecar-verified shelf ingot when there is one (edits after
// smelting must not leak into the fork), else the unsmelted source tree
// packed in memory — ingot.Pack already excludes shelf artifacts, so the
// fork lands clean. found is false when the type (or the requested version)
// is not there, so the search continues down the registry priority list.
func forkPathSource(regName, typesAbs, name string, version int) (src *forkSource, found bool, err error) {
	n, err := resolveTypeVersion(typesAbs, name, version)
	if err != nil {
		return nil, false, nil
	}
	fetched, err := sync.FetchLocal(typesAbs, typeref.TypeRef{Name: name, Version: n})
	switch {
	case err == nil:
		tmp, err := unpackIngot(fetched, name, n)
		if err != nil {
			return nil, false, fmt.Errorf("smith fork: %w", err)
		}
		return &forkSource{
			dir:     tmp,
			version: n,
			desc:    fmt.Sprintf("ingot %s (registry %q)", ingot.FileName(name, n), regName),
			cleanup: func() { os.RemoveAll(tmp) },
		}, true, nil
	case errors.Is(err, sync.ErrNotFound):
		// Unsmelted dev loop: the source is always the CURRENT version, so an
		// explicit older --version has nothing to fork from when its shelf
		// artifact is missing.
		if current, cerr := currentTypeVersion(typesAbs, name); cerr != nil || n != current {
			return nil, false, nil
		}
		packed, err := ingot.Pack(filepath.Join(typesAbs, filepath.FromSlash(name)))
		if err != nil {
			return nil, false, fmt.Errorf("smith fork: packing unsmelted source %s: %w", name, err)
		}
		tmp, err := unpackIngot(&sync.FetchedType{Content: packed}, name, n)
		if err != nil {
			return nil, false, fmt.Errorf("smith fork: %w", err)
		}
		return &forkSource{
			dir:     tmp,
			version: n,
			desc:    fmt.Sprintf("unsmelted source %s@%d (registry %q)", name, n, regName),
			cleanup: func() { os.RemoveAll(tmp) },
		}, true, nil
	default:
		return nil, false, fmt.Errorf("smith fork: %w", err)
	}
}

// rewriteForkedType repoints a forked tree's project-type.json at its new
// identity: the --as name, with the version reset to 1 — a new lineage.
func rewriteForkedType(path, name string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("smith fork: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("smith fork: project-type.json is malformed: %w", err)
	}
	doc["name"] = name
	doc["version"] = 1
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("smith fork: %w", err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("smith fork: %w", err)
	}
	return nil
}

// copyTree copies a fetched type tree into the local registry, preserving
// exec bits — scripts ride the ingot executable.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		return os.WriteFile(target, data, mode)
	})
}

// forkedScripts lists the scripts/ files a fork landed, slash-relative to the
// type directory, for the review reminder.
func forkedScripts(dir string) []string {
	var out []string
	_ = filepath.WalkDir(filepath.Join(dir, "scripts"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, rerr := filepath.Rel(dir, path); rerr == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}
