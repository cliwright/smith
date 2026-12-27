# 2. The run grammar: explicit `run` verb, per-namespace names, workflows

Date: 2026-12-15
Status: accepted

## Context

Smith's run grammar was positional and had no verb: `smith auth test`,
`smith libs auth test`, and `smith test` (repo-wide). It also had
namespace-free addressing for uniquely named projects. This caused three
problems:

1. **Keyword collisions.** Command names shadowed projects with the same
   name (`sync`, `tree`). Reserved words (`repo`, `services`, `list`,
   `help`) won in argument positions. The `services/` directory name was
   shadowed by the reserved word `services`. Every new subcommand could
   break a repository that had a project with that name.
2. **A disambiguation table.** Users had to learn rules such as "for two
   words, an exact project name beats a namespace".
3. **Repo-wide name uniqueness.** Common names such as `api` or `docs`
   could not be used in two namespaces.

The `services` concept also had limits. It defined named component sets
with a closed target vocabulary (`build`, `test`, `lint`, `push`, `plan`,
`deploy`, `destroy`). Its name implied long-running deployables, but its
mechanism was target composition across components.

## Decision

### The `run` verb and word-count grammar

All target runs use `smith run`. Bare forms such as `smith test` or
`smith auth test` are removed. Word count after `run` selects the scope:

```text
smith run test                     # repo-wide target
smith run libs test                # namespace-wide target
smith run libs auth test           # one project
```

Two reserved words in the first position after `run` name synthetic
scopes: `repo` (attachments, for example `smith run repo schemas sync`)
and `workflow` (below). Every other position resolves by word count. There
is no disambiguation table.

### Per-namespace uniqueness

Project names must be unique only within their namespace. The canonical
reference is `<namespace>/<name>`. Use it everywhere a project is named:
CLI arguments, manifests, and error messages.

### Namespaced `depends_on`

Manifest dependencies name the full `<namespace>/<name>` ref. A bare
string such as `- libs/auth` means `libs/auth`'s `build` before this
project's `build`. The mapping form
`{project: libs/auth, targets: [...], before: [...]}` and the attachment
form `{repo: <alias>, ...}` take `project` and `repo` refs. Bare unnamespaced
project names are rejected with a migration error.

### Workflows replace services

`services/*.yml` becomes `workflows/*.yml`. The reserved run word is
`workflow`. A workflow is a named, ordered list of cross-component target
runs. It is aimed at CI choreography such as a release:

```yaml
# workflows/release.yml
version: 1
name: release
description: publish apples, then build and ship the fruit-basket image
targets:
  ship:
    - libs/apples: [lint, test, publish]
    - images/fruit-basket: [build, push, copy]
```

Run it with `smith run workflow release ship`. Each entry is a project ref
mapped to a list of targets. Smith runs entries from top to bottom. Each
`(project, target)` still pulls in its normal prerequisite closure, deduped
and in graph order. Targets are open, not a closed vocabulary.

The rule is: **`depends_on` is for ordering that is always true. Workflows
are for sequences that only apply to a specific action, such as a release.**
Wiring `publish` into `depends_on` would publish on every local build.

Rejected for workflows:
- Cross-product files (`components` × `targets`) with implicit routing.
- Declared parallel or serial stage blocks. Parallelism belongs to the
  graph and `--parallel`, not workflow stage syntax. (At the time of this
  ADR, `--parallel` was planned. It is implemented by the parallel
  execution ADR 0011.)
- Gate and callback machinery. A gate is a target that exits non-zero.
- Homogeneous fan-out inside workflows. Use namespace runs such as
  `smith run libs test` instead.

### Listing and help walk the tree

`smith list` walks structure: bare `list` lists namespaces,
`list <ns>` lists projects, and `list <ns> <name>` lists targets. The
reserved `repo` namespace covers attachments.

`smith help` walks documentation: bare `help`, `help <ns>`,
`help <ns> <name>` (manifest `help:` plus the generated summary and the
type's `help/project.md`), and `help <ns> <name> <target>`. Help content is
markdown rendered into a pager (`$SMITH_MD_PAGER`, then `$SMITH_PAGER`,
`$PAGER`, `less`, or `more`).

For finding affected or dependent projects: `smith context
[<ns> [<name>]]` replaces the old `--context` flag. Dependency fan-out is
available as `smith run ... --downstream` (this replaced the `impact`
command proposed in an earlier draft of this ADR).

### Computed environment

`SMITH_NAMESPACE` is added to the step environment and template context.
`SMITH_PROJECT` stays the bare project name, because it is unambiguous
inside a project's own run and published types already use it.

## Consequences

- This is a breaking change to the CLI grammar and manifests. It was
  accepted before 1.0 so no external users were pinned to the old grammar.
- CI pipelines can be one line, such as
  `smith run workflow release ship --env prod`. The same command runs
  locally.
- Old `services/*.yml` files and bare `depends_on` names fail with a
  migration error. There is no silent compatibility layer.
- The `services/` directory name is no longer shadowed by a reserved word.
- Code for the old verb-free dispatch is removed, not deprecated.
