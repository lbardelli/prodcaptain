---
id: ADR-029
title: Where CI runs is a setting: GitHub-hosted, or the operator's Mac for the repository's own pull requests
status: proposed
proposed_on: 2026-12-29
accepted_on: null
accepted_commit: null
deciders: operator
issue: 325
evidence: null
supersedes: ADR-026 (in part: every hosted job on every pull request)
---

# ADR-029: Where CI runs is a setting: GitHub-hosted, or the operator's Mac for the repository's own pull requests

## Status

**Proposed** on 2026-12-29, with issue #325. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **ProdCaptain already certifies on the Mac.** Before every push, it runs the project's required checks and the secret scan on the exact tree, in the sandbox, and records them (ADR-014).
- **Hosted CI runs them again.** `ci.yml` runs the Go tests, the secret scan and the extension's tests on macOS for every pull request, the repository's own included. In a private repository, their minutes count against the plan's included usage (ADR-026).
- **A local setting can't change GitHub.** The workflow's triggers and the base branch's required `CI result` check live in the repository. A skipped workflow leaves a required check pending, and a local pass alone doesn't satisfy it.
- **Strangers' pull requests must stay off the Mac** (ADR-026, Alternatives).

## Decision

- **A setting, `ci.mode`:** `hosted`, the default, or `local`. It is a user setting for all projects, and a profile can override it; a run pins it at start. An existing project stays hosted until the operator changes it.
- **Hosted** keeps ADR-026 as it is.
- **Local.** A pull request from one of the repository's own branches, which only people with write access can push, runs none of the hosted jobs whose checks ProdCaptain ran on the Mac. The base branch's required check passes only on a passing local result for its exact head, which names the tree it tested and where it ran. A missing, stale or failed result blocks it, with a next action. Hosted jobs that check what the Mac doesn't, such as the workflow linters, still run.
- **Trust comes from where the branch is, never from what its author wrote.** A pull request from a fork, or from any branch outside the repository, runs every hosted job, whatever its branch name, labels or text, and never a job on the operator's Mac.
- **The operator sets the repository up once.** Changing the setting edits no repository setting. The user guide gives the one-time setup; `doctor` and preflight read whether it is done, and name what is missing before a run goes on. Choosing Local CI reads it at once, for each project the choice applies to, and Settings shows each as ready or not (#81). ProdCaptain offers to do a step it can: the Actions variable, which it sets only on a command the operator confirms, naming the repository and the change, never as a side effect of the setting; and `hosted_ci`, a local permission. The gate in the workflow stays a pull request the operator merges.

<!-- prodcaptain:later local-ci-required-check -->
- **The local result** is a commit status, `prodcaptain/local-ci`, on the pull request's head. A run that pinned `local` posts it right after each push, and review readiness posts it on a head the run certified but didn't push, such as a pull request it reviewed, then runs that head's failed workflow jobs again. It is only ever posted as `success`, only on a head whose required checks and secret scan all passed on its exact tree, and its description names where they ran (the operator's Mac), the tree and the run. Posting a status needs write access, which a fork's workflow token never has.
- **The required check stays `CI result`,** the gate job of `ci.yml`, from GitHub Actions. With the repository variable `PRODCAPTAIN_CI` set to `local`, a pull request whose head repository is the repository itself skips the macOS jobs (`Go tests and secret scan`, `VS Code extension`), and `CI result` passes only when the other jobs succeeded and the head has `prodcaptain/local-ci` in the state `success`, read with the job's read-only token (`statuses: read`). Missing, as on a later commit or a pull request made by hand, it fails with a message naming the next action, Review a PR. Any other pull request, push or manual start needs every job to succeed, as before. Nothing but the head repository's identity decides: no branch name, label or text.
- **The one-time setup** ([user guide, Local CI setup](../user-guide.md#local-ci-setup)): the gate in the workflow; `gh variable set PRODCAPTAIN_CI --body local`; and only `CI result` required on the base branch (`main-ci.json`), as GitHub counts a skipped job as passing. `doctor` and preflight read each one, and a missing variable or gate refuses a run on Local CI; no required status check is a warning.
- **Hosted jobs of an internal pull request.** GitHub-hosted: `Go tests and secret scan` and `VS Code extension` on macOS, `Vulnerabilities and workflows` and `CI result` on Linux. Local CI: `Vulnerabilities and workflows` and `CI result` on Linux only, and no macOS minutes. The minutes a representative internal pull request used in each mode are measured on GitHub at the release check of #325, with the fork's pull request and the protected pull request without a local result.
<!-- prodcaptain:end local-ci-required-check -->

The rules are in [architecture, Settings and profiles](../architecture.md#settings-and-profiles-internalprofile) and [Checks](../architecture.md#checks).

## Consequences

- In Local CI, the repository's own pull requests use no macOS minutes for the checks the Mac ran.
- A change that passes on the operator's Mac but not on a clean runner isn't caught by hosted CI for those pull requests.
- A pull request made by hand from a branch of the repository has no local result: it waits until a ProdCaptain run certifies its head, such as Review a PR (J4).
- A fork's pull request uses hosted minutes in both modes.
- Anyone with write access to the repository is trusted as the operator is.

## Alternatives

- **Decide trust from a label, a branch name or the pull request's text:** its author controls them.
- **A self-hosted runner on the Mac:** a stranger's pull request would run code on it (ADR-026).
- **Let the setting change the repository's rules:** a local preference would silently change a repository-wide policy. A separate command that changes one only once the operator confirms it, naming the repository and the change, is not silent (#81).
- **Skip the whole workflow for trusted pull requests:** the required check would stay pending.

## Approval record

- Proposed: 2026-12-29, with issue #325.
- Accepted as an ADR: pending the operator's approval of the PR.
