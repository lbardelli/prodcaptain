---
id: ADR-027
title: A milestone run settles every approval in its round, and merges a contract edit that only describes its issue
status: proposed
proposed_on: 2026-12-28
accepted_on: null
accepted_commit: null
deciders: operator
issue: 288
evidence: null
supersedes: ADR-020 (in part: every contract edit waits for Approve and merge); ADR-023 (in part: which issues the round holds, and no round with no report)
---

# ADR-027: A milestone run settles every approval in its round, and merges a contract edit that only describes its issue

## Status

**Proposed** on 2026-12-28, with issue #288. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-028](ADR-028-milestone-release-candidate-branch.md) (#324): the architecture's text that must be approved is the one on the branch the pull request merges into, the milestone's release-candidate branch.

**Superseded in part** by #69 (J3b.8): the round asks nothing about an install or a proof by hand and holds no issue for one. A criterion only a person can confirm is left not confirmed by the issue's delivery, and the operator records its outcome afterwards. The bullets below on lists by hand, answers and waiting no longer apply; `by_hand` stays in saved rounds only so older runs load.

## Context

- **Issues reported as ready were left out** (#288). In milestone 8 the report called #248 ready. Its delivery added one paragraph to the architecture, so its pull request (#280) waited for **Approve and merge** ([ADR-020](ADR-020-contract-edits-in-a-delivery-pull-request.md)), and an issue it blocked would have waited too.
- **The round couldn't approve a new technology.** #258 needed Lima, and #259 the iOS and Android device tools. The round wrote nothing and asked nothing, and the operator was asked outside it.
- **Nothing said what a run can't do alone.** #258's first delivery stopped because [ADR-024](ADR-024-project-runtime-for-checks.md) asked for a proof on a real Mac, which an agent's step can't run.
- **With no valid report there was no round** ([ADR-023](ADR-023-milestone-contract-round.md)), and the run started with nothing approved.
- **The operator's decision** (2026-12-28): a milestone run may merge a contract edit that only describes the issue it delivers, and lists it in its result. A change to a decision, a `SEC-<n>`, a journey or the technology set still needs the operator.
- **Code protects the contracts, not the agent** (ADR-020): the rule must be one Go can check; an agent's own word isn't enough.

## Decision

- **The round covers every eligible issue,** those the report calls ready included. It shows the exact text of each contract change they need, a new member of the technology set included, lists each issue that needs none, and lists each install or proof by hand an issue needs before its delivery, with the issue. The operator answers that each is done, or not yet; an issue not yet ready waits, with that reason. The answers are input, not approval, and the round never runs a proof.
- **No report, no issue.** When the report fails or can't be read, the run stops before the first issue, as failed, with its reason and a next action; resume runs the report again.
- **An edit that only describes its issue merges.** With auto-merge on, a pull request whose contract edit meets this rule is merged at the head its readiness approved, with no other approval:
  - the document is the profile's `architecture`, and its text on the base branch is approved;
  - compared line by line with that text, the merge only adds lines: none is changed or removed, except inside a part the round marked, whose two markers stay;
  - no added line is a `#` or `##` heading or a `prodcaptain:` marker, names a `SEC-<n>`, or falls under the `## Security`, `## Technology set` or `## Production requirements` heading.

  The brief, the journeys and every ADR, a new one included, never meet it. When Go can't tell, the pull request waits for **Approve and merge** (J3b.7). The run records the document as approved at its new sha256, the record naming the run and this rule, and its result lists each such edit with its pull request.
- **Anything else still waits** for **Approve and merge**, as ADR-020 has it, a contract edit from a review finding that doesn't meet the rule included.

The rules are in [architecture, Factory core](../architecture.md#factory-core-internalfactory) and [Human input](../architecture.md#human-input).

## Consequences

- The operator answers once at the start of every milestone run with an eligible issue, even when no issue needs a change: they accept the round's lists.
- A paragraph that describes the work no longer stops the issues that depend on it.
- An added line can still state something new, such as a rule inside a component. The rule trusts additions outside the security, technology and production sections, and the run's result lists every one, for the operator to read after the run.
- A changed or removed line, however small, still costs an **Approve and merge**.
- An issue that needs a proof by hand waits until the operator says it is done, rather than failing mid-run.

## Alternatives

- **Let the sections that describe how it is built change freely:** more edits would merge, but a changed rule inside a component, such as the path guard, would merge with no approval.
- **Trust the agent's word that an edit is descriptive:** Go must check it (ADR-020).
- **Keep the round to the issues the report flags:** the report can't foresee every edit, as #248 showed.
- **Go on with no round when the report fails:** the issues would start from contracts nobody approved.

## Approval record

- Proposed: 2026-12-28, with issue #288.
- Accepted as an ADR: pending the operator's approval of the PR.
