package projecttype

import (
	"encoding/json"
	"testing"
)

// TestTargetInputsRoundtrip: inputs decode from the described object form,
// marshal back when present, and never force the object form on bare targets.
func TestTargetInputsRoundtrip(t *testing.T) {
	var target Target
	err := json.Unmarshal([]byte(`{"description": "run tests", "steps": ["pytest"], "inputs": ["**/*.py", "uv.lock"]}`), &target)
	if err != nil {
		t.Fatalf("unmarshal described form: %v", err)
	}
	if len(target.Inputs) != 2 || target.Inputs[0] != "**/*.py" {
		t.Fatalf("inputs = %v", target.Inputs)
	}

	data, err := json.Marshal(target)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back Target
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if len(back.Inputs) != 2 || back.Steps[0] != "pytest" || back.Description != "run tests" {
		t.Errorf("roundtrip = %+v", back)
	}

	// A bare steps array stays bare when marshaled (no inputs, no description).
	bare := Target{Steps: []string{"pytest"}}
	data, err = json.Marshal(bare)
	if err != nil {
		t.Fatalf("marshal bare: %v", err)
	}
	if string(data) != `["pytest"]` {
		t.Errorf("bare marshal = %s, want [\"pytest\"]", data)
	}

	// Inputs alone (no description) still force the object form.
	withInputs := Target{Steps: []string{"pytest"}, Inputs: []string{"**/*.py"}}
	data, err = json.Marshal(withInputs)
	if err != nil {
		t.Fatalf("marshal with inputs: %v", err)
	}
	var back2 Target
	if err := json.Unmarshal(data, &back2); err != nil {
		t.Fatalf("re-unmarshal with inputs: %v", err)
	}
	if len(back2.Inputs) != 1 {
		t.Errorf("roundtrip inputs = %v", back2.Inputs)
	}
}

// TestTargetGeneratesRoundtrip: generates decodes and marshals with the
// described form, and forces the object form even without inputs/description.
func TestTargetGeneratesRoundtrip(t *testing.T) {
	var target Target
	err := json.Unmarshal([]byte(`{"steps": ["go build -o dist/app ."], "inputs": ["*.go"], "generates": ["dist/app"]}`), &target)
	if err != nil {
		t.Fatalf("unmarshal generates: %v", err)
	}
	if len(target.Generates) != 1 || target.Generates[0] != "dist/app" {
		t.Fatalf("Generates = %v", target.Generates)
	}
	data, err := json.Marshal(target)
	if err != nil {
		t.Fatalf("marshal generates: %v", err)
	}
	var back Target
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("re-unmarshal generates: %v", err)
	}
	if len(back.Generates) != 1 || back.Generates[0] != "dist/app" {
		t.Errorf("roundtrip Generates = %v", back.Generates)
	}

	onlyOut := Target{Steps: []string{"make"}, Generates: []string{"out/**"}}
	data, err = json.Marshal(onlyOut)
	if err != nil {
		t.Fatalf("marshal onlyOut: %v", err)
	}
	if string(data) == `["make"]` {
		t.Error("generates-only target marshaled to bare array")
	}

	// Unmarshaling a bare array over an existing described target resets extras.
	if err := json.Unmarshal([]byte(`["echo hi"]`), &back); err != nil {
		t.Fatal(err)
	}
	if back.Generates != nil || back.Inputs != nil || back.Description != "" {
		t.Errorf("bare unmarshal left stale extras: %+v", back)
	}
}
