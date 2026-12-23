package targetrun

import (
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/manifest"
)

// requireEnv sets the required.env entries of the plan's alpha project.
func requireEnv(t *testing.T, plan *Plan, entries ...manifest.RequiredEnv) {
	t.Helper()
	proj := plan.projects["libs/alpha"]
	proj.Manifest.Required.Env = entries
	plan.projects["libs/alpha"] = proj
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
