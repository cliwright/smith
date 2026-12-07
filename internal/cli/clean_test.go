package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	repo := buildMockRepo(t, []string{"libs"}, nil)
	t.Chdir(repo)

	cacheDir := filepath.Join(repo, ".smith", "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "targets.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, "clean")
	if err != nil {
		t.Fatalf("clean: %v", err)
	}
	if !strings.Contains(out, "removed .smith/cache") {
		t.Errorf("output = %q, want removal report", out)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Errorf(".smith/cache still exists after clean: %v", err)
	}

	out, err = run(t, "clean")
	if err != nil {
		t.Fatalf("second clean: %v", err)
	}
	if !strings.Contains(out, "nothing to clean") {
		t.Errorf("second clean output = %q, want nothing-to-clean report", out)
	}
}
