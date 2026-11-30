package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cliwright/smith/internal/ingot"
)

// capturedPublish records what the fake registry saw: the auth header, the
// multipart fields, and the uploaded artifact.
type capturedPublish struct {
	authorization string
	fields        map[string]string
	fileName      string
	fileBytes     []byte
}

// fakeRegistry is an httptest server standing in for the registry publish
// endpoint; status and body control its answer.
type fakeRegistry struct {
	server   *httptest.Server
	captured *capturedPublish
	status   int
	body     string
}

func newFakeRegistry(t *testing.T, status int, body string) *fakeRegistry {
	t.Helper()
	f := &fakeRegistry{status: status, body: body}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.captured = &capturedPublish{authorization: r.Header.Get("Authorization"), fields: map[string]string{}}
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(part)
			if part.FormName() == "file" {
				f.captured.fileName = part.FileName()
				f.captured.fileBytes = data
			} else {
				f.captured.fields[part.FormName()] = string(data)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		fmt.Fprint(w, f.body)
	}))
	t.Cleanup(f.server.Close)
	return f
}

// writePublishRepo writes a repo root whose .smith/repo.yml carries one api
// registry pointing at base, plus the type tree under types/.
func writePublishRepo(t *testing.T, registriesYAML string) string {
	t.Helper()
	repo := t.TempDir()
	smithDir := filepath.Join(repo, ".smith")
	if err := os.MkdirAll(smithDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoYML := "version: 1\nname: mock\n" +
		"registries:\n" + registriesYAML +
		"workspace:\n  project_roots: [libs]\n"
	if err := os.WriteFile(filepath.Join(smithDir, "repo.yml"), []byte(repoYML), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func apiRegistryYAML(name, base, namespace string) string {
	return fmt.Sprintf("  - name: %s\n    types:\n      api: %s\n      namespace: %s\n", name, base, namespace)
}

const publishOKBody = `{"detail":"validated and released.","namespace":"cliwright","name":"python/astral/lib","artifact_type":"ingot","version":1,"sha256":"abc","size_bytes":1,"package":"new"}`

func TestPublishPostsIngotAndRefreshesArtifact(t *testing.T) {
	reg := newFakeRegistry(t, http.StatusOK, publishOKBody)
	repo := writePublishRepo(t, apiRegistryYAML("demo", reg.server.URL, "cliwright"))
	dir := writeRegistryTypeDir(t, repo, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
		"scripts/build.sh":  "#!/bin/sh\necho build\n",
	})
	t.Setenv("SMITH_TOKEN_DEMO", "cwt_testtoken")
	t.Chdir(repo)

	out, err := run(t, "publish", "--path", dir)
	if err != nil {
		t.Fatalf("publish: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "published cliwright/python/astral/lib@1") {
		t.Errorf("output missing the published summary:\n%s", out)
	}

	got := reg.captured
	if got == nil {
		t.Fatal("registry saw no request")
	}
	if got.authorization != "Bearer cwt_testtoken" {
		t.Errorf("Authorization = %q", got.authorization)
	}
	wantFields := map[string]string{
		"name":          "python/astral/lib",
		"artifact_type": "ingot",
		"version":       "1",
	}
	for k, want := range wantFields {
		if got.fields[k] != want {
			t.Errorf("field %s = %q, want %q", k, got.fields[k], want)
		}
	}
	shaField := got.fields["sha256"]
	if len(shaField) != 64 {
		t.Errorf("sha256 field = %q, want a 64-char hex digest", shaField)
	}
	if got.fileName != "python-astral-lib@v1.ingot" {
		t.Errorf("file name = %q", got.fileName)
	}
	if shaField != strings.TrimPrefix(ingot.Hash(got.fileBytes), "sha256:") {
		t.Errorf("sha256 field does not match the uploaded bytes")
	}

	// The local artifact + sidecar are refreshed from the same bytes.
	artifact := filepath.Join(dir, "python-astral-lib@v1.ingot")
	written, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatalf("artifact missing after publish: %v", err)
	}
	if string(written) != string(got.fileBytes) {
		t.Errorf("local artifact bytes differ from what was published")
	}
	if _, err := os.Stat(artifact + ".sha256"); err != nil {
		t.Errorf("sidecar missing after publish: %v", err)
	}
}

func TestPublishConflictIsAnImmutabilityError(t *testing.T) {
	reg := newFakeRegistry(t, http.StatusConflict, `{"detail":"cliwright/python/astral/lib@1 already published (versions are immutable)"}`)
	repo := writePublishRepo(t, apiRegistryYAML("demo", reg.server.URL, "cliwright"))
	dir := writeRegistryTypeDir(t, repo, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
	})
	t.Setenv("SMITH_TOKEN_DEMO", "cwt_testtoken")
	t.Chdir(repo)

	_, err := run(t, "publish", "--path", dir)
	if err == nil || !strings.Contains(err.Error(), "already published (versions are immutable)") {
		t.Fatalf("publish = %v, want the immutability error", err)
	}
	// A failed publish must not refresh the local artifact.
	if _, statErr := os.Stat(filepath.Join(dir, "python-astral-lib@v1.ingot")); !os.IsNotExist(statErr) {
		t.Errorf("artifact written despite the failed publish")
	}
}

func TestPublishSurfacesServerDetail(t *testing.T) {
	reg := newFakeRegistry(t, http.StatusBadRequest, `{"detail":"ingot failed validation","errors":["missing project-type.json","bad template"]}`)
	repo := writePublishRepo(t, apiRegistryYAML("demo", reg.server.URL, "cliwright"))
	dir := writeRegistryTypeDir(t, repo, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
	})
	t.Setenv("SMITH_TOKEN_DEMO", "cwt_testtoken")
	t.Chdir(repo)

	_, err := run(t, "publish", "--path", dir)
	if err == nil || !strings.Contains(err.Error(), "ingot failed validation") {
		t.Fatalf("publish = %v, want the server's detail", err)
	}
	if !strings.Contains(err.Error(), "missing project-type.json; bad template") {
		t.Errorf("publish = %v, want the server's errors list", err)
	}
}

func TestPublishRequiresToken(t *testing.T) {
	reg := newFakeRegistry(t, http.StatusOK, publishOKBody)
	repo := writePublishRepo(t, apiRegistryYAML("demo", reg.server.URL, "cliwright"))
	dir := writeRegistryTypeDir(t, repo, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
	})
	t.Chdir(repo)

	_, err := run(t, "publish", "--path", dir)
	if err == nil || !strings.Contains(err.Error(), "SMITH_TOKEN_DEMO") {
		t.Fatalf("publish = %v, want the missing-token error naming SMITH_TOKEN_DEMO", err)
	}
	if reg.captured != nil {
		t.Errorf("registry was contacted without a token")
	}
}

func TestPublishFallsBackToGenericToken(t *testing.T) {
	reg := newFakeRegistry(t, http.StatusOK, publishOKBody)
	repo := writePublishRepo(t, apiRegistryYAML("demo", reg.server.URL, "cliwright"))
	dir := writeRegistryTypeDir(t, repo, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
	})
	t.Setenv("SMITH_REGISTRY_TOKEN", "cwt_generic")
	t.Chdir(repo)

	if _, err := run(t, "publish", "--path", dir); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if reg.captured.authorization != "Bearer cwt_generic" {
		t.Errorf("Authorization = %q, want the generic token", reg.captured.authorization)
	}
}

func TestPublishRegistrySelection(t *testing.T) {
	dir := writeRegistryTypeDir(t, t.TempDir(), "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
	})
	t.Setenv("SMITH_REGISTRY_TOKEN", "cwt_generic")

	tests := []struct {
		name string
		regs string
		args []string
		want string // error substring; empty means success
	}{
		{
			name: "no api registry configured",
			regs: "  - name: cliwright\n    types: {git: https://example.com/types}\n",
			want: "no api registry configured",
		},
		{
			name: "named registry is not api",
			regs: "  - name: cliwright\n    types: {git: https://example.com/types}\n",
			args: []string{"--registry", "cliwright"},
			want: `registry "cliwright" is not an api registry`,
		},
		{
			name: "unknown registry name",
			regs: apiRegistryYAML("demo", "https://registry.example.com", "cliwright"),
			args: []string{"--registry", "nope"},
			want: `no registry named "nope"`,
		},
		{
			name: "multiple api registries need --registry",
			regs: apiRegistryYAML("demo", "https://registry.example.com", "cliwright") +
				apiRegistryYAML("other", "https://other.example.com", "cliwright"),
			want: "multiple api registries configured (demo, other)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := writePublishRepo(t, tt.regs)
			t.Chdir(repo)
			args := append([]string{"publish", "--path", dir}, tt.args...)
			_, err := run(t, args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("publish = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestPublishNamedRegistryWins(t *testing.T) {
	reg := newFakeRegistry(t, http.StatusOK, publishOKBody)
	repo := writePublishRepo(t,
		apiRegistryYAML("first", "https://first.example.com", "cliwright")+
			apiRegistryYAML("second", reg.server.URL, "cliwright"))
	dir := writeRegistryTypeDir(t, repo, "python/astral/lib", 1, map[string]string{
		"project-type.json": smeltTypeContent,
	})
	t.Setenv("SMITH_REGISTRY_TOKEN", "cwt_generic")
	t.Chdir(repo)

	out, err := run(t, "publish", "--path", dir, "--registry", "second")
	if err != nil {
		t.Fatalf("publish: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, `to registry "second"`) {
		t.Errorf("output names the wrong registry:\n%s", out)
	}
	if reg.captured == nil {
		t.Error("the named registry saw no request")
	}
}
