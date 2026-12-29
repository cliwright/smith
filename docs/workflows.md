# Workflows

A workflow is a **named, ordered sequence of cross-project target runs**.
Workflows live in `workflows/*.yml` and run with `smith run workflow`.
You use one for choreography that applies only to a specific action — a
release, a rollout, a staged publish — where the order of steps matters
beyond what dependency edges alone express.

## When to use a workflow vs `depends_on`

- **`depends_on` is for ordering that is always true.** If `test` always
  needs `build` first, that belongs in the type's `depends_on` (within one
  type) or the manifest's `depends_on` (between projects). Any run of
  `test` — local, namespace-wide, or inside a workflow — pulls those
  prerequisites in automatically.
- **A workflow is for sequences that are only true for a specific
  action.** Publishing `libs/apples` must happen before pushing
  `images/fruit-basket` during a release, but `publish` must never run on
  a local build. Wiring `publish` into `depends_on` would publish on
  every build; putting it in a workflow target makes it run only when
  someone asks for that release sequence.

A workflow has no build behavior of its own: it never defines shell
commands. Every step names targets declared by a project's type, so the
steps themselves still come from versioned types.

## File location and loading

Workflow files live as arbitrary-named `*.yml` files directly inside the
repo-root `workflows/` directory:

```text
your-repo/
├── workflows/
│   ├── release.yml
│   └── canary.yml
├── libs/
├── images/
└── .smith/repo.yml
```

- Only `*.yml` files directly inside `workflows/` are loaded —
  subdirectories and other file extensions are ignored. A missing
  `workflows/` directory simply means no workflows are defined.
- Workflow files load eagerly with repo context, like manifests. A broken
  file — schema-invalid YAML, a duplicate workflow `name` across files, an
  unknown project ref, or a project listed twice in one workflow target —
  fails loudly at load before anything executes.

## File format

Validated against the JSON Schema published at
`https://smith.cliwright.dev/schemas/workflow.v1.json` (`workflow.schema.json`
in the repo). Root, target lists, and step mappings reject unknown keys
(`additionalProperties: false`).

```yaml
# workflows/release.yml
version: 1
name: release
description: publish apples, then build and ship the fruit-basket image
targets:
  ship:
    - libs/apples: [lint, test, publish]
    - images/fruit-basket: [build, push, copy]
  check:
    - libs/apples: [test]
```

| Field | Required | Rules |
|---|---|---|
| `version` | yes | Always `1`. |
| `name` | yes | Matches `^[a-z][a-z0-9-]*$`. Must be unique across every file in `workflows/` (file names do not scope it). |
| `description` | no | One-line summary shown by `smith run workflow`. |
| `targets` | yes | Map of workflow target name to a non-empty list of steps; at least one entry. |

Workflow target names are **open**: you name them (`ship`, `canary`,
`deploy-prod`, …) following `^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)?$` (one
optional dot segment). There is no fixed vocabulary of target names.

Each step is a single-key mapping of a project ref to a non-empty target
list:

```yaml
- <namespace>/<name>: [<target>, ...]
```

- The key must be the full namespaced `<namespace>/<name>` ref of a
  discovered project in this repository. Repo attachments (`repo/<alias>`)
  cannot be workflow steps.
- Targets are listed in the order you want them treated as step roots;
  every target must be declared by that project's composed types. Dotted
  include targets such as `changelog.build` are ordinary target names
  here.
- A project's target list must not repeat a target, and a project may
  appear **at most once per workflow target**. To run several targets on
  one project in a sequence, list them in its single entry
  (`- libs/apples: [test, publish]`).

## How a run executes

When you run `smith run workflow release ship`:

1. **All plans are built before anything runs.** Smith validates that
   `ship` exists, resolves each step's project and installed types, checks
   that every named target is declared (a missing target is a hard error,
   never a silent skip), and builds the target closure for each step. A
   missing target or dependency cycle in the last step fails the run
   before step 1 executes.
2. **Steps run strictly one after another** in file order, with a header
   for the run and each step:

   ```text
   workflow release — "ship" (2 steps)
   -- step 1/2
   ==> libs/apples:lint
   ...
   -- step 2/2
   ==> images/fruit-basket:build
   ...
   ```

3. **Within a step, the ordinary graph decides order.** Each step is one
   target plan rooted at its `(project, target)` pairs: type `depends_on`
   and manifest `depends_on` prerequisites run first, topologically
   ordered, each node once *within that step's plan*. Independent nodes
   can run concurrently when you pass `--parallel N`, inside each step;
   steps themselves never overlap.
4. **Across steps, plans are separate.** A node pulled into more than one
   step's closure is planned again in the later step. If it is
   [cacheable](project-types.md) and its closure hash and `generates`
   outputs are still intact, dirty caching skips it as `(cached)`;
   otherwise it runs again. Keep cross-step overlap in mind when a shared
   prerequisite is not cacheable.
5. **Fail-fast across the sequence.** The first failing step aborts the
   workflow immediately and later steps do not run.

Everything a normal run gives you applies inside every step: the trust
gate, lock/custody verification, dotenv and `--env` selection, dirty
caching, and `--parallel` / `--force` / `--silent`. Everything after a
standalone `--` is exported to every step's targets as
`$SMITH_CLI_ARGS` / `{{.SMITH_CLI_ARGS}}`, just like any `smith run`.

`--downstream` is not supported on workflows. A workflow already declares
its steps explicitly rather than selecting a graph scope; if you want
downstream fan-out, run it with `smith run <ns> <name> <target> --downstream`.

## Commands and flags

Workflow inspection lives under `smith run workflow` (not `smith list`
or `smith help`):

| Command | What it does |
|---|---|
| `smith run workflow` | List workflows under `Workflows:` with their descriptions (or print a hint to add `workflows/*.yml` when none exist). |
| `smith run workflow <name>` | Show one workflow's description, targets, and steps. |
| `smith run workflow <name> graph <target>` | Preview the exact execution order — one `step N:` list of `<ns>/<name>:<target>` nodes per step — building the plans without executing anything. |
| `smith run workflow <name> <target>` | Run the workflow target's steps top to bottom. |

Flags on `smith run workflow <name> <target>` and `graph`:

- `--env <name>` — select an [environment](environments.md) for every step.
- `--parallel N` — run up to `N` DAG-ready targets concurrently *within*
  each step (default `1`: serial, live output, fail-fast). With `N > 1`,
  step output is captured per node and steps get `/dev/null` stdin.
- `--force` / `-f` — bypass dirty-cache reads in every step (successful
  runs still record fresh cache entries).
- `--silent` — suppress `$ command` echoes inside step output.
- `-- <args…>` — pass arguments through to the targets as `$SMITH_CLI_ARGS`.
- `--downstream` — errors on workflows (see above).

In `graph` previews, global flags such as `--env` resolve rendering
context, but no steps execute.

## Example: release workflow in GitHub Actions

Local and CI invocations are identical — CI is just the command with
secrets and an environment selector:

```yaml
# .github/workflows/release.yml (GitHub Actions workflow file, distinct from workflows/release.yml)
name: release
on:
  push:
    tags: ["v*"]
jobs:
  release:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: "1.25"
      - name: Install smith
        run: go install github.com/cliwright/smith/cmd/smith@latest
      # Commit .smith/types + .smith/lock.json to skip sync on clones; otherwise run:
      # run: smith sync
      - name: Run the release workflow
        env:
          # Required for remote types on a fresh runner — vet what your repo pins
          # and prefer explicit `smith trust --all` (or trust by ref) over blanket bypass.
          SMITH_AUTO_TRUST: "1"
        run: |
          smith trust --all
          smith run workflow release ship --env prod
```

Note the two different "workflow" files in that example: Smith workflow
definitions live in `workflows/*.yml` at the repository root and describe
Smith target sequences; GitHub Actions workflow definitions live in
`.github/workflows/*.yml` and call `smith run workflow …` as one step.
