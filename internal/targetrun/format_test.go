package targetrun

import (
	"context"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/term"
)

// formatFixture builds a one-project plan with a single-step target.
func formatFixture(t *testing.T, steps map[string][]string, roots []Node) *Plan {
	t.Helper()
	projects := []discovery.Project{mkProject("libs/alpha", "alpha", "mock/std/lib@1")}
	types := map[string]*projecttype.ProjectType{
		"alpha": mkType(steps, nil, projecttype.WorkingDirProject),
	}
	typeFor := func(p discovery.Project) (*Resolved, error) {
		return resolvedOf("/repo/.smith/types", types[p.Manifest.Name]), nil
	}
	plan, err := Build(projects, typeFor, roots, "/repo", "")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return plan
}

func TestExecuteEchoesStepsAndPrintsStatus(t *testing.T) {
	plan := formatFixture(t, map[string][]string{"build": {"echo one", "echo two"}}, []Node{{"libs/alpha", "build"}})
	var out strings.Builder
	f := &fakeRunner{}
	stats, err := plan.Execute(context.Background(), f, "/repo", &out)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	text := out.String()
	for _, want := range []string{"==> libs/alpha:build", "$ echo one", "$ echo two", "✓ libs/alpha:build ("} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
	if stats.Ran != 1 || stats.Cached != 0 || stats.Duration <= 0 {
		t.Errorf("stats = %+v, want Ran 1, Cached 0, positive Duration", stats)
	}
}

func TestExecuteSilentSuppressesEchoOnly(t *testing.T) {
	plan := formatFixture(t, map[string][]string{"build": {"echo one"}}, []Node{{"libs/alpha", "build"}})
	plan.Silent = true
	var out strings.Builder
	f := &fakeRunner{}
	if _, err := plan.Execute(context.Background(), f, "/repo", &out); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	text := out.String()
	if strings.Contains(text, "$ echo one") {
		t.Errorf("silent run echoed the step:\n%s", text)
	}
	if !strings.Contains(text, "==> libs/alpha:build") || !strings.Contains(text, "✓ libs/alpha:build") {
		t.Errorf("silent run lost header or status:\n%s", text)
	}
	if len(f.runs) != 1 {
		t.Errorf("%d runs, want 1 (steps still execute under --silent)", len(f.runs))
	}
}

func TestExecuteColorizesWhenStyleEnabled(t *testing.T) {
	plan := formatFixture(t, map[string][]string{"build": {"echo one"}}, []Node{{"libs/alpha", "build"}})
	plan.Style = term.Style{Enabled: true}
	var out strings.Builder
	f := &fakeRunner{}
	if _, err := plan.Execute(context.Background(), f, "/repo", &out); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "\x1b[") {
		t.Errorf("enabled style produced no ANSI codes:\n%s", text)
	}
	// The unstyled content is still there.
	if !strings.Contains(text, "==> libs/alpha:build") || !strings.Contains(text, "$ echo one") {
		t.Errorf("colored output lost content:\n%s", text)
	}
}

func TestExecuteFailurePrintsFailureMarkerAndPartialStats(t *testing.T) {
	plan := formatFixture(t, map[string][]string{"build": {"echo one"}}, []Node{{"libs/alpha", "build"}})
	var out strings.Builder
	f := &fakeRunner{failOn: "echo one"}
	stats, err := plan.Execute(context.Background(), f, "/repo", &out)
	if err == nil {
		t.Fatal("Execute: want failure, got nil")
	}
	text := out.String()
	if !strings.Contains(text, "✗ libs/alpha:build (") {
		t.Errorf("output missing failure marker:\n%s", text)
	}
	if strings.Contains(text, "✓") {
		t.Errorf("failed node printed a success marker:\n%s", text)
	}
	if stats.Ran != 0 {
		t.Errorf("stats.Ran = %d on failure, want 0", stats.Ran)
	}
}

func TestFormatDuration(t *testing.T) {
	if got := term.FormatDuration(0); got != "<0.1s" {
		t.Errorf("FormatDuration(0) = %q", got)
	}
	if got := term.FormatDuration(240000000); got != "0.2s" { // 240ms rounds to 0.2s
		t.Errorf("FormatDuration(240ms) = %q", got)
	}
}
