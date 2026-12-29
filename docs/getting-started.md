# Getting started

## Install

Smith is a single static binary. It runs no daemon and reaches the network
only to fetch types from remote registries.

Install with Homebrew:

```sh
brew install cliwright/cliwright/smith
```

Or with Go (requires Go 1.25+):

```sh
go install github.com/cliwright/smith/cmd/smith@latest
```

Release archives are also attached to the releases in
`github.com/cliwright/smith`. Releases cover macOS and Linux. Smith steps
run with `sh`, so Windows is not a target platform.

## A repo from scratch

```sh
mkdir smith-shop && cd smith-shop
smith init
```

`smith init` writes `.smith/repo.yml`. It seeds four project roots:
`libs`, `tools`, `services`, and `images`. It also adds the default public
registry (`https://smith.registry.cliwright.dev/registry.json`). Edit
`workspace.project_roots` to match your layout. Smith only looks in the
roots you declare.

```sh
smith new python/astral/lib
```

`smith new` prompts for template variables and scaffolds into `libs/`
into the directory named by `PROJECT_NAME`. To run without prompts (in
scripts or from an agent), write a JSON file of string values and pass
`--vars-file`. Only `--vars-file` disables prompting — `--var key=value`
alone still prompts for other variables. Add `--version N` to pin a
version; the default is latest.

```sh
# values.json: python/astral/lib also defaults PYTHON_PACKAGE, DESCRIPTION,
# AUTHOR, and EMAIL if you omit them
{
  "PROJECT_NAME": "payments",
  "PYTHON_PACKAGE": "payments"
}
```

`smith new python/astral/lib --vars-file values.json` scaffolds
`libs/payments/`. A file containing `{}` accepts all template defaults.
The template writes the project's `smith.yml`, which references a project
type such as `python/astral/lib@1`.

```sh
smith sync
```

`smith sync` fetches that type's packed artifact (an *ingot*) and its hash
sidecar. It installs the type into `.smith/types/` and pins the hash in
`.smith/lock.json`. Commit both files. A colleague who clones the repo can
run targets without running `sync` first.

```sh
smith trust --all
```

Types from remote registries run shell commands, so Smith refuses to run
them until you trust them. `smith trust --all` trusts the types installed
in this repository. To inspect first, run `smith types` and `smith trust`
for one `name@version` at a time. Types from a local `path` registry are
trusted automatically during `sync`.

```sh
smith tree
```

```text
smith-shop
├── libs
│   └── payments      (python/astral/lib@1)
```

```sh
smith list libs payments        # what can I run?
smith run libs payments test    # run it
```

```text
==> libs/payments:test
$ uv run pytest
...
```

Targets run their steps with `sh`, in the project directory, in dependency
order. A failing step stops the run.

Add a second project that depends on the first, and Smith orders the graph
for you:

```yaml
# services/shop-api/smith.yml
version: 1
name: shop-api
type: python/astral/lib@1
depends_on:
  - libs/payments   # libs/payments' build runs before this project's build
```

```sh
smith run services shop-api build   # builds payments first, then shop-api
smith run build                     # every project with a build target, in order
```

## Key concepts

**Project.** A directory with a `smith.yml`. The manifest declares the
project's name, type, dependencies, and parameter values. It holds no
build commands.

**Project type.** A named, versioned bundle of targets, identified as
`language/flavor/kind@version` (for example `python/astral/lib@1`). Types
live in registries and install into `.smith/types/`.

**Target.** A named list of shell commands inside a type, such as `build`,
`test`, or `deploy`. You run targets, never individual steps.

**Registry.** A source of types (and templates inside their ingots). Your
repo lists its registries in `.smith/repo.yml`. Smith tries local `path`
registries before remote (`index` or `git`) ones. Within each group, it
uses list order.

**Lock.** `.smith/lock.json` pins the hash of every type your repo uses.
Smith checks the installed copy against the lock on every run. A mismatch
stops the run and points you at `smith sync`.

**Tool.** An executable a type needs, such as `uv` or `docker`. Smith never
installs tools; it expects them on your `PATH`. See
[Bring your own tools](bring-your-own-tools.md).

## Where to next

- [Core concepts](concepts.md) for the full model: namespaces, types,
  dependencies, repo targets
- [Workflows](workflows.md) for ordered cross-project sequences like releases
- [Running targets](running-targets.md) for the command grammar
- [Environments](environments.md) for `--env`, dotenv files, and `context`
