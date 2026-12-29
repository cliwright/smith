# `project-type.json` schema reference

This page documents the exact JSON Schema contract for `project-type.json`,
the file that defines a project type inside a type source directory (and
inside its packed `.ingot`). The canonical schema is
[`schemas/project-type.schema.json`](https://github.com/cliwright/smith/blob/main/schemas/project-type.schema.json)
and is published at **`https://smith.cliwright.dev/schemas/project-type.v1.json`**
(matching its `$id`). Both use **JSON Schema Draft 2020-12**.

Smith validates every type against the embedded copy of this schema when
loading types (during `smith sync`, `smith smelt`, `smith new`, and run
setup) — Smith never fetches schema files over the network. For concepts,
caching behavior, and examples, see [Project types](project-types.md) and
[Author a project type](authoring-types.md).

## Editor validation and autocomplete

JSON has no comments, so associate `project-type.json` in your editor. For
VS Code (`.vscode/settings.json` or user `settings.json`):

```json
{
  "json.schemas": [
    {
      "fileMatch": ["**/project-type.json"],
      "url": "https://smith.cliwright.dev/schemas/project-type.v1.json"
    }
  ]
}
```

JetBrains IDEs: **Settings → Languages & Frameworks → Schemas and DTDs →
JSON Schema Mappings**, add the schema URL (or a local checkout of
`schemas/project-type.schema.json`) with file pattern `project-type.json`.
Do not add a `"$schema"` key to `project-type.json` — `$schema` is not an
allowed property in the schema and would fail `additionalProperties: false`.

## Top-level shape

- **Object.** `additionalProperties: false` — unknown keys are rejected.
- **Required keys:** `name`, `version`, `description`, `tools`, `targets`.
  `params`, `capabilities`, `working_dir`, `depends_on`, `environment`, and
  `required` are all optional.

| Key | JSON type | Constraints | Meaning |
|---|---|---|---|
| `name` | string | pattern `^[a-z][a-z0-9-]*(/[a-z][a-z0-9-]*){2}$` | Type name `language/flavor/kind` (no `@version` here). |
| `version` | integer | `minimum: 1` | Version number; the file is the source of truth (no version directory). |
| `description` | string | `minLength: 1` | One-line summary shown by `smith types` and `smith types --remote`. |
| `capabilities` | array | `uniqueItems: true`, enum items | Informational tags only. |
| `tools` | array | `minItems: 1`, `uniqueItems: true` | Tools needed on `PATH`; string or probe-object entries. |
| `working_dir` | string | `enum`: `"project"`, `"repo"`; default `"project"` | Default working directory for steps. |
| `targets` | object | `minProperties: 1`, key pattern below | The target definitions. |
| `depends_on` | object | key pattern below, array values | In-type target prerequisites. |
| `params` | object | key pattern `^[a-z][a-z0-9_]*$` | Declared parameters with required defaults. |
| `environment` | object | values must be `string` | Environment values (Go templates) for steps. |
| `required` | object | `additionalProperties: false` | External environment variables required for this type's steps. |

Shared pattern strings:

- **Target name key** (for `targets` and `depends_on` keys):
  `^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)?$` — one optional dot segment
  (`build`, `state.list`).
- **Param key** (for `params` keys):
  `^[a-z][a-z0-9_]*$` — lowercase letters, digits, **underscores** (dashes
  are not allowed in param keys, and uppercase `SMITH_*` names cannot
  collide with params).

### `capabilities`

Array with `uniqueItems: true` (an empty array is allowed) whose items must
be one of these exact enum strings:

`buildable`, `testable`, `lintable`, `formattable`, `runnable`,
`packageable`, `validatable`, `planable`, `applicable`, `deployable`.

Note the spelling `planable` (one `n`) — that is the exact string in the
schema. Capabilities are informational metadata and do not change what
targets exist or how they run.

### `tools`

Array with `minItems: 1` and `uniqueItems: true` of `oneOf`:

1. **Bare string:** `minLength: 1` — tool name; `smith doctor` probes
   `<name> --version`.
2. **Explicit probe object:** `additionalProperties: false`,
   `required: ["name"]`:
   - `name` (string, `minLength: 1`, required): tool name.
   - `command` (string, `minLength: 1`, optional): probe command, default
     `<name> --version`. Whitespace-split and run **without a shell**.
     When its first word differs from `name` (e.g. `uv run zensical
     --version`), `doctor` looks up that first word on `PATH` and treats a
     zero exit as proof the tool exists.
   - `version_pattern` (string, `minLength: 1`, optional): Go regex applied
     to probe output; the first capture group (or whole match if there are
     no groups) is reported as the version.

### `targets`

Object with `minProperties: 1`, `patternProperties` matching the target
name pattern above and `additionalProperties: false` — every key must be a
valid target name. Each value is `oneOf`:

1. **Bare steps array:**
   - Array with `minItems: 1`, items strings with `minLength: 1`.
   - Steps run sequentially via `sh -c`; the first non-zero exit fails the
     target and remaining steps do not run.
2. **Described target object:**
   - Object with `additionalProperties: false` and `required: ["steps"]`.
   - `steps` (array, required): `minItems: 1`, non-empty strings.
   - `description` (string, optional): `maxLength: 80` — short label shown
     as `name -- description` in `smith list <ns> <name>`.
   - `inputs` (array, optional): `minItems: 1`, non-empty string glob
     patterns (`**` supported, relative to project directory). Declaring
     `inputs` makes the target cacheable; omit `inputs` (do not pass `[]`,
     which fails `minItems`) for always-dirty targets.
   - `generates` (array, optional): `minItems: 1`, non-empty string glob
     patterns — output artifacts checked for presence and content hash on
     a cache hit. Omit when `inputs` is omitted or for targets without
     durable artifacts; keep disjoint from `inputs` so outputs never dirty
     inputs.

### `depends_on`

Object with `patternProperties` matching the target name pattern and
`additionalProperties: false` (keys must be target names). Each value is an
array with `minItems: 1` and `uniqueItems: true` of non-empty strings
(`minLength: 1` in schema). At runtime Smith validates that keys and
referenced targets are declared in this type's `targets` (no cross-type
wiring), with no self-references or cycles.

### `params`

Object with `patternProperties` matching `^[a-z][a-z0-9_]*$` and
`additionalProperties: false` — keys must match the param-key pattern.
Each value is an object with `additionalProperties: false`,
`required: ["default"]`:

- `default` (string, **required**): default value (any string, including
  `""`; omitted `default` is a schema error).
- `description` (string, optional): help text for the parameter.

### `environment` and `required`

- **`environment`:** object with string values
  (`additionalProperties: {"type": "string"}`).
- **`required`:** object with `additionalProperties: false` and one
  optional key `env` (same shape as the manifest's
  [`required.env`](smith-yml-schema.md#required)): array with
  `minItems: 1` of bare strings matching `^[A-Za-z_][A-Za-z0-9_]*$` or
  objects with `additionalProperties: false`, `required: ["name"]`,
  `name` matching the env pattern, and optional `description` with
  `maxLength: 80`.

## Runtime rules enforced beyond JSON Schema

- **Name ↔ directory rule.** The last three path segments of the type
  directory must equal `name` (`types/python/acme/lib/project-type.json`
  requires `"name": "python/acme/lib"`), enforced by `smith smelt` and
  checked by `smith new` on scaffolded types. There is **no** `v<N>`
  version directory: bumping `"version"` in `project-type.json` and
  smelting again is how a new version is published.
- **Template rendering (`missingkey=error`).** `steps` strings and
  `environment` values (and phase-B param usage) are Go templates over
  merged params plus computed variables: `SMITH_REPO_ROOT`, `SMITH_PROJECT`,
  `SMITH_NAMESPACE`, `SMITH_PROJECT_DIR`, `SMITH_TYPE_DIR`, and
  `SMITH_CLI_ARGS`. Unknown keys fail dry-render at load/`smith sync` time
  rather than mid-run. `SMITH_TARGET` and `SMITH_ENV` are exported to step
  processes but are **not** template variables.
- **Two-phase param merge.** Type `default` values merge across main types
  in declaration order; manifest `params` override them. Manifest param
  values render first against computed `SMITH_*` vars only — they cannot
  reference other params. Template references inside include-owned targets
  render in that include's own param scope.
- **Packaging contents.** `smith smelt` packs `project-type.json` plus any
  `scripts/`, `help/`, and `template/` directories into the reproducible
  `.ingot` archive; sidecars, metadata capsules, and older `.ingot` files
  are never packed. Packaging does not change schema rules for bundled
  scripts or help pages (plain files on disk).
- **Workflow and manifest references to type targets.** Once loaded, this
  type's target names are the vocabulary used to validate manifest
  `exclude` / `cache` entries, `depends_on` `targets`/`before` references,
  and workflow steps. A target without `inputs` (or opted out via manifest
  `cache: {target: false}`) is never skipped by dirty caching.

Raw schema URL for tooling:
`https://smith.cliwright.dev/schemas/project-type.v1.json`.

Other published Smith schemas (same Draft 2020-12 base):

- `repo.yml` — `https://smith.cliwright.dev/schemas/repo-config.v1.json`
- `workflows/*.yml` — `https://smith.cliwright.dev/schemas/workflow.v1.json`
- `.smith/lock.json` — `https://smith.cliwright.dev/schemas/lock.v1.json`
