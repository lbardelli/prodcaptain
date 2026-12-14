---
id: ADR-003
title: One run folder per run, with a snapshot of its workflows, skills and schemas
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#run-folder-and-snapshot
supersedes: null
---

# ADR-003: One run folder per run, with a snapshot of its workflows, skills and schemas

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

In OldFactory, interrupted runs must be finished or abandoned before an upgrade is pulled, because the run's workflow file and scripts can disappear (brief, Problem). The brief requires that resume uses the run's own workflow snapshot, so that an upgrade never forces finishing or abandoning a run.

AR's resume reloads the workflow file by its path, and only warns when the file's hash changes (`resume.go:208-213`).

## Decision

- **The run folder.** `prodcaptain run` creates `~/.prodcaptain/runs/<project>/<run-id>/` before anything runs. This folder is the run's only state.
- **The snapshot.** It copies the embedded `workflows/`, `skills/` and `schemas/` into `snapshot/`, with a `manifest.json` of each file's sha256. The engine hashes the whole snapshot, and always loads from it (change E9).
- **`run.json`** is written once. **`pins.json`** records the resolved selections, and every later change is appended to its `changes[]`.
- **Versioned built-ins.** Built-in steps are code, so they are versioned instead of snapshotted. A change to a built-in's inputs or captured outputs registers a new name (`deliver.commit@2`). The old name stays registered while any supported release's workflows use it.
- **The compatibility test.** `testdata/snapshots/<version>/` keeps the workflow tree of every shipped release, and a test prevalidates each against the current registry.
- **The support window.** It starts with v1.0.0's snapshot. A release drops a snapshot only by saying so in its changelog. Resuming a run whose snapshot was dropped reports which version can finish it.

## Consequences

- An upgrade never strands a run whose snapshot is still supported.
- `testdata/snapshots/` grows by one workflow tree per release.
- There is no retention: run folders are kept until the operator deletes them, as the brief allows.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
