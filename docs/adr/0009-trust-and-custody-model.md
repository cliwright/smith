# 9. Custody chain and explicit, hash-bound trust markers

Date: 2026-12-27 (trust model decided 2026-10-22; recorded now)
Status: accepted

## Context

Smith installs ingots from registries and runs shell steps from them. Those
steps execute arbitrary code on a developer's machine and in CI.

Two separate risks exist:

1. **Tampering or drift in transit and on disk.** A corrupted download or a
   locally edited `.smith/types/` tree could differ from what the registry
   published.
2. **Running code the user has not reviewed.** Even a bit-for-bit valid
   download is still code from a remote source. Cryptographic hashes prove
   integrity, not that the content is benign.

Smith can verify integrity automatically. It cannot decide for a user that
remote code is safe to run.

## Decision

Integrity uses a three-link custody chain. Execution adds a separate trust
gate on top of it.

### Custody chain (integrity)

1. **Registry hash.** For `index` registries, `registry.json` carries the
   ingot's sha256. For `git` and `path` registries, the `.sha256` sidecar
   hashes the `.ingot` file.
2. **Lock pin.** `smith sync` verifies the fetched ingot against that hash,
   installs it under `.smith/types/<name>@v<N>/`, and writes the sha256 pin
   into `.smith/lock.json`. The lock stores only integrity pins, keyed by
   `name@version`.
3. **Load-time verification.** Before using a type, Smith checks the
   installed tree against the lock: the ingot matches the pin, and unpacked
   files match the ingot. Drift is a hard error pointing at `smith sync`.

### Trust gate (permission to execute)

- **Untrusted by default for remote types.** A type is not runnable until a
  valid trust marker exists for its exact content hash.
- **Hash-bound markers in `.smith/trust/`.** `smith trust <ref>` or
  `smith trust --all` writes a marker file per flat ref name containing
  `<sha256> <user> <timestamp>`. Markers live outside `.smith/types/` so
  custody checks never flag them as drift, and `sync --force` does not
  delete them. Smith adds `.smith/trust/` to `.gitignore` with a fenced
  block so markers stay per-user and per-clone.
- **A content change invalidates trust.** If a re-sync lands different
  bytes, the old marker no longer matches the installed hash. The user must
  review and trust again.
- **Local `path` registries are auto-trusted at install.** Code on the
  developer's own disk is treated as authored or deliberately placed by
  them. `smith fork` also relies on this, which is why `fork` prints copied
  scripts for review (ADR 0003).
- **Trusting requires custody to pass.** `smith trust` refuses to mark
  drifted or lock-mismatching content.
- **All run paths pass through one gate.** `executePlan` checks every type
  in the plan's transitive closure before `Plan.Execute`. Project,
  namespace, repo, attachment, and workflow runs all share it.
- **Inspection never blocks on trust.** `list`, `tree`, `help`, `context`,
  and `doctor` work on untrusted repos and show trust status.
- **CI escape hatch: `SMITH_AUTO_TRUST=1`.** Exact value `1` skips the trust
  gate without writing markers. It is an environment variable only, never
  a template variable. `smith doctor` and inspection views report when it
  is active.

Rejected alternatives:

- **Storing trust in `.smith/lock.json`.** The lock is committed and shared.
  Trust must be a per-person decision that does not churn git diffs.
- **A `.trusted` marker beside files in `.smith/types/`.** It would sit
  inside the tree that custody checks compare to the ingot.
- **Revoking via a separate `untrust` command in v1.** Deleting the marker
  file revokes trust. It can be added later without breaking markers.

Templates are separate from executable ingots. Jig templates render as
inert data with no hooks at render time. (Templates ship inside type ingots
alongside code, which is why ingot integrity is still verified.)

## Consequences

- A fresh clone that commits `.smith/lock.json` and `.smith/types/` can
  inspect offline. A developer must run `smith trust` once per clone
  before executing remote types.
- CI can run with `SMITH_AUTO_TRUST=1` or run `smith trust --all` in its job
  setup. Setting `SMITH_AUTO_TRUST=1` in a developer's shell profile is
  discouraged because it disables the review gate everywhere.
- Type updates require re-trust. This is intentional friction when upstream
  bytes change.
