# Building ProdCaptain with the factory skills

This guide builds ProdCaptain by running the Old Factory skills by hand, one after the other, in Claude Code or Codex. It uses no factory workflows (`factory run`).

ProdCaptain is built: Stages 1 to 6 are done, and v1.0.1 is published. What is left of Stage 7 is what is still open of the switchover ([#84](https://github.com/lbardelli/prodcaptain/issues/84)), its one closeout ([#87](https://github.com/lbardelli/prodcaptain/issues/87)) and release readiness ([#88](https://github.com/lbardelli/prodcaptain/issues/88)). Until #84 is closed, ProdCaptain is built as this guide describes; after it, ProdCaptain builds itself. The [changelog](../../CHANGELOG.md) says what each release changed. The project started on 2026-12-14 from the [project overview](../PROJECT_OVERVIEW.md), with no product code, and section 2 records how it was designed. Each new issue now goes through section 3.

**Every step works the same way:**

1. Open Claude Code in your local checkout of `lbardelli/prodcaptain`.
2. Run the skill.
3. Answer its questions.
4. Read what it wrote before moving on.

Commit, push and merge are always yours: no skill does them, except `develop-gh` and `implement-cr`, which push their own branch.

The skills themselves are in [`skills/`](../../skills), one folder each.

## 1. Before you start

The skills are ProdCaptain's own. `prodcaptain skills link` puts the ones the installed release carries under `~/.prodcaptain/skills/current/`, and links them into `~/.claude/skills/` and `~/.codex/skills/`. To get newer skills, run `prodcaptain update`, then `prodcaptain skills link`. Until the switchover's step 3 ([Handing off the release](releasing.md#handing-off-the-release)), the links pointed at Old Factory's checkout.

These must be signed in:

- `gh`, with the `project` scope (`gh auth status`);
- Claude Code (`claude auth status`);
- Codex (`codex login status`).

The skills take what they need from the OldFactory-format profile `~/.factory/projects/prodcaptain.json`, created before the first build issue ([#2](https://github.com/lbardelli/prodcaptain/issues/2); D9 in the [Release 1 plan](../plans/2026-12-14-prodcaptain-release-1.md); [architecture, Checks](../architecture.md#checks)). They find it because its `worktree` is this checkout, so they no longer ask for each value. It gives them:

- the repository, `lbardelli/prodcaptain`, and the base branch, `main`;
- the documents in the table below;
- the six required checks: `deps`, `go-vet`, `go-test`, `govulncheck`, `leak-check` and `vscode-test`. The secret scan runs as well. The checks need the toolchain in [Contributing, Developer setup](../../CONTRIBUTING.md#developer-setup).

Before the profile existed, each skill asked for these values, and the design steps of section 2 were answered by hand with the paths below. If the profile is missing, the skills ask again; give the same answers.

| Document | Path |
| --- | --- |
| Brief | `docs/brief.md` |
| Journeys | `docs/journeys.md` |
| Architecture | `docs/architecture.md` |
| ADRs | `docs/adr/` |
| Plans | `docs/plans/` |
| Research | `docs/research/` |

## 2. How the project was designed

These steps ran from 2026-12-14, before the first issue. Steps 6 to 8 ran in the order D1 gives, and steps 4 and 5 ran again for the `install-cli` design, D10 ([Release 1 plan, Decisions](../plans/2026-12-14-prodcaptain-release-1.md#decisions)). They are the record of how the project started, not a next step: their outputs are committed, and the issues they produced are being delivered through section 3. To change the design now, see section 4.

| # | Skill | What it produced |
| --- | --- | --- |
| 1 | `/project-intake docs/PROJECT_OVERVIEW.md` | The product brief, [brief.md](../brief.md). The overview was passed as notes, so the interview started from it. |
| 2 | `/research-codebase` | Research on what ProdCaptain reuses from `~/projects/oldfactory` and `~/projects/agent-runner`, [research/2026-12-14-prodcaptain-reuse.md](../research/2026-12-14-prodcaptain-reuse.md). |
| 3 | `/project-shape` | The repository layout, labels and milestones, [project-shape.md](../project-shape.md). |
| 4 | `/solution-architecture` | The solution architecture and its decisions, [2026-12-14-prodcaptain-solution-architecture.md](../2026-12-14-prodcaptain-solution-architecture.md). |
| 5 | `/security-baseline <architecture output> <project-shape output>` | The security report, with its `SEC-<n>` requirements, [2026-12-14-security.md](../2026-12-14-security.md). |
| 6 | `/contract-doc-update <research> <architecture> <project-shape output> <security report>` | The contract documents: [journeys](../journeys.md), [architecture](../architecture.md) and [ADRs](../adr/). The operator read them to approve them. |
| 7 | `/implementation-plan` | The implementation plan, [plans/2026-12-14-prodcaptain-release-1.md](../plans/2026-12-14-prodcaptain-release-1.md). |
| 8 | `/implementation-plan-review <plan>`, in a **new** session | A review with `verdict: pass` or `blocked`. The plan was fixed with `/implementation-plan` and reviewed again until `verdict: pass`, and only then approved. |
| 9 | (the operator) | The labels and milestones from step 3, on GitHub. The documents and the plan were merged to `main`. |
| 10 | `/plan-to-issues <plan>` | The GitHub issues, with dependencies, labels, milestones and Project placement. |

## 3. Deliver each issue

Repeat for each issue, in the order the plan gives. Use a fresh session for each skill, so the reviewer, the challenger and the implementer stay independent.

| # | Skill | Where | What it does |
| --- | --- | --- | --- |
| 1 | `/develop-gh <issue>` | Claude Code | Creates the branch, implements the issue, runs the tests, and opens the PR. |
| 2 | `/code-review <PR>` | **Codex** (the factory's default reviewer) | Lists findings on the PR's diff. |
| 3 | `/challenge-cr <PR>` | New Claude Code session | Accepts or rejects each finding. Rejected findings are never implemented. |
| 4 | `/implement-cr <accepted findings>` | New Claude Code session | Fixes only the accepted findings on the same branch, then tests and pushes. Skip this step when nothing was accepted. |
| 5 | (you) | GitHub | Read the PR and merge it, only when every required check and the secret scan pass on its head. |

If an accepted finding is still open after two rounds of steps 2–4, stop and decide it yourself instead of looping.

## 4. Keep going

| When | Skill |
| --- | --- |
| After a few merges | `/project-status-doc-triage`, which opens issues for stale documents. |
| A new feature or change | `/feature-intake <goal or issue>`, which drafts a brief and recommends a path. Then follow that path: `/contract-doc-update`, `/implementation-plan`, `/implementation-plan-review` and `/plan-to-issues`, as in section 2. A small, clear change goes straight to section 3. |
| Slow or growing tests | `/audit-tests` |
