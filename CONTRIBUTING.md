# Contributing to smith

Thanks for your interest. smith is a deliberately small tool, and the
contribution process is designed to keep it that way.

## The short version

- **Bug fixes, docs, and tests:** open a pull request directly. No ceremony
  needed.
- **Features and behavior changes:** open an **RFC issue first**, no code.
  Pull requests implementing an un-discussed feature will be closed.

## RFC-first for features

smith's scope is a design decision, not an accident — see the
[docs](https://smith.cliwright.dev), the core concepts page in particular.
Smith's bet is that behavior comes from versioned project types while the
tool itself stays small: discovery, the graph, scheduling, environments.
Before writing an RFC, please check whether what you want belongs in a
project *type* (which you can author and share yourself) rather than in
smith.

An RFC is a GitHub issue titled `RFC: <feature>` describing:

1. **What it should do** — the behavior, from a user's point of view.
2. **Why it's beneficial** — the problem you hit, and why it belongs in
   smith rather than in a type or in your own tooling around smith.

No implementation, no code sketches needed. The discussion happens on the
issue.

## The mirror

smith is developed in a private monorepo; the GitHub repository is a
published mirror, kept in sync automatically. Pull requests can't be merged
directly — a maintainer imports them into the monorepo (preserving your
authorship) and closes the PR with a link to the imported commit.

## Ground rules for PRs

- Keep it small. smith's codebase is deliberately lean; a fix that needs a
  framework is probably the wrong fix.
- Match the surrounding style, and run `go test ./...`, `go vet ./...`, and
  `gofmt` before opening. A [Taskfile](Taskfile.yml) wraps these —
  `task build`, `task test`, `task fmt`, `task lint` — plus `task docs`
  and `task docs:serve` for the documentation site
  ([go-task](https://taskfile.dev) required; `mise.toml` pins the Go,
  Task, and uv toolchain if you use [mise](https://mise.jdx.dev)).
- Add or update tests for the behavior you're changing.
- Update the docs (and the changelog's Unreleased section) when behavior
  changes.

## License

By contributing, you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE).
