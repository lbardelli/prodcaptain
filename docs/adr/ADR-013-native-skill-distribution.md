---
id: ADR-013
title: Skills are extracted from the binary and linked; their scripts become subcommands
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#repository-and-package-layout
supersedes: null
---

# ADR-013: Skills are extracted from the binary and linked; their scripts become subcommands

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

The factory skills are also used natively, in Claude Code and Codex, without a run. OldFactory links `~/.claude/skills/<name>` to a checkout (`bin/factory:477-484`).

Six of the skills' bundled files are shell scripts. The brief asks for Go only, and the operator decided on no shell scripts (D11).

## Decision

- **`prodcaptain skills link`:**
  - extracts the binary's `skills/` into `~/.prodcaptain/skills/<version>/`, and points `~/.prodcaptain/skills/current` at it;
  - links `~/.claude/skills/<name>` and `${CODEX_HOME:-~/.codex}/skills/<name>` to `current/<name>`;
  - leaves foreign entries untouched;
  - with `--from <checkout>`, links a working checkout instead, for development.
- **The scripts become subcommands:**
  - `secret-scan.sh` becomes `prodcaptain secret-scan`;
  - `greenfield-guard.sh` becomes `prodcaptain guard greenfield`;
  - `verify-approval.sh` becomes `prodcaptain onboarding verify-approval`;
  - `check-citations.sh` becomes `prodcaptain onboarding check-citations`;
  - `audit.sh`'s four commands become `prodcaptain audit-tests rank`, `merge`, `render` and `time`;
  - `publish.sh` becomes `prodcaptain audit-tests publish`.

  The skills that call them are updated, and `scripts/*.sh` is deleted from `skills/`.

## Consequences

- The skills work natively wherever the binary is installed, and versions can sit side by side.
- At the switchover, `~/.claude/skills` and `~/.codex/skills` point at ProdCaptain, and OldFactory can be archived.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
