---
id: ADR-022
title: The product is renamed from Bfactory to ProdCaptain before v1.0.0, with no aliases
status: proposed
proposed_on: 2026-12-26
accepted_on: null
accepted_commit: null
deciders: operator
issue: 238
evidence: null
supersedes: null
---

# ADR-022: The product is renamed from Bfactory to ProdCaptain before v1.0.0, with no aliases

## Status

**Proposed** on 2026-12-26, with issue #238. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-030](ADR-030-earlier-names-leave-the-files.md) (#334): the dated records leave the repository, and the earlier product's names leave the files, except in this ADR, `testdata/snapshots/`, the licence notices, and the encoded and binary data whose bytes a search matches. `~/.factory`, `.factory/`, `factory-claim/` and the `Factory-*` trailers keep their names. The rest stands.

## Context

- **A new brand.** The product's name becomes ProdCaptain, with the domain `prodcaptain.run` (#238).
- **Nothing has shipped.** No release exists yet. After v1.0.0, `prodcaptain update` on an installed copy looks for a package, a program and a signer by name, so a later rename would need migration code in the updater, the settings folder and the extension.
- **The old name is everywhere.** The trial rename on `5a9526e` changed 609 files: the Go module, the command, its variables and folders, the release, the extension, the skills and workflows, and the documents.

## Decision

- **Rename everything that ships or is current, in one pull request,** before the v1.0.0 build:

  | Where | Before | After |
  | --- | --- | --- |
  | Product name in text and screens | Bfactory | ProdCaptain |
  | Command, Go module, `cmd/` folder | `bfactory` | `prodcaptain` |
  | Environment variables | `BFACTORY_*` | `PRODCAPTAIN_*` |
  | Settings folder | `~/.bfactory` | `~/.prodcaptain` |
  | Scratch folder in a worktree | `.bfactory/` | `.prodcaptain/` |
  | Git repository | `lbardelli/Bfactory` | `lbardelli/prodcaptain` |
  | VS Code extension ID | `bfactory.bfactory` | `prodcaptain.prodcaptain` |
  | Release archive | `bfactory-<tag>-darwin-arm64.tar.gz` | `prodcaptain-<tag>-darwin-arm64.tar.gz` |
  | Signer in `release/allowed_signers` | `bfactory-release` | `prodcaptain-release` |
  | Extension icon | a "B" (`media/bfactory-b.svg`) | a "P" (`media/prodcaptain-p.svg`) |

- **No aliases, fallbacks or migration code.** No old command, variable, folder or extension ID is read, because no installed copy uses them.
- **Dated records keep the old name:** `docs/plans/`, `docs/research/`, the solution architecture, the security baseline, `docs/PROJECT_OVERVIEW.md`, `docs/project-shape.md` and `docs/imports.md`. Links to them keep their paths. Closed issues, merged pull requests, commit messages and `factory-item` markers aren't changed.
- **The earlier product keeps its names:** "Bardelli Factory", "BF", `~/.factory` and the `Factory-Run`, `Factory-Step` and `Factory-PR` commit trailers.
- **The release key stays.** Only its principal and namespace change; the key and its fingerprint are the same.
- **The leak check keeps out the new name** as the product's own vocabulary ([ADR-012](ADR-012-leak-check-product-vocabulary.md)). The operator adds `bfactory` to `leak-terms.txt`, so the old name fails the check if it comes back to the shipped folders.

## Consequences

- The operator renames the GitHub repository after the pull request merges, and moves the local setup: the build profile, `~/.prodcaptain`, the skill links, the extension and the release key's files (#238, parts B and C). Until the profile's check commands run `./cmd/prodcaptain`, the pull request's checks fail.
- GitHub redirects the old repository address, so older links keep working, as long as no new repository named `Bfactory` is created.
- Runs recorded under `~/.bfactory` aren't carried over.
- The design system in `docs/design/` is renamed, and its images are rendered again from it.

## Alternatives

- **Rename after v1.0.0:** every installed copy would need the updater, the settings folder and the extension to accept both names.
- **Keep the old name inside the code and change only what people see:** the command, the folders and the variables are what people type, so the old name would stay in front of them.

## Approval record

- Proposed: 2026-12-26, with issue #238.
- Accepted as an ADR: pending the operator's approval of the PR.
