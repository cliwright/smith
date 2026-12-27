package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/lock"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/runner"
	"github.com/cliwright/smith/internal/targetrun"
	"github.com/cliwright/smith/internal/trust"
	"github.com/cliwright/smith/internal/typeref"
)

// fakeExec records every step instead of running it.
type fakeExec struct {
	runs   []string
	dirs   []string
	envs   [][]string
	failOn string
}

var _ targetrun.Runner = (*fakeExec)(nil)

func (f *fakeExec) Run(_ context.Context, opts runner.Options, _ string, args ...string) error {
	step := args[1]
	f.runs = append(f.runs, step)
	f.dirs = append(f.dirs, opts.Dir)
	f.envs = append(f.envs, opts.Env)
	if step == f.failOn {
		return errors.New("exited with status 7")
	}
	return nil
}

func useFakeExec(t *testing.T, f *fakeExec) {
	t.Helper()
	old := execRunner
	execRunner = f
	t.Cleanup(func() { execRunner = old })
}

// runWithFake executes args with a fresh recording fake and returns the
// captured output and step commands.
func runWithFake(t *testing.T, args ...string) (string, []string) {
	t.Helper()
	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\noutput:\n%s", args, err, out)
	}
	return out, f.runs
}

type manifestSpec struct {
	name     string
	typ      string   // single type ref, written as the sugar scalar form
	types    []string // several type refs, written as the array form (overrides typ when set)
	deps     []manifest.Dependency
	dotenv   bool // opt the project into dotenv loading (smith.yml dotenv: true)
	params   map[string]string
	includes map[string]includeSpec // namespace → attached capability type
	desc     string                 // optional description: line, rendered when set
	exclude  []string               // smith.yml exclude: targets the project declines
	cache    map[string]bool        // smith.yml cache: per-target cache overrides
	required []manifest.RequiredEnv // smith.yml required.env entries
}

// includeSpec is one fixture include entry: the type ref plus scoped
// params/environment overrides (the sugar form renders when both are
// empty).
type includeSpec struct {
	ref    string
	params map[string]string
	env    map[string]string
}

type typeSpec struct {
	targets     map[string][]string
	targetsFull map[string]projecttype.Target // overrides targets/descs when non-nil
	descs       map[string]string             // short descriptions per target name (optional)
	deps        map[string][]string
	wd          projecttype.WorkingDir
	tools       []string
	// toolsFull overrides tools with typed entries (probe config) when set.
	toolsFull []projecttype.Tool
	env       map[string]string // type-level environment entries
	params    map[string]projecttype.Param
	required  []projecttype.RequiredEnv // type-level required.env entries
	files     map[string]string         // extra files packed into the installed ingot (e.g. help/*.md)
}

// writeDispatchRepo builds an initialized repo with the given manifests and
// installs (into the repo's .smith/types) the types they reference, plus a
// matching lock. All types are pinned as registry "cliwright". The optional
// final argument declares repo_targets (attachments) and installs their
// types too.
func writeDispatchRepo(t *testing.T, repo string, manifests map[string]manifestSpec, typeOverrides map[string]typeSpec, repoTargets ...map[string]config.RepoTarget) {
	t.Helper()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoYML := "version: 1\nname: mock\n" +
		"registries:\n" +
		"  - name: cliwright\n" +
		"    types: {git: https://github.com/cliwright/types}\n" +
		"workspace:\n  project_roots:\n    - libs\n    - services\n"
	if len(repoTargets) > 0 && repoTargets[0] != nil {
		repoYML += renderRepoTargets(repoTargets[0])
	}
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(repoYML), 0o644); err != nil {
		t.Fatal(err)
	}

	pins := map[string]lock.TypePin{}
	install := func(refS string, override *typeSpec) {
		ref, err := typeref.Parse(refS)
		if err != nil {
			t.Fatal(err)
		}
		if _, done := pins[ref.String()]; done {
			return
		}
		ts := typeSpec{
			targets: map[string][]string{"build": {"echo build"}},
			wd:      projecttype.WorkingDirProject,
			tools:   []string{"sh"},
		}
		if override != nil {
			ts = *override
		}
		tools := ts.tools
		if tools == nil {
			tools = []string{"sh"}
		}
		targets := targetsFromSteps(ts.targets, ts.descs)
		if ts.targetsFull != nil {
			targets = ts.targetsFull
		}
		toolList := make([]projecttype.Tool, len(tools))
		for i, name := range tools {
			toolList[i] = projecttype.Tool{Name: name}
		}
		if ts.toolsFull != nil {
			toolList = ts.toolsFull
		}
		pt := &projecttype.ProjectType{
			Name:        ref.Name,
			Version:     ref.Version,
			Description: "test type",
			Tools:       toolList,
			WorkingDir:  ts.wd,
			Targets:     targets,
			DependsOn:   ts.deps,
			Environment: ts.env,
			Params:      ts.params,
		}
		if ts.required != nil {
			pt.Required = &projecttype.Required{Env: ts.required}
		}
		data, err := projecttype.Marshal(pt)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{"project-type.json": string(data)}
		for name, content := range ts.files {
			files[name] = content
		}
		hash := installIngotForTest(t, repo, ref, files)
		pins[ref.String()] = lock.TypePin{Registry: "cliwright", Hash: hash}
	}
	for dir, spec := range manifests {
		full := filepath.Join(repo, filepath.FromSlash(dir))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(full, "smith.yml"), []byte(renderManifest(spec)), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, ref := range spec.refs() {
			install(ref, typeSpecPtr(typeOverrides, ref))
		}
	}
	if len(repoTargets) > 0 && repoTargets[0] != nil {
		for _, rt := range repoTargets[0] {
			install(rt.Type, typeSpecPtr(typeOverrides, rt.Type))
		}
	}

	lk := &lock.Lock{Version: 1, Types: pins}
	if err := lock.Save(filepath.Join(smithDir, "lock.json"), lk); err != nil {
		t.Fatal(err)
	}
	// The fixture's types are trusted by default: most run tests exercise
	// execution, and the trust gate in executePlan refuses to run untrusted
	// types. Tests that need an untrusted or stale type remove (or rewrite)
	// the marker under .smith/trust afterwards.
	for refKey, pin := range pins {
		ref, err := typeref.Parse(refKey)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := trust.Write(repo, ref, pin.Hash); err != nil {
			t.Fatal(err)
		}
	}
}

func renderRepoTargets(rts map[string]config.RepoTarget) string {
	aliases := make([]string, 0, len(rts))
	for alias := range rts {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	var b strings.Builder
	b.WriteString("repo_targets:\n")
	for _, alias := range aliases {
		rt := rts[alias]
		fmt.Fprintf(&b, "  %s:\n    type: %s\n", alias, rt.Type)
		if len(rt.Params) > 0 {
			b.WriteString("    params:\n")
			for _, key := range sortedStringKeys(rt.Params) {
				fmt.Fprintf(&b, "      %s: %q\n", key, rt.Params[key])
			}
		}
		if len(rt.Environment) > 0 {
			b.WriteString("    environment:\n")
			for _, key := range sortedStringKeys(rt.Environment) {
				fmt.Fprintf(&b, "      %s: %q\n", key, rt.Environment[key])
			}
		}
	}
	return b.String()
}

// typeSpecPtr returns a pointer to the override for ref, or nil when the
// fixture uses the default type shape.
func typeSpecPtr(overrides map[string]typeSpec, ref string) *typeSpec {
	if ts, ok := overrides[ref]; ok {
		return &ts
	}
	return nil
}

// targetsFromSteps adapts the fixture's bare step lists to typed targets,
// attaching the optional per-target short descriptions.
func targetsFromSteps(steps map[string][]string, descs map[string]string) map[string]projecttype.Target {
	out := make(map[string]projecttype.Target, len(steps))
	for name, ss := range steps {
		out[name] = projecttype.Target{Steps: ss, Description: descs[name]}
	}
	return out
}

// refs lists every type ref the spec declares: the array form when set, the
// scalar ref otherwise, plus every include ref (sorted by namespace for
// determinism).
func (s manifestSpec) refs() []string {
	var refs []string
	if len(s.types) > 0 {
		refs = s.types
	} else {
		refs = []string{s.typ}
	}
	for _, ns := range sortedKeys(s.includes) {
		refs = append(refs, s.includes[ns].ref)
	}
	return refs
}

func renderManifest(spec manifestSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "version: 1\nname: %s\n", spec.name)
	if spec.desc != "" {
		fmt.Fprintf(&b, "description: %q\n", spec.desc)
	}
	if len(spec.types) > 0 {
		b.WriteString("type:\n")
		for _, ref := range spec.types {
			fmt.Fprintf(&b, "  - %s\n", ref)
		}
	} else {
		fmt.Fprintf(&b, "type: %s\n", spec.typ)
	}
	if spec.dotenv {
		b.WriteString("dotenv: true\n")
	}
	if len(spec.params) > 0 {
		b.WriteString("params:\n")
		for _, key := range sortedStringKeys(spec.params) {
			fmt.Fprintf(&b, "  %s: %q\n", key, spec.params[key])
		}
	}
	if len(spec.includes) > 0 {
		b.WriteString("include:\n")
		for _, ns := range sortedKeys(spec.includes) {
			in := spec.includes[ns]
			if len(in.params) == 0 && len(in.env) == 0 {
				fmt.Fprintf(&b, "  %s: %s\n", ns, in.ref)
				continue
			}
			fmt.Fprintf(&b, "  %s:\n    type: %s\n", ns, in.ref)
			if len(in.params) > 0 {
				b.WriteString("    params:\n")
				for _, key := range sortedStringKeys(in.params) {
					fmt.Fprintf(&b, "      %s: %q\n", key, in.params[key])
				}
			}
			if len(in.env) > 0 {
				b.WriteString("    environment:\n")
				for _, key := range sortedStringKeys(in.env) {
					fmt.Fprintf(&b, "      %s: %q\n", key, in.env[key])
				}
			}
		}
	}
	if len(spec.exclude) > 0 {
		fmt.Fprintf(&b, "exclude: [%s]\n", strings.Join(spec.exclude, ", "))
	}
	if len(spec.cache) > 0 {
		b.WriteString("cache:\n")
		for _, key := range sortedKeys(spec.cache) {
			fmt.Fprintf(&b, "  %s: %v\n", key, spec.cache[key])
		}
	}
	if len(spec.required) > 0 {
		b.WriteString("required:\n  env:\n")
		for _, e := range spec.required {
			if e.Description == "" {
				fmt.Fprintf(&b, "    - %s\n", e.Name)
				continue
			}
			fmt.Fprintf(&b, "    - name: %s\n      description: %q\n", e.Name, e.Description)
		}
	}
	if len(spec.deps) > 0 {
		b.WriteString("depends_on:\n")
		for _, d := range spec.deps {
			if d.Repo != "" {
				fmt.Fprintf(&b, "  - repo: %s\n", d.Repo)
				fmt.Fprintf(&b, "    targets: [%s]\n", strings.Join(d.Targets, ", "))
				fmt.Fprintf(&b, "    before: [%s]\n", strings.Join(d.Before, ", "))
				continue
			}
			if len(d.Targets) == 1 && d.Targets[0] == "build" && len(d.Before) == 1 && d.Before[0] == "build" {
				fmt.Fprintf(&b, "  - %s\n", d.Project)
				continue
			}
			fmt.Fprintf(&b, "  - project: %s\n", d.Project)
			fmt.Fprintf(&b, "    targets: [%s]\n", strings.Join(d.Targets, ", "))
			fmt.Fprintf(&b, "    before: [%s]\n", strings.Join(d.Before, ", "))
		}
	}
	return b.String()
}

func twoLibsFixture(t *testing.T, repo string) {
	t.Helper()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		"libs/beta":  {name: "beta", typ: "mock/std/lib@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo alpha-or-beta-build"}, "test": {"echo test"}},
			deps:    map[string][]string{"build": {"test"}},
		},
	})
}

// TestRunRepoWide: `smith run <target>` runs the target repo-wide.
func TestRunRepoWide(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "build"); err != nil {
		t.Fatalf("run build: %v", err)
	}
	if len(f.runs) != 4 { // alpha: test+build, beta: test+build
		t.Errorf("steps = %v (%d), want 4", f.runs, len(f.runs))
	}
}

// TestRunNamespaceWide: `smith run <ns> <target>` runs the target across the
// namespace, skipping (and reporting) projects whose types lack it.
func TestRunNamespaceWide(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		"libs/beta":  {name: "beta", typ: "mock/std/other@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"test": {"echo test"}},
		},
		"mock/std/other@1": {
			targets: map[string][]string{"build": {"echo build"}},
		},
	})
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, "run", "libs", "test")
	if err != nil {
		t.Fatalf("run libs test: %v\noutput:\n%s", err, out)
	}
	if !slices.Equal(f.runs, []string{"echo test"}) {
		t.Errorf("steps = %v, want only alpha's test", f.runs)
	}
	if !strings.Contains(out, "ran 1, skipped 1 (type has no 'test' target)") {
		t.Errorf("output missing skip summary:\n%s", out)
	}
}

// TestRunSingleRunsClosure: `smith run <ns> <project> <target>` runs the
// addressed node's closure.
func TestRunSingleRunsClosure(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		"libs/beta": {name: "beta", typ: "mock/std/lib@1",
			deps: []manifest.Dependency{{Project: "libs/alpha", Targets: []string{"build"}, Before: []string{"build"}}}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo build"}, "test": {"echo test"}},
			deps:    map[string][]string{"build": {"test"}},
		},
	})
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, "run", "libs", "beta", "build")
	if err != nil {
		t.Fatalf("run libs beta build: %v\noutput:\n%s", err, out)
	}
	want := []string{"echo test", "echo build", "echo test", "echo build"}
	if !slices.Equal(f.runs, want) {
		t.Errorf("steps = %v, want closure order %v (both projects share the type, so beta's own test runs before its build)", f.runs, want)
	}
	// Headers name the canonical refs.
	if !strings.Contains(out, "==> libs/alpha:test") || !strings.Contains(out, "==> libs/beta:build") {
		t.Errorf("output missing ref node headers:\n%s", out)
	}
}

// TestRunSameNameTwoNamespaces: names are unique per namespace, and the
// three-word form picks exactly one of two same-named projects.
func TestRunSameNameTwoNamespaces(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/dup":     {name: "dup", typ: "mock/std/lib@1"},
		"services/dup": {name: "dup", typ: "mock/std/other@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1":   {targets: map[string][]string{"build": {"echo lib-build"}}},
		"mock/std/other@1": {targets: map[string][]string{"build": {"echo svc-build"}}},
	})
	t.Chdir(repo)

	out, runs := runWithFake(t, "run", "services", "dup", "build")
	if !slices.Equal(runs, []string{"echo svc-build"}) {
		t.Errorf("steps = %v, want only services/dup's build", runs)
	}
	if !strings.Contains(out, "==> services/dup:build") {
		t.Errorf("output missing the services/dup header:\n%s", out)
	}
	_, runs = runWithFake(t, "run", "libs", "dup", "build")
	if !slices.Equal(runs, []string{"echo lib-build"}) {
		t.Errorf("steps = %v, want only libs/dup's build", runs)
	}
}

// TestRunBareTargetNeverAmbiguous: with the closed grammar the one-word form
// is ALWAYS the repo-wide target run — even with a project named like the
// target or like a namespace.
func TestRunBareTargetNeverAmbiguous(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		"libs/build": {name: "build", typ: "mock/std/notarget@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo build"}, "test": {"echo test"}},
			deps:    map[string][]string{"build": {"test"}},
		},
		"mock/std/notarget@1": {
			targets: map[string][]string{"test": {"echo test"}},
		},
	})
	t.Chdir(repo)

	out, runs := runWithFake(t, "run", "build")
	if !slices.Equal(runs, []string{"echo test", "echo build"}) {
		t.Errorf("steps = %v, want alpha's build closure (repo-wide run)", runs)
	}
	if !strings.Contains(out, "ran 2, skipped 1 (type has no 'build' target)") {
		t.Errorf("output missing skip summary:\n%s", out)
	}
}

func TestRunUnknownNamespace(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "nosuch", "test")
	if err == nil || !strings.Contains(err.Error(), `unknown namespace "nosuch"`) ||
		!strings.Contains(err.Error(), "libs") {
		t.Fatalf("error = %v, want unknown-namespace listing", err)
	}
}

func TestRunUnknownProjectListsExisting(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "nosuch", "test")
	if err == nil || !strings.Contains(err.Error(), `unknown project "nosuch" in namespace "libs"`) ||
		!strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("error = %v, want unknown-project listing", err)
	}
}

func TestRunUnknownTargetOnProject(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "alpha", "nosuch")
	if err == nil || !strings.Contains(err.Error(), `has no target "nosuch"`) ||
		!strings.Contains(err.Error(), "build, test") {
		t.Fatalf("error = %v, want unknown-target listing", err)
	}
}

func TestRunNoProjectHasTarget(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "lint")
	if err == nil || !strings.Contains(err.Error(), `no project in namespace "libs" has a "lint" target`) {
		t.Fatalf("error = %v", err)
	}
}

func TestRunTooManyArguments(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "alpha", "build", "extra")
	if err == nil || !strings.Contains(err.Error(), "too many arguments") {
		t.Fatalf("error = %v, want the grammar error", err)
	}
}

func TestRunParallelExecutes(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, "run", "--parallel", "4", "libs", "alpha", "test")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(out, "parallel execution not implemented") {
		t.Errorf("output still has not-implemented warning:\n%s", out)
	}
	if !slices.Equal(f.runs, []string{"echo test"}) {
		t.Errorf("steps = %v, want [echo test]", f.runs)
	}
	if !strings.Contains(out, "==> libs/alpha:test") {
		t.Errorf("parallel output missing node block:\n%s", out)
	}

	if _, err := run(t, "run", "--parallel", "0", "libs", "alpha", "test"); err == nil || !strings.Contains(err.Error(), "--parallel must be at least 1") {
		t.Errorf("--parallel 0 error = %v, want at-least-1 error", err)
	}
}

// TestRunStepRendersAndExportsSmithTypeDir: steps template
// {{.SMITH_TYPE_DIR}} against the installed type directory, and the same
// path is exported to the step environment for shell-side use.
func TestRunStepRendersAndExportsSmithTypeDir(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"}},
		map[string]typeSpec{"mock/std/lib@1": {
			targets: map[string][]string{"build": {`echo {{.SMITH_TYPE_DIR}}`}},
		}},
	)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run: %v", err)
	}
	wantDir := filepath.Join(repo, ".smith", "types", "mock", "std", "lib@v1")
	if !slices.Equal(f.runs, []string{"echo " + wantDir}) {
		t.Errorf("runs = %v, want the step rendered with SMITH_TYPE_DIR", f.runs)
	}
	if len(f.envs) != 1 || !slices.Contains(f.envs[0], "SMITH_TYPE_DIR="+wantDir) {
		t.Errorf("step env missing SMITH_TYPE_DIR export: %v", f.envs)
	}
	if !slices.Contains(f.envs[0], "SMITH_NAMESPACE=libs") {
		t.Errorf("step env missing SMITH_NAMESPACE export: %v", f.envs[0])
	}
}

func TestRunLockMismatchIsHardError(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	// Tamper with the unpacked tree after the lock was written: the tree
	// drifts from the ingot, which is a hard error pointing at smith sync.
	installPath := filepath.Join(installedDir(t, repo, "mock/std/lib@v1"), "project-type.json")
	if err := os.WriteFile(installPath, []byte(`{"name":"mock/lib"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := run(t, "run", "libs", "alpha", "test")
	if err == nil || !strings.Contains(err.Error(), "drifted from the ingot") ||
		!strings.Contains(err.Error(), "smith sync") {
		t.Fatalf("error = %v, want custody hard error", err)
	}
}

func TestRunMissingLockIsHardError(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)
	if err := os.Remove(filepath.Join(repo, ".smith", "lock.json")); err != nil {
		t.Fatal(err)
	}

	_, err := run(t, "run", "libs", "alpha", "test")
	if err == nil || !strings.Contains(err.Error(), "run smith sync") {
		t.Fatalf("error = %v, want missing-lock error", err)
	}
}

func TestRunCycleErrorSurfaces(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo b"}, "test": {"echo t"}},
			deps:    map[string][]string{"build": {"test"}, "test": {"build"}},
		},
	})
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "alpha", "build")
	if err == nil || !strings.Contains(err.Error(), "dependency cycle") {
		t.Fatalf("error = %v, want cycle error", err)
	}
}

// TestRunRealExecution runs real shell steps end to end: order, closure,
// fail-fast, and stdio come from the actual runner.
func TestRunRealExecution(t *testing.T) {
	repo := t.TempDir()
	markers := filepath.Join(t.TempDir(), "markers")
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		"libs/beta": {name: "beta", typ: "mock/std/lib@1",
			deps: []manifest.Dependency{{Project: "libs/alpha", Targets: []string{"build"}, Before: []string{"build"}}}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{
				"build": {fmt.Sprintf(`echo "$(basename "$PWD"):build" >> %s`, markers)},
				"test":  {fmt.Sprintf(`echo "$(basename "$PWD"):test" >> %s`, markers)},
			},
			deps: map[string][]string{"build": {"test"}},
		},
	})
	t.Chdir(repo)

	out, err := run(t, "run", "libs", "beta", "build")
	if err != nil {
		t.Fatalf("run libs beta build: %v\noutput:\n%s", err, out)
	}
	data, err := os.ReadFile(markers)
	if err != nil {
		t.Fatalf("markers file: %v", err)
	}
	want := "alpha:test\nalpha:build\nbeta:test\nbeta:build\n" // shared type: each project's build closes over its own test
	if string(data) != want {
		t.Errorf("markers = %q, want %q", data, want)
	}
}

var workspaceTarget = map[string]config.RepoTarget{
	"python": {Type: "repo/uv/workspace@1"},
}

var workspaceTypeSpec = map[string]typeSpec{
	"repo/uv/workspace@1": {
		targets: map[string][]string{
			"setup": {"echo setup", "echo sync"},
			"clean": {"echo clean"},
		},
		wd: projecttype.WorkingDirProject,
	},
}

func TestRunRepoAttachmentAtRepoRoot(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, workspaceTypeSpec, workspaceTarget)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, "run", "repo", "python", "setup")
	if err != nil {
		t.Fatalf("run repo python setup: %v\noutput:\n%s", err, out)
	}
	if !slices.Equal(f.runs, []string{"echo setup", "echo sync"}) {
		t.Errorf("steps = %v", f.runs)
	}
	for _, dir := range f.dirs {
		if dir != repo {
			t.Errorf("attachment step ran in %q, want repo root %q", dir, repo)
		}
	}
	if !strings.Contains(out, "==> repo/python:setup") {
		t.Errorf("output missing the repo/python header:\n%s", out)
	}
}

func TestRunRepoUnknownAlias(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, workspaceTypeSpec, workspaceTarget)
	t.Chdir(repo)

	_, err := run(t, "run", "repo", "nosuch", "setup")
	if err == nil || !strings.Contains(err.Error(), `unknown repo target "nosuch"`) ||
		!strings.Contains(err.Error(), "repo/python") {
		t.Fatalf("error = %v, want unknown-alias error listing aliases", err)
	}
}

func TestRunRepoGrammarError(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, workspaceTypeSpec, workspaceTarget)
	t.Chdir(repo)

	_, err := run(t, "run", "repo", "python")
	if err == nil || !strings.Contains(err.Error(), "smith run repo <alias> <target>") {
		t.Fatalf("error = %v, want the repo grammar error", err)
	}
}

var schemasTarget = map[string]config.RepoTarget{
	"schemas": {Type: "repo/std/utils@1"},
}

// TestProjectDependsOnRepoAttachment: a manifest depends_on entry with a
// repo key pulls the attachment target into the closure before the
// dependent's target, on both single-project and repo-wide runs.
func TestProjectDependsOnRepoAttachment(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1",
			deps: []manifest.Dependency{{Repo: "schemas", Targets: []string{"sync"}, Before: []string{"build"}}}},
	}, map[string]typeSpec{
		"mock/std/lib@1":   {targets: map[string][]string{"build": {"echo alpha-build"}}},
		"repo/std/utils@1": {targets: map[string][]string{"sync": {"echo schemas-sync"}}},
	}, schemasTarget)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run libs alpha build: %v", err)
	}
	if !slices.Equal(f.runs, []string{"echo schemas-sync", "echo alpha-build"}) {
		t.Errorf("steps = %v, want repo attachment sync before the project build", f.runs)
	}

	f.runs, f.dirs = nil, nil
	if _, err := run(t, "run", "build"); err != nil {
		t.Fatalf("repo-wide build: %v", err)
	}
	if !slices.Equal(f.runs, []string{"echo schemas-sync", "echo alpha-build"}) {
		t.Errorf("repo-wide steps = %v, want the closure to include the attachment", f.runs)
	}
}

// TestProjectDependsOnUnknownRepoAlias: a repo key naming no repo_targets
// alias is a load-time error from discovery, for every command.
func TestProjectDependsOnUnknownRepoAlias(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1",
			deps: []manifest.Dependency{{Repo: "nosuch", Targets: []string{"sync"}, Before: []string{"build"}}}},
	}, nil)
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "alpha", "build")
	if err == nil || !strings.Contains(err.Error(), `repo dependency "nosuch" does not match any repo_targets alias`) {
		t.Fatalf("error = %v, want unknown-alias load error", err)
	}
}

// TestRunDottedTargetNames: target names may carry one dot segment (type-
// author namespacing for tooling types, e.g. env.get); the dotted name is
// one opaque token through load, dispatch, depends_on, listings, and help.
func TestRunDottedTargetNames(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/psi": {name: "psi", typ: "mock/std/psenv@1"},
	}, map[string]typeSpec{
		"mock/std/psenv@1": {
			targets: map[string][]string{"env.get": {"echo get"}, "env.put": {"echo put"}},
			deps:    map[string][]string{"env.get": {"env.put"}},
			descs:   map[string]string{"env.get": "read an env value"},
		},
	})
	t.Chdir(repo)

	// A dotted depends_on value resolves inside the type: env.put runs
	// before env.get.
	out, runs := runWithFake(t, "run", "libs", "psi", "env.get")
	if !slices.Equal(runs, []string{"echo put", "echo get"}) {
		t.Errorf("steps = %v, want the dotted depends_on closure (env.put, env.get)", runs)
	}
	if !strings.Contains(out, "==> libs/psi:env.put") || !strings.Contains(out, "==> libs/psi:env.get") {
		t.Errorf("output missing dotted node headers:\n%s", out)
	}

	// The show view uses the dotted names verbatim.
	out, err := run(t, "list", "libs", "psi")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if out != "\n -- libs/psi --\n\ntargets:\n  env.get -- read an env value\n  env.put\n" {
		t.Errorf("listing = %q", out)
	}

	// Target help resolves the dotted name.
	plainDisplay(t)
	out, err = run(t, "help", "libs", "psi", "env.get")
	if err != nil {
		t.Fatalf("help env.get: %v", err)
	}
	if !strings.Contains(out, "# libs/psi:env.get") || !strings.Contains(out, "```sh\necho get\n```") {
		t.Errorf("target help missing the dotted identity:\n%s", out)
	}
}

// TestRunMultiTypeRunExecutesWithOwnerTypeDir: targets from both composed
// types run through the ordinary machinery; each step sees the OWNING
// type's SMITH_TYPE_DIR.
func TestRunMultiTypeRunExecutesWithOwnerTypeDir(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", types: []string{"mock/std/lib@1", "mock/std/docs@1"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {`echo {{.SMITH_TYPE_DIR}}`}},
		},
		"mock/std/docs@1": {
			targets: map[string][]string{"docs": {`echo {{.SMITH_TYPE_DIR}}`}},
		},
	})
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	if _, err := run(t, "run", "libs", "alpha", "docs"); err != nil {
		t.Fatalf("run libs alpha docs: %v", err)
	}
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run libs alpha build: %v", err)
	}
	libDir := filepath.Join(repo, ".smith", "types", "mock", "std", "lib@v1")
	docsDir := filepath.Join(repo, ".smith", "types", "mock", "std", "docs@v1")
	if !slices.Equal(f.runs, []string{"echo " + docsDir, "echo " + libDir}) {
		t.Errorf("runs = %v, want per-target owning type dirs (docs, then build)", f.runs)
	}
	if len(f.envs) != 2 ||
		!slices.Contains(f.envs[0], "SMITH_TYPE_DIR="+docsDir) ||
		!slices.Contains(f.envs[1], "SMITH_TYPE_DIR="+libDir) {
		t.Errorf("env SMITH_TYPE_DIR exports = %v, want owning type dirs", f.envs)
	}
}

// TestRunMultiTypeCollisionIsHardError: two types declaring the same target
// fail loudly at first resolution, naming the project and both types.
func TestRunMultiTypeCollisionIsHardError(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", types: []string{"mock/std/lib@1", "mock/std/other@1"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo a"}},
		},
		"mock/std/other@1": {
			targets: map[string][]string{"build": {"echo b"}},
		},
	})
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "alpha")
	if err == nil || !strings.Contains(err.Error(), `project "libs/alpha"`) ||
		!strings.Contains(err.Error(), `both declare target "build"`) {
		t.Fatalf("error = %v, want composition collision naming project and types", err)
	}
}

// TestRunBareNamespaceHintsAtList: a namespace in the bare position is a
// listing attempt — the error says so and names both doors.
func TestRunBareNamespaceHintsAtList(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "libs")
	if err == nil || !strings.Contains(err.Error(), `"libs" is a namespace`) ||
		!strings.Contains(err.Error(), `smith list libs`) ||
		!strings.Contains(err.Error(), `smith run libs <target>`) {
		t.Fatalf("error = %v, want the namespace hint", err)
	}
}
