// Package workflow loads Smith workflow files: named, ordered sets of
// cross-component target runs living as arbitrary-named *.yml directly
// inside the repo's reserved workflows/ directory.
//
// A workflow has no behavior of its own. Each of its targets is an ordered
// list of steps, and a step maps one namespaced project reference
// (<namespace>/<name>) to the targets run there, in listed order. Ordering
// WITHIN each step — and every prerequisite it pulls in — still comes from
// the ordinary targetrun closure (type-level and manifest depends_on,
// deduped): a workflow names WHAT runs together and in what sequence; the
// graph decides the rest.
package workflow

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/cliwright/smith/internal/validate"
)

// Workflow is the typed view of one workflows/*.yml file.
type Workflow struct {
	Version     int               `json:"version" yaml:"version"`
	Name        string            `json:"name" yaml:"name"`
	Description string            `json:"description,omitempty" yaml:"description,omitempty"`
	Targets     map[string][]Step `json:"targets" yaml:"targets"`
}

// Step is one entry of a workflow target: the namespaced project reference
// and the targets run there, in listed order.
type Step struct {
	Project string   `json:"project" yaml:"project"`
	Targets []string `json:"targets" yaml:"targets"`
}

// UnmarshalYAML decodes the single-key mapping form: "- libs/apples: [lint,
// test]".
func (s *Step) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.MappingNode || len(value.Content) != 2 {
		return fmt.Errorf("workflow step must be a single project: [targets] mapping")
	}
	var targets []string
	if err := value.Content[1].Decode(&targets); err != nil {
		return fmt.Errorf("workflow step %q: %w", value.Content[0].Value, err)
	}
	s.Project = value.Content[0].Value
	s.Targets = targets
	return nil
}

// TargetNames returns the workflow's target names, sorted.
func (w *Workflow) TargetNames() []string {
	names := make([]string, 0, len(w.Targets))
	for name := range w.Targets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Load reads path, parses it and validates it against the embedded workflow
// schema.
func Load(path string) (*Workflow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	var doc any
	if err := node.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", path, err)
	}
	if err := validate.Validate(validate.Workflow, doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var w Workflow
	if err := node.Decode(&w); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", path, err)
	}
	return &w, nil
}

// LoadDir loads every workflow file directly inside dir: top-level *.yml
// entries only. A missing dir means no workflows. Workflow names must be
// unique across the loaded set; every step must name a known project ref
// (projectRefs) and no project may appear twice within one workflow target.
// Returned workflows are sorted by name.
func LoadDir(dir string, projectRefs map[string]bool) ([]*Workflow, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", dir, err)
	}

	var workflows []*Workflow
	seen := map[string]string{} // workflow name -> file
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		w, err := Load(path)
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[w.Name]; dup {
			return nil, fmt.Errorf("%s: duplicate workflow name %q (also defined in %s)", path, w.Name, prev)
		}
		seen[w.Name] = path
		if err := validateSteps(path, w, projectRefs); err != nil {
			return nil, err
		}
		workflows = append(workflows, w)
	}
	sort.Slice(workflows, func(i, j int) bool { return workflows[i].Name < workflows[j].Name })
	return workflows, nil
}

// validateSteps checks every step names a known project ref, at most once
// per workflow target.
func validateSteps(path string, w *Workflow, projectRefs map[string]bool) error {
	for _, target := range w.TargetNames() {
		seen := map[string]bool{}
		for _, step := range w.Targets[target] {
			if !projectRefs[step.Project] {
				return fmt.Errorf("%s: workflow %q target %q names unknown project %q (no project with that ref in this repository)", path, w.Name, target, step.Project)
			}
			if seen[step.Project] {
				return fmt.Errorf("%s: workflow %q target %q lists project %q twice", path, w.Name, target, step.Project)
			}
			seen[step.Project] = true
		}
	}
	return nil
}
