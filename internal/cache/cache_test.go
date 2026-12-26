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

	s.Put("a:test", Entry{Hash: "abc123"})
	s.Put("a:build", Entry{Hash: "def456", Outputs: "out789"})
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	s2, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if e, ok := s2.Get("a:test"); !ok || e.Hash != "abc123" || e.Outputs != "" {
		t.Errorf("roundtrip a:test = (%+v, %v), want (abc123, no outputs, true)", e, ok)
	}
	if e, ok := s2.Get("a:build"); !ok || e.Hash != "def456" || e.Outputs != "out789" {
		t.Errorf("roundtrip a:build = (%+v, %v), want (def456, out789, true)", e, ok)
	}
}

func TestStoreRejectsCorruptAndResetsWrongVersion(t *testing.T) {
	dir := t.TempDir()
	path := Path(dir)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "{not json")
	if _, err := Load(path); err == nil {
		t.Error("corrupt store: want error, got nil")
	}
	writeFile(t, path, `{"version": 2, "entries": {"a:test": 42}}`)
	if _, err := Load(path); err == nil {
		t.Error("v2 store with malformed entries: want error, got nil")
	}

	// A version-1 store (string-valued entries) resets to an empty v2 store
	// rather than failing — and can be saved back over the old file.
	writeFile(t, path, `{"version": 1, "entries": {"a:test": "abc123"}}`)
	s, err := Load(path)
	if err != nil {
		t.Fatalf("v1 store Load: %v", err)
	}
	if len(s.Entries) != 0 || s.Version != 2 {
		t.Errorf("v1 reset = version %d, %d entries, want version 2 with 0 entries", s.Version, len(s.Entries))
	}
	s.Put("a:build", Entry{Hash: "h2", Outputs: "o2"})
	if err := s.Save(); err != nil {
		t.Fatalf("Save after reset: %v", err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("re-Load after reset: %v", err)
	}
	if e, ok := reloaded.Get("a:build"); !ok || e.Hash != "h2" {
		t.Errorf("after reset Get = (%+v, %v), want hash h2", e, ok)
	}
}

func TestHashOutputs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "dist", "app"), "binary-v1")
	writeFile(t, filepath.Join(dir, "dist", "assets", "a.txt"), "asset-a")

	h1, present, err := HashOutputs(dir, []string{"dist/app", "dist/assets/*"})
	if err != nil || !present {
		t.Fatalf("HashOutputs present = (%v, %v), want true, nil", present, err)
	}

	// Missing one declared pattern (even when another matches) means not present.
	_, present, err = HashOutputs(dir, []string{"dist/app", "dist/missing/*.js"})
	if err != nil || present {
		t.Errorf("missing pattern present = (%v, %v), want false, nil", present, err)
	}

	// A pattern matching only a directory does not count as a produced file.
	_, present, err = HashOutputs(dir, []string{"dist/assets"})
	if err != nil || present {
		t.Errorf("directory-only match present = (%v, %v), want false, nil", present, err)
	}

	// Content change changes the output hash.
	writeFile(t, filepath.Join(dir, "dist", "app"), "binary-v2")
	h2, present, err := HashOutputs(dir, []string{"dist/app", "dist/assets/*"})
	if err != nil || !present {
		t.Fatalf("HashOutputs after edit present = (%v, %v)", present, err)
	}
	if h1 == h2 {
		t.Error("output content change did not change HashOutputs hash")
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
