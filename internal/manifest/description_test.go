package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDescriptionRoundtrip: the optional description loads and marshals
// back; a manifest without one leaves the field empty.
func TestDescriptionRoundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smith.yml")
	err := os.WriteFile(path, []byte("version: 1\nname: alpha\ntype: python/astral/lib@1\ndescription: shared utilities library\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m.Description != "shared utilities library" {
		t.Errorf("Description = %q", m.Description)
	}
	data, err := Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), "description: shared utilities library") {
		t.Errorf("marshaled manifest lost the description:\n%s", data)
	}

	// Without a description the field stays empty and marshals without it.
	path2 := filepath.Join(dir, "smith2.yml")
	if err := os.WriteFile(path2, []byte("version: 1\nname: beta\ntype: python/astral/lib@1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m2.Description != "" {
		t.Errorf("Description = %q, want empty", m2.Description)
	}
	data, err = Marshal(m2)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), "description") {
		t.Errorf("marshaled manifest gained a description key:\n%s", data)
	}
}
