package cache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestHashInputsMatchesAndContent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.py"), "print('hi')\n")
	writeFile(t, filepath.Join(dir, "pkg", "mod.py"), "x = 1\n")
	writeFile(t, filepath.Join(dir, "pyproject.toml"), "[project]\n")
	writeFile(t, filepath.Join(dir, "README.md"), "docs\n")
	writeFile(t, filepath.Join(dir, "out", "ignored.py.bak"), "junk\n")

	h1, err := HashInputs(dir, []string{"**/*.py", "pyproject.toml"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h1 == "" {
		t.Fatal("HashInputs returned empty hash")
	}

	// Same inputs hash the same.
	h2, err := HashInputs(dir, []string{"**/*.py", "pyproject.toml"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h2 != h1 {
		t.Errorf("same files hashed differently: %s vs %s", h1, h2)
	}

	// Overlapping patterns deduplicate (each file counted once).
	h3, err := HashInputs(dir, []string{"**/*.py", "*.py", "pyproject.toml"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h3 != h1 {
		t.Errorf("overlapping patterns changed hash: %s vs %s", h3, h1)
	}

	// A content change changes the hash.
	writeFile(t, filepath.Join(dir, "main.py"), "print('bye')\n")
	h4, err := HashInputs(dir, []string{"**/*.py", "pyproject.toml"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h4 == h1 {
		t.Errorf("content change did not change hash: %s", h4)
	}

	// An added matching file changes the hash.
	writeFile(t, filepath.Join(dir, "new.py"), "y = 2\n")
	h5, err := HashInputs(dir, []string{"**/*.py", "pyproject.toml"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h5 == h4 {
		t.Errorf("added file did not change hash: %s", h5)
	}

	// A pattern matching nothing contributes nothing.
	h6, err := HashInputs(dir, []string{"**/*.py", "pyproject.toml", "*.go"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h6 != h5 {
		t.Errorf("empty-match pattern changed hash: %s vs %s", h6, h5)
	}
}

func TestHashInputsSkipsDirectories(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pkg", "mod.py"), "x = 1\n")
	// "**" matches both "pkg" (a directory — skipped) and "pkg/mod.py";
	// only the file counts.
	h, err := HashInputs(dir, []string{"**"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	before := h
	writeFile(t, filepath.Join(dir, "pkg", "mod.py"), "x = 2\n")
	h, err = HashInputs(dir, []string{"**"})
	if err != nil {
		t.Fatalf("HashInputs: %v", err)
	}
	if h == before {
		t.Errorf("content change did not change hash: %s", h)
	}
}

func TestStoreRoundtrip(t *testing.T) {
	path := Path(t.TempDir())

	// A missing store is a cold cache, not an error.
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if _, ok := s.Get("a:test"); ok {
		t.Fatal("fresh store has an entry")
	}

	s.Put("a:test", "abc123")
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	s2, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if h, ok := s2.Get("a:test"); !ok || h != "abc123" {
		t.Errorf("roundtrip = (%q, %v), want (abc123, true)", h, ok)
	}
}

func TestStoreRejectsCorruptAndWrongVersion(t *testing.T) {
	dir := t.TempDir()
	path := Path(dir)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "{not json")
	if _, err := Load(path); err == nil {
		t.Error("corrupt store: want error, got nil")
	}
	writeFile(t, path, `{"version": 2, "entries": {}}`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "version") {
		t.Errorf("version mismatch: want version error, got %v", err)
	}
}

func TestFingerprintBoundaries(t *testing.T) {
	// Length-prefixing makes part boundaries unambiguous.
	a := Fingerprint("ab", "c")
	b := Fingerprint("a", "bc")
	if a == b {
		t.Error("Fingerprint(\"ab\",\"c\") == Fingerprint(\"a\",\"bc\"); boundaries are ambiguous")
	}
	if Fingerprint("x") != Fingerprint("x") {
		t.Error("Fingerprint not deterministic")
	}
}

func TestEnsureGitignore(t *testing.T) {
	dir := t.TempDir()

	// Absent .gitignore is created with the fenced block.
	if err := EnsureGitignore(dir); err != nil {
		t.Fatalf("EnsureGitignore (create): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), ".smith/cache/") {
		t.Errorf("created .gitignore missing fence:\n%s", data)
	}

	// Idempotent: a second call does not duplicate the block.
	if err := EnsureGitignore(dir); err != nil {
		t.Fatalf("EnsureGitignore (repeat): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), gitignoreBlockLine) != 1 {
		t.Errorf("block duplicated:\n%s", data)
	}

	// Appends to an existing file lacking a trailing newline.
	dir2 := t.TempDir()
	writeFile(t, filepath.Join(dir2, ".gitignore"), "node_modules")
	if err := EnsureGitignore(dir2); err != nil {
		t.Fatalf("EnsureGitignore (append): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(dir2, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.HasPrefix(text, "node_modules\n") || !strings.Contains(text, gitignoreBlock()) {
		t.Errorf("append mangled existing content:\n%s", text)
	}

	// A hand-written ".smith/cache/" line counts as already fenced.
	dir3 := t.TempDir()
	writeFile(t, filepath.Join(dir3, ".gitignore"), "dist/\n.smith/cache/\n")
	if err := EnsureGitignore(dir3); err != nil {
		t.Fatalf("EnsureGitignore (hand-written): %v", err)
	}
	data, err = os.ReadFile(filepath.Join(dir3, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), gitignoreBlockStart) {
		t.Errorf("fenced block added despite hand-written line:\n%s", data)
	}
}
