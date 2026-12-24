---
name: feature-intake
description: Draft a feature brief from a goal or a GitHub issue, read against the project's contract documents, and recommend a delivery path (architecture, standard design, direct, research first or stop) with a rationale. Use before planning a new feature, to decide how much design it needs. It never edits contract documents and never chooses the path.
version: 1.0.0
capabilities: [read-repo, github-read, interactive]
requires: []
---

# Feature Intake

Turn a goal or an issue into a feature brief that names the journeys and architecture it touches, and recommend the lightest path that is safe. The operator chooses the path.

## Usage

`/feature-intake <goal text | issue-number | issue-url>`

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill uses:
- `github.repo`, only when the input is an issue
- `context.docs[]`, `context.canonical_docs[]` and `context.rules[]`, the documents it reads
- `context.plans_dir` (default `docs/plans/`), where the brief is written

Without a profile, ask the user which documents hold each role this skill reads (`brief`, `user_journey`, `customer_journey`, `system_design`, `architecture`, `adr_dir`, `roadmap`). Record a role nobody names as missing.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it overrides the rest of this skill:

- Take the request (the goal, or the issue with its comments), the documents, any research documents and the brief drafted before from the contract block and its input manifest. Read no issue through `gh`: the request holds it.
- Output only one JSON object that conforms to `schemas/feature-brief.json` and follows the consistency rules of step 4. No prose, no code fences.
- `source` and `slug`: ProdCaptain records the request's source and keeps the first draft's slug, whatever you give.
- Write no files, run no `git` or `gh` writes, and ask no questions. Put anything you would have asked in `open_questions[]`.
- Copy the contract block's missing roles into `missing_roles[]`.
- Recommend a path, by step 4. Never choose it. ProdCaptain follows your recommendation, unless the launch form preset a path:
  - `research_first` starts one research pass, whatever path the launch form preset, which writes a research document; you then draft the brief again with it, within the run's research budget. When the budget is spent, the run fails with your `open_questions[]`. Recommend it again only for questions the research left open that still block the classification.
  - `direct` publishes one issue from the brief: its `acceptance[]` becomes the issue's acceptance criteria, so make each one observable and testable on its own line. ProdCaptain adds the guide-review criterion.
  - `architecture` and `standard_design` keep the brief for the design path; `stop` publishes nothing.

## Rules

- Read only. Never edit a contract document, a rules file or any other tracked file. The only files this skill writes are the two brief files in native mode.
- Never assume a role the profile lacks. List it in `missing_roles[]` and say so in the rendering.
- Every `journey_changes[].path` must be the path of a contract document with the same role, and every non-null `architecture_areas[].path` the path of a contract document. The contract documents are the `context.docs[]` entries, or, when the profile names the project that holds its contracts in `context.contracts_project`, that project's, as the contract block lists them. Don't cite any other document there.
- Keep the brief about intent and impact, not design. Steps, success conditions and edge states are written later by `contract-doc-update`.

## Workflow

### 1. Read the input

- **Goal:** use the text as given. `source` is `{kind: "goal", ref: null}`.
- **Issue:** `gh issue view <n> --repo <repo> --json title,body,url`. `source` is `{kind: "issue", ref: "<owner>/<repo>#<n>"}`. Abort if the lookup fails.

If the goal is too vague to name a single outcome, ask one clarifying question before going on.

### 2. Read the contract documents

Read every `context.docs[]` entry in full (only its `section` when one is set), every `context.canonical_docs[]` file and every `context.rules[]` file. For `adr_dir`, list the ADRs and read the ones whose titles touch the goal. Also read any research documents passed in (from a Research first loop).

A configured document that does not exist is a missing role too. Report it; don't create it.

From what you read, note:
- **Production obligations:** the deployment and configuration, security (`SEC-<n>`), reliability, recovery and support requirements, with their thresholds, that apply to what the goal changes. They come from the `brief` role's Constraints and Success measures, the architecture and the system design.
- **Technology set:** the technologies the `architecture` role document explicitly adopts, and nothing else. With a `## Technology set` section, the set is what that section lists as adopted, each only for the components it owns there. Without that section, the set is the technologies the document explicitly adopts, excluding any it names only as an alternative or as a considered, rejected, planned or missing option. Without an `architecture` document, the set is empty. A technology the feature needs that the document doesn't clearly adopt (named but not adopted, adoption unclear, or adopted only for other components) is **outside the technology set**: it sets `new_boundary` (step 3) and routes to `architecture` (step 4). Whether a technology is in the set is never an open question; when in doubt, it is outside.

### 3. Draft the brief

Fill every field of `schemas/feature-brief.json`:

| Field | How |
| --- | --- |
| `slug` | Short kebab-case name of the feature, `^[a-z0-9][a-z0-9-]{0,62}$`. It names the brief, contracts and plan files. |
| `goal` | One or two sentences: the outcome, for whom. |
| `source` | From step 1. |
| `personas[]` | The users affected, in the journey documents' own words. |
| `journey_changes[]` | One entry per journey step added, changed or removed: `{role, path, section, step, change, description}`. `step` names the step as the journey document does, or proposes a name for a new one. |
| `architecture_areas[]` | One entry per component, boundary or integration touched: `{path, section, description, new_boundary}`. `new_boundary` is true for a new service, data store, external integration or trust boundary, and for any change that needs a language, framework, toolchain or other technology outside the technology set (step 2); name the technology in `description`. `path` is `null` when no architecture document covers the area. |
| `acceptance[]` | What done means, observable and testable, on every path. Include each applicable production obligation (step 2) the feature must keep or change, with its threshold, or an open question when the threshold is unknown. Required when the recommendation is `direct`. |
| `non_goals[]` | What this feature deliberately leaves out. |
| `open_questions[]` | Questions that remain. |
| `missing_roles[]` | Roles the profile lacks or whose files are missing. |
| `recommendation` | `{path, rationale}`, from step 4. |

### 4. Classify

Apply the first rule that holds:

1. Open questions block the classification → `research_first`. A technology outside the technology set (step 2) is never such a question: it routes to `architecture`.
2. Not worth doing now (no clear value, superseded, or contradicts the roadmap) → `stop`.
3. A journey change plus a new boundary, integration or technology outside the technology set → `architecture`.
4. A journey change inside the current architecture → `standard_design`.
5. No journey or architecture impact, and small → `direct`.

Also apply the consistency rules that `schemas/validate/feature-brief.jq` enforces:
- `direct` is never recommended when `journey_changes[]` is non-empty or any `new_boundary` is true.
- `standard_design` is never recommended when any `new_boundary` is true.
- `acceptance[]` is non-empty when the recommendation is `direct`.

A new boundary, or a technology outside the technology set, with no journey change is `architecture`. Something larger than small with no journey or architecture impact is `standard_design`.

The `rationale` names the rule applied and the journey changes or areas that drove it, in two or three sentences.

### 5. Write the brief (native mode)

Paths: `<plans_dir>/<slug>.brief.json` and `<plans_dir>/<slug>.brief.md`.

- If either file exists, show what it holds and ask before overwriting.
- Write the JSON, then validate it:

```bash
jq -e -f schemas/validate/feature-brief.jq "<plans_dir>/<slug>.brief.json"
```

With a profile, also check that the brief cites only profile docs under their roles:

```bash
jq -e --slurpfile profile "<profile>" -f schemas/validate/profile/feature-brief.jq "<plans_dir>/<slug>.brief.json"
```

Run these from a factory checkout, or pass the factory's `schemas/validate/` paths. Fix the brief until both pass.

- Write the rendering. It has a heading per field, in the order above. Journey changes are a table (`role`, `path#section`, `step`, `change`, `description`). Missing roles get their own section, or `None.`. The recommendation comes last, with its rationale.

### 6. Hand off

End with:

```md
- Brief: <plans_dir>/<slug>.brief.json (valid) and <plans_dir>/<slug>.brief.md
- Recommendation: <path> — <rationale in one line>
- Missing roles: none | <role>, <role>
- Next: choose the path (architecture, standard_design, direct, research_first or stop), then commit both brief files.
```

Don't start the chosen path yourself.
