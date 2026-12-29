# Core concepts

## Repository

A Smith repository is any directory that contains `.smith/repo.yml`. Smith
finds the repo root by walking up from where you run it, so you can call
`smith` from any directory inside the repo. The config declares the
[project roots](discovery.md), the [registries](registries.md), the
[repo targets](#repo-targets-attachments), and repo-wide settings such as
`tools` and `dotenv`.

## Projects and the manifest

A project is a directory with a `smith.yml`. Smith reads the name and type
from the manifest, not from the directory name. A project's canonical
reference is `<namespace>/<name>` — names must be unique within their
namespace only. The full field reference is in
[The smith.yml manifest](smith-yml.md); the short version:

```yaml
version: 1
name: payments
type: python/astral/lib@1
depends_on: [libs/auth]
params:
  python_version: "3.13"
```

The manifest declares what the project is. It never says how to build it —
the type owns the commands.

## Namespaces

A namespace is the first path segment of a project root. `libs/auth` lives
in namespace `libs`. Namespaces give you addressing (`smith run libs auth
test`) and grouping (`smith run libs test` runs `test` on every project in
`libs` that has one), but they carry no behavior. Uniqueness is per
namespace: `libs/docs` and `apps/docs` coexist, and every reference —
CLI argument, `depends_on` entry, workflow step — names the full
`<namespace>/<name>` ref. See [Running targets](running-targets.md).

## Project types

A type is a versioned bundle of targets, named `language/flavor/kind`:

- `language` — `python`, `docker`, `tofu`, …
- `flavor` — the toolchain variant. Use `std` when the language has one
  standard toolchain; otherwise name the variant (`astral`, `bake`).
- `kind` — what the project is: `lib`, `service`, `image`, `module`, …

`python/astral/lib@1` reads as "a Python library built with the Astral
toolchain, version 1." A project has one main type and may attach further
capability types with the manifest's `include:` key — the attached type's
targets arrive namespaced (`changelog.build`), scoped to their own params
and environment. Alternatives (bake vs. compose) stay separate flavors.
See [Project types](project-types.md).

## Targets

A target is a named list of shell commands. Types define them; you run
them. Names match `^[a-z][a-z0-9-]*$` with one optional dot segment, so
tooling types can group related targets: `env.get`, `env.put`. A target may
carry a one-line description, which shows up in
`smith list <namespace> <project>`.

## Dependencies

Two mechanisms feed one graph:

- **Type-level `depends_on`** wires targets inside one type: "our `test`
  runs after our `build`".
- **Manifest `depends_on`** wires projects: `- libs/auth` means
  libs/auth's `build` runs before this project's `build`; the explicit
  form `{project: libs/auth, targets, before}` names any target pair. A
  second explicit form wires in a [repo attachment](running-targets.md):
  `{repo: schemas, targets: [sync], before: [build]}` runs the
  `repo_targets` alias's `sync` target (at the repo root) before this
  project's `build` — the way "generated inputs exist before I build" is
  declared (e.g. syncing schema files into a lib).

When you run `smith run apps shop-api build`, Smith builds the transitive
closure —
all dependencies of `build`, in topological order, each node once. Cycles
and references to missing targets are hard errors.

## Registries, locks, and custody

Types come from [registries](registries.md) listed in `repo.yml` as packed
archives called *ingots*. Templates for `smith new` ship inside those
ingots, or in a local `templates.path` directory. Custody has three links:

1. **Registry hash.** A `.sha256` sidecar (for `path` and `git` sources) or
   the catalog entry (for `index` sources) holds the ingot's sha256.
2. **Lock.** `smith sync` verifies the fetched ingot against that hash and
   pins it in `.smith/lock.json`.
3. **Installed copy.** On every run, Smith checks that the ingot in
   `.smith/types/` matches the lock and that unpacked files match the
   ingot.

Any mismatch is a hard error pointing at `smith sync`. Integrity does not
grant permission to run: remote types also need `smith trust` before they
execute (local `path` types are trusted at sync).

## Repo targets (attachments)

Some jobs belong to the repo, not to a project: lint everything, roll
credentials, tear down a dev stack. `repo_targets` in `repo.yml` bind an
alias to a `repo/<flavor>/<kind>` type, and Smith runs it against the repo
root as a synthetic project:

```yaml
repo_targets:
  python:
    type: repo/uv/workspace@1
```

```sh
smith run repo python lint
```

Attachments never join a bare `smith run <target>` run; you address them
explicitly under the reserved `repo` namespace.

## Workflows

A workflow is a named, ordered set of cross-component target runs — the
release-choreography layer, aimed at CI. You define it in a
`workflows/*.yml` file:

```yaml
version: 1
name: release
description: publish apples, then build and ship the fruit-basket image
targets:
  ship:
    - libs/apples: [lint, test, publish]
    - images/fruit-basket: [build, push, copy]
```

Workflow targets are open (any names); each value is an ordered list of
steps mapping one project ref to the targets run there. `smith run
workflow release ship` runs the steps top to bottom, each through the
ordinary closure — deduped, graph-ordered, env-resolved, trust-gated. A
step naming a target the project lacks is a hard error, never a silent
skip. `smith run workflow release graph ship` prints the execution order
without running.

The dividing rule: **`depends_on` is for inputs that are always true;
workflows are for sequences that are only true when releasing.** See
[Workflows](workflows.md) for the full file format, execution rules, and
flags.
