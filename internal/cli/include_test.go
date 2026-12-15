package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/typeref"
)

// includeFixture builds a repo with one project whose main type declares
// build/test and whose "changelog" include declares build/release (release
// depending on build), with overlapping param and environment names between
// the two types to prove scope isolation.
func includeFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:   "alpha",
				typ:    "mock/std/lib@1",
				params: map[string]string{"version": "9.9.9"},
				includes: map[string]includeSpec{
					"changelog": {
						ref:    "mock/git-cliff/repo@1",
						params: map[string]string{"version": "1.2.3"},
						env:    map[string]string{"CLIFF_TAG": "v{{.version}}"},
					},
				},
			},
		},
		map[string]typeSpec{
			"mock/std/lib@1": {
				targets: map[string][]string{
					"build": {"echo lib-build-{{.version}}"},
					"test":  {"echo lib-test"},
				},
				env:    map[string]string{"SHARED": "from-main", "MAIN_ONLY": "main"},
				params: map[string]projecttype.Param{"version": {Default: "0.0.0"}},
			},
			"mock/git-cliff/repo@1": {
				targets: map[string][]string{
					"build":   {"echo cliff-build-{{.version}}"},
					"release": {"echo cliff-release"},
				},
				descs:  map[string]string{"build": "generate the changelog"},
				deps:   map[string][]string{"release": {"build"}},
				env:    map[string]string{"SHARED": "from-include", "CLIFF_ONLY": "cliff"},
				params: map[string]projecttype.Param{"version": {Default: "0.1.0"}},
				files: map[string]string{
					"help/project.md": "# Changelog\n\nCliff prose.\n",
					"help/build.md":   "Cliff build prose.\n",
				},
			},
		})
	return repo
}

// A namespaced target runs with the include's own param scope, its own
// environment layers, and SMITH_TYPE_DIR bound to the include's installed
// dir; the main type's environment does not leak in.
func TestNsIncludeRunNamespacedTarget(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, "run", "libs", "alpha", "changelog.build")
	if err != nil {
		t.Fatalf("changelog.build: %v\noutput:\n%s", err, out)
	}
	if !slices.Equal(f.runs, []string{"echo cliff-build-1.2.3"}) {
		t.Errorf("steps = %v, want the include's param scope (override 1.2.3)", f.runs)
	}
	if !strings.Contains(out, "==> libs/alpha:changelog.build") {
		t.Errorf("output missing namespaced node header:\n%s", out)
	}

	env := envMap(f.envs[0])
	includeDir := filepath.Join(repo, ".smith", "types", "mock", "git-cliff", "repo@v1")
	if env["SMITH_TYPE_DIR"] != includeDir {
		t.Errorf("SMITH_TYPE_DIR = %q, want the include's dir %q", env["SMITH_TYPE_DIR"], includeDir)
	}
	if env["SMITH_TARGET"] != "changelog.build" {
		t.Errorf("SMITH_TARGET = %q, want changelog.build", env["SMITH_TARGET"])
	}
	if env["SHARED"] != "from-include" {
		t.Errorf("SHARED = %q, want from-include (the main type's value must not leak in)", env["SHARED"])
	}
	if _, ok := env["MAIN_ONLY"]; ok {
		t.Errorf("MAIN_ONLY leaked into the include's environment")
	}
	if env["CLIFF_ONLY"] != "cliff" {
		t.Errorf("CLIFF_ONLY = %q, want cliff (the included type's environment)", env["CLIFF_ONLY"])
	}
	if env["CLIFF_TAG"] != "v1.2.3" {
		t.Errorf("CLIFF_TAG = %q, want v1.2.3 (include entry env renders in the include's scope)", env["CLIFF_TAG"])
	}
}

// A main target of the same project sees the main param scope and the main
// type's environment; nothing of the include leaks the other way.
func TestNsIncludeMainScopeUnaffected(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("build: %v", err)
	}
	if !slices.Equal(f.runs, []string{"echo lib-build-9.9.9"}) {
		t.Errorf("steps = %v, want the main param scope (override 9.9.9)", f.runs)
	}
	env := envMap(f.envs[0])
	if env["SHARED"] != "from-main" {
		t.Errorf("SHARED = %q, want from-main", env["SHARED"])
	}
	if _, ok := env["CLIFF_ONLY"]; ok {
		t.Errorf("CLIFF_ONLY leaked into the main scope")
	}
	if _, ok := env["CLIFF_TAG"]; ok {
		t.Errorf("CLIFF_TAG (include entry env) leaked into the main scope")
	}
}

// The included type's internal depends_on prefixes along: changelog.release
// runs changelog.build first.
func TestNsIncludeInternalDependsOn(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "libs", "alpha", "changelog.release"); err != nil {
		t.Fatalf("changelog.release: %v", err)
	}
	want := []string{"echo cliff-build-1.2.3", "echo cliff-release"}
	if !slices.Equal(f.runs, want) {
		t.Errorf("steps = %v, want include-internal closure %v", f.runs, want)
	}
}

// list groups the include's targets under a "<namespace> (name@version)"
// heading after the main targets.
func TestNsIncludeListGroups(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	out, err := run(t, "list", "libs", "alpha")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := "\n -- libs/alpha --\n\ntargets:\n  build\n  test\n\n  changelog (mock/git-cliff/repo@1):\n    changelog.build -- generate the changelog\n    changelog.release\n"
	if out != want {
		t.Errorf("list output:\n%q\nwant:\n%q", out, want)
	}
}

// tree annotates the project with main and include refs.
func TestNsIncludeTreeAnnotation(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	out, err := run(t, "tree")
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "mock/std/lib@1, mock/git-cliff/repo@1") {
		t.Errorf("tree missing include ref in annotation:\n%s", out)
	}
}

// An include namespace colliding with a main type's dotted target prefix is
// a hard error naming both.
func TestNsIncludeNamespaceCollision(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:     "alpha",
				typ:      "mock/std/lib@1",
				includes: map[string]includeSpec{"changelog": {ref: "mock/git-cliff/repo@1"}},
			},
		},
		map[string]typeSpec{
			"mock/std/lib@1": {
				targets: map[string][]string{"changelog.build": {"echo shadow"}},
			},
		})
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "alpha")
	if err == nil || !strings.Contains(err.Error(), `include namespace "changelog" collides with target "changelog.build"`) {
		t.Fatalf("want collision error, got: %v", err)
	}
}

// An include override its type does not declare is a hard error naming the
// namespace.
func TestNsIncludeUndeclaredParam(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:     "alpha",
				typ:      "mock/std/lib@1",
				includes: map[string]includeSpec{"changelog": {ref: "mock/git-cliff/repo@1", params: map[string]string{"nope": "x"}}},
			},
		},
		map[string]typeSpec{
			"mock/git-cliff/repo@1": {
				targets: map[string][]string{"build": {"echo cliff"}},
			},
		})
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "alpha", "changelog.build")
	if err == nil || !strings.Contains(err.Error(), `include "changelog" (type mock/git-cliff/repo@1) sets param "nope", which the type does not declare`) {
		t.Fatalf("want undeclared-param error, got: %v", err)
	}
}

// The trust gate vets include refs like any other: removing the include's
// marker refuses the run.
func TestNsIncludeTrustGate(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	ref, err := typeref.Parse("mock/git-cliff/repo@1")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(repo, ".smith", "trust", typeref.FlatName(ref)+".trusted")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	_, err = run(t, "run", "libs", "alpha", "changelog.build")
	if err == nil || !strings.Contains(err.Error(), "refusing to run") || !strings.Contains(err.Error(), "mock/git-cliff/repo@1") {
		t.Fatalf("want trust refusal naming the include ref, got: %v", err)
	}
}

// Type help composes one block per include after the main block, in the
// include's own param scope.
func TestNsIncludeTypeHelp(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help: %v\noutput:\n%s", err, out)
	}
	for _, want := range []string{
		"# libs/alpha (type mock/std/lib@1)",
		"# libs/alpha (include changelog: mock/git-cliff/repo@1)",
		"| `version` | 1.2.3 |",
		"Cliff prose.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %q:\n%s", want, out)
		}
	}
}

// Target help for a namespaced target names the include, renders steps in
// the include's scope, and finds the type's help file under the UNPREFIXED
// target name.
func TestNsIncludeTargetHelp(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha", "changelog.build")
	if err != nil {
		t.Fatalf("changelog.build help: %v\noutput:\n%s", err, out)
	}
	for _, want := range []string{
		"# libs/alpha:changelog.build (include changelog: mock/git-cliff/repo@1)",
		"echo cliff-build-1.2.3",
		"Cliff build prose.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("target help missing %q:\n%s", want, out)
		}
	}
}

// A manifest depends_on entry may name a namespaced target: the include's
// target runs before the dependent's target.
func TestNsIncludeManifestDependsOn(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:     "alpha",
				typ:      "mock/std/lib@1",
				includes: map[string]includeSpec{"changelog": {ref: "mock/git-cliff/repo@1"}},
			},
			"libs/beta": {
				name: "beta",
				typ:  "mock/std/lib@1",
				deps: []manifest.Dependency{
					{Project: "libs/alpha", Targets: []string{"changelog.build"}, Before: []string{"build"}},
				},
			},
		},
		map[string]typeSpec{
			"mock/git-cliff/repo@1": {
				targets: map[string][]string{"build": {"echo cliff-build"}},
			},
		})
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "libs", "beta", "build"); err != nil {
		t.Fatalf("beta build: %v", err)
	}
	idxCliff := slices.Index(f.runs, "echo cliff-build")
	idxBeta := slices.Index(f.runs, "echo build")
	if idxCliff < 0 || idxBeta < 0 || idxCliff > idxBeta {
		t.Errorf("steps = %v, want alpha's changelog.build before beta's build", f.runs)
	}
}

// The --context per-target view of a namespaced target shows the include's
// scope: its params, its environment layers, none of the main type's.
func TestNsIncludeContextView(t *testing.T) {
	repo := includeFixture(t)
	t.Chdir(repo)

	out, err := run(t, "context", "libs/alpha", "changelog.build")
	if err != nil {
		t.Fatalf("--context: %v\noutput:\n%s", err, out)
	}
	for _, want := range []string{
		"CLIFF_ONLY=cliff",
		"SHARED=from-include",
		"CLIFF_TAG=v1.2.3",
		"SMITH_TARGET=changelog.build",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("context view missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "MAIN_ONLY") {
		t.Errorf("main-type environment leaked into the include's context view:\n%s", out)
	}
}

// envMap flattens KEY=VALUE entries (later wins, as the OS applies them).
func envMap(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		out[key] = value
	}
	return out
}
