package targetrun

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
	"github.com/cliwright/smith/internal/typeref"
)

// includeType builds the fixture include type: build/release targets
// (release depends on build), one param, one environment entry.
func includeType() *projecttype.ProjectType {
	return &projecttype.ProjectType{
		Name:    "mock/git-cliff/repo",
		Version: 1,
		Targets: map[string]projecttype.Target{
			"build":   {Steps: []string{"echo cliff-{{.version}}"}},
			"release": {Steps: []string{"echo release"}},
		},
		DependsOn:   map[string][]string{"release": {"build"}},
		Params:      map[string]projecttype.Param{"version": {Default: "0.1.0"}},
		Environment: map[string]string{"CLIFF_ONLY": "cliff", "SHARED": "from-include"},
	}
}

// resolvedWithInclude wraps a main type and an include the way cli.typeFor
// builds them: composition indexes for the main type, a prefixed copy plus
// ByTarget entries for the include, canonical dirs for both.
func resolvedWithInclude(typesRoot string, main *projecttype.ProjectType, ns string, inc *projecttype.ProjectType) *Resolved {
	rt := resolvedOf(typesRoot, main)
	prefixed := projecttype.Prefixed(inc, ns)
	for target := range prefixed.Targets {
		rt.ByTarget[target] = prefixed
	}
	rt.Includes = map[string]*Include{ns: {Type: prefixed}}
	rt.Dirs[ref(prefixed)] = filepath.Join(typesRoot, ingot.RefName(inc.Name, inc.Version))
	return rt
}

// mkIncludeProject builds a project whose manifest carries one include
// entry with the given overrides.
func mkIncludeProject(dir, name, typ, ns, includeRef string, params, env map[string]string) discovery.Project {
	ref, err := typeref.Parse(includeRef)
	if err != nil {
		panic(err)
	}
	return discovery.Project{
		Dir:       dir,
		Namespace: nsOf(dir),
		Manifest: &manifest.Manifest{
			Name:     name,
			Types:    mustRefs(typ),
			Includes: map[string]manifest.Include{ns: {Type: ref, Params: params, Environment: env}},
		},
	}
}

func includeFixture(t *testing.T) (discovery.Project, *Resolved) {
	t.Helper()
	main := mkType(map[string][]string{"build": {"echo main-{{.version}}"}}, nil, projecttype.WorkingDirProject)
	main.Params = map[string]projecttype.Param{"version": {Default: "0.0.0"}}
	main.Environment = map[string]string{"MAIN_ONLY": "main", "SHARED": "from-main"}
	p := mkIncludeProject("libs/alpha", "alpha", "mock/std/lib@1", "changelog", "mock/git-cliff/repo@1",
		map[string]string{"version": "1.2.3"}, map[string]string{"CLIFF_TAG": "v{{.version}}"})
	rt := resolvedWithInclude(t.TempDir(), main, "changelog", includeType())
	return p, rt
}

func buildIncludePlan(t *testing.T, p discovery.Project, rt *Resolved, target string) *Plan {
	t.Helper()
	typeFor := func(discovery.Project) (*Resolved, error) { return rt, nil }
	plan, err := Build([]discovery.Project{p}, typeFor, []Node{{Project: "libs/alpha", Target: target}}, t.TempDir(), "")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return plan
}

// A namespaced target renders against the include's own param scope and
// runs with its own environment layers; the main type's environment stays
// out.
func TestIncludeNamespacedExecution(t *testing.T) {
	p, rt := includeFixture(t)
	plan := buildIncludePlan(t, p, rt, "changelog.build")

	f := &fakeRunner{}
	var out bytes.Buffer
	if _, err := plan.Execute(context.Background(), f, t.TempDir(), &out); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !slices.Equal(plan.Order(), []Node{{Project: "libs/alpha", Target: "changelog.build"}}) {
		t.Errorf("order = %v", plan.Order())
	}
	if f.runs[0].step != "echo cliff-1.2.3" {
		t.Errorf("step = %q, want the include scope's override 1.2.3", f.runs[0].step)
	}
	env := envOf(f.runs[0].env)
	if env["SHARED"] != "from-include" {
		t.Errorf("SHARED = %q, want from-include", env["SHARED"])
	}
	if _, ok := env["MAIN_ONLY"]; ok {
		t.Errorf("MAIN_ONLY leaked into the include's step environment")
	}
	if env["CLIFF_TAG"] != "v1.2.3" {
		t.Errorf("CLIFF_TAG = %q, want v1.2.3 (entry env renders in the include scope)", env["CLIFF_TAG"])
	}
}

// The included type's internal depends_on prefixes along: release pulls
// changelog.build first.
func TestIncludeInternalDependsOnClosure(t *testing.T) {
	p, rt := includeFixture(t)
	plan := buildIncludePlan(t, p, rt, "changelog.release")

	want := []Node{
		{Project: "libs/alpha", Target: "changelog.build"},
		{Project: "libs/alpha", Target: "changelog.release"},
	}
	if !slices.Equal(plan.Order(), want) {
		t.Errorf("order = %v, want %v", plan.Order(), want)
	}
}

// The main scope is untouched by the include: main params, main
// environment, no include keys.
func TestIncludeMainScopeIsolated(t *testing.T) {
	p, rt := includeFixture(t)
	p.Manifest.Params = map[string]string{"version": "9.9.9"}
	plan := buildIncludePlan(t, p, rt, "build")

	f := &fakeRunner{}
	var out bytes.Buffer
	if _, err := plan.Execute(context.Background(), f, t.TempDir(), &out); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if f.runs[0].step != "echo main-9.9.9" {
		t.Errorf("step = %q, want the main scope's override 9.9.9", f.runs[0].step)
	}
	env := envOf(f.runs[0].env)
	if env["SHARED"] != "from-main" {
		t.Errorf("SHARED = %q, want from-main", env["SHARED"])
	}
	if _, ok := env["CLIFF_ONLY"]; ok {
		t.Errorf("CLIFF_ONLY leaked into the main step environment")
	}
}

// ResolveParams scopes include overrides per namespace: the include's
// defaults and overrides live in its own map, and an undeclared override
// names the namespace.
func TestResolveParamsIncludeScopes(t *testing.T) {
	p, rt := includeFixture(t)
	main, includes, err := ResolveParams(t.TempDir(), p, rt, "")
	if err != nil {
		t.Fatalf("ResolveParams: %v", err)
	}
	if main["version"] != "0.0.0" {
		t.Errorf("main version = %q, want the main type's default 0.0.0", main["version"])
	}
	if includes["changelog"]["version"] != "1.2.3" {
		t.Errorf("include version = %q, want the entry override 1.2.3", includes["changelog"]["version"])
	}

	p.Manifest.Includes["changelog"] = manifest.Include{
		Type:   p.Manifest.Includes["changelog"].Type,
		Params: map[string]string{"undeclared": "x"},
	}
	_, _, err = ResolveParams(t.TempDir(), p, rt, "")
	if err == nil || !strings.Contains(err.Error(), `include "changelog"`) || !strings.Contains(err.Error(), `"undeclared"`) {
		t.Fatalf("want undeclared-override error naming the namespace, got: %v", err)
	}
}

// envOf flattens KEY=VALUE entries (later wins, as the OS applies them).
func envOf(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		out[key] = value
	}
	return out
}
