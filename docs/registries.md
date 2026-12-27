# Registries and ingots

Types come from registries. A registry is a named entry in
`.smith/repo.yml` with a `types` source:

```yaml
registries:
  - name: local
    types:     { path: types }        # a registry tree inside this repo
  - name: cliwright
    types:     { index: https://smith.registry.cliwright.dev/registry.json }
```

A local path registry may also declare a `templates.path` source. This is a
local jig templates directory used by `smith new`. Remote registries have no
separate `templates` section: their templates ship inside their ingots.

Resolution order is fixed by source kind. Path sources resolve before
index and git sources, regardless of list order. Within each group, Smith
uses declared list order. Smith stops at the first registry that provides
the type. An in-progress local type shadows a published one with the same
name.

## Three kinds of source

**`index` — a static registry catalog served over HTTPS.** The default
public registry uses this kind. Smith fetches `registry.json` once per
sync. The catalog maps `name@version` to an artifact URL and its sha256
hash. Sync fetches the artifact and verifies it against that catalog hash.
There is no local index cache, so sync always fetches the catalog.

**`git` — a GitHub repository.** Smith fetches over plain HTTPS from the
repository's default branch. It does not clone the repository or pin a
commit. Each type fetch makes two requests: the packed ingot and its
`.sha256` sidecar. Only `github.com` URLs are accepted.

**`path` — a local directory.** The directory uses registry layout, which
`smith smelt` produces. Smith reads files in place. Relative paths resolve
against the repository root. A missing artifact is treated like a 404:
Smith tries the next registry.

If no registry has the type, Smith stops with an error listing what it
looked for.

## Browsing a registry

`smith types --remote` lists what the configured registries offer — one
`name@version  description  [registry]` line per published version,
sorted for grepping, with an optional name filter
(`smith types --remote python/astral/lib`). Registries resolve in sync's
order (path sources first), and a ref offered by several registries is
shown only for the one sync would install it from.

Only `index` and `path` registries can be listed: the index *is* a
catalog, and a path registry is a directory you can walk. A `git`
registry has no catalog by design — no clone, no API — so it is noted as
not listable. Browsing is read-only: nothing is installed, pinned, or
trusted.

## Registry layout

A type's current source lives at `<language>/<flavor>/<kind>/`. The version
is stored in `project-type.json`, not in a path directory:

```text
python/astral/lib/
├── project-type.json                  # current source, declares "version": 1
├── scripts/                           # optional files packed into the ingot
├── help/                              # optional help pages packed into the ingot
├── template/                          # optional bundled scaffold template
├── python-astral-lib@v1.ingot         # smelted artifact for version 1
├── python-astral-lib@v1.ingot.sha256  # sha256 sidecar for version 1
└── python-astral-lib@v1.metadata.json # metadata capsule for version 1
```

The last three path segments (`python/astral/lib`) must equal `name` in
`project-type.json`. `smith smelt` checks this and fails on a mismatch.

To publish a new version, bump `"version"` in `project-type.json` and run
`smith smelt` again. Smelt writes the new versioned ingot, sidecar, and
metadata capsule beside the old ones. Older ingots stay on the shelf, so
consumers pinned to an older version can still fetch it.

Git registries use this same `<language>/<flavor>/<kind>/` layout. Smith
reads `project-type.json` to find the current version, then fetches
`<language>/<flavor>/<kind>/<flat>@v<N>.ingot` and its `.sha256`. Index
registries do not need a fixed directory tree: their catalog names the
artifact URLs directly.

## The ingot

An *ingot* is the packed form of a type. It is a tar archive of
`project-type.json` plus `scripts/`, `help/`, and `template/` when present.
Sidecars, metadata capsules, and older `.ingot` files are never packed.
Packing is reproducible: packing the same files twice produces identical
bytes. The file name replaces slashes with dashes and adds `@v<N>`:
`python-astral-lib@v1.ingot`.

The ingot is the unit of distribution, installation, and verification.
`project-type.json` is what you author. The ingot is what Smith ships and
runs.

## Chain of custody

Smith tracks every type from publisher to run in three steps and checks
each link:

1. **Sidecar.** The publisher runs `smith smelt`. Smelt writes the ingot,
   its `.sha256` sidecar, and its `.metadata.json` capsule. For `path` and
   `git` sources, the `.sha256` sidecar is the hash check. For `index`
   sources, the catalog's sha256 is the hash check.
2. **Lock.** `smith sync` fetches ingot + sidecar, verifies the hash,
   installs the type into `.smith/types/python/astral/lib@v1/` (artifact
   plus unpacked files), and pins the ingot's hash in
   `.smith/lock.json`:

   ```json
   {
     "version": 1,
     "types": {
       "python/astral/lib@1": {
         "registry": "cliwright",
         "hash": "sha256:…"
       }
     }
   }
   ```

3. **Load.** Every run re-verifies the installed copy: exactly one ingot,
   its hash matches the lock, and every unpacked file matches the ingot
   byte for byte.

A broken link is a loud error that names the type and points at
`smith sync`. Smith never runs a type that has drifted.

## What `smith sync` does

```sh
smith sync                  # fetch every type this repo uses
smith sync tofu/aws-trivy/module@1   # … or only these, named explicitly
smith sync --force          # wipe .smith/types and the lock, rebuild
```

- With no arguments, the fetch set is the union of every project's type
  refs and every attachment's type. With arguments, only those. Already-installed, still-verifying types are skipped
  (`up to date`) — unless a local path registry now holds the same ref
  under a different hash (`smelt` overwrites the current version's
  artifact in place), in which case the resmelted type is re-installed
  and the lock re-pinned.
- Fetches stage in memory and commit only if all of them succeed.
- After a successful sync, Smith unions the fetched types' `tools` into
  `tools:` in `repo.yml`, then writes the lock atomically.
- `--force` deletes the lock and everything under `.smith/types/` first —
  the clean slate after registry changes or a broken cache.

`.smith/lock.json` and `.smith/types/` are meant to be checked in: a fresh
clone builds with zero setup. If you prefer a per-repo cache, gitignore
`.smith/types/` instead; Smith reads either and `sync` rebuilds it.

## Private and local registries

Nothing about a registry requires the public repos. A `git` source can be
your organization's GitHub repo; a `path` source can be any directory on
disk. List your private registry first and public ones as fallback, or
keep everything local.

The `path` source is the development loop for type authors. Run
`smith new smith/std/type` to scaffold a type tree, then run
`smith smelt --type <language/flavor/kind>` to pack it. Point a `types.path`
registry at the tree and run `smith sync`. You can test the type in the
same repo before pushing it anywhere. Local path types are trusted at
install time. See [Author a project type](authoring-types.md).
