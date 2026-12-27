# 1. Generated changelogs with git-cliff, delivered as a smith type

Date: 2026-11-18
Status: accepted

## Context

The monorepo used hand-curated Keep-a-Changelog files. The maintainer
moved `[Unreleased]` entries into a version section by hand. This produced
good prose, but it was manual and error-prone. Conventional commit messages
already contain the raw material.

The monorepo holds several tools that release independently (jig first,
then smith and others). Each tool has its own:

- `CHANGELOG.md` in its project directory (`tools/<project>/`), not at the
  repository root,
- tag namespace (`jig/v*`, `smith/v*`),
- release cadence.

A changelog generator must filter commits by path and tags by pattern for
each project. We do not want semantic-release tooling to own version bumps
or the release process. We want one command that turns conventional
commits into a changelog section.

## Decision

Use [git-cliff](https://git-cliff.org) as the changelog generator. It is a
single binary. It parses conventional commits, writes Keep-a-Changelog
style sections, and supports `--include-path` for commits and
`--tag-pattern` for releases.

Usage shape per project:

```sh
git cliff --include-path "tools/jig/**" --tag-pattern "jig/v*" \
  --unreleased --prepend tools/jig/CHANGELOG.md
```

`--unreleased --prepend` regenerates the top section from commits since the
project's latest matching tag. Treat generated output as a draft. The
maintainer still edits the final prose.

Package this capability as a smith project type (a `changelog` kind) so
projects get it as a normal target. At the time of this ADR, the type was
not implemented yet.

Per-project `cliff.toml` files hold their own filters. Jig settled this in
practice with `tools/jig/cliff.toml`, where the tag pattern matches both
`jig/v*` and the mirror's plain `v*`.

## Consequences

- Projects that want generated changelogs must use conventional commits.
  Other paths in the monorepo can stay free-form.
- Each project needs a first matching tag before `--tag-pattern` can group
  per-version sections. Before the first tag, `--unreleased` spans its
  whole matching history.
- Generation enumerates changes. The maintainer still writes the release
  prose.
- Changelog generation runs against the monorepo, where the full history
  and `jig/v*` tags live. The mirror repository is unaffected.
