# 4. Dotenv files are optional; only a selected environment with no overlay is an error

Date: 2026-12-23
Status: accepted

## Context

With `dotenv: true` (in `.smith/repo.yml` or `smith.yml`), Smith originally
required `dotenv/.env` to exist. A missing file failed before any step ran.
The goal was typo-safety: opting in and forgetting the file could leave
steps reading empty variables and failing later with cryptic tool errors.

That rule conflicts with the common `.env` pattern. The file holds local
secrets and is gitignored. This causes two practical failures:

- A fresh clone of a repo with `dotenv: true` cannot run anything until the
  developer creates an empty or placeholder `.env`.
- CI injects variables through the shell environment and usually has no
  `.env` file. CI would fail on every repo that commits `dotenv: true`.

A missing file does not lose variables in CI. The shell environment is the
base layer. Dotenv files sit above it only when they exist. CI-injected
variables reach steps unchanged.

## Decision

**Every dotenv file is optional.** `dotenv: true` means "load the files that
exist". A missing `dotenv/.env` is skipped just like a missing overlay
`dotenv/.<env>.env`. A level that opted in but has no files contributes
nothing.

Smith stays strict in these cases:

- A file that exists is parsed loudly. Malformed lines, invalid keys, and
  duplicate keys are hard errors naming the file and line.
- Selecting an environment (`--env`, `$SMITH_ENV`, or `smith_env.default`)
  that matches no overlay at any enabled level is a hard error
  (`NoOverlayError`). This prevents `smith deploy --env prd` from silently
  running without its environment-specific configuration.

## Consequences

- Repos can commit `dotenv: true` and still work on fresh clones and in CI
  without placeholder files.
- A repo that gitignores its overlays must not set `smith_env.default` unless
  it also commits an overlay file. Setting a default selects that
  environment. With no overlay anywhere, the run fails by design.
- `dotenv.LoadStack` takes no missing-base label, and `Layer` carries an
  `Overlay` flag. A stack can hold an overlay without a base file.
- Rejected: printing a warning when an opted-in level has no files. CI logs
  are full of ignored warnings. The two remaining hard errors catch the
  mistakes that matter.
