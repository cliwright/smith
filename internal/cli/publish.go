package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/cliwright/smith/internal/config"
	"github.com/cliwright/smith/internal/discovery"
	"github.com/cliwright/smith/internal/ingot"
)

// newPublishCmd is `smith publish` — smelt a type and push the ingot to a
// registry API (docs/specs/features/publish.md, slice 1).
func newPublishCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Publish a type to a registry API",
		Long: `Publish a type to a registry API.

--path names a registry-layout type version directory (same layout as
"smith smelt"). The type is validated and packed exactly as smelt would —
schema, registry-position invariants, a trial render of any packaged
template — then the ingot is POSTed to the registry's publish endpoint and,
on success, the local .ingot and .sha256 sidecar are refreshed.

The target registry is an api source in .smith/repo.yml:

  - name: cliwright-cloud
    types:
      api: https://registry.cliwright.dev
      namespace: cliwright

--registry picks one when several are configured; with exactly one it is
the default. Auth is a bearer token from the environment:
SMITH_TOKEN_<REGISTRY_NAME> (uppercased, non-alphanumerics as underscores)
first, then SMITH_REGISTRY_TOKEN. Create tokens in the registry's account
page with the "publish" scope.

Published versions are immutable: re-publishing name@N is refused by the
registry. Iterate on a local path registry; publish is a commitment.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := cmd.Flags().GetString("path")
			if err != nil {
				return err
			}
			if path == "" {
				return fmt.Errorf("smith publish: --path is required (the type version directory, e.g. python/astral/lib/v1)")
			}
			registry, err := cmd.Flags().GetString("registry")
			if err != nil {
				return err
			}
			return runPublish(cmd, path, registry)
		},
	}
	cmd.Flags().String("path", "",
		"type version directory to publish (registry layout: <language>/<flavor>/<kind>/v<N>)")
	cmd.Flags().String("registry", "",
		"api registry to publish to (default: the only api registry in .smith/repo.yml)")
	return cmd
}

func runPublish(cmd *cobra.Command, arg, registryName string) error {
	dir, err := filepath.Abs(arg)
	if err != nil {
		return fmt.Errorf("smith publish: %w", err)
	}
	pt, ingotBytes, _, err := smeltType(dir)
	if err != nil {
		return fmt.Errorf("smith publish: %w", err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("smith publish: %w", err)
	}
	repoRoot, err := discovery.FindRepoRoot(cwd)
	if err != nil {
		return err
	}
	cfg, err := config.Load(filepath.Join(repoRoot, cacheDirName, repoYMLName))
	if err != nil {
		return err
	}
	reg, err := pickAPIRegistry(cfg, registryName)
	if err != nil {
		return err
	}
	token, err := registryToken(reg.Name)
	if err != nil {
		return err
	}

	result, err := postIngot(cmd, reg, token, pt.Name, pt.Version, ingotBytes)
	if err != nil {
		return err
	}

	artifactName := ingot.FileName(pt.Name, pt.Version)
	artifact, sidecar, err := writeArtifact(dir, artifactName, ingotBytes)
	if err != nil {
		return fmt.Errorf("smith publish: %w", err)
	}

	out := stdout(cmd)
	fmt.Fprintf(out, "published %s/%s@%d to registry %q (%s) — sha256:%s, %d bytes\n",
		reg.Types.Namespace, pt.Name, pt.Version, reg.Name, reg.Types.API,
		result.SHA256, result.SizeBytes)
	fmt.Fprintf(out, "wrote %s\nwrote %s\n", artifact, sidecar)
	return nil
}

// pickAPIRegistry selects the api-sourced registry to publish to: the one
// named by --registry, or the only one configured.
func pickAPIRegistry(cfg *config.RepoConfig, name string) (*config.Registry, error) {
	var apis []*config.Registry
	for i := range cfg.Registries {
		if cfg.Registries[i].Types.API != "" {
			apis = append(apis, &cfg.Registries[i])
		}
	}
	if name != "" {
		for _, reg := range apis {
			if reg.Name == name {
				return reg, nil
			}
		}
		for i := range cfg.Registries {
			if cfg.Registries[i].Name == name {
				return nil, fmt.Errorf("smith publish: registry %q is not an api registry (its types source is git or path)", name)
			}
		}
		return nil, fmt.Errorf("smith publish: no registry named %q in .smith/repo.yml", name)
	}
	switch len(apis) {
	case 0:
		return nil, fmt.Errorf("smith publish: no api registry configured in .smith/repo.yml — add one with types: {api: <url>, namespace: <slug>}")
	case 1:
		return apis[0], nil
	}
	names := make([]string, len(apis))
	for i, reg := range apis {
		names[i] = reg.Name
	}
	return nil, fmt.Errorf("smith publish: multiple api registries configured (%s) — pick one with --registry", strings.Join(names, ", "))
}

// registryToken resolves the publish bearer token from the environment:
// SMITH_TOKEN_<REGISTRY_NAME> (registry name uppercased, non-alphanumerics
// as underscores) first, then the generic SMITH_REGISTRY_TOKEN.
func registryToken(regName string) (string, error) {
	envName := "SMITH_TOKEN_" + strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return '_'
	}, regName)
	if token := os.Getenv(envName); token != "" {
		return token, nil
	}
	if token := os.Getenv("SMITH_REGISTRY_TOKEN"); token != "" {
		return token, nil
	}
	return "", fmt.Errorf("smith publish: no API token — set %s (or SMITH_REGISTRY_TOKEN); create a token in the registry's account page with the 'publish' scope", envName)
}

// publishResult is the registry's success summary.
type publishResult struct {
	Detail    string `json:"detail"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// postIngot POSTs the packed ingot to the registry's publish endpoint:
// multipart fields name, artifact_type=ingot, version, sha256, and the
// artifact file, authenticated with the bearer token.
func postIngot(cmd *cobra.Command, reg *config.Registry, token, name string, version int, ingotBytes []byte) (*publishResult, error) {
	artifactName := ingot.FileName(name, version)
	hexHash := strings.TrimPrefix(ingot.Hash(ingotBytes), "sha256:")

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for field, value := range map[string]string{
		"name":          name,
		"artifact_type": "ingot",
		"version":       strconv.Itoa(version),
		"sha256":        hexHash,
	} {
		if err := w.WriteField(field, value); err != nil {
			return nil, fmt.Errorf("smith publish: building request: %w", err)
		}
	}
	fw, err := w.CreateFormFile("file", artifactName)
	if err != nil {
		return nil, fmt.Errorf("smith publish: building request: %w", err)
	}
	if _, err := fw.Write(ingotBytes); err != nil {
		return nil, fmt.Errorf("smith publish: building request: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("smith publish: building request: %w", err)
	}

	url := strings.TrimRight(reg.Types.API, "/") +
		"/api/v1/namespaces/" + reg.Types.Namespace + "/packages"
	req, err := http.NewRequestWithContext(cmd.Context(), http.MethodPost, url, &body)
	if err != nil {
		return nil, fmt.Errorf("smith publish: %w", err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("smith publish: POST %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("smith publish: reading response: %w", err)
	}

	if resp.StatusCode/100 != 2 {
		return nil, publishError(resp.StatusCode, respBody, reg, name, version)
	}
	var result publishResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("smith publish: unexpected response from registry: %w", err)
	}
	return &result, nil
}

// publishError renders a non-2xx registry response. The registry answers
// with {"detail": "…"}; a 409 is the immutability wall, not a failure of
// the request.
func publishError(status int, body []byte, reg *config.Registry, name string, version int) error {
	detail := strings.TrimSpace(string(body))
	var parsed struct {
		Detail string   `json:"detail"`
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Detail != "" {
		detail = parsed.Detail
		if len(parsed.Errors) > 0 {
			detail += ": " + strings.Join(parsed.Errors, "; ")
		}
	}
	if status == http.StatusConflict {
		return fmt.Errorf("smith publish: %s/%s@%d already published (versions are immutable) — bump the type's version to publish a change",
			reg.Types.Namespace, name, version)
	}
	return fmt.Errorf("smith publish: registry %q answered %s: %s",
		reg.Name, http.StatusText(status), detail)
}
