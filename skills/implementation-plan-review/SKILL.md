---
name: implementation-plan-review
description: Expert review of an implementation plan against a GitHub issue/enhancement description (provided as a local file or a GitHub issue URL) and the current repository codebase. Use when asked to critique a plan for correctness, completeness, codebase alignment, risks, and test/rollout readiness (do not implement).
version: 1.0.0
capabilities: [read-repo, github-read]
requires: []
---

# Implementation Plan Review (Expert)

Review an implementation plan for coverage, correctness, and fit with the current codebase. Do not implement.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it runs as the read-only reviewer of a design run, in a fresh session. The block overrides the rest of this skill:

- Take the plan, the approved manifest, the feature brief and the contract-doc update's summary from the contract block and its input manifest. Read GitHub only through files in the input manifest.
- Review as the Workflow says, and decide the verdict by its rule: `blocked` when the review has any Blocker, `pass` otherwise.
- From the second review of a plan on, the input manifest has the previous review, of an earlier revision: check it as step 7 says.
- Output only one JSON object that conforms to `schemas/plan-review.json`: `verdict`, `blockers[]` (each Blocker on one line of at most 1000 bytes, and none when the verdict is `pass`) and `review`, the review in the Required output format without its frontmatter. A longer Blocker fails the step: name there the requirement it breaks, the plan's line and what goes wrong, and put the full evidence and the fix in `review`. No prose around it, no code fences.
- ProdCaptain writes the review file, with the frontmatter `plan_sha256` (the revision you reviewed, which the contract block names) and your `verdict`. Write no files, and run no `git` or `gh` writes.

## Inputs

- Implementation plan: a local file path.
- Issue/requirements: either (a) a local file path, or (b) a GitHub issue number or URL.

Contract inputs, read too:
- the `context.docs[]` entries with role `brief`, `user_journey`, `customer_journey`, `architecture` and `system_design`, and the ADRs under `adr_dir`. In factory mode they arrive in the contract block. Report a missing role in §3; never invent it. Step 6 reads the `brief` and `architecture` roles: for a missing one, §3 names the role and the step 6 check it leaves unchecked, except the technology check, which treats a missing `architecture` document as an empty set.
- when the plan frontmatter has `contract_manifest: <path>@<sha256>`, that manifest and the feature brief it lists.
- the previous review of this plan, when there is one: in factory mode, the one in the input manifest; otherwise, the plan's `<name>.review.md` beside it.

For a GitHub issue, fetch it into a temporary file (requires `gh` auth and network access; otherwise ask for a local issue description file):

```bash
ISSUE_FILE="$(mktemp)"
gh issue view <n> --repo <owner>/<repo> --json title,body,url > "$ISSUE_FILE"
```

If `gh` is not authenticated, ask the user to run:

```bash
gh auth login
```

## Workflow

1) Ensure repo startup constraints are satisfied:
   - Follow any startup instructions in the repository's rules before doing other work.

2) Read the two inputs in full:
   - Plan file
   - Issue description file (local, or the fetched `$ISSUE_FILE`)

3) Apply strict versioning-comment policy:
   - Do **not** request or suggest any version bump (package version, `server.json`, etc.) unless the **issue description explicitly requires** a version bump/release/publish/tag.
   - Even if the plan changes externally-consumed surfaces (tool schemas, REST/OpenAPI, manifests), treat missing version bump steps as **intentional** unless the issue says otherwise.

4) Validate codebase reality (start targeted, expand as needed):
   - Start by finding referenced modules/configs/env vars/tests with `rg` (fast and low-noise).
   - Prefer opening the minimal set of files *first* to confirm patterns and naming, but broaden freely if you suspect hidden coupling or cross-cutting behavior (e.g., shared helpers, config loading, response models, pagination, truncation).
   - If the plan touches public interfaces, docs, or tests, cross-check the rules in profile `context.rules`, or `CLAUDE.md`/`AGENTS.md` if present.
   - If it improves confidence, use any other repo investigation strategy (e.g., inspect docs like `SPEC.md`/`API.md`, check tests, use `git blame`, or run unit tests/lint locally).

Suggested commands (adapt as needed):

```bash
rg -n "name_in_plan|function_in_plan|ENV_VAR_IN_PLAN" -S .
rg -n "RouteOrHandlerPattern|LoggingHelperPattern" <source-dir> -S
rg -n "ConfigClassPattern|ENV_PREFIX_" <config-file> -S
rg -n "integration" <tests-dir> -S
```

5) Check the contract fit:
   - **Manifest currency.** With `contract_manifest: <path>@<sha256>`, recompute `shasum -a 256` of the manifest and of every path it lists (`brief.path`, each `docs[].path`). Any mismatch is a Blocker naming the path: the plan was written against documents that changed. With `contract_manifest: none`, say that no manifest was checked.
   - **Journey coverage.** Every brief `journey_changes[]` entry must be named on a phase's "Journey steps" line, and its success condition must appear in that phase's success criteria (for a `removed` step, an observable check that the step no longer happens). An uncovered journey step is a Blocker.
   - **Architecture and ADR fit.** A phase that contradicts the architecture documents or an accepted ADR, without proposing a superseding ADR, is a Blocker. Cite the document as `path#section`.

6) Check the delivery requirements (the `implementation-plan` skill's Delivery requirements). Run this check on every plan, whatever the entry: the standard-design entry skips the architecture skill, so this review is where it is caught. A Blocker blocks plan approval. Each of these is a Blocker:
   - **Reduced release.** The first release is always the complete, production-ready product, and only the operator defers an item. A plan is one release, as `plan-to-issues` publishes it: every phase ships in it. A Blocker is a requirement in scope, or a production requirement that applies to it, that no phase of the plan builds (put under "What We're NOT Doing", into a follow-up, or left out) without the operator's deferral; and so is a phase that builds an item the operator deferred from this release, since publication would make it gate the release. Choose the scope as `implementation-plan`'s Always product-ready does: in project inception (the `project-inception` run, or a profile at `lifecycle: inception`), the `brief` role's goals, journeys and `## Release scope` `### In` items; with a feature brief, its `acceptance[]` and `journey_changes[]`; otherwise, the issue or requirements the plan is given. A deferral is an item the product brief's `### Later` names, with the operator's reason. A product brief's `### Later` defers an item from the first release only: on a feature-brief or standalone run, an item in that run's scope is in scope even when the product brief's `### Later` names it. In a brief headed `## MVP scope`, written before that section was renamed, read the same way, each `### Later` item is a deferral the brief's approval already holds, with or without a stated reason: never require a reason, a rewrite of the brief or a new approval for it. Cite the scope source used (the brief's section, the feature brief's field, or the issue or requirements file) and the plan's line.
   - **Missing guide work.** No `## User guide` section; no repository or repo-relative path; neither a phase that creates the guide in the first usable increment nor the adoption of an existing guide; or an increment with no end-to-end usability acceptance check (affected journeys, representative user roles and starting conditions, observable outcomes, and the setup and tasks a representative user completes with the guide without developer help).
   - **Missing production evidence.** A production requirement that applies to a phase's increment (a row of the `architecture` role's `## Production requirements` section, a `brief` role Constraint or Success measure, a `SEC-<n>`) that is not in that phase's success criteria with its verification method, owner and timing. One phase's criterion is enough for the release: a later phase, such as a release-readiness phase, repeats it only when it changes what the requirement covers, or when the requirement's own verification is timed there.
   - **No threshold or verification method.** An applicable production requirement with no threshold or no verification method, in the plan or in the contract documents it comes from (`Open: …` counts as none). `Not applicable: <reason>` is not a gap.
   - **Technology outside the set.** Any step that uses a technology outside the architecture's `## Technology set`, or a member for components it does not own there; without that section, the set is what the `architecture` document explicitly adopts, as `feature-intake` reads it; without an `architecture` document, the set is empty, so any technology a step uses is outside it. Cite `<architecture path>#technology-set`. Ordinary libraries within an approved language are not members; leave them to normal review and the security baseline. Recommend sending the change back through the architecture path (`solution-architecture` and an ADR); a rationale written in the plan is not approval.

7) Check the previous review, when there is one. For each Blocker it lists, say in §2 whether this revision resolves it, with the plan's line. One that still meets step 8's bar is a Blocker again. Then review the whole plan as above: a new finding that meets the bar is a Blocker, whichever review finds it. So list every Blocker you find now: one left for a later review costs a whole round. When a finding would undo what the previous review asked for, name one change that satisfies both.

8) Decide each finding's severity. A **Blocker** is one of these, and nothing else is:
   - a finding that step 5, step 6 or the P-number rule in §3 calls a Blocker;
   - a step on the plan's normal path that can't be completed as written, or that leaves an in-scope requirement, acceptance criterion or production requirement unmet even when it is completed. The normal path is what happens when every step and check succeeds;
   - a step that breaks a `SEC-<n>`, exposes a secret or personal data, or loses a user's data or work.

   Each Blocker cites the requirement or contract section it breaks (`path#section`), the plan's line, and what goes wrong when the plan is followed. Without all three, it is `Major` at most. These are `Major` at most too, whatever document they cite, unless they are in the first or third group above:
   - what happens after a step or check fails: a revert, a rollback, a retry or a second attempt. It is a Blocker only when a production requirement sets a threshold or a drill for that recovery and no phase verifies it. A document that only names the recovery (`git revert`), or says none is needed, sets neither;
   - a rare combination of events, such as someone else changing the same branch in the middle of a step;
   - how sample code in the plan behaves on an input that no contract document, acceptance criterion or test in the plan names. The phase's tests and code review settle it;
   - a case the contract documents leave open, or on which they disagree. Any choice that contradicts neither a stated threshold nor a named example is acceptable: say which document should be clarified;
   - a recovery, check or piece of evidence more detailed than the contract documents ask for;
   - a detail that whoever implements the phase can settle without changing its scope or a contract document.

   A plan says what each phase delivers and how that is verified. It is not a runbook for every failure. Don't lower a finding that meets the bar to let a plan pass, and don't raise one that doesn't.

9) Produce the review in the required format (next section).

## Required output format

Start the review with this frontmatter: `plan_sha256`, the `shasum -a 256` of the plan file you reviewed, and `verdict`, `blocked` when the review has any Blocker and `pass` otherwise. The factory approves a plan only at the revision its review names, and only with `verdict: pass`.

```md
---
plan_sha256: <sha256 of the plan file>
verdict: pass | blocked
---
```

Then produce a review with these sections:

### 1) Understanding

- Issue summary
- Acceptance criteria (bulleted)

### 2) Plan ↔ Requirements coverage

- What is covered well
- What is missing / ambiguous

### 3) Codebase alignment

- Key files/modules you inspected (with paths)
- Assumptions in the plan that match the codebase
- Assumptions that don’t match (explain and suggest correction)
- Contract fit: manifest currency (or "no manifest"), each journey step and the phase that covers it, architecture and ADR fit, missing roles
- Delivery requirements: the release scope (the scope its entry point gives; each in-scope requirement and the phase that builds it, or the operator's deferral that keeps it out; no phase that builds an item deferred from this release); the user guide's repository, path and creating phase (or adoption); per increment, its production criteria and usability acceptance check; technology set fit. Each production criterion starts with its own `**P<n> (<name>).**`, unique across the plan, a phase none applies to says `None apply — <reason>`, and a requirement that doesn't apply to a phase with criteria is its own `Not applicable — <requirement>: <reason>` line: an unnumbered or repeated number is a Blocker, as publication can't cite it

### 4) Review comments (actionable)

Provide comments as a list. Each comment must include:

- Severity: `Blocker | Major | Minor | Question | Nit`, by step 8
- Location: plan section/step + (when relevant) repo file/function/class
- Problem: what’s wrong / missing
- Recommendation: concrete change to the plan
- Rationale: why it matters (bug risk / security / perf / maintainability)

**Testing gaps rule:**

- List every specific missing/incorrect test as an actionable comment in **§4**.
- A test command that names tests must select them. Some runners pass when the filter matches nothing: for Go, `go test <pkg> -run <regex>` prints `[no tests to run]` and exits 0 when a named test lives in another package. Check each such command (for Go, `go test -list '<regex>' <pkg>` must list every named test); one that misses any test it names is an incorrect test in **§4**.
- In **§6**, provide a consolidated checklist that references those items **without repeating full explanations**.

### 5) Junior-dev readiness check

- Missing prerequisites, commands, step ordering, “how to verify”
- Where the plan needs more explicit detail

### 6) Test & rollout strategy

- Consolidated test checklist (Unit / Integration / E2E / Negative & security / Performance & regression), referencing §4 test comments
- Migration/rollback plan if applicable
- Feature flags / safe rollout suggestions if applicable

## Review focus checklist (use as prompts, not new requirements)

- Coverage: every acceptance criterion mapped to plan steps, and every brief journey step mapped to a phase.
- Delivery: the release scope, the user guide, each increment's production evidence and usability check, and the technology set (step 6).
- Codebase alignment: paths, module structure, naming, existing helpers and patterns.
- Edge cases & compatibility: pagination, timeouts, empty results, truncation limits, backward compatibility.
- Security: input validation, SSRF/DNS rebinding boundaries, secrets handling, logging redaction, auth assumptions.
- Performance/scale: API call counts, caching, pagination strategy, long-running tasks/progress updates.
- Ops/observability: error handling, logs, metrics/telemetry/analytics implications, rollout/rollback.
- Versioning: only comment if explicitly required by the issue description; otherwise assume omission is intentional.