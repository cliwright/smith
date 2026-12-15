package sync

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/typeref"
)

func TestListIndex(t *testing.T) {
	idx := &RegistryIndex{Version: 1, Types: map[string]IndexType{
		"python/astral/lib": {
			Description: "Python library on the Astral toolchain",
			Versions:    map[string]IndexVersion{"2": {}, "1": {}},
		},
		"go/std/tool": {
			Description: "Go CLI tool",
			Versions:    map[string]IndexVersion{"1": {}},
		},
		"repo/uv/workspace": {
			Description: "",
			Versions:    map[string]IndexVersion{"1": {}},
		},
	}}

	entries, err := ListIndex(idx)
	if err != nil {
		t.Fatalf("ListIndex: %v", err)
	}
	want := []RegistryEntry{
		{Ref: typeref.TypeRef{Name: "go/std/tool", Version: 1}, Description: "Go CLI tool"},
		{Ref: typeref.TypeRef{Name: "python/astral/lib", Version: 1}, Description: "Python library on the Astral toolchain"},
		{Ref: typeref.TypeRef{Name: "python/astral/lib", Version: 2}, Description: "Python library on the Astral toolchain"},
		{Ref: typeref.TypeRef{Name: "repo/uv/workspace", Version: 1}, Description: ""},
	}
	if len(entries) != len(want) {
		t.Fatalf("ListIndex returned %d entries, want %d: %v", len(entries), len(want), entries)
	}
	for i, e := range entries {
		if e != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, e, want[i])
		}
	}
}

func TestListIndexRejectsNonNumericVersionKey(t *testing.T) {
	idx := &RegistryIndex{Version: 1, Types: map[string]IndexType{
		"python/astral/lib": {Description: "x", Versions: map[string]IndexVersion{"latest": {}}},
	}}
	if _, err := ListIndex(idx); err == nil || !strings.Contains(err.Error(), "non-numeric version key") {
		t.Fatalf("ListIndex error = %v, want the non-numeric key named", err)
	}
}

// writeShelf lays one type version down in registry layout
// (<name>/v<version>/project-type.json) under root.
func writeShelf(t *testing.T, root, name string, version int, body string) {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(name), "v"+strconv.Itoa(version))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "project-type.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const shelfLibV1 = `{"name":"python/astral/lib","version":1,"description":"Python library on the Astral toolchain","tools":["python","uv"],"targets":{"build":["uv build"]}}`
const shelfLibV2 = `{"name":"python/astral/lib","version":2,"description":"Python library, v2","tools":["python","uv"],"targets":{"build":["uv build"]}}`
const shelfToolV1 = `{"name":"go/std/tool","version":1,"description":"Go CLI tool","tools":["go"],"targets":{"build":["go build ./..."]}}`

func TestListPath(t *testing.T) {
	root := t.TempDir()
	writeShelf(t, root, "python/astral/lib", 2, shelfLibV2)
	writeShelf(t, root, "python/astral/lib", 1, shelfLibV1)
	writeShelf(t, root, "go/std/tool", 1, shelfToolV1)
	// Not a shelf: no project-type.json — skipped silently.
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A corrupt shelf is a warning; the listing continues.
	writeShelf(t, root, "broken/std/thing", 1, `{"name":`)

	entries, warnings, err := ListPath(root)
	if err != nil {
		t.Fatalf("ListPath: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "broken/std/thing") {
		t.Errorf("warnings = %v, want one naming the corrupt shelf", warnings)
	}
	want := []string{"go/std/tool@1", "python/astral/lib@1", "python/astral/lib@2"}
	if len(entries) != len(want) {
		t.Fatalf("ListPath returned %d entries, want %d: %v", len(entries), len(want), entries)
	}
	for i, e := range entries {
		if e.Ref.String() != want[i] {
			t.Errorf("entry %d = %s, want %s", i, e.Ref, want[i])
		}
	}
	if entries[1].Description != "Python library on the Astral toolchain" {
		t.Errorf("lib@1 description = %q", entries[1].Description)
	}
}

func TestListPathMissingDirIsAnError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	if _, _, err := ListPath(missing); err == nil || !strings.Contains(err.Error(), "registry path") {
		t.Fatalf("ListPath error = %v, want the missing registry path named", err)
	}
}
