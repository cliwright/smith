package cli

import (
	"strings"
	"testing"
)

// The scoped list grammar: one level per argument.

func TestListNamespaceProjects(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "list", "libs")
	if err != nil {
		t.Fatalf("list libs: %v", err)
	}
	if out != "Projects in libs:\n  alpha\n  beta\n" {
		t.Errorf("list libs = %q, want headed alpha/beta", out)
	}
}

func TestListNamespaceAnnotated(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", desc: "the alpha library"},
		"libs/beta":  {name: "beta", typ: "mock/std/lib@1"},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "list", "libs")
	if err != nil {
		t.Fatalf("list libs: %v", err)
	}
	want := "Projects in libs:\n  alpha  -- the alpha library\n  beta\n"
	if out != want {
		t.Errorf("list libs = %q, want %q", out, want)
	}
}

func TestListProjectTargets(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "list", "libs", "alpha")
	if err != nil {
		t.Fatalf("list libs alpha: %v", err)
	}
	if out != "\n -- libs/alpha --\n\ntargets:\n  build\n  test\n" {
		t.Errorf("list libs alpha = %q, want bannered build/test sorted", out)
	}
}

// TestListProjectTargetsAnnotated: described targets pad to a common
// column; bare targets stay single-column.
func TestListProjectTargetsAnnotated(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{
				"build": {"echo build"},
				"lint":  {"echo lint"},
				"clean": {"echo clean"},
			},
			descs: map[string]string{
				"build": "build the wheel",
				"lint":  "run the ruff linter",
			},
		},
	})
	t.Chdir(repo)

	out, err := run(t, "list", "libs", "alpha")
	if err != nil {
		t.Fatalf("list libs alpha: %v", err)
	}
	want := "\n -- libs/alpha --\n\ntargets:\n  build -- build the wheel\n  clean\n  lint  -- run the ruff linter\n"
	if out != want {
		t.Errorf("listing = %q, want %q", out, want)
	}
}

// TestListProjectMultiTypeGroupsByType: a multi-type project's target list
// groups targets under per-type headings.
func TestListProjectMultiTypeGroupsByType(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", types: []string{"mock/std/lib@1", "mock/std/docs@1"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo lib-build"}, "test": {"echo lib-test"}},
		},
		"mock/std/docs@1": {
			targets: map[string][]string{"docs": {"echo docs"}},
			descs:   map[string]string{"docs": "build the docs"},
		},
	})
	t.Chdir(repo)

	out, err := run(t, "list", "libs", "alpha")
	if err != nil {
		t.Fatalf("list libs alpha: %v", err)
	}
	want := "\n -- libs/alpha --\n\ntargets:\n  mock/std/lib@1:\n    build\n    test\n\n  mock/std/docs@1:\n    docs -- build the docs\n"
	if out != want {
		t.Errorf("multi-type listing = %q, want %q", out, want)
	}
}

func TestListUnknownNamespace(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "list", "nosuch")
	if err == nil || !strings.Contains(err.Error(), `unknown namespace "nosuch"`) ||
		!strings.Contains(err.Error(), "libs") {
		t.Fatalf("error = %v, want unknown-namespace listing", err)
	}
}

func TestListUnknownProject(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "nosuch")
	if err == nil || !strings.Contains(err.Error(), `unknown project "nosuch" in namespace "libs"`) ||
		!strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("error = %v, want unknown-project listing", err)
	}
}

// TestListRepoAttachments: the reserved "repo" namespace lists attachments.
func TestListRepoAttachments(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, workspaceTypeSpec, workspaceTarget)
	t.Chdir(repo)

	out, err := run(t, "list", "repo")
	if err != nil {
		t.Fatalf("list repo: %v", err)
	}
	if out != "Repo targets:\n  repo/python  -- repo/uv/workspace@1\n" {
		t.Errorf("list repo = %q, want the annotated attachment", out)
	}

	out, err = run(t, "list", "repo", "python")
	if err != nil {
		t.Fatalf("list repo python: %v", err)
	}
	if out != "\n -- repo/python --\n\ntargets:\n  clean\n  setup\n" {
		t.Errorf("list repo python = %q, want bannered clean/setup sorted", out)
	}
}

func TestListRepoNoAttachments(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "list", "repo")
	if err != nil {
		t.Fatalf("list repo: %v", err)
	}
	if !strings.Contains(out, "no repo targets defined") ||
		!strings.Contains(out, "repo_targets") {
		t.Errorf("output = %q, want helpful no-attachments message", out)
	}
}

func TestListScopeRejectsFlags(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "--projects")
	if err == nil || !strings.Contains(err.Error(), "combines with neither") {
		t.Fatalf("error = %v, want the scope/flag conflict", err)
	}
}
