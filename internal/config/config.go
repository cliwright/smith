// Package config loads and saves .smith/repo.yml, the Smith repository
// configuration.
//
// Load keeps the parsed yaml.Node tree alongside the typed view so that Save
// can re-emit the file with the original comments intact: the typed struct is
// re-encoded to a fresh tree and comments are merged back into it from the
// loaded tree. Configs constructed from scratch (no Load) save as plain YAML.
package config

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/cliwright/smith/internal/typeref"
	"github.com/cliwright/smith/internal/validate"
)

// RepoConfig is the typed view of .smith/repo.yml.
type RepoConfig struct {
	Version    int        `json:"version" yaml:"version"`
	Name       string     `json:"name" yaml:"name"`
	Registries []Registry `json:"registries" yaml:"registries"`
	Tools      []string   `json:"tools,omitempty" yaml:"tools,omitempty"`
	Workspace  Workspace  `json:"workspace" yaml:"workspace"`
	// RepoTargets are repo-level targets ("attachments"): named aliases bound
	// to repo/<flavor>/<kind>@<version> types, run via `smith run repo <name>
	// <target>` under the reserved `repo` namespace.
	RepoTargets map[string]RepoTarget `json:"repo_targets,omitempty" yaml:"repo_targets,omitempty"`
	// Dotenv enables loading environment files from the repo's dotenv/
	// directory — dotenv/.env always, plus dotenv/.<env>.env when an
	// environment is selected — into every target step's environment, below
	// declared type and manifest environment values.
	Dotenv bool `json:"dotenv,omitempty" yaml:"dotenv,omitempty"`
	// SmithEnv configures the environment selector: the default used when
	// neither --env nor the SMITH_ENV variable selects one.
	SmithEnv SmithEnv `json:"smith_env,omitempty" yaml:"smith_env,omitempty"`

	node *yaml.Node
}

// RepoTarget is one attachment: a type ref plus optional params and
// environment, both shaped like their manifest counterparts.
type RepoTarget struct {
	Type        string            `json:"type" yaml:"type"`
	Params      map[string]string `json:"params,omitempty" yaml:"params,omitempty"`
	Environment map[string]string `json:"environment,omitempty" yaml:"environment,omitempty"`
}

// SmithEnv is the smith_env block of .smith/repo.yml.
type SmithEnv struct {
	// Default is the environment selected when neither --env nor $SMITH_ENV
	// is set; the schema validates it against the environment-name pattern.
	Default string `json:"default" yaml:"default"`
}

// Registry is one registry source pair, in priority order: the first
// registry containing a type or template wins. Templates is optional and
// local-only (see validateRegistries).
type Registry struct {
	Name      string `json:"name" yaml:"name"`
	Types     Source `json:"types" yaml:"types"`
	Templates Source `json:"templates,omitempty" yaml:"templates,omitempty"`
}

// Source locates a registry: a git URL, a local path (dev only), or a
// static registry index served over HTTP (the aqua/mise-style model — see
// docs/specs/features/new-registry.md).
type Source struct {
	Git   string `json:"git,omitempty" yaml:"git,omitempty"`
	Path  string `json:"path,omitempty" yaml:"path,omitempty"`
	Index string `json:"index,omitempty" yaml:"index,omitempty"`
}

// IsZero lets yaml.v3 omit an unset Templates source under omitempty.
func (s Source) IsZero() bool {
	return s.Git == "" && s.Path == "" && s.Index == ""
}

// Workspace declares where smith looks for projects.
type Workspace struct {
	ProjectRoots []ProjectRoot `json:"project_roots" yaml:"project_roots"`
}

// ProjectRoot is one workspace entry: a directory smith traverses for
// projects, plus an optional one-line description shown by smith list. The
// sugar string form ("- tools") and the explicit mapping form both decode
// into this type; an entry with no description marshals back as the sugar
// string.
type ProjectRoot struct {
	Path        string `json:"path" yaml:"path"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// UnmarshalYAML accepts either the sugar scalar form (a bare path) or the
// explicit mapping form (path plus description).
func (pr *ProjectRoot) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		if value.Tag != "!!str" {
			return fmt.Errorf("project root must be a path or a mapping, got %s", value.ShortTag())
		}
		pr.Path = value.Value
		return nil
	}
	var raw struct {
		Path        string `yaml:"path"`
		Description string `yaml:"description,omitempty"`
	}
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("project root: %w", err)
	}
	if raw.Path == "" {
		return fmt.Errorf("project root mapping must carry a path")
	}
	pr.Path = raw.Path
	pr.Description = raw.Description
	return nil
}

// MarshalYAML emits the sugar scalar form when the root carries no
// description, and the explicit mapping form otherwise.
func (pr ProjectRoot) MarshalYAML() (any, error) {
	if pr.Description == "" {
		return pr.Path, nil
	}
	return struct {
		Path        string `yaml:"path"`
		Description string `yaml:"description,omitempty"`
	}{pr.Path, pr.Description}, nil
}

// Load reads path, parses it, validates it against the embedded repo-config
// schema and returns the typed config. The parsed document is retained so a
// later Save preserves comments.
func Load(path string) (*RepoConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if err := validateNode(path, &node); err != nil {
		return nil, err
	}
	var cfg RepoConfig
	if err := node.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", path, err)
	}
	if err := validateRepoTargets(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := validateRegistries(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	cfg.node = &node
	return &cfg, nil
}

// validateRegistries enforces the registry source rules the schema cannot:
// templates sources are local-only, and index URLs are https (http only
// for loopback dev). Templates otherwise ship inside ingots (template/ in
// the packed artifact); until then a path-backed (local) registry may
// carry a templates.path for `smith new` to render from.
func validateRegistries(cfg *RepoConfig) error {
	for _, reg := range cfg.Registries {
		if reg.Templates.Git != "" {
			return fmt.Errorf("registry %q: templates.git is no longer supported — templates ship inside ingots; only path-backed registries may keep a local templates.path", reg.Name)
		}
		if reg.Templates.Path != "" && reg.Types.Path == "" {
			return fmt.Errorf("registry %q: templates.path is only allowed on a registry whose types source is a local path", reg.Name)
		}
		if reg.Templates.Index != "" {
			return fmt.Errorf("registry %q: templates come from inside ingots — index sources carry no separate templates key", reg.Name)
		}
		if reg.Types.Index != "" {
			if err := validateIndexURL(reg.Types.Index); err != nil {
				return fmt.Errorf("registry %q: %w", reg.Name, err)
			}
		}
	}
	return nil
}

// validateIndexURL requires an absolute http(s) URL; plain http is allowed
// only for loopback hosts (a dev index served locally).
func validateIndexURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("index source %q is not an absolute URL", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return nil
		}
	}
	return fmt.Errorf("index source %q must use https (http is allowed for loopback dev only)", raw)
}

// validateRepoTargets enforces the attachment constraint at load:
// repo_targets entries must bind repo/<flavor>/<kind>@<version> types. The
// schema pattern already rejects anything else; this is the loud,
// human-readable backstop.
func validateRepoTargets(cfg *RepoConfig) error {
	for alias, target := range cfg.RepoTargets {
		ref, err := typeref.Parse(target.Type)
		if err != nil || !strings.HasPrefix(ref.Name, "repo/") {
			return fmt.Errorf("repo_targets entries must use repo/<flavor>/<kind>@<version> types, got %q (alias %q)", target.Type, alias)
		}
	}
	return nil
}

// Save renders cfg with Marshal and writes it to path.
func Save(path string, cfg *RepoConfig) error {
	data, err := Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// Marshal renders cfg as YAML. If cfg came from Load, comments from the
// original file are carried over; fields added since Load have none.
func Marshal(cfg *RepoConfig) ([]byte, error) {
	doc, err := encodeDocument(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.node != nil {
		mergeComments(doc, cfg.node)
	}
	return render(doc)
}

// encodeDocument marshals v into a yaml document node.
func encodeDocument(v any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, fmt.Errorf("encoding repo config: %w", err)
	}
	if n.Kind == yaml.DocumentNode {
		return &n, nil
	}
	return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{&n}}, nil
}

// render serializes a document node as YAML with two-space indentation.
func render(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("encoding repo config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encoding repo config: %w", err)
	}
	return buf.Bytes(), nil
}

// validateNode decodes the document into a generic value and validates it
// against the repo-config schema, attributing failures to path.
func validateNode(path string, node *yaml.Node) error {
	var doc any
	if err := node.Decode(&doc); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	if err := validate.Validate(validate.RepoConfig, doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// mergeComments copies comments from src onto dst for every node that exists
// in both trees. Nodes only in dst (new fields) get no comments; nodes only
// in src (removed fields) disappear with their comments.
func mergeComments(dst, src *yaml.Node) {
	if dst == nil || src == nil {
		return
	}
	dst.HeadComment = src.HeadComment
	dst.LineComment = src.LineComment
	dst.FootComment = src.FootComment
	if dst.Kind != src.Kind {
		return
	}
	switch dst.Kind {
	case yaml.DocumentNode:
		mergeComments(dst.Content[0], src.Content[0])
	case yaml.MappingNode:
		for i := 0; i+1 < len(dst.Content); i += 2 {
			srcKey, srcVal := mappingEntry(src, dst.Content[i].Value)
			if srcKey == nil {
				continue
			}
			mergeComments(dst.Content[i], srcKey)
			mergeComments(dst.Content[i+1], srcVal)
		}
	case yaml.SequenceNode:
		for i := 0; i < len(dst.Content) && i < len(src.Content); i++ {
			mergeComments(dst.Content[i], src.Content[i])
		}
	}
}

// mappingEntry returns the key and value nodes of the entry named key in the
// mapping n, or nil if there is no such entry.
func mappingEntry(n *yaml.Node, key string) (k, v *yaml.Node) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i], n.Content[i+1]
		}
	}
	return nil, nil
}
