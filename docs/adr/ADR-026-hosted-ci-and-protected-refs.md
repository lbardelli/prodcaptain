---
id: ADR-026
title: Hosted CI checks pull requests and published releases, and GitHub protects main and release tags
status: proposed
proposed_on: 2026-12-28
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: null
supersedes: ADR-010 (in part)
---

# ADR-026: Hosted CI checks pull requests and published releases, and GitHub protects main and release tags

## Status

**Proposed** on 2026-12-28. It changes two parts of [ADR-010](ADR-010-local-release-and-ssh-signing.md): "there is no hosted CI", and "protected tag" meaning only a signed tag. The rest of ADR-010 stands. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-029](ADR-029-local-or-hosted-ci.md) (#325): in Local CI, a pull request from the repository's own branches runs none of the hosted jobs whose checks ran on the Mac, and the base branch's required check passes on a trusted local result for its head.

**Superseded in part** by [ADR-028](ADR-028-milestone-release-candidate-branch.md) (#324): a pull request into a milestone's release-candidate branch from the repository's own branches runs none of the macOS jobs.

**Superseded in part** by [ADR-031](ADR-031-linux-platform-support.md) and [ADR-033](ADR-033-linux-container-suite.md): ProdCaptain builds for Linux too, so its tests no longer need only a macOS runner. A `linux` job matrix runs the Linux container suite on `ubuntu-24.04` and `ubuntu-24.04-arm`, and the Linux analysis covers the Linux targets as well as darwin.

## Context

- **The repository will be public.** Pull requests can then come from people the operator doesn't know, whose code no factory run has checked.
- **ADR-010's limits change.** It ruled out hosted CI, rulesets and environments because of the cost and limits of a private repository on GitHub Free. In a public repository, standard runners and rulesets are free.
- **Its other reason still holds.** A workflow that an agent or a pull request can edit must not reach the release key.
- **ProdCaptain builds only on macOS arm64,** so its tests need a macOS runner.

## Decision

- **CI on every pull request.** `.github/workflows/ci.yml` runs vet, the Go tests, the secret scan and the extension's tests on macOS arm64, and `govulncheck` and the workflow linters on Linux. The leak check stays on the operator's Mac, because its terms name private projects.
- **CI holds nothing worth stealing.** No secret, a read-only token, `pull_request` and never `pull_request_target`, and every action pinned by commit.
- **Releases are still built, accepted, signed and published on the operator's Mac.** `.github/workflows/verify-release.yml` only checks a published release, with `main`'s script and keys: the tag's signature, the files, their signature and checksum, the binary's commit and, for a full release, the acceptance report. It runs on publication, and every week on the latest full release, or, while there is none, on the newest published beta.
- **Rulesets,** kept as files in `.github/rulesets/` and applied by `.github/protect.sh`:
  - `main` changes only through a pull request, with no force push or deletion, and nobody bypasses it;
  - once the repository is public, `CI result` must pass;
  - only an admin creates a `v*` tag, and nobody moves or deletes one, test tags aside: a beta's tag is protected like a release's.
- **Immutable releases.** The files and tag of a release published from now on can't change.
- **Three shell scripts are an exception to D11** (no shell scripts and no `jq`): `.github/protect.sh`, which the operator runs to apply the repository settings; `.github/verify-release.sh`, which `verify-release.yml` or anyone with a checkout runs to check a release; and `docs/maintainers/wiki-publish.sh`, which the operator runs to publish the wiki pages. They only call `git`, `gh` and other command-line tools, and no binary, workflow, skill or check of ProdCaptain runs them. Any other script still has to be Go.
- **No approving review is required,** because GitHub doesn't let the operator, who works alone, approve their own pull request.

## Consequences

- **A pushed release tag is final.** The operator pushes it after acceptance, just before `publish`. A mistake after that takes a new version.
- **Unattended milestone runs (ADR-021) stop merging by themselves** once `CI result` is required: `milestone.merge` asks GitHub to merge at once and doesn't wait for a check, so GitHub refuses and the issue stays ready to merge. Teaching that step to wait is separate work.
- **Cost.** In a private repository, macOS minutes count against the plan's included usage. So CI runs only on pull requests there, not again on `main`, and the check isn't required.
- **v1.0.0 isn't immutable,** because it was published before. The weekly check would show a change to it.

## Alternatives

- **Build and sign releases in CI, with GitHub's build attestations:** the release key, or the right to publish, would be within reach of a workflow, and acceptance needs the agent CLIs signed in on the Mac.
- **Let the operator bypass the rulesets:** the operator is the only one who can push, so the rules would then stop nobody.
- **A self-hosted runner on the operator's Mac:** a stranger's pull request would run code on it.

## Approval record

- Proposed: 2026-12-28, at the operator's request to secure the repository before opening it.
- Amended: 2026-12-29, to record the exception to D11 and what it supersedes in ADR-010, as the documentation triage of v1.0.1 found (#303, #304).
- Amended: 2026-12-30, so that the weekly check verifies the newest beta while there is no full release, and to say that a beta's tag is protected (#373).
- Accepted: pending the operator's approval of the PR.
