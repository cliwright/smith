package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/manifest"
	"github.com/cliwright/smith/internal/projecttype"
)

// Distinctive names so the host environment never satisfies them by chance.
const (
	reqVarOne = "SMITH_E2E_REQ_ONE"
	reqVarTwo = "SMITH_E2E_REQ_TWO"
	reqVarTyp = "SMITH_E2E_REQ_TYPE"
)

// requiredRepo builds a repo whose single project declares required.env.
func requiredRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name: "alpha",
				typ:  "mock/std/lib@1",
				required: []manifest.RequiredEnv{
					{Name: reqVarOne, Description: "used by the bake file for tagging"},
					{Name: reqVarTwo},
				},
			},
		},
		map[string]typeSpec{
			"mock/std/lib@1": {
				targets: map[string][]string{"build": {"echo build"}},
			},
		})
	return repo
}

// A run with missing required vars fails at preflight — before any step —
// with an aggregated error; providing the vars (here via the shell, as CI
// would) lets the same run through.
func TestRunRequiredEnvPreflight(t *testing.T) {
	repo := requiredRepo(t)
	t.Chdir(repo)

	out, err := run(t, "run", "libs", "alpha", "build")
	if err == nil {
		t.Fatalf("run with missing required vars succeeded:\n%s", out)
	}
	for _, want := range []string{
		"missing required environment",
		"libs/alpha (smith.yml) requires $" + reqVarOne + " — used by the bake file for tagging",
		"libs/alpha (smith.yml) requires $" + reqVarTwo,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%v", want, err)
		}
	}

	t.Setenv(reqVarOne, "abc123")
	t.Setenv(reqVarTwo, "s3cret")
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run with required vars set: %v", err)
	}
}

// A project dotenv file satisfies the requirement — the check runs after
// the dotenv load (ADR 0005).
func TestRunRequiredEnvSatisfiedByDotenv(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:     "alpha",
				typ:      "mock/std/lib@1",
				dotenv:   true,
				required: []manifest.RequiredEnv{{Name: reqVarOne}},
			},
		},
		nil)
	writeTestDotenv(t, repo+"/libs/alpha", ".env", reqVarOne+"=from-dotenv\n")
	t.Chdir(repo)

	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run with dotenv-provided required var: %v", err)
	}
}

// writeTestDotenv writes one dotenv file under dir/dotenv/.
func writeTestDotenv(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, "dotenv", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Project help documents the required environment: names with their
// descriptions, before the type blocks.
func TestHelpListsRequiredEnv(t *testing.T) {
	repo := requiredRepo(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	for _, want := range []string{
		"## Required environment",
		"`$" + reqVarOne + "` — used by the bake file for tagging",
		"`$" + reqVarTwo + "`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %q:\n%s", want, out)
		}
	}
}

// Doctor reports live set/missing status per project and is unhealthy on a
// miss, healthy once the vars exist.
func TestDoctorReportsRequiredEnv(t *testing.T) {
	repo := requiredRepo(t)
	t.Chdir(repo)

	out, err := run(t, "doctor")
	if err == nil {
		t.Fatalf("doctor with missing required vars succeeded:\n%s", out)
	}
	for _, want := range []string{
		"environment:",
		"✗ " + reqVarOne,
		"✗ " + reqVarTwo,
		"(libs/alpha)",
		"used by the bake file for tagging",
		"env var(s) missing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output missing %q:\n%s", want, out)
		}
	}

	t.Setenv(reqVarOne, "abc123")
	t.Setenv(reqVarTwo, "s3cret")
	out, err = run(t, "doctor")
	if err != nil {
		t.Fatalf("doctor with required vars set: %v\n%s", err, out)
	}
	if !strings.Contains(out, "✓ "+reqVarOne) {
		t.Errorf("doctor output missing the ✓ row:\n%s", out)
	}
}

// Context annotates missing required vars after its listing (instead of
// erroring — it is the debugging surface for exactly this situation).
func TestContextAnnotatesMissingRequiredEnv(t *testing.T) {
	repo := requiredRepo(t)
	t.Chdir(repo)

	out, err := run(t, "context", "libs", "alpha")
	if err != nil {
		t.Fatalf("context: %v\n%s", err, out)
	}
	for _, want := range []string{
		"# missing required environment:",
		"$" + reqVarOne + " (required by smith.yml) — used by the bake file for tagging",
		"$" + reqVarTwo,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("context output missing %q:\n%s", want, out)
		}
	}

	t.Setenv(reqVarOne, "abc123")
	t.Setenv(reqVarTwo, "s3cret")
	out, err = run(t, "context", "libs", "alpha")
	if err != nil {
		t.Fatalf("context with vars set: %v\n%s", err, out)
	}
	if strings.Contains(out, "missing required") {
		t.Errorf("context still annotates missing vars after they were set:\n%s", out)
	}
}

// typeRequiredRepo builds a repo whose project's TYPE declares required.env
// (the manifest declares nothing).
func typeRequiredRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
		},
		map[string]typeSpec{
			"mock/std/lib@1": {
				targets:  map[string][]string{"build": {"echo build"}},
				required: []projecttype.RequiredEnv{{Name: reqVarTyp, Description: "always read by the type's steps"}},
			},
		})
	return repo
}

// A type-declared required variable gates the run at preflight exactly like
// a manifest one, with the error naming the type as the source.
func TestRunRequiredEnvFromTypePreflight(t *testing.T) {
	repo := typeRequiredRepo(t)
	t.Chdir(repo)

	_, err := run(t, "run", "libs", "alpha", "build")
	if err == nil {
		t.Fatal("run with a missing type-required var succeeded")
	}
	want := "libs/alpha (type mock/std/lib@1) requires $" + reqVarTyp + " — always read by the type's steps"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error missing %q:\n%v", want, err)
	}

	t.Setenv(reqVarTyp, "abc123")
	if _, err := run(t, "run", "libs", "alpha", "build"); err != nil {
		t.Fatalf("run with the type-required var set: %v", err)
	}
}

// Help documents type-declared required variables in the same Required
// environment section, annotated with the declaring type.
func TestHelpListsRequiredEnvFromType(t *testing.T) {
	repo := typeRequiredRepo(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	for _, want := range []string{
		"## Required environment",
		"`$" + reqVarTyp + "` — always read by the type's steps (type mock/std/lib@1)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %q:\n%s", want, out)
		}
	}
}

// Doctor reports type-declared required variables with the declaring type
// as the source.
func TestDoctorReportsRequiredEnvFromType(t *testing.T) {
	repo := typeRequiredRepo(t)
	t.Chdir(repo)

	out, err := run(t, "doctor")
	if err == nil {
		t.Fatalf("doctor with a missing type-required var succeeded:\n%s", out)
	}
	for _, want := range []string{
		"✗ " + reqVarTyp,
		"(libs/alpha, type mock/std/lib@1)",
		"always read by the type's steps",
		"env var(s) missing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output missing %q:\n%s", want, out)
		}
	}
}

// Context annotates a missing type-declared variable with the type as its
// source.
func TestContextAnnotatesMissingRequiredEnvFromType(t *testing.T) {
	repo := typeRequiredRepo(t)
	t.Chdir(repo)

	out, err := run(t, "context", "libs", "alpha")
	if err != nil {
		t.Fatalf("context: %v\n%s", err, out)
	}
	want := "$" + reqVarTyp + " (required by type mock/std/lib@1) — always read by the type's steps"
	if !strings.Contains(out, want) {
		t.Errorf("context output missing %q:\n%s", want, out)
	}
}
