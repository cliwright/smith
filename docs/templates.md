# Project templates

Templates scaffold new projects and project types. `smith new` renders a
[jig](https://github.com/cliwright/jig) template. A jig template is an
inert tree of `text/template` files plus a `jig.json` manifest. It has no
hooks and runs no code during rendering. The output lands in your
repository with a `smith.yml` from the template. Templates define what a
project starts with. Types define how a project builds and runs.

## Creating a project

Interactive (in a terminal):

```sh
smith new python/astral/lib
```

`python/astral/lib` ships in the default public registry seeded by
`smith init`. Run `smith types --remote` to see the templates your
configured registries currently offer.

Non-interactive (scripts and agents):

```sh
# values.json: a JSON object of string values, e.g.
# {"PROJECT_NAME": "payments", "PYTHON_PACKAGE": "payments"}
smith new python/astral/lib --vars-file values.json

# Or override single variables on top of a vars file (or defaults).
# Note: --var alone still prompts for other variables.
smith new python/astral/lib --vars-file values.json --var AUTHOR="Jane Doe"
```

Rules to know:

- `<language>/<flavor>/<kind>` names the template. Kinds map to project
  roots: `lib` → `libs`, `service` → `services`, `image` → `images`,
  `infra` → `infra`, `tool` → `tools`.
- **Only `--vars-file` disables prompting.** When you omit `--vars-file`,
  Smith prompts for every variable in `jig.json`, including variables
  preset with `--var`. Typed answers win over `--var` presets. On a
  non-terminal without `--vars-file`, prompting fails with an end-of-file
  error.
- `--vars-file` must be a JSON object whose values are all strings. Its
  variables override template defaults. `--var` overrides both. Pass
  `--vars-file` pointing to a file containing `{}` to accept all defaults
  without prompts.
- `--version N` selects a version: the jig `v<N>` directory for a
  `templates.path` source, or the type version on the shelf for a bundled
  template. The default (`0`) selects the latest or current version.
- If the kind's root is missing from `workspace.project_roots`, Smith
  appends it and preserves your comments. The `type` kind is the
  exception: a type source tree is not a project, so `types/` is never
  added.
- `smith new` does not run `smith sync` or `smith trust`. Run those after
  scaffolding so the project's type is installed, verified, and trusted.

The template ships the project's `smith.yml` — name, type ref, and
defaults. Edit it after scaffolding if needed.

## Scaffolding a project type

Use the `type` kind to scaffold a project type itself from the
`smith/std/type` template:

```sh
smith new smith/std/type

# Non-interactive: the template's project name is the type ref itself
# values.json: {"PROJECT_NAME": "python/acme/lib"}
smith new smith/std/type --vars-file values.json
```

`smith new` resolves `smith/std/type` from your configured registries like
any other template; your registry (or a local `templates.path`) must
provide that template. Until it ships in the default public registry, a
repo with only `smith init`'s default registry should hand-write
`types/<language>/<flavor>/<kind>/project-type.json` instead — it has no
boilerplate requirements beyond the schema.

This renders into the `types/` root, not into a project root. For a single
new `project-type.json`, Smith validates it against the schema and the
registry path rule, then prints:

```text
next: smith smelt --type <language/flavor/kind>
```

See [Author a project type](authoring-types.md).

## Where templates come from

Templates ship inside ingots. A type directory may contain a `template/`
tree; `smith smelt` packs it into the ingot. A local path registry may also
carry `templates.path`, a local jig templates directory:

```yaml
registries:
  - name: local
    types:     { path: types }
    templates: { path: templates }
```

`templates.path` resolves relative to the repository root. `templates.git`
and `templates.index` are not supported. Remote registries serve templates
only through their ingots.

For each registry in resolution order (local path registries first, then
index and git registries in list order), `smith new` checks sources in
this order and uses the first match:

1. **`templates.path`** — the local authoring override. Smith looks for
   `<templates.path>/<language>/<flavor>/<kind>/v<N>/` and picks `v<N>`
   with `jig.ResolveTemplate` (`--version N` or highest `v<N>`).
2. **The smelted ingot** under `types.path` — fetched, verified against
   its `.sha256` sidecar, and unpacked to a temporary directory. The
   render root is the ingot's `template/` directory. Its version is the
   type version: `--version N` selects the `vN` type shelf artifact.
3. **The unsmelted source `template/` directory** under `types.path` — used
   only when no ingot exists at that type's current version. `--version`
   cannot select an older version from an unsmelted source tree.

If a smelted ingot exists but has no `template/` directory, `smith new`
returns an error instead of falling back to the source `template/`. After
editing a bundled `template/`, run `smith smelt` again so the ingot holds
your changes. `templates.path` always wins over both, so local template
edits take effect without a smelt.

A remote registry renders from the published ingot, verified like
`smith sync`: an index registry resolves the version in its catalog and
verifies against the catalog hash. A git registry reads the current version
from the published `project-type.json` (unless `--version N` pins one) and
verifies against the `.sha256` sidecar.

A registry with none of these sources does not stop the search. If nothing
matches, the error lists every path or URL tried.

## Two template layouts

The two places templates come from have slightly different directory
layouts. Both keep `jig.json` inside the `{{.PROJECT_NAME}}/` skeleton
directory.

For `templates.path` (a standalone jig templates directory), there is a
`v<N>` version directory:

```text
<templates.path>/python/acme/lib/v1/{{.PROJECT_NAME}}/
├── jig.json
├── smith.yml
└── src/ …
```

For a type's bundled `template/` tree (in a source type directory or inside
a packed ingot), there is no `v<N>` directory because the type itself is
versioned:

```text
<types.path>/<language>/<flavor>/<kind>/template/{{.PROJECT_NAME}}/
├── jig.json
├── smith.yml
└── src/ …
```

The contract with Smith is the same for both: rendering must produce a
tree that contains a project `smith.yml` (or `project-type.json` for kind
`type`). Everything else — source layout, tests, CI files — is up to the
template. See [Author a template](authoring-templates.md).
