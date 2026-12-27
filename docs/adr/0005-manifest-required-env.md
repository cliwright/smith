# 5. Manifest `required: env` — project-declared required environment variables

Date: 2026-12-23
Status: accepted (type-level addition: [0006](0006-type-required-env.md))

## Context

Dogfooding showed a gap. A project's tools sometimes need environment
variables that its project type cannot declare. The main example is a
`docker bake` file used by a generic image type. The type's step runs
`docker bake`. The project's bake file reads variables such as
`BAKE_GIT_SHA`. Which variables matter depends on the project.

Without a declaration, a missing variable fails mid-run. The tool exits
with an obscure error after earlier prerequisites have already run.

We considered two placements:

- **Type-level only** (`project-type.json`). Rejected as the only home. A
  type-level requirement claims that every project of this type needs the
  variable. That is false for generic types reading project-specific bake
  vars. (Later added in ADR 0006 for variables a type itself always reads.)
- **Per target.** Rejected. Lists get copied across targets and drift.
  The coarse type `tools` list already sets a global contract precedent.
  For one-off needs inside a single step, `: "${VAR:?}"` in shell still
  works.

## Decision

Projects declare required environment variables in `smith.yml`:

```yaml
required:
  env:
    - AIRFLOW_FERNET_KEY
    - name: BAKE_GIT_SHA
      description: used by the bake file for image tagging
```

Rules:

- `required` is a top-level base key. Future requirement kinds can be added
  without breaking the schema. `tools` stays a separate top-level key. It
  already exists and is checked by `smith doctor`. Putting tools under
  `required:` too would create two ways to say one thing.
- Names must match `[A-Za-z_][A-Za-z0-9_]*` (unlike params, which are
  lowercase-only). Descriptions are capped at 80 characters. Entries can be
  bare strings or `{name, description}` maps. Duplicate names are a load
  error.
- The check runs in preflight, inside `Plan.PrepareDotenv`, right after
  dotenv files load and before any step runs. It checks only what the
  outside world provides: the shell environment and dotenv layers. Type and
  manifest `environment:` values do not satisfy a requirement. Anything
  Smith's config can set, config should just set. A variable set to an empty
  string counts as set.
- All misses across the plan's projects are collected into one error.
  The error names the project, the variable, and its description.

Surfaces:

- `smith help <ns> <project>` documents required variables with their
  descriptions.
- `smith doctor` reports set or missing status per project.
- `smith context` annotates missing variables after its environment list.
  It does not fail on them, because `context` is the tool you use to debug
  them.

## Consequences

- A missing secret stops the run before anything builds. The error says
  what to set and why.
- CI and local development meet the same requirement in different ways:
  injected CI environment variables or gitignored dotenv files (ADR 0004).
- Required variables are not hashed into the dirty cache key. If a variable
  affects build outputs, list its carrying file (such as `dotenv/.env`) in
  the target's `inputs`. (`smith context` refusing to print on misses was
  also rejected for the debugging reason above.)
