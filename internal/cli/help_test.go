package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/projecttype"
)

// useFakeLookPath substitutes the display-tool lookup: names in found resolve
// to their path, everything else is not on PATH.
func useFakeLookPath(t *testing.T, found map[string]string) {
	t.Helper()
	old := lookPath
	lookPath = func(name string) (string, error) {
		if p, ok := found[name]; ok {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = old })
}

// writeFakeTool drops an executable shell script into a fresh temp dir and
// returns its full path. Log destinations are passed through the environment
// (the scripts reference $GLOW_LOG / $PAGER_LOG).
func writeFakeTool(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// helpFixture builds a repo whose type ships help files and declares a
// manifest-overridden param.
func helpFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:   "alpha",
				typ:    "mock/std/lib@1",
				params: map[string]string{"config_path": "ci/pyproject.toml"},
			},
		},
		map[string]typeSpec{
			"mock/std/lib@1": {
				targets: map[string][]string{
					"build": {"uv run ruff check --config '{{.config_path}}' .", "uv build"},
					"show":  {"echo hi"},
				},
				descs: map[string]string{"build": "lint and build"},
				env:   map[string]string{"PYTHONUNBUFFERED": "1"},
				params: map[string]projecttype.Param{
					"config_path": {Default: "pyproject.toml", Description: "ruff config location"},
				},
				files: map[string]string{
					"help/project.md": "# Alpha project\n\nProject prose here.\n",
					"help/build.md":   "Build prose here.\n",
				},
			},
		})
	return repo
}

// plainDisplay forces the stdout path: no glow, no less/more, no SMITH_PAGER.
func plainDisplay(t *testing.T) {
	t.Helper()
	useFakeLookPath(t, nil)
	t.Setenv("SMITH_MD_PAGER", "")
	t.Setenv("SMITH_PAGER", "")
	t.Setenv("PAGER", "")
}

func TestHelpTypeHelpPlainOutput(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help libs alpha: %v\noutput:\n%s", err, out)
	}
	typeDir := filepath.Join(repo, ".smith", "types", "mock", "std", "lib@v1")
	for _, want := range []string{
		"# libs/alpha (type mock/std/lib@1)",
		"test type",
		"- working_dir: `project`",
		"| `config_path` | ci/pyproject.toml — ruff config location |",
		"| `SMITH_TYPE_DIR` | " + typeDir + " |",
		"PYTHONUNBUFFERED=1",
		"# Alpha project",
		"Project prose here.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("type help missing %q:\n%s", want, out)
		}
	}
}

func TestHelpTargetHelpRendersStepsVarsAndProse(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha", "build")
	if err != nil {
		t.Fatalf("help libs alpha build: %v\noutput:\n%s", err, out)
	}
	for _, want := range []string{
		"# libs/alpha:build",
		"lint and build",
		"```sh\nuv run ruff check --config 'ci/pyproject.toml' .\nuv build\n```",
		"## Vars used",
		"- `config_path` = ci/pyproject.toml",
		"Build prose here.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("target help missing %q:\n%s", want, out)
		}
	}
	// Only referenced vars appear in "Vars used".
	if strings.Contains(out, "- `SMITH_REPO_ROOT` =") {
		t.Errorf("Vars used lists an unreferenced var:\n%s", out)
	}
}

func TestHelpTargetHelpWithoutFileShowsGeneratedOnly(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha", "show")
	if err != nil {
		t.Fatalf("help libs alpha show: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "```sh\necho hi\n```") {
		t.Errorf("target help missing the rendered steps:\n%s", out)
	}
	if !strings.Contains(out, "_This type ships no help/show.md") {
		t.Errorf("target help missing the no-file note:\n%s", out)
	}
	if strings.Contains(out, "## Vars used") {
		t.Errorf("echo hi references no vars, want no Vars used section:\n%s", out)
	}
}

func TestHelpTargetHelpUnknownTarget(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	_, err := run(t, "help", "libs", "alpha", "nope")
	if err == nil || !strings.Contains(err.Error(), `has no target "nope"`) ||
		!strings.Contains(err.Error(), "build") {
		t.Fatalf("error = %v, want unknown-target error listing targets", err)
	}
}

func TestHelpHelpPipesThroughGlowAndPager(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)

	glowLog := filepath.Join(t.TempDir(), "glow.log")
	pagerLog := filepath.Join(t.TempDir(), "pager.log")
	t.Setenv("GLOW_LOG", glowLog)
	t.Setenv("PAGER_LOG", pagerLog)
	glow := writeFakeTool(t, "glow", "tee \"$GLOW_LOG\"\necho GLOW-MARKER >> \"$GLOW_LOG\"\n")
	pager := writeFakeTool(t, "pager", "cat >> \"$PAGER_LOG\"\n")
	useFakeLookPath(t, map[string]string{"glow": glow})
	// Hermetic regardless of the host shell: empty SMITH_MD_PAGER forces
	// the default glow resolution (via lookPath); the pager is the fake.
	t.Setenv("SMITH_MD_PAGER", "")
	t.Setenv("PAGER", "")
	t.Setenv("SMITH_PAGER", pager)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help libs alpha: %v\noutput:\n%s", err, out)
	}
	paged, err := os.ReadFile(pagerLog)
	if err != nil {
		t.Fatalf("pager log missing: %v", err)
	}
	if !strings.Contains(string(paged), "# libs/alpha (type mock/std/lib@1)") {
		t.Errorf("pager received:\n%s", paged)
	}
	if strings.Contains(string(paged), "GLOW-MARKER") {
		t.Errorf("pager received glow's log marker:\n%s", paged)
	}
	glowed, err := os.ReadFile(glowLog)
	if err != nil {
		t.Fatalf("glow log missing: %v", err)
	}
	if !strings.Contains(string(glowed), "GLOW-MARKER") {
		t.Errorf("glow never ran: log = %q", glowed)
	}
	if out != "" {
		t.Errorf("stdout = %q, want everything routed through the pager", out)
	}
}

func TestHelpHelpUsesSmithPagerOverride(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)

	pagerLog := filepath.Join(t.TempDir(), "pager.log")
	t.Setenv("PAGER_LOG", pagerLog)
	pager := writeFakeTool(t, "pager", "cat >> \"$PAGER_LOG\"\n")
	useFakeLookPath(t, nil) // no glow, no less/more
	t.Setenv("SMITH_MD_PAGER", "")
	t.Setenv("SMITH_PAGER", pager)

	out, err := run(t, "help", "libs", "alpha", "show")
	if err != nil {
		t.Fatalf("help libs alpha show: %v\noutput:\n%s", err, out)
	}
	paged, err := os.ReadFile(pagerLog)
	if err != nil {
		t.Fatalf("pager log missing: %v", err)
	}
	if !strings.Contains(string(paged), "# libs/alpha:show") {
		t.Errorf("pager received:\n%s", paged)
	}
}

func TestRepoAttachmentHelp(t *testing.T) {
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{},
		map[string]typeSpec{
			"repo/uv/workspace@1": {
				targets: map[string][]string{"setup": {"echo setup"}},
				files:   map[string]string{"help/project.md": "Workspace prose.\n"},
			},
		},
		map[string]config.RepoTarget{"python": {Type: "repo/uv/workspace@1"}},
	)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "repo", "python")
	if err != nil {
		t.Fatalf("help repo python: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "Workspace prose.") {
		t.Errorf("attachment type help missing the prose:\n%s", out)
	}

	out, err = run(t, "help", "repo", "python", "setup")
	if err != nil {
		t.Fatalf("help repo python setup: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "# repo/python:setup") || !strings.Contains(out, "```sh\necho setup\n```") {
		t.Errorf("attachment target help missing generated content:\n%s", out)
	}
}

// multiTypeHelpFixture builds a repo whose alpha project composes two types:
// lib (build target, config_path param, help files) and docs (docs target,
// output_dir param, its own help files).
func multiTypeHelpFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeDispatchRepo(t, repo,
		map[string]manifestSpec{
			"libs/alpha": {
				name:   "alpha",
				types:  []string{"mock/std/lib@1", "mock/std/docs@1"},
				params: map[string]string{"config_path": "ci/pyproject.toml"},
			},
		},
		map[string]typeSpec{
			"mock/std/lib@1": {
				targets: map[string][]string{
					"build": {"uv build --config '{{.config_path}}'"},
				},
				env: map[string]string{"PYTHONUNBUFFERED": "1"},
				params: map[string]projecttype.Param{
					"config_path": {Default: "pyproject.toml", Description: "build config location"},
				},
				files: map[string]string{
					"help/project.md": "# Lib prose\n\nLib project help.\n",
					"help/build.md":   "Build prose.\n",
				},
			},
			"mock/std/docs@1": {
				targets: map[string][]string{
					"docs": {"mkdocs build -d '{{.output_dir}}'"},
				},
				params: map[string]projecttype.Param{
					"output_dir": {Default: "site", Description: "docs output dir"},
				},
				files: map[string]string{
					"help/project.md": "# Docs prose\n\nDocs project help.\n",
					"help/docs.md":    "Docs prose.\n",
				},
			},
		})
	return repo
}

func TestHelpTypeHelpMultiTypeComposesBlocks(t *testing.T) {
	repo := multiTypeHelpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help libs alpha: %v\noutput:\n%s", err, out)
	}
	libDir := filepath.Join(repo, ".smith", "types", "mock", "std", "lib@v1")
	docsDir := filepath.Join(repo, ".smith", "types", "mock", "std", "docs@v1")
	for _, want := range []string{
		"# libs/alpha (type mock/std/lib@1)",
		"| `config_path` | ci/pyproject.toml — build config location |",
		"| `SMITH_TYPE_DIR` | " + libDir + " |",
		"# Lib prose",
		"\n---\n\n# libs/alpha (type mock/std/docs@1)",
		"| `output_dir` | site — docs output dir |",
		"| `SMITH_TYPE_DIR` | " + docsDir + " |",
		"# Docs prose",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("multi-type help missing %q:\n%s", want, out)
		}
	}
	// Each block shows only ITS params (disjoint by composition).
	libBlock := strings.Split(out, "# libs/alpha (type mock/std/docs@1)")[0]
	if strings.Contains(libBlock, "output_dir") {
		t.Errorf("lib block leaks the docs param:\n%s", libBlock)
	}
}

func TestHelpTargetHelpMultiTypeNamesOwningRef(t *testing.T) {
	repo := multiTypeHelpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	// docs belongs to the second type: the header names its ref and the
	// right help file ships.
	out, err := run(t, "help", "libs", "alpha", "docs")
	if err != nil {
		t.Fatalf("help libs alpha docs: %v\noutput:\n%s", err, out)
	}
	for _, want := range []string{
		"# libs/alpha:docs (type mock/std/docs@1)",
		"```sh\nmkdocs build -d 'site'\n```",
		"- `output_dir` = site",
		"Docs prose.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("multi-type target help missing %q:\n%s", want, out)
		}
	}

	// Single-type projects keep the plain header.
	repo2 := helpFixture(t)
	t.Chdir(repo2)
	plainDisplay(t)
	out, err = run(t, "help", "libs", "alpha", "build")
	if err != nil {
		t.Fatalf("single-type build help: %v", err)
	}
	if !strings.Contains(out, "# libs/alpha:build\n") {
		t.Errorf("single-type target help header changed:\n%s", out)
	}
}

// TestHelpBareShowsRootHelp: bare `smith help` is the root help.
func TestHelpBareShowsRootHelp(t *testing.T) {
	out, err := run(t, "help")
	if err != nil {
		t.Fatalf("help: %v", err)
	}
	if !strings.Contains(out, "run") || !strings.Contains(out, "Available Commands") {
		t.Errorf("bare help missing the command tree:\n%s", out)
	}
}

// TestHelpNamespaceFromFile: namespace help renders .smith/help/<ns>.md
// through the display pipeline.
func TestHelpNamespaceFromFile(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	dir := filepath.Join(repo, ".smith", "help")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "libs.md"), []byte("# Libs\n\nShared libraries live here.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, "help", "libs")
	if err != nil {
		t.Fatalf("help libs: %v", err)
	}
	if !strings.Contains(out, "# Libs") || !strings.Contains(out, "Shared libraries live here.") {
		t.Errorf("namespace help missing the file content:\n%s", out)
	}
}

// TestHelpNamespaceWithoutFileFallsBackToListing: no help file → the
// project listing plus a hint for adding one.
func TestHelpNamespaceWithoutFileFallsBackToListing(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	out, err := run(t, "help", "libs")
	if err != nil {
		t.Fatalf("help libs: %v", err)
	}
	if !strings.Contains(out, "no "+filepath.Join(".smith", "help", "libs.md")) ||
		!strings.Contains(out, "alpha") {
		t.Errorf("fallback missing the hint and the listing:\n%s", out)
	}
}

// TestHelpProjectManifestHelpComposes: the manifest's help: text leads the
// project help document, before the generated summary and the type's file.
func TestHelpProjectManifestHelpComposes(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)
	plainDisplay(t)

	// Add a help: block to the project manifest.
	path := filepath.Join(repo, "libs", "alpha", "smith.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte("help: |\n  Read me first: this project is special.\n")...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help libs alpha: %v", err)
	}
	helpIdx := strings.Index(out, "Read me first")
	genIdx := strings.Index(out, "# libs/alpha (type mock/std/lib@1)")
	typeIdx := strings.Index(out, "# Alpha project")
	if helpIdx < 0 || genIdx < 0 || typeIdx < 0 {
		t.Fatalf("help missing sections:\n%s", out)
	}
	if !(helpIdx < genIdx && genIdx < typeIdx) {
		t.Errorf("section order = help@%d, generated@%d, type@%d; want manifest help first:\n%s", helpIdx, genIdx, typeIdx, out)
	}
}

// TestHelpPagerEnvFallback: with no renderer and no SMITH_PAGER, $PAGER
// receives the raw markdown.
func TestHelpPagerEnvFallback(t *testing.T) {
	repo := helpFixture(t)
	t.Chdir(repo)

	pagerLog := filepath.Join(t.TempDir(), "pager.log")
	t.Setenv("PAGER_LOG", pagerLog)
	pager := writeFakeTool(t, "pager", "cat >> \"$PAGER_LOG\"\n")
	useFakeLookPath(t, nil) // no glow, no less/more
	t.Setenv("SMITH_MD_PAGER", "")
	t.Setenv("SMITH_PAGER", "")
	t.Setenv("PAGER", pager)

	out, err := run(t, "help", "libs", "alpha")
	if err != nil {
		t.Fatalf("help libs alpha: %v", err)
	}
	paged, err := os.ReadFile(pagerLog)
	if err != nil {
		t.Fatalf("pager log missing: %v", err)
	}
	if !strings.Contains(string(paged), "# libs/alpha (type mock/std/lib@1)") {
		t.Errorf("PAGER received:\n%s", paged)
	}
	if out != "" {
		t.Errorf("stdout = %q, want everything routed through $PAGER", out)
	}
}
