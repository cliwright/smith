# Project types

A project type is a named, versioned bundle of targets. It is the "how" of
a project: the shell commands that build, test, lint, and deploy it.
Types are plain data — one JSON file plus optional `scripts/` and `help/`
directories — which makes them easy to write, review, and share.

Smith ships no built-in types. You install them from
[registries](registries.md), or you write your own
([Author a project type](authoring-types.md)).

## Anatomy of the name

`language/flavor/kind@version`

- `python/astral/lib@1` — a Python library, Astral toolchain (uv, ruff),
  version 1.
- `docker/bake/image@1` — a container image built with docker bake.
- `tofu/std-whoiam/infra@1` — an OpenTofu module with a whoiam-flavored
  standard workflow.

The flavor segment is always present. Use `std` when the language has one
standard toolchain. Alternatives live in the flavor, not in the kind:
bake and compose images are two flavors of `docker/*/image`, so a project
picks one and every project still means the same thing by `image`.

## project-type.json

> Exact types, patterns, length limits, and validation rules — plus raw
> JSON Schema URLs for editor autocomplete — are in the
> [project-type.json schema reference](project-type-schema.md).

```json
{
  "name": "python/astral/lib",
  "version": 1,
  "description": "Python library managed with uv and ruff",
  "capabilities": ["buildable", "testable", "lintable"],
  "tools": ["uv"],
  "working_dir": "project",
  "targets": {
    "build": [
      "uv build"
    ],
    "test": {
      "description": "Run the unit tests",
      "steps": [
        "uv sync",
        "uv run pytest"
      ]
    },
    "lint": [
      "uv run ruff check ."
    ]
  },
  "depends_on": {
    "test": ["build"]
  },
  "params": {
    "python_version": {
      "default": "3.12",
      "description": "Python version for the venv"
    }
  },
  "environment": {
    "PYTHON_VERSION": "{{.python_version}}"
  }
}
```

Field by field:

| Field | Required | What it does |
|---|---|---|
| `name` | yes | `language/flavor/kind`. Must match the registry directory the type lives in. |
| `version` | yes | Integer, `1` or higher. The single source of truth for the version — bump it to publish a new release. |
| `description` | yes | One line, shown by `smith types` and target listings. |
| `capabilities` | no | Tags from a closed list (`buildable`, `testable`, `lintable`, `formattable`, `runnable`, `packageable`, `validatable`, `planable`, `applicable`, `deployable`). Informational today. |
| `tools` | yes | Executables the type's steps need. Checked by `smith doctor`; at least one. Each entry is a bare name (doctor probes `<name> --version`) or an object with `name`, an optional `command` override, and an optional `version_pattern` regex (first capture group, or whole match, is the reported version). When `command` starts with a different executable (`uv run zensical --version`), the probe itself is the existence check. |
| `working_dir` | no | `project` (default) or `repo` — where steps run. A manifest may override it. |
| `targets` | yes | At least one. Each target is a steps array, or an object with `description` (up to 80 chars), `steps`, `inputs`, and `generates`. |
| `depends_on` | no | Target wiring inside this type: `"test": ["build"]` runs `build` before `test`. Target names must exist in this type. |
| `params` | no | Parameters a project may set. Each has a required `default` and an optional `description`. |
| `environment` | no | Variables exported to steps. Values are templates. |
| `required` | no | What the outside world must provide for this type's targets to run — today `env`: variables the type's own steps always read, whatever the project. Same shape and semantics as the manifest's [`required`](smith-yml.md#required) (the two merge; a variable either declares is required). Keep project-specific needs in the manifest. |


A target's `description` shows up in `smith list <ns> <name>` as
`test -- Run the unit tests`, so keep it short and useful.

A target's `inputs` declares the files the target reads — glob patterns
relative to the project directory (`**` supported), e.g.
`["**/*.go", "go.mod", "go.sum"]`. Inputs are the basis of dirty caching:
their content is hashed into the target's cache key, so a run whose inputs
are unchanged since its last successful run is skipped (marked `(cached)`).
A target with no `inputs` is never cached — always dirty — so
side-effecting targets (deploy, publish, open) simply omit them. `--force`
(`-f`) bypasses the cache for a run; `smith clean` wipes `.smith/cache`.

A target's `generates` optionally declares the artifacts it produces (also
glob patterns relative to the project directory, even when
`working_dir: repo`), e.g. `["dist/app"]`. For targets with `generates`, a
cache hit also requires every `generates` pattern to still match at least
one file and their combined content hash to match what was recorded — so
deleting `dist/`, running `git clean`, or editing an output file triggers a
rebuild instead of a stale skip. Keep `generates` globs narrow and disjoint
from `inputs` (outputs matching `inputs` would dirty the target every run).
Targets without durable output artifacts (`test`, `lint`, …) omit
`generates` and skip on the closure hash alone. A project can opt individual
targets out of caching in `smith.yml` via `cache: {<target>: false}` (see
[smith.yml](smith-yml.md#cache)).
Details: `docs/specs/features/dirty-caching.md` in the cliwright repo.

## Templating

Step strings, `environment` values, and parameter defaults are Go
templates with the `{{.name}}` syntax:

- `{{.python_version}}` — a parameter.
- `{{.SMITH_REPO_ROOT}}`, `{{.SMITH_PROJECT}}`, `{{.SMITH_NAMESPACE}}`,
  `{{.SMITH_PROJECT_DIR}}`, `{{.SMITH_TYPE_DIR}}`, `{{.SMITH_CLI_ARGS}}` —
  computed variables. See
  [Environments](environments.md).

Rules that keep templates predictable:

- A reference to an unknown name is an error. Smith renders every type at
  load, so a broken template fails at `smith sync` time, not in the middle
  of a run.
- `SMITH_TARGET` and `SMITH_ENV` are never template variables; they only
  exist in the step's environment. A param key is always lowercase, so a
  param can never shadow a `SMITH_*` name.
- Manifest parameter values render in a first pass against the computed
  variables only; everything else renders in a second pass against merged
  params plus computed variables. A param cannot reference another param.

## Multi-type composition

A project may list several types (see
[The smith.yml manifest](smith-yml.md#multi-type-projects)). Types
compose when they are disjoint — one owns `build`, another owns `env.get`
— and Smith rejects a combination that collides: duplicate refs, two
types claiming the same target, parameter key, or environment key, or
disagreement on `working_dir`. Flavors exist so alternatives never have to
share a project.

The newer and preferred way to combine types is the manifest's
[`include:`](smith-yml.md#type-includes) key: the attached type's targets
are namespaced (`changelog.build`), so collision is impossible and each
type runs in its own parameter and environment scope. As a type author you
do nothing special — a type is includable as-is, and its internal
`depends_on` wiring prefixes along with its targets.

## Scripts and help pages

A type directory may ship more than the JSON file:

- `scripts/` — helpers the steps call as
  `{{.SMITH_TYPE_DIR}}/scripts/publish.sh`. Smith packs them into the
  artifact, so they travel with the type.
- `help/project.md`, `help/<target>.md` — markdown appended to the
  generated help for `smith help <ns> <name>` and
  `smith help <ns> <name> <target>`. Ship them; your users read help in
  the terminal, not in a wiki.
