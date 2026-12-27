package smith_test

import (
	"strings"
	"testing"

	"github.com/cliwright/smith"
)

func TestDocPagesAndDoc(t *testing.T) {
	pages := smith.DocPages()
	if len(pages) < 10 {
		t.Fatalf("DocPages returned %d pages, want at least 10", len(pages))
	}
	found := false
	for _, p := range pages {
		if strings.Contains(p, "/") {
			t.Errorf("DocPages must only list top-level pages, got %q", p)
		}
		if p == "reference" || p == "smith-yml" {
			found = true
		}
	}
	if !found {
		t.Errorf("DocPages missing reference or smith-yml: %v", pages)
	}

	a, err := smith.Doc("reference")
	if err != nil {
		t.Fatalf("Doc(reference): %v", err)
	}
	b, err := smith.Doc("reference.md")
	if err != nil {
		t.Fatalf("Doc(reference.md): %v", err)
	}
	if a != b || !strings.Contains(a, "# Command reference") {
		t.Error("Doc with and without .md suffix differ or returned wrong content")
	}

	if _, err := smith.Doc("adr/0001-git-cliff-changelogs"); err == nil || !strings.Contains(err.Error(), "available:") {
		t.Errorf("Doc for excluded ADR page error = %v, want unknown-page error listing available", err)
	}
	if _, err := smith.Doc("../go.mod"); err == nil {
		t.Error("Doc path traversal attempt did not error")
	}
}

func TestAgentGuide(t *testing.T) {
	g := smith.AgentGuide()
	for _, want := range []string{"--vars-file", "smith trust", "smith docs", "smith run", "--parallel"} {
		if !strings.Contains(g, want) {
			t.Errorf("AgentGuide missing %q", want)
		}
	}
	if strings.Contains(g, "cookiecutter") || strings.Contains(g, "Cookiecutter") {
		t.Error("AgentGuide mentions Cookiecutter")
	}
}
