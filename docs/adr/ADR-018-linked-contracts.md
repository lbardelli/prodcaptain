---
id: ADR-018
title: A project may take its contracts from another project's profile
status: proposed
proposed_on: 2026-12-24
accepted_on: null
accepted_commit: null
deciders: operator
issue: 182
evidence: null
supersedes: null
---

# ADR-018: A project may take its contracts from another project's profile

## Status

**Proposed** on 2026-12-24, with issue #182. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **One design, several repositories.** A product's contract documents (brief, journeys, architecture, ADRs) can live in a design repository, while its code lives in another one with a profile of its own. Each profile's `context.docs` maps only documents in its own worktree.
- **What went wrong.** Onboarding the code repository found no contract documents, ended as completed, and pointed to Plan a new feature, which can't create contracts (#182). The operator was then told to create a profile for the design repository, which already had one.
- **Approvals are per project.** A contracts approval records each document's sha256 and HEAD in `~/.prodcaptain/approvals/<project>/`, read through that project's git ([ADR-004](ADR-004-builtin-steps.md), J11). Copying the documents, or their approvals, into the code project would leave two records of one decision.

## Decision

- **The link.** A profile may name, under `context.contracts_project`, the ID of the profile that holds its contract documents. Its own `context.docs` is then empty. The link is followed once: the profile it names must hold its own contracts, and a link to itself, to a profile that doesn't exist or to one that links in turn is refused with what to correct.
- **Reading.** A run of the linked project reads the holder's documents in the holder's worktree, and their approval states from the holder's approvals: `contract.check`, the contracts preflight, `prompt.compose`'s contract documents, `prodcaptain contracts`, Home and the Contracts screen. Each document says which project holds it.
- **Changing and approving.** Only a run of the holder changes or approves its documents. In the linked project, `approve-contracts` is refused, a contract blocker's action approves the document in the holder, by an `approve-contracts for=<run>` run there, which then continues the blocked run, as J11.3 has it; the holder's Contracts screen offers that review, and an onboarding whose chosen issue cites unapproved holder documents offers their review before Develop issue, and a design run, which changes the contracts, parks blocked at its start with **Plan it in *holder*** as its action, which carries the run's goal to Feature intake there. Editing the contract documents of two repositories in one run stays out of scope.
- **Setting it up.** Onboarding a profile that maps no contract documents and links no project asks the operator to create them, map the documents the project has, or link an existing profile from the list it shows (`onboarding.contracts`). Nobody is asked to create a profile that exists.

The rules are in [architecture, Settings and profiles](../architecture.md#settings-and-profiles-internalprofile) and [Built-in steps](../architecture.md#built-in-steps-internalsteps).

## Consequences

- A code repository can be onboarded against the design repository's approved contracts, and its delivery runs check citations against them.
- Feature intake in the code project can draft a brief, but its design is planned in the holder; changes to the contracts always go through a run of the design project.
- The approvals of one document stay in one place, the holder's.
- Moving a holder's worktree, or deleting its profile, makes every linked project refuse its contract reads until the link is corrected.

## Alternatives

- **Map paths outside the worktree in `context.docs`:** the documents would be read through the wrong git, and their approvals recorded under the wrong project.
- **Copy the contracts into the code repository:** two copies drift, and an approval of one says nothing about the other.
- **A chain of links:** one hop covers a design project and its code projects; more would make the holder ambiguous for no case seen so far.

## Approval record

- Proposed: 2026-12-24, with issue #182, at the operator's direction to change the contract documents in the issue's PR.
- Accepted as an ADR: pending the operator's approval of the PR.
