---
id: ADR-002
title: One detached driver per active run; a run that waits for a person exits
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#runtime-model
supersedes: null
---

# ADR-002: One detached driver per active run; a run that waits for a person exits

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

The brief rules out a daemon. It also requires three things:

- a run survives closing VS Code;
- an upgrade never forces finishing or abandoning a run;
- the UI can do nothing the CLI cannot.

A run may wait days for a person: at the contracts gate, at a journey-builder question, at an interactive interview, or at a blocker.

AR can already park a run. A step that returns `OutcomeAborted` stays incomplete, `state.json` is written, and the lock is released. Resume then re-runs that step (AR `runner.go:725-754`, `model/state.go:239-247`).

## Decision

- **Four kinds of process:**
  - the CLI, one command at a time;
  - `prodcaptain watch --json`, one per VS Code window, read-only;
  - the run driver, one per active run;
  - the attach process, one per interactive step.

  None is long-lived unless a run is active.
- **Only a driver or an attach process executes steps,** and each takes the run lock first.
- **The driver is detached.** It runs with `setsid`, stdin `/dev/null`, and its output in `<run>/driver.log`. Closing VS Code never kills it.
- **A run that needs a person parks.** The driver writes `park{kind, step, reason, next, data}` into `state.json` and exits. The kinds are `approval`, `form`, `terminal`, `blocked` and `quota`.
- **The person's input is a CLI command,** which records the input and starts the driver again:
  - `approve`;
  - `answer`;
  - `resume --attach`;
  - `resume`.
- **The CLI (`internal/app`) is the only way to change state,** and the extension's only API ([ADR-006](ADR-006-cli-json-api-and-watch.md)).
- **A crashed driver** leaves `state.json` at `running` with no lock held, so the run shows as `interrupted`. An orphaned agent process group is killed only when its recorded start time matches.

## Consequences

- Waiting for a person costs nothing. Each input costs one process start.
- Upgrades take effect at the next driver start, and no old binary stays in memory for days.
- Every transition is a file written atomically. The only coordination is the run lock, plus the worktree claim for runs that edit files.
- Status comes from the lock and `state.json`: `running` means the lock is held, and `interrupted` means `running` without a lock.
- For debugging, `prodcaptain run … --foreground` runs a driver inline.

## Alternatives

- **One long-lived per-user daemon** that owns every run and serves the UI. **Rejected:**
  - the brief rules out a daemon;
  - a daemon crash affects every run;
  - upgrades must hand over the runs it owns;
  - it needs launchd management.
- **A driver that stays alive** and waits for approvals and answers over IPC. **Rejected:**
  - processes sit idle for days;
  - an upgrade leaves an old binary running;
  - it needs a waiting protocol, timeouts and crash handling for idle drivers.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
