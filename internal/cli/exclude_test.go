package cli

import (
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/manifest"
)

// excludeRepo builds one project whose type declares build, test, and
// publish, with the manifest excluding publish.
func excludeRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", exclude: []string{"publish"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targets: map[string][]string{
			"build":   {"echo build"},
			"test":    {"echo test"},
			"publish": {"echo publish"},
		}},
	})
	return repo
}

// TestExcludeRemovesTarget: an excluded target does not exist anywhere
// targets are named — not in the project's target list, not in the
// workspace index, not to run.
func TestExcludeRemovesTarget(t *testing.T) {
	repo := excludeRepo(t)
	t.Chdir(repo)

	out, err := run(t, "list", "libs", "alpha")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.Contains(out, "publish") {
		t.Errorf("target list contains the excluded target:\n%s", out)
	}
	for _, want := range []string{"build", "test"} {
		if !strings.Contains(out, want) {
			t.Errorf("target list missing %q:\n%s", want, out)
		}
	}

	out, err = run(t, "list", "--all")
	if err != nil {
		t.Fatalf("list --all: %v", err)
	}
	if strings.Contains(out, "libs/alpha:publish") {
		t.Errorf("workspace index contains the excluded target:\n%s", out)
	}

	fake := &fakeExec{}
	useFakeExec(t, fake)
	_, err = run(t, "run", "libs", "alpha", "publish")
	if err == nil || !strings.Contains(err.Error(), `has no target "publish"`) {
		t.Fatalf("run publish: error = %v, want the no-such-target error", err)
	}
	if len(fake.runs) != 0 {
		t.Errorf("%d steps ran for an excluded target, want 0", len(fake.runs))
	}

	// The kept targets still run.
	if _, err := run(t, "run", "libs", "alpha", "test"); err != nil {
		t.Fatalf("run test: %v", err)
	}
	if len(fake.runs) != 1 || fake.runs[0] != "echo test" {
		t.Errorf("steps = %v, want [echo test]", fake.runs)
	}
}

// TestExcludeUnknownTarget: excluding a target the composed types do not
// declare is a hard error — a typo or a stale entry after a type bump.
func TestExcludeUnknownTarget(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", exclude: []string{"deploy"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targets: map[string][]string{"build": {"echo build"}}},
	})
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "alpha")
	if err == nil || !strings.Contains(err.Error(),
		`exclude lists "deploy", but the composed types declare no such target`) {
		t.Fatalf("error = %v, want the unknown-exclusion error", err)
	}
}

// TestExcludeDanglingTypeWiring: a kept target requiring an excluded one
// via the type's target graph is a hard error, not a silent break.
func TestExcludeDanglingTypeWiring(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", exclude: []string{"test"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{
				"build":   {"echo build"},
				"test":    {"echo test"},
				"publish": {"echo publish"},
			},
			deps: map[string][]string{"publish": {"test"}},
		},
	})
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "alpha")
	if err == nil || !strings.Contains(err.Error(),
		`target "publish" requires the excluded target "test"`) {
		t.Fatalf("error = %v, want the dangling-wiring error", err)
	}
}

// TestExcludeDeadBeforeWiring: a manifest depends_on "before" entry naming
// an excluded local target is dead wiring — a hard error.
func TestExcludeDeadBeforeWiring(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/beta": {name: "beta", typ: "mock/std/lib@1"},
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", exclude: []string{"publish"},
			deps: []manifest.Dependency{
				{Project: "libs/beta", Targets: []string{"build"}, Before: []string{"publish"}},
			}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targets: map[string][]string{
			"build":   {"echo build"},
			"publish": {"echo publish"},
		}},
	})
	t.Chdir(repo)

	_, err := run(t, "list", "libs", "alpha")
	if err == nil || !strings.Contains(err.Error(),
		`dependency on "libs/beta" runs before the excluded target "publish"`) {
		t.Fatalf("error = %v, want the dead-wiring error", err)
	}
}

// TestExcludeIncludeTarget: exclude entries take full target refs, so an
// include's target is excluded by its <namespace>.<target> name while its
// siblings survive.
func TestExcludeIncludeTarget(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1",
			includes: map[string]includeSpec{"db": {ref: "mock/db/tool@1"}},
			exclude:  []string{"db.seed"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {targets: map[string][]string{"build": {"echo build"}}},
		"mock/db/tool@1": {targets: map[string][]string{
			"migrate": {"echo migrate"},
			"seed":    {"echo seed"},
		}},
	})
	t.Chdir(repo)

	out, err := run(t, "list", "libs", "alpha")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.Contains(out, "db.seed") {
		t.Errorf("target list contains the excluded include target:\n%s", out)
	}
	if !strings.Contains(out, "db.migrate") {
		t.Errorf("target list missing db.migrate:\n%s", out)
	}

	fake := &fakeExec{}
	useFakeExec(t, fake)
	_, err = run(t, "run", "libs", "alpha", "db.seed")
	if err == nil || !strings.Contains(err.Error(), `has no target "db.seed"`) {
		t.Fatalf("run db.seed: error = %v, want the no-such-target error", err)
	}
	if _, err := run(t, "run", "libs", "alpha", "db.migrate"); err != nil {
		t.Fatalf("run db.migrate: %v", err)
	}
	if len(fake.runs) != 1 || fake.runs[0] != "echo migrate" {
		t.Errorf("steps = %v, want [echo migrate]", fake.runs)
	}
}
