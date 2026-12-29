<p align="center">
  <a href="https://www.fontspace.com/typo-draft-font-f41179">
    <img src="https://see.fontimg.com/api/rf5/BWWo5/YTZkZTMxNDlhNDEwNDZhZmFiZThhODFhNjA5N2U3NTgub3Rm/c21pdGg=/typo-draft-demo.png?r=fs&h=140&w=2000&fg=5A3922&bg=FFFFFF&tb=1&s=70" alt="smith">
  </a>
</p>

[![CI](https://github.com/cliwright/smith/actions/workflows/ci.yml/badge.svg)](https://github.com/cliwright/smith/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/cliwright/smith/graph/badge.svg)](https://codecov.io/gh/cliwright/smith)
[![Go Reference](https://pkg.go.dev/badge/github.com/cliwright/smith.svg)](https://pkg.go.dev/github.com/cliwright/smith)

**A language-agnostic build and orchestration tool for monorepos.**

Smith brings the good parts of a monorepo build system — discovery, a
dependency graph, scheduling, one command surface — to *any* toolchain, in
*any* language, without adopting a new build language or framework.

Projects declare what they are. Smith knows how they behave.

> **Source of truth:** smith is developed in a private monorepo and this
> repository is a published mirror, kept in sync automatically. Please open
> **issues** here freely. **Pull requests** are welcome too — a maintainer
> will import them into the monorepo (preserving your authorship) and close
> the PR with a link to the imported commit.

```sh
$ smith tree
smith-shop
├── apps
│   └── api            python/astral/service@1
├── libs
│   ├── auth           python/astral/lib@1
│   └── payments       python/astral/lib@1
└── images
    └── api-image      docker/bake/image@1

$ smith run libs payments test   # runs the type's test steps, deps first
$ smith run apps api build       # builds api and everything it depends on
$ smith run build                # builds every project in the repo, in order
```

## Why Smith

Monorepo tools usually demand you adopt *their* world: a build language
(Bazel, Buck), a package-manager lock-in (Nx, Turborepo), or an ecosystem
(Tilt, Earthly). Smith's bet is different:

- **Behavior comes from versioned, shareable project types.** A directory
  with a `smith.yml` is a project; its type (`python/astral/lib@1`,
  `docker/bake/image@1`, `tofu/std-whoiam/infra@1`) defines targets like
  `build`, `test`, `lint`, `plan`, `deploy` as plain shell steps.
- **BYOT — bring your own tools.** If it's on `$PATH`, Smith can use it.
  Smith never installs anything; `smith doctor` tells you what's missing.
- **The dependency graph is data, not configuration.** `depends_on` in
  project manifests merges with type-level target dependencies; Smith
  topologically orders, fails fast, and tells you what it skipped.
- **Environments are first-class.** An `--env` selector drives dotenv
  overlays and is exported to steps as `$SMITH_ENV` — the same switch your
  infra types use to pick tfvars files and backend configs.

## When Smith fits — and when it doesn't

Smith is for polyglot monorepos that want versioned, shareable build
behavior, hash-pinned types with an explicit trust gate, and one `run`
grammar — without adopting Starlark or a Node-based task runner. It runs
shell steps on tools already on `PATH` and caches locally by content hash.
It does **not** provide hermetic sandboxes, remote artifact caching, or
Windows support. See the
[comparison table](https://smith.cliwright.dev/#how-smith-compares-and-when-not-to-use-it)
in the docs.

## How it works

```
┌────────────┐   type ref    ┌──────────────────┐   registry    ┌─────────────┐
│  smith.yml  │ ─────────────▶│ project-type.json │ ◀────────────│  ingot +    │
│ (declares)  │               │ (defines targets) │   sync       │  .sha256    │
└────────────┘               └──────────────────┘              └─────────────┘
       │                                │
       └────────── smith run ──────────┘
              sh -c steps, in graph order
```

1. `smith init` seeds `.smith/repo.yml`; you declare *project roots*.
2. `smith new python/astral/lib` scaffolds a project from a jig template
   (`--version N` pins the template version; latest is the default).
3. `smith sync` fetches pinned types (packed *ingots* with hash sidecars)
   into `.smith/types/` and records them in a checked-in lock file — a clone
   of your repo builds with zero setup.
4. `smith run <ns> <name> <target>` runs the type's steps in the project directory,
   project dependencies first. Hash mismatches anywhere in the custody chain
   (sidecar → lock → installed) are loud errors, never silent swaps.

## Status

Pre-1.0 and moving. Every feature described in these docs works today; the
design is being hardened in real monorepos before a 1.0 tag. Expect sharp
edges, and please open issues.

## Documentation

The full user guide lives at **[smith.cliwright.dev](https://smith.cliwright.dev)**
(source in [`docs/`](docs), built with [Zensical](https://zensical.org)):

```sh
uvx zensical serve     # live preview at http://localhost:8000
uvx zensical build     # static site in site/
```

Start with the [introduction](docs/index.md), or jump straight to
[getting started](docs/getting-started.md).

## Install

```sh
brew install cliwright/cliwright/smith
```

or with Go:

```sh
go install github.com/cliwright/smith/cmd/smith@latest
```

Or build from source: clone, then `go build -o bin/smith ./cmd/smith`.
Requires Go 1.25+; [`mise`](https://mise.jdx.dev) is used for development.

Platforms: **macOS and Linux**. Smith's toolchain assumes a POSIX shell;
Windows is not currently supported.

### Verifying a release

Release binaries ship with an SPDX SBOM per archive (`*.sbom*`) and a
keyless [cosign](https://docs.sigstore.dev/) signature over the checksums
(`checksums.txt.sigstore.json`). The signer identity is this repository's
own release workflow's GitHub OIDC token — publicly auditable, no keys to
distribute:

```sh
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp 'https://github.com/cliwright/smith/' \
  checksums.txt
sha256sum --check --ignore-missing checksums.txt
```

## Sibling repos

| Repo | What it is |
|---|---|
| [smith-project-types](https://github.com/cliwright/smith-project-types) | The public type registry (python, docker, tofu types + schemas) |
| [smith-project-templates](https://github.com/cliwright/smith-project-templates) | Cookiecutter templates used by `smith new` |

## License

[Apache-2.0](LICENSE). See the [changelog](CHANGELOG.md) for what changed
between versions, and [CONTRIBUTING.md](CONTRIBUTING.md) for how to
contribute (features start as an RFC, not a PR). Security reports:
[SECURITY.md](SECURITY.md).
