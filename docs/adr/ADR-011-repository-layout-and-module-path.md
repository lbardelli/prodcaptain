---
id: ADR-011
title: One repository, module path prodcaptain, extension in vscode/
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/project-shape.md#5-recommendation
supersedes: null
---

# ADR-011: One repository, module path prodcaptain, extension in vscode/

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

Brief open question 5 asks two things: what the module path is, and whether the VS Code extension lives in the same repository. The worktree's `origin` is `lbardelli/ProdCaptain`.

[Project-shape](../project-shape.md#3-repository-structure-options) compared three options:

- one repository;
- separate binary and extension repositories;
- a separate content repository.

OldFactory's leak check searches code for every local profile's repository owner, which owns all of the operator's repositories (OldFactory `bin/factory:545-579`).

## Decision

- **One repository,** `lbardelli/ProdCaptain`: private, base `main`. This closes brief open question 5 (D6).
- **One Go module,** with module path `prodcaptain` and no host. The binary ships as a signed release and is never fetched with `go get`.
- **Top-level folders.**
  - `skills/`, `workflows/` and `schemas/` keep OldFactory's paths and are embedded by `embed.go`.
  - `vscode/` holds the extension, with its own `package.json` and lockfile.
  - The rest of the layout is in [architecture, Repository and package layout](../architecture.md#repository-and-package-layout): `tools/release/`, `release/allowed_signers` and `.github/dependabot.yml`.
- **No workspace tooling.**

## Consequences

- Imported content diffs cleanly against the OldFactory baseline `a903784`, and native skill links keep the form `<checkout>/skills/<name>`.
- No owner name appears in any import path.
- One commit is one release candidate and one acceptance record. A CLI change and the UI change that uses it land in one PR.
- Checks run two toolchains: Go and Node.
- Revisit this decision if:
  - the extension needs its own release cadence or a public Marketplace listing;
  - someone else maintains the extension, or maintains the skills for use without ProdCaptain;
  - the Go and Node checks still slow each other down after path filters.

## Alternatives

- **Two delivery repositories,** `ProdCaptain` and `prodcaptain-vscode`. Rejected: each CLI change that the UI uses takes two PRs, and "accepted at the commit it ships" becomes two commits.
- **A separate content repository,** `prodcaptain-skills`. Rejected: `go:embed` can't read another repository, so it needs a vendoring step and a pin, and the native and embedded skills can drift apart.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
