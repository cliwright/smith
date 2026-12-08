package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/ingot"
)

// writeRegistryTypeDir creates a registry-layout type directory
// <root>/<lang>/<flavor>/<kind> with the given files and returns it.
func writeRegistryTypeDir(t *testing.T, root, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(name))
	for fileName, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(fileName))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// writeSmeltRepo makes root a smith repo whose local path registry is the
// repo root itself (types live at <root>/<lang>/<flavor>/<kind>) — smelt
// requires .smith/repo.yml and smelts only declared local registries.
func writeSmeltRepo(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, ".smith")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "version: 1\nname: mock\n" +
		"registries:\n  - name: local\n    types: {path: .}\n" +
		"workspace:\n  project_roots:\n    - libs\n"
	if err := os.WriteFile(filepath.Join(dir, "repo.yml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const smeltTypeContent = `{"name":"python/astral/lib","version":1,"description":"Python library on the Astral toolchain","tools":["python","uv"],"targets":{"build":["uv build"]}}`

func TestSmeltWritesIngotSidecarAndMetadata(t *testing.T) {
	root := t.TempDir()
	dir := writeRegistryTypeDir(t, root, "python/astral/lib", map[string]string{
		"project-type.json": smeltTypeContent,
		"scripts/build.sh":  "#!/bin/sh\necho build\n",
		"help/project.md":   "# project\n",
	})
	writeSmeltRepo(t, root)
	t.Chdir(root)
	out, err := run(t, "smelt", "--type", "python/astral/lib")
	if err != nil {
		t.Fatalf("smelt: %v\noutput:\n%s", err, out)
	}

	artifact := filepath.Join(dir, "python-astral-lib@v1.ingot")
	ingotBytes, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatalf("ingot missing: %v", err)
	}
	names, err := ingot.List(ingotBytes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "help/project.md,project-type.json,scripts/build.sh" {
		t.Errorf("ingot entries = %v", names)
	}

	sidecar, err := os.ReadFile(artifact + ".sha256")
	if err != nil {
		t.Fatalf("sidecar missing: %v", err)
	}
	hexHash := strings.TrimPrefix(ingot.Hash(ingotBytes), "sha256:")
	want := fmt.Sprintf("%s  python-astral-lib@v1.ingot\n", hexHash)
	if string(sidecar) != want {
		t.Errorf("sidecar = %q, want %q", sidecar, want)
	}

	metadataBytes, err := os.ReadFile(filepath.Join(dir, "python-astral-lib@v1.metadata.json"))
	if err != nil {
		t.Fatalf("metadata capsule missing: %v", err)
	}
	var meta ingot.Metadata
	if err := json.Unmarshal(metadataBytes, &meta); err != nil {
		t.Fatalf("metadata is not valid JSON: %v", err)
	}
	if meta.Name != "python/astral/lib" || meta.Version != 1 ||
		meta.Description != "Python library on the Astral toolchain" || meta.SHA256 != hexHash {
		t.Errorf("metadata = %+v, want name/version/description/sha256 of the smelted artifact", meta)
	}

	// Packing again is byte-identical (reproducibility) — the first pack's
	// own artifacts (ingot, sidecar, metadata) are excluded from the second.
	if _, err := run(t, "smelt", "--type", "python/astral/lib"); err != nil {
		t.Fatalf("second smelt: %v", err)
	}
	again, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(ingotBytes) {
		t.Error("re-packing the same directory produced a different ingot")
	}
}

// The version is the file's alone: smelt takes the type name, packs whatever
// version project-type.json declares, and names the artifacts accordingly.
func TestSmeltVersionComesFromTheFile(t *testing.T) {
	root := t.TempDir()
	dir := writeRegistryTypeDir(t, root, "python/astral/lib", map[string]string{
		"project-type.json": strings.Replace(smeltTypeContent, `"version":1`, `"version":3`, 1),
	})
	writeSmeltRepo(t, root)
	t.Chdir(root)
	if _, err := run(t, "smelt", "--type", "python/astral/lib"); err != nil {
		t.Fatalf("smelt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "python-astral-lib@v3.ingot")); err != nil {
		t.Errorf("want python-astral-lib@v3.ingot on the shelf: %v", err)
	}
}

func TestSmeltEnforcesRegistryPosition(t *testing.T) {
	root := t.TempDir()
	writeRegistryTypeDir(t, root, "python/other/lib", map[string]string{
		"project-type.json": smeltTypeContent, // declares python/astral/lib
	})
	writeSmeltRepo(t, root)
	t.Chdir(root)
	_, err := run(t, "smelt", "--type", "python/other/lib")
	if err == nil || !strings.Contains(err.Error(), `path implies type "python/other/lib"`) {
		t.Fatalf("error = %v, want name-mismatch error", err)
	}
}

func TestSmeltRefusesUnknownType(t *testing.T) {
	root := t.TempDir()
	writeSmeltRepo(t, root)
	t.Chdir(root)
	_, err := run(t, "smelt", "--type", "python/astral/lib")
	if err == nil || !strings.Contains(err.Error(), `no type "python/astral/lib"`) {
		t.Fatalf("error = %v, want missing-type error", err)
	}
}

// TestSmeltOutsideRepoErrors: smelt is repo-scoped — without
// .smith/repo.yml it refuses rather than walking whatever tree it happens
// to be in.
func TestSmeltOutsideRepoErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"smelt", "--all"}, {"smelt", "--type", "python/astral/lib"}} {
		_, err := run(t, args...)
		if err == nil || !strings.Contains(err.Error(), "not inside a smith repo") {
			t.Errorf("%v: error = %v, want the not-in-a-repo error", args, err)
		}
	}
}

func TestSmeltRequiresTypeOrAll(t *testing.T) {
	_, err := run(t, "smelt")
	if err == nil || !strings.Contains(err.Error(), "one of --type") {
		t.Fatalf("error = %v, want the --type/--all guard", err)
	}
	_, err = run(t, "smelt", "--type", "python/astral/lib", "--all")
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v, want the mutual-exclusion error", err)
	}
}

// --all smelts every type found under the current directory, skipping
// hidden tool-state directories, and summarizes.
func TestSmeltAll(t *testing.T) {
	root := t.TempDir()
	writeRegistryTypeDir(t, root, "python/astral/lib", map[string]string{
		"project-type.json": smeltTypeContent,
	})
	writeRegistryTypeDir(t, root, "repo/uv/workspace", map[string]string{
		"project-type.json": `{"name":"repo/uv/workspace","version":2,"description":"uv workspace","tools":["uv"],"targets":{"sync":["uv sync"]}}`,
	})
	// Hidden tool state must never be smelted, however deep.
	hidden := filepath.Join(root, ".smith", "types", "mock", "std", "lib@v1")
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hidden, "project-type.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSmeltRepo(t, root)
	t.Chdir(root)

	out, err := run(t, "smelt", "--all")
	if err != nil {
		t.Fatalf("smelt --all: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "smelted 2 type(s)") {
		t.Errorf("output missing the summary:\n%s", out)
	}
	for _, artifact := range []string{
		"python/astral/lib/python-astral-lib@v1.ingot",
		"python/astral/lib/python-astral-lib@v1.metadata.json",
		"repo/uv/workspace/repo-uv-workspace@v2.ingot",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(artifact))); err != nil {
			t.Errorf("artifact missing: %s (%v)", artifact, err)
		}
	}
}

func TestSmeltAllFindsNothing(t *testing.T) {
	root := t.TempDir()
	writeSmeltRepo(t, root)
	t.Chdir(root)
	_, err := run(t, "smelt", "--all")
	if err == nil || !strings.Contains(err.Error(), "found no types") {
		t.Fatalf("error = %v, want the no-types error", err)
	}
}

// TestSmeltAllIgnoresStrayProjectTypeJSON: the reported bug — a
// project-type.json outside the declared registry (a docs example) must
// never be smelted, and its registry-invariant mismatch must not error.
func TestSmeltAllIgnoresStrayProjectTypeJSON(t *testing.T) {
	root := t.TempDir()
	writeRegistryTypeDir(t, root, "python/astral/lib", map[string]string{
		"project-type.json": smeltTypeContent,
	})
	writeSmeltRepo(t, root)
	// Stray example outside the declared registry... with path "." the
	// registry IS the repo root, so put the type tree under types/ and
	// declare that instead: the stray example then sits outside it.
	typeRoot := filepath.Join(root, "types")
	if err := os.MkdirAll(typeRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "python"), filepath.Join(typeRoot, "python")); err != nil {
		t.Fatal(err)
	}
	content := "version: 1\nname: mock\n" +
		"registries:\n  - name: local\n    types: {path: types}\n" +
		"workspace:\n  project_roots:\n    - libs\n"
	if err := os.WriteFile(filepath.Join(root, ".smith", "repo.yml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	writeRegistryTypeDir(t, root, "docs/examples", map[string]string{
		"project-type.json": smeltTypeContent, // a docs example, not a type
	})
	t.Chdir(root)
	out, err := run(t, "smelt", "--all")
	if err != nil {
		t.Fatalf("smelt --all: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "smelted 1 type(s)") {
		t.Errorf("output = %q, want exactly the one registry type", out)
	}
	if strings.Contains(out, "docs") {
		t.Errorf("stray example was touched:\n%s", out)
	}
}

func TestSmeltValidTemplateSmelts(t *testing.T) {
	root := t.TempDir()
	writeRegistryTypeDir(t, root, "python/astral/lib", map[string]string{
		"project-type.json":                    smeltTypeContent,
		"template/{{.PROJECT_NAME}}/jig.json":  `{"version":1,"variables":{"PROJECT_NAME":{"default":"demo"}}}`,
		"template/{{.PROJECT_NAME}}/README.md": "# {{.PROJECT_NAME}}\n",
	})
	writeSmeltRepo(t, root)
	t.Chdir(root)
	if _, err := run(t, "smelt", "--type", "python/astral/lib"); err != nil {
		t.Fatalf("smelt with a valid template: %v", err)
	}
	if _, err := run(t, "smelt", "--type", "python/astral/lib", "--validate"); err != nil {
		t.Fatalf("smelt --validate with a valid template: %v", err)
	}
}

func TestSmeltBrokenTemplateFails(t *testing.T) {
	manifest := `{"version":1,"variables":{"PROJECT_NAME":{"default":"demo"},"EMAIL":{"default":"a@b.c"}}}`
	tests := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "malformed placeholder in a file name",
			files: map[string]string{
				"template/{{.PROJECT_NAME}}/jig.json":                       manifest,
				"template/{{.PROJECT_NAME}}/tests/test_{{.PROJECT_NAME}.py": "x\n",
			},
		},
		{
			name: "undeclared variable in a file body",
			files: map[string]string{
				"template/{{.PROJECT_NAME}}/jig.json":       manifest,
				"template/{{.PROJECT_NAME}}/pyproject.toml": "email = \"{{.EMIAL}}\"\n",
			},
		},
		{
			name: "foreign template syntax",
			files: map[string]string{
				"template/{{.PROJECT_NAME}}/jig.json":    manifest,
				"template/{{.PROJECT_NAME}}/__init__.py": "\"\"\"{{ cookiecutter.project_slug }}\"\"\"\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.files["project-type.json"] = smeltTypeContent
			dir := writeRegistryTypeDir(t, root, "python/astral/lib", tt.files)
			writeSmeltRepo(t, root)
			t.Chdir(root)
			_, err := run(t, "smelt", "--type", "python/astral/lib")
			if err == nil || !strings.Contains(err.Error(), "packaged template") {
				t.Fatalf("error = %v, want a packaged-template failure", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".ingot") {
					t.Errorf("broken template still produced %s", e.Name())
				}
			}
		})
	}
}

func TestSmeltValidateWritesNothing(t *testing.T) {
	root := t.TempDir()
	dir := writeRegistryTypeDir(t, root, "python/astral/lib", map[string]string{
		"project-type.json": smeltTypeContent,
		"scripts/build.sh":  "#!/bin/sh\necho build\n",
	})
	writeSmeltRepo(t, root)
	t.Chdir(root)
	out, err := run(t, "smelt", "--type", "python/astral/lib", "--validate")
	if err != nil {
		t.Fatalf("smelt --validate: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "valid python/astral/lib@1") {
		t.Errorf("output = %q, want a valid summary", out)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".ingot") || strings.HasSuffix(e.Name(), ".sha256") || strings.HasSuffix(e.Name(), ".metadata.json") {
			t.Errorf("--validate wrote %s", e.Name())
		}
	}

	// A directory failing the registry invariant fails --validate too.
	writeRegistryTypeDir(t, root, "python/other/lib", map[string]string{
		"project-type.json": smeltTypeContent, // declares python/astral/lib
	})
	_, err = run(t, "smelt", "--type", "python/other/lib", "--validate")
	if err == nil || !strings.Contains(err.Error(), `path implies type "python/other/lib"`) {
		t.Fatalf("error = %v, want name-mismatch error", err)
	}
}
