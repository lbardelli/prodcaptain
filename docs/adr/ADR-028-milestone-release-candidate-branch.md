---
id: ADR-028
title: A milestone run delivers to a release-candidate branch, and the operator promotes it to the base branch
status: proposed
proposed_on: 2026-12-29
accepted_on: null
accepted_commit: null
deciders: operator
issue: 324
evidence: null
supersedes: ADR-021 (in part: the worktree at origin/<base> between issues); ADR-023 (in part: the round's pull request merges to the base branch); ADR-026 (in part: every hosted job on every pull request); ADR-027 (in part: the architecture's text on the base branch)
---

# ADR-028: A milestone run delivers to a release-candidate branch, and the operator promotes it to the base branch

## Status

**Proposed** on 2026-12-29, with issue #324. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **A milestone lands one pull request at a time** (#324). With auto-merge on, each issue's pull request merges into the base branch on its own. To see what a milestone delivered, the operator traces those merges.
- **Hosted CI runs on each of them.** `ci.yml` runs its macOS jobs on every pull request, whatever its target. In a private repository, their minutes count against the plan's included usage (ADR-026).
- **Required checks stop unattended merges.** Once `CI result` is required on the base branch, `milestone.merge` can't merge at once, and the issue stays ready to merge (ADR-026, Consequences).
- **The base branch is in every step of the run.** The round's pull request merges into it (ADR-023), each child's branch starts from it, and the merger checks that each pull request targets it. Moving only the issues' pull requests would leave the rest pointing at the wrong branch.
- **GitHub closes issues only from the default branch.** A closing keyword in a pull request into another branch does nothing.

## Decision

- **One release-candidate branch per milestone.** Before its round, a milestone run creates `RC/<slug>` from origin's base branch, or reuses the one it recorded. The slug is the milestone's title in lowercase, each run of characters other than letters and digits one `-`. The run records the branch on the run and in the milestone's description, so a resume, a re-run and a later run of the milestone reuse it, after a rename too. A name that holds a branch the milestone didn't record gives `RC/<slug>-<milestone number>`; with that one taken too, the run stops before the round, and changes neither branch.
- **Everything of the run targets it.** The round's pull request and each issue's pull request target the release-candidate branch, each issue's branch starts from it, and the run merges into it under the rules it has today: the round's approval, the exact head readiness approved, ADR-027's rule for descriptive edits, and the checks and rules GitHub applies to that branch. No pull request of the run lands on the base branch.
- **Merged there is delivered, not closed.** An issue merged into the branch isn't delivered again, and the issues it blocks become eligible. It stays open until promotion.
- **The operator promotes.** When the run ends, its overview shows the branch, its compare link, the pull requests and each issue's result. **Promote RC to main** opens one pull request from the branch to the base branch, or reuses the open one, with that overview. The operator merges it on GitHub, under the base branch's required checks and rules. ProdCaptain then records the outcome on the milestone run, and closes each promoted issue whose criteria are all confirmed.
- **Hosted CI runs once per milestone.** A pull request into a `RC/` branch from one of the repository's own branches runs none of the macOS jobs: the Mac's certification of its exact tree is its check. The promotion pull request runs every hosted job, and `CI result` stays required on the base branch. A pull request from a fork runs every hosted job, whatever its target.

<!-- prodcaptain:later rc-ci-minutes -->
#324 fills this in: the hosted jobs and minutes of a representative milestone of several issues, delivered to the base branch and then to a release-candidate branch, and which jobs ran on the issues' pull requests, the promotion pull request and the push to the base branch.
<!-- prodcaptain:end rc-ci-minutes -->

The rules are in [architecture, Factory core](../architecture.md#factory-core-internalfactory) and [Checks](../architecture.md#checks).

## Consequences

- The operator reads one overview, and decides once when a milestone reaches the base branch.
- A milestone's issues reach the base branch together, at promotion; until then, a run outside the milestone works from the base branch without them.
- Unattended merges work again with `CI result` required, as it is required on the base branch only.
- The issues' pull requests have no hosted check: a change that passes on the Mac and fails on GitHub's runner shows only on the promotion pull request.
- Contract documents the round merged reach the base branch at promotion; their approvals, bound to their sha256, stay valid.
- A conflict between the branch and the base branch shows on the promotion pull request, for the operator to resolve.

## Alternatives

- **Retarget only the issues' pull requests:** the round's pull request, the issues' branches and the merger's check would still use the base branch.
- **Promote by a merge ProdCaptain makes:** merging into the base branch stays the operator's, on GitHub, as the brief has it.
- **Keep hosted CI on every pull request into the branch:** each issue would still use the macOS minutes the branch is meant to save.
- **One branch per run, not per milestone:** a second run of the milestone would start a second branch, and the operator would promote twice.

## Approval record

- Proposed: 2026-12-29, with issue #324.
- Accepted as an ADR: pending the operator's approval of the PR.
