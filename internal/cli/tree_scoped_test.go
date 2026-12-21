package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFruitTreeRepo builds an initialized repo with the fruit line —
// libs/oranges <- {apples, grapes} <- services/bananas — and deliberately
// installs no types and no lock: the scoped tree views are pure manifest
// inspection and must work with nothing installed.
func writeFruitTreeRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoYML := "version: 1\nname: mock\n" +
		"registries:\n  - name: r\n    types: {git: https://example.com/types}\n" +
		"workspace:\n  project_roots:\n    - libs\n    - services\n"
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(repoYML), 0o644); err != nil {
		t.Fatal(err)
	}
	manifests := map[string]struct {
		name, typ string
		deps      []string
	}{
		"libs/oranges":     {"oranges", "python/astral/lib@1", nil},
		"libs/apples":      {"apples", "python/astral/lib@1", []string{"libs/oranges"}},
		"libs/grapes":      {"grapes", "python/astral/lib@1", []string{"libs/oranges"}},
		"services/bananas": {"bananas", "python/astral/service@2", []string{"libs/apples", "libs/grapes"}},
	}
	for dir, m := range manifests {
		full := filepath.Join(repo, filepath.FromSlash(dir))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf("version: 1\nname: %s\ntype: %s\n", m.name, m.typ)
		if len(m.deps) > 0 {
			body += "depends_on:\n"
			for _, dep := range m.deps {
				body += fmt.Sprintf("  - %s\n", dep)
			}
		}
		if err := os.WriteFile(filepath.Join(full, "smith.yml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

// TestTreeDownstream: the reverse view rooted at the seed — every project
// expands once under the parent it was first reached from; the diamond's
// second occurrence is marked.
func TestTreeDownstream(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "libs", "oranges", "--downstream")
	if err != nil {
		t.Fatalf("tree --downstream: %v\noutput:\n%s", err, out)
	}
	want := `libs/oranges
├── libs/apples
│   └── services/bananas
└── libs/grapes
    └── services/bananas (seen above)
`
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

// TestTreeUpstream: the default scoped view answers "what do I need" —
// dependencies below their dependent, leaves at the bottom.
func TestTreeUpstream(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "services", "bananas")
	if err != nil {
		t.Fatalf("tree: %v\noutput:\n%s", err, out)
	}
	want := `services/bananas
├── libs/apples
│   └── libs/oranges
└── libs/grapes
    └── libs/oranges (seen above)
`
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestTreeDownstreamPlain(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "libs", "oranges", "--downstream", "--plain")
	if err != nil {
		t.Fatalf("tree --downstream --plain: %v", err)
	}
	want := "libs/oranges\nlibs/apples\nlibs/grapes\nservices/bananas\n"
	if out != want {
		t.Errorf("output = %q, want %q (seed first, dependency-first)", out, want)
	}
}

func TestTreeUpstreamPlain(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "services", "bananas", "--plain")
	if err != nil {
		t.Fatalf("tree --plain: %v", err)
	}
	want := "libs/oranges\nlibs/apples\nlibs/grapes\nservices/bananas\n"
	if out != want {
		t.Errorf("output = %q, want %q (leaves first, seed last)", out, want)
	}
}

// TestTreeDownstreamShowDeps: the Dependencies footer narrows to the edges
// inside the shown closure.
func TestTreeDownstreamShowDeps(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "libs", "oranges", "--downstream", "--show-deps")
	if err != nil {
		t.Fatalf("tree --downstream --show-deps: %v\noutput:\n%s", err, out)
	}
	want := `libs/oranges
├── libs/apples
│   └── services/bananas
└── libs/grapes
    └── services/bananas (seen above)

Dependencies:
  libs/apples → libs/oranges   build → build
  libs/grapes → libs/oranges   build → build
  services/bananas → libs/apples   build → build
  services/bananas → libs/grapes   build → build
`
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

// TestTreeUpstreamShowDeps: same closure edges from the other direction.
func TestTreeUpstreamShowDeps(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "services", "bananas", "--show-deps")
	if err != nil {
		t.Fatalf("tree --show-deps: %v\noutput:\n%s", err, out)
	}
	want := `services/bananas
├── libs/apples
│   └── libs/oranges
└── libs/grapes
    └── libs/oranges (seen above)

Dependencies:
  libs/apples → libs/oranges   build → build
  libs/grapes → libs/oranges   build → build
  services/bananas → libs/apples   build → build
  services/bananas → libs/grapes   build → build
`
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

// TestTreeNamespaceSubtree: a single namespace argument prints that
// namespace's directory subtree.
func TestTreeNamespaceSubtree(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "tree", "libs")
	if err != nil {
		t.Fatalf("tree libs: %v\noutput:\n%s", err, out)
	}
	want := `libs
├── apples    (python/astral/lib@1 -> libs/oranges)
├── grapes    (python/astral/lib@1 -> libs/oranges)
└── oranges   (python/astral/lib@1)
`
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

// TestTreeUpstreamAttachmentLeaf: a manifest's repo attachment dependency
// renders as a leaf of the upstream tree.
func TestTreeUpstreamAttachmentLeaf(t *testing.T) {
	repo := t.TempDir()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoYML := "version: 1\nname: mock\n" +
		"registries:\n  - name: r\n    types: {git: https://example.com/types}\n" +
		"workspace:\n  project_roots:\n    - libs\n" +
		"repo_targets:\n  schemas:\n    type: repo/schemas/db@1\n"
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(repoYML), 0o644); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(repo, "libs", "app")
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "version: 1\nname: app\ntype: python/astral/lib@1\ndepends_on:\n  - repo: schemas\n"
	if err := os.WriteFile(filepath.Join(full, "smith.yml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	out, err := run(t, "tree", "libs", "app")
	if err != nil {
		t.Fatalf("tree libs app: %v\noutput:\n%s", err, out)
	}
	want := "libs/app\n└── repo/schemas\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestTreeScopedFlagErrors(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	if _, err := run(t, "tree", "--downstream"); err == nil ||
		!strings.Contains(err.Error(), `--downstream and --plain need a project scope`) {
		t.Errorf("bare --downstream: error = %v, want the project-scope error", err)
	}
	if _, err := run(t, "tree", "libs", "--plain"); err == nil ||
		!strings.Contains(err.Error(), `--downstream and --plain need a project scope: "smith tree libs <project>"`) {
		t.Errorf("namespace --plain: error = %v, want the project-scope error", err)
	}
}

func TestTreeScopedUnknownNamespace(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	_, err := run(t, "tree", "nope")
	if err == nil || !strings.Contains(err.Error(), `unknown namespace "nope" (namespaces: libs, services)`) {
		t.Fatalf("error = %v, want the unknown-namespace error", err)
	}
}

func TestTreeScopedUnknownProject(t *testing.T) {
	repo := writeFruitTreeRepo(t)
	t.Chdir(repo)

	_, err := run(t, "tree", "libs", "nope")
	if err == nil || !strings.Contains(err.Error(), `unknown project "nope" in namespace "libs"`) {
		t.Fatalf("error = %v, want the unknown-project error", err)
	}
}
