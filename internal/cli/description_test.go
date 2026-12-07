package cli

import (
	"strings"
	"testing"
)

// descriptionFixture builds a repo with one described and one undescribed
// project.
func descriptionFixture(t *testing.T, repo string) {
	t.Helper()
	writeDispatchRepo(t, repo, map[string]manifestSpec{
		"libs/alpha": {name: "alpha", typ: "mock/std/lib@1", desc: "shared utilities library"},
		"libs/beta":  {name: "beta", typ: "mock/std/lib@1"},
	}, nil)
}

func TestDescriptionCrispyForm(t *testing.T) {
	repo := t.TempDir()
	descriptionFixture(t, repo)
	t.Chdir(repo)

	for _, args := range [][]string{{"alpha", "--description"}, {"alpha", "-d"}} {
		out, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out != "shared utilities library\n" {
			t.Errorf("%v output = %q, want the manifest description", args, out)
		}
	}
}

func TestDescriptionNamespaceForm(t *testing.T) {
	repo := t.TempDir()
	descriptionFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "libs", "alpha", "--description")
	if err != nil {
		t.Fatalf("libs alpha --description: %v", err)
	}
	if out != "shared utilities library\n" {
		t.Errorf("output = %q, want the manifest description", out)
	}
}

func TestDescriptionMissing(t *testing.T) {
	repo := t.TempDir()
	descriptionFixture(t, repo)
	t.Chdir(repo)

	out, err := run(t, "beta", "--description")
	if err != nil {
		t.Fatalf("beta --description: %v", err)
	}
	if !strings.Contains(out, "beta has no description") || !strings.Contains(out, "libs/beta/smith.yml") {
		t.Errorf("output = %q, want the no-description message naming the manifest", out)
	}
}

func TestDescriptionUnknownProject(t *testing.T) {
	repo := t.TempDir()
	descriptionFixture(t, repo)
	t.Chdir(repo)

	if _, err := run(t, "frobnicate", "--description"); err == nil {
		t.Fatal("unknown project --description: want error, got nil")
	} else if !strings.Contains(err.Error(), `unknown project "frobnicate"`) {
		t.Errorf("error = %v", err)
	}
}

func TestDescriptionTakesOneProject(t *testing.T) {
	repo := t.TempDir()
	descriptionFixture(t, repo)
	t.Chdir(repo)

	if _, err := run(t, "libs", "alpha", "test", "--description"); err == nil {
		t.Fatal("3-arg --description: want error, got nil")
	} else if !strings.Contains(err.Error(), "takes a project") {
		t.Errorf("error = %v", err)
	}
}
