# The smith.yml manifest

Every project has a `smith.yml`. It declares what the project is: its
name, its type or types, its dependencies on other projects, and its
values for the type's parameters. It never contains build commands. The
type owns the commands; the manifest supplies the data.

```yaml
version: 1
name: payments
type: python/astral/lib@1

depends_on:
  - libs/auth

params:
  python_version: "3.13"

environment:
  PACKAGE: payments
```

## Fields

> Exact types, patterns, length limits, and validation rules — plus raw
> JSON Schema URLs for editor autocomplete — are in the
> [smith.yml schema reference](smith-yml-schema.md).

| Field | Required | What it does |
|---|---|---|
| `version` | yes | Must be `1`. |
| `name` | yes | The project name. Unique within its namespace; the canonical reference is `<namespace>/<name>`. Matches `^[a-z][a-z0-9-]*$`. |
| `description` | no | One-line purpose statement — what the project is. Shown by `smith list <ns>` and the `smith help <ns> <name>` banner. |
| `help` | no | The project's own help text (markdown), shown by `smith help <ns> <name>` before the generated summary and the type's docs. |
| `type` | yes | One type ref (`python/astral/lib@1`) or a list of refs for a multi-type project (deprecated — prefer `include`). |
| `include` | no | Attached capability types under namespaces; targets become `<namespace>.<target>`. See [Type includes](#type-includes). |
| `depends_on` | no | Projects that must build before this one, as `<namespace>/<name>` refs. Sugar string or explicit mapping (below). |
| `exclude` | no | Targets from the composed type(s) this project does not get. See [Exclude](#exclude). |
| `cache` | no | Per-target dirty-cache overrides, e.g. `build: false` to always run `build` here. See [Cache](#cache). |
| `params` | no | Values for the type's parameters. Keys must exist on the type. |
| `environment` | no | Extra environment variables for this project's steps. Values are templates. |
| `dotenv` | no | `true` loads `dotenv/.env` and the selected overlay for this project. Off by default. |
| `working_dir` | no | `project` (default) or `repo`: where steps run. Overrides the type's setting. |

## The type ref

`language/flavor/kind@version`, version as a plain integer: `python/astral/lib@1`.
Refs use `@1`; on disk the installed directory uses `@v1`
(`.smith/types/python/astral/lib@v1/`).

## Dependencies

The sugar string names a project by its namespaced `<namespace>/<name>`
ref and means "its `build` runs before my `build`":

```yaml
depends_on:
  - libs/auth       # libs/auth:build before this:build
```

The explicit form names any target pair:

```yaml
depends_on:
  - project: libs/auth
    targets: [build, lint]   # run on libs/auth …
    before: [test]           # … before this project's test
```

A second explicit form names a **repo attachment** (a `repo_targets`
alias from `.smith/repo.yml`) instead of a project — the dependency runs
at the repo root:

```yaml
depends_on:
  - repo: schemas
    targets: [sync]          # run "smith run repo schemas sync" …
    before: [build]          # … before this project's build
```

Both lists default to `[build]`. Project dependencies must use the
namespaced `<namespace>/<name>` ref — bare names fail discovery with a
migration error. Refs must match discovered projects (or declared
`repo_targets` aliases for the repo form);
self-dependencies and dangling names fail discovery. Attachments are
dependency leaves: they never declare `depends_on` of their own.

## Exclude

A project gets every target its composed types declare — unless it
declines one:

```yaml
type: python/astral/lib@3
exclude: [publish]      # this library never publishes a wheel
```

An excluded target does not exist anywhere targets are named: `smith run
libs auth publish` fails with "no such target", lists and help omit it,
and a workflow or another project's `depends_on` naming it is a hard
error. Entries are full target refs — plain names for main-type targets,
`<namespace>.<target>` for include targets (to drop a whole include, drop
the `include` entry instead).

Two things are hard errors, because both would break the graph quietly:
excluding a target the composed types do not declare (a typo, or a stale
entry after a type bump), and excluding one a kept target requires — via
the type's own target wiring, or via a `depends_on` `before:` entry in
this manifest.

## Cache

A type opts a target into dirty caching by declaring `inputs` (and
optionally `generates` for its output artifacts). A project can opt
individual targets back out with `cache`:

```yaml
cache:
  build: false        # always run build in this project
  docker.build: false # include targets use <namespace>.<target>
```

Setting `cache` on a target to `false` means smith never skips it and never
records a cache entry for it, even when its closure hash and outputs are
unchanged. Its current inputs, steps, and environment still feed the
closure hashes of targets that depend on it, so editing an opted-out
prerequisite still invalidates its dependents. `cache: true` is the
default and changes nothing — in particular it cannot make a target with
no `inputs` cacheable. `--force` (`-f`) still overrides caching for the
whole run, and `smith clean` wipes the whole cache.

Keys use the same target refs as `exclude` (plain names for main-type
targets, `<namespace>.<target>` for include targets). Naming an undeclared
or `exclude`d target is a hard error, so a typo cannot silently leave
caching on.

## Parameters

Types declare parameters with defaults; a manifest may override a value
but cannot declare a new key — an unknown key is a hard error that names
the project, the key, and the type that should own it. Values are
strings, rendered as templates against the `SMITH_*` variables, and a
param value cannot reference another param.

```yaml
# type declares: params: {python_version: {default: "3.12"}}
params:
  python_version: "3.13"     # this project builds on 3.13
```

Parameters are the type-sanctioned way to vary behavior between projects
that share a type. If two projects need structurally different builds,
that is a signal for a new type flavor, not a new parameter.

## Environment

`environment` sets variables for this project's steps. Values are Go
templates over the merged parameters and `SMITH_*` variables, so
`PACKAGE: payments` and `WHEEL: "{{.PACKAGE}}-{{.python_version}}"` both
work. Manifest values beat type values; see
[Environments](environments.md) for the full precedence chain.

## dotenv

`dotenv: true` opts this project into the conventional `dotenv/`
directory next to the manifest. See
[Environments](environments.md#the-env-integration-dotenv).

## required

`required` declares environment variables that must be set before this
project's targets run. Smith checks them at preflight, after loading dotenv
files and before running any step. A variable is satisfied by the shell
environment (including CI) or by a dotenv file. Type and manifest
`environment` entries do not satisfy it: anything config can set, config
should set directly. Smith collects all missing variables into one error
naming the project, variable, and description.

```yaml
required:
  env:
    - AIRFLOW_FERNET_KEY                  # bare form
    - name: BAKE_GIT_SHA                  # described form
      description: used by the bake file for image tagging
```

Use it for variables the tooling a target invokes consumes — a docker bake
file's vars, a deploy token — especially when the type stays generic and
the need is project-specific. A type can also declare `required` in its
`project-type.json` for variables its own steps always read, whatever the
project; the two declarations merge (a variable either side names is
required, and on a shared variable the manifest's wording wins). The vars
surface in `smith help <ns> <name>` (documentation), `smith doctor`
(set/missing status), and `smith context` (misses annotated), each naming
the declaring source.

A required variable is not part of a target's dirty-cache key; if changing
it should rebuild, list the file carrying it (e.g. `dotenv/.env`) in the
target's `inputs` — see [Project types](project-types.md).

## working_dir

Type steps run in the project directory by default. Set `working_dir: repo` to run them from the repo root instead — for example, an image project
whose build context includes sibling directories. The manifest's setting
wins over the type's.

## Multi-type projects

`type` also accepts a list. The types compose the project, and they must
be disjoint: no shared target names, parameter keys, or environment keys,
and they must agree on `working_dir`. A type's `depends_on` can only wire
its own targets; cross-type wiring is a hard error. Use manifest
`depends_on` to order across projects.

```yaml
type:
  - python/astral/lib@1
  - repo/attic/docs@1
```

`SMITH_TYPE_DIR` then points at the owning type's installed directory for
whatever target is running. Smith writes a one-element list back as the
plain string form.

> **Deprecated.** The list form keeps working, but new projects should use
> one main `type` plus `include:` — includes say what a project *has*
> without the disjointness negotiation, and they cannot collide by
> construction.

## Type includes

`include` attaches a capability type to the project under a namespace.
Every target of the included type becomes reachable as
`<namespace>.<target>`:

```yaml
type: python/astral/tool@1
include:
  changelog: changelog/git-cliff/repo@1   # sugar form
  docs:                                   # explicit form
    type: docs/zensical/site@1
    params: { site_dir: docs }            # overrides for this include only
    environment: { ZENSICAL_ENV: prod }   # extra vars for this include only
```

For a project at `libs/myproj`, `smith run libs myproj changelog.build`
runs the changelog type's `build`, and
`smith help libs myproj changelog.build` shows its help. If the included
type wires its own `depends_on` (`release` ← `build`), the wiring prefixes
along: `smith run libs myproj changelog.release` runs `changelog.build`
first.

An include runs in its **own scope**: its targets render against its own
params (overridden inside the include entry, never the top-level `params:`
block) and execute with its own environment layers — the main type's
params and variables never leak in, nor the reverse, so both types may
declare a param named `version` without conflict. Each included type's own
`working_dir` governs its namespaced targets, and the manifest's top-level
`environment` and `working_dir` stay project-wide.

The rules:

- Includes are **manifest-only, depth 1** — an included type cannot itself
  include anything. There is no transitive resolution to reason about.
- A namespace is one lowercase segment (`changelog`, `docs`), and it must
  not collide with a dotted target prefix the main type declares — that is
  a hard error naming both.
- Include refs are ordinary type refs: `smith sync` fetches them, the lock
  pins them, and the trust gate vets them like any remote install.
- Shared includes are distributed through templates: the template ships
  the `include:` block pre-baked in the smith.yml it renders.

## What smith.yml will never do

There are no per-project target overrides and no inline command hooks.
Build logic belongs to versioned types; wiring belongs to manifests. When
you need new behavior, you change the type (and bump its version), so
every project picks it up through the same review and sync flow.
