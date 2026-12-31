---
id: ADR-021
title: A milestone run works unattended, and keeps the Mac awake
status: proposed
proposed_on: 2026-12-25
accepted_on: null
accepted_commit: null
deciders: operator
issue: 205
evidence: null
supersedes: null
---

# ADR-021: A milestone run works unattended, and keeps the Mac awake

## Status

**Proposed** on 2026-12-25, with issue #205. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-023](ADR-023-milestone-contract-round.md) (#276): the report is no longer only a warning. Its contract approvals and unclear issues make a round, before the first issue, in which the operator approves the contract changes; after it, the run works unattended, as below.

[ADR-027](ADR-027-descriptive-contract-edits.md) (#288) goes further: a failed report stops the run before the first issue.

[ADR-028](ADR-028-milestone-release-candidate-branch.md) (#324): between issues, the worktree is put at the milestone's release-candidate branch, not at `origin/<base>`.

**Superseded in part** by [ADR-035](ADR-035-keeping-a-linux-machine-awake.md): on Linux, the run keeps the machine awake with `systemd-inhibit`, and reads the battery from `/sys/class/power_supply`. `caffeinate` and `pmset` stay the tools on macOS.

## Context

- **One issue stopped the milestone** (#205). Any child run that failed, blocked or asked a question stopped the milestone run with it. Overnight, every later issue waited until morning.
- **The Mac sleeps.** A driver makes no progress while the Mac is asleep, and nothing kept it awake.
- **The warning came late.** A need the issue already stated, such as a contract edit, showed only when the run reached that issue.

## Decision

- **Set the issue aside, and go on.** A child that can't be delivered is recorded with its reason. Its uncommitted changes are saved in its run folder, the worktree is cleaned and put at `origin/<base>`, and the child is abandoned. The run then picks the next eligible issue.
- **Stop only when going on is pointless:** three issues in a row set aside, a worktree that can't be cleaned, or a cause that affects every issue. The run then ends as failed, never parked for a person.
- **Report first, as a warning.** One read-only agent step reads the open issues with the contract documents before the first delivery. No result of it, and no failure, changes what the run does.
- **Keep the Mac awake with macOS's own tool.** The driver starts `/usr/bin/caffeinate -i -w <its process ID>`, which ends with the driver, even after a crash. `/usr/bin/pmset -g batt` says whether the Mac is on battery, for a warning. Both join the [technology set](../architecture.md#technology-set), only for this.

The rules are in [architecture, Factory core](../architecture.md#factory-core-internalfactory).

## Consequences

- The operator finds every issue with a result in the morning, and acts once on each that needs it.
- An abandoned child can't be resumed. `prodcaptain rerun` delivers its issue again on the same branch, and its saved changes are a patch to read or apply by hand.
- A cause that affects every issue but isn't recognized costs at most three issues before the run stops.
- `caffeinate -i` doesn't stop the sleep that closing the lid causes, and it uses the battery when the Mac isn't on power. The run warns, and doesn't refuse.
- The report adds one agent step to each milestone run.

## Alternatives

- **Leave the child parked, to be resumed later:** the next issue needs the worktree, so the child's files would be gone when it resumed, and the run would still show something waiting for the operator.
- **A second worktree per issue:** it would keep each child's files in place, but one worktree per run is the design (J3.2), and running issues in parallel is out of scope.
- **Never stop:** a broken sign-in would set aside the whole milestone.
- **Change the Mac's power settings with `pmset`:** it needs administrator rights, and the change would outlive the run.
- **Call the macOS power API from Go:** it needs cgo, and the binary is built without it.

## Approval record

- Proposed: 2026-12-25, with issue #205.
- Accepted as an ADR: pending the operator's approval of the PR.
