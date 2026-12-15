package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListPrintsNamespaces(t *testing.T) {
	repo := buildMockRepo(t, []string{"libs", "tools", "services", "images"}, nil)
	t.Chdir(repo)

	out, err := run(t, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	// Heading, then indented roots in declaration order, then the reserved
	// repo namespace — annotations aligned to the longest name; roots
	// without a description print bare.
	want := "Project directories:\n" +
		"  libs\n" +
		"  tools\n" +
		"  services\n" +
		"  images\n" +
		"  repo      -- repo-level targets (repo_targets)\n"
	if out != want {
		t.Errorf("list output = %q, want %q", out, want)
	}
}

// TestListRootDescriptions: the explicit project_roots form annotates the
// bare list; sugar entries print bare alongside it.
func TestListRootDescriptions(t *testing.T) {
	repo := t.TempDir()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "version: 1\nname: mock\n" +
		"registries:\n  - name: r\n    types: {git: https://example.com/types}\n" +
		"workspace:\n  project_roots:\n" +
		"    - libs\n" +
		"    - path: tools\n      description: repo tooling\n"
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	out, err := run(t, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := "Project directories:\n" +
		"  libs\n" +
		"  tools  -- repo tooling\n" +
		"  repo   -- repo-level targets (repo_targets)\n"
	if out != want {
		t.Errorf("list output = %q, want %q", out, want)
	}
}

func TestListOutsideRepoErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := run(t, "list"); err == nil {
		t.Fatal("list outside a repo: want error, got nil")
	}
}

func TestListProjects(t *testing.T) {
	repo := buildMockRepo(t, []string{"libs"}, map[string][2]string{
		"libs/zeta":  {"zeta", "python/astral/lib@1"},
		"libs/alpha": {"alpha", "python/astral/lib@1"},
	})
	t.Chdir(repo)

	for _, args := range [][]string{{"list", "--projects"}, {"list", "-p"}} {
		out, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out != "Projects:\n  libs/alpha\n  libs/zeta\n" {
			t.Errorf("%v output = %q, want sorted, indented project names", args, out)
		}
	}
}

// TestListProjectsDescriptions: --projects annotates each project with its
// smith.yml description when it has one.
func TestListProjectsDescriptions(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", desc: "shared utilities library"},
		"libs/beta":  {name: "beta", typ: "mock/std/lib@1"},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "list", "-p")
	if err != nil {
		t.Fatalf("list -p: %v", err)
	}
	want := "Projects:\n" +
		"  libs/alpha  -- shared utilities library\n" +
		"  libs/beta\n"
	if out != want {
		t.Errorf("list -p output = %q, want %q", out, want)
	}
}

// TestListAll: --all lists every target in the workspace as name:target,
// sorted by project then target, with include-owned targets namespaced.
func TestListAll(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		"libs/beta":  {name: "beta", typ: "mock/std/tool@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"test": {"echo test"}, "build": {"echo build"}},
		},
		"mock/std/tool@1": {
			targets: map[string][]string{"lint": {"echo lint"}},
		},
	})
	t.Chdir(repo)

	out, err := run(t, "list", "--all")
	if err != nil {
		t.Fatalf("list --all: %v\noutput:\n%s", err, out)
	}
	want := "libs/alpha:build\nlibs/alpha:test\nlibs/beta:lint\n"
	if out != want {
		t.Errorf("list --all output = %q, want %q", out, want)
	}
}

func TestListFlagsMutuallyExclusive(t *testing.T) {
	repo := buildMockRepo(t, []string{"libs"}, nil)
	t.Chdir(repo)
	if _, err := run(t, "list", "--projects", "--all"); err == nil {
		t.Fatal("--projects --all: want error, got nil")
	} else if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("error = %v, want mutual-exclusivity message", err)
	}
}
