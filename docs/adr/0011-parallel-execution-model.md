# 11. Parallel execution: DAG readiness, captured blocks, and drain-on-failure

Date: 2026-12-27
Status: accepted

## Context

Running targets serially makes workspace-wide `test` or `lint` pay the sum
of every project's runtime. Projects often have independent test or build
steps that could run at the same time.

Parallel execution changes more than scheduling. Running N shell commands
at once affects terminal output, keyboard input, failure handling, and
shared cache files. Users also expect `--parallel` on a monorepo tool. The
flag existed in the CLI before its implementation, but warned and ran
serially.

Detailed mechanics live in the monorepo spec
`docs/specs/features/parallel-execution.md`. This ADR records the model
choices and rejected alternatives.

## Decision

- **The DAG is the parallelism and safety contract.** A node may run as
  soon as every prerequisite in its plan edges (`Plan.edges`, which merges
  type `depends_on` and manifest cross-project `depends_on`) has completed
  and a worker slot is free. Smith does not use "has `depends_on` = serial".
  It also does not run file-lock schedulers or guess conflicts from
  `generates` globs, and it does not serialize all `working_dir: repo`
  targets. Steps that share mutable files or resources must be ordered by
  `depends_on` or run with `--parallel 1`.
- **Ready-set worker pool, not wave barriers.** `--parallel N` (`N >= 2`)
  caps concurrent node executions at `N`. Wave barriers are rejected
  because a slow node in one topological level would stall unrelated fast
  nodes in the next. `--parallel N` with `N < 1` is a hard error.
- **`--parallel 1` (the default) stays the serial loop.** Serial runs keep
  topological order, live interactive stdio, immediate fail-fast, and the
  exact existing output. Auto or CPU-count default is left for later.
- **Captured output blocks for parallel runs.** Each parallel worker runs
  its steps sequentially with stdout and stderr writing into one shared
  `bytes.Buffer`. The coordinator prints one contiguous block per node on
  completion: header, `$ step` echoes (unless `--silent`), captured output,
  and status line. Blocks appear in completion order. Live interleaved
  streaming is rejected as unreadable and hard to test. The trade-off is
  that long steps show no live output until they exit.
- **Stdin is `/dev/null` for parallel workers.** Background processes must
  not read or compete for the user's terminal. Interactive targets run
  with `--parallel 1`.
- **Drain in-flight work on failure, do not cancel it.** The first failure
  stops scheduling new nodes. Already-running steps finish without having
  their contexts cancelled. Killing compilers mid-write can leave partial
  output files. Successful in-flight nodes still record cache entries.
  After all in-flight nodes finish, the run saves the cache and returns the
  first error. Failed nodes record nothing.
- **The coordinator owns shared state.** Only the coordinator goroutine
  touches closure chains (`chain`), the cache `Store`, `Stats`, and `out`.
  Workers get immutable inputs and return results over a channel. Cache
  hits are resolved by the coordinator inline without using worker slots.
  Only successful cacheable nodes write cache entries, which prevents
  concurrent map writes and keeps `targets.json` whole-file writes safe.

## Consequences

- Default runs behave exactly as before. Users opt into concurrency with
  `--parallel N`.
- Cache files written by serial and parallel runs are interchangeable and
  produce the same closure and output hashes for the same inputs.
- Users debugging a noisy or interactive target can run `--parallel 1` to
  get live streaming and terminal input back.
- Parallel runs can exit later after a failure than serial fail-fast runs,
  because already-started work finishes cleanly. That is accepted in
  exchange for intact build artifacts.
