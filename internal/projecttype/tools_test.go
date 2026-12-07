package projecttype

import (
	"encoding/json"
	"testing"
)

// TestToolForms: tools decode from both the bare name string and the
// explicit object form (name + optional version probe), and marshal back
// preserving each form.
func TestToolForms(t *testing.T) {
	var tools []Tool
	err := json.Unmarshal([]byte(`["python", {"name": "go", "command": "go version", "version_pattern": "version go(\\S+)"}]`), &tools)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %v", tools)
	}
	if tools[0].Name != "python" || tools[0].Command != "" || tools[0].Pattern != "" {
		t.Errorf("bare tool = %+v", tools[0])
	}
	if tools[1].Name != "go" || tools[1].Command != "go version" || tools[1].Pattern != `version go(\S+)` {
		t.Errorf("explicit tool = %+v", tools[1])
	}

	data, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back []Tool
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back[1].Command != "go version" || back[1].Pattern != `version go(\S+)` {
		t.Errorf("roundtrip = %+v", back)
	}
	// The bare form marshals back as a plain string.
	var raw []any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("raw unmarshal: %v", err)
	}
	if s, ok := raw[0].(string); !ok || s != "python" {
		t.Errorf("bare tool did not marshal as a string: %v", raw[0])
	}
}

// TestToolNames flattens the typed list to names.
func TestToolNames(t *testing.T) {
	tools := []Tool{{Name: "go", Command: "go version"}, {Name: "docker"}}
	names := ToolNames(tools)
	if len(names) != 2 || names[0] != "go" || names[1] != "docker" {
		t.Errorf("ToolNames = %v", names)
	}
}
