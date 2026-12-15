package cli

import (
	"strings"
	"testing"
)

// TestRunOutputFormatting: a run prints the node header, the "$ step" echo,
// the success status with duration, and the end-of-run summary — plain
// text in a buffer (no ANSI codes leak into piped output).
func TestRunOutputFormatting(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	out, _ := runWithFake(t, "run", "libs", "alpha", "build")
	for _, want := range []string{"==> libs/alpha:test", "$ echo test", "✓ libs/alpha:test (", "ran 2 — "} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("buffer output carries ANSI codes:\n%s", out)
	}
}

// TestSilentFlagSuppressesEcho: --silent hides the "$ step" echo; headers,
// status lines, and the summary stay.
func TestSilentFlagSuppressesEcho(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	out, _ := runWithFake(t, "--silent", "run", "libs", "alpha", "build")
	if strings.Contains(out, "$ echo") {
		t.Errorf("--silent echoed steps:\n%s", out)
	}
	for _, want := range []string{"==> libs/alpha:test", "✓ libs/alpha:test (", "ran 2 — "} {
		if !strings.Contains(out, want) {
			t.Errorf("--silent output missing %q:\n%s", want, out)
		}
	}
}
