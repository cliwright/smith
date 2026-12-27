# 3. `smith fork`: copy a published type into the local registry tree

Date: 2026-12-23
Status: accepted

## Context

Scaffolding a new type with `smith new smith/std/type` creates a blank
skeleton. Often the author wants to start from an existing published type
such as `python/astral/lib` and modify it. The copy must live in the repo's
local `path` registry while it is edited.

The parts already exist, but they do not compose into that workflow:

- An ingot is the complete type source. `smith smelt` packs
  `project-type.json` and `scripts/`, `help/`, and `template/` when present.
  It excludes sidecars, metadata capsules, and other ingots. Unpacking an
  ingot gives a clean type tree.
- `smith new` already walks registries and fetches verified ingots. It only
  renders the ingot's `template/`, then discards the rest of the type.
- Local path registries resolve before remote ones. A type placed in a
  local `path` registry shadows the published type for that repository.

We considered a jig template that embeds a copy of a type's source. That
fails for three reasons. It is a static snapshot that drifts as upstream
publishes versions. It cannot honor `--version N` against the live
registry. It also templates files such as `scripts/publish.sh` that must
be copied verbatim. Starting from what the registry holds today is a fetch
operation, not a render operation.

## Decision

Add a repo-level command:

```text
smith fork <language>/<flavor>/<kind> [--as <language>/<flavor>/<kind>] [--version N]
```

`fork` resolves the type with the same registry walk as `smith new` (local
`path` sources first, then `index` and `git` in list order). `--version`
defaults to the latest or current version. It fetches the ingot verified
against the catalog hash (for `index`) or `.sha256` sidecar (for `git` and
`path`) and unpacks the whole tree into the repository's first local path
registry at `types/<name>/`. If a path registry has no ingot for that
version yet, `fork` packs its source tree in memory.

Two modes are supported:

- **Shadow** (no `--as`): keep the fetched name and version unchanged. Local
  registries resolve first, so the repository builds against the local
  copy.
- **Rename** (`--as python/acme/lib`): rewrite `name` in `project-type.json`
  and reset `version` to `1`. This starts a new lineage.

`fork` requires a declared local path registry. It refuses to overwrite an
existing directory. It never touches `workspace.project_roots`, because a
type tree is not a project. After copying, it validates the tree against
the project-type schema and the registry path rule. It prints the unpacked
`scripts/` for review and prints `smith smelt --type <name>` as the next
step.

**Trust.** Types installed from local path registries are auto-trusted by
`smith sync` (see ADR 0009). Forking therefore moves remote executable
content into an auto-trusted local source. The fetch itself is
hash-verified. However, the author's review replaces the normal explicit
trust step. That is why `fork` prints the scripts and reminds the author to
review them.

A fork is a file copy, not a git fork. Smith records no upstream link and
offers no rebase-from-upstream operation. Provenance lives in git history.

## Consequences

- `smith new` and `smith fork` share the registry walk and ingot fetch
  code. `new` renders `template/` from the unpacked tree. `fork` copies the
  whole tree.
- Forking without `--as` is the way to patch a published type locally.
  `--as` starts an independent type from a known base.
- A shadowed type keeps its fetched version. To publish a patched version
  upstream, bump `version` in `project-type.json`.
- Rejected: adding a `forked_from` provenance field to `project-type.json`.
  Git history already records this, and it avoids extra schema surface.
