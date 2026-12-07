// Package cache implements smith's dirty caching: per-(project, target)
// closure hashes stored under .smith/cache, so a run whose inputs are
// unchanged since its last successful completion is skipped. The store is
// machine-local (never committed — smith fences .smith/cache/ out of the
// repo-root .gitignore), and only successful runs record hashes.
//
// See docs/specs/features/dirty-caching.md for the model: closure hash =
// hash(own fingerprint + sorted prerequisite closure hashes), where the own
// fingerprint covers input file contents, rendered steps, and the
// smith-controlled environment.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// DirName is the cache directory under the repo root.
const DirName = ".smith/cache"

const storeFileName = "targets.json"

// Store is the per-repo cache of closure hashes keyed by "project:target".
type Store struct {
	Version int               `json:"version"`
	Entries map[string]string `json:"entries"`

	path string
}

// Path returns the store file path for a repo root.
func Path(repoRoot string) string {
	return filepath.Join(repoRoot, filepath.FromSlash(DirName), storeFileName)
}

// Load reads the store at path. A missing store yields an empty one (a cold
// cache is not an error); a malformed one is a hard error — a corrupt cache
// must not silently disable caching.
func Load(path string) (*Store, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Store{Version: 1, Entries: map[string]string{}, path: path}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var s Store
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if s.Version != 1 {
		return nil, fmt.Errorf("%s: unsupported cache version %d", path, s.Version)
	}
	if s.Entries == nil {
		s.Entries = map[string]string{}
	}
	s.path = path
	return &s, nil
}

// Get returns the stored closure hash for key, or "" when absent.
func (s *Store) Get(key string) (string, bool) {
	h, ok := s.Entries[key]
	return h, ok
}

// Put records key's closure hash (in memory; Save persists).
func (s *Store) Put(key, hash string) {
	s.Entries[key] = hash
}

// Save writes the store back to its path, creating .smith/cache (and the
// fenced .gitignore block) as needed.
func (s *Store) Save() error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding cache: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(s.path), err)
	}
	if err := os.WriteFile(s.path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", s.path, err)
	}
	return nil
}

// HashInputs content-hashes the files matched by globs against dir: the sha256
// of the sorted (relative path, sha256 of content) pairs. Patterns support
// **. Deduplicated across overlapping patterns; directories never match. A
// pattern matching nothing contributes nothing — the author declares what a
// target reads, and an empty match set is a valid (if suspicious) declaration.
func HashInputs(dir string, globs []string) (string, error) {
	matched := map[string]bool{}
	fsys := os.DirFS(dir)
	for _, pattern := range globs {
		matches, err := doublestar.Glob(fsys, filepath.ToSlash(pattern))
		if err != nil {
			return "", fmt.Errorf("input pattern %q: %w", pattern, err)
		}
		for _, m := range matches {
			info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(m)))
			if err != nil {
				return "", fmt.Errorf("input %s: %w", m, err)
			}
			if !info.IsDir() {
				matched[m] = true
			}
		}
	}
	paths := make([]string, 0, len(matched))
	for p := range matched {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	outer := sha256.New()
	for _, rel := range paths {
		file, err := os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", fmt.Errorf("reading input %s: %w", rel, err)
		}
		inner := sha256.New()
		_, copyErr := io.Copy(inner, file)
		closeErr := file.Close()
		if copyErr != nil {
			return "", fmt.Errorf("reading input %s: %w", rel, copyErr)
		}
		if closeErr != nil {
			return "", fmt.Errorf("reading input %s: %w", rel, closeErr)
		}
		fmt.Fprintf(outer, "%s %s\n", rel, hex.EncodeToString(inner.Sum(nil)))
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}

// Fingerprint builds the closure-hash own-fingerprint: hash parts in order,
// each length-prefixed so boundaries are unambiguous.
func Fingerprint(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d %s\n", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

const (
	gitignoreBlockStart = "# >>> smith cache >>>"
	gitignoreBlockLine  = ".smith/cache/"
	gitignoreBlockEnd   = "# <<< smith cache <<<"
)

func gitignoreBlock() string {
	return strings.Join([]string{gitignoreBlockStart, gitignoreBlockLine, gitignoreBlockEnd}, "\n")
}

// EnsureGitignore keeps the cache machine-local: unless the repo-root
// .gitignore already fences the cache directory out — smith's sentinel block
// or any ".smith/cache/" line, a hand-written one counts — append the fenced
// block, creating the file when absent. Append-if-missing, so a repo that
// deliberately checks the cache in (remove the block) is left alone.
func EnsureGitignore(repoRoot string) error {
	path := filepath.Join(repoRoot, ".gitignore")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(path, []byte(gitignoreBlock()+"\n"), 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	for line := range strings.Lines(string(data)) {
		trimmed := strings.TrimSpace(line)
		if trimmed == gitignoreBlockLine || trimmed == gitignoreBlockStart {
			return nil
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	prefix := ""
	if len(data) > 0 && data[len(data)-1] != '\n' {
		prefix = "\n"
	}
	if _, err := fmt.Fprintf(f, "%s\n%s\n", prefix, gitignoreBlock()); err != nil {
		return fmt.Errorf("appending to %s: %w", path, err)
	}
	return nil
}
