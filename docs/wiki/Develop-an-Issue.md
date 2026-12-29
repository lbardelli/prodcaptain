<img src="images/deliver.png" alt="Deliver. From an issue to a pull request that is ready for you to merge." width="880">

# Develop an Issue

[Home](Home.md) › Deliver

**Develop an issue** takes one GitHub issue to a reviewed pull request. You are needed again when it is time to merge.

## Before you start

- [ ] The issue has acceptance criteria you would accept as proof
- [ ] The contracts it cites are approved
- [ ] The profile has at least one required check
- [ ] The checkout has no uncommitted changes

**Is the issue ready?** The agent won't ask you questions. Whatever the issue and the documents leave open, it will decide and record. Five minutes on the issue saves a delivery.

## Start it

In VS Code: **Start a run**, **Develop an issue**, choose from **List open issues**.

```sh
prodcaptain run develop-issue issue=42
```

## What happens

```mermaid
flowchart TD
  start["Reserve the checkout,<br/>check setup and contracts"]
  blocked["Blocked<br/>with a next action"]
  branch["Create or reuse the<br/>issue's branch"]
  impl["Implementer writes<br/>code and tests"]
  checks{"Required checks and<br/>secret scan pass?"}
  repair{"Repairs left?"}
  fix["Implementer repairs"]
  failed["Run fails.<br/>Nothing is committed"]
  verify["Check changed paths, handoff,<br/>and contracts again"]
  pr["Commit, push,<br/>open the pull request"]
  review["Review cycle"]
  ready{"Ready?"}
  notready["Run fails:<br/>not ready, with reasons"]
  comment["Readiness comment"]
  merge["You read and merge"]

  start -->|"something is missing"| blocked
  start --> branch --> impl --> checks
  checks -->|"no"| repair
  repair -->|"yes"| fix --> checks
  repair -->|"no"| failed
  checks -->|"yes"| verify --> pr --> review --> ready
  ready -->|"yes"| comment --> merge
  ready -->|"no"| notready

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class merge you
  class start,branch,impl,fix,verify,pr,review,comment work
  class blocked,failed,notready stop
  class checks,repair,ready calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. **Red:** stopped, blocked or ended. Pale: everything else.

- The branch is `feat/issue-<n>-<title>`, created from the base branch on GitHub. A branch an earlier run left with no commit of its own is moved to the base branch's latest commit. One with a commit of its own is never moved or deleted.
- The commit is `feat: implement #<n> - <title>`. Fixes from the review are separate commits.
- The pull request's body is the agent's handoff, with evidence and assumptions.
- The review cycle is described in [Independent Review](Independent-Review.md).

**The pull request opens before the review.** Until the readiness comment appears, it isn't finished. Don't merge it because it looks complete.

## After it completes

The bar says the pull request is ready. Go to [Merge a Pull Request](Merge-a-Pull-Request.md).

### Criteria the run couldn't confirm

Some acceptance criteria need a person, such as one to try on a real device. The pull request lists them under **Criteria not confirmed** and says `Part of #<n>`, so merging it leaves the issue open. The run stays under **Waiting for you** until each one has an outcome.

Try each one, then choose **Record outcomes** and press **Confirmed** or **Not met**, or run:

```sh
prodcaptain criteria <run> <n> confirmed
prodcaptain criteria <run> <n> not-met --note="what you saw"
```

ProdCaptain posts each outcome on the issue. Once every criterion is confirmed, it closes the issue. If one isn't met, the issue stays open for a new delivery. **Merge the pull request before you confirm the last one:** recording an outcome doesn't check that it was merged.

## If something stops

| What you see | What to do |
| --- | --- |
| **Review and approve *n* documents** | [Unblock a Run Waiting for Approval](Unblock-a-Run-Waiting-for-Approval.md) |
| **Add a check** | [Project Checks](Project-Checks.md) |
| Another run holds the worktree | Wait for it, or abandon it |
| Uncommitted changes | Commit or stash them, then resume |
| `out-of-set technology: …` | The issue needs a technology you haven't approved. See [Technology Set and Security Baseline](Technology-Set-and-Security-Baseline.md) |
| `check_repair_exhausted` | [Checks and Repairs](Checks-and-Repairs.md) |
| `not ready: …` | Read each reason. [Evidence and Readiness](Evidence-and-Readiness.md) lists the conditions |

## Deliver the same issue again

Close the pull request without merging, keep the issue open, and start again. A new pull request opens. The old branch is reused if it still exists and holds commits. To start clean, delete it on GitHub and in your checkout first.

## Next

[Merge a Pull Request](Merge-a-Pull-Request.md), or [Deliver a Milestone](Deliver-a-Milestone.md) for several issues.
