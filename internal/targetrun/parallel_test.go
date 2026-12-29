package targetrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cliwright/smith/internal/cache"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/runner"
)

// trackedRunner is a concurrency-safe runner recording active/maxActive,
// completed steps, and per-step hooks. Writes tagged output to opts.Stdout
// and opts.Stderr to exercise capture.
type trackedRunner struct {
	mu             sync.Mutex
	active         int
	maxActive      int
	completed      []string
	started        []string
	stdinNil       bool
	hooks          map[string]func()
	failOn         map[string]error
	writeStepFiles map[string]map[string]string // step -> map rel file -> content
	writeIO        bool
}

func (t *trackedRunner) Run(_ context.Context, opts runner.Options, _ string, args ...string) error {
	step := args[1]
	t.mu.Lock()
	t.active++
	if t.active > t.maxActive {
		t.maxActive = t.active
	}
	t.started = append(t.started, step)
	if opts.Stdin == nil {
		t.stdinNil = true
	}
	hook := t.hooks[step]
	failErr := t.failOn[step]
	t.mu.Unlock()

	defer func() {
		t.mu.Lock()
		t.active--
		t.mu.Unlock()
	}()

	if t.writeIO {
		if opts.Stdout != nil {
			fmt.Fprintf(opts.Stdout, "out:%s\n", step)
		}
		if opts.Stderr != nil {
			fmt.Fprintf(opts.Stderr, "err:%s\n", step)
		}
	}
	if hook != nil {
		hook()
	}
	if failErr != nil {
		return failErr
	}
	if t.writeStepFiles != nil {
		if files, ok := t.writeStepFiles[step]; ok {
			for rel, content := range files {
				p := filepath.Join(opts.Dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					return err
				}
			}
		}
	}
	t.mu.Lock()
	t.completed = append(t.completed, step)
	t.mu.Unlock()
	return nil
}

func (t *trackedRunner) hasCompleted(step string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.completed {
		if s == step {
			return true
		}
	}
	return false
}

func (t *trackedRunner) startedList() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.started...)
}

func singleProjectCacheFixture(t *testing.T, targets map[string]projecttype.Target, deps map[string][]string) ([]discovery.Project, map[string]*projecttype.ProjectType, string) {
	t.Helper()
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(targets, deps),
	}
	files := map[string]string{"in.txt": "one\n"}
	root := setupCacheRepo(t, "libs/alpha", files)
	return projects, types, root
}

func TestParallelIndependentBranchesRunConcurrently(t *testing.T) {
	targets := map[string]projecttype.Target{}
	for _, name := range []string{"t1", "t2", "t3", "t4"} {
		targets[name] = projecttype.Target{Steps: []string{name}}
	}
	projects, types, root := singleProjectCacheFixture(t, targets, nil)

	// Each of t1, t2 must reach its hook before either may finish: serial
	// execution would deadlock here, parallel with >= 2 slots proceeds.
	entered := make(chan string, 2)
	release := make(chan struct{})
	r := &trackedRunner{hooks: map[string]func(){}}
	for _, name := range []string{"t1", "t2"} {
		r.hooks[name] = func() {
			entered <- name
			<-release
		}
	}

	roots := []Node{{"libs/alpha", "t1"}, {"libs/alpha", "t2"}, {"libs/alpha", "t3"}, {"libs/alpha", "t4"}}
	plan := cachePlan(t, projects, types, roots, root)
	plan.Parallel = 2

	var out strings.Builder
	done := make(chan error, 1)
	go func() {
		_, err := plan.Execute(context.Background(), r, root, &out)
		done <- err
	}()

	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case s := <-entered:
			seen[s] = true
		case <-time.After(3 * time.Second):
			close(release)
			<-done
			t.Fatal("two independent targets did not start concurrently (deadlocked on barrier)")
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !seen["t1"] || !seen["t2"] {
		t.Errorf("barrier participants = %v, want t1 and t2", seen)
	}
	if r.maxActive != 2 {
		t.Errorf("maxActive = %d, want 2", r.maxActive)
	}
	if !r.stdinNil {
		t.Error("parallel worker passed non-nil Stdin (expected /dev/null)")
	}
}

func TestParallelWorkerLimitAndPrerequisiteOrder(t *testing.T) {
	// Two chains buildA -> testA and buildB -> testB, plus independent c1, c2.
	targets := map[string]projecttype.Target{
		"buildA": {Steps: []string{"buildA"}},
		"testA":  {Steps: []string{"testA"}},
		"buildB": {Steps: []string{"buildB"}},
		"testB":  {Steps: []string{"testB"}},
		"c1":     {Steps: []string{"c1"}},
		"c2":     {Steps: []string{"c2"}},
	}
	deps := map[string][]string{"testA": {"buildA"}, "testB": {"buildB"}}
	projects, types, root := singleProjectCacheFixture(t, targets, deps)

	r := &trackedRunner{
		hooks: map[string]func(){},
	}
	for _, name := range []string{"buildA", "testA", "buildB", "testB", "c1", "c2"} {
		r.hooks[name] = func() { time.Sleep(25 * time.Millisecond) }
	}
	plan := cachePlan(t, projects, types, []Node{
		{"libs/alpha", "testA"}, {"libs/alpha", "testB"}, {"libs/alpha", "c1"}, {"libs/alpha", "c2"},
	}, root)
	plan.Parallel = 2
	if _, err := plan.Execute(context.Background(), r, root, &strings.Builder{}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if r.maxActive > 2 || r.maxActive < 2 {
		t.Errorf("maxActive = %d, want exactly 2", r.maxActive)
	}
	if len(r.completed) != 6 {
		t.Fatalf("completed = %v, want 6 steps", r.completed)
	}
	idx := func(step string) int {
		for i, s := range r.completed {
			if s == step {
				return i
			}
		}
		return -1
	}
	if !(idx("buildA") < idx("testA") && idx("buildB") < idx("testB")) {
		t.Errorf("dependent ran before prerequisite: %v", r.completed)
	}
}

func TestParallelManifestCrossProjectEdgesRespected(t *testing.T) {
	projects := []discovery.Project{
		mkProject("libs/alpha", "alpha", "mock/std/lib@1"),
		mkProject("libs/beta", "beta", "mock/std/lib@1",
			manifest.Dependency{Project: "libs/alpha", Targets: []string{"gen"}, Before: []string{"build"}}),
	}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkTypeInputs(map[string]projecttype.Target{"gen": {Steps: []string{"gen"}}}, nil),
		"beta":  mkTypeInputs(map[string]projecttype.Target{"build": {Steps: []string{"build"}}}, nil),
	}
	root := setupCacheRepo(t, "libs/alpha", nil)
	if err := os.MkdirAll(filepath.Join(root, "libs/beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	typeFor := func(p discovery.Project) (*Resolved, error) {
		return resolvedOf(filepath.Join(root, ".smith/types"), types[p.Manifest.Name]), nil
	}
	plan, err := Build(projects, typeFor, []Node{{"libs/beta", "build"}}, root, "")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	plan.Parallel = 4

	r := &trackedRunner{hooks: map[string]func(){
		"gen": func() { time.Sleep(30 * time.Millisecond) },
	}}
	if _, err := plan.Execute(context.Background(), r, root, &strings.Builder{}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !r.hasCompleted("gen") || len(r.completed) != 2 || r.completed[0] != "gen" {
		t.Errorf("cross-project order = %v, want [gen build]", r.completed)
	}
}

func TestParallelFailureDrainsInFlightAndStopsNewWork(t *testing.T) {
	projects, types, root := singleProjectCacheFixture(t, map[string]projecttype.Target{
		"a_fail":  {Steps: []string{"a_fail"}, Inputs: []string{"in.txt"}},
		"b_slow":  {Steps: []string{"b_slow"}, Inputs: []string{"in.txt"}},
		"c_late":  {Steps: []string{"c_late"}, Inputs: []string{"in.txt"}},
		"d_never": {Steps: []string{"d_never"}},
	}, map[string][]string{"d_never": {"a_fail"}})

	failRelease := make(chan struct{})
	slowRelease := make(chan struct{})
	r := &trackedRunner{
		hooks: map[string]func(){
			"a_fail": func() { <-failRelease },
			"b_slow": func() { <-slowRelease },
		},
		failOn: map[string]error{"a_fail": errors.New("boom")},
	}
	plan := cachePlan(t, projects, types, []Node{
		{"libs/alpha", "a_fail"}, {"libs/alpha", "b_slow"}, {"libs/alpha", "c_late"},
	}, root)
	plan.Parallel = 2
	store, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatal(err)
	}
	plan.Cache = store

	errCh := make(chan error, 1)
	var stats Stats
	var out strings.Builder
	go func() {
		s, err := plan.Execute(context.Background(), r, root, &out)
		stats = s
		errCh <- err
	}()

	// Both slots filled before either releases.
	deadline := time.Now().Add(2 * time.Second)
	for len(r.startedList()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(failRelease)
	// Give the coordinator a moment to read the FIFO-first failure result and
	// set failed=true before b_slow can complete.
	time.Sleep(50 * time.Millisecond)
	close(slowRelease)

	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "libs/alpha:a_fail") {
			t.Fatalf("error = %v, want a_fail failure", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Execute did not return after draining in-flight work")
	}

	started := r.startedList()
	for _, s := range started {
		if s == "c_late" || s == "d_never" {
			t.Errorf("step %s started after failure was already in flight/observed", s)
		}
	}
	if !r.hasCompleted("b_slow") {
		t.Error("in-flight b_slow did not finish cleanly")
	}
	if stats.Ran != 1 {
		t.Errorf("stats.Ran = %d, want 1 (only successful b_slow)", stats.Ran)
	}
	if _, ok := store.Get("libs/alpha:a_fail"); ok {
		t.Error("failed node recorded a cache entry")
	}
	if _, ok := store.Get("libs/alpha:b_slow"); !ok {
		t.Error("drained successful node did not record a cache entry")
	}
	// Persisted on disk too.
	disk, err := cache.Load(cache.Path(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := disk.Get("libs/alpha:b_slow"); !ok {
		t.Error("drained successful node's cache entry not saved to disk")
	}
	if !strings.Contains(out.String(), "✗ libs/alpha:a_fail") || !strings.Contains(out.String(), "✓ libs/alpha:b_slow") {
		t.Errorf("output missing ✗/✓ status lines:\n%s", out.String())
	}
}

func TestParallelOutputBlocksContiguousAndMultistepFailure(t *testing.T) {
	targets := map[string]projecttype.Target{}
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("t%d", i)
		targets[name] = projecttype.Target{Steps: []string{name + "_s1", name + "_s2"}}
	}
	targets["fail3"] = projecttype.Target{Steps: []string{"f_s1", "f_s2", "f_s3"}}
	projects, types, root := singleProjectCacheFixture(t, targets, nil)

	r := &trackedRunner{
		hooks:   map[string]func(){},
		failOn:  map[string]error{"f_s2": errors.New("exit 3")},
		writeIO: true,
	}
	for name := range targets {
		steps := targets[name].Steps
		for _, s := range steps {
			r.hooks[s] = func() { time.Sleep(3 * time.Millisecond) }
		}
	}
	roots := []Node{{"libs/alpha", "fail3"}}
	for i := 0; i < 8; i++ {
		roots = append(roots, Node{"libs/alpha", fmt.Sprintf("t%d", i)})
	}
	plan := cachePlan(t, projects, types, roots, root)
	plan.Parallel = 4

	var out strings.Builder
	if _, err := plan.Execute(context.Background(), r, root, &out); err == nil {
		t.Fatal("expected failure from fail3")
	}

	blocks := strings.Split(out.String(), "==> ")
	for _, block := range blocks[1:] {
		header, _, _ := strings.Cut(block, "\n")
		targetName := strings.TrimPrefix(strings.TrimSpace(header), "libs/alpha:")
		switch targetName {
		case "fail3":
			if !strings.Contains(block, "$ f_s1") || !strings.Contains(block, "$ f_s2") || strings.Contains(block, "$ f_s3") {
				t.Errorf("failed node echoed wrong steps:\n%s", block)
			}
			if !strings.Contains(block, "✗ libs/alpha:fail3") {
				t.Errorf("failed node block missing ✗:\n%s", block)
			}
		default:
			s1, s2 := targetName+"_s1", targetName+"_s2"
			wantOrder := []string{"$ " + s1, "out:" + s1, "err:" + s1, "$ " + s2, "out:" + s2, "err:" + s2, "✓ libs/alpha:" + targetName}
			pos := -1
			for _, token := range wantOrder {
				next := strings.Index(block, token)
				if next < 0 || next <= pos {
					t.Errorf("block for %s out of order or missing %q:\n%s", targetName, token, block)
					break
				}
				pos = next
			}
			// No other target's echo may appear in this block.
			if strings.Count(block, "$ ") != 2 {
				t.Errorf("block for %s contains foreign step echoes:\n%s", targetName, block)
			}
		}
	}
}

func TestParallelCacheParityWithSerial(t *testing.T) {
	newFixture := func() ([]discovery.Project, map[string]*projecttype.ProjectType, string) {
		return singleProjectCacheFixture(t, map[string]projecttype.Target{
			"build1": {Steps: []string{"build1"}, Inputs: []string{"in.txt"}, Generates: []string{"dist1/app"}},
			"build2": {Steps: []string{"build2"}, Inputs: []string{"in.txt"}, Generates: []string{"dist2/app"}},
			"test1":  {Steps: []string{"test1"}, Inputs: []string{"in.txt"}},
		}, map[string][]string{"test1": {"build1"}})
	}
	projectDir := func(root string) string { return filepath.Join(root, "libs/alpha") }
	runMode := func(t *testing.T, parallel int, root string, projects []discovery.Project, types map[string]*projecttype.ProjectType, force bool) Stats {
		t.Helper()
		plan := cachePlan(t, projects, types, []Node{{"libs/alpha", "test1"}, {"libs/alpha", "build2"}}, root)
		store, err := cache.Load(cache.Path(root))
		if err != nil {
			t.Fatal(err)
		}
		plan.Cache = store
		plan.Parallel = parallel
		plan.Force = force
		r := &trackedRunner{writeStepFiles: map[string]map[string]string{
			"build1": {"dist1/app": "one"},
			"build2": {"dist2/app": "two"},
		}}
		stats, err := plan.Execute(context.Background(), r, root, &strings.Builder{})
		if err != nil {
			t.Fatalf("Execute(parallel=%d): %v", parallel, err)
		}
		return stats
	}

	// Serial cold run on one repo root, then parallel warm run on the SAME
	// root must hit 100% — proving serial and parallel compute identical
	// closure and output hashes.
	projectsP, typesP, rootP := newFixture()
	serialCold := runMode(t, 1, rootP, projectsP, typesP, false)
	if serialCold.Ran != 3 {
		t.Fatalf("serial cold stats = %+v, want ran 3", serialCold)
	}
	storeAfterSerial, err := cache.Load(cache.Path(rootP))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"libs/alpha:build1", "libs/alpha:build2", "libs/alpha:test1"} {
		e, ok := storeAfterSerial.Get(key)
		if !ok || e.Hash == "" || (key != "libs/alpha:test1" && e.Outputs == "") {
			t.Errorf("serial cold missing expected cache entry %s: %+v (ok=%v)", key, e, ok)
		}
	}
	st := runMode(t, 3, rootP, projectsP, typesP, false)
	if st.Ran != 0 || st.Cached != 3 {
		t.Errorf("parallel warm after serial cold stats = %+v, want ran 0 cached 3", st)
	}

	// Deleting a generates output re-runs only its owner.
	if err := os.Remove(filepath.Join(projectDir(rootP), "dist1/app")); err != nil {
		t.Fatal(err)
	}
	st = runMode(t, 3, rootP, projectsP, typesP, false)
	if st.Ran != 1 || st.Cached != 2 {
		t.Errorf("after deleting dist1/app: stats = %+v, want ran 1 cached 2", st)
	}

	// --force re-runs all in parallel and refreshes entries.
	st = runMode(t, 3, rootP, projectsP, typesP, true)
	if st.Ran != 3 || st.Cached != 0 {
		t.Errorf("forced parallel stats = %+v, want ran 3 cached 0", st)
	}

	// Manifest cache opt-out respected in parallel.
	projectsP[0].Manifest.Cache = map[string]bool{"build2": false}
	st = runMode(t, 3, rootP, projectsP, typesP, false)
	if st.Ran != 1 || st.Cached != 2 {
		t.Errorf("opted-out build2 in parallel stats = %+v, want ran 1 cached 2", st)
	}
}
