---
id: ADR-012
title: The leak check leaves out ProdCaptain's own name
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#repository-and-package-layout
supersedes: null
---

# ADR-012: The leak check leaves out ProdCaptain's own name

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

- **The brief** requires project-agnostic content: skills, workflows, schemas and fixtures name no project's repositories, labels or paths.
- **OldFactory's leak check.** It searches code, ignoring case, for terms from every local profile (`bin/factory:545-579`):
  - `id`;
  - `github.repo` and its parts, and `repos[]`;
  - `identity_terms[]`;
  - `leak-terms.txt`.
- **The problem.** Doc triage on ProdCaptain itself keeps the user guide current (brief, Support), and it needs a profile for ProdCaptain. That profile's terms would match every import of module `prodcaptain`.
- **OldFactory's profiles.** While OldFactory is still in use, its profiles in `~/.factory/projects/` name the operator's real projects.

## Decision

- **Where the terms come from.** Every profile in `~/.prodcaptain/projects/` and, while OldFactory is in use, every OldFactory profile in `~/.factory/projects/` (D15).
- **The product's own vocabulary is removed.** `prodcaptain` is taken out of the term set, and the check reports what it dropped. Owners and other repository names are still searched.
- **What it scans:** `skills`, `workflows`, `schemas`, `cmd`, `internal`, `tools`, `vscode` and `testdata`.
- **One file is skipped:** `internal/engine/NOTICE`, which must keep Agent Runner's name and authors under its MIT licence ([ADR-001](ADR-001-absorbed-engine.md)). AR's other product strings are renamed at import, so nothing else needs an exception.
- **Where it runs.** `prodcaptain doctor --leak-check` runs as the `leak-check` factory check and in the release tool.

## Consequences

- A ProdCaptain profile for ProdCaptain is possible, so doc triage can run on ProdCaptain itself.
- The release repository's name is set at build time (`-ldflags -X`), never in the source.
- A planted project term still fails the check.
- A profile that names Agent Runner's repository does not fail on the absorbed engine's notice.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
