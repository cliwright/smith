package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/ingot"
)

// writeNewRepo creates an initialized repo whose single local registry reads
// types and templates from sibling dirs.
func writeNewRepo(t *testing.T, repo string) {
	t.Helper()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoYML := "version: 1\nname: mock\n" +
		"# Registry sources, in priority order: first match wins.\n" +
		"registries:\n" +
		"  - name: local\n" +
		"    types: {path: types}\n" +
		"    templates: {path: templates}\n" +
		"workspace:\n  project_roots:\n    - libs\n"
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(repoYML), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeTemplate creates a jig template <name>/v<N> under the repo's
// templates dir: {{.PROJECT_NAME}}/jig.json plus the given files
// (slash-relative to {{.PROJECT_NAME}}).
func writeTemplate(t *testing.T, repo, name string, version int, files map[string]string) {
	t.Helper()
	skel := filepath.Join(repo, "templates", filepath.FromSlash(name),
		"v"+strconv.Itoa(version), "{{.PROJECT_NAME}}")
	manifest := `{"version": 1, "variables": {"PROJECT_NAME": {"default": "my-project", "prompt": "Project name"}}}`
	all := map[string]string{"jig.json": manifest}
	for rel, content := range files {
		all[rel] = content
	}
	for rel, content := range all {
		p := filepath.Join(skel, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// writeTypeSource creates the source tree <repo>/types/<name>: a minimal
// project-type.json (declaring the given version) plus, when files is
// non-nil, a template skeleton (jig.json plus the given files,
// slash-relative to {{.PROJECT_NAME}}). It returns the type directory.
func writeTypeSource(t *testing.T, repo, name string, version int, files map[string]string) string {
	t.Helper()
	vdir := filepath.Join(repo, "types", filepath.FromSlash(name))
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		t.Fatal(err)
	}
	pt := fmt.Sprintf(`{"name": %q, "version": %d, "description": "x", "tools": ["uv"], "targets": {"build": ["uv build"]}}`, name, version)
	if err := os.WriteFile(filepath.Join(vdir, "project-type.json"), []byte(pt), 0o644); err != nil {
		t.Fatal(err)
	}
	if files != nil {
		skel := filepath.Join(vdir, "template", "{{.PROJECT_NAME}}")
		all := map[string]string{
			"jig.json": `{"version": 1, "variables": {"PROJECT_NAME": {"default": "my-project"}}}`,
		}
		for rel, content := range files {
			all[rel] = content
		}
		for rel, content := range all {
			p := filepath.Join(skel, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return vdir
}

// writeShelfIngot packs the given files into an ingot and writes it with
// its sidecar onto a type's shelf; files == nil packs the source tree as it
// stands (what smith smelt does). Returns the artifact path. The shelf is
// how an earlier published version stays reachable once the source tree has
// moved on.
func writeShelfIngot(t *testing.T, repo, name string, version int, files map[string]string) string {
	t.Helper()
	var packed []byte
	if files != nil {
		packed = packFilesForTest(t, files)
	} else {
		var err error
		packed, err = ingot.Pack(filepath.Join(repo, "types", filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("ingot.Pack: %v", err)
		}
	}
	artifact := filepath.Join(repo, "types", filepath.FromSlash(name), ingot.FileName(name, version))
	if err := os.WriteFile(artifact, packed, 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := fmt.Sprintf("%s  %s\n", strings.TrimPrefix(ingot.Hash(packed), "sha256:"), ingot.FileName(name, version))
	if err := os.WriteFile(artifact+".sha256", []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}
	return artifact
}

// writeSmeltedType writes the source tree and then packs it the way smith
// smelt does: <flat-name>@v<N>.ingot plus its .sha256 sidecar on the shelf.
// It returns the artifact path.
func writeSmeltedType(t *testing.T, repo, name string, version int, files map[string]string) string {
	t.Helper()
	writeTypeSource(t, repo, name, version, files)
	return writeShelfIngot(t, repo, name, version, nil)
}

// writeVars renders values to a JSON vars file for non-interactive renders.
func writeVars(t *testing.T, values map[string]string) string {
	t.Helper()
	data, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "vars.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func projectRoots(t *testing.T, repo string) []string {
	t.Helper()
	cfg, err := config.Load(filepath.Join(repo, ".smith", "repo.yml"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	paths := make([]string, len(cfg.Workspace.ProjectRoots))
	for i, r := range cfg.Workspace.ProjectRoots {
		paths[i] = r.Path
	}
	return paths
}

func TestNewScaffoldsAndDeclaresRoot(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "python/std/lib", 1, map[string]string{
		"smith.yml": "version: 1\n",
		"README.md": "# {{.PROJECT_NAME}}\n",
	})
	t.Chdir(repo)

	out, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}

	readme, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "README.md"))
	if err != nil {
		t.Fatalf("rendered README missing: %v", err)
	}
	if string(readme) != "# widget\n" {
		t.Errorf("README = %q, want rendered project name", readme)
	}
	if count := countOccurrences(projectRoots(t, repo), "libs"); count != 1 {
		t.Errorf("project_roots want libs exactly once, got %v", projectRoots(t, repo))
	}
	data, err := os.ReadFile(filepath.Join(repo, ".smith", "repo.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# Registry sources, in priority order") {
		t.Error("repo.yml lost its comments")
	}
	if !strings.Contains(out, "Created project from template python/std/lib/v1 under libs/") {
		t.Errorf("output missing summary:\n%s", out)
	}
}

func TestNewAppendsRootWhenMissing(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "go/std/tool", 3, map[string]string{"smith.yml": "version: 1\n"})
	t.Chdir(repo)

	out, err := run(t, "new", "go/std/tool", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "wrench"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}
	if !slices.Contains(projectRoots(t, repo), "tools") {
		t.Errorf("project_roots = %v, want tools appended", projectRoots(t, repo))
	}
	if !strings.Contains(out, "Added tools to workspace.project_roots") {
		t.Errorf("output missing root-append notice:\n%s", out)
	}
	raw, _ := os.ReadFile(filepath.Join(repo, ".smith", "repo.yml"))
	if !strings.Contains(string(raw), "# Registry sources, in priority order: first match wins.") {
		t.Error("repo.yml lost its registry comment")
	}
}

func TestNewArgValidation(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	t.Chdir(repo)

	tests := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"new", "python"}, "want <language>/<flavor>/<kind>"},
		{[]string{"new", "python/std/lib/extra"}, "want <language>/<flavor>/<kind>"},
		{[]string{"new", "python//lib"}, "want <language>/<flavor>/<kind>"},
		{[]string{"new", "python/std/widget"}, `unknown kind "widget"`},
		{[]string{"new", "python/std/lib", "--version", "-2"}, "must be a positive integer"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			_, err := run(t, tt.args...)
			if err == nil {
				t.Fatalf("%v succeeded, want error containing %q", tt.args, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestNewOutsideRepo(t *testing.T) {
	t.Chdir(t.TempDir())
	_, err := run(t, "new", "python/std/lib")
	if err == nil || !strings.Contains(err.Error(), "not a Smith repository") {
		t.Fatalf("error = %v, want not-a-repo", err)
	}
}

// A type no registry holds produces the not-found error naming every
// searched source — remote registries included.
func TestNewNotFoundListsAllSources(t *testing.T) {
	f := newFakeRegistries(t)
	useFakeRegistries(t, f)
	idx := newFakeIndexRegistry(t, nil)
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"cliwright", "git: https://github.com/cliwright/smith-project-types"},
		{"published", "index: " + idx.url()},
	}, nil)
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib")
	if err == nil {
		t.Fatal("new succeeded, want the not-found error")
	}
	for _, want := range []string{
		`no template "python/std/lib" found (searched:`,
		"https://github.com/cliwright/smith-project-types",
		idx.url(),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

func TestNewTemplateNotFoundListsSearched(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib")
	want := `no template "python/std/lib" found (searched:`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want substring %q", err, want)
	}
}

func TestNewDefaultsToLatestVersion(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "python/std/lib", 1, map[string]string{"VERSION.txt": "one"})
	writeTemplate(t, repo, "python/std/lib", 2, map[string]string{"VERSION.txt": "two"})
	t.Chdir(repo)

	out, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "two" {
		t.Errorf("rendered %q, want latest version v2", data)
	}
	if !strings.Contains(out, "template python/std/lib/v2") {
		t.Errorf("output should name the resolved version:\n%s", out)
	}
}

func TestNewVersionFlagSelects(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "python/std/lib", 1, map[string]string{"VERSION.txt": "one"})
	writeTemplate(t, repo, "python/std/lib", 2, map[string]string{"VERSION.txt": "two"})
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib", "--version", "1",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one" {
		t.Errorf("rendered %q, want --version 1 content", data)
	}
}

func TestNewVarFlagOverridesVarsFile(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "python/std/lib", 1, map[string]string{"smith.yml": "version: 1\n"})
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "from-file"}),
		"--var", "PROJECT_NAME=from-flag")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if info, statErr := os.Stat(filepath.Join(repo, "libs", "from-flag")); statErr != nil || !info.IsDir() {
		t.Errorf("--var should override --vars-file (stat err = %v)", statErr)
	}
}

func TestNewFirstProviderWins(t *testing.T) {
	repo := t.TempDir()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoYML := "version: 1\nname: mock\n" +
		"registries:\n" +
		"  - name: one\n" +
		"    types: {path: types-one}\n" +
		"    templates: {path: templates-one}\n" +
		"  - name: two\n" +
		"    types: {path: types-two}\n" +
		"    templates: {path: templates-two}\n" +
		"workspace:\n  project_roots:\n    - libs\n"
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(repoYML), 0o644); err != nil {
		t.Fatal(err)
	}
	skel := filepath.Join("templates-one", "python", "std", "lib", "v1", "{{.PROJECT_NAME}}")
	for _, p := range []string{filepath.Join(skel, "jig.json"), filepath.Join(skel, "ORIGIN.txt")} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		content := `{"version": 1, "variables": {"PROJECT_NAME": {"default": "x"}}}`
		if filepath.Base(p) == "ORIGIN.txt" {
			content = "registry-one"
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "ORIGIN.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "registry-one" {
		t.Errorf("rendered from %q, want the first providing registry", data)
	}
}

const validTypeJSON = `{"name": "python/acme/lib", "version": 1, "description": "acme python lib", "tools": ["uv"], "targets": {"build": ["uv build"]}}`

func TestNewTypeKindScaffoldsValidatesAndHintsSmelt(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "smith/std/type", 1, map[string]string{
		"project-type.json": validTypeJSON,
	})
	t.Chdir(repo)

	out, err := run(t, "new", "smith/std/type",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "python/acme/lib"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "Validated python/acme/lib@1") {
		t.Errorf("output missing validation line:\n%s", out)
	}
	if !strings.Contains(out, "next: smith smelt --type python/acme/lib") {
		t.Errorf("output missing smelt hint:\n%s", out)
	}
	if slices.Contains(projectRoots(t, repo), "types") {
		t.Errorf("project_roots = %v, want types NOT appended (a type tree is not a project)", projectRoots(t, repo))
	}
}

func TestNewTypeKindValidationFailures(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "name disagrees with the path",
			content: `{"name": "python/other/lib", "version": 1, "description": "x", "tools": ["uv"], "targets": {"build": ["uv build"]}}`,
			wantErr: "registry-layout check",
		},
		{
			name:    "schema violation",
			content: `{"name": "python/acme/lib", "version": 1}`,
			wantErr: "scaffolded type is invalid",
		},
		{
			name:    "not JSON",
			content: `{not json`,
			wantErr: "scaffolded type is invalid",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := t.TempDir()
			writeNewRepo(t, repo)
			writeTemplate(t, repo, "smith/std/type", 1, map[string]string{
				"project-type.json": tt.content,
			})
			t.Chdir(repo)

			_, err := run(t, "new", "smith/std/type",
				"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "python/acme/lib"}))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
			if slices.Contains(projectRoots(t, repo), "types") {
				t.Errorf("project_roots = %v, want types NOT appended on validation failure", projectRoots(t, repo))
			}
		})
	}
}

func TestNewTypeKindNoManifestIsANote(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "smith/std/type", 1, map[string]string{"README.md": "docs only"})
	t.Chdir(repo)

	out, err := run(t, "new", "smith/std/type",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "python/acme/lib"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "no new project-type.json") {
		t.Errorf("output missing note:\n%s", out)
	}
	if slices.Contains(projectRoots(t, repo), "types") {
		t.Errorf("project_roots = %v, want types NOT appended even on a successful render", projectRoots(t, repo))
	}
}

func TestNewTypeKindMultipleManifestsFail(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "smith/std/type", 1, map[string]string{
		"acme/lib/project-type.json":  validTypeJSON,
		"acme/tool/project-type.json": validTypeJSON,
	})
	t.Chdir(repo)

	_, err := run(t, "new", "smith/std/type",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "python"}))
	if err == nil || !strings.Contains(err.Error(), "expected exactly one new project-type.json") {
		t.Fatalf("error = %v, want multiple-manifests error", err)
	}
}

// Scaffolding a type that already exists in the tree refuses to overwrite
// it — a version bump is an edit to the existing project-type.json, not a
// second tree.
func TestNewTypeKindRefusesExistingType(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "smith/std/type", 1, map[string]string{
		"project-type.json": validTypeJSON,
	})
	t.Chdir(repo)
	// The type already lives in the tree.
	writeTypeSource(t, repo, "python/acme/lib", 1, nil)

	_, err := run(t, "new", "smith/std/type",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "python/acme/lib"}))
	if err == nil || !strings.Contains(err.Error(), "would overwrite") {
		t.Fatalf("error = %v, want the overwrite refusal", err)
	}
}

func TestNewFallsBackToSmeltedIngot(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeSmeltedType(t, repo, "python/std/lib", 1, map[string]string{
		"smith.yml": "version: 1\n",
		"README.md": "# {{.PROJECT_NAME}} from ingot\n",
	})
	// Edits after smelting must NOT leak into the render: the packaged,
	// sidecar-verified bytes are what get rendered.
	vdir := filepath.Join(repo, "types", "python", "std", "lib")
	readme := filepath.Join(vdir, "template", "{{.PROJECT_NAME}}", "README.md")
	if err := os.WriteFile(readme, []byte("edited after smelt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	out, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "# widget from ingot\n" {
		t.Errorf("README = %q, want the packaged (pre-edit) content", data)
	}
	if !strings.Contains(out, `ingot python-std-lib@v1.ingot (registry "local")`) {
		t.Errorf("output missing ingot source line:\n%s", out)
	}
}

// The source tree holds the current version; earlier versions stay
// renderable from their shelf ingots. The default is the file's version,
// --version reaches back to a shelf artifact.
func TestNewIngotFallbackVersionSelection(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeSmeltedType(t, repo, "python/std/lib", 2, map[string]string{"VERSION.txt": "two"})
	writeShelfIngot(t, repo, "python/std/lib", 1, map[string]string{
		"template/{{.PROJECT_NAME}}/jig.json":    `{"version": 1, "variables": {"PROJECT_NAME": {"default": "my-project"}}}`,
		"template/{{.PROJECT_NAME}}/VERSION.txt": "one",
	})
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "latest"}))
	if err != nil {
		t.Fatalf("new (latest): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "latest", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "two" {
		t.Errorf("default render = %q, want the current version v2", data)
	}

	_, err = run(t, "new", "python/std/lib", "--version", "1",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "pinned"}))
	if err != nil {
		t.Fatalf("new (--version 1): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(repo, "libs", "pinned", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one" {
		t.Errorf("--version 1 render = %q, want the shelf's v1 content", data)
	}
}

func TestNewIngotFallbackSidecarMismatchFails(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	artifact := writeSmeltedType(t, repo, "python/std/lib", 1, map[string]string{"smith.yml": "version: 1\n"})
	// Tamper with the artifact after the sidecar was written.
	if err := os.WriteFile(artifact, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err == nil || !strings.Contains(err.Error(), "sidecar mismatch") {
		t.Fatalf("error = %v, want sidecar mismatch", err)
	}
}

func TestNewFallsBackToUnsmeltedSourceTemplate(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTypeSource(t, repo, "python/std/lib", 1, map[string]string{
		"README.md": "# {{.PROJECT_NAME}} from source\n",
	})
	t.Chdir(repo)

	out, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "# widget from source\n" {
		t.Errorf("README = %q, want source-tree content", data)
	}
	if !strings.Contains(out, `(unsmelted source, registry "local")`) {
		t.Errorf("output missing unsmelted-source note:\n%s", out)
	}
}

func TestNewTemplatesPathWinsOverIngot(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeTemplate(t, repo, "python/std/lib", 1, map[string]string{"ORIGIN.txt": "templates-path"})
	writeSmeltedType(t, repo, "python/std/lib", 1, map[string]string{"ORIGIN.txt": "ingot"})
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "libs", "widget", "ORIGIN.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "templates-path" {
		t.Errorf("rendered from %q, want the local templates.path override", data)
	}
}

func TestNewIngotWithoutTemplateFails(t *testing.T) {
	repo := t.TempDir()
	writeNewRepo(t, repo)
	writeSmeltedType(t, repo, "python/std/lib", 1, nil)
	t.Chdir(repo)

	_, err := run(t, "new", "python/std/lib", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err == nil || !strings.Contains(err.Error(), "has no template") {
		t.Fatalf("error = %v, want no-template error", err)
	}
}

// templateIngotForTest packs an ingot holding a minimal project-type.json
// plus a renderable template skeleton (jig.json and the given files under
// {{.PROJECT_NAME}}) — what a published type carries for smith new.
func templateIngotForTest(t *testing.T, name string, version int, files map[string]string) []byte {
	t.Helper()
	all := map[string]string{
		"project-type.json":                   fmt.Sprintf(`{"name": %q, "version": %d, "description": "x", "tools": ["uv"], "targets": {"build": ["uv build"]}}`, name, version),
		"template/{{.PROJECT_NAME}}/jig.json": `{"version": 1, "variables": {"PROJECT_NAME": {"default": "my-project"}}}`,
	}
	for rel, content := range files {
		all["template/{{.PROJECT_NAME}}/"+rel] = content
	}
	return packFilesForTest(t, all)
}

// An index registry's catalog resolves the default (highest published)
// version and any pinned one; the ingot is verified against the catalog
// hash before rendering.
func TestNewFromIndexRegistry(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": templateIngotForTest(t, "go/std/tool", 1, map[string]string{"VERSION.txt": "one"}),
		"go/std/tool@2": templateIngotForTest(t, "go/std/tool", 2, map[string]string{"VERSION.txt": "two"}),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"cliwright", "index: " + f.url()}}, nil)
	t.Chdir(repo)

	out, err := run(t, "new", "go/std/tool", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "latest"}))
	if err != nil {
		t.Fatalf("new (latest): %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(repo, "tools", "latest", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "two" {
		t.Errorf("default render = %q, want the highest published version v2", data)
	}
	if !strings.Contains(out, `ingot go-std-tool@v2.ingot (registry "cliwright")`) {
		t.Errorf("output missing the ingot source line:\n%s", out)
	}

	_, err = run(t, "new", "go/std/tool", "--version", "1",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "pinned"}))
	if err != nil {
		t.Fatalf("new (--version 1): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(repo, "tools", "pinned", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one" {
		t.Errorf("--version 1 render = %q, want the catalog's v1 content", data)
	}
}

// The user's scenario: the local shelf holds only v1, the remote index
// publishes v2 — --version 2 falls through the local registry and renders
// from the index. Without --version the local (current) v1 still wins:
// local path registries always resolve before remote ones.
func TestNewFallsThroughLocalShelfToRemoteIndex(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@2": templateIngotForTest(t, "go/std/tool", 2, map[string]string{"VERSION.txt": "remote-two"}),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "index: " + f.url()},
	}, nil)
	writeSmeltedType(t, repo, "go/std/tool", 1, map[string]string{"VERSION.txt": "local-one"})
	t.Chdir(repo)

	_, err := run(t, "new", "go/std/tool", "--version", "2",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "from-remote"}))
	if err != nil {
		t.Fatalf("new (--version 2): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "tools", "from-remote", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "remote-two" {
		t.Errorf("--version 2 render = %q, want the remote index content", data)
	}

	out, err := run(t, "new", "go/std/tool", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "from-local"}))
	if err != nil {
		t.Fatalf("new (default): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(repo, "tools", "from-local", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "local-one" {
		t.Errorf("default render = %q, want the local registry to win", data)
	}
	_ = out
}

// A git registry resolves the default version from the published
// project-type.json (main-is-truth); a pinned version fetches that shelf
// artifact directly.
func TestNewFromGitRegistry(t *testing.T) {
	f := newFakeRegistries(t)
	f.serveTypeFiles(t, "cliwright/types", "go/std/tool", 1, map[string]string{
		"project-type.json":                      `{"name":"go/std/tool","version":1,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`,
		"template/{{.PROJECT_NAME}}/jig.json":    `{"version": 1, "variables": {"PROJECT_NAME": {"default": "my-project"}}}`,
		"template/{{.PROJECT_NAME}}/VERSION.txt": "one",
	})
	f.serveTypeFiles(t, "cliwright/types", "go/std/tool", 2, map[string]string{
		"project-type.json":                      `{"name":"go/std/tool","version":2,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`,
		"template/{{.PROJECT_NAME}}/jig.json":    `{"version": 1, "variables": {"PROJECT_NAME": {"default": "my-project"}}}`,
		"template/{{.PROJECT_NAME}}/VERSION.txt": "two",
	})
	f.store["/cliwright/types/go/std/tool/project-type.json"] =
		[]byte(`{"name":"go/std/tool","version":2,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`)
	useFakeRegistries(t, f)
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"cliwright", "git: https://github.com/cliwright/types"}}, nil)
	t.Chdir(repo)

	_, err := run(t, "new", "go/std/tool", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "latest"}))
	if err != nil {
		t.Fatalf("new (latest): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "tools", "latest", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "two" {
		t.Errorf("default render = %q, want the version project-type.json names (v2)", data)
	}

	_, err = run(t, "new", "go/std/tool", "--version", "1",
		"--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "pinned"}))
	if err != nil {
		t.Fatalf("new (--version 1): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(repo, "tools", "pinned", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one" {
		t.Errorf("--version 1 render = %q, want the shelf's v1 content", data)
	}
}

// A remote ingot whose bytes do not hash to the catalog value is a hard
// error, never a fall-through.
func TestNewIndexHashMismatchFails(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": templateIngotForTest(t, "go/std/tool", 1, map[string]string{"VERSION.txt": "one"}),
	})
	f.corrupt = true
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"cliwright", "index: " + f.url()}}, nil)
	t.Chdir(repo)

	_, err := run(t, "new", "go/std/tool", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err == nil || !strings.Contains(err.Error(), "index hash mismatch") {
		t.Fatalf("error = %v, want index hash mismatch", err)
	}
}

// A published ingot with no template/ tree is a hard error naming the type.
func TestNewRemoteIngotWithoutTemplateFails(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": packFilesForTest(t, map[string]string{
			"project-type.json": `{"name":"go/std/tool","version":1,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`,
		}),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"cliwright", "index: " + f.url()}}, nil)
	t.Chdir(repo)

	_, err := run(t, "new", "go/std/tool", "--vars-file", writeVars(t, map[string]string{"PROJECT_NAME": "widget"}))
	if err == nil || !strings.Contains(err.Error(), "has no template") {
		t.Fatalf("error = %v, want the no-template error", err)
	}
}

func countOccurrences(xs []string, want string) int {
	n := 0
	for _, x := range xs {
		if x == want {
			n++
		}
	}
	return n
}
