---
name: project-shape
description: Understand a product or codebase as it exists today, trace the important components and their connections, and recommend a practical git repository structure plus GitHub project/task structure for a small team. Use when asked to map the system first and then rationalize whether the work should live in one repo, multiple repos, an initiative repo with delivery repos, or another lightweight setup.
version: 1.2.0
capabilities: [read-repo, edit-repo]
---

# Project Shape

Map the project first. Recommend structure second.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it runs as a headless edit step of project inception (J8). The block overrides the rest of this skill:

- The workflow made the greenfield selection before this step: don't run the guard.
- Take the brief, the research and the output path from the contract block, its input manifest and its arguments. Follow Inception mode, except that nobody can be asked:
  - the setup block's `owner`, `name` and `base_branch` are the repository and base branch the arguments name, which exists on GitHub;
  - its `visibility` is the one the brief states; without one, write `private` and record it in the handoff's `assumptions`;
  - include a `release` label: every plan's release-readiness issue carries it.
- Don't run `jq`: ProdCaptain checks the setup block after this step, and a block that fails stops the run with the problems to fix.
- Write only the output and the handoff. Run no `git` or `gh` writes.

## Goal

Produce a grounded recommendation for:

- the project's major components and how they connect
- the repository topology that best fits those boundaries
- the GitHub project/task structure that best fits a solo developer or small team

This skill is based on the spirit of the research-codebase skill, but it is not a pure documentation pass. It starts with documentation of what exists, then turns that understanding into a small set of repository and project-management options with one explicit recommendation.

## Core Rules

- Start from the real repository, not from abstract best practices.
- Read directly mentioned files first and use them as anchors.
- If the repository is still in planning phase, treat architecture and business docs as the primary source of truth and say so clearly.
- Describe current components, ownership boundaries, integration points, deployment surfaces, and release cadence before recommending structure.
- Prefer the simplest structure that a small team can operate comfortably.
- Recommend splitting repositories only when there is a strong reason such as independent release cycles, materially different access/control needs, or truly separate lifecycles.
- Do not invent services, teams, or technical boundaries that are not supported by the repository.
- Keep the recommendation concrete: name the folders or repos, explain why, and say what should be tracked where.

## Read First

Start with the smallest useful surface:

1. any files the user explicitly mentioned
2. `CLAUDE.md`
3. top-level directory layout
4. the matching profile's (`~/.factory/projects/<id>.json`) `context.docs[]` entries with roles `brief`, `architecture`, `system_design`, `adr_dir` and `roadmap`; for a missing role, or without a profile, discover the product overview / architecture / system design / ADR / roadmap docs in the repository
5. existing repository-structure or stack-rationale docs, if present
6. implementation code, if it exists

Then look for, if present: README.md, AGENTS.md or other repository rules. Do not assume any specific file names.

## Inception mode

When the profile `lifecycle` is `inception`, run the greenfield guard from the worktree root before emitting any inception output:

```sh
prodcaptain guard greenfield <profile-path>
```

A refused or failed run blocks: show its message and stop, with no setup block. An existing project being onboarded keeps its repository and backlog; topology work isn't part of onboarding. After the guard passes, the project has no code and no repository on GitHub yet:

- Work from the `brief` role document and the research document the operator passes (the greenfield research), not from code.
- The output format is unchanged, but the repository and project options are for a repository that doesn't exist yet.
- End the output with the setup block below: one fenced `json` block, the last in the output. It must pass `schemas/validate/project-shape-setup.jq` (`jq -e -f schemas/validate/project-shape-setup.jq <block.json>` from a factory checkout). Repository setup reads it later, so fix it until it passes.

```json
{"repo": {"owner": "<owner>", "name": "<name>", "visibility": "private|public", "base_branch": "<base_branch>"},
 "labels": [{"name": "<label>", "family": "<family>", "color": "<6 lowercase hex>", "description": "<one line>"}],
 "docs_label": "<one of the labels' names>",
 "milestones": [{"title": "<title>", "description": "<one line>"}]}
```

- `owner`, `name`, `visibility` and `base_branch` come from the operator. Ask for any not given; never assume them.
- `family` groups labels as the profile does (`github.labels{<family>: [..]}`), for example `type`, `area` or `priority`. Use at least the families the recommended GitHub structure needs.
- `docs_label` is the label used for documentation issues; it must be one of `labels[]`.
- Milestones follow the recommended structure, usually the stages of the brief's `## Release scope` (in a brief headed `## MVP scope`, written before that section was renamed, read the same way, that section). No due dates.
- Always product-ready: the first release is the complete, production-ready product, and only the operator defers an item. The milestones up to it build everything in the release scope, each production requirement met. A milestone after it holds only items the operator deferred under `### Later`, with their reason; never add one to move in-scope work out of the first release. In a brief headed `## MVP scope`, written before that section was renamed, read the same way, each `### Later` item is a deferral the brief's approval already holds, with or without a stated reason: never require a reason, a rewrite of the brief or a new approval for it.
- Names and titles are unique, with no newline or backtick; labels are at most 50 characters, titles and descriptions at most 100.

## Workflow

### 1. Establish the Real Project Surface

Identify what the repository currently contains:

- planning/docs only
- one application
- multiple deployable applications
- shared packages or libraries
- data/bootstrap tools
- ops/automation surfaces
- product or growth tooling

Record what is real today and what is only planned.

### 2. Build a Component Map

Describe the major surfaces and their relationships:

- user-facing products
- internal tools or operations flows
- data ingestion or scraping flows
- backend/platform dependencies
- integrations with third-party services
- documentation/planning surfaces that drive implementation

For each surface, note:

- purpose
- primary technology
- deployment/runtime boundary
- main inputs and outputs
- who would likely touch it in a small team

### 3. Identify Structural Boundaries

Before recommending repositories, evaluate the boundaries that matter:

- deploys independently or always together
- shares runtime contracts or only data contracts
- likely owned by the same people or different people
- changes daily with the app or only occasionally
- needs stronger isolation for secrets, permissions, or release risk
- benefits from shared tooling or would suffer from tooling mismatch

Use these boundaries, not aesthetics, to decide whether things belong together.

### 4. Produce Repository Topology Options

Always provide 2 to 4 options. Keep them realistic for a small team.

Use this option set when relevant:

1. **Single repository**
   - Best when the same small team touches everything, release coordination is high, and the cost of repo boundaries would outweigh the benefits.
   - Good default when the project is early or still validating scope.

2. **Single product repo with internal app/tool folders**
   - Similar to a monorepo in layout, but without heavy workspace machinery unless it is truly needed.
   - Good when there are multiple surfaces but little shared code.

3. **Multiple delivery repos with one lightweight initiative layer**
   - Use when mobile, web, backend, or data pipelines have materially different cadences or access boundaries.
   - The initiative layer can be a dedicated planning repo, a shared GitHub Project, or milestone-based tracking across repos.

4. **Staged split**
   - Start as one repo now, define the conditions that would justify splitting later.
   - Strong choice for a 1 to 3 person team when architecture suggests future separation but the present-day cost of multiple repos is too high.

For each option, include:

- what it would look like here
- why it fits or does not fit
- operational cost for a small team
- main downside

### 5. Produce GitHub Project / Task-Tracking Options

Recommend how work should be tracked across the repository shape.

Discuss only structures that are plausible for the current team size:

- **One GitHub Project for the whole initiative**
  - Tasks can point to one or many repos.
  - Best when the team is small and work often spans product, marketing, data, and operations.

- **One repo-centered project**
  - Best when almost all work lands in a single repository.

- **Initiative repo plus delivery repos**
  - Strategy docs, ADRs, roadmap, and cross-cutting issues live in the initiative repo.
  - Implementation issues and PRs live in each delivery repo.
  - Cross-repo work is coordinated with linked issues and a shared GitHub Project.

- **Milestones/releases without a separate initiative repo**
  - Useful when the team wants minimal overhead and can coordinate through labels, milestones, and one shared board.

For each option, explain:

- where roadmap items live
- where engineering tasks live
- how cross-repo work is linked
- what is simplest for the current team

### 6. Make One Explicit Recommendation

End with one clear recommendation for:

- repository structure
- GitHub project/task structure

Bias toward simplicity. For a small team, prefer:

- one repo over many when release coordination is high
- one shared GitHub Project over multiple boards when the same people touch all work
- staged separation over premature repo splitting

If recommending a future split, name the trigger conditions. Examples:

- mobile and web start shipping on different cadences
- scraper becomes an always-on service with different owners
- access/security requirements diverge
- CI/test/deploy time becomes a real drag

## Output Format

Return the result in this shape:

### 1. Project Summary

- what the project is
- what exists today
- what is planned next

### 2. Component Map

- major surfaces
- how they connect
- the boundaries that matter for repository decisions

### 3. Repository Structure Options

Use a compact comparison table or short bullets covering:

- option
- what it looks like here
- why it fits
- downside

### 4. GitHub Project Structure Options

Cover:

- single shared project
- repo-centered project
- initiative repo plus delivery repos if relevant

### 5. Recommendation

State:

- recommended repository shape
- recommended GitHub project/task structure
- why this is the best fit for the current team size and project stage
- what would cause you to revisit the decision later

## Quality Bar

The skill is successful when the recommendation:

- is clearly grounded in files from the repository
- reflects actual component and delivery boundaries
- gives the team a small number of realistic options
- avoids over-engineering for an early-stage team
- is specific enough that the team could set up the repos and board structure immediately

## Final Response Style

- Be direct and practical.
- Prefer concrete names like `app/`, `web/`, `scraper/`, `docs`, `shared GitHub Project`, or `initiative repo`.
- Call out when the repository is still pre-build and the recommendation is therefore based more on planned architecture than live code.
- If the current repository already contains a strong recommendation in docs, surface it and either affirm it or explain precisely where the docs leave room for another option.
