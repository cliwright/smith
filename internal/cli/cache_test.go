package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/projecttype"
)

func TestRunManifestCacheOptOutAndForce(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {
			name: "alpha", typ: "mock/std/lib@1",
			cache: map[string]bool{"build": false},
		},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targetsFull: map[string]projecttype.Target{
			"build": {Steps: []string{"echo build"}, Inputs: []string{"build.txt"}},
			"test":  {Steps: []string{"echo test"}, Inputs: []string{"test.txt"}},
		}},
	})
	if err := os.WriteFile(filepath.Join(repo, "libs/alpha/build.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "libs/alpha/test.txt"), []byte("t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	f := &fakeExec{}
	useFakeExec(t, f)

	// build is opted out in smith.yml: runs every time.
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run build 1: %v", err)
	}
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run build 2: %v", err)
	}
	if len(f.runs) != 2 {
		t.Errorf("opted-out build ran %d steps over 2 runs, want 2", len(f.runs))
	}

	// test keeps the type's caching: second run is skipped.
	if _, err := run(t, "run", "libs", "alpha", "test"); err != nil {
		t.Fatalf("run test 1: %v", err)
	}
	out, err := run(t, "run", "libs", "alpha", "test")
	if err != nil {
		t.Fatalf("run test 2: %v", err)
	}
	if !strings.Contains(out, "(cached)") {
		t.Errorf("second test run missing (cached) marker:\n%s", out)
	}

	// --force ignores cache reads even for cached targets.
	forcedOut, err := run(t, "--force", "run", "libs", "alpha", "test")
	if err != nil {
		t.Fatalf("forced test run: %v", err)
	}
	if strings.Contains(forcedOut, "(cached)") {
		t.Errorf("forced run printed a cached marker:\n%s", forcedOut)
	}
	// Exact count: 2 (builds) + 1 (first test; second cached) + 1 (forced test) = 4.
	if len(f.runs) != 4 {
		t.Errorf("total steps after opt-out and force runs = %d, want 4 (%v)", len(f.runs), f.runs)
	}
}

func TestRunGeneratesOutputsGateCacheHit(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targetsFull: map[string]projecttype.Target{
			"build": {
				Steps:     []string{"echo build"},
				Inputs:    []string{"src.txt"},
				Generates: []string{"dist/app"},
			},
		}},
	})
	projDir := filepath.Join(repo, "libs/alpha")
	if err := os.WriteFile(filepath.Join(projDir, "src.txt"), []byte("src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "dist/app"), []byte("bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	f := &fakeExec{}
	useFakeExec(t, f)

	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("cold build: %v", err)
	}
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("warm build: %v", err)
	}
	if len(f.runs) != 1 {
		t.Fatalf("runs after cold + warm = %d, want 1", len(f.runs))
	}

	// Removing the declared artifact forces a rebuild despite unchanged inputs.
	if err := os.Remove(filepath.Join(projDir, "dist/app")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("build after output removal: %v", err)
	}
	if len(f.runs) != 2 {
		t.Errorf("runs after deleting generates output = %d, want 2", len(f.runs))
	}
}

func TestCacheTargetValidation(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", exclude: []string{"publish"}, cache: map[string]bool{"deploy": false}},
		"libs/beta":  {name: "beta", typ: "mock/std/lib@1", exclude: []string{"publish"}, cache: map[string]bool{"publish": false}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targets: map[string][]string{
			"build":   {"echo build"},
			"publish": {"echo publish"},
		}},
	})
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "alpha")
	if err == nil || !strings.Contains(err.Error(), `cache names "deploy"`) {
		t.Fatalf("unknown cache target error = %v", err)
	}

	_, err = run(t, "list", "libs", "beta")
	if err == nil || !strings.Contains(err.Error(), `cache names "publish"`) {
		t.Fatalf("excluded cache target error = %v", err)
	}
}
