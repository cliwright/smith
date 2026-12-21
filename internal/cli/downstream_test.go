package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/typeref"
)

// fruitOverrides gives every fruit-line project its own type with a
// distinct build step so the fake runner can prove execution order.
func fruitOverrides() map[string]typeSpec {
	step := func(s string) map[string][]string { return map[string][]string{"build": {s}} }
	return map[string]typeSpec{
		"mock/fruit/oranges@1": {targets: step("echo oranges-build")},
		"mock/fruit/apples@1":  {targets: step("echo apples-build")},
		"mock/fruit/grapes@1":  {targets: step("echo grapes-build")},
		"mock/fruit/bananas@1": {targets: step("echo bananas-build")},
	}
}

// fruitRepo builds a repo with the fruit line: apples and grapes depend on
// oranges, bananas (in services/, cross-namespace) depends on both.
func fruitRepo(t *testing.T, overrides map[string]typeSpec) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/oranges": {name: "oranges", typ: "mock/fruit/oranges@1"},
		"libs/apples": {name: "apples", typ: "mock/fruit/apples@1",
			deps: []manifest.Dependency{{Project: "libs/oranges", Targets: []string{"build"}, Before: []string{"build"}}}},
		"libs/grapes": {name: "grapes", typ: "mock/fruit/grapes@1",
			deps: []manifest.Dependency{{Project: "libs/oranges", Targets: []string{"build"}, Before: []string{"build"}}}},
		"services/bananas": {name: "bananas", typ: "mock/fruit/bananas@1",
			deps: []manifest.Dependency{
				{Project: "libs/apples", Targets: []string{"build"}, Before: []string{"build"}},
				{Project: "libs/grapes", Targets: []string{"build"}, Before: []string{"build"}},
			}},
	}, overrides)
	return repo
}

func TestRunDownstreamOrder(t *testing.T) {
	repo := fruitRepo(t, fruitOverrides())
	t.Chdir(repo)

	fake := &fakeExec{}
	useFakeExec(t, fake)
	out, err := run(t, "run", "libs", "oranges", "build", "--downstream")
	if err != nil {
		t.Fatalf("run --downstream: %v\noutput:\n%s", err, out)
	}
	want := []string{"echo oranges-build", "echo apples-build", "echo grapes-build", "echo bananas-build"}
	if !slices.Equal(fake.runs, want) {
		t.Errorf("execution order = %v, want %v (seed first, cross-namespace closure, one plan)", fake.runs, want)
	}
}

// A namespace scope with --downstream seeds every project in the namespace:
// the run spills into whatever depends on any of them, deduped.
func TestRunDownstreamNamespace(t *testing.T) {
	repo := fruitRepo(t, fruitOverrides())
	t.Chdir(repo)

	fake := &fakeExec{}
	useFakeExec(t, fake)
	out, err := run(t, "run", "libs", "build", "--downstream")
	if err != nil {
		t.Fatalf("run libs build --downstream: %v\noutput:\n%s", err, out)
	}
	want := []string{"echo oranges-build", "echo apples-build", "echo grapes-build", "echo bananas-build"}
	if !slices.Equal(fake.runs, want) {
		t.Errorf("execution order = %v, want %v (oranges first, bananas once)", fake.runs, want)
	}
}

func TestRunDownstreamSkipSummary(t *testing.T) {
	overrides := fruitOverrides()
	// bananas declares no build target: skipped and reported.
	overrides["mock/fruit/bananas@1"] = typeSpec{targets: map[string][]string{"package": {"echo bananas-package"}}}
	repo := fruitRepo(t, overrides)
	t.Chdir(repo)

	fake := &fakeExec{}
	useFakeExec(t, fake)
	out, err := run(t, "run", "libs", "oranges", "build", "--downstream")
	if err != nil {
		t.Fatalf("run --downstream: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, `ran 3, skipped 1 (type has no 'build' target) downstream of "libs/oranges"`) {
		t.Errorf("output missing the scoped skip summary:\n%s", out)
	}
	if got := len(fake.runs); got != 3 {
		t.Errorf("%d steps ran, want 3 (bananas skipped)", got)
	}
}

func TestRunDownstreamNoDeclarers(t *testing.T) {
	repo := fruitRepo(t, fruitOverrides())
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "oranges", "deploy", "--downstream")
	if err == nil || !strings.Contains(err.Error(), `no project downstream of "libs/oranges" declares target "deploy"`) {
		t.Fatalf("error = %v, want the no-declarers error", err)
	}
}

func TestRunDownstreamTrustGate(t *testing.T) {
	repo := fruitRepo(t, fruitOverrides())
	t.Chdir(repo)
	// A closure member's type is no longer trusted: the run refuses before
	// anything executes.
	removeTrustMarker(t, repo, typeref.TypeRef{Name: "mock/fruit/bananas", Version: 1})

	fake := &fakeExec{}
	useFakeExec(t, fake)
	_, err := run(t, "run", "libs", "oranges", "build", "--downstream")
	if err == nil || !strings.Contains(err.Error(), "refusing to run") ||
		!strings.Contains(err.Error(), "mock/fruit/bananas@1") {
		t.Fatalf("error = %v, want the trust gate naming bananas's type", err)
	}
	if len(fake.runs) != 0 {
		t.Errorf("%d steps ran despite the gate, want 0", len(fake.runs))
	}
}

// --downstream at repo scope is a loud error: downstream of the whole
// repository is the whole repository.
func TestRunDownstreamRepoScopeError(t *testing.T) {
	repo := fruitRepo(t, fruitOverrides())
	t.Chdir(repo)

	_, err := run(t, "run", "build", "--downstream")
	if err == nil || !strings.Contains(err.Error(), "--downstream at repo scope") {
		t.Fatalf("error = %v, want the repo-scope error", err)
	}
}

func TestRunDownstreamAttachmentError(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/oranges": {name: "oranges", typ: "mock/fruit/oranges@1"},
	}, fruitOverrides(), map[string]config.RepoTarget{
		"schemas": {Type: "repo/schemas/db@1"},
	})
	t.Chdir(repo)

	_, err := run(t, "run", "repo", "schemas", "sync", "--downstream")
	if err == nil || !strings.Contains(err.Error(), "--downstream is not supported for repo attachments") {
		t.Fatalf("error = %v, want the attachments error", err)
	}
}

func TestRunDownstreamWorkflowError(t *testing.T) {
	repo := t.TempDir()
	workflowFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "run", "workflow", "release", "ship", "--downstream")
	if err == nil || !strings.Contains(err.Error(), "--downstream is not supported for workflows") {
		t.Fatalf("error = %v, want the workflows error", err)
	}
}
