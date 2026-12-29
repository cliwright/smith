package schemas_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/cliwright/smith/schemas"
)

func TestPublishedSchemasMatchEmbedded(t *testing.T) {
	names := []string{
		"lock", "project-manifest", "project-type", "repo-config", "workflow",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			embedded, err := schemas.FS.ReadFile(name + ".schema.json")
			if err != nil {
				t.Fatalf("read embedded schema: %v", err)
			}
			idName := name + ".v1.json"
			wantID := fmt.Sprintf("https://smith.cliwright.dev/schemas/%s", idName)

			var header struct {
				ID string `json:"$id"`
			}
			if err := json.Unmarshal(embedded, &header); err != nil {
				t.Fatalf("parse embedded schema: %v", err)
			}
			if header.ID != wantID {
				t.Errorf("embedded $id = %q, want %q", header.ID, wantID)
			}

			path := filepath.Join("..", "docs", "schemas", idName)
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("read published schema %s: %v", path, err)
				return
			}
			if !bytes.Equal(embedded, onDisk) {
				t.Errorf("%s differs from schemas/%s.schema.json — re-copy the schema file", path, name)
			}
		})
	}
}
