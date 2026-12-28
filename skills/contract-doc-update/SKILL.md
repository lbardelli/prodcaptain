---
name: contract-doc-update
description: Update a project's contract documents (journeys, system design, architecture, ADRs, roadmap) from an approved feature brief and its research, before planning starts, and write a summary of what changed and why. Use on a design path after feature intake. In project inception it creates the missing contract documents from the approved product brief and the design outputs, and given a security report it writes the architecture's Security section. With --onboarding it drafts an existing project's contracts from an approved brief and operator decisions. It edits only the profile's contract documents and new ADRs, and stops on a missing role or a contradicted ADR.
version: 1.0.0
capabilities: [read-repo, edit-repo, interactive]
---

# Contract Doc Update

Bring the contract documents in line with an approved feature brief, so the plan is written against documents that already say what the feature does.

## Usage

`/contract-doc-update <brief.json> [research-doc] [architecture-doc] [security-report] [adr ...]`

In create mode, `<brief.json>` is replaced by the approved product brief at the `brief` role: `/contract-doc-update [research-doc] [architecture-doc] [project-shape-output] [security-report]`.

For an existing project: `/contract-doc-update --onboarding <assessment> <approved-brief> <research> <security-report>`.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill uses:
- `context.docs[]`, the only documents it may edit, and the `adr_dir` role, the only place it may create files
- `context.rules[]`, the rules files it reads and may update only when also listed in `context.docs[]`
- `context.plans_dir` (default `docs/plans/`), where the summary is written

Without a profile, ask the user which document holds each role the brief needs, and treat only those as editable.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it runs as an interactive step of a design run, after the research and, on the architecture path, the solution architecture. The block overrides the rest of this skill:

- Take the brief, research document, solution architecture (on the architecture path), documents and output path from the contract block and its input manifest.
- On the architecture path, write each ADR the solution architecture proposes that the operator agrees to, under the `adr_dir` role, so the contract manifest records it.
- Write the summary at the output path the arguments name.
- The workflow applies the greenfield preflight before create mode.
- Stopping and asking (step 2) still applies: ask the operator in the session.
- Don't build or approve a contract manifest, and run no `git` or `gh` writes. ProdCaptain builds the manifest after this step, and the contracts gate shows it to the operator to approve.
- Write the handoff the contract block names, per the handoff schema the contract block shows, with every key it requires, and check it as the block says: `done`, with `reason` null, the summary's path in the `summary` and the `guide_disposition`; or `blocked` with the `reason`.
- **Onboarding.** When the arguments ask for onboarding mode, follow Onboarding mode, with these changes:
  - The assessment, brief, research and security report come from the arguments and the input manifest.
  - The setup's contracts gate replaces the `brief:` and `security:` approval lines, so skip those two checks.
  - In `## Security`, cite the report as `local evidence, not committed: onboarding run <run-id>, security.md sha256 <its sha256 in the input manifest>`.
  - On a reassessment, ProdCaptain stubs each missing role first: fill only the documents the arguments name.

## Rules

- Edit only `context.docs[]` files, and create new files only under the `adr_dir` role (and, in create mode, the missing `context.docs[]` files). The exceptions are the summary under `plans_dir` (step 5) and, in onboarding mode, the summary under the local onboarding directory. Any other edit is out of scope: stop and ask. Never edit the `journeys.json` beside a journeys document, nor offer to: ProdCaptain writes it (step 3).
- Update a `CLAUDE.md` or `AGENTS.md` claim only if that file is listed in both `context.rules[]` and `context.docs[]`.
- Never edit the `brief` role's document.
- Never invent a role, a document or a directory the profile lacks. Stop and ask. The one exception is create mode, which creates the missing files and directory of roles the profile already lists.
- Never change an accepted ADR. Supersede it with a new one, only after the operator agrees.
- Keep edits small and in each document's existing style and structure.
- Always product-ready. The first release is the complete, production-ready product, and only the operator defers an item: every journey, requirement and production requirement the brief puts in scope is in it. A document places an in-scope item in a later release only when the operator deferred it from that release: the product brief's `### Later` names it, with their reason, or with none in a brief headed `## MVP scope`, written before that section was renamed, read the same way (see Create mode). A feature brief's `non_goals` are out of its scope, not deferred. A product brief's `### Later` defers an item from the first release only: on a feature-brief or standalone run, an item in that run's scope is in scope even when the product brief's `### Later` names it. Never move anything later to simplify a document, a roadmap or a design.
- Don't commit. Committing is the operator's.

## Create mode

When the profile `lifecycle` is `inception` and this isn't onboarding mode, run the greenfield guard from the worktree root first:

```sh
prodcaptain guard greenfield <profile-path>
```

A refused or failed run blocks: show its message and stop. After it passes, the contract documents don't exist yet, and this skill creates them:

- Create every `context.docs[]` file that doesn't exist, and the `adr_dir` directory, from the approved product brief (the `brief` role) and the design outputs passed in: the research document, the project-shape output, the architecture document and its ADRs, and the security report. Never create the `brief` role's document or edit it.
- Create only the roles the profile lists. A role with no entry is still never invented.
- Each journey document gets the brief's journeys, written as in step 3. The `architecture` and `system_design` documents get the solution architecture's components, boundaries, interfaces and data. The `architecture` document also gets the `## Technology set` and `## Production requirements` sections (below), from the architecture output and the brief. Each architectural decision in the architecture output becomes an ADR as in step 4.
- Write what the inputs say and nothing more. An unknown stays an open question in the document that needs it.
- The brief's scope is its `## Release scope`. In a brief headed `## MVP scope`, written before that section was renamed, read the same way, each `### Later` item is a deferral the brief's approval already holds, with or without a stated reason: never require a reason, a rewrite of the brief or a new approval for it.
- Step 2's stops still apply, except that a cited document not existing yet is expected, and the technology-set stop doesn't apply to a member the architecture output's Technology Set lists: that list is the initial set, and a member justified in the design rationale needs no ADR. A technology outside that list, or a member serving components the list doesn't give it, still stops.
- The slug in the summary path (step 5) is the profile `id`, and its `Brief:` line is the `brief` role path.

## Onboarding mode

`--onboarding` takes precedence over create mode, on any `lifecycle`. The local onboarding directory is the assessment's directory. These override the rest of this skill; the other rules still hold.

Stop before writing unless all of these hold:

- all four inputs are given and exist
- the profile is `inception` (staged), or it is `active` and the target is a role stubbed in this run whose row records confirmed intent
- the assessment's repository and base SHA match the project: `github.repo`, and the base commit is an ancestor of `HEAD`
- the SHA-256 of `<approved-brief>`, the mapped `brief` role file, equals the hash on the `brief:` line under the assessment's `## Approvals`
- the SHA-256 of `<security-report>` equals the hash on the `security:` line there

Each readiness row's operator disposition decides what may be written:

| Disposition | Write |
| --- | --- |
| `doc-wrong` | On a staged profile, the agreed correction to that mapped document, after the operator reviews it. On an active profile, none: doc triage. |
| `code-wrong` | None: the contract is preserved. The row records or links a remediation goal. |
| `intent-change` | None: it goes through feature intake. |
| undecided | None. |

- Draft a missing mapped role only from intent the operator confirmed, recorded in the assessment. Observed behavior alone is not intent. An unknown stays an open question.
- On an `active` profile, fill only the stubbed documents (files holding only their title), and edit no other contract. A mapped role whose file doesn't exist is never created: stop and have it stubbed on a docs branch.
- Never edit the brief; its `doc-wrong` row goes through `project-intake`. Never change an accepted ADR.
- **Security section.** The approved `security:` line replaces the replace-and-compare rule below: write `## Security` only when `architecture` is a stubbed role, or the profile is staged and either `architecture` is a missing role drafted from confirmed intent or the row covering the section (the `## Security` section's row, else the architecture row) is `doc-wrong`. It holds the report's reconciled requirements, Preserved, New and Changed (new text), word for word, leaving Retired ones out. Otherwise leave the architecture's section as it is, and list under the summary's `## Not changed` each New, Changed or Retired `SEC-<n>` that wasn't applied.
- **Technology set.** On a staged profile, write `## Technology set` (the section below) from the assessment's technology-set rows. Stop before writing it while a row has no disposition or the repository-wide tooling default is not named, and stop and ask before replacing an existing section. Members come only from the individual technology rows: each `doc-wrong` technology row is a member, owning the components its row names; its justification is the operator's decision at the onboarding base commit, `Onboarding decision at <base sha>: local evidence, not committed: onboarding run <run-id>, assessment.md#readiness`, and it needs no ADR. A `code-wrong` or `intent-change` technology row is not a member: list it under the summary's `## Not changed` with its removal goal or route. The `repository-wide tooling default` row only fills the `Repository-wide tooling default:` line with the technology it names, which the set must hold; whatever its disposition, it is never a member and never listed under `## Not changed` as a removal. Development does not extend a technology outside the set. Step 2's technology-set stop doesn't apply to these members. On an `active` profile, write no technology set: the change goes through feature intake, and the summary's `## Not changed` says so.
- **Local evidence.** The local onboarding directory is ignored by Git, so no contract or ADR cites a bare path inside it. Cite a committed summary, or write `local evidence, not committed: onboarding run <run-id>, <file>[#<section>]`. In `## Security`, the `Report:` line is `Report: local evidence, not committed: onboarding run <run-id>, <report file name> sha256 <the hash on the security: line>`. The local summary (step 5) may cite paths.
- **Summary (step 5).** Write `<local_onboarding_dir>/<profile-id>.contracts.md`, with the mapped brief path on its `Brief:` line, and cite the operator decision behind each change.
- **Hand off.** Next: return to `/onboard-project` for approval.

## Security section

In create mode, and natively whenever a security report (from `security-baseline`) is passed, write a section headed exactly `## Security` in the `architecture` role document. Other skills find it by that heading. Add it at the end. If the section already exists, stop and ask before replacing it: a new report numbers from `SEC-1`, so it may reuse or drop IDs that issues already cite. Show each existing `SEC-<n>` line beside the report's line with the same number, and list any ID found on only one side.

```md
## Security

Report: <security report path>
Project type: <project_types from the report>

### Requirements
- SEC-<n>: <the report's requirement, word for word> — Addressed: <path#section> | Open

### Open questions
- <each of the report's open questions, or None.>
```

- Copy every `SEC-<n>` from the report's "Security requirements", with its number and text unchanged. Never reword, merge, renumber or drop one.
- Mark each `Addressed` only when the architecture text states how it is met, citing that section; otherwise `Open`.
- Without an `architecture` role, stop and ask.

## Technology set section

In create mode, in onboarding mode on a staged profile (from the operator's decisions, see Onboarding mode), and on a design path whenever an architecture document is passed, write a section headed exactly `## Technology set` in the `architecture` role document, before `## Security`. It is the approved technology set: later design and development stay inside it, and review findings cite it as `<architecture path>#technology-set`.

```md
## Technology set

Repository-wide tooling default: <technology> — <CI, developer setup, other repository-wide tooling>

| Technology | Kind | Owns | Justification |
| --- | --- | --- | --- |
| <name and major version> | <language / runtime / framework / build or package toolchain / data store / cache / queue / message broker / external service> | <the components it owns> | <path#section of the design rationale, or the ADR path> |

Supporting components (startup, installation, build, test, CI, migration and operational tooling) use the technology of the component they support, or the repository-wide default. In create mode, an initial member justified in the design rationale needs no ADR. Only a design decision recorded in an ADR adds a member or lets a member serve components it does not own. Ordinary libraries within an approved language are not members; they stay under normal review and the security baseline.
```

- List every language, runtime, framework, build or package toolchain, data store, cache, queue, message broker and external service the architecture output adopts, each with the components it owns and one justification. A product may use several technologies by design.
- In create mode, take the set from the architecture output's Technology Set section. Without one, or with a member that has no owned components or justification, or no repository-wide tooling default, stop and ask.
- On a design path, change the set only as an ADR passed in or written in this run decides: add the member, or widen its components, with that ADR as its justification. Remove a member only as the architecture output decides. Without an existing section, write it only from an architecture output that lists the full set: a member the `architecture` document already explicitly adopts, for the components it gives it, needs no ADR; any other member, or wider ownership, needs its ADR as above. Otherwise leave it absent and say so under `## Not changed`.

## Production requirements section

In create mode, and on a design path whenever the brief or the architecture output adds or changes a production requirement, write a section headed exactly `## Production requirements` in the `architecture` role document, before `## Security`.

```md
## Production requirements

Source: <brief role path, or the feature brief>

| Requirement | Increment | Threshold | Met by | Verification |
| --- | --- | --- | --- | --- |
| <Deployment and configuration / Security / Reliability / Recovery / Support: the requirement> | <First release (on a design path, the feature's release), or the deferred item> | <threshold, "Open: <open question>" or "Not applicable: <reason>"> | <path#section; SEC-<n> for a security requirement> | <the test, check, drill or manual step that shows it is met, and when it runs> |
```

- Carry every production requirement the brief states (its Constraints, Success measures and the open questions that name an increment; for a feature, the production obligations in its `acceptance[]`) with the architecture output's verification. Write what the inputs say: an unknown threshold or verification stays `Open: <open question>`.
- A requirement in scope is in the first release (on a design path, the feature's release). Only a requirement of an item the operator deferred from that release names that item.
- Create mode writes the full table. On a design path, add or change rows only for the requirements the brief or the architecture output adds or changes; every other existing row stays as written, with its threshold, `Met by` and verification. Add the feature brief to the `Source:` line rather than replacing it.
- A security requirement cites the `SEC-<n>` that covers it. This section never removes, rewords or renumbers the `## Security` section or a `SEC-<n>`; those change only as the Security section rules above allow.

## Workflow

### 1. Read

Read in full:
- the feature brief (`<slug>.brief.json`, and its `.brief.md` rendering if present)
- the research document, if given
- the architecture document, if given
- every `context.docs[]` entry the brief cites, plus the `architecture` and `system_design` roles
- the ADRs under `adr_dir`, and any ADRs passed in
- the `context.rules[]` files

### 2. Stop and ask when

- a document the change needs has no role in the profile (for example, a journey change with no `user_journey` or `customer_journey` entry, or an ADR needed with no `adr_dir`)
- a cited document does not exist
- a `journey_changes[]` `path` is not a `context.docs[]` entry with the same `role`
- that entry has a `section`, and the brief's `section` is neither that heading nor one nested under it
- a change contradicts an accepted ADR: name the ADR and the conflicting decision, and ask whether to write a superseding ADR or to change the brief
- a change needs a technology outside the technology set, or a member serving components it does not own, and no ADR passed in or decided in this run approves it: name the technology and ask (it goes back through the architecture path). In create mode, writing the initial set is not such a change for a member the architecture output's Technology Set lists, with the components it gives that member: a member justified in the design rationale needs no ADR. Otherwise the technology set is the `## Technology set` section; without that section, it is the technologies the `architecture` document explicitly adopts, each for the components it gives it, as `feature-intake` reads it. So on a design path that writes the section for the first time, a technology the project already uses needs no ADR, and a new technology or wider ownership still stops without its ADR.
- the brief's `missing_roles[]` is non-empty and a missing role is one this update needs
- a `context.docs[]` entry this update edits (a journey, `architecture` or `system_design` role) has the `brief` role's `path`: the brief can't be edited, so ask for a separate file

Don't continue past a stop until the operator answers.

### 3. Update the journeys

For each brief `journey_changes[]` entry, edit its `path`, inside the brief's `section` when one is set. Never edit outside the matching `context.docs[]` entry's `section` when that entry has one.

| Write | Meaning |
| --- | --- |
| Step | The new or changed step, named as the brief names it, in the journey's order. A removed step is deleted, with a one-line note of why. |
| Success condition | What the user sees or can do when the step succeeds. It must be observable, so that a plan can test it. |
| Trust and edge states | What happens on failure, empty or partial data, lost permission, retry and abandonment, and what the user is told. |
| Priority | `must`, `should` or `could` for this feature. |

**A document the journey builder wrote.** When the journeys document starts its body with `<!-- Written by ProdCaptain's journey builder from journeys.json beside it.`, ProdCaptain reads it back after this step and writes `journeys.json` from it, so the two stay in step. Never edit `journeys.json`, and never offer to: ProdCaptain refuses the edit. Keep the document in the builder's layout instead, changing only:

- the `## Personas` items, `- **P<n> <name>**`, with ` — <description>` when there is one;
- in a journey's section, its `- **Persona:**`, `- **Trigger:**` and `- **Success:**` lines, its `| ID | Step |` table, one row per step with its ID and text, and the items of its `**Decisions:**` and `**What can go wrong:**` lists (`- None recorded.` when empty);
- a new journey, as a section `## J<n> — <title>` in that same layout, with no flowchart;
- the `## Open questions` items.

Write a step's success condition and edge states in its text or in the journey's lists: the layout has no other column, and no other text. A new ID takes the next number of its kind, past every one the document uses or its `Retired IDs` line lists; a removed step or journey keeps its ID retired. Leave the Mermaid flowcharts and the `Retired IDs` line as they are: ProdCaptain draws them again. When a change can't be written in this layout, say so to the operator before writing it, and ask which they want: the change written in the layout, or the document as they want it, with `journeys.json` removed (deleted, never edited), so that the next journey builder converts the document once. Those are the only two answers to offer.

### 4. Update the rest, when affected

- **System design or architecture** (`system_design`, `architecture` roles): the brief's `architecture_areas[]`, with each new boundary's responsibility, interfaces and data.
- **Technology set and production requirements** (`architecture` role): as the two sections above say. Keep the `## Security` section and every `SEC-<n>` reference.
- **ADRs** (`adr_dir` role): one new ADR per architectural decision (an initial Technology set member justified in the design rationale is not one), named `ADR-<nnn>-<slug>.md` and numbered after the highest existing one. Use the existing ADRs' layout. Status: `Proposed`.
- **Rules**: update only claims the feature makes untrue in files listed in both `context.rules[]` and `context.docs[]`.
- **Roadmap** (`roadmap` role): only if a phase or milestone moves.

### 5. Write the summary

Write `<plans_dir>/<slug>.contracts.md`, or the output path a factory run gives:

```md
# Contract updates — <slug>

Brief: <plans_dir>/<slug>.brief.json

## <path>[#<section>] (<role>)
- Changed: <what changed>
- Why: <the brief entry or decision behind it>
```

One section per changed or created document, in the order edited. End with a `## Not changed` section listing the cited documents that needed no edit, or `None.`.

### 6. Hand off

Don't build a contract manifest; ProdCaptain builds it from the profile's documents. End with:

```md
- Contracts: <the summary path>
- Changed: <path>, <path>
- New ADRs: none | <path>
- Next: review the diff, then run `factory approve` on the contract manifest once it exists (Stage 3), or on each changed document until then. Commit the documents and the summary.
```
