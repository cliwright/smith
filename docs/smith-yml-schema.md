# `smith.yml` schema reference

This page documents the exact JSON Schema contract for `smith.yml`, the
project manifest. The canonical schema is
[`schemas/project-manifest.schema.json`](https://github.com/cliwright/smith/blob/main/schemas/project-manifest.schema.json)
and is published at **`https://smith.cliwright.dev/schemas/project-manifest.v1.json`**
(matching its `$id`). Both use **JSON Schema Draft 2020-12**.

Smith validates every `smith.yml` against the embedded copy of this schema
at load — Smith never fetches a schema over the network. Schema validation
is followed by runtime checks (graph structure, type composition, target
existence) listed below. For concepts and examples, see
[The smith.yml manifest](smith-yml.md).

## Editor validation and autocomplete

Put a `yaml-language-server` modeline comment at the top of `smith.yml`.
YAML comments are not keys, so this works even though `$schema` is not an
allowed field:

```yaml
# yaml-language-server: $schema=https://smith.cliwright.dev/schemas/project-manifest.v1.json
version: 1
name: payments
type: python/astral/lib@1
```

Until your docs site has deployed the page above, or for offline use, point
the modeline at a local checkout of
`schemas/project-manifest.schema.json` or the raw GitHub URL
`https://raw.githubusercontent.com/cliwright/smith/main/schemas/project-manifest.schema.json`.

## Top-level shape

- **Object.** `additionalProperties: false` — any key not listed in the
  table below is rejected.
- **Required keys:** `version`, `name`, `type`. All other keys are optional.

| Key | JSON type | Constraints | Meaning |
|---|---|---|---|
| `version` | integer | must be `1` (`const: 1`) | File-format version. |
| `name` | string | pattern `^[a-z][a-z0-9-]*$`, `minLength: 1` | Project name. Unique within its namespace; canonical ref is `<namespace>/<name>`. |
| `description` | string | `minLength: 1` | One-line purpose statement shown by `smith list <ns>`. |
| `help` | string | `minLength: 1` | Markdown shown first in `smith help <ns> <name>`, before the generated summary and type docs. |
| `type` | string or array | see [`type`](#type) | Main type ref (`language/flavor/kind@version`) or deprecated list of refs. |
| `depends_on` | array | items `oneOf` three forms | Cross-project and attachment prerequisites. |
| `include` | object | key pattern `^[a-z][a-z0-9-]*$` | Attached capability types by namespace. |
| `exclude` | array | `minItems: 1`, `uniqueItems: true` | Targets from the composed types that this project does not get. |
| `cache` | object | key pattern = target pattern, values `boolean` | Per-target dirty-cache overrides. |
| `params` | object | values must be `string` | Overrides for params declared by the type. |
| `environment` | object | values must be `string` | Environment values (Go templates) merged above type environment. |
| `dotenv` | boolean | — | Opt into project-level `dotenv/` loading. |
| `working_dir` | string | `enum`: `"project"`, `"repo"` | Step working directory override; omitted means inherit the type's setting. |
| `required` | object | `additionalProperties: false` | External requirements; currently only `env` (optional). |

Shared pattern strings used below:

- **Type ref:** `^[a-z][a-z0-9-]*(/[a-z][a-z0-9-]*){2}@[1-9][0-9]*$` — three
  lowercase dash segments separated by `/`, then `@` and a positive integer
  without leading zero (`@1`, not `@v1` or `@0`).
- **Target name:** `^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)?$` — lowercase
  letters, digits, dashes, with one optional dot segment (`env.get`,
  `changelog.build`). Note that dashes are allowed in target and project
  names, whereas param keys use underscores (`^[a-z][a-z0-9_]*$`).
- **Env var name:** `^[A-Za-z_][A-Za-z0-9_]*$` — uppercase or lowercase
  shell identifier (unlike target names, underscores are standard here).

### `type`

`oneOf` two forms:

1. **String:** a single type ref matching the type-ref pattern above
   (`python/astral/lib@1`).
2. **Array:** `minItems: 1`, `uniqueItems: true` (no duplicate refs), items
   matching the type-ref pattern. Multi-type array composition is
   **deprecated** in favor of one main `type` plus `include`.

### `depends_on`

Array of `oneOf` three item shapes:

1. **Sugar string** — pattern `^[a-z][a-z0-9-]*(/[a-z][a-z0-9-]*)?$`.
   The schema deliberately allows a bare name so Smith can emit a targeted
   migration error: at runtime project dependencies **must** be namespaced
   `<namespace>/<name>` (`libs/auth`), and bare names fail discovery. A
   sugar entry runs `build` before `build`.
2. **Project mapping** — object with `additionalProperties: false`,
   `required: ["project"]`:
   - `project` (string, required): pattern
     `^[a-z][a-z0-9-]*(/[a-z][a-z0-9-]*)?$` — must be a namespaced
     `<namespace>/<name>` ref at runtime.
   - `targets` (array): `minItems: 1`, `uniqueItems: true`, items matching
     the target pattern. Defaults to `["build"]` when omitted. Explicit
     `[]` fails `minItems`.
   - `before` (array): same rules and default as `targets`; targets on the
     current project that must wait for the dependency.
3. **Repo attachment mapping** — object with `additionalProperties: false`,
   `required: ["repo"]`:
   - `repo` (string, required): pattern `^[a-z][a-z0-9-]*$` — an alias from
     `repo_targets` in `.smith/repo.yml` (not `<namespace>/<name>`).
   - `targets` and `before`: same rules and defaults as above.

Because `oneOf` branches are closed objects (`additionalProperties: false`),
a mapping with both `project` and `repo` fails validation.

### `include`

Object whose keys (`propertyNames`) match `^[a-z][a-z0-9-]*$` and whose
values are `oneOf`:

1. **Sugar string:** type ref pattern (`changelog/git-cliff/repo@1`).
2. **Explicit object:** `additionalProperties: false`,
   `required: ["type"]`:
   - `type` (string, required): type ref pattern.
   - `params` (object): values `string` — overrides for params the included
     type declares, scoped to this include.
   - `environment` (object): values `string` — extra environment variables
     above the included type's environment and below the manifest's.

### `exclude` and `cache`

- **`exclude`:** non-empty array (`minItems: 1`) of unique (`uniqueItems: true`)
  strings matching the target pattern. Plain names refer to main-type
  targets; `<namespace>.<target>` names refer to include targets.
- **`cache`:** object with `propertyNames` matching the target pattern and
  `boolean` values (`additionalProperties: {"type": "boolean"}`). Setting a
  target to `false` opts it out of skipping and recording; `true` is a
  no-op affirmation.

### `params` and `environment`

Both are objects whose values must all be `string`
(`additionalProperties: {"type": "string"}`). YAML values that decode to
non-string scalars (booleans, numbers, lists, nested maps) fail validation —
quote version-like strings (`"3.13"`). `params` keys are arbitrary in the
JSON Schema (`params` itself has no `propertyNames`), but at runtime every
key must be a param declared by the project's type (`^[a-z][a-z0-9_]*$` in
types).

### `required`

Object with `additionalProperties: false` and a single optional property
`env` (so `required: {}` passes schema, though omitting `required` is
idiomatic). `env` is an array with `minItems: 1` whose items are `oneOf`:

1. **Bare string:** `name` pattern `^[A-Za-z_][A-Za-z0-9_]*$` (e.g.
   `AIRFLOW_FERNET_KEY`).
2. **Described object:** `additionalProperties: false`,
   `required: ["name"]`:
   - `name` (string, required): env var pattern above.
   - `description` (string, optional): `maxLength: 80`.

## Runtime rules enforced beyond JSON Schema

Passing JSON Schema validation is necessary but not sufficient. At
discovery, resolution, and execution preparation Smith also enforces:

- **Namespace and uniqueness.** `name` must be unique within its directory's
  namespace (`libs/a` and `apps/a` coexist; two `libs/a` fail discovery).
  Namespace is derived from project location relative to declared roots,
  not from a manifest key.
- **Dependencies.** Project `depends_on` refs must be namespaced and match a
  discovered project (or `repo` an existing `repo_targets` alias);
  self-dependencies and dependency cycles are rejected at discovery.
  Referenced `targets` must exist on the dependency's types and `before`
  targets on this project's types at graph build. Duplicate project refs
  collapse to one graph edge.
- **Composition and `type` arrays.** Multi-type arrays must have disjoint
  target, param, and environment keys and agree on `working_dir` (unless
  overridden by manifest `working_dir`). Cross-type target `depends_on` is
  not allowed. A manifest `type` or `include` ref is validated against its
  installed `project-type.json`.
- **Includes.** Included types cannot declare `include` themselves
  (depth 1). An include namespace may not collide with a main type's dotted
  target prefix. `include.<ns>.params` may only set params declared by that
  included type; top-level `params` only set main-type params. Targets
  `exclude`d from a project cannot be run, listed, referenced by
  `depends_on`, or used as workflow targets.
- **`exclude` and `cache` targets.** Must be declared by the project's
  composed types. `exclude` cannot remove a target required via type
  wiring by a kept target or a manifest `before` entry; `cache` cannot name
  an `exclude`d target.
- **Params and environment templates.** Manifest `params` values render in
  phase A against computed `SMITH_*` template variables only — referencing
  another param or an unknown variable is a hard error. `params` and
  `environment` templates render with `missingkey=error` against merged
  params plus computed vars (`SMITH_REPO_ROOT`, `SMITH_PROJECT`,
  `SMITH_NAMESPACE`, `SMITH_PROJECT_DIR`, `SMITH_TYPE_DIR`, `SMITH_CLI_ARGS`).
  `SMITH_TARGET` and `SMITH_ENV` are runtime environment-only and are not
  template variables.
- **`working_dir` and dotenv preflight.** Only `project` or `repo` (never an
  arbitrary path). `required.env` variables must be provided by the process
  environment or dotenv layers — type and manifest `environment` blocks
  never satisfy a requirement; a set-but-empty variable counts as provided.

Raw schema URL for tooling:
`https://smith.cliwright.dev/schemas/project-manifest.v1.json`.
