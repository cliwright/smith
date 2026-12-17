package sync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/ingot"
	"github.com/cliwright/smith/internal/typeref"
)

func TestRawBase(t *testing.T) {
	tests := []struct {
		gitURL  string
		want    string
		wantErr bool
	}{
		{
			gitURL: "https://github.com/cliwright/smith-project-types",
			want:   "https://raw.githubusercontent.com/cliwright/smith-project-types/main",
		},
		{
			gitURL:  "https://gitlab.com/cliwright/types",
			wantErr: true,
		},
		{
			gitURL:  "https://example.com/cliwright/types",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		got, err := RawBase(tt.gitURL)
		if tt.wantErr {
			if err == nil {
				t.Errorf("RawBase(%q) = %q, want error", tt.gitURL, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("RawBase(%q): %v", tt.gitURL, err)
			continue
		}
		if got != tt.want {
			t.Errorf("RawBase(%q) = %q, want %q", tt.gitURL, got, tt.want)
		}
	}
}

// packForTest builds an ingot holding the given slash-relative files.
func packForTest(t *testing.T, files map[string]string) []byte {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := ingot.Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// serveIngot registers an ingot and its sha256 sidecar at the registry path
// <name>/<flat-name>@v<N>.ingot (the shelf).
func serveIngot(t *testing.T, mux *http.ServeMux, name string, version int, ingotBytes []byte) string {
	t.Helper()
	base := fmt.Sprintf("/%s/%s", name, ingot.FileName(name, version))
	mux.HandleFunc(base, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(ingotBytes)
	})
	sidecar := fmt.Sprintf("%s  %s\n", strings.TrimPrefix(ingot.Hash(ingotBytes), "sha256:"), ingot.FileName(name, version))
	mux.HandleFunc(base+".sha256", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, sidecar)
	})
	return base
}

func mustRef(t *testing.T, s string) typeref.TypeRef {
	t.Helper()
	ref, err := typeref.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestFetchProjectTypeVersion(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/go/std/tool/project-type.json", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"name":"go/std/tool","version":2}`)
		})
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		n, err := FetchProjectTypeVersion(context.Background(), server.Client(), server.URL, "go/std/tool")
		if err != nil {
			t.Fatalf("FetchProjectTypeVersion: %v", err)
		}
		if n != 2 {
			t.Errorf("version = %d, want 2", n)
		}
	})

	t.Run("missing is ErrNotFound", func(t *testing.T) {
		server := httptest.NewServer(http.NewServeMux())
		t.Cleanup(server.Close)

		_, err := FetchProjectTypeVersion(context.Background(), server.Client(), server.URL, "go/std/tool")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("error = %v, want ErrNotFound wrap", err)
		}
	})

	t.Run("malformed JSON is a hard error", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/go/std/tool/project-type.json", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{not json`)
		})
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		_, err := FetchProjectTypeVersion(context.Background(), server.Client(), server.URL, "go/std/tool")
		if err == nil || !strings.Contains(err.Error(), "malformed") {
			t.Fatalf("error = %v, want malformed", err)
		}
		if errors.Is(err, ErrNotFound) {
			t.Fatal("malformed JSON must not read as a miss")
		}
	})
}

func TestFetch(t *testing.T) {
	const content = `{"name":"python/astral/lib","version":1,"description":"x","tools":["python"],"targets":{"build":["true"]}}`
	ingotBytes := packForTest(t, map[string]string{"project-type.json": content})

	t.Run("happy path", func(t *testing.T) {
		mux := http.NewServeMux()
		serveIngot(t, mux, "python/astral/lib", 1, ingotBytes)
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		ft, err := Fetch(context.Background(), server.Client(), server.URL, mustRef(t, "python/astral/lib@1"))
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if string(ft.Content) != string(ingotBytes) {
			t.Errorf("Content = %d bytes, want the %d-byte ingot", len(ft.Content), len(ingotBytes))
		}
		if want := ingot.Hash(ingotBytes); ft.Hash != want {
			t.Errorf("Hash = %q, want %q", ft.Hash, want)
		}
	})

	t.Run("404 yields ErrNotFound", func(t *testing.T) {
		server := httptest.NewServer(http.NewServeMux())
		t.Cleanup(server.Close)

		_, err := Fetch(context.Background(), server.Client(), server.URL, mustRef(t, "python/astral/lib@1"))
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("Fetch error = %v, want ErrNotFound wrap", err)
		}
	})

	t.Run("sidecar drift is a hard error", func(t *testing.T) {
		base := fmt.Sprintf("/python/astral/lib/%s", ingot.FileName("python/astral/lib", 1))
		mux := http.NewServeMux()
		mux.HandleFunc(base, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(ingotBytes)
		})
		mux.HandleFunc(base+".sha256", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, "0000000000000000000000000000000000000000000000000000000000000000  %s\n", ingot.FileName("python/astral/lib", 1))
		})
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		_, err := Fetch(context.Background(), server.Client(), server.URL, mustRef(t, "python/astral/lib@1"))
		if err == nil || !strings.Contains(err.Error(), "sidecar mismatch") {
			t.Errorf("Fetch error = %v, want sidecar mismatch", err)
		}
	})

	t.Run("malformed sidecar", func(t *testing.T) {
		base := fmt.Sprintf("/python/astral/lib/%s", ingot.FileName("python/astral/lib", 1))
		mux := http.NewServeMux()
		mux.HandleFunc(base, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(ingotBytes)
		})
		mux.HandleFunc(base+".sha256", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, "not-a-sidecar\n")
		})
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		_, err := Fetch(context.Background(), server.Client(), server.URL, mustRef(t, "python/astral/lib@1"))
		if err == nil || !strings.Contains(err.Error(), "malformed") {
			t.Errorf("Fetch error = %v, want malformed sidecar", err)
		}
	})

	t.Run("non-200 is an error", func(t *testing.T) {
		mux := http.NewServeMux()
		base := fmt.Sprintf("/python/astral/lib/%s", ingot.FileName("python/astral/lib", 1))
		mux.HandleFunc(base, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		})
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		_, err := Fetch(context.Background(), server.Client(), server.URL, mustRef(t, "python/astral/lib@1"))
		if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Errorf("Fetch error = %v, want HTTP 500", err)
		}
	})
}

// writeLocalRegistry lays out a smelted type under a local registry root:
// <root>/<name>/v<N>/<flat>.ingot + .sha256 — the same layout "smith smelt"
// writes in-place and the sync CLI's types.path source reads.
func writeLocalRegistry(t *testing.T, name string, version int, ingotBytes []byte) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, ingot.FileName(name, version))
	if err := os.WriteFile(artifact, ingotBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := fmt.Sprintf("%s  %s\n",
		strings.TrimPrefix(ingot.Hash(ingotBytes), "sha256:"), ingot.FileName(name, version))
	if err := os.WriteFile(artifact+".sha256", []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestFetchLocal(t *testing.T) {
	const content = `{"name":"python/astral/lib","version":1,"description":"x","tools":["python"],"targets":{"build":["true"]}}`
	good := packForTest(t, map[string]string{"project-type.json": content})
	artifactPath := func(root string) string {
		return filepath.Join(root, "python", "astral", "lib", ingot.FileName("python/astral/lib", 1))
	}

	t.Run("ok", func(t *testing.T) {
		root := writeLocalRegistry(t, "python/astral/lib", 1, good)
		ft, err := FetchLocal(root, mustRef(t, "python/astral/lib@1"))
		if err != nil {
			t.Fatalf("FetchLocal: %v", err)
		}
		if ft.Hash != ingot.Hash(good) {
			t.Errorf("Hash = %q, want the artifact's hash %q", ft.Hash, ingot.Hash(good))
		}
	})

	t.Run("missing artifact is ErrNotFound", func(t *testing.T) {
		_, err := FetchLocal(t.TempDir(), mustRef(t, "python/astral/lib@1"))
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("missing sidecar is ErrNotFound", func(t *testing.T) {
		root := writeLocalRegistry(t, "python/astral/lib", 1, good)
		if err := os.Remove(artifactPath(root) + ".sha256"); err != nil {
			t.Fatal(err)
		}
		_, err := FetchLocal(root, mustRef(t, "python/astral/lib@1"))
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("artifact changed after smelting is a hard error", func(t *testing.T) {
		root := writeLocalRegistry(t, "python/astral/lib", 1, good)
		tampered := packForTest(t, map[string]string{"project-type.json": strings.Replace(content, `"description":"x"`, `"description":"y"`, 1)})
		if err := os.WriteFile(artifactPath(root), tampered, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := FetchLocal(root, mustRef(t, "python/astral/lib@1"))
		if err == nil || !strings.Contains(err.Error(), "sidecar mismatch") {
			t.Fatalf("err = %v, want sidecar mismatch", err)
		}
	})

	t.Run("malformed sidecar is a hard error", func(t *testing.T) {
		root := writeLocalRegistry(t, "python/astral/lib", 1, good)
		if err := os.WriteFile(artifactPath(root)+".sha256", []byte("garbage\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := FetchLocal(root, mustRef(t, "python/astral/lib@1"))
		if err == nil || !strings.Contains(err.Error(), "malformed") {
			t.Fatalf("err = %v, want malformed sidecar", err)
		}
	})
}

// serveIndexRegistry serves indexBody at /registry.json plus each of
// artifacts (path → bytes) — a static index registry for tests.
func serveIndexRegistry(t *testing.T, indexBody string, artifacts map[string][]byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, indexBody)
	})
	for path, content := range artifacts {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(content)
		})
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestFetchIndex(t *testing.T) {
	validBody := `{"version":1,"types":{"python/astral/lib":{"description":"x","versions":{"1":{"sha256":"` + strings.Repeat("a", 64) + `","url":"/a"}}}}}`

	t.Run("happy path", func(t *testing.T) {
		server := serveIndexRegistry(t, validBody, nil)
		idx, err := FetchIndex(context.Background(), server.Client(), server.URL+"/registry.json")
		if err != nil {
			t.Fatalf("FetchIndex: %v", err)
		}
		entry, err := idx.Lookup("python/astral/lib", 1)
		if err != nil {
			t.Fatalf("Lookup: %v", err)
		}
		if len(entry.SHA256) != 64 || entry.URL != "/a" {
			t.Errorf("entry = %+v", entry)
		}
	})

	t.Run("malformed JSON is a hard error, not ErrNotFound", func(t *testing.T) {
		server := serveIndexRegistry(t, "not json", nil)
		_, err := FetchIndex(context.Background(), server.Client(), server.URL+"/registry.json")
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("FetchIndex error = %v, want a hard malformed-JSON error", err)
		}
	})

	t.Run("wrong version is rejected", func(t *testing.T) {
		server := serveIndexRegistry(t, `{"version":2,"types":{}}`, nil)
		_, err := FetchIndex(context.Background(), server.Client(), server.URL+"/registry.json")
		if err == nil || !strings.Contains(err.Error(), "version 2") {
			t.Errorf("FetchIndex error = %v, want the version error", err)
		}
	})
}

func TestIndexLookup(t *testing.T) {
	idx := &RegistryIndex{Version: 1, Types: map[string]IndexType{
		"python/astral/lib": {
			Description: "x",
			Versions: map[string]IndexVersion{
				"1": {SHA256: strings.Repeat("a", 64), URL: "https://x/y.ingot"},
				"2": {SHA256: "not-hex", URL: "https://x/z.ingot"},
				"3": {SHA256: strings.Repeat("b", 64)},
			},
		},
	}}

	for _, tc := range []struct {
		name     string
		typeName string
		version  int
		want     string // error substring; "notfound" wants an ErrNotFound wrap
	}{
		{"unknown name", "go/std/tool", 1, "notfound"},
		{"unknown version", "python/astral/lib", 9, "notfound"},
		{"malformed sha256", "python/astral/lib", 2, "malformed"},
		{"missing URL", "python/astral/lib", 3, "no artifact URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := idx.Lookup(tc.typeName, tc.version)
			if err == nil {
				t.Fatalf("Lookup succeeded, want %q error", tc.want)
			}
			if tc.want == "notfound" {
				if !errors.Is(err, ErrNotFound) {
					t.Errorf("Lookup error = %v, want ErrNotFound wrap", err)
				}
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Lookup error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestFetchFromIndex(t *testing.T) {
	content := packForTest(t, map[string]string{"project-type.json": `{"name":"python/astral/lib","version":1,"description":"x","tools":["python"],"targets":{"build":["true"]}}`})
	hash := strings.TrimPrefix(ingot.Hash(content), "sha256:")

	t.Run("happy path", func(t *testing.T) {
		server := serveIndexRegistry(t, "", map[string][]byte{"/a": content})
		entry := &IndexVersion{SHA256: hash, URL: server.URL + "/a"}
		ft, err := FetchFromIndex(context.Background(), server.Client(), entry, mustRef(t, "python/astral/lib@1"))
		if err != nil {
			t.Fatalf("FetchFromIndex: %v", err)
		}
		if string(ft.Content) != string(content) {
			t.Errorf("Content mismatch")
		}
	})

	t.Run("hash mismatch is a hard error", func(t *testing.T) {
		server := serveIndexRegistry(t, "", map[string][]byte{"/a": content})
		entry := &IndexVersion{SHA256: strings.Repeat("0", 64), URL: server.URL + "/a"}
		_, err := FetchFromIndex(context.Background(), server.Client(), entry, mustRef(t, "python/astral/lib@1"))
		if err == nil || !strings.Contains(err.Error(), "index hash mismatch") {
			t.Errorf("FetchFromIndex error = %v, want the mismatch error", err)
		}
	})

	t.Run("artifact 404 is ErrNotFound", func(t *testing.T) {
		server := serveIndexRegistry(t, "", nil)
		entry := &IndexVersion{SHA256: hash, URL: server.URL + "/missing"}
		_, err := FetchFromIndex(context.Background(), server.Client(), entry, mustRef(t, "python/astral/lib@1"))
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("FetchFromIndex error = %v, want ErrNotFound wrap", err)
		}
	})
}
