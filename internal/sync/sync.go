// Package sync fetches project types from registries: raw-content HTTP
// against GitHub, a static registry index served over HTTP (the
// aqua/mise-style model — the index maps name@version to an artifact URL
// plus its sha256, replacing the per-file sidecar), or a local directory
// in registry layout (a registry source's "path" — the dev escape hatch
// for authoring loops).
//
// Transport is deliberately minimal: a registry source of the form
// {git: "https://github.com/<org>/<repo>"} maps to the raw-content base
// https://raw.githubusercontent.com/<org>/<repo>/main, and each type costs
// exactly two GETs — <type>/<flat-name>@v<N>.ingot and its checked-in
// .sha256 sidecar, which hashes the whole artifact. A {path: "<dir>"} source
// instead reads the same two files from <dir>/<type>/ on disk. A registry
// tree holds the type's CURRENT source (the version lives in
// project-type.json only); artifacts accumulate versioned on the type
// directory's shelf, so old versions stay fetchable. The
// ingot is the packed form of the type directory (project-type.json plus
// scripts/ and help/); there is no git clone, no GitHub API, no commit-SHA
// pinning, and no catalog listing: main-is-truth, and a type is immutable by
// policy (republishing a change means a new version).
package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/typeref"
)

// ErrNotFound is returned (wrapped) when a registry answers 404 for a type —
// the caller is expected to try the next registry in priority order.
var ErrNotFound = errors.New("type not found in registry")

// githubPrefix is the only supported registry URL shape.
const githubPrefix = "https://github.com/"

// RawBase maps a registry git URL to its raw-content base URL. Only
// github.com is supported for now.
func RawBase(gitURL string) (string, error) {
	if !strings.HasPrefix(gitURL, githubPrefix) {
		return "", fmt.Errorf("registry %q is not a GitHub URL (github.com only for now)", gitURL)
	}
	return "https://raw.githubusercontent.com/" + strings.TrimPrefix(gitURL, githubPrefix) + "/main", nil
}

// FetchedType is one verified project type download: the ingot bytes and
// their hash, as recorded in the lock.
type FetchedType struct {
	Content []byte // the .ingot archive
	Hash    string // "sha256:<hex>", as recorded in the lock
}

// Fetch downloads and verifies one type version from a raw-content base URL:
// the ingot body and its .sha256 sidecar, which must hash the body. A 404 on
// either GET yields an ErrNotFound wrap; a sidecar that does not match the
// body is a hard error (it also catches a push landing between the two GETs).
func Fetch(ctx context.Context, client *http.Client, base string, ref typeref.TypeRef) (*FetchedType, error) {
	ingotName := ingot.FileName(ref.Name, ref.Version)
	dir := fmt.Sprintf("%s/%s", ref.Name, ingotName)
	content, err := get(ctx, client, base+"/"+dir)
	if err != nil {
		return nil, fmt.Errorf("type %s: %w", ref, err)
	}
	sidecar, err := get(ctx, client, base+"/"+dir+".sha256")
	if err != nil {
		return nil, fmt.Errorf("type %s: %w", ref, err)
	}

	want, err := parseSidecar(sidecar, ingotName)
	if err != nil {
		return nil, fmt.Errorf("type %s: registry sidecar is malformed: %w", ref, err)
	}
	if got := strings.TrimPrefix(ingot.Hash(content), "sha256:"); got != want {
		return nil, fmt.Errorf("type %s: sidecar mismatch (registry content changed mid-fetch; retry, and if it persists the registry is broken)", ref)
	}
	return &FetchedType{Content: content, Hash: ingot.Hash(content)}, nil
}

// FetchProjectTypeVersion reads the version a raw-content git registry
// currently publishes for a type: main-is-truth, so the type directory's
// project-type.json names the current version. A 404 yields an ErrNotFound
// wrap so the caller falls through to the next registry in priority order.
func FetchProjectTypeVersion(ctx context.Context, client *http.Client, base, name string) (int, error) {
	data, err := get(ctx, client, base+"/"+name+"/project-type.json")
	if err != nil {
		return 0, fmt.Errorf("type %s: %w", name, err)
	}
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return 0, fmt.Errorf("type %s: project-type.json is malformed: %w", name, err)
	}
	return head.Version, nil
}

// FetchLocal reads and verifies one type version from a local registry
// tree — the same two artifacts Fetch downloads, read from the shelf at
// <root>/<type>/ on disk (the layout `smith smelt` writes). A missing
// artifact or sidecar yields an ErrNotFound wrap, mirroring the HTTP 404
// path so callers fall through to the next registry in priority order; a
// sidecar that does not match the artifact is a hard error.
func FetchLocal(root string, ref typeref.TypeRef) (*FetchedType, error) {
	ingotName := ingot.FileName(ref.Name, ref.Version)
	artifact := filepath.Join(root, filepath.FromSlash(ref.Name), ingotName)
	content, err := os.ReadFile(artifact)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", artifact, ErrNotFound)
		}
		return nil, fmt.Errorf("type %s: reading %s: %w", ref, artifact, err)
	}
	sidecar, err := os.ReadFile(artifact + ".sha256")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", artifact+".sha256", ErrNotFound)
		}
		return nil, fmt.Errorf("type %s: reading %s: %w", ref, artifact+".sha256", err)
	}
	want, err := parseSidecar(sidecar, ingotName)
	if err != nil {
		return nil, fmt.Errorf("type %s: registry sidecar is malformed: %w", ref, err)
	}
	if got := strings.TrimPrefix(ingot.Hash(content), "sha256:"); got != want {
		return nil, fmt.Errorf("type %s: sidecar mismatch (the type directory changed after smelting; re-run smith smelt)", ref)
	}
	return &FetchedType{Content: content, Hash: ingot.Hash(content)}, nil
}

// LocalArtifactHash reports the hash a local registry's sidecar pins for
// ref — what FetchLocal would verify against — without reading the
// artifact. found is false when the artifact (or its sidecar) is not on
// the shelf, the local 404; a present-but-unreadable or malformed sidecar
// is a hard error, mirroring FetchLocal.
func LocalArtifactHash(root string, ref typeref.TypeRef) (hash string, found bool, err error) {
	ingotName := ingot.FileName(ref.Name, ref.Version)
	artifact := filepath.Join(root, filepath.FromSlash(ref.Name), ingotName)
	if _, err := os.Stat(artifact); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("type %s: checking %s: %w", ref, artifact, err)
	}
	sidecar, err := os.ReadFile(artifact + ".sha256")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("type %s: reading %s: %w", ref, artifact+".sha256", err)
	}
	want, err := parseSidecar(sidecar, ingotName)
	if err != nil {
		return "", false, fmt.Errorf("type %s: registry sidecar is malformed: %w", ref, err)
	}
	return "sha256:" + want, true, nil
}

var sidecarHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// parseSidecar reads a sha256sum-format sidecar: "<64-hex>  <artifact-name>".
// The name field must match the artifact it guards.
func parseSidecar(data []byte, artifactName string) (string, error) {
	fields := strings.Fields(string(data))
	if len(fields) != 2 || fields[1] != artifactName || !sidecarHashPattern.MatchString(fields[0]) {
		return "", fmt.Errorf("want %q, got %q", "<sha256>  "+artifactName, strings.TrimSpace(string(data)))
	}
	return fields[0], nil
}

// get is a bare GET that treats 404 as ErrNotFound and any other non-2xx as
// an error.
func get(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%s: %w", url, ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 10<<20))
}

// RegistryIndex is the parsed registry.json served by an index source: the
// aqua/mise-style static catalog mapping name@version to an artifact URL
// plus its sha256. The index entry plays the sidecar's role for this
// transport (publisher hash → lock pin → installed verification).
type RegistryIndex struct {
	Version int                  `json:"version"`
	Types   map[string]IndexType `json:"types"`
}

// IndexType is one type's catalog entry: display metadata plus a version
// map keyed by the decimal version number ("1", "2", …).
type IndexType struct {
	Description string                  `json:"description"`
	Versions    map[string]IndexVersion `json:"versions"`
}

// IndexVersion is one published version: the artifact URL and the sha256
// the artifact must hash to (lowercase hex, like the sidecar format).
type IndexVersion struct {
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

// FetchIndex downloads and parses a registry index. Every failure —
// network, non-2xx, malformed JSON, wrong version — is a hard error: a
// broken index means a broken registry, not a missing type. Callers fetch
// once per registry per sync run; sync always goes to the network (sync is
// the explicit freshness verb — a cached index recreates the stale-sync
// bug class), and browsing commands get their own TTL cache when they
// land.
func FetchIndex(ctx context.Context, client *http.Client, url string) (*RegistryIndex, error) {
	data, err := get(ctx, client, url)
	if err != nil {
		return nil, fmt.Errorf("registry index: %w", err)
	}
	var idx RegistryIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("registry index %s is not valid JSON: %w", url, err)
	}
	if idx.Version != 1 {
		return nil, fmt.Errorf("registry index %s has version %d, want 1", url, idx.Version)
	}
	if idx.Types == nil {
		return nil, fmt.Errorf("registry index %s has no types map", url)
	}
	return &idx, nil
}

// Lookup resolves name@version in the index. A missing name or version is
// an ErrNotFound wrap so the caller falls through to the next registry.
func (idx *RegistryIndex) Lookup(name string, version int) (*IndexVersion, error) {
	t, ok := idx.Types[name]
	if !ok {
		return nil, fmt.Errorf("type %s@%d: %w", name, version, ErrNotFound)
	}
	entry, ok := t.Versions[strconv.Itoa(version)]
	if !ok {
		return nil, fmt.Errorf("type %s@%d: %w", name, version, ErrNotFound)
	}
	if !sidecarHashPattern.MatchString(entry.SHA256) {
		return nil, fmt.Errorf("type %s@%d: index sha256 %q is malformed", name, version, entry.SHA256)
	}
	if entry.URL == "" {
		return nil, fmt.Errorf("type %s@%d: index entry has no artifact URL", name, version)
	}
	return &entry, nil
}

// FetchFromIndex downloads the artifact named by the index entry and
// verifies its hash against the entry — the index replaces the per-file
// sidecar for this transport.
func FetchFromIndex(ctx context.Context, client *http.Client, entry *IndexVersion, ref typeref.TypeRef) (*FetchedType, error) {
	content, err := get(ctx, client, entry.URL)
	if err != nil {
		return nil, fmt.Errorf("type %s: %w", ref, err)
	}
	if got := strings.TrimPrefix(ingot.Hash(content), "sha256:"); got != entry.SHA256 {
		return nil, fmt.Errorf("type %s: index hash mismatch (registry content changed; if it persists the registry is broken)", ref)
	}
	return &FetchedType{Content: content, Hash: ingot.Hash(content)}, nil
}
