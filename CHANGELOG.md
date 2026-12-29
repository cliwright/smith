# Changelog

All notable changes to smith are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and smith versions
with [Semantic Versioning](https://semver.org/): breaking library or CLI
changes bump the minor version until 1.0, then the major.

## [Unreleased]

### Changed

- Breaking: all target runs live behind `smith run` with a closed
  word-count grammar — `smith run <target>` (repo-wide), `smith run <ns>
  <target>` (namespace-wide), `smith run <ns> <project> <target>` (one
  project). The bare/positional forms and namespace-free ("crispy")
  addressing are gone; subcommand names can no longer shadow projects
  (ADR 0002)
- Breaking: project names are unique per namespace (not repo-wide); the
  canonical project reference is `<namespace>/<name>` everywhere — CLI,
  manifests, output. `depends_on` entries must be namespaced; bare names
  fail discovery with a migration error
- Breaking: services are replaced by workflows — `workflows/*.yml` with
  open, ordered target sequences (`targets: {ship: [{libs/apples: [test,
  publish]}]}`), run via `smith run workflow <name> <target>`. The closed
  service-target vocabulary and the `services` keyword are gone;
  `services/` is an ordinary namespace again
- Breaking: listing and help are levelled grammars — `smith list [<ns>
  [<name>]]` walks namespaces → projects → targets; `smith help [<ns>
  [<name> [<target>]]]` walks root → namespace (`.smith/help/<ns>.md`) →
  project (new `help:` key in smith.yml) → target. Downstream fan-out
  moves to `smith tree <ns> <name> --downstream` and
  `smith run … --downstream`, and `smith context` / `smith context
  <ns> <name>` replaces the positional forms and the
  `--description`/`--context` flags
- Run headers, `list --projects`, `list --all`, and `tree --show-deps`
  print namespaced refs; steps gain `SMITH_NAMESPACE` (`SMITH_PROJECT`
  stays the bare name)

### Added

- `smith new` renders from remote registries: an index registry resolves
  the version in its catalog (`--version 0`, the default, selects the
  highest published) and verifies the ingot against the catalog hash; a
  git registry reads the current version from the published
  `project-type.json` and verifies the ingot against its `.sha256`
  sidecar. Local path registries still resolve first, so an in-progress
  local type is never shadowed by the published one
- `smith types --remote [<name>]` lists the types the configured registries
  offer — `name@version`, description, and the registry that would serve
  it — for index and path registries; git registries have no catalog and
  are noted as not listable
