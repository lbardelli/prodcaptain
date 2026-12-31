---
id: ADR-010
title: Release on the operator's Mac, signed with an SSH release key
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#release-signing-and-acceptance
supersedes: null
---

# ADR-010: Release on the operator's Mac, signed with an SSH release key

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-026](ADR-026-hosted-ci-and-protected-refs.md), in two parts: "There is no hosted CI", as hosted CI now checks pull requests and published releases; and "'Protected tag' means signed tag", as rulesets now also protect release tags. Releases are still built, accepted, signed and published on the operator's Mac, and the rest stands.

**Superseded in part** by [ADR-031](ADR-031-linux-platform-support.md): the release tool builds `linux-amd64` and `linux-arm64` archives beside `darwin-arm64`, not a darwin/arm64 binary only. It still runs, and releases are still built, accepted, signed and published, on the operator's Mac.

## Context

**The brief asks for:**

- a signed binary built from a protected tag;
- a signed extension package;
- private distribution;
- acceptance at release on two unrelated projects and a sandbox, at the commit that ships.

**The operator's decisions (2026-12-14):**

- **No recurring cost.** GitHub Free with a private repository, and no Apple Developer Program.

**The facts that shape the design:**

- **GitHub Free** on a private repository has no tag rulesets, branch protection, environments or artifact attestations, and gives only US$12 of Actions compute a month.
- **Gatekeeper** checks only quarantined files. `gh release download` sets no quarantine flag, and the Go linker signs darwin/arm64 binaries ad hoc.
- **VS Code** does not verify a side-loaded VSIX's signature.
- **Acceptance needs signed-in agent CLIs.** Subscription sign-ins can't move into hosted CI without copying tokens.

## Decision

- **A Go release tool** (`tools/release`) builds, accepts and publishes each release on the operator's Mac. There is no hosted CI.
- **One SSH release key.** A dedicated ed25519 SSH key with a passphrase, `~/.ssh/prodcaptain_release`, signs both the release tag and `checksums.txt`. Its public half is committed in `release/allowed_signers` and embedded in the binary.
- **"Protected tag" means signed tag.** The release tool builds only a tag that:
  - verifies against `allowed_signers`;
  - is at `origin/main`;
  - comes from a clean tree.
- **No Apple notarization.** Installs and updates download with `gh`. `prodcaptain update` verifies the SSH signature and the sha256, then renames the new binary into place.
- **The VSIX is embedded in the signed binary,** and `prodcaptain extension install` installs it.
- **Acceptance** runs with the candidate binary, against the exact bytes built. For a full release (`vX.Y.Z`), `publish` refuses unless the acceptance report names the same sha256. The targets are in [architecture, Release, signing and acceptance](../architecture.md#release-signing-and-acceptance) (D14).
- **Pre-releases.** A beta (`vX.Y.Z-beta.N`) and a test release (`vX.Y.Z-test.N`) are built and signed like a release. They are published as GitHub pre-releases with no acceptance report, and `prodcaptain update` installs one only when it is named. A beta stays, for people to try a release before its acceptance; a test release exists only to test update and rollback, and is deleted afterwards.

## Consequences

- **Recurring cost:** none.
- **Checks.** The factory-run checks on the operator's Mac certify each PR, and the release tool runs the full set again on the tagged commit.
- **No release without the Mac.** No release can be built while the Mac is away.
- **Key loss.** If the key is lost or compromised, a release signed by the old key announces the new one. If the old key is unavailable, the user guide publishes the new key's fingerprint. Keep a passphrase and an offline backup.
- **Browser downloads** are quarantined and blocked by Gatekeeper. The user guide installs with `gh`, and gives the `xattr -d com.apple.quarantine` fix.
- **The brief's wording** "built from a protected tag" is met as "built from a signed tag".
- **One release cadence.** The binary and the extension share one cadence and one signature.

## Alternatives

- **cosign keyless:** it writes the private repository's name to the public Rekor log, which can't be removed.
- **GitHub artifact attestations:** they need Enterprise Cloud for private repositories.
- **Apple notarization, GitHub Pro, hosted CI and a self-hosted acceptance runner.** These cost US$99 a year plus a paid GitHub plan, and would put signing secrets where an agent-edited workflow could reach them.

All are rejected, by the operator's no-recurring-cost decision.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Amended: 2026-12-30, to record betas and test releases, which are published as pre-releases without an acceptance report (#373).
- Accepted: pending the operator's approval of the PR.
