package cli

import (
	"strings"
	"testing"
)

// TestShowListsTargets: `smith show <ns>/<name>` prints the ref banner and
// the project's targets.
func TestShowListsTargets(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "show", "libs/alpha")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if out != "\n -- libs/alpha --\n\ntargets:\n  build\n  test\n" {
		t.Errorf("show = %q, want bannered build/test sorted", out)
	}
}

func TestShowBannerCarriesDescription(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", desc: "the alpha library"},
	}, nil)
	t.Chdir(repo)

	out, err := run(t, "show", "libs/alpha")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if !strings.Contains(out, "-- libs/alpha - the alpha library --") {
		t.Errorf("banner missing description:\n%s", out)
	}
}

// TestShowListsTargetsAnnotatedWithDescriptions: described targets pad to a
// common column; bare targets stay single-column.
func TestShowListsTargetsAnnotatedWithDescriptions(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{
				"build": {"echo build"},
				"lint":  {"echo lint"},
				"clean": {"echo clean"},
			},
			descs: map[string]string{
				"build": "build the wheel",
				"lint":  "run the ruff linter",
			},
		},
	})
	t.Chdir(repo)

	out, err := run(t, "show", "libs/alpha")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	want := "\n -- libs/alpha --\n\ntargets:\n  build -- build the wheel\n  clean\n  lint  -- run the ruff linter\n"
	if out != want {
		t.Errorf("listing = %q, want %q", out, want)
	}
}

// TestShowMultiTypeGroupsByType: a multi-type project's target list groups
// targets under per-type headings.
func TestShowMultiTypeGroupsByType(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", types: []string{"mock/std/lib@1", "mock/std/docs@1"}},
	}, map[string]typeSpec{
		"mock/std/lib@1": {
			targets: map[string][]string{"build": {"echo lib-build"}, "test": {"echo lib-test"}},
		},
		"mock/std/docs@1": {
			targets: map[string][]string{"docs": {"echo docs"}},
			descs:   map[string]string{"docs": "build the docs"},
		},
	})
	t.Chdir(repo)

	out, err := run(t, "show", "libs/alpha")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	want := "\n -- libs/alpha --\n\ntargets:\n  mock/std/lib@1:\n    build\n    test\n\n  mock/std/docs@1:\n    docs -- build the docs\n"
	if out != want {
		t.Errorf("multi-type listing = %q, want %q", out, want)
	}
}

func TestShowUnknownRef(t *testing.T) {
	repo := t.TempDir()
	twoLibsFixture(t, repo)
	t.Chdir(repo)

	_, err := run(t, "show", "libs/nosuch")
	if err == nil || !strings.Contains(err.Error(), `unknown project "libs/nosuch"`) ||
		!strings.Contains(err.Error(), "libs/alpha") {
		t.Fatalf("error = %v, want unknown-ref listing", err)
	}
}

// TestShowAttachment: repo attachments are addressable as repo/<alias>.
func TestShowAttachment(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1"},
	}, workspaceTypeSpec, workspaceTarget)
	t.Chdir(repo)

	out, err := run(t, "show", "repo/python")
	if err != nil {
		t.Fatalf("show repo/python: %v", err)
	}
	if out != "\n -- repo/python --\n\ntargets:\n  clean\n  setup\n" {
		t.Errorf("show = %q, want bannered clean/setup sorted", out)
	}
}

// TestShowHelpReservedInTargetPosition: "help" in the target position shows
// the type help document, shadowing a target literally named "help".
func TestShowHelpReservedInTargetPosition(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "show", "libs/alpha", "help")
	if err != nil {
		t.Fatalf("show help: %v", err)
	}
	if !strings.Contains(out, "# libs/alpha (type mock/std/lib@1)") {
		t.Errorf("type help missing the header:\n%s", out)
	}
}
