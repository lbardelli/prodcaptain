---
name: project-intake
description: Interview the operator about a new project and write its product brief (problem, personas, goals and non-goals, high-level journeys, MVP scope, constraints, success measures, open questions) at the profile's brief role. Use first in project inception, before research and design, after the operator selects it with --greenfield, or from existing-project onboarding with the assessment as notes. It invents nothing, turns unknowns into open questions, asks before overwriting and writes no other file except the greenfield selection record.
version: 1.0.0
capabilities: [read-repo, edit-repo, interactive]
---

# Project Intake

Turn what the operator knows about a new project into a product brief that research, design and the contract documents can start from.

## Usage

`/project-intake [--greenfield] [notes-file ...]`

`--greenfield` selects project inception (J8) for a new project. An existing project goes through `/onboard-project`, which passes its assessment here as a notes file.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill uses:
- `context.docs[]`: the `brief` role, the one file it writes

Without a profile, or with no `brief` role, ask the user for the brief's path. Never assume one.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it runs as an interactive `manual-step`. The block overrides the rest of this skill:

- The workflow applies the greenfield preflight before this step; don't repeat the selection or run the guard. In project inception, the operator confirmed it in the New project launch form, and ProdCaptain recorded it.
- Take the brief path (the output path) and any notes files from the contract block, its input manifest and its arguments.
- Interview the operator in the session, as natively.
- Run no `git` or `gh` writes.
- **Onboarding.** The notes file is the onboarding assessment in the input manifest, in a run folder git ignores. Follow Onboarding notes, and cite it as local evidence of the onboarding run the arguments name. Record no `brief:` approval line: the setup's contracts gate approves the brief.

## Rules

- Write only the brief. Edit or create no other file. The one exception is the greenfield selection record and, when needed, its local ignore line (see Greenfield selection).
- Invent nothing. Every statement in the brief comes from the operator's answers or the notes files they passed. An unknown becomes an open question, never a guess.
- If the brief file exists, show what it holds and ask before overwriting it.
- Name no project other than the one the operator describes, and never assume a role the profile lacks.
- Keep it about the product, not the design: no stack, services or data model unless the operator states one as a constraint.
- Don't commit. Committing is the operator's.

## Route

Decide the route before reading or writing anything else:

| Route | When |
| --- | --- |
| Greenfield selection | `--greenfield` is passed. Follow Greenfield selection. |
| Onboarding | A notes file is an onboarding assessment: `.factory/onboarding/<run-id>/assessment.md`, whose first lines name the run. Follow Onboarding notes. No greenfield selection is needed. |
| Bare, profile `lifecycle` is `inception` | Run the guard. A refused or failed run blocks: show its message and stop. |
| Bare, any other case | Continue. |

The guard is `prodcaptain guard greenfield`, run from the worktree root as one command:

```sh
prodcaptain guard greenfield <profile-path>
```

Its stop message is `no greenfield selection for <id>: run /project-intake --greenfield for a new project, or /onboard-project for an existing one`.

## Greenfield selection

The operator selects J8 explicitly. Missing contract documents never select it, and an `origin` remote alone doesn't decide.

1. Require a profile whose `lifecycle` is `inception`. Otherwise stop.
2. Require a committed baseline without product implementation or delivery history. Check the committed tree (`git ls-files`), the history (`git log --all --oneline`, `git tag`) and the delivery evidence available: ask the operator about releases, deployments, issues and pull requests. When any of it shows an existing product, stop and point to `/onboard-project`.
3. Ask the operator to confirm the greenfield decision. Without a clear yes, stop.
4. Require `git check-ignore -q .factory/`. When it fails, add `.factory/` to the file `git rev-parse --git-path info/exclude` names, and check again.
5. Write `.factory/inception/selection.json`, then run the guard:

   ```json
   {"profile_id": "<profile id>", "worktree": "<git rev-parse --show-toplevel>",
    "starting_commit": "<git rev-parse HEAD>", "mode": "greenfield",
    "approver": "<the operator's login>", "decided_at": "<YYYY-MM-DDTHH:MM:SSZ>"}
   ```

## Onboarding notes

The brief describes a project that already exists:

- The sourcing rule and the brief headings below don't change. Current scope goes under `## MVP scope`.
- Mark each assessment observation as observed, apart from intent the operator confirmed, and cite it as `local evidence, not committed: onboarding run <run-id>, assessment.md#<section>`. The assessment is ignored by Git, so never cite its bare path in the brief.
- On an existing brief, change only what its `doc-wrong` row covers, after the operator agrees to the correction. The overwrite check still applies. On an `active` profile, don't edit the brief: its `doc-wrong` row goes to doc triage.

## Workflow

### 1. Read

Read any notes files passed in, and the brief file if it exists. Note which sections below they already answer, and where (`path#section`).

### 2. Interview

Ask about each section below that is still open, one section at a time, in this order. Keep each question short. "Not sure" is always a valid answer and becomes an open question.

| Section | Ask for |
| --- | --- |
| Problem | Who has what problem today, and what it costs them. |
| Personas | Each kind of user: who they are and what they need from the product. |
| Goals | What the product must achieve. |
| Non-goals | What it deliberately won't do. |
| Journeys | Each high-level journey: persona, trigger, the main steps, the outcome. Steps only; success conditions and edge states come later, in the contract documents. |
| MVP scope | What the first release must include, and what waits. |
| Constraints | Budget, deadlines, platforms, required providers, regulation, team, existing assets. Then the production requirements of each increment (see below). |
| Success measures | How the operator will know it worked, observable or measurable, with each production requirement's threshold where known. |

When an answer is vague, ask one follow-up. If it stays vague, record it as given and add an open question.

**Production requirements.** Every delivery increment is production-quality within its scope and advances the intended final product: a small MVP narrows what is built, not how well it must run. For the MVP, and for each `Later` increment the operator names, ask what must be true for it to be used in production:

- **Deployment and configuration:** where and how it runs, and what is configured per environment.
- **Security:** who may access what, which data needs protection, any regulation that applies.
- **Reliability:** availability, performance and capacity it must hold.
- **Recovery:** backup, acceptable data loss and time to restore.
- **Support:** who operates it, how users get help, and how fast.

Record each requirement under `## Constraints` and its measurable threshold (for example availability, time to restore, response time) under `## Success measures`. A requirement the operator says doesn't apply is recorded as not applicable, with their reason. An unknown threshold becomes an open question that names the increment it blocks.

### 3. Write the brief

Write the brief at the `brief` role path:

```md
# <Product name> — Product brief

Date: <YYYY-MM-DD>

## Problem
## Personas
## Goals
## Non-goals
## Journeys
### J<n> — <name>
- Persona:
- Trigger:
- Steps:
- Outcome:
## MVP scope
Every delivery increment is production-quality within its scope and advances the intended final product.
### In
### Later
## Constraints
- Deployment and configuration:
- Security:
- Reliability:
- Recovery:
- Support:
- <each other constraint>
## Success measures
- <each measure, with its threshold where known>
## Open questions
- <each unknown or "not sure", with the section it blocks; an unknown threshold also names the increment it blocks>
```

Every section is present. A section with no answer says `Unknown — see Open questions.` and has a matching open question; so does each production requirement line with no answer. `## Open questions` says `None.` only when nothing is unknown.

Show the brief to the operator and apply their corrections before handing off.

### 4. Hand off

End with:

```md
- Brief: <path>
- Open questions: <n>
- Next: <by route>
```

| Route | Next |
| --- | --- |
| Greenfield | review and approve the brief, then run `research-codebase` (greenfield mode in inception) |
| Onboarding | return to `/onboard-project`: record the brief approval in the assessment, then run the security baseline and contract drafting |
| Any other | review and approve the brief |
