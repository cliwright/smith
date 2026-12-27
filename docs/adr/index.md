# Architecture Decision Records

Why Smith is designed the way it is. ADRs record context, decisions, and
rejected alternatives so settled questions stay settled. Numbers are never
reused. A reversed decision gets a new ADR that supersedes or amends the old
one.

## Accepted

- [1. Generated changelogs with git-cliff, delivered as a smith type](0001-git-cliff-changelogs.md)
- [2. The run grammar: explicit `run` verb, per-namespace names, workflows](0002-run-grammar-namespaces-workflows.md)
- [3. `smith fork`: copy a published type into the local registry tree](0003-fork-types-from-registries.md)
- [4. Dotenv files are optional; only a selected environment with no overlay is an error](0004-dotenv-files-are-optional.md)
- [5. Manifest `required: env`](0005-manifest-required-env.md)
- [6. Type `required: env` (amends 0005)](0006-type-required-env.md)
- [7. Manifests declare what a project is; types declare how it runs](0007-manifest-declares-what-type-declares-how.md)
- [8. Bring your own tools (BYOT): Smith never installs toolchain executables](0008-bring-your-own-tools.md)
- [9. Custody chain and explicit, hash-bound trust markers](0009-trust-and-custody-model.md)
- [10. Content-addressed dirty caching with opt-in `inputs` and output checks](0010-dirty-caching-model.md)
- [11. Parallel execution: DAG readiness, captured blocks, and drain-on-failure](0011-parallel-execution-model.md)
