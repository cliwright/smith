# Running targets

## The grammar

Every run goes through the `run` verb, and the word count selects the
scope:

```text
smith run <target>                   # repo-wide
smith run <ns> <target>              # namespace-wide
smith run <ns> <project> <target>    # one project
```

```sh
smith run libs auth test    # one project
smith run libs test         # every project in libs that has test
smith run test              # every project in the repo that has test
```

Project references are always namespaced — `<namespace>/<name>` in
manifests, workflows, and output. Names must be unique within their
namespace only, so `libs/docs` and `apps/docs` coexist.

Two reserved words sit in the first position after `run`, both synthetic
namespaces:

| Command | What it does |
|---|---|
| `smith run repo <alias> <target>` | Runs an attachment (a repo-level target) |
| `smith run workflow <name> <target>` | Runs a workflow target across its steps |
| `smith run workflow <name> graph <target>` | Prints the execution order, runs nothing |

Target names may carry one dot segment (`env.get`, `env.put`), so tooling
types can group related commands: `smith run tooling env env.get`.

## No disambiguation table

The grammar is closed: after `run`, the first word is `repo`, `workflow`,
or the start of the word-count forms. Nothing is ever resolved by "did you
mean the project or the namespace" — a project named `build`, a namespace
named `test`, and a target named `deploy` never collide, because position
and word count decide. Subcommand names can't shadow your projects either:
`run` owns the whole run grammar.

## Inspecting instead of running

`list` walks the repo's structure, `help` walks its documentation — both
one level per argument:

```sh
smith list                     # namespaces
smith list libs                # projects in libs
smith list libs auth           # auth's targets

smith help                     # the command tree
smith help libs                # namespace help (.smith/help/libs.md)
smith help libs auth           # project help (smith.yml help:, type docs)
smith help libs auth test      # target help: rendered steps, vars, docs
```

Plus the graph and environment views:

```sh
smith tree libs auth               # what auth needs, as a tree
smith tree libs auth --downstream  # what needs auth — the reverse
smith context                      # the repo-level resolved environment
smith context libs auth            # one project's environment, annotated
smith context repo schemas         # an attachment's view
```

## What a run looks like

```text
$ smith run apps shop-api build
==> libs/payments:build
$ uv build
...
==> apps/shop-api:build
$ uv build
...
```

Smith builds a plan before it runs anything:

1. Start from every (project, target) pair you addressed.
2. Add every dependency: the type's own `depends_on` wiring plus the
   manifest's project dependencies, transitively.
3. Sort the graph topologically; each node runs once.
4. Run the steps of each node in order.

Runs are serial and fail-fast: the first failing step stops the run and
reports `<ns>/<project>: <target>: sh: exited with status N`. Cycles
(`dependency cycle: libs/a:x -> libs/b:y -> libs/a:x`) and references to
missing targets are hard errors before anything executes.

Each step runs with `sh -c`, with your terminal attached, in the project
directory — or the repo root when the type's `working_dir` is `repo` (a
manifest may override this per project).

Namespace-wide and repo-wide runs skip projects that lack the target and
say so at the end:

```text
ran 3, skipped 1 (type has no 'lint' target)
```

## Downstream: verifying a change

`depends_on` answers "what must run before me?" — the run closure handles
that. `--downstream` answers the reverse question: "I changed this project
— what cares?" The flag means the same thing on the two commands that take
it: `tree` shows the set, `run` executes over it.

```sh
smith tree libs oranges --downstream        # what needs oranges, as a tree
smith run libs oranges test --downstream    # run test over that line
```

The tree prints the seed plus everything that transitively depends on it;
diamonds expand once, later occurrences are marked `(seen above)`, and
`--plain` gives a flat dependency-first list (seed first) for scripting.
Both views load no types, so they work even in a repo with nothing
installed.

```text
libs/oranges
├── libs/apples
│   └── apps/bananas
└── libs/grapes
    └── apps/bananas (seen above)
```

The run builds ONE ordinary plan whose roots are the closure members whose
types declare the target — the seed runs first, prerequisites are pulled in
by the usual closure, members without the target are skipped and reported:

```text
ran 3, skipped 1 (type has no 'test' target) downstream of "libs/oranges"
```

At namespace scope (`smith run libs test --downstream`) the seeds are every
project in the namespace and the run spills into whatever depends on any of
them, other namespaces included. At repo scope downstream of everything is
everything, so the flag is a loud error there — as it is for attachments
and workflows. Everything a normal run gives you applies unchanged: the
trust gate, the environment, fail-fast. If nothing downstream declares the
target:

```text
no project downstream of "libs/oranges" declares target "test"
```

This is verification, not release: the human decides what "safe" means —
usually the dependent's `test`, sometimes `plan` — and a release flow
composes as a [workflow](concepts.md#workflows) with no new machinery.

### CI recipe: verify only what changed with `--downstream`

Smith never reads git state itself — change detection lives in CI. Map
changed file paths to project refs in your CI config, then run
`smith run <ns> <name> <target> --downstream` per changed project (or
`smith run <ns> <target> --downstream` for a whole namespace). GitHub
Actions example using `dorny/paths-filter`:

```yaml
jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0 # paths-filter needs base history on push events
      - name: Install smith
        run: go install github.com/cliwright/smith/cmd/smith@latest
      - name: Sync and trust types
        run: |
          smith sync          # omit if .smith/types and .smith/lock.json are committed
          smith trust --all   # trust the lock-pinned types for this runner
      - uses: dorny/paths-filter@v3
        id: changes
        with:
          filters: |
            payments:
              - 'libs/payments/**'
            auth:
              - 'libs/auth/**'
      - name: Map changed paths to project refs
        id: refs
        env:
          PAYMENTS: ${{ steps.changes.outputs.payments }}
          AUTH: ${{ steps.changes.outputs.auth }}
        run: |
          refs=""
          [ "$PAYMENTS" = "true" ] && refs="$refs libs/payments"
          [ "$AUTH" = "true" ] && refs="$refs libs/auth"
          echo "refs=$refs" >> "$GITHUB_OUTPUT"
      - name: Run tests over changed projects and their dependents
        run: |
          for ref in ${{ steps.refs.outputs.refs }}; do
            smith run "${ref%/*}" "${ref#*/}" test --downstream
          done
```

Each `--downstream` run includes the seed project itself plus its
transitive dependents that declare `test`, in one ordinary plan per
invocation. If several projects change, you can also run a namespace-wide
`smith run <ns> <target> --downstream` once instead of looping. Remember
to combine path mappings with fallbacks for shared files (a root
`Dockerfile` or shared schema change may need explicit filter entries for
every affected project).

## Workflows: release choreography

Workflows are named, ordered sequences of cross-project target runs,
defined in `workflows/*.yml` at the repo root:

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

```sh
smith run workflow release graph ship   # preview exact execution order, run nothing
smith run workflow release ship --env prod
```

Steps run top to bottom; within each step the ordinary target closure
applies (topological order, deduped within the step, trust-gated, cached).
A step naming a target the project does not declare is a hard error before
anything runs, and the first failing step aborts later steps.

The dividing rule: **`depends_on` is for ordering that is always true;
workflows are for sequences that only apply to a specific action** such as
a release. See [Workflows](workflows.md) for the full schema rules, the
exact cross-step execution semantics, and the CI example.

## Trust: vetting what runs

Smith installs executable code — a type's steps run as shell commands on
your machine — so running is gated on trust. Installed types are untrusted
by default:

```text
$ smith run apps shop-api build
smith: refusing to run: 1 type(s) not trusted:
  python/astral/lib@1  (untrusted — installed from registry "types" via github)
inspect: smith help <ns> <name>   trust: smith trust <ref>   (or smith trust --all)
```

The gate runs before anything executes and covers every run form — one
project, a namespace, the whole repo, attachments, workflows, and
dependency projects pulled in through the closure. Inspect what installed,
vet it, then trust it:

```sh
smith types python/astral/lib@1        # exactly what would run
smith trust python/astral/lib@1        # the "I vetted this code" act
```

Trusting records the ingot's hash, your username, and a timestamp in a
marker under `.smith/trust/` — per-user, fenced out of git by a `.gitignore`
block smith maintains. Trust is bound to the content: a later re-sync that
lands different bytes (publisher churn, another source) turns the marker
`stale` and re-triggers the gate, because trust means "I vetted *this*
code", not a name. Types fetched from a local `path` registry are trusted
automatically at install time; remote git sources are never auto-trusted.

`SMITH_AUTO_TRUST=1` bypasses the gate — the CI escape hatch, set it in the
workflow environment rather than a shell profile. Inspection never blocks
on trust: `smith trust` lists statuses, `smith types` annotates them,
`smith doctor` reports them as findings, and `tree` / `list` / `help` /
`context` stay usable on an untrusted repo — looking is part of deciding.

## Passing arguments: `--`

Everything after a standalone `--` is captured verbatim and handed to the
steps as one shell-quoted string, `$SMITH_CLI_ARGS`:

```sh
smith run libs payments test -- -k refunds -x
```

Inside a step, `$SMITH_CLI_ARGS` expands to `-k refunds -x`. The value is
also available as the template variable `{{.SMITH_CLI_ARGS}}`, always
defined (empty when you pass nothing). Smith quotes the tokens so they
survive the trip through `sh -c` intact. Use it to forward flags to the
underlying tool without adding parameters to the type.

## Flags on run commands

- `--env <name>` — select an [environment](environments.md). Overrides
  `$SMITH_ENV` and the repo default.
- `--parallel N` — run up to `N` DAG-ready targets at once (default `1`).
  At the default `1`, Smith runs serially in topological order with live
  output and stops immediately on the first failure. With `N > 1`, a target
  starts as soon as all its `depends_on` prerequisites (type and manifest)
  have finished and a slot is free. For `N > 1` each target's stdout and
  stderr are captured and printed together as one block when the node
  finishes (so blocks never interleave, though their order follows
  completion time), steps get `/dev/null` as stdin, and on the first failure
  Smith stops starting new targets while letting already-running targets
  finish cleanly and record their cache entries. `N < 1` is an error.
  `depends_on` is also the parallelism-safety boundary: two targets whose
  steps write the same files or mutate a shared resource (like a shared root
  virtualenv) must be ordered with `depends_on`, or run with `--parallel 1`.
- `--force` / `-f` — bypass the dirty cache; every target runs.
- `--silent` — suppress the `$ command` echo of each step.

## Help without leaving the terminal

```sh
smith help libs payments        # the project: smith.yml help:, vars, env, docs
smith help libs payments test   # one target: rendered steps, vars used, docs
```

Help content is always markdown. It renders through `$SMITH_MD_PAGER`
(default: `glow` when on PATH) and pages through `$SMITH_PAGER` (default:
`$PAGER`, then `less -R`, then `more`), the renderer piping into the pager
— so `SMITH_MD_PAGER=glow SMITH_PAGER=less` renders then pages. With no
pager, output goes straight to stdout. The generated summary is built from
your actual configuration; types can add their own pages under `help/` in
the type directory, namespaces ship `.smith/help/<namespace>.md`, and
projects carry a `help:` key in smith.yml.
