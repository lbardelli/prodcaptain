---
id: ADR-020
title: A delivery pull request may edit contract documents, and is approved before it is auto-merged
status: proposed
proposed_on: 2026-12-25
accepted_on: null
accepted_commit: null
deciders: operator
issue: 205
evidence: null
supersedes: null
---

# ADR-020: A delivery pull request may edit contract documents, and is approved before it is auto-merged

## Status

**Proposed** on 2026-12-25, with issue #205. As an ADR, it is accepted when the operator approves the PR that adds it.

[ADR-023](ADR-023-milestone-contract-round.md) (#276) approves the contract changes a milestone's issues need in a round before the first issue, and merges them first. This ADR still covers every other contract edit in a pull request, those that come from review findings included.

**Superseded in part** by [ADR-027](ADR-027-descriptive-contract-edits.md) (#288): with auto-merge on, a pull request whose contract edit only adds lines that describe its issue to the architecture, as ADR-027 sets out, is merged with no other approval. Every other contract edit still waits, as below.

## Context

- **The rule was only an instruction.** `develop-gh` and `implement-cr` told the agent never to edit a contract document in a delivery branch. No code compared a pull request's files with the contract documents.
- **It failed both ways** (#205). An issue that asked for a contract edit blocked, and stopped its whole milestone. Meanwhile, with auto-merge on, two pull requests whose remediation step had edited the architecture document were merged with no approval.
- **Approvals are by content.** A contracts approval records each document's sha256, and later runs check the text on the base branch against it ([ADR-004](ADR-004-builtin-steps.md)).

## Decision

- **The edit goes with the code.** When an issue or an accepted review finding needs a contract edit, the agent makes it in the issue's own pull request, a new ADR included. It still blocks on work that contradicts a contract, changes or drops a `SEC-<n>`, or needs a technology outside the approved set.
- **Code protects the contracts, not the agent.** Before an auto-merge, Go compares the files the pull request changes at the approved head with the profile's `context.docs` and `adr_dir`. One match, or a list it can't read, and it doesn't merge. The issue waits for approval.
- **Approve and merge** is `approve-contracts` with `pr=<number>`: another way to the one contracts gate, not a second gate. It shows each document as the merge would leave it on the base branch, records the approval at that sha256, and merges at the head shown. A head or a merge result that changed is refused, and the gate shows the new changes.
- **The check before the commit** no longer blocks on the branch's own edit of a cited contract. It still blocks when the contract changed on the base branch since the implementer got it.
- **With auto-merge off,** nothing changes: the operator reviews and merges the pull request on GitHub. A run that later cites the changed document asks for its approval, as J11.3 has it.
- **Linked contracts** ([ADR-018](ADR-018-linked-contracts.md)). A project whose contracts another project holds can't edit them in its own pull request. That work still blocks.

The rules are in [architecture, Human input](../architecture.md#human-input) and [Factory core](../architecture.md#factory-core-internalfactory).

## Consequences

- A contract change costs one approval, after the work is done, with the code that needs it in view.
- An approval can be refused after the work is done. The pull request then stays open, and the work may be lost.
- The issues that depend on a waiting pull request wait too.
- A contract edit that no issue asked for is caught as well, whichever step made it.

## Alternatives

- **Keep blocking on every contract edit:** it stops the work for an edit the operator already asked for in the issue, and it relies on the agent.
- **Approve before the run:** it can't foresee the edits that come from review findings, and it needs the operator before the work exists.
- **Revert the contract edits and merge the rest:** the code and the contracts would then disagree on the base branch.
- **Approve the text at the pull request's head:** when the base branch has moved, the merged text can differ from it, and the approval wouldn't match what later runs read.

## Approval record

- Proposed: 2026-12-25, with issue #205.
- Accepted as an ADR: pending the operator's approval of the PR.
