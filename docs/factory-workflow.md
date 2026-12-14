# Building ProdCaptain with the factory skills

This guide builds ProdCaptain by running the Old Factory skills by hand, one after the other, in Claude Code or Codex. It uses no factory workflows (`factory run`).

ProdCaptain has a committed starting point, the [project overview](PROJECT_OVERVIEW.md), and no product code yet, so it starts as a **new project**.

**Every step works the same way:**

1. Open Claude Code in `~/projects/ProdCaptain`.
2. Run the skill.
3. Answer its questions.
4. Read what it wrote before moving on.

Commit, push and merge are always yours: no skill does them, except `develop-gh` and `implement-cr`, which push their own branch.

For the skills themselves, see the [skill catalog](../../oldfactory/skills/README.md).

## 1. Before you start

Nothing needs installing: the skills are already linked into `~/.claude/skills/` and `~/.codex/skills/`, pointing at `~/projects/oldfactory/skills/`. To get newer skills, run `git pull` in that folder.

You only need these signed in:

- `gh`, with the `project` scope (`gh auth status`);
- Claude Code (`claude auth status`);
- Codex (`codex login status`).

There is no project profile. Each skill asks for what it needs, such as the repository (`lbardelli/ProdCaptain`), the base branch (`main`) and where each document lives. Give the same answers every time:

| Document | Path |
| --- | --- |
| Brief | `docs/brief.md` |
| Journeys | `docs/journeys.md` |
| Architecture | `docs/architecture.md` |
| ADRs | `docs/adr/` |
| Plans | `docs/plans/` |
| Research | `docs/research/` |

## 2. Design the project

Run these in order. Commit the output of each step when you are happy with it.

| # | Skill | What you get |
| --- | --- | --- |
| 1 | `/project-intake docs/PROJECT_OVERVIEW.md` | The product brief (`docs/brief.md`). The overview is passed as notes, so the interview starts from it. |
| 2 | `/research-codebase` | Research on what ProdCaptain reuses. Ask it about `~/projects/oldfactory` and `~/projects/agent-runner`. |
| 3 | `/project-shape` | The repository layout, labels and milestones. |
| 4 | `/solution-architecture` | The architecture and its decisions (ADRs). |
| 5 | `/security-baseline <architecture output> <project-shape output>` | The security report, with its `SEC-<n>` requirements. |
| 6 | `/contract-doc-update <research> <architecture> <project-shape output> <security report>` | The contract documents: journeys, architecture and ADRs. **Read them: this is your approval.** |
| 7 | `/implementation-plan` | The implementation plan in `docs/plans/`. |
| 8 | `/implementation-plan-review <plan>`, in a **new** session (better, in Codex) | A review with `verdict: pass` or `blocked`. On `blocked`, fix the plan with `/implementation-plan` and review again. **Approve the plan only at `verdict: pass`.** |
| 9 | (you) | Create the labels and milestones from step 3 on GitHub. Merge the documents and the plan to `main`. |
| 10 | `/plan-to-issues <plan>` | The GitHub issues, with dependencies, labels, milestones and Project placement. It shows the issue list first; say "create the issues" to publish. |

## 3. Deliver each issue

Repeat for each issue, in the order the plan gives. Use a fresh session for each skill, so the reviewer, the challenger and the implementer stay independent.

| # | Skill | Where | What it does |
| --- | --- | --- | --- |
| 1 | `/develop-gh <issue>` | Claude Code | Creates the branch, implements the issue, runs the tests, and opens the PR. |
| 2 | `/code-review <PR>` | **Codex** (the factory's default reviewer) | Lists findings on the PR's diff. |
| 3 | `/challenge-cr <PR>` | New Claude Code session | Accepts or rejects each finding. Rejected findings are never implemented. |
| 4 | `/implement-cr <accepted findings>` | New Claude Code session | Fixes only the accepted findings on the same branch, then tests and pushes. Skip this step when nothing was accepted. |
| 5 | (you) | GitHub | Read the PR and merge it. |

If an accepted finding is still open after two rounds of steps 2–4, stop and decide it yourself instead of looping.

## 4. Keep going

| When | Skill |
| --- | --- |
| After a few merges | `/project-status-doc-triage`, which opens issues for stale documents. |
| A new feature or change | `/feature-intake <goal or issue>`, which drafts a brief and recommends a path. Then follow that path: `/contract-doc-update`, `/implementation-plan`, `/implementation-plan-review` and `/plan-to-issues`, as in section 2. A small, clear change goes straight to section 3. |
| Slow or growing tests | `/audit-tests` |
