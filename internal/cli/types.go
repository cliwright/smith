package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/lock"
	"github.com/cliwright/smith/internal/projecttype"
	syncpkg "github.com/cliwright/smith/internal/sync"
	"github.com/cliwright/smith/internal/term"
	"github.com/cliwright/smith/internal/trust"
	"github.com/cliwright/smith/internal/typeref"
)

// typeNamePattern validates the name-only form of `smith types <name>`.
var typeNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*(/[a-z][a-z0-9-]*){2}$`)

func newTypesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "types [--remote] [<name>[@<version>]]",
		Short: "Browse the project types installed in this repository",
		Long: `Browse the project types installed in this repository's
.smith/types directory (repo-local — checked in by default, so a clone
builds without a sync step). Requires a Smith repository.

With no arguments, lists every installed type, sorted by name then version,
each annotated with its lock status from .smith/lock.json (pinned,
not pinned, or hash mismatch — run smith sync) and its trust status from
.smith/trust/ (trusted, untrusted, or stale — see "smith trust"). With a
name, lists every installed version of that type; with name@version, prints
the full definition: description, capabilities, tools, working_dir, params,
environment, targets, target depends_on, and both statuses.

With --remote, lists what the repo's configured registries OFFER instead:
one name@version line per published version, annotated with the registry
that would serve it (registries resolve in sync's order — local path
sources first — and a ref offered by several registries is shown only for
the winner). Path registries are walked on disk, index registries serve
their catalog; git registries have no catalog by design and are noted as
not listable. --remote takes an optional name filter; name@version detail
is installed-only (sync it first).`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTypes(cmd, args)
		},
	}
	cmd.Flags().Bool("remote", false,
		"list the types the configured registries offer instead of the installed ones (optionally filtered by name)")
	return cmd
}

// installedType is one type found in the repo's .smith/types.
type installedType struct {
	ref  typeref.TypeRef
	path string // the installed project-type.json
	hash string // the installed ingot's hash, "" when the artifact is absent
	pt   *projecttype.ProjectType
}

func runTypes(cmd *cobra.Command, args []string) error {
	remote, err := cmd.Flags().GetBool("remote")
	if err != nil {
		return err
	}
	if remote {
		return runTypesRemote(cmd, args)
	}
	out := stdout(cmd)
	style := term.For(out)

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith types: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	installRoot := typesDir(repoRoot)

	installed, warnings, err := scanInstalledTypes(installRoot)
	if err != nil {
		return err
	}
	for _, warning := range warnings {
		fmt.Fprintf(out, "warning: %s\n", warning)
	}
	if len(installed) == 0 {
		fmt.Fprintf(out, "no project types installed in %s yet — run smith sync to fetch the types this repo uses\n",
			filepath.Join(cacheDirName, "types"))
		return nil
	}

	// Every type is annotated with its chain-of-custody status against the
	// repo's lock; a lock that exists but cannot load is a warning, and a
	// missing lock means nothing is pinned yet.
	repoLock := &lock.Lock{Version: 1, Types: map[string]lock.TypePin{}}
	loaded, err := lock.Load(filepath.Join(repoRoot, cacheDirName, lockJSONName))
	switch {
	case err == nil:
		repoLock = loaded
	case errors.Is(err, os.ErrNotExist):
	default:
		fmt.Fprintf(out, "warning: could not load %s: %v (treating every type as not pinned)\n",
			filepath.Join(cacheDirName, lockJSONName), err)
	}
	status := func(it installedType) string {
		return lockStatus(repoLock, it.ref, it.hash)
	}
	// Trust annotates next to custody: the marker must match the installed
	// ingot, independent of what the lock pins.
	trustStatus := func(it installedType) string {
		status, _, err := trust.Check(repoRoot, it.ref, it.hash)
		if err != nil {
			return "unverifiable"
		}
		return status.String()
	}
	// Status colors match the doctor table's language: good is green,
	// absent/neutral is dim, anything drifted is red.
	statusColor := func(s string) string {
		switch s {
		case "pinned", "trusted":
			return style.Green(s)
		case "not pinned", "untrusted":
			return style.Dim(s)
		default: // hash mismatch, no ingot, stale, unverifiable
			return style.Red(s)
		}
	}
	annotation := func(it installedType) string {
		return "[" + statusColor(status(it)) + ", " + statusColor(trustStatus(it)) + "]"
	}
	if trust.Bypassed() {
		fmt.Fprintln(out, "SMITH_AUTO_TRUST=1 — trust model bypassed")
	}

	if len(args) == 0 {
		width := refWidth(installed)
		for _, it := range installed {
			fmt.Fprintf(out, "%s  %s  %s\n", style.Header(pad(it.ref.String(), width)), it.pt.Description, annotation(it))
		}
		return nil
	}

	arg := args[0]
	if strings.Contains(arg, "@") {
		return showTypeDetail(out, installed, arg, status, trustStatus)
	}
	return showTypeVersions(out, installed, arg, annotation)
}

// scanInstalledTypes walks .smith/types, loading every installed type: a
// directory holding project-type.json (the unpacked form of the type's
// ingot). The installed hash is the ingot artifact's hash, for the
// chain-of-custody annotation. Corrupt or unloadable entries are reported as
// warnings; the listing continues. Legacy pre-ingot flat installs
// (<name>@v<N>.json) are flagged for migration. Sorted by name, then
// version.
func scanInstalledTypes(installRoot string) ([]installedType, []string, error) {
	var installed []installedType
	var warnings []string
	err := filepath.WalkDir(installRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			if filepath.Dir(path) == installRoot && strings.HasSuffix(d.Name(), ".json") {
				warnings = append(warnings, fmt.Sprintf("legacy pre-ingot install %s; run smith sync to migrate", path))
			}
			return nil
		}
		ptPath := filepath.Join(path, "project-type.json")
		if _, err := os.Stat(ptPath); err != nil {
			return nil // an ordinary directory, not an installed type
		}
		pt, err := projecttype.Load(ptPath)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot load %s: %v", ptPath, err))
			return filepath.SkipDir
		}
		hash := ""
		matches, globErr := filepath.Glob(filepath.Join(path, "*.ingot"))
		switch {
		case globErr != nil:
			warnings = append(warnings, fmt.Sprintf("scanning %s: %v", path, globErr))
		case len(matches) == 1:
			if data, err := os.ReadFile(matches[0]); err == nil {
				hash = ingot.Hash(data)
			} else {
				warnings = append(warnings, fmt.Sprintf("cannot read %s: %v", matches[0], err))
			}
		case len(matches) > 1:
			warnings = append(warnings, fmt.Sprintf("%s contains multiple ingots; run smith sync", path))
		}
		installed = append(installed, installedType{
			ref:  typeref.TypeRef{Name: pt.Name, Version: pt.Version},
			path: ptPath,
			hash: hash,
			pt:   pt,
		})
		return filepath.SkipDir
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, warnings, nil
	}
	if err != nil {
		return nil, warnings, fmt.Errorf("scanning %s: %w", installRoot, err)
	}
	sort.Slice(installed, func(i, j int) bool {
		if installed[i].ref.Name != installed[j].ref.Name {
			return installed[i].ref.Name < installed[j].ref.Name
		}
		return installed[i].ref.Version < installed[j].ref.Version
	})
	return installed, warnings, nil
}

// lockStatus annotates one installed type with its chain-of-custody status
// against the lock: the pin's hash must match the installed ingot.
func lockStatus(lk *lock.Lock, ref typeref.TypeRef, hash string) string {
	pin, ok := lk.Types[ref.String()]
	if !ok {
		return "not pinned"
	}
	if hash == "" {
		return "no ingot — run smith sync"
	}
	if pin.Hash != hash {
		return "hash mismatch — run smith sync"
	}
	return "pinned"
}

func showTypeVersions(out io.Writer, installed []installedType, name string, status func(installedType) string) error {
	if !typeNamePattern.MatchString(name) {
		return fmt.Errorf("want <language>/<flavor>/<kind> or <language>/<flavor>/<kind>@<version>, got %q", name)
	}
	var versions []installedType
	for _, it := range installed {
		if it.ref.Name == name {
			versions = append(versions, it)
		}
	}
	if len(versions) == 0 {
		return fmt.Errorf("type %q is not installed (installed: %s)", name, strings.Join(installedNames(installed), ", "))
	}
	for _, it := range versions {
		fmt.Fprintf(out, "%d  %s  %s\n", it.ref.Version, it.pt.Description, status(it))
	}
	return nil
}

func showTypeDetail(out io.Writer, installed []installedType, arg string, status, trustStatus func(installedType) string) error {
	ref, err := typeref.Parse(arg)
	if err != nil {
		return err
	}
	var found *installedType
	for i := range installed {
		if installed[i].ref == ref {
			found = &installed[i]
			break
		}
	}
	if found == nil {
		var versions []string
		for _, it := range installed {
			if it.ref.Name == ref.Name {
				versions = append(versions, strconv.Itoa(it.ref.Version))
			}
		}
		if len(versions) == 0 {
			return fmt.Errorf("type %q is not installed (installed: %s)", ref.Name, strings.Join(installedNames(installed), ", "))
		}
		return fmt.Errorf("type %s is not installed (installed versions: %s)", ref, strings.Join(versions, ", "))
	}

	pt := found.pt
	fmt.Fprintf(out, "%s\n", found.ref)
	fmt.Fprintf(out, "  description: %s\n", pt.Description)
	if len(pt.Capabilities) > 0 {
		fmt.Fprintf(out, "  capabilities: %s\n", strings.Join(capabilityStrings(pt.Capabilities), ", "))
	}
	fmt.Fprintf(out, "  tools: %s\n", strings.Join(projecttype.ToolNames(pt.Tools), ", "))
	fmt.Fprintf(out, "  working_dir: %s\n", pt.WorkingDir)
	if len(pt.Params) > 0 {
		fmt.Fprintln(out, "  params:")
		for _, key := range sortedStringKeysParams(pt.Params) {
			param := pt.Params[key]
			line := fmt.Sprintf("    %s (default: %s)", key, param.Default)
			if param.Description != "" {
				line += " — " + param.Description
			}
			fmt.Fprintln(out, line)
		}
	}
	if len(pt.Environment) > 0 {
		fmt.Fprintln(out, "  environment:")
		for _, key := range sortedStringKeys(pt.Environment) {
			fmt.Fprintf(out, "    %s=%s\n", key, pt.Environment[key])
		}
	}
	fmt.Fprintln(out, "  targets:")
	for _, target := range sortedKeys(pt.Targets) {
		fmt.Fprintf(out, "    %s:\n", target)
		if pt.Targets[target].Description != "" {
			fmt.Fprintf(out, "      description: %s\n", pt.Targets[target].Description)
		}
		for _, step := range pt.Targets[target].Steps {
			fmt.Fprintf(out, "      %s\n", step)
		}
	}
	if len(pt.DependsOn) > 0 {
		fmt.Fprintln(out, "  depends_on:")
		for _, target := range sortedKeys(pt.DependsOn) {
			fmt.Fprintf(out, "    %s: %s\n", target, strings.Join(pt.DependsOn[target], ", "))
		}
	}
	if s := status(*found); s != "" {
		fmt.Fprintf(out, "  status: %s\n", s)
	}
	fmt.Fprintf(out, "  trust: %s\n", trustStatus(*found))
	return nil
}

// remoteEntry is one offered type version plus the registry that would
// serve it.
type remoteEntry struct {
	ref      typeref.TypeRef
	desc     string
	registry string
}

// runTypesRemote lists the types the repo's configured registries offer
// (`smith types --remote`): path registries are walked on disk, index
// registries serve their catalog, and git registries have no catalog by
// design and are noted as not listable. Registries are consulted in sync's
// resolution order (local path sources first); a ref offered by more than
// one registry is shown only for the winner — the registry smith sync
// would install it from. Listing is read-only: nothing is fetched beyond
// the index catalogs, and nothing is installed or trusted.
func runTypesRemote(cmd *cobra.Command, args []string) error {
	out := stdout(cmd)

	var nameFilter string
	if len(args) == 1 {
		arg := args[0]
		if strings.Contains(arg, "@") {
			return fmt.Errorf("--remote cannot show type details: run \"smith sync %s\" first, then \"smith types %s\"", arg, arg)
		}
		if !typeNamePattern.MatchString(arg) {
			return fmt.Errorf("want <language>/<flavor>/<kind>, got %q", arg)
		}
		nameFilter = arg
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith types: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	cfg, err := config.Load(filepath.Join(repoRoot, cacheDirName, repoYMLName))
	if err != nil {
		return err
	}
	bases, err := registryBases(cfg, repoRoot)
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: 30 * time.Second}

	var entries []remoteEntry
	seen := map[string]bool{}
	for _, b := range bases {
		var offered []syncpkg.RegistryEntry
		switch {
		case b.local != "":
			entries0, warnings, err := syncpkg.ListPath(b.local)
			if err != nil {
				return err
			}
			for _, warning := range warnings {
				fmt.Fprintf(out, "warning: %s\n", warning)
			}
			offered = entries0
		case b.index != "":
			idx, err := syncpkg.FetchIndex(context.Background(), client, b.index)
			if err != nil {
				return err
			}
			entries0, err := syncpkg.ListIndex(idx)
			if err != nil {
				return err
			}
			offered = entries0
		default:
			fmt.Fprintln(out, term.For(out).Dim(fmt.Sprintf("note: registry %q is a git source and has no catalog — only index and path registries can be listed", b.name)))
			continue
		}
		for _, e := range offered {
			key := e.Ref.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			entries = append(entries, remoteEntry{ref: e.Ref, desc: e.Description, registry: b.name})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ref.Name != entries[j].ref.Name {
			return entries[i].ref.Name < entries[j].ref.Name
		}
		return entries[i].ref.Version < entries[j].ref.Version
	})

	style := term.For(out)
	width := 0
	for _, e := range entries {
		if n := len(e.ref.String()); n > width {
			width = n
		}
	}
	shown := 0
	for _, e := range entries {
		if nameFilter != "" && e.ref.Name != nameFilter {
			continue
		}
		ref := style.Header(pad(e.ref.String(), width))
		registry := style.Dim("[" + e.registry + "]")
		if e.desc == "" {
			fmt.Fprintf(out, "%s  %s\n", ref, registry)
		} else {
			fmt.Fprintf(out, "%s  %s  %s\n", ref, e.desc, registry)
		}
		shown++
	}
	if nameFilter != "" && shown == 0 {
		return fmt.Errorf("type %q is not offered by any configured registry", nameFilter)
	}
	if shown == 0 {
		fmt.Fprintln(out, "no types offered by the configured registries")
	}
	return nil
}

// refWidth is the display width of the longest ref in an installed-type
// listing, for column alignment.
func refWidth(installed []installedType) int {
	width := 0
	for _, it := range installed {
		if n := len(it.ref.String()); n > width {
			width = n
		}
	}
	return width
}

// pad right-pads s to width spaces (no-op when s is longer).
func pad(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}

func installedNames(installed []installedType) []string {
	seen := map[string]bool{}
	var names []string
	for _, it := range installed {
		if !seen[it.ref.Name] {
			seen[it.ref.Name] = true
			names = append(names, it.ref.Name)
		}
	}
	return names
}

func capabilityStrings(caps []projecttype.Capability) []string {
	out := make([]string, len(caps))
	for i, c := range caps {
		out[i] = string(c)
	}
	return out
}

func sortedStringKeysParams(m map[string]projecttype.Param) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
