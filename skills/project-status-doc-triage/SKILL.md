---
name: project-status-doc-triage
description: Check project status by crossing GitHub pull requests, issues, current code, tests, and docs across the project's repositories; keep user journey and architecture claims reliable; then identify stale or missing documentation and create GitHub documentation issues in the correct repository. Use when a product-status-to-docs pass is needed, especially after PRs merge, issues close, phase gates or dates change, business rules change, or user-facing behavior changes.
version: 1.0.0
capabilities: [read-repo, github-read, github-write]
requires:
  - { path: references/issue-body-template.md, optional: false }
---

# Project Status Doc Triage

Turn current project status into actionable documentation issues.

## Goal

Cross the current code with GitHub issues, pull requests, tests, and existing docs, across the project's repositories. Decide which docs are stale, missing, or misleading, and file only the documentation issues that are supported by evidence, in the repo where the fix belongs.

Keep the canonical documents (`context.canonical_docs[]`, and the journey roles in `context.docs[]`) reliable above all other docs: they are the product contract. When another doc conflicts with them or with shipped code, verify against the actual code and file the docs update that protects the canonical documents.

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill also uses these profile fields: `github.repo`, `github.repos[]` (other targets, as `{repo, purpose}`), `context.docs[]`, `context.canonical_docs[]`, `context.rules[]`, `context.skill_notes.project-status-doc-triage` and `github.docs_label`.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it overrides steps 8 and 9 and the final response. ProdCaptain's `doc-triage` workflow runs this step only when the operator starts it, from Home or with `prodcaptain run doc-triage`; nothing schedules it. Never start a run yourself.

- Take the code and docs from the worktree, and the issues from the contract block and its input manifest: ProdCaptain read each repository's labels, milestones and issues into the input files. You have no network.
- Output only drafts JSON per `schemas/backlog.json`: `source{kind: "docs", path, sha256}` as the request gives it, and `items[]` with `item_id`, `kind` (`"docs"`, or `"issue"` for code that contradicts an approved journey), `repo`, `title`, `body`, `labels[]`, `milestone`, `depends_on[]`, `source_refs[]`, `acceptance[]`, `evidence[]` and `contract_refs[]` (empty unless the contract block supplies them).
- `evidence[]` is required and non-empty for every item. Draft at most the number of items the request gives (`doc_triage_max_items`, 20 by default).
- Make no `gh` writes. ProdCaptain's `publish.validate` checks the drafts, and `publish.issues` publishes them with no preview, adding each item's `factory-doc:` marker and, to a `docs` item, `github.docs_label`. An issue found by its marker is reused, never created again. Drafts that `publish.validate` refuses are drafted again only when the operator runs `prodcaptain resume <run> --from drafter`, which gives you its problems.

## Repo Topology (read before anything else)

- The repositories in scope are `github.repo` and every `github.repos[]` entry; each entry's `purpose` says what it holds. Without a profile, ask.
- Issues, pull requests and labels are per repo. Pass `--repo <owner/repo>` on every `gh` command; never assume the current remote is the right target.
- The docs label is `github.docs_label`. Without it, ask. Confirm that it exists with `gh label list --repo <owner/repo> --limit 500`; `gh issue create` fails on an unknown label.
- Apply any project-specific guidance in `context.skill_notes.project-status-doc-triage`.

## Core Rules

- Start from the actual code and shipped behavior, not from roadmap intent.
- Use GitHub PRs and issues as signals, not as truth. Re-check the current code before concluding that docs are stale.
- Treat the canonical documents and the agent instruction files (`CLAUDE.md`, `AGENTS.md`) as the highest-priority reliability targets: they are what a new contributor or agent reads first.
- Keep those documents mutually consistent where they describe the same phase, dates, business rules and constraints. When two of them disagree, even without new code, that is itself a confirmed gap.
- When a PR merges or an issue closes, verify whether the canonical documents need updates even if the PR did not touch docs.
- Prefer fewer, stronger documentation issues over many weak or overlapping ones.
- Use the structure in `references/issue-body-template.md` for every docs issue.
- Deduplicate aggressively against existing open and closed issues, in the target repo, before filing anything new.
- Do not file documentation issues for speculative future work that is not implemented or not clearly committed yet.

## Read First

Start with the smallest useful surface:

1. each repo's `README.md`, and `CLAUDE.md` or `AGENTS.md` if present, plus `context.rules[]`
2. `context.canonical_docs[]`
3. the `context.docs[]` entries by role: `user_journey`, `customer_journey` first, then `architecture`, `system_design`, `adr_dir`, `roadmap`, `brief`
4. any other docs directly implicated by the current feature area (setup guides, plans, dependency trackers)
5. the relevant code for the claimed behavior
6. relevant open PRs, recently merged PRs, open issues, and recently closed issues in every repo in scope

Report a missing role; don't invent its content. Read more only when needed to confirm whether a docs update is truly required. In factory mode the documents arrive in the contract block.

## Contract Documents

Compare shipped behaviour with the `context.docs[]` roles:
- **Code contradicts an approved journey:** that is a product bug, not a docs gap. Draft it as a bug (`kind: issue`, not `docs`) that cites the journey `path#section` and the code `path:line`. Never "fix" the journey to match the code.
- **Deferred contract changes:** a merged issue's "Deferred contract changes" section is expected drift. It becomes a `docs` item that cites that issue and lists the deferred changes.
- Other drift between a contract document and the code is a docs gap, handled as below.

## Evidence Sources

Use a mix of:

- current code paths
- tests that encode current behavior
- current docs text
- open PRs
- recently merged PRs that changed behavior
- open and recently closed issues that expose real contributor confusion, regressions, or missing documentation

Prefer exact file paths, issue numbers, PR numbers, and which repo each belongs to.

## Workflow

### 1. Build a Status Snapshot

Collect:

- current branch and recent local changes, if relevant
- open PRs in each repo
- recently merged PRs that affect user-visible behavior, phase status, or business rules
- open issues related to runtime behavior, setup, access rules, analytics, data, or docs
- recently closed issues that may already cover the documentation gap
- current phase dates and gate criteria as stated in the docs

Record only the items that appear relevant to current product status.

### 2. Cross GitHub Against the Code

For each important PR or issue:

- inspect the touched code or the current code path
- verify whether the behavior is already implemented, partially implemented, broken, or only planned
- identify which docs should reflect that reality

Typical doc-impact areas:

- phase dates and gate criteria
- pricing, access and other business rules
- user-facing flows and their states, as described in the journey docs
- analytics events and consent rules
- external service setup guides vs service configuration and example environment files
- schema claims vs migrations
- repo topology and tooling claims vs what actually exists
- dependency trackers that should have entries cleared or added

### 3. Classify the Documentation Gap

Use one primary class:

- stale docs (dates, phase status, business rules)
- missing setup docs
- missing operator/contributor guide
- docs overpromise unsupported behavior
- docs omit important limitation or fallback behavior
- docs mismatch current defaults or schema
- journey unreliable or stale
- cross-document or cross-repo inconsistency

Only continue to filing when the gap matters to a real contributor, agent, or reviewer.

### 4. Confirm the Gap in the Docs

Before filing:

- open the exact docs file (state which repo it's in)
- quote or summarize the specific stale or missing area
- confirm the current code or current GitHub state disagrees with it

If the docs are already accurate, do not file.

### 5. Merge by Root Cause

Do not create one issue per sentence.

Examples:

- one issue for phase-timeline drift across a README and the agent instruction files
- one issue for a journey mismatch across several states of one flow
- one issue for stale entries in a dependency tracker
- one issue for setup-docs drift across several guides of one service

Prefer one issue per actionable documentation outcome. If a gap genuinely spans repos and each needs its own edit, file one issue per repo and cross-link them.

### 6. Deduplicate Against GitHub

Each docs issue body carries a marker: `<!-- factory-doc: <sha7> -->`, the first seven characters of the sha256 of the normalized title (lowercase, single spaces) and the sorted target paths, one per line.

Before filing, fetch existing issues in the target repo through the list endpoint, which is consistent, unlike search:

```bash
gh issue list --repo <owner/repo> --state all --limit 1000 --json number,title,body,url
```

If it returns as many issues as the limit, raise the limit and fetch again. Match by marker first, then by reading titles and bodies, open and closed, for the same docs gap.

If an issue already covers the work, do not file a duplicate. Record that decision in your notes.

### 7. Draft the Docs Issue

Use `references/issue-body-template.md`: a bug-report structure framed as a documentation defect (`Summary`, `Expected`, `Actual`, `Steps To Reproduce`, `Context`).

The issue should make clear:

- which documentation is stale or missing, and in which repo
- whether a journey is affected
- what current code or GitHub evidence contradicts it
- why this matters to a contributor or agent working from these docs
- exactly which docs likely need updates

### 8. Create the GitHub Issue

Use `gh issue create --repo <owner/repo> --body-file <temp-body.md>` with:

- the repo that holds the docs to be edited
- a narrow title beginning with `docs:`
- the `github.docs_label` label

Do not add a `bug` label unless the docs defect is clearly treated as a bug in that repo's existing practice.

### 9. Return a Compact Summary

At the end, return:

- what scope you reviewed, and which repo(s)
- which docs gaps were confirmed
- how many documentation issues were created, and in which repo each landed
- links to the created issues
- the highest-priority docs gap that was confirmed but not filed, if any

## Documentation Issue Quality Bar

Only file a documentation issue when all are true:

- the docs gap is confirmed by current evidence
- the issue is actionable
- the issue matters to real project use or contributor/agent understanding
- the issue is not already covered
- you know which repo it belongs in

## Practical Guidance

- Prefer exact dates, PR numbers, issue numbers and file paths, and always state the repo.
- Prefer exact journey claims from the journey docs.
- If a journey doc says a flow is smooth, first-class, or already shipped, verify that the actual screen, route or component supports that claim.
- If two agent instruction files disagree, do not average them: resolve against the actual code and recent merged PRs, then flag both.
- If a PR changed behavior but docs were not updated, say so explicitly.
- If current docs overstate product readiness, or claim there is no code while code has shipped, call that out clearly.
- If the main problem is that a feature is broken rather than undocumented, file a product bug instead of a docs issue only when the user explicitly asks for that broader triage. The exception is code that contradicts an approved journey: that is always drafted as a bug (see Contract Documents).

## Final Response

Return:

- reviewed scope, per repo
- created documentation issues with URLs
- non-filed but confirmed documentation gaps
