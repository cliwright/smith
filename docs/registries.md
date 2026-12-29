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
repository's `main` branch. It does not clone the repository or pin a
commit. Each type fetch makes two requests: the packed ingot and its
`.sha256` sidecar. URLs must start with `https://github.com/` in the form
`https://github.com/<org>/<repo>` — no `.git` suffix, no trailing slash,
no SSH URLs.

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

## Publishing and sharing your own registries

You do not need a hosted SaaS registry to share types with a team or with
the OSS community. Any GitHub repo (`git`) or any static HTTPS file host
(`index`) can serve ingots. (A self-serve central `smith publish` command
is deliberately not part of Smith today; publishing means putting smelted
artifacts into one of these registry forms.)

### Option A: a `git` registry (types committed to a GitHub repo)

Commit each type's directory in registry layout **onto the `main` branch**
of a public or accessible GitHub repository — including the smelted
`.ingot` and its `.sha256` sidecar:

```text
python/acme/lib/
├── project-type.json
├── python-acme-lib@v1.ingot          # fetched by smith from main
├── python-acme-lib@v1.ingot.sha256   # fetched by smith from main
└── … older versioned .ingot files stay too
```

Keep `project-type.json` committed and current on `main` too: `smith new`
reads it from `main` to find the current template version before fetching
its `.ingot`, while `smith sync` fetches `<flat>@v<N>.ingot` and its
`.sha256` directly.

Consumers add it to `.smith/repo.yml` `registries:`:

```yaml
registries:
  - name: team-types
    types: { git: https://github.com/acme/smith-types }
  - name: cliwright
    types: { index: https://smith.registry.cliwright.dev/registry.json }
```

Rules and trade-offs for `git` registries:

- Local `path` registries always resolve before remote ones, then `index`
  and `git` registries resolve **in list order** above — put `team-types`
  ahead of `cliwright` only when you want `team-types` to win a shared ref.
- Keep published `name@version` artifacts **immutable**: commit new
  versions under a bumped `version` in `project-type.json` and a new
  `<flat>@v<N>.ingot` filename. Never overwrite an old `.ingot` on `main` —
  consumers' lock pins expect the old hash.
- `git` registries have no catalog, so `smith types --remote` cannot list
  them. Publish a README table of available `name@version` refs (or also
  publish an `index` catalog below if browsing matters to consumers).

### Option B: an `index` registry (a static `registry.json` over HTTPS)

An `index` registry is one static JSON document at an HTTPS URL. Artifacts
can live anywhere downloadable over HTTPS — GitHub Release assets, S3/R2,
an artifact host — not necessarily inside a git repo.

Shape (Draft-less fixed JSON format, `"version": 1` required):

```json
{
  "version": 1,
  "types": {
    "python/acme/lib": {
      "description": "Acme Python library toolchain",
      "versions": {
        "1": {
          "sha256": "9d74…(64 lowercase hex chars of the .ingot bytes)",
          "url": "https://github.com/acme/smith-types/releases/download/python-acme-lib%40v1/python-acme-lib%40v1.ingot"
        }
      }
    }
  }
}
```

Exact format rules:

- `"version"` must be integer `1` and `"types"` must be an object map
  (non-empty is expected; `version != 1` or malformed JSON fails sync).
- Keys of `"types"` are type names (`language/flavor/kind`); `"description"`
  is a human string; `"versions"` keys are decimal version strings
  (`"1"`, `"2"`, matching the integer `version` in `project-type.json`).
- Each version entry has `"sha256"` and `"url"`. `"sha256"` is the
  **bare lowercase hex digest** of the `.ingot` file bytes — exactly 64
  hex characters matching `^[0-9a-f]{64}$`, **without** a `sha256:` prefix
  (`shasum -a 256 file.ingot` or `sha256sum file.ingot`, first column).
- `"url"` is the artifact URL Smith downloads as-is (non-empty; use full
  `https://…` URLs — relative URLs are not resolved against the index URL).
  Every `.ingot` download is verified against that `sha256` before
  install, and the hash is pinned in `.smith/lock.json`.
- `smith sync` fetches `registry.json` over the network once per registry
  per run (no local index cache), then downloads only the selected
  artifacts. Because `index` is a catalog, `smith types --remote` **can**
  list its types and versions.

Consumer config adds `{ index: … }` alongside any other registries:

```yaml
registries:
  - name: acme-index
    types: { index: https://types.acme.dev/registry.json }
  - name: cliwright
    types: { index: https://smith.registry.cliwright.dev/registry.json }
```

To build `registry.json` by hand or in CI, run `smith smelt --type <name>`
for each type you release, upload the resulting `.ingot` files to your
artifact host (for example GitHub Releases), compute each `.ingot`'s
sha256, and emit the map above. Treat `name@version` entries as immutable —
to ship a fix, bump `version` and add a new `"N"` key, keeping older version
entries intact so pinned consumers keep resolving.

### Community registries and the default catalog

The default registry seeded by `smith init` —
`https://smith.registry.cliwright.dev/registry.json` — is cliwright's
curated public catalog (artifacts hosted on
[`cliwright/smith-registry`](https://github.com/cliwright/smith-registry)
releases and indexed as a static `registry.json`). It is **not** an open
push registry: external authors distribute types through their own `git`
or `index` registries above, and `smith fork` lets users copy and adapt a
published type into their own local registry.

If you publish a registry for the community, open an issue on
[`cliwright/smith`](https://github.com/cliwright/smith/issues) with its
`repo.yml` entry so it can be listed for discovery. Consumers can list
several community registries in `registries:` together — list order
between remote entries controls who wins when two registries offer the
same `name@version`.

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
