package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const releaseWorkflow = `version: 1
name: release
description: publish apples, then ship the image
targets:
  ship:
    - libs/apples: [lint, test, publish]
    - images/fruit-basket: [build, push, copy]
  verify:
    - libs/apples: [lint, test]
`

func writeWorkflow(t *testing.T, dir, file, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "release.yml", releaseWorkflow)
	refs := map[string]bool{"libs/apples": true, "images/fruit-basket": true}

	workflows, err := LoadDir(dir, refs)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(workflows) != 1 {
		t.Fatalf("LoadDir returned %d workflows, want 1", len(workflows))
	}
	w := workflows[0]
	if w.Name != "release" || w.Description == "" {
		t.Errorf("workflow = %+v", w)
	}
	ship := w.Targets["ship"]
	if len(ship) != 2 {
		t.Fatalf("ship steps = %d, want 2", len(ship))
	}
	if ship[0].Project != "libs/apples" || strings.Join(ship[0].Targets, ",") != "lint,test,publish" {
		t.Errorf("step 0 = %+v", ship[0])
	}
	if ship[1].Project != "images/fruit-basket" || strings.Join(ship[1].Targets, ",") != "build,push,copy" {
		t.Errorf("step 1 = %+v", ship[1])
	}
	if got := w.TargetNames(); strings.Join(got, ",") != "ship,verify" {
		t.Errorf("TargetNames = %v, want [ship verify]", got)
	}
}

func TestLoadDirMissingDirMeansNoWorkflows(t *testing.T) {
	workflows, err := LoadDir(filepath.Join(t.TempDir(), "nope"), nil)
	if err != nil || len(workflows) != 0 {
		t.Fatalf("LoadDir = %v, %v; want no workflows, no error", workflows, err)
	}
}

func TestLoadDirRejectsUnknownProject(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "release.yml", releaseWorkflow)

	_, err := LoadDir(dir, map[string]bool{"libs/apples": true})
	want := `unknown project "images/fruit-basket"`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestLoadDirRejectsDuplicateProjectWithinOneTarget(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "release.yml", `version: 1
name: release
targets:
  ship:
    - libs/apples: [test]
    - libs/apples: [build]
`)

	_, err := LoadDir(dir, map[string]bool{"libs/apples": true})
	want := `lists project "libs/apples" twice`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
	// The same project in DIFFERENT targets is fine.
	writeWorkflow(t, dir, "release.yml", `version: 1
name: release
targets:
  verify: [{libs/apples: [test]}]
  ship: [{libs/apples: [build]}]
`)
	if _, err := LoadDir(dir, map[string]bool{"libs/apples": true}); err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
}

func TestLoadDirRejectsDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "a.yml", "version: 1\nname: release\ntargets:\n  ship: [{libs/apples: [test]}]\n")
	writeWorkflow(t, dir, "b.yml", "version: 1\nname: release\ntargets:\n  ship: [{libs/apples: [test]}]\n")

	_, err := LoadDir(dir, map[string]bool{"libs/apples": true})
	want := `duplicate workflow name "release"`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestLoadRejectsBadShape(t *testing.T) {
	dir := t.TempDir()
	// A bare project name (no namespace) fails the schema's step-key pattern.
	writeWorkflow(t, dir, "bad.yml", "version: 1\nname: release\ntargets:\n  ship: [{apples: [test]}]\n")
	if _, err := LoadDir(dir, map[string]bool{"libs/apples": true}); err == nil ||
		!strings.Contains(err.Error(), "schema validation failed") {
		t.Fatalf("error = %v, want a schema failure naming the step key", err)
	}
}
