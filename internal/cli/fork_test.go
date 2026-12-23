package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forkIngotForTest packs an ingot holding a type source tree: a minimal
// project-type.json plus the given files (slash-relative).
func forkIngotForTest(t *testing.T, name string, version int, files map[string]string) []byte {
	t.Helper()
	all := map[string]string{
		"project-type.json": fmt.Sprintf(`{"name": %q, "version": %d, "description": "x", "tools": ["uv"], "targets": {"build": ["uv build"]}}`, name, version),
	}
	for rel, content := range files {
		all[rel] = content
	}
	return packFilesForTest(t, all)
}

// Forking under a new name lands the whole type tree in the local registry
// with project-type.json rewritten to the new identity at version 1.
func TestForkFromIndexRegistryRenamed(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": forkIngotForTest(t, "go/std/tool", 1, map[string]string{
			"scripts/publish.sh":                  "#!/bin/sh\necho publish\n",
			"help/build.md":                       "build it\n",
			"template/{{.PROJECT_NAME}}/jig.json": `{"version": 1, "variables": {"PROJECT_NAME": {"default": "x"}}}`,
		}),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "index: " + f.url()},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "fork", "go/std/tool", "--as", "go/acme/tool")
	if err != nil {
		t.Fatalf("fork: %v\noutput:\n%s", err, out)
	}

	dir := filepath.Join(repo, "types", "go", "acme", "tool")
	pt, err := os.ReadFile(filepath.Join(dir, "project-type.json"))
	if err != nil {
		t.Fatalf("forked project-type.json missing: %v", err)
	}
	for _, want := range []string{`"name": "go/acme/tool"`, `"version": 1`} {
		if !strings.Contains(string(pt), want) {
			t.Errorf("project-type.json missing %s:\n%s", want, pt)
		}
	}
	for _, rel := range []string{"scripts/publish.sh", "help/build.md", "template/{{.PROJECT_NAME}}/jig.json"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("forked tree missing %s: %v", rel, err)
		}
	}
	for _, want := range []string{
		`Forked go/std/tool@1 from ingot go-std-tool@v1.ingot (registry "cliwright") into types/go/acme/tool`,
		"Renamed to go/acme/tool, version reset to 1",
		"Validated go/acme/tool@1",
		"Review the forked scripts",
		"  scripts/publish.sh",
		"next: smith smelt --type go/acme/tool",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Shadows") {
		t.Errorf("--as fork should not print the shadow note:\n%s", out)
	}
}

// Forking without --as lands the tree under the fetched name and version,
// untouched — and the local registry shadows the published type.
func TestForkShadowsPublishedType(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"python/astral/lib@2": forkIngotForTest(t, "python/astral/lib", 2, nil),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "index: " + f.url()},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "fork", "python/astral/lib")
	if err != nil {
		t.Fatalf("fork: %v\noutput:\n%s", err, out)
	}
	pt, err := os.ReadFile(filepath.Join(repo, "types", "python", "astral", "lib", "project-type.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pt), `"version":2`) && !strings.Contains(string(pt), `"version": 2`) {
		t.Errorf("shadow fork must keep the fetched version, got:\n%s", pt)
	}
	if !strings.Contains(out, "Shadows the published type") {
		t.Errorf("output missing the shadow note:\n%s", out)
	}
	if !strings.Contains(out, "Validated python/astral/lib@2") {
		t.Errorf("output missing the validation line:\n%s", out)
	}
}

// --version reaches back to an older published version; the default forks
// the highest published.
func TestForkVersionSelection(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": forkIngotForTest(t, "go/std/tool", 1, map[string]string{"VERSION.txt": "one"}),
		"go/std/tool@2": forkIngotForTest(t, "go/std/tool", 2, map[string]string{"VERSION.txt": "two"}),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "index: " + f.url()},
	}, nil)
	t.Chdir(repo)

	if _, err := run(t, "fork", "go/std/tool", "--as", "go/acme/tool"); err != nil {
		t.Fatalf("fork (latest): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(repo, "types", "go", "acme", "tool", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "two" {
		t.Errorf("default fork = %q, want the highest published v2", data)
	}

	if _, err := run(t, "fork", "go/std/tool", "--version", "1", "--as", "go/acme/legacy"); err != nil {
		t.Fatalf("fork (--version 1): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(repo, "types", "go", "acme", "legacy", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one" {
		t.Errorf("--version 1 fork = %q, want the pinned v1 content", data)
	}
}

// A git registry resolves the default version from the published
// project-type.json (main-is-truth), like smith new.
func TestForkFromGitRegistry(t *testing.T) {
	f := newFakeRegistries(t)
	f.serveTypeFiles(t, "cliwright/types", "go/std/tool", 1, map[string]string{
		"project-type.json": `{"name":"go/std/tool","version":1,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`,
		"VERSION.txt":       "one",
	})
	f.serveTypeFiles(t, "cliwright/types", "go/std/tool", 2, map[string]string{
		"project-type.json": `{"name":"go/std/tool","version":2,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`,
		"VERSION.txt":       "two",
	})
	f.store["/cliwright/types/go/std/tool/project-type.json"] =
		[]byte(`{"name":"go/std/tool","version":2,"description":"x","tools":["go"],"targets":{"build":["go build ./..."]}}`)
	useFakeRegistries(t, f)
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "git: https://github.com/cliwright/types"},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "fork", "go/std/tool", "--as", "go/acme/tool")
	if err != nil {
		t.Fatalf("fork: %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(repo, "types", "go", "acme", "tool", "VERSION.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "two" {
		t.Errorf("fork = %q, want the version project-type.json names (v2)", data)
	}
	if !strings.Contains(out, `ingot go-std-tool@v2.ingot (registry "cliwright")`) {
		t.Errorf("output missing the ingot source line:\n%s", out)
	}
}

// From a path registry the smelted, sidecar-verified ingot is what forks —
// edits after smelting must not leak into the forked tree.
func TestForkFromLocalShelfIngot(t *testing.T) {
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"local", "path: types"}}, nil)
	writeSmeltedType(t, repo, "python/std/lib", 1, map[string]string{"NOTE.txt": "as smelted"})
	note := filepath.Join(repo, "types", "python", "std", "lib", "NOTE.txt")
	if err := os.WriteFile(note, []byte("edited after smelt"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	out, err := run(t, "fork", "python/std/lib", "--as", "python/acme/lib")
	if err != nil {
		t.Fatalf("fork: %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(repo, "types", "python", "acme", "lib", "template", "{{.PROJECT_NAME}}", "NOTE.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "as smelted" {
		t.Errorf("NOTE.txt = %q, want the packaged (pre-edit) content", data)
	}
	// The post-smelt edit at the type root must not leak into the fork.
	if _, statErr := os.Stat(filepath.Join(repo, "types", "python", "acme", "lib", "NOTE.txt")); !os.IsNotExist(statErr) {
		t.Errorf("edited-after-smelt file leaked into the fork (stat err = %v)", statErr)
	}
	// The shelf artifact itself must not land in the fork.
	matches, err := filepath.Glob(filepath.Join(repo, "types", "python", "acme", "lib", "*.ingot"))
	if err != nil || len(matches) != 0 {
		t.Errorf("forked tree holds shelf artifacts: %v (err %v)", matches, err)
	}
}

// An unsmelted local type forks from its source tree (packed in memory, so
// the shelf stays behind), keeping the authoring loop smelt-free.
func TestForkFromUnsmeltedLocalSource(t *testing.T) {
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"local", "path: types"}}, nil)
	writeTypeSource(t, repo, "python/std/lib", 2, map[string]string{"NOTE.txt": "unsmelted"})
	// An older version's shelf artifacts sit next to the current source.
	writeShelfIngot(t, repo, "python/std/lib", 1, map[string]string{
		"project-type.json": `{"name": "python/std/lib", "version": 1, "description": "x", "tools": ["uv"], "targets": {"build": ["uv build"]}}`,
	})
	t.Chdir(repo)

	out, err := run(t, "fork", "python/std/lib", "--as", "python/acme/lib")
	if err != nil {
		t.Fatalf("fork: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, `unsmelted source python/std/lib@2 (registry "local")`) {
		t.Errorf("output missing the unsmelted-source note:\n%s", out)
	}
	dir := filepath.Join(repo, "types", "python", "acme", "lib")
	data, err := os.ReadFile(filepath.Join(dir, "template", "{{.PROJECT_NAME}}", "NOTE.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "unsmelted" {
		t.Errorf("NOTE.txt = %q, want the unsmelted source content", data)
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.ingot"))
	if err != nil || len(matches) != 0 {
		t.Errorf("forked tree holds the source shelf's artifacts: %v (err %v)", matches, err)
	}
}

// Scripts ride the ingot executable; the forked tree must keep the exec bit.
func TestForkPreservesExecBits(t *testing.T) {
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"local", "path: types"}}, nil)
	src := writeTypeSource(t, repo, "python/std/lib", 1, nil)
	script := filepath.Join(src, "scripts", "publish.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeShelfIngot(t, repo, "python/std/lib", 1, nil)
	t.Chdir(repo)

	if _, err := run(t, "fork", "python/std/lib", "--as", "python/acme/lib"); err != nil {
		t.Fatalf("fork: %v", err)
	}
	info, err := os.Stat(filepath.Join(repo, "types", "python", "acme", "lib", "scripts", "publish.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("forked script lost its exec bit: mode %v", info.Mode())
	}
}

func TestForkRefusesExistingTarget(t *testing.T) {
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"local", "path: types"}}, nil)
	writeSmeltedType(t, repo, "python/std/lib", 1, nil)
	t.Chdir(repo)

	// Same name: the source tree is already the target.
	if _, err := run(t, "fork", "python/std/lib"); err == nil ||
		!strings.Contains(err.Error(), "already exists") {
		t.Fatalf("fork (shadow of a local type): error = %v, want the overwrite refusal", err)
	}

	writeSmeltedType(t, repo, "python/acme/lib", 1, nil)
	if _, err := run(t, "fork", "python/std/lib", "--as", "python/acme/lib"); err == nil ||
		!strings.Contains(err.Error(), "already exists") {
		t.Fatalf("fork (--as an existing type): error = %v, want the overwrite refusal", err)
	}
}

func TestForkRequiresLocalRegistry(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": forkIngotForTest(t, "go/std/tool", 1, nil),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"cliwright", "index: " + f.url()}}, nil)
	t.Chdir(repo)

	_, err := run(t, "fork", "go/std/tool", "--as", "go/acme/tool")
	if err == nil || !strings.Contains(err.Error(), "no local path registry declared") {
		t.Fatalf("error = %v, want the no-local-registry error", err)
	}
}

func TestForkNotFoundListsSearched(t *testing.T) {
	idx := newFakeIndexRegistry(t, nil)
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "index: " + idx.url()},
	}, nil)
	t.Chdir(repo)

	_, err := run(t, "fork", "python/std/lib")
	if err == nil {
		t.Fatal("fork succeeded, want the not-found error")
	}
	for _, want := range []string{
		`no type "python/std/lib" found (searched:`,
		"types/python/std/lib",
		idx.url(),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

func TestForkArgValidation(t *testing.T) {
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{{"local", "path: types"}}, nil)
	t.Chdir(repo)

	tests := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"fork", "python"}, "want <language>/<flavor>/<kind>"},
		{[]string{"fork", "python/std/lib/extra"}, "want <language>/<flavor>/<kind>"},
		{[]string{"fork", "python//lib"}, "want <language>/<flavor>/<kind>"},
		{[]string{"fork", "python/std/lib", "--as", "acme"}, "want <language>/<flavor>/<kind>"},
		{[]string{"fork", "python/std/lib", "--version", "-1"}, "must be a positive integer"},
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

func TestForkOutsideRepo(t *testing.T) {
	t.Chdir(t.TempDir())
	_, err := run(t, "fork", "python/std/lib")
	if err == nil || !strings.Contains(err.Error(), "not a Smith repository") {
		t.Fatalf("error = %v, want not-a-repo", err)
	}
}

// A fetched type that cannot validate leaves nothing behind in the local
// registry.
func TestForkInvalidSourceLeavesNoTree(t *testing.T) {
	f := newFakeIndexRegistry(t, map[string][]byte{
		"go/std/tool@1": packFilesForTest(t, map[string]string{
			"project-type.json": `{"name": "go/std/tool", "version": 1}`,
		}),
	})
	repo := t.TempDir()
	writeSyncRepo(t, repo, []regEntry{
		{"local", "path: types"},
		{"cliwright", "index: " + f.url()},
	}, nil)
	t.Chdir(repo)

	_, err := run(t, "fork", "go/std/tool", "--as", "go/acme/tool")
	if err == nil || !strings.Contains(err.Error(), "fetched type is invalid") {
		t.Fatalf("error = %v, want the invalid-source error", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "types", "go", "acme", "tool")); !os.IsNotExist(statErr) {
		t.Errorf("invalid fork left a tree behind (stat err = %v)", statErr)
	}
}
