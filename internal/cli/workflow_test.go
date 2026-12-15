package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// workflowFixture builds two projects (libs/apples, services/fruit-basket)
// and a workflows/release.yml wiring the release choreography across them.
// "services" is an ordinary namespace here — the word is free again.
func workflowFixture(t *testing.T, repo string) {
	t.Helper()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/apples":           {name: "apples", typ: "mock/std/lib@1"},
		"services/fruit-basket": {name: "fruit-basket", typ: "mock/std/image@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"lint": {"echo lint"}, "test": {"echo test"}, "publish": {"echo publish"}},
			deps:    map[string][]string{"publish": {"test"}, "test": {"lint"}},
		},
		"mock/std/image@1": {
			targets: map[string][]string{"build": {"echo img-build"}, "push": {"echo img-push"}},
		},
	})
	dir := filepath.Join(repo, "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	wf := `version: 1
name: release
description: publish apples, then ship the image
targets:
  ship:
    - libs/apples: [test, publish]
    - services/fruit-basket: [build, push]
  verify:
    - libs/apples: [lint, test]
`
	if err := os.WriteFile(filepath.Join(dir, "release.yml"), []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowList(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "run", "workflow")
	if err != nil {
		t.Fatalf("run workflow: %v", err)
	}
	want := "Workflows:\n  release  -- publish apples, then ship the image\n"
	if out != want {
		t.Errorf("list = %q, want %q", out, want)
	}
}

func TestWorkflowListEmpty(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "run", "workflow")
	if err != nil {
		t.Fatalf("run workflow: %v", err)
	}
	if !strings.Contains(out, "no workflows defined") || !strings.Contains(out, "workflows/") {
		t.Errorf("output = %q, want the no-workflows guidance", out)
	}
}

func TestWorkflowShow(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "run", "workflow", "release")
	if err != nil {
		t.Fatalf("run workflow release: %v", err)
	}
	want := `workflow release
  publish apples, then ship the image
  ship:
    libs/apples: [test, publish]
    services/fruit-basket: [build, push]
  verify:
    libs/apples: [lint, test]
`
	if out != want {
		t.Errorf("show = %q, want %q", out, want)
	}
}

// TestWorkflowRun: a workflow target runs its steps in declared order, each
// step's targets through the ordinary closure (type deps apply: publish
// pulls test first; the fixture's own lint pulls in via test's closure).
func TestWorkflowRun(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	out, runs := runWithFake(t, "run", "workflow", "release", "ship")
	want := []string{"echo lint", "echo test", "echo publish", "echo img-build", "echo img-push"}
	if !slices.Equal(runs, want) {
		t.Errorf("steps = %v, want %v", runs, want)
	}
	if !strings.Contains(out, `workflow release — "ship" (2 steps)`) {
		t.Errorf("output missing the workflow header:\n%s", out)
	}
	if !strings.Contains(out, "==> libs/apples:publish") || !strings.Contains(out, "==> services/fruit-basket:push") {
		t.Errorf("output missing ref node headers:\n%s", out)
	}
}

// TestWorkflowGraphPrintsWithoutRunning: the graph form shows the execution
// order and runs nothing.
func TestWorkflowGraphPrintsWithoutRunning(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	f := &fakeExec{}
	useFakeExec(t, f)
	out, err := run(t, "run", "workflow", "release", "graph", "ship")
	if err != nil {
		t.Fatalf("graph: %v", err)
	}
	if len(f.runs) != 0 {
		t.Errorf("graph ran steps: %v", f.runs)
	}
	for _, want := range []string{"workflow release", "step 1:", "step 2:", "libs/apples:publish", "services/fruit-basket:push"} {
		if !strings.Contains(out, want) {
			t.Errorf("graph output missing %q:\n%s", want, out)
		}
	}
}

func TestWorkflowUnknownWorkflow(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "workflow", "nosuch", "ship")
	if err == nil || !strings.Contains(err.Error(), `unknown workflow "nosuch"`) ||
		!strings.Contains(err.Error(), "release") {
		t.Fatalf("error = %v, want unknown-workflow listing", err)
	}
}

func TestWorkflowUnknownTarget(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "workflow", "release", "nosuch")
	if err == nil || !strings.Contains(err.Error(), `workflow "release" has no target "nosuch"`) ||
		!strings.Contains(err.Error(), "ship, verify") {
		t.Fatalf("error = %v, want unknown-target listing", err)
	}
}

// TestWorkflowMissingTargetIsHardError: explicit entries never skip — a
// step naming a target the project does not declare fails loudly.
func TestWorkflowMissingTargetIsHardError(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)
	wf := `version: 1
name: broken
targets:
  ship:
    - services/fruit-basket: [deploy]
`
	if err := os.WriteFile(filepath.Join(repo, "workflows", "broken.yml"), []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := run(t, "run", "workflow", "broken", "ship")
	if err == nil || !strings.Contains(err.Error(), `project "services/fruit-basket"`) ||
		!strings.Contains(err.Error(), `has no target "deploy"`) {
		t.Fatalf("error = %v, want the missing-target hard error", err)
	}
}

// TestWorkflowUnknownProjectIsLoadTimeError: a step naming an unknown
// project ref fails at load — for every repo-scoped command.
func TestWorkflowUnknownProjectIsLoadTimeError(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)
	wf := "version: 1\nname: broken\ntargets:\n  ship: [{libs/nosuch: [test]}]\n"
	if err := os.WriteFile(filepath.Join(repo, "workflows", "broken.yml"), []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := run(t, "run", "libs", "alpha", "build")
	if err == nil || !strings.Contains(err.Error(), `unknown project "libs/nosuch"`) {
		t.Fatalf("error = %v, want the load-time unknown-project error", err)
	}
}

// TestWorkflowTrustGateApplies: workflow runs funnel through executePlan, so
// the trust gate covers them.
func TestWorkflowTrustGateApplies(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)
	// Untrust everything: no markers dir at all survives loadRepoContext —
	// remove the trust markers the fixture wrote.
	if err := os.RemoveAll(filepath.Join(repo, ".smith", "trust")); err != nil {
		t.Fatal(err)
	}

	_, err := run(t, "run", "workflow", "release", "ship")
	if err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("error = %v, want the trust gate", err)
	}
}
