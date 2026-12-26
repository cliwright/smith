package projecttype

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeType writes one project-type.json document to a temp dir for Load.
func writeType(t *testing.T, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "project-type.json")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A type's required.env decodes both entry forms into the typed Required:
// the bare name string and the described name/description object.
func TestLoadRequiredEnv(t *testing.T) {
	path := writeType(t, `{"name":"go/std/lib","version":1,"description":"x","tools":["go"],
		"targets":{"build":["go build ./..."]},
		"required":{"env":[
			"BAKE_GIT_SHA",
			{"name":"DEPLOY_TOKEN","description":"used by the deploy target"}]}}`)
	pt, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if pt.Required == nil || len(pt.Required.Env) != 2 {
		t.Fatalf("Required = %+v, want 2 entries", pt.Required)
	}
	if pt.Required.Env[0] != (RequiredEnv{Name: "BAKE_GIT_SHA"}) {
		t.Errorf("bare entry = %+v", pt.Required.Env[0])
	}
	if pt.Required.Env[1] != (RequiredEnv{Name: "DEPLOY_TOKEN", Description: "used by the deploy target"}) {
		t.Errorf("described entry = %+v", pt.Required.Env[1])
	}
}

// A type without a required block loads with Required nil, and Marshal does
// not invent an empty block on the way out.
func TestRequiredAbsentRoundTrip(t *testing.T) {
	pt, err := Load("testdata/project-type.json")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if pt.Required != nil {
		t.Fatalf("Required = %+v, want nil for a type without the block", pt.Required)
	}
	data, err := Marshal(pt)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), "required") {
		t.Errorf("marshaled type gained a required block:\n%s", data)
	}
}

// Required entries marshal back in the form they came in: bare when there
// is no description, described otherwise; the result loads back identically.
func TestMarshalRequiredForms(t *testing.T) {
	pt := &ProjectType{
		Name: "go/std/lib", Version: 1, Description: "x", Tools: []Tool{{Name: "go"}},
		Targets: map[string]Target{"build": {Steps: []string{"go build ./..."}}},
		Required: &Required{Env: []RequiredEnv{
			{Name: "BAKE_GIT_SHA"},
			{Name: "DEPLOY_TOKEN", Description: "used by the deploy target"},
		}},
	}
	data, err := Marshal(pt)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"BAKE_GIT_SHA"`) {
		t.Errorf("bare entry did not marshal as a string:\n%s", data)
	}
	if !strings.Contains(string(data), `"name": "DEPLOY_TOKEN"`) {
		t.Errorf("described entry did not marshal as an object:\n%s", data)
	}
	path := writeType(t, string(data))
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reloading marshalled type: %v", err)
	}
	if len(reloaded.Required.Env) != 2 || reloaded.Required.Env[1].Description != "used by the deploy target" {
		t.Errorf("round trip = %+v", reloaded.Required)
	}
}

// Load rejects malformed required blocks: duplicate names (parser), and the
// schema-enforced shapes (bad variable name, unknown inner key, over-long
// description).
func TestLoadRejectsBadRequired(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{
			name: "duplicate variable",
			doc:  `"required":{"env":["TOKEN",{"name":"TOKEN","description":"again"}]}`,
			want: "duplicate",
		},
		{
			name: "variable name must match the env pattern",
			doc:  `"required":{"env":["1BAD"]}`,
			want: "env",
		},
		{
			name: "described entry with unknown key",
			doc:  `"required":{"env":[{"name":"TOKEN","colour":"blue"}]}`,
			want: "colour",
		},
		{
			name: "description over 80 chars",
			doc:  `"required":{"env":[{"name":"TOKEN","description":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`,
			want: "description",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := `{"name":"go/std/lib","version":1,"description":"x","tools":["go"],` +
				`"targets":{"build":["go build ./..."]},` + tt.doc + `}`
			_, err := Load(writeType(t, doc))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Load error = %v, want substring %q", err, tt.want)
			}
		})
	}
}
