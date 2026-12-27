# 10. Content-addressed dirty caching with opt-in `inputs` and output checks

Date: 2026-12-27 (decisions 2026-12-07 and 2026-12-26; recorded now)
Status: accepted

## Context

Running `smith <target>` executes the whole prerequisite closure every
time. In a monorepo this repeats unchanged work on every edit-test loop.
Make solves this with file modification times. Pants and Bazel use
content-addressed input hashing and declared outputs.

Smith needs caching that behaves predictably across branch switches and
CI checkouts. It must not skip side-effecting commands such as `deploy` or
`publish`. It also must not skip a build after its output files were
deleted.

Detailed mechanics live in the monorepo spec
`docs/specs/features/dirty-caching.md`. This ADR records the model choices
and rejected alternatives.

## Decision

- **A type opts a target in by declaring `inputs`.** `project-type.json`
  targets accept `inputs` globs and optional `generates` globs, both
  resolved relative to the project directory (even when `working_dir` is
  `repo`). A target with no `inputs` is never cached and always runs.
  There is no default input set and no `cache` key on `project-type.json`
  targets.
- **A skip requires a matching closure hash.** Closure hash =
  `hash(own fingerprint + sorted prerequisite closure hashes)`. Own
  fingerprint covers sorted `(path, content sha256)` input pairs, rendered
  steps, and Smith-controlled environment layers (dotenv layers, type or
  include environment, manifest environment, computed `SMITH_*` variables
  including `SMITH_CLI_ARGS` and `SMITH_ENV`). A dirty prerequisite dirties
  its dependents without separate bookkeeping.
- **The ambient process environment is excluded from the hash.**
  `os.Environ()` contains volatile session state such as terminal settings
  and `PATH` tweaks that would prevent cache hits. A step that reads an
  undeclared variable will not rebuild when that variable changes. Authors
  declare values they depend on through `inputs`, `params`, or
  `environment`.
- **`generates` must also be intact on a warm hit.** For a target declaring
  `generates`, every pattern must still match at least one file, and the
  content hash of matched output files must equal the stored output hash.
  This catches deleted outputs (`git clean`, `rm`, `clean` targets, branch
  switches) and edited outputs. Targets without `generates` skip on closure
  hash alone. Targets declaring `generates` should keep globs narrow and
  disjoint from `inputs`.
- **A project opts out per target in `smith.yml` `cache`.** Setting
  `cache: {<target>: false}` disables skipping and cache recording for that
  target in that project. Keys use the same target refs as `exclude`,
  including `<namespace>.<target>` for includes. Unknown keys are hard
  errors. An opted-out target still computes its closure hash for
  dependents. `cache: true` cannot make an input-less target cacheable.
- **Cache state is machine-local and only success records.** Entries live
  in `.smith/cache/targets.json` (store `version: 2`), gitignored by a
  fenced block. Only successful runs write entries. A failed run still
  persists entries for nodes that succeeded before the abort. Loading a
  store with a different version resets to a cold cache; malformed JSON is
  a hard error.
- **`--force` (`-f`) bypasses reads and refreshes writes.** Every target
  runs and updates its cache entry on success. `smith clean` deletes
  `.smith/cache` and never touches build outputs.

Rejected alternatives:

- **mtime comparison.** Breaks on branch switches and fresh checkouts.
- **Caching targets that omit `inputs`.** Side-effecting targets would
  silently stop running.
- **A type-level `cache: false` flag.** Omitting `inputs` already opts the
  type out cleanly. Per-project opt-out belongs in `smith.yml` because it
  is the consumer's choice.
- **Hashing all of `os.Environ()`.** Makes cache hits nearly impossible.

## Consequences

- Type authors must write honest `inputs` globs and narrow, non-overlapping
  `generates` globs. Incomplete `inputs` can produce stale skips; `--force`
  is the manual override.
- Outputs are content-hashed on warm checks. Keep `generates` away from
  huge trees.
- First runs after a clone or a cache format version bump run cold. That is
  expected.
