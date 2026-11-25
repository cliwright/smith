package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cliwright/jig"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/projecttype"
)

// newSmeltCmd is `smith smelt` — pack a registry type directory into its
// ingot (smelting raw source into the published artifact).
func newSmeltCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "smelt",
		Short: "Pack a type directory into its ingot and sidecar",
		Long: `Smelt a type directory into its published ingot.

--path names a registry-layout type version directory — the path holding
project-type.json, e.g. python/astral/lib/v1. The directory's position in
the tree must agree with the file (the registry invariant: the last three
path segments are the type name, and the version directory is v<N> matching
the file's "version"). The smelt fails loudly on a mismatch rather than
publishing an incoherent artifact.

Writes <flat-name>.ingot (a reproducible tar archive of project-type.json
plus the type's scripts/ and help/) and its .sha256 sidecar into the
directory. CI (the registry repo's "task publish") invokes this for every
type; the sidecar is what "smith sync" verifies the download against.

--validate runs every check short of writing: schema validation, the
registry invariants, a trial render of the packaged template (when the
type carries one), and an in-memory pack — but leaves the directory
untouched. Use it in CI or before publishing to confirm a type is
smeltable.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := cmd.Flags().GetString("path")
			if err != nil {
				return err
			}
			if path == "" {
				return fmt.Errorf("smith smelt: --path is required (the type version directory, e.g. python/astral/lib/v1)")
			}
			validate, err := cmd.Flags().GetBool("validate")
			if err != nil {
				return err
			}
			return runSmelt(cmd, path, validate)
		},
	}
	cmd.Flags().String("path", "",
		"type version directory to pack (registry layout: <language>/<flavor>/<kind>/v<N>)")
	cmd.Flags().Bool("validate", false,
		"check the type (schema, registry invariants, packability) without writing the ingot or sidecar")
	return cmd
}

func runSmelt(cmd *cobra.Command, arg string, validate bool) error {
	dir, err := filepath.Abs(arg)
	if err != nil {
		return fmt.Errorf("smith smelt: %w", err)
	}
	pt, ingotBytes, names, err := smeltType(dir)
	if err != nil {
		return fmt.Errorf("smith smelt: %w", err)
	}

	if validate {
		fmt.Fprintf(stdout(cmd), "valid %s@%d (%s, %d file(s) would be packed)\n",
			pt.Name, pt.Version, arg, len(names))
		return nil
	}

	artifactName := ingot.FileName(pt.Name, pt.Version)
	artifact, sidecar, err := writeArtifact(dir, artifactName, ingotBytes)
	if err != nil {
		return fmt.Errorf("smith smelt: %w", err)
	}

	out := stdout(cmd)
	for _, name := range names {
		fmt.Fprintf(out, "  packed %s\n", name)
	}
	fmt.Fprintf(out, "wrote %s (%d file(s), %s)\nwrote %s\n",
		artifact, len(names), ingot.Hash(ingotBytes), sidecar)
	return nil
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

// writeArtifact writes <flat-name>.ingot and its .sha256 sidecar into dir,
// returning both paths.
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
// version directory's path tail must read <name>/v<N> with the name matching
// project-type.json's "name" and N its "version".
func checkRegistryPosition(dir string, pt *projecttype.ProjectType) error {
	base := filepath.Base(dir)
	if want := "v" + strconv.Itoa(pt.Version); base != want {
		return fmt.Errorf("%s: version directory is %q but project-type.json declares version %d (registry layout wants %q)",
			dir, base, pt.Version, want)
	}
	segs := strings.Split(filepath.ToSlash(filepath.Dir(dir)), "/")
	if len(segs) < 3 {
		return fmt.Errorf("%s: type directory must sit at <language>/<flavor>/<kind>/v<N>", dir)
	}
	name := strings.Join(segs[len(segs)-3:], "/")
	if name != pt.Name {
		return fmt.Errorf("%s: path implies type %q but project-type.json declares %q", dir, name, pt.Name)
	}
	return nil
}
