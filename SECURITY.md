# Security Policy

## Reporting a vulnerability

Please report vulnerabilities **privately** to **jesse@cliwright.dev** —
not as a public GitHub issue. Include enough detail to reproduce the
problem (smith.yml and type definitions involved, command, smith version,
operating system).

You can expect an acknowledgement within a few days and a fix or a
documented decision before any public disclosure.

## Supported versions

Only the latest release receives security fixes. smith is pre-1.0; pin a
version and update deliberately.

## Scope

smith's security guarantee covers the **custody chain**: the hash
verification from a pinned type's `.sha256` sidecar through the checked-in
lock file to the installed ingot, and the rule that a mismatch anywhere in
that chain is a loud error, never a silent swap. Reports about escaping
those boundaries — or about discovery resolving projects outside the
declared project roots — are very much in scope.

Out of scope, by design: what a project type's steps do when they execute
(steps are shell by definition), and the trust decision of which
registries you sync types from.
