# Changelog

All notable changes to smith are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and smith versions
with [Semantic Versioning](https://semver.org/): breaking library or CLI
changes bump the minor version until 1.0, then the major.

## [Unreleased]

### Added

- `smith types --remote [<name>]` lists the types the configured registries
  offer — `name@version`, description, and the registry that would serve
  it — for index and path registries; git registries have no catalog and
  are noted as not listable
