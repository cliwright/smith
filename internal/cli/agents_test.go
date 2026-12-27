package cli

import (
	"strings"
	"testing"
)

func TestAgentsCommand(t *testing.T) {
	out, err := run(t, "agents")
	if err != nil {
		t.Fatalf("agents: %v", err)
	}
	if !strings.HasPrefix(out, "smith — agent guide") || !strings.Contains(out, "--vars-file") {
		t.Errorf("unexpected agents output:\n%s", out)
	}
	if _, err := run(t, "agents", "extra"); err == nil {
		t.Error("agents with an extra argument should fail")
	}
}

func TestDocsCommand(t *testing.T) {
	out, err := run(t, "docs")
	if err != nil {
		t.Fatalf("docs list: %v", err)
	}
	if !strings.Contains(out, "available pages:") || !strings.Contains(out, "  reference\n") || !strings.Contains(out, "  smith-yml\n") {
		t.Errorf("docs list missing expected pages:\n%s", out)
	}

	pageOut, err := run(t, "docs", "reference")
	if err != nil {
		t.Fatalf("docs reference: %v", err)
	}
	suffixOut, err := run(t, "docs", "reference.md")
	if err != nil {
		t.Fatalf("docs reference.md: %v", err)
	}
	if pageOut != suffixOut || !strings.Contains(pageOut, "# Command reference") {
		t.Errorf("docs output mismatch between page and page.md")
	}

	_, err = run(t, "docs", "does-not-exist")
	if err == nil || !strings.Contains(err.Error(), `unknown docs page "does-not-exist"`) || !strings.Contains(err.Error(), "reference") {
		t.Errorf("unknown docs page error = %v, want unknown-page error listing available pages", err)
	}
}
