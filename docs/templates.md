# Project templates

Templates scaffold new projects. `smith new` renders a
[jig](https://github.com/cliwright/jig) template — an inert directory of
`text/template` files plus a `jig.json` manifest, no hooks and no code
execution — and the rendered project lands in your repo with a ready
`smith.yml`. Templates answer the question "what files does a project of
this kind start with?"; types answer "how do I build it?".

## Creating a project

```sh
smith new python/std/lib
```

- `<language>/<flavor>/<kind>` names the template, matching the registry
  layout of types. Kinds map to project roots: `lib` → `libs`,
  `service` → `services`, `image` → `images`, `infra` → `infra`,
  `tool` → `tools`.
- `--version N` picks the template version (`v1`, `v2`, …); the default is
  the latest. Templates are versioned exactly like types.
- Smith prompts for the template's declared variables in your terminal.
  `--vars-file values.json` renders non-interactively; `--var key=value`
  overrides individual values. Precedence: manifest defaults < vars-file <
  `--var` < interactive answers.
- If the kind's root is not in `workspace.project_roots` yet, Smith appends
  it, preserving your comments. The `type` kind is the exception: a type
  source tree is not a project, so `types/` is never added.

The template ships the project's `smith.yml` — name, type ref, and
sensible defaults. Edit it after scaffolding.

To scaffold a project type itself, scaffold the `type` kind:

```sh
smith new smith/std/type
```

This renders a type directory in registry layout under the `types/` root,
checks that the scaffolded `project-type.json` agrees with its position,
and prints the next step: `smith smelt --path …`. See
[Author a project type](authoring-types.md).

## Where templates live

Templates ship *inside ingots*: a type whose source directory carries a
`template/` tree packs it into the ingot at `smith smelt` time, and
`smith new` renders straight from the packaged artifact — the same bytes
`smith sync` would install. A registry whose types source is a `path` (a
local registry) may also carry a `templates.path`:

```yaml
registries:
  - name: local
    types:     { path: types }
    templates: { path: templates }
```

`templates.path` is resolved relative to the repo root. This is the escape
hatch for developing templates (and for bootstrapping type templates
themselves) before they ship in ingots. `templates.git` sources no longer
exist — remote registries have no templates section at all.

`smith new` walks local path registries first (an in-progress local type
must never be shadowed by the published one), then remote ones (index,
git) in declared order. Within a local registry the template comes from
the first of these that exists:

1. **`templates.path`** — the local authoring override.
2. **The smelted ingot** under `types.path` — fetched, verified against
   its checked-in `.sha256` sidecar, and unpacked to a temp directory.
   This is what you scaffolded with is what `smith sync` installs.
3. **The unsmelted source `template/`** directory under `types.path`, so
   the type-authoring loop works before the first smelt.

A remote registry renders from the published ingot, fetched and verified
exactly the way `smith sync` fetches types: an **index registry** resolves
the version in its catalog (the default `--version 0` selects the highest
published) and verifies the artifact against the catalog hash; a **git
registry** reads the current version from the published
`project-type.json` (main-is-truth) and verifies the ingot against its
`.sha256` sidecar.

A registry that provides none of these does not end the search; the
not-found error lists every source that was tried. Note the ingot wins
over the source tree: if you edit a packaged template, re-run
`smith smelt` or your edits are ignored.

## The contract for template authors

A template is a directory at `<language>/<flavor>/<kind>/v<N>` holding a
`{{.PROJECT_NAME}}/` skeleton with a `jig.json` manifest. Its only hard
contract with Smith: rendering it must produce a directory containing a
valid `smith.yml`. Everything else — source layout, tests, CI files — is
yours. See [Author a template](authoring-templates.md).
