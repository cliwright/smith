# Command reference

## Setup and maintenance

| Command | What it does |
|---|---|
| `smith init` | Create `.smith/repo.yml` (seeds roots and a registry) and an empty `.smith/lock.json`. No-op with a message if `.smith/repo.yml` already exists. |
| `smith new <language>/<flavor>/<kind>` | Render a jig template in-process (no hooks, no `PATH` tool needed). Resolution: local path registries first (`templates.path` override, else smelted sidecar-verified ingot under `types.path`, else unsmelted source `template/` at current version), then index and git registries in list order. Kinds map to roots: `lib`→`libs`, `tool`→`tools`, `service`→`services`, `image`→`images`, `infra`→`infra`, `type`→`types` (`type` scaffolds a type source tree and never adds `types/` to `project_roots`). Only `--vars-file <file.json>` (JSON object of string values) is non-interactive: omitting it prompts for every variable. `--var key=value` presets single values and overrides the vars file. `--version N` selects jig `v<N>` for `templates.path` or type version `N` for bundled templates (default latest/current). Never runs `smith sync` or `smith trust`. |
| `smith fork <language>/<flavor>/<kind>` | Copy a published type into the repo's first local path registry as the starting point for authoring. Resolves registries like `smith new` and unpacks the whole verified ingot (an ingot is the complete type source). Without `--as` the tree lands under the fetched name and version and shadows the published type (local registries win); `--as <language>/<flavor>/<kind>` renames it, resetting the version to 1. `--version N` pins an older published version (default: latest). Refuses to overwrite an existing directory; validates the landed tree and prints its `scripts/` for review — local types are trusted implicitly. |
| `smith sync [name@version …]` | Fetch types (ingot + hash sidecar) into `.smith/types/` and pin them in `.smith/lock.json`. With arguments, sync only those types. Unions fetched types' `tools` into `repo.yml`. |
| `smith sync --force` | Delete the lock and `.smith/types/`, then rebuild from scratch. Takes no type arguments. |
| `smith clean` | Remove `.smith/cache` (cached target closure and output hashes). The next run re-executes targets and rebuilds the cache. Does not delete build outputs. Reports `removed .smith/cache` or `nothing to clean`. |
| `smith smelt --type <name>` / `smith smelt --all` | Pack registry types into their ingots + sidecars + metadata capsules, enforcing that path and file agree on the type name; the version comes from each `project-type.json`. `--validate` checks without writing. |
| `smith doctor` | Probe every tool your repo needs (repo `tools` plus all type `tools`) as an aligned `✓/✗` table with parsed versions. Types may declare an explicit probe (`{"name", "command", "version_pattern"}`); the default is `<name> --version`. Non-zero exit when anything is missing. |
| `smith --version` | Print the Smith binary version. |

## Seeing the repo

| Command | What it does |
|---|---|
| `smith list` | Print the declared namespaces (project roots) plus the reserved `repo`, under a "Project directories:" heading, each annotated `name -- description` from the root's optional `description:` key in repo.yml. |
| `smith list <ns>` | List one namespace's projects, annotated with their smith.yml descriptions. `smith list repo` lists the repo attachments. |
| `smith list <ns> <name>` / `smith list repo <alias>` | List one project's (or attachment's) targets: a ` -- ns/name - description -- ` banner (bold on a terminal) then a `targets:` section with indented `name -- description` lines. |
| `smith list --projects` / `-p` | Print every discovered project as its `<ns>/<name>` ref, sorted, annotated with its smith.yml `description:` when set. Cheap discovery only. |
| `smith list --all` | Print every target in the workspace as `ns/name:target` lines (attachments as `repo/<alias>:target`; grep-able index; machine-plain). Resolves types; needs a synced lock. |
| `smith tree` | Print the discovered repo: roots, projects, type refs, dependencies. |
| `smith tree <ns>` | Print one namespace's directory subtree. |
| `smith tree <ns> <name>` | Print the dependency tree rooted at the project — "what I need". Pure manifest inspection; repeated subtrees expand once, later occurrences are marked `(seen above)`. `--plain` prints the closure as a flat dependency-first list (leaves first, seed last). |
| `smith tree <ns> <name> --downstream` | The reverse view — "what needs me": the seed plus everything that transitively depends on it. `--plain` prints the flat dependency-first list (seed first). This is the set `smith run <ns> <name> <target> --downstream` runs over. |
| `smith tree --show-deps` | Add a `Dependencies:` section with one line per `depends_on` entry (scoped to the shown tree on the narrowed views). |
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
remote registries (index or git) are never auto-trusted. Trust lives in per-user markers
under `.smith/trust/` (kept out of git by a fenced `.gitignore` block) and
is bound to the content's hash: a re-sync that lands different bytes turns
the marker stale and re-triggers the gate. `SMITH_AUTO_TRUST=1` bypasses
the gate — the CI escape hatch; set it in the workflow environment, not a
shell profile. Inspection never blocks on trust: `smith trust` lists
statuses, `smith types` annotates them, `smith doctor` reports them, and
`tree` / `list` / `help` / `context` stay usable on an untrusted repo.

## Running

All runs go through the `run` verb; word count selects the scope. Project
references are always namespaced (`<namespace>/<name>`). Runs accept
`--env <name>`. See [Workflows](workflows.md) for workflow file rules and
execution semantics.

| Command | What it does |
|---|---|
| `smith run <target>` | Run a target repo-wide, in dependency order. |
| `smith run <ns> <target>` | Run a target on every project in the namespace that declares it; others are skipped and reported. |
| `smith run <ns> <name> <target>` | Run a target on one project, dependencies first. |
| `smith run <ns> [<name>] <target> --downstream` | Flip the fan-out: run on what depends on the addressed project (or namespace) — the scope plus its transitive dependents, seed(s) first, non-declarers skipped and reported (`ran 3, skipped 1 … downstream of "libs/oranges"`). Errors at repo scope, for attachments, and for workflows. Preview the set with `smith tree <ns> <name> --downstream`. |
| `smith run … -- <args…>` | Pass everything after `--` to the steps as `$SMITH_CLI_ARGS` (also `{{.SMITH_CLI_ARGS}}`). |
| `smith run repo <alias> <target>` | Run an attachment (repo-level target). |
| `smith run workflow` | List the repo's workflows. |
| `smith run workflow <name>` | Show one workflow's targets and steps. |
| `smith run workflow <name> <target>` | Run a workflow target: its steps top to bottom, each through the ordinary closure. |
| `smith run workflow <name> graph <target>` | Preview the execution order for a workflow target; builds the plans but never runs them. |
| `smith help` | Root help — the command tree. |
| `smith help <ns>` | Namespace help: renders `.smith/help/<ns>.md` (markdown, through the display pipeline); without the file, the project listing plus a hint. `smith help repo` reads `.smith/help/repo.md`. |
| `smith help <ns> <name>` | Project help: the manifest's `help:` text, then the generated summary (variables, environment), then the type's `help/project.md`. Attachments: `smith help repo <alias>`. |
| `smith help <ns> <name> <target>` | Target help: rendered steps, vars used, plus the type's `help/<target>.md`. |
| `smith context` · `smith context <ns> <name>` · `smith context repo <alias>` | Print the resolved environment for the repo or one project/attachment instead of running. |

## Help and agent guides

| Command | What it does |
|---|---|
| `smith agents` | Print the agent onboarding guide embedded in this binary: model, trust rules, non-interactive scaffolding and runs, cache and `--parallel` behavior, orientation commands. Stable and offline. |
| `smith docs` / `smith docs <page>` | With no page, list embedded documentation page names. With a page (`.md` optional), print it as raw markdown. Pages always match this binary's version. ADRs are on the web site. |
| `smith help [<ns> [<name> [<target>]]]` | Project, namespace, target, or root help rendered as markdown through `$SMITH_MD_PAGER` (default `glow` if installed) and `$SMITH_PAGER` (default `$PAGER`, `less -R`, or `more`). Set `SMITH_MD_PAGER=cat SMITH_PAGER=cat` for unpaged output. |

## Global flags

| Flag | Effect |
|---|---|
| `--env <name>` | Select the environment. Beats `$SMITH_ENV` and `smith_env.default`. |
| `--parallel N` | Run up to `N` DAG-ready targets concurrently (default `1` = serial, live output, immediate fail-fast). For `N > 1`: captures each node's output into one block printed on completion, runs with `/dev/null` stdin, and on failure stops starting new nodes while letting running nodes finish. `N < 1` is an error. Long form only. |
| `--force`, `-f` | Bypass the dirty cache: run every target even when its inputs are unchanged and its `generates` outputs still exist (successful runs still refresh the cache). On `smith sync` the flag is a local flag — clean-slate re-fetch — and shadows this meaning. |
| `--silent` | Suppress the `$ command` echo of each step; headers, status lines, and step output are unaffected. |

## Run output

Serial runs print a header per node (`==> ns/name:target`, ` (cached)` when
skipped), a `$` echo before each step (green on a terminal), a status line
with duration (`✓` success, `✗` on failure), and a summary —
`ran N[, cached M][, skip reports] — 0.4s`, where `ran` counts executed
nodes (prerequisites included). Parallel runs (`--parallel N`, `N > 1`)
print `(cached)` headers immediately and one captured block per node when
it finishes, and drain in-flight nodes on failure. Colors are ANSI when
stdout is a terminal and `NO_COLOR` is unset; piped output is plain.

## Schemas

`smith.yml` and `project-type.json` are validated against embedded JSON
Schemas at load. Field-by-field constraints and editor setup:
[smith.yml schema reference](smith-yml-schema.md) and
[project-type.json schema reference](project-type-schema.md). Raw
schemas (Draft 2020-12) are published under `https://smith.cliwright.dev/schemas/`:
`project-manifest.v1.json`, `project-type.v1.json`, `repo-config.v1.json`,
`workflow.v1.json`, and `lock.v1.json`.

## Rules the CLI follows

- Normal output goes to stdout. Runs are serial by default; `--parallel N`
  opts into concurrent scheduling.
- Errors describe themselves and suggest the fix (`smith list`, `smith
  sync`); Smith never dumps a usage tree for runtime errors.
- Reserved words live only after `run`: `repo` and `workflow` (synthetic
  namespaces), `graph` (inside `run workflow <name>`). Subcommand names
  never collide with projects — the run grammar is closed.
- Exact matches only; no fuzzy guessing.
