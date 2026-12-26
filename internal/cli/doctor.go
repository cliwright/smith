package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/dotenv"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/targetrun"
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
A type-declared probe (command / version_pattern) runs with the owning
type's environment and working directory, exactly as its targets would —
a probe like "uv run --active zensical --version" needs the type's
VIRTUAL_ENV to find the tool.
A type that cannot be loaded (not installed, hash mismatch) is reported as a
finding — "run smith sync" — and the check continues with the rest; an
untrusted or stale type is a finding too (see "smith trust").
SMITH_AUTO_TRUST=1 is reported when active — it bypasses the trust model.

Required environment variables (manifests' and types' required.env, merged)
are checked against the outside world (shell plus dotenv layers, under the
selected environment) and reported per project — exactly what a run would
reject at preflight.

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
	// project names, "repo", or "repo:<alias>". probes carries how each tool
	// is checked: the probe config plus the owning type's environment and
	// working directory (first explicit declaration wins).
	needers := map[string][]toolNeeder{}
	probes := map[string]toolProbe{}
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
				warnings = append(warnings, fmt.Sprintf("type %s (used by %s) is not trusted — vet it (smith help <ns> <name>), then: smith trust %s", refKey, label, refKey))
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
		params, includeParams, err := targetrun.ResolveParams(rc.repoRoot, p, rt, "")
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot resolve params for %s (%s): %v", label, refsLabel(allManifestRefs(p.Manifest)), err))
			params, includeParams = nil, nil
		}
		gather := func(t *projecttype.ProjectType, scope map[string]string) {
			env, err := probeEnv(rc.repoRoot, p, rt, t, scope)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: %v", label, err))
			}
			for _, tool := range t.Tools {
				addNeeder(needers, tool.Name, label)
				addProbe(probes, tool, env, probeDir(rc.repoRoot, p, t))
			}
		}
		for _, t := range rt.Types {
			gather(t, params)
		}
		for _, ns := range sortedKeys(rt.Includes) {
			gather(rt.Includes[ns].Type, includeParams[ns])
		}
	}

	for _, tool := range rc.cfg.Tools {
		addNeeder(needers, tool, "repo")
	}
	for _, p := range rc.projects {
		collect(p.Ref(), p)
	}
	for _, a := range rc.attachments() {
		collect("repo/"+a.Manifest.Name, a)
	}

	if trust.Bypassed() {
		fmt.Fprintln(out, "SMITH_AUTO_TRUST=1 — trust model bypassed")
	}
	envFindings, envWarnings := doctorEnvFindings(rc, cmd)
	warnings = append(warnings, envWarnings...)
	return reportDoctor(out, term.For(out), needers, probes, warnings, envFindings)
}

// envFinding is doctor's live status for one required environment variable:
// whether the outside world (shell + dotenv layers) provides it for that
// project, and which source (smith.yml or a type) declared it.
type envFinding struct {
	ok      bool
	name    string
	project string
	source  string
	desc    string
}

// doctorEnvFindings checks every project's required.env — manifest and type
// declarations merged — against the outside world: the shell environment
// plus the dotenv layers each level opts into (repo, then project), under
// the resolved environment selector. The satisfaction rule matches the run
// preflight (ADR 0005, ADR 0006), so doctor reports exactly what a run would
// reject. An unloadable dotenv file or an unresolvable selector degrades to
// a warning, matching doctor's never-block posture; a project whose types
// will not load reports its manifest declarations only. Findings sort by
// project, then variable.
func doctorEnvFindings(rc *repoContext, cmd *cobra.Command) (findings []envFinding, warnings []string) {
	requiredByProject := map[string][]targetrun.RequiredEnvVar{}
	needed := false
	for _, p := range rc.projects {
		rt, err := rc.typeFor(p)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot check required environment for %s: %v", p.Ref(), err))
		}
		required := targetrun.RequiredEnv(p, rt)
		if len(required) > 0 {
			needed = true
			requiredByProject[p.Ref()] = required
		}
	}
	if !needed {
		return nil, nil
	}

	env, _, err := rc.resolveEnvOrigin(cmd)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("cannot resolve the environment selector: %v", err))
	}
	absRoot, err := filepath.Abs(rc.repoRoot)
	if err != nil {
		return nil, append(warnings, fmt.Sprintf("resolving repo root: %v", err))
	}

	providedRepo := map[string]bool{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		providedRepo[key] = true
	}
	if rc.cfg.Dotenv {
		layers, err := dotenv.LoadStack(absRoot, env)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("repo dotenv: %v", err))
		} else {
			markLayerKeys(providedRepo, layers)
		}
	}

	for _, p := range rc.projects {
		required := requiredByProject[p.Ref()]
		if len(required) == 0 {
			continue
		}
		provided := providedRepo
		if p.Manifest.Dotenv && p.Dir != "." {
			project := maps.Clone(providedRepo)
			layers, err := dotenv.LoadStack(filepath.Join(absRoot, filepath.FromSlash(p.Dir)), env)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s dotenv: %v", p.Ref(), err))
			} else {
				markLayerKeys(project, layers)
			}
			provided = project
		}
		for _, e := range required {
			findings = append(findings, envFinding{ok: provided[e.Name], name: e.Name, project: p.Ref(), source: e.Source, desc: e.Description})
		}
	}
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].project != findings[j].project {
			return findings[i].project < findings[j].project
		}
		return findings[i].name < findings[j].name
	})
	return findings, warnings
}

// markLayerKeys records every key a dotenv stack sets.
func markLayerKeys(provided map[string]bool, layers []dotenv.Layer) {
	for _, layer := range layers {
		for key := range layer.Vars {
			provided[key] = true
		}
	}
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

// toolProbe is how doctor checks one tool: the version-probe spec plus the
// owning type's rendered environment and working directory, so a probe like
// "uv run --active zensical --version" executes the way the type's targets
// would (its VIRTUAL_ENV, from the directory its steps run in).
type toolProbe struct {
	spec projecttype.Tool
	env  []string // rendered KEY=value entries of the owning type's environment
	dir  string   // the owning type's working directory
}

// addProbe records a tool's probe; the first declaration of a tool wins
// (registries and projects resolve in priority order), except that a bare
// declaration (no probe config, no environment) never shadows an explicit
// one.
func addProbe(probes map[string]toolProbe, tool projecttype.Tool, env []string, dir string) {
	existing, seen := probes[tool.Name]
	existingBare := existing.spec.Command == "" && existing.spec.Pattern == "" && len(existing.env) == 0
	newBare := tool.Command == "" && tool.Pattern == "" && len(env) == 0
	if !seen || (existingBare && !newBare) {
		probes[tool.Name] = toolProbe{spec: tool, env: env, dir: dir}
	}
}

// probeEnv renders a type's environment the way a target run would — over
// the merged params of the type's scope plus the reserved computed vars —
// so tool probes execute in the same context as the type's steps. A nil
// result means the type declares no environment.
func probeEnv(repoRoot string, p discovery.Project, rt *targetrun.Resolved, t *projecttype.ProjectType, params map[string]string) ([]string, error) {
	if len(t.Environment) == 0 {
		return nil, nil
	}
	typeDir := rt.Dirs[fmt.Sprintf("%s@%d", t.Name, t.Version)]
	context := make(map[string]string, len(params)+len(targetrun.ReservedTemplateVars))
	for key, value := range params {
		context[key] = value
	}
	for key, value := range targetrun.ComputedVars(repoRoot, p, typeDir, "") {
		context[key] = value
	}
	keys := make([]string, 0, len(t.Environment))
	for key := range t.Environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		rendered, err := projecttype.RenderTemplate(t.Environment[key], context)
		if err != nil {
			return nil, fmt.Errorf("type %s@%d: rendering environment %q: %w", t.Name, t.Version, key, err)
		}
		env = append(env, key+"="+rendered)
	}
	return env, nil
}

// probeDir is the directory a type's targets run in: the repo root for
// working_dir: repo, the project directory otherwise.
func probeDir(repoRoot string, p discovery.Project, t *projecttype.ProjectType) string {
	if t.WorkingDir == projecttype.WorkingDirRepo {
		return repoRoot
	}
	return filepath.Join(repoRoot, filepath.FromSlash(p.Dir))
}

// reportDoctor probes every required tool and prints the findings as an
// aligned table: ✓ rows with the parsed version, ✗ rows for missing tools,
// each annotated with its (capped) consumer list. Then an "environment:"
// section for required env vars (✓/✗ per project, with the declaring source
// and the var's description), a "warnings:" section for unloadable types and
// trust findings, and a summary line. Returns errUnhealthy when anything is
// missing or any warning was collected.
func reportDoctor(out io.Writer, style term.Style, needers map[string][]toolNeeder, probes map[string]toolProbe, warnings []string, envFindings []envFinding) error {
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
		probe, declared := probes[tool]
		if !declared {
			probe = toolProbe{spec: projecttype.Tool{Name: tool}}
		}
		spec := probe.spec
		exe := probeExecutable(spec)
		if _, err := exec.LookPath(exe); err != nil {
			r.version = "missing"
			missing++
		} else {
			version, ran := probeVersion(spec, probe.env, probe.dir)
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

	envMissing := 0
	if len(envFindings) > 0 {
		fmt.Fprintf(out, "\n%s\n", style.Bold("environment:"))
		envWidth := 0
		for _, f := range envFindings {
			if len(f.name) > envWidth {
				envWidth = len(f.name)
			}
		}
		for _, f := range envFindings {
			marker := style.Green("✓")
			if !f.ok {
				marker = style.BoldRed("✗")
				envMissing++
			}
			line := fmt.Sprintf("  %s %-*s  %s", marker, envWidth, f.name, style.Dim("("+f.project+", "+f.source+")"))
			if f.desc != "" {
				line += " " + style.Dim("— "+f.desc)
			}
			fmt.Fprintln(out, line)
		}
	}

	if len(warnings) > 0 {
		fmt.Fprintf(out, "\n%s\n", style.Bold("warnings:"))
		for _, warning := range warnings {
			fmt.Fprintf(out, "  - %s\n", warning)
		}
	}

	summary := fmt.Sprintf("doctor: %d ok, %d missing", len(rows)-missing, missing)
	if envMissing > 0 {
		summary += fmt.Sprintf(", %d env var(s) missing", envMissing)
	}
	if len(warnings) > 0 {
		summary += fmt.Sprintf(", %d warning(s)", len(warnings))
	}
	fmt.Fprintf(out, "\n%s\n", style.Dim(summary))

	if missing > 0 || envMissing > 0 || len(warnings) > 0 {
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
// "<name> --version"), whitespace-split, run without a shell, with the
// owning type's rendered environment applied over os.Environ and the type's
// working directory as cwd; the type's version_pattern (when set) extracts
// the first capture group — or the whole match when the pattern has none —
// from the output; without a pattern the first non-empty line is reported.
// A probe that errors, times out, or matches nothing reports "version
// unknown" (with ran=false when the command itself failed).
func probeVersion(tool projecttype.Tool, env []string, dir string) (string, bool) {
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
	cmd := exec.CommandContext(ctx, fields[0], fields[1:]...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	output, err := cmd.CombinedOutput()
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
