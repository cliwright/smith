package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/jig"
	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/projecttype"
)

// newSmeltCmd is `smith smelt` — pack a registry type directory into its
// ingot (smelting raw source into the published artifact).
func newSmeltCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "smelt",
		Short: "Pack type directories into their ingots and sidecars",
		Long: `Smelt registry types into their published ingots.

--type names one type by its three-part name (e.g. python/astral/lib),
resolved against the repo's declared local registries; --all smelts every
type in them. Both require a smith repository: smelt reads the local path
registries (types: {path: ...}) from .smith/repo.yml and smelts exactly
those directories — nothing else in the repo is ever touched. The version
comes from the type's project-type.json — bump it there to publish a new
release, exactly like a version field in a Python package. The type's
position in the tree must agree with the file (the registry invariant: the
last three path segments are the type name); the smelt fails loudly on a
mismatch rather than publishing an incoherent artifact.

Each smelt writes three files into the type directory:
<flat-name>@v<N>.ingot (a reproducible tar of project-type.json plus the
type's scripts/, help/, and template/), its .sha256 sidecar, and its
.metadata.json capsule (name, version, description, sha256 — everything a
registry needs to index the release without unpacking it). Artifacts
accumulate per version; old versions' artifacts stay on the shelf.

--validate runs every check short of writing: schema validation, the
registry invariants, a trial render of the packaged template (when the
type carries one), and an in-memory pack — but leaves the tree untouched.
Use it in CI or before publishing to confirm a type is smeltable.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			typeName, err := cmd.Flags().GetString("type")
			if err != nil {
				return err
			}
			all, err := cmd.Flags().GetBool("all")
			if err != nil {
				return err
			}
			validate, err := cmd.Flags().GetBool("validate")
			if err != nil {
				return err
			}
			switch {
			case all && typeName != "":
				return fmt.Errorf("smith smelt: --type and --all are mutually exclusive")
			case !all && typeName == "":
				return fmt.Errorf("smith smelt: one of --type <language/flavor/kind> or --all is required")
			case all:
				return runSmeltAll(cmd, validate)
			default:
				return runSmeltType(cmd, typeName, validate)
			}
		},
	}
	cmd.Flags().String("type", "",
		"type to pack, by three-part name (e.g. python/astral/lib); the version comes from its project-type.json")
	cmd.Flags().Bool("all", false,
		"pack every type in the repo's local path registries")
	cmd.Flags().Bool("validate", false,
		"check the type(s) (schema, registry invariants, packability) without writing artifacts")
	return cmd
}

// smeltRoots returns the absolute type roots smelt operates on: the repo's
// declared local path registries (registries[].types.path), resolved
// against the repo root. smelt is repo-scoped — it requires
// .smith/repo.yml and smelts exactly the declared registry directories, so
// a stray project-type.json elsewhere in the repo (docs, examples) is
// never touched.
func smeltRoots() ([]string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("smith smelt: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return nil, fmt.Errorf("smith smelt: not inside a smith repo (no %s found); smelt reads the local registries from it",
			filepath.Join(cacheDirName, repoYMLName))
	}
	cfg, err := config.Load(filepath.Join(repoRoot, cacheDirName, repoYMLName))
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, reg := range cfg.Registries {
		if reg.Types.Path != "" {
			roots = append(roots, filepath.Join(repoRoot, filepath.FromSlash(reg.Types.Path)))
		}
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("smith smelt: no local path registry declared in %s (types: {path: ...}); smelt only smelts local path registries",
			filepath.Join(cacheDirName, repoYMLName))
	}
	return roots, nil
}

// runSmeltType smelts the one type named by --type: the directory
// <root>/<language>/<flavor>/<kind> under the first declared registry root
// that holds it.
func runSmeltType(cmd *cobra.Command, name string, validate bool) error {
	parts := strings.Split(name, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return fmt.Errorf("smith smelt: --type wants <language>/<flavor>/<kind> (e.g. python/astral/lib), got %q", name)
	}
	roots, err := smeltRoots()
	if err != nil {
		return err
	}
	for _, root := range roots {
		dir := filepath.Join(root, filepath.Join(parts...))
		if _, err := os.Stat(filepath.Join(dir, "project-type.json")); err == nil {
			_, err := smeltDir(cmd, dir, validate)
			return err
		}
	}
	return fmt.Errorf("smith smelt: no type %q in the repo's local registries (%s)",
		name, strings.Join(roots, ", "))
}

// runSmeltAll smelts every type directory under the repo's declared local
// registry roots: any directory holding a project-type.json, its last three
// path segments naming the type. Noise directories (VCS, caches,
// dependencies) are skipped; finding nothing is an error.
func runSmeltAll(cmd *cobra.Command, validate bool) error {
	roots, err := smeltRoots()
	if err != nil {
		return err
	}
	var dirs []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				return nil
			}
			if path != root && smeltSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "project-type.json")); err == nil {
				dirs = append(dirs, path)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("smith smelt: %w", err)
		}
	}
	if len(dirs) == 0 {
		return fmt.Errorf("smith smelt: --all found no types in the repo's local registries (%s): no project-type.json anywhere",
			strings.Join(roots, ", "))
	}
	sort.Strings(dirs)
	smelted := 0
	for _, dir := range dirs {
		ok, err := smeltDir(cmd, dir, validate)
		if err != nil {
			return err
		}
		smelted += ok
	}
	verb := "smelted"
	if validate {
		verb = "validated"
	}
	fmt.Fprintf(stdout(cmd), "%s %d type(s)\n", verb, smelted)
	return nil
}

// smeltSkipDir reports whether --all walking should skip a directory by
// name: VCS and tool state, dependency trees, build output.
func smeltSkipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "__pycache__", "dist", "target", "site":
		return true
	}
	return false
}

// smeltDir validates and packs the one type directory at dir, writing the
// ingot, its sidecar, and its metadata capsule into the same directory (the
// artifact shelf). It returns 1 when the type was smelted (0 with
// --validate), for the --all summary.
func smeltDir(cmd *cobra.Command, dir string, validate bool) (int, error) {
	pt, ingotBytes, names, err := smeltType(dir)
	if err != nil {
		return 0, fmt.Errorf("smith smelt: %w", err)
	}

	if validate {
		fmt.Fprintf(stdout(cmd), "valid %s@%d (%s, %d file(s) would be packed)\n",
			pt.Name, pt.Version, dir, len(names))
		return 0, nil
	}

	artifactName := ingot.FileName(pt.Name, pt.Version)
	artifact, sidecar, err := writeArtifact(dir, artifactName, ingotBytes)
	if err != nil {
		return 0, fmt.Errorf("smith smelt: %w", err)
	}
	metadata, err := ingot.WriteMetadata(dir, pt.Name, pt.Version, pt.Description, ingotBytes)
	if err != nil {
		return 0, fmt.Errorf("smith smelt: %w", err)
	}

	out := stdout(cmd)
	for _, name := range names {
		fmt.Fprintf(out, "  packed %s\n", name)
	}
	fmt.Fprintf(out, "wrote %s (%d file(s), %s)\nwrote %s\nwrote %s\n",
		artifact, len(names), ingot.Hash(ingotBytes), sidecar, metadata)
	return 1, nil
}

// smeltType validates a registry type directory (schema via Load, the
// registry-position invariants, a trial render of any packaged template)
// and packs it in memory. Shared by `smith smelt` and `smith publish`.
func smeltType(dir string) (pt *projecttype.ProjectType, ingotBytes []byte, names []string, err error) {
	ptPath := filepath.Join(dir, "project-type.json")
	pt, err = projecttype.Load(ptPath)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := checkRegistryPosition(dir, pt); err != nil {
		return nil, nil, nil, err
	}
	if err := validatePackedTemplate(dir); err != nil {
		return nil, nil, nil, err
	}

	ingotBytes, err = ingot.Pack(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	names, err = ingot.List(ingotBytes)
	if err != nil {
		return nil, nil, nil, err
	}
	return pt, ingotBytes, names, nil
}

// writeArtifact writes <flat-name>@v<N>.ingot and its .sha256 sidecar into
// dir, returning both paths.
func writeArtifact(dir, artifactName string, ingotBytes []byte) (artifact, sidecar string, err error) {
	artifact = filepath.Join(dir, artifactName)
	if err := os.WriteFile(artifact, ingotBytes, 0o644); err != nil {
		return "", "", fmt.Errorf("writing %s: %w", artifact, err)
	}
	sidecar = artifact + ".sha256"
	sidecarBody := fmt.Sprintf("%s  %s\n", strings.TrimPrefix(ingot.Hash(ingotBytes), "sha256:"), artifactName)
	if err := os.WriteFile(sidecar, []byte(sidecarBody), 0o644); err != nil {
		return "", "", fmt.Errorf("writing %s: %w", sidecar, err)
	}
	return artifact, sidecar, nil
}

// validatePackedTemplate renders the type's packaged template (when the
// type carries one) into a throwaway directory with the manifest's default
// values. A template that cannot render — malformed placeholders in file
// names, references to undeclared variables, foreign template syntax —
// fails the smelt here, at authoring time, instead of at scaffold time.
func validatePackedTemplate(dir string) error {
	vdir := filepath.Join(dir, "template")
	manifestPath := filepath.Join(vdir, jig.TemplateDirName, jig.ManifestFileName)
	if _, err := os.Stat(manifestPath); errors.Is(err, os.ErrNotExist) {
		return nil // no template packed: nothing to validate
	} else if err != nil {
		return fmt.Errorf("checking %s: %w", manifestPath, err)
	}
	manifest, err := jig.LoadManifest(manifestPath)
	if err != nil {
		return fmt.Errorf("packaged template: %w", err)
	}
	tmp, err := os.MkdirTemp("", "smith-smelt-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	defaults, err := manifest.Defaults()
	if err != nil {
		return fmt.Errorf("packaged template defaults: %w", err)
	}
	if _, err := jig.Render(vdir, tmp, defaults, jig.Options{}); err != nil {
		return fmt.Errorf("packaged template does not render with its manifest defaults: %w", err)
	}
	return nil
}

// checkRegistryPosition enforces the registry invariant on disk: the type
// directory's last three path segments must read <language>/<flavor>/<kind>
// and match project-type.json's "name". The version is the file's alone —
// the tree holds the current source per type, and artifacts accumulate
// versioned on the shelf.
func checkRegistryPosition(dir string, pt *projecttype.ProjectType) error {
	segs := strings.Split(filepath.ToSlash(dir), "/")
	if len(segs) < 3 {
		return fmt.Errorf("%s: type directory must sit at <language>/<flavor>/<kind>", dir)
	}
	name := strings.Join(segs[len(segs)-3:], "/")
	if name != pt.Name {
		return fmt.Errorf("%s: path implies type %q but project-type.json declares %q", dir, name, pt.Name)
	}
	return nil
}
