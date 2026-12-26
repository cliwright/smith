package targetrun

import (
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
)

// requireEnv sets the required.env entries of the plan's alpha project.
func requireEnv(t *testing.T, plan *Plan, entries ...manifest.RequiredEnv) {
	t.Helper()
	proj := plan.projects["libs/alpha"]
	proj.Manifest.Required.Env = entries
	plan.projects["libs/alpha"] = proj
}

// requireEnvOfType sets the required.env entries of the alpha project's
// (single) resolved type.
func requireEnvOfType(t *testing.T, plan *Plan, entries ...projecttype.RequiredEnv) {
	t.Helper()
	rt := plan.resolved["libs/alpha"]
	if len(rt.Types) != 1 {
		t.Fatalf("resolved types = %d, want 1", len(rt.Types))
	}
	rt.Types[0].Required = &projecttype.Required{Env: entries}
}

// RequiredEnv merges manifest and type declarations into one deduplicated
// list: the manifest leads (its wording wins on a shared variable), main
// types follow in declaration order, then includes by namespace.
func TestRequiredEnvMerge(t *testing.T) {
	proj := discovery.Project{
		Dir:       "libs/alpha",
		Namespace: "libs",
		Manifest: &manifest.Manifest{
			Version: 1,
			Name:    "alpha",
			Required: manifest.Required{Env: []manifest.RequiredEnv{
				{Name: "SHARED", Description: "the project's words"},
				{Name: "MANIFEST_ONLY"},
			}},
		},
	}
	mainType := &projecttype.ProjectType{
		Name: "mock/std/lib", Version: 1,
		Required: &projecttype.Required{Env: []projecttype.RequiredEnv{
			{Name: "SHARED", Description: "the type's words"},
			{Name: "TYPE_ONLY", Description: "always read by the type"},
		}},
	}
	otherType := &projecttype.ProjectType{
		Name: "mock/std/extra", Version: 2,
		Required: &projecttype.Required{Env: []projecttype.RequiredEnv{
			{Name: "TYPE_ONLY"}, // two types needing one var is no conflict
			{Name: "EXTRA_ONLY"},
		}},
	}
	include := projecttype.Prefixed(&projecttype.ProjectType{
		Name: "mock/std/inc", Version: 1,
		Required: &projecttype.Required{Env: []projecttype.RequiredEnv{
			{Name: "INCLUDE_ONLY"},
		}},
	}, "inc")

	rt := &Resolved{
		Types:    []*projecttype.ProjectType{mainType, otherType},
		Includes: map[string]*Include{"inc": {Type: include}},
	}
	got := RequiredEnv(proj, rt)
	want := []RequiredEnvVar{
		{Name: "SHARED", Description: "the project's words", Source: "smith.yml"},
		{Name: "MANIFEST_ONLY", Source: "smith.yml"},
		{Name: "TYPE_ONLY", Description: "always read by the type", Source: "type mock/std/lib@1"},
		{Name: "EXTRA_ONLY", Source: "type mock/std/extra@2"},
		{Name: "INCLUDE_ONLY", Source: "type mock/std/inc@1"},
	}
	if len(got) != len(want) {
		t.Fatalf("RequiredEnv = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// A nil Resolved (degraded caller) still yields the manifest's entries.
	if got := RequiredEnv(proj, nil); len(got) != 2 {
		t.Errorf("RequiredEnv(nil resolved) = %+v, want the 2 manifest entries", got)
	}
}

// A type-declared required variable missing from the outside world fails
// preflight, naming the declaring type as the source.
func TestPrepareDotenvRequiredEnvFromTypeMissing(t *testing.T) {
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, nil)
	requireEnvOfType(t, plan,
		projecttype.RequiredEnv{Name: "BAKE_GIT_SHA", Description: "image tagging"})
	err := plan.PrepareDotenv(repo)
	if err == nil {
		t.Fatal("PrepareDotenv with a missing type-required var: no error")
	}
	want := "libs/alpha (type mock/std/lib@1) requires $BAKE_GIT_SHA — image tagging"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error missing %q:\n%v", want, err)
	}
}

// A type-declared required variable provided by the shell or a dotenv file
// passes preflight — the satisfaction rule is identical to the manifest's.
func TestPrepareDotenvRequiredEnvFromTypeProvided(t *testing.T) {
	t.Setenv("BAKE_GIT_SHA", "abc123")
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, nil)
	requireEnvOfType(t, plan, projecttype.RequiredEnv{Name: "BAKE_GIT_SHA"})
	if err := plan.PrepareDotenv(repo); err != nil {
		t.Fatalf("PrepareDotenv: %v", err)
	}
}

// A variable both the type and the manifest require reports once, with the
// manifest's wording and source.
func TestPrepareDotenvRequiredEnvSharedDedupes(t *testing.T) {
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, nil)
	requireEnvOfType(t, plan, projecttype.RequiredEnv{Name: "BAKE_GIT_SHA", Description: "the type's words"})
	requireEnv(t, plan, manifest.RequiredEnv{Name: "BAKE_GIT_SHA", Description: "the project's words"})
	err := plan.PrepareDotenv(repo)
	if err == nil {
		t.Fatal("PrepareDotenv with a missing shared var: no error")
	}
	if strings.Count(err.Error(), "$BAKE_GIT_SHA") != 1 {
		t.Errorf("shared variable reported more than once:\n%v", err)
	}
	want := "libs/alpha (smith.yml) requires $BAKE_GIT_SHA — the project's words"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error missing %q:\n%v", want, err)
	}
}

// A required variable satisfied by the shell environment passes preflight.
func TestPrepareDotenvRequiredEnvFromShell(t *testing.T) {
	t.Setenv("BAKE_GIT_SHA", "abc123")
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, nil)
	requireEnv(t, plan, manifest.RequiredEnv{Name: "BAKE_GIT_SHA", Description: "image tagging"})
	if err := plan.PrepareDotenv(repo); err != nil {
		t.Fatalf("PrepareDotenv: %v", err)
	}
}

// A required variable satisfied by a dotenv file (repo or project level)
// passes preflight — the check runs after the dotenv load on purpose.
func TestPrepareDotenvRequiredEnvFromDotenv(t *testing.T) {
	repo := t.TempDir()
	writeDotenvFile(t, repo, ".env", "REPO_PROVIDED=1\n")
	projDir := repo + "/libs/alpha"
	writeDotenvFile(t, projDir, ".env", "PROJ_PROVIDED=1\n")

	plan := buildDotenvPlan(t, repo, true, nil, nil)
	plan.RepoDotenv = true
	requireEnv(t, plan,
		manifest.RequiredEnv{Name: "REPO_PROVIDED"},
		manifest.RequiredEnv{Name: "PROJ_PROVIDED"})
	if err := plan.PrepareDotenv(repo); err != nil {
		t.Fatalf("PrepareDotenv: %v", err)
	}
}

// A missing required variable fails the whole plan before anything runs,
// naming project, variable, and description.
func TestPrepareDotenvRequiredEnvMissing(t *testing.T) {
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, nil)
	requireEnv(t, plan,
		manifest.RequiredEnv{Name: "BAKE_GIT_SHA", Description: "used by the bake file for tagging"},
		manifest.RequiredEnv{Name: "AIRFLOW_FERNET_KEY"})
	err := plan.PrepareDotenv(repo)
	if err == nil {
		t.Fatal("PrepareDotenv with missing required vars: no error")
	}
	for _, want := range []string{
		"missing required environment",
		"libs/alpha (smith.yml) requires $BAKE_GIT_SHA — used by the bake file for tagging",
		"libs/alpha (smith.yml) requires $AIRFLOW_FERNET_KEY",
		"dotenv file or your shell/CI",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%v", want, err)
		}
	}
}

// Smith's own config layers never satisfy a requirement: a manifest
// environment entry providing the variable still fails preflight — anything
// config can set, config should just set.
func TestPrepareDotenvRequiredEnvNotSatisfiedByManifestEnv(t *testing.T) {
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, map[string]string{"BAKE_GIT_SHA": "from-config"})
	requireEnv(t, plan, manifest.RequiredEnv{Name: "BAKE_GIT_SHA"})
	err := plan.PrepareDotenv(repo)
	if err == nil || !strings.Contains(err.Error(), "$BAKE_GIT_SHA") {
		t.Fatalf("error = %v, want the missing-required error (manifest environment must not satisfy)", err)
	}
}

// A set-but-empty variable counts as provided.
func TestPrepareDotenvRequiredEnvEmptyCounts(t *testing.T) {
	t.Setenv("EMPTY_OK", "")
	repo := t.TempDir()

	plan := buildDotenvPlan(t, repo, false, nil, nil)
	requireEnv(t, plan, manifest.RequiredEnv{Name: "EMPTY_OK"})
	if err := plan.PrepareDotenv(repo); err != nil {
		t.Fatalf("PrepareDotenv: %v", err)
	}
}
