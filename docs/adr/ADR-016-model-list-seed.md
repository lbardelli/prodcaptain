---
id: ADR-016
title: The model lists start from a list built into each pin
status: proposed
proposed_on: 2026-12-20
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#settings-and-profiles-internalprofile
supersedes: null
---

# ADR-016: The model lists start from a list built into each pin

## Status

**Proposed** on 2026-12-20, from the feature brief `model-list-seed`. The operator chose the source of the seed and settled its four design questions on 2026-12-20. As an ADR, it is accepted when the operator approves the PR that adds it.

**Superseded in part** by #93: the pinned list still drives the settings, the efforts and the families, but the `models` check of doctor and every run start asks Codex, with `codex debug models`, which models it offers the account a run uses, and refuses a run whose Codex role's model isn't one of them. A list that check can't read refuses nothing. "ProdCaptain never asks a CLI for its models" below no longer holds for that check.

## Context

- **The lists start empty.** Issue #40 (PR #135) adds one model list per provider to the user settings: each model's ID, label, supported efforts and model family. Its scope leaves the lists empty, so the operator has to know every model ID before choosing one. The project overview (§6.3) wants them seeded with the models the installed CLIs offer.
- **The CLIs can't be asked reliably.** Claude Code 2.1.332 has no command that lists its models: `--model` takes an alias or a full name. Codex has `codex debug models`, a debugging command whose JSON format isn't stable and which gives no model family, the field review independence needs.
- **Models depend on the CLI version.** Like the quota fixtures ([ADR-008](ADR-008-accounts-and-quota.md)), what a model ID means holds for the CLI build it was checked on, and ProdCaptain runs only pinned builds ([ADR-015](ADR-015-install-cli.md)).

## Decision

- **A list per pin.** Each pin in `internal/agentcli/pins.go` also lists the models its version offers: ID, label, supported efforts and family. ProdCaptain never asks a CLI for its models.
  - **Claude Code:** both the aliases, such as `opus` and `sonnet`, and the full model names.
  - **Codex:** the models of the pinned version's catalog, except those it hides.
  - **Efforts:** only `low`, `medium`, `high` and `xhigh`, the ones ProdCaptain accepts. Codex's others (`max`, `ultra`, `persistent`) are left out.
  - **Family:** the one review independence decides from the model's ID.
- **Where the list comes from.** It is recorded with the pin, a release-time step: Codex's from `codex debug models` run on the pinned copy, and Claude's from the vendor's model documentation for that version.
- **The seed.** A provider with no model list in `~/.prodcaptain/config.json` reads as its pin's list. Reading writes nothing.
- **An edit.** Editing any field of a provider's list stores the whole list in `config.json` as the operator's. No later read, run or upgrade overwrites a field the operator set.
- **A pin change.** When a release changes a provider's pin, that provider's list, seeded or edited, gains the models the new version offers that it lacks. A model the new version no longer offers stays, marked historic. No model is deleted.
- **Roles.** Seeding never sets or changes a role's model or effort.

The rules are in [architecture, Agents, roles and accounts](../architecture.md#agents-roles-and-accounts) and [Settings and profiles](../architecture.md#settings-and-profiles-internalprofile).

## Consequences

- An operator, a first-time one above all, can pick a model and an effort without knowing the IDs, and the seed is the same on a Mac with no CLI installed and no network.
- **Recording a pin gains a step.** To ADR-015's release-time steps (vendor checksum, `codesign` team, fixtures), add: record the models that version offers. A Go test fails on a pin with no model list.
- `pins.go` keeps the model lists of earlier pins, so a model a new version drops is still known, and shown as historic.
- A model the vendor adds between pins reaches the lists only with the next pin, as a newer CLI release reaches runs only with a new pin (SEC-2).
- **Open:** whether a role may name a historic model, and what a run does with one. The plan decides.

## Alternatives

- **Ask the installed CLIs:** Claude Code has nothing to ask, and Codex's command is a debugging tool with no family. A run's list would also depend on what is installed.
- **Keep the lists empty:** every operator types model IDs by hand, which issue #40 leaves as the only way.
- **Delete the models a new pin drops:** a role or a run that named one would point at nothing in the list.

## Approval record

- Proposed: 2026-12-20, `/contract-doc-update` from the brief `model-list-seed` (open item R1-2 of issue #40's delivery).
- Source of the seed chosen by the operator: 2026-12-20 (a list built into each pin).
- Design questions settled by the operator: 2026-12-20.
- Accepted as an ADR: pending the operator's approval of the PR.
