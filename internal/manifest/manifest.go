// Package manifest loads and saves smith.yml, the per-project manifest.
//
// Like package config it preserves comments across Load/Save via the
// yaml.Node tree. depends_on accepts two forms in one list: a namespaced
// project reference <namespace>/<name> (sugar: dep's "build" before this
// project's "build") or a mapping naming either a project ref or a repo
// attachment alias (repo key), with targets and before keys (both default
// to [build]). type accepts one ref
// as a bare string (sugar) or several as a list (deprecated in favor of
// include). include maps a namespace to an attached capability type — a
// bare ref (sugar) or a mapping with the ref plus scoped params/environment
// overrides — and every target of the included type is reachable as
// <namespace>.<target>.
package manifest

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/cliwright/smith/internal/typeref"
	"github.com/cliwright/smith/internal/validate"
)

// defaultTarget is what sugar-form dependencies and omitted targets/before
// lists mean: the "build" target.
const defaultTarget = "build"

// Manifest is the typed view of smith.yml.
type Manifest struct {
	Version   int               `json:"version" yaml:"version"`
	Name      string            `json:"name" yaml:"name"`
	Types     TypeRefs          `json:"type" yaml:"type"`
	DependsOn []Dependency      `json:"depends_on,omitempty" yaml:"depends_on,omitempty"`
	Params    map[string]string `json:"params,omitempty" yaml:"params,omitempty"`
	// Description is a one-line purpose statement — what the project is, so
	// list views and agents can say why it exists without reading the type.
	// Shown by smith list <ns> and the smith help <ns> <name> banner.
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	// Help is the project's own help text (markdown), shown by
	// "smith help <ns> <name>" between the generated summary and the type's
	// help/project.md.
	Help string `json:"help,omitempty" yaml:"help,omitempty"`
	// Environment extras for this project's target steps; values are Go
	// templates over the merged params.
	Environment map[string]string `json:"environment,omitempty" yaml:"environment,omitempty"`
	// Dotenv enables loading environment files from this project's dotenv/
	// directory — dotenv/.env always, plus dotenv/.<env>.env when an
	// environment is selected — into its target steps' environment, below
	// declared type and manifest environment values and above repo-level
	// dotenv values.
	Dotenv bool `json:"dotenv,omitempty" yaml:"dotenv,omitempty"`
	// WorkingDir overrides where this project's target steps execute:
	// "project" (its own directory) or "repo" (the repository root). Same
	// two values as the type's working_dir; empty means inherit the type's
	// setting (project when the type omits it).
	WorkingDir string `json:"working_dir,omitempty" yaml:"working_dir,omitempty"`
	// Includes are the project's attached capability types by namespace:
	// every target of an included type is reachable as <namespace>.<target>.
	// Includes are manifest-only (depth 1 — an included type cannot
	// include), and each include's params/environment scope to that
	// include, never merging with the main types'.
	Includes map[string]Include `json:"include,omitempty" yaml:"include,omitempty"`
	// Exclude lists targets the composed types declare that this project
	// does not get: an excluded target does not exist anywhere targets are
	// named (runs, lists, help, workflows). Entries are full target refs —
	// plain names for main-type targets, <namespace>.<target> for include
	// targets. Excluding an undeclared target, or one a kept target
	// requires via the type's target wiring, is a hard error.
	Exclude []string `json:"exclude,omitempty" yaml:"exclude,omitempty"`
	// Cache overrides dirty caching per target ref (plain name, or
	// <namespace>.<target> for include targets): setting a target to false
	// disables skipping and cache recording for it in this project (its
	// closure hash still feeds dependents). Omitting a key — or setting it to
	// true — leaves the type's default (cacheable only with inputs).
	Cache map[string]bool `json:"cache,omitempty" yaml:"cache,omitempty"`
	// Required declares what the outside world must provide for this
	// project's targets to run — today: environment variables (env). See
	// ADR 0005.
	Required Required `json:"required,omitempty" yaml:"required,omitempty"`

	node *yaml.Node
}

// Required is the manifest's required: block — what the outside world must
// provide for the project's targets to run. A base key so future
// requirement kinds (services, files, …) slot in without a schema break.
type Required struct {
	// Env lists environment variables that must be present (shell or
	// dotenv) before any of the project's targets run.
	Env []RequiredEnv `json:"env,omitempty" yaml:"env,omitempty"`
}

// IsZero lets yaml.v3 omit an empty required: block on Save.
func (r Required) IsZero() bool { return len(r.Env) == 0 }

// UnmarshalYAML decodes the required: block and rejects duplicate env var
// names.
func (r *Required) UnmarshalYAML(value *yaml.Node) error {
	var raw struct {
		Env []RequiredEnv `yaml:"env"`
	}
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("required: %w", err)
	}
	seen := map[string]bool{}
	for _, e := range raw.Env {
		if seen[e.Name] {
			return fmt.Errorf("required: duplicate env var %q", e.Name)
		}
		seen[e.Name] = true
	}
	r.Env = raw.Env
	return nil
}

// RequiredEnv is one required environment variable: the bare string form
// ("- AIRFLOW_FERNET_KEY") and the described mapping form (name plus
// description) both decode into this type; an entry with no description
// marshals back as the bare form.
type RequiredEnv struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// UnmarshalYAML accepts either the bare name scalar or the described
// mapping form.
func (r *RequiredEnv) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		if value.Tag != "!!str" {
			return fmt.Errorf("required env entries must be variable names or name/description mappings, got %s", value.ShortTag())
		}
		r.Name = value.Value
		return nil
	}
	var raw struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description,omitempty"`
	}
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("required env entry: %w", err)
	}
	r.Name = raw.Name
	r.Description = raw.Description
	return nil
}

// MarshalYAML emits the bare string form when the entry carries no
// description, and the described mapping form otherwise.
func (r RequiredEnv) MarshalYAML() (any, error) {
	if r.Description == "" {
		return r.Name, nil
	}
	return struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description,omitempty"`
	}{
		Name:        r.Name,
		Description: r.Description,
	}, nil
}

// Include is one entry of the include map: a type ref plus overrides scoped
// to that include. The sugar string form ("changelog:
// changelog/git-cliff/repo@1") and the explicit mapping form both decode
// into this type; an entry with no params and no environment marshals back
// as the sugar string.
type Include struct {
	Type        typeref.TypeRef   `json:"type" yaml:"type"`
	Params      map[string]string `json:"params,omitempty" yaml:"params,omitempty"`
	Environment map[string]string `json:"environment,omitempty" yaml:"environment,omitempty"`
}

// UnmarshalYAML accepts either the sugar scalar form (a bare type ref) or
// the explicit mapping form (type plus scoped params/environment).
func (in *Include) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		if value.Tag != "!!str" {
			return fmt.Errorf("include must be a type ref or a mapping, got %s", value.ShortTag())
		}
		ref, err := typeref.Parse(value.Value)
		if err != nil {
			return err
		}
		in.Type = ref
		return nil
	}
	var raw struct {
		Type        string            `yaml:"type"`
		Params      map[string]string `yaml:"params,omitempty"`
		Environment map[string]string `yaml:"environment,omitempty"`
	}
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("include: %w", err)
	}
	ref, err := typeref.Parse(raw.Type)
	if err != nil {
		return err
	}
	in.Type = ref
	in.Params = raw.Params
	in.Environment = raw.Environment
	return nil
}

// MarshalYAML emits the sugar scalar form when the include carries no
// params and no environment, and the explicit mapping form otherwise.
func (in Include) MarshalYAML() (any, error) {
	if len(in.Params) == 0 && len(in.Environment) == 0 {
		return in.Type.String(), nil
	}
	return struct {
		Type        string            `yaml:"type"`
		Params      map[string]string `yaml:"params,omitempty"`
		Environment map[string]string `yaml:"environment,omitempty"`
	}{
		Type:        in.Type.String(),
		Params:      in.Params,
		Environment: in.Environment,
	}, nil
}

// Dependency is one entry of depends_on. The sugar string form and the
// explicit mapping form both decode into this single type; Targets and
// Before always hold at least one entry (defaulting to [build]). The
// explicit form names either a project (a namespaced <namespace>/<name>
// ref) or a repo attachment (the repo key carries a repo_targets alias) —
// exactly one of Project/Repo is set.
type Dependency struct {
	Project string   `json:"project,omitempty" yaml:"project,omitempty"`
	Repo    string   `json:"repo,omitempty" yaml:"repo,omitempty"`
	Targets []string `json:"targets,omitempty" yaml:"targets,omitempty"`
	Before  []string `json:"before,omitempty" yaml:"before,omitempty"`
}

// Name is the dependency's address in the execution graph: the namespaced
// project ref, or the repo_targets alias prefixed with the reserved repo
// namespace for a repo attachment (attachment synthetic projects carry the
// "repo" namespace, so both resolve through the same project map).
func (d Dependency) Name() string {
	if d.Repo != "" {
		return "repo/" + d.Repo
	}
	return d.Project
}

// UnmarshalYAML accepts either the sugar scalar form ("- libs/auth") or the
// explicit mapping form ("- project: libs/auth\n  targets: [test]" or
// "- repo: schemas\n  targets: [sync]").
func (d *Dependency) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		if value.Tag != "!!str" {
			return fmt.Errorf("dependency must be a project name or a mapping, got %s", value.ShortTag())
		}
		d.Project = value.Value
		d.Targets = []string{defaultTarget}
		d.Before = []string{defaultTarget}
		return nil
	}
	var raw struct {
		Project string   `yaml:"project"`
		Repo    string   `yaml:"repo"`
		Targets []string `yaml:"targets,omitempty"`
		Before  []string `yaml:"before,omitempty"`
	}
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("dependency on %q: %w", raw.Project, err)
	}
	if raw.Project != "" && raw.Repo != "" {
		return fmt.Errorf("dependency must name either project or repo, not both (got project %q and repo %q)", raw.Project, raw.Repo)
	}
	if raw.Project == "" && raw.Repo == "" {
		return fmt.Errorf("dependency must name a project or a repo attachment")
	}
	d.Project = raw.Project
	d.Repo = raw.Repo
	d.Targets = raw.Targets
	if len(d.Targets) == 0 {
		d.Targets = []string{defaultTarget}
	}
	d.Before = raw.Before
	if len(d.Before) == 0 {
		d.Before = []string{defaultTarget}
	}
	return nil
}

// MarshalYAML emits the sugar scalar form when the dependency carries the
// defaults, and the explicit mapping form otherwise. Repo dependencies are
// never sugar: they always marshal as the explicit repo mapping.
func (d Dependency) MarshalYAML() (any, error) {
	if d.Repo == "" && d.isSugar() {
		return d.Project, nil
	}
	if d.Repo != "" {
		return struct {
			Repo    string   `yaml:"repo"`
			Targets []string `yaml:"targets,omitempty"`
			Before  []string `yaml:"before,omitempty"`
		}{
			Repo:    d.Repo,
			Targets: d.Targets,
			Before:  d.Before,
		}, nil
	}
	return struct {
		Project string   `yaml:"project"`
		Targets []string `yaml:"targets,omitempty"`
		Before  []string `yaml:"before,omitempty"`
	}{
		Project: d.Project,
		Targets: d.Targets,
		Before:  d.Before,
	}, nil
}

// isSugar reports whether the dependency carries the defaults (a nil or
// [build] list means [build], per the schema), in which case the compact
// scalar form is used.
func (d Dependency) isSugar() bool {
	return isDefaultTargets(d.Targets) && isDefaultTargets(d.Before)
}

func isDefaultTargets(ts []string) bool {
	return len(ts) == 0 || (len(ts) == 1 && ts[0] == defaultTarget)
}

// TypeRefs is the manifest's type field: the project-type ref(s) a project
// is built from. The sugar scalar form ("type: python/astral/lib@1") and the
// array form both decode into this slice, each entry parsed by typeref.Parse
// so a bad ref errors with the smith.yml path (via Load). A single ref
// marshals back as the scalar form, so a loaded manifest normalizes the
// one-element array to sugar on Save; several refs marshal as a sequence.
type TypeRefs []typeref.TypeRef

// UnmarshalYAML accepts either one type-ref scalar or a sequence of refs.
func (r *TypeRefs) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != "!!str" {
			return fmt.Errorf("type must be a type ref or a list of type refs, got %s", value.ShortTag())
		}
		ref, err := typeref.Parse(value.Value)
		if err != nil {
			return err
		}
		*r = TypeRefs{ref}
		return nil
	case yaml.SequenceNode:
		refs := make(TypeRefs, 0, len(value.Content))
		for _, item := range value.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
				return fmt.Errorf("type entries must be type ref strings, got %s", item.ShortTag())
			}
			ref, err := typeref.Parse(item.Value)
			if err != nil {
				return err
			}
			refs = append(refs, ref)
		}
		*r = refs
		return nil
	default:
		return fmt.Errorf("type must be a type ref or a list of type refs, got %s", value.ShortTag())
	}
}

// MarshalYAML emits the sugar scalar form for a single ref and a sequence
// for several.
func (r TypeRefs) MarshalYAML() (any, error) {
	if len(r) == 1 {
		return r[0].String(), nil
	}
	refs := make([]string, len(r))
	for i, ref := range r {
		refs[i] = ref.String()
	}
	return refs, nil
}

// String joins the refs as "name@version", comma-separated, in declaration
// order.
func (r TypeRefs) String() string {
	parts := make([]string, len(r))
	for i, ref := range r {
		parts[i] = ref.String()
	}
	return strings.Join(parts, ", ")
}

// Load reads path, parses it, validates it against the embedded
// project-manifest schema and returns the typed manifest. The parsed
// document is retained so a later Save preserves comments.
func Load(path string) (*Manifest, error) {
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
	var m Manifest
	if err := node.Decode(&m); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", path, err)
	}
	m.node = &node
	return &m, nil
}

// Save renders m with Marshal and writes it to path.
func Save(path string, m *Manifest) error {
	data, err := Marshal(m)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// Marshal renders m as YAML. If m came from Load, comments from the original
// file are carried over; fields added since Load have none.
func Marshal(m *Manifest) ([]byte, error) {
	doc, err := encodeDocument(m)
	if err != nil {
		return nil, err
	}
	if m.node != nil {
		mergeComments(doc, m.node)
	}
	return render(doc)
}

// encodeDocument marshals v into a yaml document node.
func encodeDocument(v any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, fmt.Errorf("encoding manifest: %w", err)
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
		return nil, fmt.Errorf("encoding manifest: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encoding manifest: %w", err)
	}
	return buf.Bytes(), nil
}

// validateNode decodes the document into a generic value and validates it
// against the project-manifest schema, attributing failures to path.
func validateNode(path string, node *yaml.Node) error {
	var doc any
	if err := node.Decode(&doc); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	if err := validate.Validate(validate.ProjectManifest, doc); err != nil {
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
