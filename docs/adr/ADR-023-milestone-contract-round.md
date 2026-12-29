---
id: ADR-023
title: A milestone run approves the contract changes its issues need in one round, before the first issue starts
status: proposed
proposed_on: 2026-12-28
accepted_on: null
accepted_commit: null
deciders: operator
issue: 276
evidence: null
supersedes: ADR-021 (in part: the report as a warning only)
---

# ADR-023: A milestone run approves the contract changes its issues need in one round, before the first issue starts

## Status

**Proposed** on 2026-12-28, with issue #276. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-027](ADR-027-descriptive-contract-edits.md) (#288): the round covers every eligible issue, also asks about a new member of the technology set, and lists what must be installed or proved by hand; with no valid report, the run stops before the first issue.

[ADR-028](ADR-028-milestone-release-candidate-branch.md) (#324) goes further: the round's pull request merges into the milestone's release-candidate branch, not the base branch.

## Context

- **Approvals came one by one, after the work** ([ADR-020](ADR-020-contract-edits-in-a-delivery-pull-request.md)). A pull request that changes a contract document waits for **Approve and merge** (J3b.7), even with auto-merge on, and every issue it blocks waits with it.
- **The report only warned** ([ADR-021](ADR-021-unattended-milestone-runs.md)). It named the issues that would need an approval, but asked nothing.
- **It cost a second run** (#276). In milestone "Stage 8 - v1.01", #258 needs changes to the brief, the architecture and an ADR, and #259 depends on #258. With auto-merge on, #258 is left open, so #259 can't start until the operator approves and merges it. If the run has ended by then, #259 needs a second run.
- **Some text depends on the work.** The ADR of #258 records the results of a proof, which only exist once the work is done.
- **Approvals are by content** ([ADR-004](ADR-004-builtin-steps.md)): an approval binds each document's sha256.

## Decision

- **One round, before the first issue.** After the report, the run drafts the contract changes the eligible issues it calls `contract_approval` or `unclear` need. One interactive step asks the operator about each user journey they serve, "This is the new journey. Do you approve it?", with the journey as it will be, what changes in it, the issues that need it, and under it the exact text of each change to the brief, the architecture and the ADRs. An unclear issue is settled by the journey the run proposes for it. The contracts gate then approves the documents at their sha256: it stays the one gate.
- **It is mandatory, and never asked twice.** No issue starts until every change of the round is approved and merged, and nothing skips it. The round's steps run only until the gate approved it, so a resume never asks again. With no such issue, or no report, there is no round.
- **Merged first, in one pull request.** The run commits the approved documents on one branch, opens one pull request and merges it at the head it pushed, whatever `auto_merge` says, only when the merge leaves each document as approved. Every issue then works from the approved contracts, and two issues that need the same document can't invalidate each other's approval.
- **The work fills in what it decides.** Text only the work can write is approved as a marked part, between `<!-- prodcaptain:later <id> -->` and `<!-- prodcaptain:end <id> -->`. The run keeps each approved document's text in its run folder. With auto-merge on, a pull request whose contract changes only fill in marked parts, every other byte and both markers kept, is merged on that approval, and the filled-in documents are recorded as approved at their new sha256, the round's run named, so later issues that cite them start.
- **Anything else still waits.** Any other change to a contract document waits for **Approve and merge** (J3b.7), and the run goes on. A contract edit that comes from a review finding can't be foreseen: J3b.4 stays its protection.
- **The result says what isn't built.** The run's output names each issue whose contract change is merged though the run didn't deliver it.

The rules are in [architecture, Factory core](../architecture.md#factory-core-internalfactory) and [Human input](../architecture.md#human-input).

## Consequences

- The operator answers once, at the start; then the run works unattended, as ADR-021 has it.
- The issues of a milestone that need each other's contract changes are delivered in the same run.
- The contracts can describe something not built yet, until its issue is delivered: the result says so for each issue the run didn't deliver.
- The round's pull request runs the project's required checks, and the secret scan, before the first issue.
- A wrong marker, or a fill that touches any other text, costs an **Approve and merge**, never a merge without approval.
- The round adds an interactive designer step to a milestone run whose issues need a contract change.

## Alternatives

- **Keep approving after the work** (ADR-020 alone): the issues that depend on a waiting pull request wait for the operator, or for a second run.
- **Approve each issue's changes in its own pull request before its work:** two issues that change the same document would invalidate each other's approval.
- **Let the operator skip the round:** the issues would start from contracts nobody approved, and their pull requests would wait anyway.
- **Approve the round as a summary:** an approval binds a document's sha256, so the operator must see the exact text.
- **Approve a filled-in part without markers, by comparing with the pull request's own diff:** the base branch's other changes, and another fill of the same document, would make the comparison unreliable; the markers make it exact.

## Approval record

- Proposed: 2026-12-28, with issue #276.
- Accepted as an ADR: pending the operator's approval of the PR.
