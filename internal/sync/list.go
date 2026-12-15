package sync

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/typeref"
)

// RegistryEntry is one type version a registry offers: the listing unit of
// `smith types --remote`.
type RegistryEntry struct {
	Ref         typeref.TypeRef
	Description string
}

// ListIndex flattens a parsed registry catalog into one entry per published
// version, sorted by name then version. A non-numeric version key is a hard
// error, matching FetchIndex's posture: a broken index means a broken
// registry.
func ListIndex(idx *RegistryIndex) ([]RegistryEntry, error) {
	var entries []RegistryEntry
	for name, t := range idx.Types {
		for key := range t.Versions {
			version, err := strconv.Atoi(key)
			if err != nil {
				return nil, fmt.Errorf("registry index: type %s has non-numeric version key %q", name, key)
			}
			entries = append(entries, RegistryEntry{
				Ref:         typeref.TypeRef{Name: name, Version: version},
				Description: t.Description,
			})
		}
	}
	sortRegistryEntries(entries)
	return entries, nil
}

// ListPath walks a local registry tree (<lang>/<flavor>/<kind>/v<N>/),
// loading each shelf's project-type.json, and returns one entry per
// version, sorted by name then version. Corrupt or unloadable shelves are
// reported as warnings and the listing continues; a missing root is a hard
// error — the registry is configured, so its absence is a config problem,
// not an empty catalog.
func ListPath(dir string) ([]RegistryEntry, []string, error) {
	var entries []RegistryEntry
	var warnings []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		ptPath := filepath.Join(path, "project-type.json")
		if _, err := os.Stat(ptPath); err != nil {
			return nil // an ordinary directory, not a type shelf
		}
		pt, err := projecttype.Load(ptPath)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot load %s: %v", ptPath, err))
			return filepath.SkipDir
		}
		entries = append(entries, RegistryEntry{
			Ref:         typeref.TypeRef{Name: pt.Name, Version: pt.Version},
			Description: pt.Description,
		})
		return filepath.SkipDir
	})
	if err != nil {
		return nil, warnings, fmt.Errorf("registry path %s: %w", dir, err)
	}
	sortRegistryEntries(entries)
	return entries, warnings, nil
}

// sortRegistryEntries orders a listing by type name, then version.
func sortRegistryEntries(entries []RegistryEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Ref.Name != entries[j].Ref.Name {
			return entries[i].Ref.Name < entries[j].Ref.Name
		}
		return entries[i].Ref.Version < entries[j].Ref.Version
	})
}
