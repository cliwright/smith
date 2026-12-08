package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/term"
	"github.com/cliwright/smith/internal/trust"
	"github.com/cliwright/smith/internal/typeref"
)

// errUnhealthy makes the doctor command exit non-zero without cobra printing
// an "Error:" line: the findings themselves are the output, on stdout.
var errUnhealthy = errors.New("doctor found problems")

// versionProbeTimeout bounds a tool's version probe.
const versionProbeTimeout = 10 * time.Second

// doctorConsumerCap caps the "needed by" list per tool; longer lists render
// as the first few names plus "+N more".
const doctorConsumerCap = 3

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "BYOT toolchain check: report required tools found/missing on PATH",
		Long: `Check every tool this repository needs against PATH (BYOT — smith
never installs anything).

The required set is the union of the repo's tools list, every discovered
project's type tools, and every repo_targets attachment's type tools. Each
tool is resolved with exec.LookPath and probed with "<tool> --version"; a
probe that fails, times out, or returns nothing reports "version unknown".
A type that cannot be loaded (not installed, hash mismatch) is reported as a
finding — "run smith sync" — and the check continues with the rest; an
untrusted or stale type is a finding too (see "smith trust").
SMITH_AUTO_TRUST=1 is reported when active — it bypasses the trust model.

Exits non-zero when anything is missing or any finding was reported.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		// SilenceErrors keeps cobra from printing an "Error:" line for
		// errUnhealthy — the findings themselves are the output, on stdout.
		// Operational failures (the repo won't even load) must not vanish
		// with it, so RunE prints those itself.
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := runDoctor(cmd)
			if err != nil && !errors.Is(err, errUnhealthy) {
				fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
			}
			return err
		},
	}
}

func runDoctor(cmd *cobra.Command) error {
	rc, err := loadRepoContext()
	if err != nil {
		return err
	}
	out := stdout(cmd)

	// needers aggregates, per tool, the sorted deduped list of consumers:
	// project names, "repo", or "repo:<alias>". probes carries the version
	// probe config of each tool (first explicit declaration wins — a type's
	// {"name", "command", "version_pattern"} tool form).
	needers := map[string][]toolNeeder{}
	probes := map[string]projecttype.Tool{}
	var warnings []string
	// Trust findings follow the unloadable-type pattern: they never block
	// the check, they are reported (once per ref, however many consumers
	// share it) and make the run unhealthy.
	trustWarned := map[string]bool{}
	trustNotes := func(rtRefs []string, label string) {
		if trust.Bypassed() {
			return
		}
		lk, err := rc.lock()
		if err != nil {
			return // collect's typeFor already reported the unloadable types
		}
		for _, refKey := range rtRefs {
			if trustWarned[refKey] {
				continue
			}
			ref, err := typeref.Parse(refKey)
			if err != nil {
				return
			}
			status, _, err := trust.Check(rc.repoRoot, ref, lk.Types[refKey].Hash)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("cannot check trust for %s (%s): %v", refKey, label, err))
				trustWarned[refKey] = true
				continue
			}
			switch status {
			case trust.Untrusted:
				warnings = append(warnings, fmt.Sprintf("type %s (used by %s) is not trusted — vet it (smith <ns> <name> help), then: smith trust %s", refKey, label, refKey))
				trustWarned[refKey] = true
			case trust.Stale:
				warnings = append(warnings, fmt.Sprintf("type %s (used by %s) is stale — content changed since it was trusted; re-vet and re-trust: smith trust %s", refKey, label, refKey))
				trustWarned[refKey] = true
			}
		}
	}

	collect := func(label string, p discovery.Project) {
		rt, err := rc.typeFor(p)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot check tools for %s (%s): run smith sync", label, refsLabel(allManifestRefs(p.Manifest))))
			return
		}
		trustNotes(sortedKeys(rt.Dirs), label)
		for _, t := range rt.Types {
			for _, tool := range t.Tools {
				addNeeder(needers, tool.Name, label)
				addProbe(probes, tool)
			}
		}
		for _, ns := range sortedKeys(rt.Includes) {
			for _, tool := range rt.Includes[ns].Type.Tools {
				addNeeder(needers, tool.Name, label)
				addProbe(probes, tool)
			}
		}
	}

	for _, tool := range rc.cfg.Tools {
		addNeeder(needers, tool, "repo")
	}
	for _, p := range rc.projects {
		collect(p.Manifest.Name, p)
	}
	for _, a := range rc.attachments() {
		collect("repo:"+a.Manifest.Name, a)
	}

	if trust.Bypassed() {
		fmt.Fprintln(out, "SMITH_AUTO_TRUST=1 — trust model bypassed")
	}
	return reportDoctor(out, term.For(out), needers, probes, warnings)
}

// refsLabel names manifest type refs for messages: "type a@1" for one ref,
// "types a@1, b@2" for several.
func refsLabel(refs manifest.TypeRefs) string {
	if len(refs) == 1 {
		return "type " + refs.String()
	}
	return "types " + refs.String()
}

// allManifestRefs returns every type ref a manifest names — main types plus
// includes, sorted with main types first — for messages that must name the
// full set (an unloadable include is otherwise invisible).
func allManifestRefs(m *manifest.Manifest) manifest.TypeRefs {
	refs := make(manifest.TypeRefs, 0, len(m.Types)+len(m.Includes))
	refs = append(refs, m.Types...)
	namespaces := make([]string, 0, len(m.Includes))
	for ns := range m.Includes {
		namespaces = append(namespaces, ns)
	}
	sort.Strings(namespaces)
	for _, ns := range namespaces {
		refs = append(refs, m.Includes[ns].Type)
	}
	return refs
}

// toolNeeder is one consumer of a tool: a project name, "repo", or
// "repo:<alias>".
type toolNeeder = string

func addNeeder(needers map[string][]toolNeeder, tool, needer string) {
	for _, existing := range needers[tool] {
		if existing == needer {
			return
		}
	}
	needers[tool] = append(needers[tool], needer)
}

// addProbe records a tool's version-probe config; the first declaration of
// a tool wins (registries and projects resolve in priority order), except
// that a bare name (no probe config) never shadows an explicit probe.
func addProbe(probes map[string]projecttype.Tool, tool projecttype.Tool) {
	existing, seen := probes[tool.Name]
	existingBare := existing.Command == "" && existing.Pattern == ""
	newBare := tool.Command == "" && tool.Pattern == ""
	if !seen || (existingBare && !newBare) {
		probes[tool.Name] = tool
	}
}

// reportDoctor probes every required tool and prints the findings as an
// aligned table: ✓ rows with the parsed version, ✗ rows for missing tools,
// each annotated with its (capped) consumer list. Then a "warnings:"
// section for unloadable types and trust findings, and a summary line.
// Returns errUnhealthy when anything is missing or any warning was
// collected.
func reportDoctor(out io.Writer, style term.Style, needers map[string][]toolNeeder, probes map[string]projecttype.Tool, warnings []string) error {
	tools := make([]string, 0, len(needers))
	for tool := range needers {
		tools = append(tools, tool)
	}
	sort.Strings(tools)

	type row struct {
		found     bool
		name      string
		version   string
		consumers []string
	}
	rows := make([]row, 0, len(tools))
	missing := 0
	nameWidth, versionWidth := 0, 0
	for _, tool := range tools {
		consumers := sortedCopy(needers[tool])
		r := row{name: tool, consumers: consumers}
		// Repo-level tools (repo.yml tools:) may carry no probe config —
		// the default "<name> --version" probe applies.
		spec, declared := probes[tool]
		if !declared {
			spec = projecttype.Tool{Name: tool}
		}
		exe := probeExecutable(spec)
		if _, err := exec.LookPath(exe); err != nil {
			r.version = "missing"
			missing++
		} else {
			version, ran := probeVersion(spec)
			// When the probe runs via another executable (e.g. `uv run
			// zensical --version`), the probe IS the existence check: a
			// failed probe means the tool is missing.
			if exe != spec.Name && !ran {
				r.version = "missing"
				missing++
			} else {
				r.found = true
				r.version = version
			}
		}
		rows = append(rows, r)
		if len(tool) > nameWidth {
			nameWidth = len(tool)
		}
		if len(r.version) > versionWidth {
			versionWidth = len(r.version)
		}
	}

	fmt.Fprintf(out, "%s\n", style.Bold("toolchain:"))
	for _, r := range rows {
		marker := style.Green("✓")
		version := r.version
		if !r.found {
			marker = style.BoldRed("✗")
			version = style.BoldRed(version)
		} else if r.version == "version unknown" {
			version = style.Dim(version)
		}
		fmt.Fprintf(out, "  %s %-*s  %-*s  %s\n", marker, nameWidth, r.name, versionWidth, version,
			style.Dim("("+formatConsumers(r.consumers)+")"))
	}

	if len(warnings) > 0 {
		fmt.Fprintf(out, "\n%s\n", style.Bold("warnings:"))
		for _, warning := range warnings {
			fmt.Fprintf(out, "  - %s\n", warning)
		}
	}

	summary := fmt.Sprintf("doctor: %d ok, %d missing", len(rows)-missing, missing)
	if len(warnings) > 0 {
		summary += fmt.Sprintf(", %d warning(s)", len(warnings))
	}
	fmt.Fprintf(out, "\n%s\n", style.Dim(summary))

	if missing > 0 || len(warnings) > 0 {
		return errUnhealthy
	}
	return nil
}

// formatConsumers renders the consumer list capped at doctorConsumerCap
// names, with a "+N more" tail beyond that.
func formatConsumers(consumers []string) string {
	if len(consumers) <= doctorConsumerCap {
		return strings.Join(consumers, ", ")
	}
	return fmt.Sprintf("%s, +%d more", strings.Join(consumers[:doctorConsumerCap], ", "), len(consumers)-doctorConsumerCap)
}

// probeVersion runs the tool's version probe and returns the version string
// plus whether the probe ran at all (exit 0): the type's command (default
// "<name> --version"), whitespace-split, run without a shell; the type's
// version_pattern (when set) extracts the first capture group — or the
// whole match when the pattern has none — from the output; without a
// pattern the first non-empty line is reported. A probe that errors, times
// out, or matches nothing reports "version unknown" (with ran=false when
// the command itself failed).
func probeVersion(tool projecttype.Tool) (string, bool) {
	command := tool.Command
	if command == "" {
		command = tool.Name + " --version"
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return "version unknown", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, fields[0], fields[1:]...).CombinedOutput()
	if err != nil {
		return "version unknown", false
	}
	if tool.Pattern != "" {
		re, err := regexp.Compile(tool.Pattern)
		if err != nil {
			return "version unknown", true
		}
		match := re.FindSubmatch(output)
		if match == nil {
			return "version unknown", true
		}
		if len(match) > 1 {
			return string(match[1]), true
		}
		return string(match[0]), true
	}
	for line := range strings.Lines(string(output)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed, true
		}
	}
	return "version unknown", true
}

// probeExecutable is the binary a tool's probe needs on PATH: the command's
// first field when the tool declares an explicit command, else the tool
// name. When it differs from the tool name (e.g. `uv run zensical
// --version`), the probe itself is the existence check.
func probeExecutable(tool projecttype.Tool) string {
	if tool.Command != "" {
		if fields := strings.Fields(tool.Command); len(fields) > 0 {
			return fields[0]
		}
	}
	return tool.Name
}

func sortedCopy(xs []string) []string {
	out := make([]string, len(xs))
	copy(out, xs)
	sort.Strings(out)
	return out
}
