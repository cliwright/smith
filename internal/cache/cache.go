// Package cache implements smith's dirty caching: per-(project, target)
// closure and output hashes stored under .smith/cache, so a run whose inputs
// are unchanged — and whose declared outputs are still present and unchanged
// — since its last successful completion is skipped. The store is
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

// Entry is one cached target record: its closure hash and, when the target
// declares generates, the content hash of the matched output files. An
// empty Outputs on a target with generates can never hit (its outputs are
// not all present).
type Entry struct {
	Hash    string `json:"hash"`
	Outputs string `json:"outputs,omitempty"`
}

// Store is the per-repo cache of entries keyed by "project:target".
type Store struct {
	Version int              `json:"version"`
	Entries map[string]Entry `json:"entries"`

	path string
}

func newStore(path string) *Store {
	return &Store{Version: 2, Entries: map[string]Entry{}, path: path}
}

// Path returns the store file path for a repo root.
func Path(repoRoot string) string {
	return filepath.Join(repoRoot, filepath.FromSlash(DirName), storeFileName)
}

// Load reads the store at path. A missing store yields an empty one (a cold
// cache is not an error). A store written by another format version also
// yields an empty v2 store — overwritten on the next Save — so upgrading
// smith never fails a run on an old cache. Malformed JSON is still a hard
// error.
func Load(path string) (*Store, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return newStore(path), nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if header.Version != 2 {
		return newStore(path), nil
	}
	var s Store
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if s.Entries == nil {
		s.Entries = map[string]Entry{}
	}
	s.path = path
	return &s, nil
}

// Get returns the stored entry for key, or the zero Entry when absent.
func (s *Store) Get(key string) (Entry, bool) {
	e, ok := s.Entries[key]
	return e, ok
}

// Put records key's entry (in memory; Save persists).
func (s *Store) Put(key string, entry Entry) {
	s.Entries[key] = entry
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
	for _, pattern := range globs {
		files, err := matchFiles(dir, pattern)
		if err != nil {
			return "", err
		}
		for _, m := range files {
			matched[m] = true
		}
	}
	return hashMatchedFiles(dir, matched)
}

// HashOutputs content-hashes the files matched by globs against dir, using
// the same (relative path, content hash) encoding as HashInputs, and reports
// whether every pattern matched at least one non-directory file. Unlike
// HashInputs, an unmatched pattern makes present=false (the hash is then ""
// and must be treated as a cache miss, never as a matching empty tree).
func HashOutputs(dir string, globs []string) (hash string, present bool, err error) {
	matched := map[string]bool{}
	for _, pattern := range globs {
		files, err := matchFiles(dir, pattern)
		if err != nil {
			return "", false, err
		}
		if len(files) == 0 {
			return "", false, nil
		}
		for _, m := range files {
			matched[m] = true
		}
	}
	h, err := hashMatchedFiles(dir, matched)
	return h, err == nil, err
}

func matchFiles(dir, pattern string) ([]string, error) {
	matches, err := doublestar.Glob(os.DirFS(dir), filepath.ToSlash(pattern))
	if err != nil {
		return nil, fmt.Errorf("pattern %q: %w", pattern, err)
	}
	var files []string
	for _, m := range matches {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(m)))
		if err != nil {
			return nil, fmt.Errorf("matching %s: %w", m, err)
		}
		if !info.IsDir() {
			files = append(files, m)
		}
	}
	return files, nil
}

func hashMatchedFiles(dir string, matched map[string]bool) (string, error) {
	paths := make([]string, 0, len(matched))
	for p := range matched {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	outer := sha256.New()
	for _, rel := range paths {
		file, err := os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", rel, err)
		}
		inner := sha256.New()
		_, copyErr := io.Copy(inner, file)
		closeErr := file.Close()
		if copyErr != nil {
			return "", fmt.Errorf("reading %s: %w", rel, copyErr)
		}
		if closeErr != nil {
			return "", fmt.Errorf("reading %s: %w", rel, closeErr)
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
