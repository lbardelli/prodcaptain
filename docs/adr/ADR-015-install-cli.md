---
id: ADR-015
title: install-cli runs ProdCaptain's own verified copy of each pinned agent CLI
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#cli-installer-internalinstall
supersedes: null
---

# ADR-015: install-cli runs ProdCaptain's own verified copy of each pinned agent CLI

## Status

**Proposed** on 2026-12-14, in project inception. The operator accepted the design on 2026-12-14, dropping `gh` from `install-cli`. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-031](ADR-031-linux-platform-support.md): each pin names one artifact per platform (`darwin-arm64`, `linux-amd64`, `linux-arm64`), not darwin artifacts only, and `install-cli` takes the running platform's. The `codesign -dv` check applies to darwin only. The rest stands.

## Context

- **Quota and accounts depend on the CLI version.** ProdCaptain's quota classification and the multi-account qualification ([ADR-008](ADR-008-accounts-and-quota.md)) hold only for the CLI build they were recorded on. Both CLIs release several times a week and update themselves.
- **The first-time operator needs installation help** (brief, Personas and open question 2). The operator chose a command as well as links (D3).
- **Vendor installers write inside sign-in folders.** Claude's bootstrap downloads into `~/.claude/downloads`, and Codex's `install.sh` unpacks into `$CODEX_HOME/packages/standalone`. ProdCaptain never writes there.
- **No owner in the technology set.** No member had the job of downloading or installing CLIs.

## Decision

- **What `prodcaptain install-cli [claude|codex]` downloads.** It downloads the build pinned in `internal/agentcli/pins.go`:
  - **Claude Code:** `darwin-arm64/claude` from `https://downloads.claude.ai/claude-code-releases/<version>/`, with Go's `net/http`. Its sha256 must equal the pin and the release's `manifest.json`.
  - **Codex:** `codex-package-aarch64-apple-darwin.tar.gz` from the `openai/codex` release, with `gh release download`. Its sha256 must equal the pin and `codex-package_SHA256SUMS`.
- **Where the copy goes.** After a version probe with throwaway config folders, the copy goes into `~/.prodcaptain/cli/<provider>/<version>/` by one rename.
- **Which copy runs.** ProdCaptain runs that copy before any `PATH` install, and every agent child gets the vendor's update-disabling setting. An off-pin CLI still runs, with a `doctor` warning, but its quota signals never switch accounts.
- **What it never does.**
  - It never writes to `PATH` folders, sign-in folders or another program's install.
  - It never runs vendor install scripts.
  - It never installs `gh`, which every operator needs before ProdCaptain. `doctor` links to `gh`'s official instructions.
- **Newer releases (SEC-2).** A check in `doctor`'s registry, `cli.newer_release`, compares each pin with the vendor's newest release, at most once a day:
  - Claude's comes from the release bucket's `latest` object, a plain version string;
  - Codex's comes from `gh api repos/openai/codex/releases/latest`, the newest release that isn't a prerelease.

  `doctor`, Home and run start show a newer version as a warning, never a refusal. A check that fails gives a "couldn't check" warning.
- **The technology set.** It gains Anthropic's Claude Code release bucket, which owns `install-cli claude` and Claude's newest-release check. GitHub's row also owns the download of the pinned Codex package from `openai/codex`, and Codex's newest-release check.

The steps, checks and refusals are in [architecture, CLI installer](../architecture.md#cli-installer-internalinstall).

## Consequences

- Runs always use the tested bytes, whatever the operator's own installs do.
- The operator's installs are never touched, so there is no `--force` and no install registry.
- Each pinned pair takes about 0.5 GB of disk, and `--prune` removes the versions nothing uses.
- **Recording a pin becomes a release-time step:**
  1. take the vendor checksum;
  2. check the `codesign -dv` team (Anthropic's is `Q6L2SF6YDW`);
  3. record the fixtures with the installed copy.
- A vendor distribution change makes `install-cli` fail closed, and `doctor`'s link is the fallback.
- The operator learns of a newer vendor release within a day of using ProdCaptain (SEC-2). Moving to it is still a release-time step: a new pin, and new fixtures.
- **Account 1's sign-in folder is shared** by the pinned copy and the operator's own CLI. The Stage 3 drill checks that a sign-in made with the operator's own install shows as signed in to ProdCaptain's copy without a Keychain prompt. If it doesn't, the operator signs in once through `prodcaptain account login`.

## Alternatives

- **Links only:** runs drift off the tested build.
- **Vendor installers into `PATH`:** they write in sign-in folders and fight the operator's install.
- **Homebrew or npm:** Homebrew can't pin an older version, and npm needs Node.
- **Also installing `gh`:** it would serve only source builds.
- **Runtime GPG or `codesign` checks:** the Go standard library has no OpenPGP, and `codesign` would be a new member.

## Approval record

- Proposed: 2026-12-14, `/solution-architecture` follow-up for `install-cli` (D1, D10).
- Design accepted by the operator: 2026-12-14.
- Accepted as an ADR: pending the operator's approval of the PR.
