# Author a project template

A template is a jig directory that Smith can render into a new project or
type source tree. Templates are data: `text/template` files plus a
`jig.json` manifest. There are no hooks and no code execution during
rendering. Jig renders file and directory names and text file contents, and
copies binary files unchanged.

You can start one with `jig new <language>/<flavor>/<kind>`. That command
scaffolds the standalone layout described below.

## Two places a template can live

There are two layouts. Both keep `jig.json` inside the `{{.PROJECT_NAME}}`
directory.

### 1. Standalone `templates.path` layout

A local path registry can point `templates.path` at a jig templates
directory. Templates inside it sit at `<language>/<flavor>/<kind>/v<N>`:

```text
templates/
├── python/acme/lib/v1/
│   └── {{.PROJECT_NAME}}/
│       ├── jig.json
│       ├── smith.yml
│       ├── src/ …
│       └── tests/ …
└── python/acme/lib/v2/
    └── {{.PROJECT_NAME}}/
        └── …
```

The `v<N>` directory is the jig template version. `smith new --version N`
selects `v<N>`. Without `--version`, the highest `v<N>` renders.

### 2. Bundled `template/` layout (ships in an ingot)

Templates that ship with a type live in a `template/` directory directly
inside the type's source directory. There is no `v<N>` subdirectory:

```text
types/python/astral/lib/
├── project-type.json       # carries "version": 1 — the type version
├── template/
│   └── {{.PROJECT_NAME}}/
│       ├── jig.json
│       └── smith.yml
└── scripts/ …
```

`smith smelt` packs `template/` into the ingot and validates that it
renders with its manifest defaults. `smith new python/astral/lib` renders
it from the ingot. Here `--version N` selects the type's version `N` on the
shelf, not a `v<N>` directory.

During local authoring, `templates.path` beats both layouts. If no ingot
exists yet, `smith new` also falls back to the type's source `template/`
directory at its current version. Once an ingot exists, edit `template/`
and re-run `smith smelt` so your changes are packed.

## The `jig.json` manifest

`jig.json` declares the variables the template prompts for. It lives at
`{{.PROJECT_NAME}}/jig.json` — inside the skeleton directory:

```json
{
  "version": 1,
  "variables": {
    "PROJECT_NAME": {
      "default": "my-project",
      "prompt": "Project name",
      "pattern": "^[a-z][a-z0-9-]*$"
    }
  }
}
```

- `PROJECT_NAME` is reserved and required. Jig's manifest validator
  requires a declared `PROJECT_NAME` variable, and the skeleton directory
  name is `{{.PROJECT_NAME}}` (`jig.TemplateDirName`). Smith loads the
  manifest at `{{.PROJECT_NAME}}/jig.json`, so this layout is fixed.
- Every variable needs a `default`. An empty interactive answer keeps the
  default.
- `prompt` is the label shown when prompting. It defaults to the variable
  name.
- `pattern` is an optional regular expression (Go `regexp` / RE2 syntax)
  that values must match.
- `choices` can restrict a variable to a fixed list of values. Derived
  defaults can reference other variables — see `jig docs manifest` for the
  full manifest rules.

Rendering is strict. A template reference to an undeclared variable is a
hard error. A value that violates its `pattern` or `choices` is also a hard
error.

## The contract with Smith

1. **Rendering must produce a `smith.yml` for a project kind.** For the
   `type` kind, it must produce a `project-type.json` under `types/` that
   passes schema validation and the registry path check. For project
   kinds, `smith new` does not validate `smith.yml` at scaffold time; write
   a valid manifest. Keep `name` matching `^[a-z][a-z0-9-]*$` and `type` as
   a versioned ref such as `python/astral/lib@1`.
2. **Type refs in `smith.yml` use `@N`, type source paths do not.** A
   manifest references a type version with `python/astral/lib@1`. A type's
   source directory on disk is `<language>/<flavor>/<kind>/` with no `v<N>`
   segment; its version lives in `"version": N` inside `project-type.json`.
   Only standalone jig template directories use `v<N>` directory names.
3. **Flavor is part of the template name.** `docker/compose/image` and
   `docker/bake/image` are separate templates. Keep flavors separate rather
   than branching one template into two tools. Jig has conditional files
   (jig ADR 19), but two flavors are clearer as two templates.

## Test locally

Render straight from a standalone template directory with jig (note jig
looks for `{{.PROJECT_NAME}}/jig.json`):

```sh
jig check --template python/acme/lib --templates-dir /path/to/templates

jig render --template python/acme/lib \
  --templates-dir /path/to/templates \
  --output /tmp/out \
  --vars-file values.json
```

Or render through Smith by pointing a local registry at your templates
directory:

```yaml
registries:
  - name: dev
    types:     { path: types }
    templates: { path: templates }   # relative to the repo root
```

Then render non-interactively:

```sh
smith new python/acme/lib --vars-file values.json
```

`smith new` resolves local path registries before remote ones. It also
checks `templates.path` before ingots in the same registry. Your dev
template shadows the published one without a smelt.

## Publish

Bundled templates ship inside their type's ingot. Put the `template/`
directory inside the type's source directory, bump `"version"` in
`project-type.json`, and run:

```sh
smith smelt --type <language/flavor/kind>
```

Smelt checks that the packaged template renders with its default values.
Consumers' `smith new` then fetches the ingot and verifies its hash before
rendering.
