# Command reference

## Setup and maintenance

| Command | What it does |
|---|---|
| `smith init` | Create `.smith/repo.yml` (seeds roots and a registry) and an empty lock. No-op if the repo is already initialized. |
| `smith new <language>/<flavor>/<kind>` | Scaffold a project from a jig template: the registry's local `templates.path` override, else the type's smelted (sidecar-verified) ingot under `types.path`, else its unsmelted source `template/` tree. Kinds: `lib`, `tool`, `service`, `image`, `infra`, `type`. `--version N` picks the template version (default: latest); `--vars-file` renders non-interactively, `--var key=value` overrides single values. `type` scaffolds a project type instead of a project. |
| `smith sync [name@version …]` | Fetch types (ingot + hash sidecar) into `.smith/types/` and pin them in `.smith/lock.json`. With arguments, sync only those types. Unions fetched types' `tools` into `repo.yml`. |
| `smith sync --force` | Delete the lock and `.smith/types/`, then rebuild from scratch. Takes no type arguments. |
| `smith clean` | Remove `.smith/cache` (the dirty cache of target closure hashes). The next run re-executes everything and rebuilds it. Reports `removed .smith/cache` or that there was nothing to clean. |
| `smith smelt --type <name>` / `smith smelt --all` | Pack registry types into their ingots + sidecars + metadata capsules, enforcing that path and file agree on the type name; the version comes from each `project-type.json`. `--validate` checks without writing. |
| `smith doctor` | Probe every tool your repo needs (repo `tools` plus all type `tools`) as an aligned `✓/✗` table with parsed versions. Types may declare an explicit probe (`{"name", "command", "version_pattern"}`); the default is `<name> --version`. Non-zero exit when anything is missing. |
| `smith version` | Print the Smith version. |

## Seeing the repo

| Command | What it does |
|---|---|
| `smith list` | Print the declared namespaces (project roots) plus the reserved `repo`, under a "Project directories:" heading, each annotated `name -- description` from the root's optional `description:` key in repo.yml. |
| `smith list --projects` / `-p` | Print every discovered project, sorted, annotated with its smith.yml `description:` when set. Cheap discovery only. |
| `smith list --all` | Print every target in the workspace as `name:target` lines (grep-able index; machine-plain). Resolves types; needs a synced lock. |
| `smith tree` | Print the discovered repo: roots, projects, type refs, dependencies. |
| `smith tree --show-deps` | Add a `Dependencies:` section with one line per `depends_on` entry. |
| `smith types` | List installed types with lock and trust status: `[pinned / not pinned / hash mismatch — run smith sync, trusted / untrusted / stale]`. |
| `smith types <name>` | List the installed versions of one type. |
| `smith types <name>@<version>` | Full detail: description, tools, params, environment, targets, depends_on, status, trust. |
| `smith types --remote [<name>]` | List what the configured registries offer instead of what's installed: one `name@version  description  [registry]` line per published version, in sync's resolution order (a ref offered by several registries shows only the winner). Index and path registries only — git registries have no catalog and are noted as not listable. `name@version` detail is installed-only: sync it first. |

## Trust

| Command | What it does |
|---|---|
| `smith trust` | List installed types and their trust status: `trusted (by <user> at <time>)`, `untrusted`, or `stale — content changed`. |
| `smith trust <name>@<version>` | Trust one installed type — the explicit "I vetted this code" act. Refused when the installed copy fails the custody check; run `smith sync` first. |
| `smith trust --all` | Trust every installed type whose custody holds; broken installs are skipped with a warning. |

Installed types are untrusted by default, and a run that resolves an
untrusted or stale type refuses to start — before anything executes —
naming the types and pointing at `smith trust`. `smith sync` auto-trusts
types fetched from a local `path` registry (they came from your own disk);
remote git sources are never auto-trusted. Trust lives in per-user markers
under `.smith/trust/` (kept out of git by a fenced `.gitignore` block) and
is bound to the content's hash: a re-sync that lands different bytes turns
the marker stale and re-triggers the gate. `SMITH_AUTO_TRUST=1` bypasses
the gate — the CI escape hatch; set it in the workflow environment, not a
shell profile. Inspection never blocks on trust: `smith trust` lists
statuses, `smith types` annotates them, `smith doctor` reports them, and
`tree` / `list` / `help` / `--context` stay usable on an untrusted repo.

## Running

All run commands accept `--env <name>` and `--context`.

| Command | What it does |
|---|---|
| `smith <name>` | List one project's targets: a ` -- name - description -- ` banner (smith.yml `description:`, bold on a terminal) then a `targets:` section with indented `name -- description` lines. |
| `smith <name> <target>` | Run a target on one project, dependencies first. Works with or without the namespace: `smith libs auth test` ≡ `smith auth test`. |
| `smith <name> help` / `smith <name> <target> help` | Show generated help (variables, rendered steps) plus the type's `help/*.md`, via `glow` and a pager when available. |
| `smith <ns> <target>` | Run a target on every project in the namespace that declares it; others are skipped and reported. |
| `smith <target>` | Run a target repo-wide, in dependency order. |
| `smith <name> <target> -- <args…>` | Pass everything after `--` to the steps as `$SMITH_CLI_ARGS` (also `{{.SMITH_CLI_ARGS}}`). |
| `smith <name> impact` | Print the project's transitive dependents, one per line, dependency-first (seed first). Pure graph inspection — works with nothing installed. |
| `smith <name> impact <target>` | Run `<target>` over the downstream closure as one plan: seed first, closure members without the target skipped and reported (`ran 3, skipped 1 … downstream of "oranges"`); the trust gate and fail-fast apply. `impact` is reserved, like `list`/`help`. |
| `smith repo` / `smith repo list` | List attachment aliases. |
| `smith repo <alias> <target>` | Run an attachment (repo-level target). |
| `smith services` / `smith services list` | List service definitions. |
| `smith services <name>` | Show one service's components and their targets. |
| `smith services <name> <target>` | Run a service target (`build`, `test`, `lint`, `push`, `plan`, `deploy`, `destroy`) across components. |
| `smith services <name> graph` | Show the component dependency graph. |
| `smith services <name> graph <target>` | Preview the execution order for a service target; builds the plan but never runs it. |
| `smith --context` · `smith <name> --context` · `smith <name> <target> --context` | Print the resolved environment for the repo, a project, or a target instead of running. |

## Global flags

| Flag | Effect |
|---|---|
| `--env <name>` | Select the environment. Beats `$SMITH_ENV` and `smith_env.default`. |
| `--context` | Show the resolved environment for the addressed scope. |
| `--parallel N` | Accepted for future use; today Smith warns and runs serially. Long form only. |
| `--force`, `-f` | Bypass the dirty cache: run every target even when its inputs are unchanged (successful runs still refresh the cache). On `smith sync` the flag is a local flag — clean-slate re-fetch — and shadows this meaning. |
| `--silent` | Suppress the `$ command` echo of each step; headers, status lines, and step output are unaffected. |
| `--description`, `-d` | Print the addressed project's `description:` from its smith.yml (`smith <name> -d` or `smith <ns> <name> -d`). |

## Run output

A run prints a header per node (`==> project:target`, ` (cached)` when
skipped), a `$` echo before each step (green on a terminal), a status line
with duration (`✓` success, `✗` before the fail-fast abort), and a final
summary — `ran N[, cached M][, skip reports] — 0.4s`, where `ran` counts
executed nodes (prerequisites included). Colors are ANSI when stdout is a
terminal and `NO_COLOR` is unset; piped output is plain.

## Rules the CLI follows

- All output goes to stdout; runs are serial and fail-fast.
- Errors describe themselves and suggest the fix (`smith list`, `smith
  sync`); Smith never dumps a usage tree for runtime errors.
- Reserved words: `repo`, `services` (namespaces), `list`, `help`, `impact`
  (grammar positions), `graph` (inside `services <name>`). Command names
  beat same-named projects.
- Exact matches only; no fuzzy guessing.
