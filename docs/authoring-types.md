# Author a project type

A project type is the encoding of "how we build X". This page walks from
an empty directory to a published type. The field reference is
[Project types](project-types.md); here we cover the workflow.

## 1. Scaffold

```sh
smith new smith/std/type
```

Answer the prompts for language, flavor, kind, and version. To scaffold
without a terminal (for example from a script or an agent), pass
`--vars-file values.json` — see [Templates](templates.md#creating-a-project).

Smith renders the `smith/std/type` template into the `types/` root as a
registry-layout tree (`types/python/acme/lib/…`). It checks that the
scaffolded `project-type.json` is valid and agrees with its path, then
prints `next: smith smelt --type …`. `types/` is never added to
`workspace.project_roots` — a type source tree is not a project.

To start from a type that already exists instead of a blank skeleton, fork
it — the published ingot is the complete type source, so fork fetches and
unpacks it whole into the local registry:

```sh
smith fork python/astral/lib                      # shadow: same name, local tree wins
smith fork python/astral/lib --as python/acme/lib # rename: new lineage, version resets to 1
smith fork python/astral/lib --version 1          # pin an older published version
```

The shadow form is for patching a published type. Local registries resolve
first, so the repo builds against your copy. Smith validates the landed
tree and prints its `scripts/` for review. A type installed from a local
path registry is trusted automatically at sync time.

You can also create the tree by hand — a type is just a directory that
looks like this:

```text
types/python/acme/lib/
├── project-type.json
├── scripts/
│   └── publish.sh          # optional
├── help/
│   ├── project.md          # optional
│   └── build.md            # optional
└── template/               # optional bundled scaffold template
    └── {{.PROJECT_NAME}}/
        ├── jig.json
        └── smith.yml
```

`smith smelt` writes the versioned `.ingot`, `.ingot.sha256`, and
`.metadata.json` files directly into this type directory.

## 2. Write the definition

Edit `project-type.json`. Keep these rules in mind; Smith enforces all of
them at load, and `smelt` enforces the position rules:

- `name` must equal the last three path segments
  (`python/acme/lib`). The version lives in this file only — bump
  `version` here to publish a new release; there is no version directory.
- `tools` must list every executable your steps call. This is the BYOT
  contract; `smith doctor` checks it.
- Every parameter needs a `default`. Params are string-only and lowercase,
  so they can never collide with `SMITH_*` variables.
- Steps and environment values are `{{.templates}}` with
  `missingkey=error`. Smith renders the whole type at load, so a typo
  fails loudly at `sync` time, not mid-build.
- Put long commands in `scripts/` and call them as
  `{{.SMITH_TYPE_DIR}}/scripts/publish.sh`. Scripts ride the ingot, so the
  type stays self-contained — never reference another type's files.
- Declare `inputs` on targets that should be cacheable: glob patterns
  relative to the project directory declaring what the target reads. A
  run whose inputs are unchanged since its last successful run is skipped
  as `(cached)`; a target without `inputs` always runs. If the target
  produces durable artifacts, also declare `generates` (narrow globs
  disjoint from `inputs`) so deleted or modified outputs re-trigger the
  build instead of serving a stale skip. See
  [Project types](project-types.md) for the semantics.

A type's `depends_on` may only wire its own targets. Cross-project wiring
belongs in manifests. Both are also Smith's parallelism-safety contract:
under `--parallel N` targets with no dependency path between them may run at
the same time, so steps that write shared files or mutate a shared resource
(like a repo-root `.venv`) need ordering edges — otherwise keep them free of
shared mutable state.

## 3. Test locally with a `path` registry

You do not need to publish anything to try a type. In the repo that should
consume it, add a local registry and list it first:

```yaml
registries:
  - name: dev
    types: { path: types }               # your in-repo tree, read in place
  - name: cliwright
    types: { git: https://github.com/cliwright/smith-project-types }
```

Create a test project with a manifest that refs your type, then:

```sh
smith sync        # installs your type straight off disk
smith run <ns> <project> build
smith run <ns> <project> build --env dev
```

Because local sources and git sources share the fallback logic, an
unpublished type syncs off disk while everything else still comes from
GitHub.

## 4. Pack with `smelt`

```sh
smith smelt --type python/acme/lib    # run from the types/ root; or --all
```

`smelt` checks the registry invariant (directory path ↔ file name), packs
the directory into `python-acme-lib@v1.ingot` (everything except sidecars,
metadata capsules, and old artifacts), and writes the `.sha256` sidecar and
the `.metadata.json` capsule next to it — the type directory doubles as the
artifact shelf, and old versions' artifacts stay put. Re-run it any time;
it overwrites the current version's artifacts.

## 5. Publish

Copy the type directory — `project-type.json`, the ingot, its sidecar, the
metadata capsule — into your registry repo, commit, push. That is the whole
release. Consumers pick the type up with `smith sync`; the lock pins the
hash the first time it installs.

Published versions do not change. Fix a bug by bumping `"version": 2` in
the same `project-type.json` and smelting again — the v1 ingot stays on the
shelf for consumers who still pin it. Consumers upgrade by editing
their `smith.yml` refs when they are ready — the old version keeps working
for everyone else.

## Iterate

The loop is short: edit, `smith smelt --type …`, `smith sync` in the consumer,
run. When the type is stable, move the type directory to the shared
registry repo and delete the local one.
