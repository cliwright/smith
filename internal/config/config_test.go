package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cliwright/smith/internal/validate"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		check func(t *testing.T, cfg *RepoConfig)
	}{
		{
			name: "example repo.yml",
			path: "testdata/repo.yml",
			check: func(t *testing.T, cfg *RepoConfig) {
				t.Helper()
				if cfg.Version != 1 {
					t.Errorf("Version = %d, want 1", cfg.Version)
				}
				if cfg.Name != "name-of-monorepo" {
					t.Errorf("Name = %q, want %q", cfg.Name, "name-of-monorepo")
				}
				if len(cfg.Registries) != 2 {
					t.Fatalf("len(Registries) = %d, want 2", len(cfg.Registries))
				}
				first := cfg.Registries[0]
				if first.Name != "cliwright" {
					t.Errorf("Registries[0].Name = %q, want %q", first.Name, "cliwright")
				}
				if first.Types.Git != "https://github.com/cliwright/smith-project-types" {
					t.Errorf("Registries[0].Types.Git = %q", first.Types.Git)
				}
				if first.Templates != (Source{}) {
					t.Errorf("Registries[0].Templates = %+v, want unset for a git-backed registry", first.Templates)
				}
				if !slices.Equal(cfg.Tools, []string{"git", "uv", "docker"}) {
					t.Errorf("Tools = %v", cfg.Tools)
				}
				wantRoots := []string{"libs", "tools", "services", "images", "infra"}
				if !slices.Equal(cfg.Workspace.ProjectRoots, wantRoots) {
					t.Errorf("ProjectRoots = %v, want %v", cfg.Workspace.ProjectRoots, wantRoots)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(tt.path)
			if err != nil {
				t.Fatalf("Load(%q): %v", tt.path, err)
			}
			tt.check(t, cfg)
		})
	}
}

func TestLoadRejectsInvalidDocs(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string // substring the error must contain
	}{
		{
			name: "unknown top-level key",
			yaml: "version: 1\nname: demo\nregistries:\n  - name: cliwright\n    types: {git: https://example.com/types}\nworkspace:\n  project_roots: [libs]\nbogus_key: true\n",
			want: "bogus_key",
		},
		{
			name: "empty registries",
			yaml: "version: 1\nname: demo\nregistries: []\nworkspace:\n  project_roots: [libs]\n",
			want: "registries",
		},
		{
			name: "absolute project root",
			yaml: "version: 1\nname: demo\nregistries:\n  - name: cliwright\n    types: {git: https://example.com/types}\nworkspace:\n  project_roots: [/etc]\n",
			want: "project_roots",
		},
		{
			name: "repo_targets type must be repo/*",
			yaml: "version: 1\nname: demo\nregistries:\n  - name: cliwright\n    types: {git: https://example.com/types}\nworkspace:\n  project_roots: [libs]\nrepo_targets:\n  python:\n    type: python/astral/lib@1\n",
			want: "repo_targets",
		},
		{
			name: "repo_targets entry is closed",
			yaml: "version: 1\nname: demo\nregistries:\n  - name: cliwright\n    types: {git: https://example.com/types}\nworkspace:\n  project_roots: [libs]\nrepo_targets:\n  python:\n    type: repo/uv/workspace@1\n    commands: [make setup]\n",
			want: "repo_targets",
		},
		{
			name: "api source requires namespace",
			yaml: "version: 1\nname: demo\nregistries:\n  - name: cloud\n    types: {api: https://registry.example.com}\nworkspace:\n  project_roots: [libs]\n",
			want: "types",
		},
		{
			name: "namespace must be a slug",
			yaml: "version: 1\nname: demo\nregistries:\n  - name: cloud\n    types: {api: https://registry.example.com, namespace: 'Not_A_Slug!'}\nworkspace:\n  project_roots: [libs]\n",
			want: "namespace",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "repo.yml")
			if err := os.WriteFile(path, []byte(tt.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatalf("Load(%q) succeeded, want error containing %q", path, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load(%q) error = %q, want substring %q", path, err, tt.want)
			}
			if !strings.Contains(err.Error(), "repo-config") {
				t.Errorf("Load(%q) error = %q, want it to name the schema", path, err)
			}
		})
	}
}

// TestLoadRepoTargets covers the attachment config: aliases bound to
// repo/<flavor>/<kind>@<version> types, with optional params/environment.
func TestLoadRepoTargets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repo.yml")
	yaml := "version: 1\nname: demo\n" +
		"registries:\n" +
		"  - name: cliwright\n" +
		"    types: {git: https://example.com/types}\n" +
		"workspace:\n  project_roots: [libs]\n" +
		"repo_targets:\n" +
		"  python:\n" +
		"    type: repo/uv/workspace@1\n" +
		"    params:\n" +
		"      extras: dev\n" +
		"    environment:\n" +
		"      UV_FROZEN: \"1\"\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load(%q): %v", path, err)
	}
	rt, ok := cfg.RepoTargets["python"]
	if !ok {
		t.Fatalf("RepoTargets missing %q: %+v", "python", cfg.RepoTargets)
	}
	if rt.Type != "repo/uv/workspace@1" {
		t.Errorf("Type = %q", rt.Type)
	}
	if rt.Params["extras"] != "dev" || rt.Environment["UV_FROZEN"] != "1" {
		t.Errorf("attachment params/env = %+v / %+v", rt.Params, rt.Environment)
	}
}

// TestValidateRepoTargets exercises the loader backstop directly: even a doc
// that somehow passed the schema with a non-repo/* attachment type is
// rejected at load with the loud message.
func TestValidateRepoTargets(t *testing.T) {
	cfg := &RepoConfig{RepoTargets: map[string]RepoTarget{
		"python": {Type: "python/astral/lib@1"},
	}}
	err := validateRepoTargets(cfg)
	if err == nil || !strings.Contains(err.Error(), "repo_targets entries must use repo/<flavor>/<kind>@<version> types, got \"python/astral/lib@1\"") {
		t.Fatalf("validateRepoTargets = %v, want the loud constraint error", err)
	}
	if err := validateRepoTargets(&RepoConfig{RepoTargets: map[string]RepoTarget{
		"python": {Type: "repo/uv/workspace@1"},
	}}); err != nil {
		t.Fatalf("validateRepoTargets = %v, want nil for a repo/* type", err)
	}
}

// TestValidateRegistries covers the templates source rules: git template
// sources are gone entirely, and templates.path is local-only (the registry's
// types source must also be a path).
func TestValidateRegistries(t *testing.T) {
	tests := []struct {
		name string
		reg  Registry
		want string // error substring; empty means valid
	}{
		{
			name: "git types without templates",
			reg:  Registry{Name: "cliwright", Types: Source{Git: "https://example.com/types"}},
			want: "",
		},
		{
			name: "path types with path templates",
			reg:  Registry{Name: "local", Types: Source{Path: "types"}, Templates: Source{Path: "templates"}},
			want: "",
		},
		{
			name: "git templates rejected",
			reg:  Registry{Name: "cliwright", Types: Source{Git: "https://example.com/types"}, Templates: Source{Git: "https://example.com/templates"}},
			want: "templates.git is no longer supported",
		},
		{
			name: "templates.path on git-backed registry rejected",
			reg:  Registry{Name: "cliwright", Types: Source{Git: "https://example.com/types"}, Templates: Source{Path: "templates"}},
			want: "templates.path is only allowed on a registry whose types source is a local path",
		},
		{
			name: "api types with namespace over https",
			reg:  Registry{Name: "cloud", Types: Source{API: "https://registry.example.com", Namespace: "cliwright"}},
			want: "",
		},
		{
			name: "api types over loopback http",
			reg:  Registry{Name: "local-api", Types: Source{API: "http://localhost:8000", Namespace: "cliwright"}},
			want: "",
		},
		{
			name: "api types over non-loopback http rejected",
			reg:  Registry{Name: "cloud", Types: Source{API: "http://registry.example.com", Namespace: "cliwright"}},
			want: "must use https",
		},
		{
			name: "api source must be absolute",
			reg:  Registry{Name: "cloud", Types: Source{API: "registry.example.com", Namespace: "cliwright"}},
			want: "is not an absolute URL",
		},
		{
			name: "namespace without api rejected",
			reg:  Registry{Name: "cliwright", Types: Source{Git: "https://example.com/types", Namespace: "cliwright"}},
			want: "namespace is only meaningful on an api types source",
		},
		{
			name: "namespace on templates source rejected",
			reg:  Registry{Name: "local", Types: Source{Path: "types"}, Templates: Source{Path: "templates", Namespace: "cliwright"}},
			want: "namespace is only meaningful on a types source",
		},
		{
			name: "templates.path on api-backed registry rejected",
			reg:  Registry{Name: "cloud", Types: Source{API: "https://registry.example.com", Namespace: "cliwright"}, Templates: Source{Path: "templates"}},
			want: "templates.path is only allowed on a registry whose types source is a local path",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRegistries(&RepoConfig{Registries: []Registry{tt.reg}})
			if tt.want == "" && err != nil {
				t.Fatalf("validateRegistries = %v, want nil", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("validateRegistries = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

// TestSavePreservesComments is the critical round-trip test: load the
// comment-heavy example, modify one field, save, and require the
// modification, the comments, and schema validity to all survive.
func TestSavePreservesComments(t *testing.T) {
	cfg, err := Load("testdata/repo.yml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	cfg.Tools = append(cfg.Tools, "ruff")

	saved := filepath.Join(t.TempDir(), "repo.yml")
	if err := Save(saved, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(saved)
	if err != nil {
		t.Fatalf("reading saved file: %v", err)
	}

	// (a) the modification stuck
	reloaded, err := Load(saved)
	if err != nil {
		t.Fatalf("reloading saved file: %v", err)
	}
	if !slices.Contains(reloaded.Tools, "ruff") {
		t.Errorf("reloaded Tools = %v, want it to contain %q", reloaded.Tools, "ruff")
	}

	// (b) the comments survived
	for _, comment := range []string{
		"# .smith/repo.yml — Smith repository configuration",
		"# Required. Identifies the monorepo (display, lock provenance).",
		"# Registry sources, in priority order: first match wins when a type or",
		"# Tools required to work in this repo, checked by `smith doctor` against PATH",
		"# Smith ONLY traverses these directories looking for smith.yml projects —",
	} {
		if !strings.Contains(string(data), comment) {
			t.Errorf("saved file lost comment %q", comment)
		}
	}

	// (c) the saved bytes still validate against the embedded schema
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		t.Fatalf("parsing saved file: %v", err)
	}
	var doc any
	if err := node.Decode(&doc); err != nil {
		t.Fatalf("decoding saved file: %v", err)
	}
	if err := validate.Validate(validate.RepoConfig, doc); err != nil {
		t.Errorf("saved file no longer validates: %v", err)
	}
}

// TestSaveFreshConfig round-trips a config built in code, which has no
// loaded comments to preserve.
func TestSaveFreshConfig(t *testing.T) {
	fresh := &RepoConfig{
		Version: 1,
		Name:    "demo",
		Registries: []Registry{
			{Name: "cliwright", Types: Source{Path: "../types"}, Templates: Source{Path: "../templates"}},
		},
		Workspace: Workspace{ProjectRoots: []string{"libs"}},
	}
	path := filepath.Join(t.TempDir(), "repo.yml")
	if err := Save(path, fresh); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load(%q): %v", path, err)
	}
	if reloaded.Name != "demo" || reloaded.Registries[0].Types.Path != "../types" {
		t.Errorf("round trip = %+v", reloaded)
	}
}

// TestLoadAPISource covers the happy path for an api registry: the source
// decodes and both fields land on the typed config.
func TestLoadAPISource(t *testing.T) {
	yaml := "version: 1\nname: demo\nregistries:\n" +
		"  - name: cloud\n    types:\n      api: https://registry.example.com\n      namespace: cliwright\n" +
		"workspace:\n  project_roots: [libs]\n"
	path := filepath.Join(t.TempDir(), "repo.yml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	types := cfg.Registries[0].Types
	if types.API != "https://registry.example.com" || types.Namespace != "cliwright" {
		t.Errorf("Types = %+v", types)
	}
}
