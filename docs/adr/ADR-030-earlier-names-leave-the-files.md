---
id: ADR-030
title: The earlier product's names leave the files, and the dated records leave the repository, before it opens
status: proposed
proposed_on: 2026-12-30
accepted_on: null
accepted_commit: null
deciders: operator
issue: 334
evidence: null
supersedes: ADR-022 (in part: dated records and the earlier product keep their names)
---

# ADR-030: The earlier product's names leave the files, and the dated records leave the repository, before it opens

## Status

**Proposed** on 2026-12-30, with issue #334. As an ADR, it is accepted when the operator approves the PR that adds it.

It supersedes two decisions of [ADR-022](ADR-022-rename-to-prodcaptain.md): that the dated records keep the old name, and that the earlier product keeps its names. The rest of ADR-022 stands.

## Context

- **The repository will be public.** The earlier product, from which ProdCaptain's skills, schemas and profile format came, and the dated records that name it describe projects and repositories a visitor can't open. They make the repository look unfinished.
- **ADR-022 kept them.** It renamed everything that ships or is current, and left the dated records (`docs/plans/`, `docs/research/`, the solution architecture, the security baseline, `docs/PROJECT_OVERVIEW.md`, `docs/project-shape.md` and `docs/imports.md`) and the earlier product's names as they were.
- **Some names are formats, not words.** Existing projects and runs use `~/.factory`, a project's `.factory/`, `<git-dir>/factory-claim/` and the `Factory-*` commit trailers. `prodcaptain profile import` still reads the earlier profile format.

## Decision

- **The earlier product's names leave the files**, the history's file versions included once it is rewritten (#334, part 2). They stay only in:
  - ADR-022 itself, which records the rename;
  - `testdata/snapshots/`, which holds the content of published releases and stays as long as they are supported;
  - the licence notices that need them: `NOTICE`, `internal/engine/NOTICE` and each absorbed package's `doc.go`;
  - encoded and binary data, which hold bytes, not names, and can't be reworded: the image and video files under `docs/`, and the base64 data embedded in `docs/design/prodcaptain-design-system.html`. A case-insensitive search for the earlier product's abbreviation matches some of their byte sequences.
- **The dated records leave the repository.** What a current document still relies on moves first: the operator's decisions D1 to D15 to [docs/maintainers/decisions.md](../maintainers/decisions.md), the security baseline's answers and checklist to the architecture's [Security](../architecture.md#security) section, the start-cost spike's result to [ADR-006](ADR-006-cli-json-api-and-watch.md), and the list of imported skills and schemas to the architecture's [Embedded content and native skills](../architecture.md#embedded-content-and-native-skills). No current document cites a dated record; an ADR whose evidence was one cites the architecture section that now holds it, or `null`.
- **No behaviour is removed.** Importing a profile of the earlier format still works, and `~/.factory`, `.factory/`, `factory-claim/` and the `Factory-*` trailers keep their names. Only the wording changes: messages, buttons, comments, tests and documents say "the earlier profile format" or "an earlier profile", and the button that imports one is **Import the earlier profile**.
- **Comments and tests that cited the earlier product** keep the reason and drop the citation, with its issue number.
- **The webview's style tokens** lose the earlier product's prefix in a script run on the same branch.

## Consequences

- A search of `main` for the earlier product's names, as #334's acceptance criteria give it, finds only the exceptions above: the files that keep the names, and the byte matches in the encoded and binary data. The webview's style tokens are no exception, since the script renames them.
- The issue numbers that cited the earlier product's tracker are gone from comments; the reasons they gave stay.
- The provenance of each imported file, and the procedure that checked it byte for byte against its source, leave with `docs/imports.md`. The architecture still lists which skills and schemas are imported and which are ProdCaptain's own.
- The command's usage is `prodcaptain profile import <earlier-profile.json>`.

## Alternatives

- **Keep the dated records and the names, as ADR-022 decided:** visitors would read about projects and repositories they can't open.
- **Rename `~/.factory`, `.factory/`, `factory-claim/` and the trailers too:** existing projects and runs under way use them, so every reader would need to accept both names.

## Approval record

- Proposed: 2026-12-30, with issue #334.
- Accepted as an ADR: pending the operator's approval of the PR.
