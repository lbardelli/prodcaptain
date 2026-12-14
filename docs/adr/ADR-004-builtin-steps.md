---
id: ADR-004
title: Typed built-in steps replace shell and script steps
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#built-in-steps
supersedes: null
---

# ADR-004: Typed built-in steps replace shell and script steps

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

OldFactory's workflows run 29 POSIX shell scripts, about 2,800 lines in all. The scripts use `jq` and call the Go CLI (brief, Problem). The brief asks for Go only, with no external runtime. The operator decided that repository code has no shell scripts and no `jq` (D11).

## Decision

- **A new step type.** Add `builtin:`, with a `with:` map of typed inputs (change E1).
- **The registry.** Every piece of logic a OldFactory script held becomes a Go function, registered under a versioned built-in name ([ADR-003](ADR-003-run-folder-and-snapshot.md)). The families are listed in [architecture, Built-in steps](../architecture.md#built-in-steps-internalsteps).
- **Outcomes.** A built-in returns `ok`, `failed{reason, next}` or `blocked{reason, next}`. `blocked` parks the run, with no gate.
- **Results.** A built-in writes its JSON result to `output.json`, and its scalar fields are captured as a flat string map for conditions.
- **Idempotence.** Every built-in is idempotent, and reconciles with git and GitHub before any external write.
- **No shell in the model.** Shell and script steps are removed from the engine, and `skip_if` and `break_if` take capture expressions. Shipped workflows contain no shell.

## Consequences

- Workflows stay declarative: step order, conditions, loops with budgets, roles and sub-workflows.
- The logic is tested as Go, with real git and a recording `gh` stub.
- OldFactory's eight `exec.Command("jq", …)` sites disappear ([ADR-005](ADR-005-schema-validation-in-go.md)).
- A test can assert that no embedded workflow contains a shell step.

## Alternatives

- **Keep OldFactory's step scripts.** Rejected for the reasons in [ADR-001](ADR-001-absorbed-engine.md), Alternatives.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
