package targetrun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/cache"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/runner"
)

// mkTypeInputs builds a single-type fixture whose targets carry inputs.
func mkTypeInputs(targets map[string]projecttype.Target, deps map[string][]string) *projecttype.ProjectType {
	return &projecttype.ProjectType{
		Name:       "mock/std/lib",
		Version:    1,
		Targets:    targets,
		DependsOn:  deps,
		WorkingDir: projecttype.WorkingDirProject,
	}
}

// setupCacheRepo writes the input files and returns the repo root plus the
// project's dir as Build expects it.
func setupCacheRepo(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return root
}

func cachePlan(t *testing.T, projects []discovery.Project, types map[string]*projecttype.ProjectType, roots []Node, root string) *Plan {
	t.Helper()
	typeFor := func(p discovery.Project) (*Resolved, error) {
		return resolvedOf(filepath.Join(root, ".smith/types"), types[p.Manifest.Name]), nil
	}
	plan, err := Build(projects, typeFor, roots, root, "")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return plan
}

func TestExecuteCachesSuccessfulRun(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"test": {Steps: []string{"echo alpha-test"}, Inputs: []string{"**/*.py"}},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"main.py": "print('hi')\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}

	// First run executes and records.
	plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	f := &fakeRunner{}
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if len(f.runs) != 1 {
		t.Fatalf("first run: %d runs, want 1", len(f.runs))
	}
	if _, err := os.Stat(cache.Path(root)); err != nil {
		t.Errorf("cache file not written: %v", err)
	}

	// Second run skips the node, marked cached.
	plan = cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	var out strings.Builder
	if _, err := plan.Execute(context.Background(), f, root, &out); err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if len(f.runs) != 1 {
		t.Errorf("second run: %d runs, want 1 (cached)", len(f.runs))
	}
	if !strings.Contains(out.String(), "==> libs/alpha:test (cached)") {
		t.Errorf("second run output missing cached marker:\n%s", out.String())
	}

	// An input change invalidates.
	if err := os.WriteFile(filepath.Join(root, "libs/alpha/main.py"), []byte("print('bye')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan = cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
		t.Fatalf("third Execute: %v", err)
	}
	if len(f.runs) != 2 {
		t.Errorf("after input change: %d runs, want 2 (cache invalidated)", len(f.runs))
	}
}

func TestExecuteNoInputsNeverCached(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"deploy": {Steps: []string{"echo deploy"}},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", nil)
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}

	f := &fakeRunner{}
	for i := range 2 {
		plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "deploy"}}, root)
		plan.Cache = store
		if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
			t.Fatalf("Execute %d: %v", i, err)
		}
	}
	if len(f.runs) != 2 {
		t.Errorf("target without inputs ran %d times over 2 executes, want 2", len(f.runs))
	}
	if _, ok := store.Get("libs/alpha:deploy"); ok {
		t.Error("input-less target recorded a cache entry")
	}
}

func TestExecuteForceBypassesReadsButRecords(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"test": {Steps: []string{"echo alpha-test"}, Inputs: []string{"**/*.py"}},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"main.py": "x\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	f := &fakeRunner{}

	// Populate the cache with a normal run.
	plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
		t.Fatalf("warm Execute: %v", err)
	}

	// --force re-runs despite the warm cache…
	plan = cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	plan.Force = true
	var out strings.Builder
	if _, err := plan.Execute(context.Background(), f, root, &out); err != nil {
		t.Fatalf("forced Execute: %v", err)
	}
	if len(f.runs) != 2 {
		t.Errorf("forced run: %d runs, want 2 (cache bypassed)", len(f.runs))
	}
	if strings.Contains(out.String(), "(cached)") {
		t.Errorf("forced run printed a cached marker:\n%s", out.String())
	}

	// …and a subsequent normal run is cached again (force still records).
	plan = cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
		t.Fatalf("post-force Execute: %v", err)
	}
	if len(f.runs) != 2 {
		t.Errorf("post-force run: %d runs, want 2 (force refreshed the cache)", len(f.runs))
	}
}

func TestExecuteDirtyPrerequisitePropagates(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(
			map[string]projecttype.Target{
				"build": {Steps: []string{"echo build"}, Inputs: []string{"build.txt"}},
				"test":  {Steps: []string{"echo test"}, Inputs: []string{"test.txt"}},
			},
			map[string][]string{"test": {"build"}},
		),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"build.txt": "a\n", "test.txt": "b\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	f := &fakeRunner{}

	warm := func() {
		plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
		plan.Cache = store
		if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}
	warm()
	if len(f.runs) != 2 {
		t.Fatalf("warm run: %d runs, want 2", len(f.runs))
	}

	// Everything cached: no runs.
	warm()
	if len(f.runs) != 2 {
		t.Errorf("cached run: %d runs, want 2", len(f.runs))
	}

	// Changing the prerequisite's input dirties the dependent even though
	// the dependent's own inputs are untouched.
	if err := os.WriteFile(filepath.Join(root, "libs/alpha/build.txt"), []byte("a2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	warm()
	if len(f.runs) != 4 {
		t.Errorf("after prereq change: %d runs, want 4 (both re-ran)", len(f.runs))
	}
}

func TestExecuteFailureRecordsNothingForFailedNode(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(
			map[string]projecttype.Target{
				"build": {Steps: []string{"echo build"}, Inputs: []string{"build.txt"}},
				"test":  {Steps: []string{"echo test"}, Inputs: []string{"test.txt"}},
			},
			map[string][]string{"test": {"build"}},
		),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"build.txt": "a\n", "test.txt": "b\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	f := &fakeRunner{failOn: "echo test"}

	plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err == nil {
		t.Fatal("Execute: want failure, got nil")
	}

	// The failed node recorded nothing…
	if _, ok := store.Get("libs/alpha:test"); ok {
		t.Error("failed node recorded a cache entry")
	}
	// …but the successful prerequisite's hash was persisted to disk.
	persisted, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok := persisted.Get("libs/alpha:build"); !ok {
		t.Error("successful prerequisite's hash was not persisted after the abort")
	}
}

func TestExecuteCliArgsInvalidate(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"test": {Steps: []string{"echo test"}, Inputs: []string{"test.txt"}},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"test.txt": "b\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	f := &fakeRunner{}

	plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// SMITH_CLI_ARGS rides in the env fingerprint, so a "--" passthrough
	// never reuses the plain run's cache.
	plan = cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
	plan.Cache = store
	plan.CliArgs = "--verbose"
	if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
		t.Fatalf("Execute with cli args: %v", err)
	}
	if len(f.runs) != 2 {
		t.Errorf("cli args run: %d runs, want 2 (args invalidate the cache)", len(f.runs))
	}
}

type outputRunner struct {
	projectDir string
	files      map[string]string
	runs       []string
}

func (r *outputRunner) Run(_ context.Context, _ runner.Options, _ string, args ...string) error {
	r.runs = append(r.runs, args[1])
	for rel, content := range r.files {
		p := filepath.Join(r.projectDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func TestExecuteGeneratesOutputsChecked(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"build": {
				Steps:     []string{"make"},
				Inputs:    []string{"src.txt"},
				Generates: []string{"dist/app", "dist/meta/*.json"},
			},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"src.txt": "a\n"})
	projectDir := filepath.Join(root, "libs/alpha")
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	r := &outputRunner{
		projectDir: projectDir,
		files:      map[string]string{"dist/app": "bin-v1", "dist/meta/a.json": "{}"},
	}
	runOnce := func() {
		t.Helper()
		plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "build"}}, root)
		plan.Cache = store
		if _, err := plan.Execute(context.Background(), r, root, &strings.Builder{}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}

	runOnce() // cold: builds
	runOnce() // warm with outputs intact: cached
	if len(r.runs) != 1 {
		t.Fatalf("warm run with outputs present ran %d times, want 1", len(r.runs))
	}

	// Deleting one declared output glob's files dirties the target.
	if err := os.Remove(filepath.Join(projectDir, "dist/app")); err != nil {
		t.Fatal(err)
	}
	runOnce()
	if len(r.runs) != 2 {
		t.Errorf("after output deletion: %d runs, want 2", len(r.runs))
	}

	// runOnce re-creates dist/app, so now we are warm again…
	runOnce()
	if len(r.runs) != 2 {
		t.Errorf("after rebuild: %d runs, want 2 (cached again)", len(r.runs))
	}

	// …and editing an output file's content invalidates too.
	if err := os.WriteFile(filepath.Join(projectDir, "dist/meta/a.json"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.files["dist/meta/a.json"] = "restored-by-build"
	runOnce()
	if len(r.runs) != 3 {
		t.Errorf("after output content edit: %d runs, want 3", len(r.runs))
	}
}

func TestExecuteGeneratesMissingAfterSuccessDoesNotHit(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"build": {Steps: []string{"make"}, Inputs: []string{"src.txt"}, Generates: []string{"dist/app"}},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"src.txt": "a\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	f := &fakeRunner{} // exits zero without producing dist/app
	for i := 0; i < 2; i++ {
		plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "build"}}, root)
		plan.Cache = store
		if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
			t.Fatalf("Execute %d: %v", i, err)
		}
	}
	if len(f.runs) != 2 {
		t.Errorf("target that never produced generates ran %d times, want 2 (no cache hit)", len(f.runs))
	}
}

func TestExecuteManifestCacheOptOut(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	projects[0].Manifest.Cache = map[string]bool{"build": false}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(
			map[string]projecttype.Target{
				"build": {Steps: []string{"echo build"}, Inputs: []string{"build.txt"}},
				"test":  {Steps: []string{"echo test"}, Inputs: []string{"test.txt"}},
			},
			map[string][]string{"test": {"build"}},
		),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"build.txt": "a\n", "test.txt": "b\n"})
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatalf("cache.Load: %v", err)
	}
	f := &fakeRunner{}
	warm := func() {
		t.Helper()
		plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test"}}, root)
		plan.Cache = store
		if _, err := plan.Execute(context.Background(), f, root, &strings.Builder{}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}

	warm() // build + test = 2 runs
	warm() // build (opted out) runs, test (warm closure) skips = +1 run
	if len(f.runs) != 3 {
		t.Fatalf("2 warm runs with build opted out: %d runs, want 3 (build twice, test once)", len(f.runs))
	}
	if _, ok := store.Get("libs/alpha:build"); ok {
		t.Error("opted-out build recorded a cache entry")
	}
	if _, ok := store.Get("libs/alpha:test"); !ok {
		t.Error("test did not record a cache entry")
	}

	// Opting out does not break closure propagation: changing build's input
	// dirties test as well.
	if err := os.WriteFile(filepath.Join(root, "libs/alpha/build.txt"), []byte("a2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	warm()
	if len(f.runs) != 5 {
		t.Errorf("after opted-out prereq input change: %d runs, want 5 (both re-ran)", len(f.runs))
	}
}

func TestBuildRejectsUnknownCacheTarget(t *testing.T) {
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	projects[0].Manifest.Cache = map[string]bool{"deploy": false}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{
			"build": {Steps: []string{"echo build"}, Inputs: []string{"build.txt"}},
		}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", map[string]string{"build.txt": "a\n"})
	_, err := cachePlanE(projects, types, root)
	if err == nil || !strings.Contains(err.Error(), `cache names target "deploy"`) {
		t.Fatalf("Build error = %v, want unknown cache target error", err)
	}
}

func cachePlanE(projects []discovery.Project, types map[string]*projecttype.ProjectType, root string) (*Plan, error) {
	typeFor := func(p discovery.Project) (*Resolved, error) {
		return resolvedOf(filepath.Join(root, ".smith/types"), types[p.Manifest.Name]), nil
	}
	return Build(projects, typeFor, []Node{{projects[0].Ref(), "build"}}, root, "")
}
