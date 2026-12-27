# 8. Bring your own tools (BYOT): Smith never installs toolchain executables

Date: 2026-12-27 (decision predates v0.1; recorded now)
Status: accepted

## Context

Language teams already manage their own toolchains. Python developers use
`uv` or `pip`. Go developers use `go`. Rust developers use `cargo`. Infra
repositories use `docker` or `tofu`.

If Smith installed and version-locked those tools, it would compete with
mise, asdf, uv, OS package managers, and company-internal setups. That adds
a second source of truth for tool versions. It also increases Smith's
release and maintenance surface before the core build model is proven.

At the same time, types call external executables. Without a declared
contract, users find missing tools one failed step at a time.

## Decision

Smith treats external executables as provided by the host environment:

- **Steps run plain shell commands on `PATH`.** Each step runs as `sh -c`
  with the project's working directory and resolved environment. Smith
  does not download, vendor, or pin language toolchains.
- **Types declare required executables in `tools`.** Each entry is a bare
  name such as `"uv"` or a mapping `{name, command, version_pattern}` with a
  custom version probe. The repo config `.smith/repo.yml` can also declare
  a top-level `tools` list.
- **`smith sync` unions type tools into `repo.yml` `tools`.** It appends
  names idempotently so the repo records what its types need. `smith sync`
  still never installs those executables.
- **`smith doctor` is the preflight check.** It resolves each tool on
  `PATH` and runs its version probe. A bare tool probes `<name> --version`.
  For an explicit probe with a `command` whose first word differs from the
  tool name (for example `uv run ...`), that command executable is checked
  for existence. `doctor` reports present and missing tools and exits
  non-zero when something is missing.
- **Type authors write `tools` for every executable their steps call.**
  Smith does not scan shell strings to guess tools.

One deliberate exception: `smith new` renders templates with the embedded
jig library in-process. Scaffolding needs no template engine on `PATH`.

## Consequences

- Smith stays a single binary with no toolchain installer or version store.
- Users can upgrade `uv` or `go` on their own schedule with their normal
  version manager. They accept responsibility for keeping tools on `PATH`.
- CI and onboarding setups check `smith doctor` early to fail before
  running steps with missing tools.
- Declaring `tools` accurately is part of a type's quality bar. A step that
  calls an undeclared tool fails mid-run with the shell's `command not
  found` instead of a `doctor` finding.
