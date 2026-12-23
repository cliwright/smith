package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadForTest(t *testing.T, yml string) (*Manifest, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "smith.yml")
	if err := os.WriteFile(path, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoadRequiredEnvBothForms(t *testing.T) {
	m, err := loadForTest(t, "version: 1\nname: alpha\ntype: mock/std/lib@1\n"+
		"required:\n  env:\n"+
		"    - AIRFLOW_FERNET_KEY\n"+
		"    - name: BAKE_GIT_SHA\n      description: used by the bake file for tagging\n")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []RequiredEnv{
		{Name: "AIRFLOW_FERNET_KEY"},
		{Name: "BAKE_GIT_SHA", Description: "used by the bake file for tagging"},
	}
	if len(m.Required.Env) != len(want) {
		t.Fatalf("Required.Env = %v, want %v", m.Required.Env, want)
	}
	for i, e := range want {
		if m.Required.Env[i] != e {
			t.Errorf("Required.Env[%d] = %+v, want %+v", i, m.Required.Env[i], e)
		}
	}
}

func TestLoadRequiredEnvRejectsDuplicates(t *testing.T) {
	_, err := loadForTest(t, "version: 1\nname: alpha\ntype: mock/std/lib@1\n"+
		"required:\n  env:\n    - TOKEN\n    - name: TOKEN\n")
	if err == nil || !strings.Contains(err.Error(), `duplicate env var "TOKEN"`) {
		t.Fatalf("error = %v, want the duplicate-name error", err)
	}
}

// Variable names follow the env-var pattern (schema-enforced) — note this is
// deliberately NOT the lowercase-only params pattern.
func TestLoadRequiredEnvNameValidation(t *testing.T) {
	for name, ok := range map[string]bool{
		"TOKEN":   true,
		"_TOKEN":  true,
		"T0K3N":   true,
		"1TOKEN":  false,
		"NO-DASH": false,
		"lower":   true, // legal, if unconventional
	} {
		_, err := loadForTest(t, "version: 1\nname: alpha\ntype: mock/std/lib@1\n"+
			"required:\n  env:\n    - "+name+"\n")
		if (err == nil) != ok {
			t.Errorf("name %q: err = %v, want ok = %v", name, err, ok)
		}
	}
}

func TestRequiredEnvMarshalRoundTrip(t *testing.T) {
	m, err := loadForTest(t, "version: 1\nname: alpha\ntype: mock/std/lib@1\n"+
		"required:\n  env:\n"+
		"    - AIRFLOW_FERNET_KEY\n"+
		"    - name: BAKE_GIT_SHA\n      description: used by the bake file\n")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	data, err := Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	// The bare entry stays bare; the described entry stays a mapping.
	if !strings.Contains(string(data), "- AIRFLOW_FERNET_KEY") {
		t.Errorf("marshaled manifest lost the bare form:\n%s", data)
	}
	if !strings.Contains(string(data), "name: BAKE_GIT_SHA") {
		t.Errorf("marshaled manifest lost the described form:\n%s", data)
	}
}

// An empty required: block must not appear when a manifest without one is
// re-saved (IsZero drives the yaml omitempty).
func TestRequiredEnvEmptyOmitted(t *testing.T) {
	m, err := loadForTest(t, "version: 1\nname: alpha\ntype: mock/std/lib@1\n")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	data, err := Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), "required") {
		t.Errorf("marshaled manifest gained an empty required block:\n%s", data)
	}
}
