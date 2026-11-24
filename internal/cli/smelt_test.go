package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/ingot"
)

// writeRegistryTypeDir creates a registry-layout type directory
// <root>/<lang>/<flavor>/<kind>/v<N> with the given files and returns the
// version directory.
func writeRegistryTypeDir(t *testing.T, root, name string, version int, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(fmt.Sprintf("%s/v%d", name, version)))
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

const smeltTypeContent = `{"name":"python/astral/lib","version":1,"description":"Python library on the Astral toolchain","tools":["python","uv"],"targets":{"build":["uv build"]}}`

func TestSmeltWritesIngotAndSidecar(t *testing.T) {
	root := t.TempDir()
	dir := writeRegistryTypeDir(t, root, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
		"scripts/build.sh":  "#!/bin/sh\necho build\n",
		"help/project.md":   "# project\n",
	})
	out, err := run(t, "smelt", "--path", dir)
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
	want := fmt.Sprintf("%s  python-astral-lib@v1.ingot\n", strings.TrimPrefix(ingot.Hash(ingotBytes), "sha256:"))
	if string(sidecar) != want {
		t.Errorf("sidecar = %q, want %q", sidecar, want)
	}

	// Packing again is byte-identical (reproducibility) — the first pack's
	// own artifact is excluded from the second.
	if _, err := run(t, "smelt", "--path", dir); err != nil {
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

func TestSmeltEnforcesRegistryPosition(t *testing.T) {
	root := t.TempDir()

	// Version directory does not match the file's version.
	badVersion := writeRegistryTypeDir(t, root, "python/astral/lib", 2, map[string]string{
		"project-type.json": smeltTypeContent, // declares version 1
	})
	_, err := run(t, "smelt", "--path", badVersion)
	if err == nil || !strings.Contains(err.Error(), `version directory is "v2"`) {
		t.Fatalf("error = %v, want version-mismatch error", err)
	}

	// Path name does not match the file's name.
	badName := writeRegistryTypeDir(t, root, "python/other/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent, // declares python/astral/lib
	})
	_, err = run(t, "smelt", "--path", badName)
	if err == nil || !strings.Contains(err.Error(), `path implies type "python/other/lib"`) {
		t.Fatalf("error = %v, want name-mismatch error", err)
	}
}

func TestSmeltRefusesNonTypeDir(t *testing.T) {
	_, err := run(t, "smelt", "--path", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "project-type.json") {
		t.Fatalf("error = %v, want missing-type error", err)
	}
}

func TestSmeltRequiresPathFlag(t *testing.T) {
	_, err := run(t, "smelt")
	if err == nil || !strings.Contains(err.Error(), "--path is required") {
		t.Fatalf("error = %v, want the --path guard", err)
	}
}

func TestSmeltValidTemplateSmelts(t *testing.T) {
	root := t.TempDir()
	dir := writeRegistryTypeDir(t, root, "python/astral/lib", 1, map[string]string{
		"project-type.json":                    smeltTypeContent,
		"template/{{.PROJECT_NAME}}/jig.json":  `{"version":1,"variables":{"PROJECT_NAME":{"default":"demo"}}}`,
		"template/{{.PROJECT_NAME}}/README.md": "# {{.PROJECT_NAME}}\n",
	})
	if _, err := run(t, "smelt", "--path", dir); err != nil {
		t.Fatalf("smelt with a valid template: %v", err)
	}
	if _, err := run(t, "smelt", "--path", dir, "--validate"); err != nil {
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
			dir := writeRegistryTypeDir(t, root, "python/astral/lib", 1, tt.files)
			_, err := run(t, "smelt", "--path", dir)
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
	dir := writeRegistryTypeDir(t, root, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
		"scripts/build.sh":  "#!/bin/sh\necho build\n",
	})
	out, err := run(t, "smelt", "--path", dir, "--validate")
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
		if strings.HasSuffix(e.Name(), ".ingot") || strings.HasSuffix(e.Name(), ".sha256") {
			t.Errorf("--validate wrote %s", e.Name())
		}
	}

	// A directory failing the registry invariant fails --validate too.
	badName := writeRegistryTypeDir(t, root, "python/other/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent, // declares python/astral/lib
	})
	_, err = run(t, "smelt", "--path", badName, "--validate")
	if err == nil || !strings.Contains(err.Error(), `path implies type "python/other/lib"`) {
		t.Fatalf("error = %v, want name-mismatch error", err)
	}
}
