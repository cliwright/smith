# 7. Manifests declare what a project is; types declare how it runs

Date: 2026-12-27 (decision predates v0.1; recorded now)
Status: accepted

## Context

Monorepo tools often let each project define its own build commands. Over
time, projects using the same language drift into slightly different build,
test, and lint invocations. Updating a shared practice then means editing
dozens of projects by hand.

The opposite extreme is a closed plugin or workflow language inside each
project. That forces projects to learn the tool's build language instead of
using their own toolchain.

Smith needs a stable split between project data and build behavior. Teams
can share build behavior without taking away project-level configuration.

## Decision

A project is a directory containing `smith.yml`. Its behavior comes from
one or more versioned project types named `<language>/<flavor>/<kind>@N`:

- **`smith.yml` declares what the project is.** It holds `version`, `name`,
  `type` refs, `include` entries, `depends_on`, `params`, `environment`,
  `working_dir`, `dotenv`, `exclude`, `cache` overrides, and `required.env`.
  It contains **no build commands** and no step lists.
- **`project-type.json` declares how targets run.** It holds target
  `steps`, `inputs`, `generates`, `depends_on` between targets, `tools`,
  `params` defaults, `environment`, `working_dir`, `required.env`, and an
  optional scaffold `template/` shipped beside it.
- **Types are versioned units.** A manifest references a type with
  `name@version` (`python/astral/lib@1`). On disk in a registry source tree,
  the type sits at `<language>/<flavor>/<kind>/project-type.json` with no
  `v<N>` directory. Smith installs ingots under
  `.smith/types/<name>@v<N>/` and pins their hashes in `.smith/lock.json`.
- **Manifests can override values, not step commands.** Manifest params and
  `environment` feed templates in the type's steps. Manifest `working_dir`
  and `cache` override fixed enums or caching switches. Manifest `exclude`
  removes targets. None of these let a manifest inject arbitrary steps.
- **Extra capabilities attach with `include`, not step merging.** A project
  can attach a type under a namespace. Its targets become
  `<namespace>.<target>` with their own params and environment scope.

## Consequences

- Improving a shared build step is a change to one type. Consumers pick it
  up by bumping the version in `smith.yml` and running `smith sync`.
- Project discovery is simple and deterministic. Smith only walks
  `workspace.project_roots` looking for `smith.yml`. Type definitions are
  installed artifacts, not directories traversed as projects.
- Templates own `smith.yml` scaffolding. `smith new` renders the template's
  `smith.yml` and does not generate one itself.
- A type author has a clear contract for what projects may set: declared
  params, declared target names, and the small set of manifest override
  keys. Undeclared params or unknown cache or exclude targets fail loudly.
