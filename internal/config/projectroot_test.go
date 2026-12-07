package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProjectRootForms: project_roots entries decode from both the sugar
// string form and the explicit mapping form, and marshal back preserving
// each form.
func TestProjectRootForms(t *testing.T) {
	yaml := "version: 1\nname: demo\n" +
		"registries:\n  - name: r\n    types: {git: https://example.com/t}\n" +
		"workspace:\n  project_roots:\n" +
		"    - libs\n" +
		"    - path: tools\n      description: repo tooling\n"
	path := filepath.Join(t.TempDir(), "repo.yml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Workspace.ProjectRoots) != 2 {
		t.Fatalf("roots = %v", cfg.Workspace.ProjectRoots)
	}
	sugar := cfg.Workspace.ProjectRoots[0]
	if sugar.Path != "libs" || sugar.Description != "" {
		t.Errorf("sugar entry = %+v", sugar)
	}
	explicit := cfg.Workspace.ProjectRoots[1]
	if explicit.Path != "tools" || explicit.Description != "repo tooling" {
		t.Errorf("explicit entry = %+v", explicit)
	}

	data, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "- libs\n") {
		t.Errorf("sugar entry did not marshal back as a scalar:\n%s", text)
	}
	if !strings.Contains(text, "path: tools") || !strings.Contains(text, "description: repo tooling") {
		t.Errorf("explicit entry lost its mapping form:\n%s", text)
	}
}
