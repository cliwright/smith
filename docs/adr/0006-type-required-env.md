# 6. Type `required: env` — type-declared required environment variables

Date: 2026-12-23
Status: accepted
Amends: [0005](0005-manifest-required-env.md)

## Context

ADR 0005 put required environment variables only in `smith.yml`. It noted
that a type-level declaration could be added later for variables a type's
own scripts always read.

That case is real. Some variables belong to the type, not the project. A
registry token needed by every `publish` target of a type is one example.
Without type-level `required`, every project of that type must copy the
same block into its `smith.yml`. Copies drift, and new projects learn about
the requirement only when a run fails.

## Decision

`project-type.json` accepts the same `required` block as `smith.yml`:

```json
"required": {
  "env": [
    "REGISTRY_TOKEN",
    { "name": "DEPLOY_KEY", "description": "read by the deploy target's ssh call" }
  ]
}
```

Rules:

- Schema and validation rules match ADR 0005: bare or described entries,
  env-var name pattern, 80-character description limit, duplicate names
  rejected at load.
- Manifest and type declarations merge into one required set per project.
  A variable named by either side is required. Two composed types requiring
  the same variable is not a conflict, because `required` sets no value.
  On a shared variable, the manifest's description wins because it is more
  specific to the project.
- The preflight check from ADR 0005 is unchanged. It runs after dotenv
  loading against shell and dotenv values only, and aggregates all misses.
  Errors and inspection views name the source (`smith.yml` or
  `type <name>@<version>`).
- Included types also contribute their `required` declarations.

Placement guidance: project-specific needs belong in the manifest. A
type-level entry claims every project of this type must provide the
variable. Do not use it for variables that a generic tool reads only in
some projects.

## Consequences

- A type ships its own environment contract. A project missing a required
  variable fails fast with its name and description.
- Manifests remain an override for descriptions and a home for
  project-specific needs.
- Adding a `required` variable to a published type affects every project of
  that type after its next sync. Type authors must treat additions to
  `required` as breaking changes and bump the type version.
