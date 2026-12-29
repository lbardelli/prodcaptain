<img src="images/deliver.png" alt="Deliver. From an issue to a pull request that is ready for you to merge." width="880">

# Deliver a Milestone

[Home](Home.md) › Deliver

**Deliver milestone** works through a milestone's issues one at a time, without you. It is made to run overnight, so when an issue goes wrong it is set aside and the next one starts.

## Before you start

- [ ] You have delivered at least one issue alone in this project
- [ ] The issues are clear. Nobody will be there to notice a misunderstanding
- [ ] Dependencies are written as "Blocked by #n"
- [ ] Contracts are approved
- [ ] The Mac is on power, with the **lid open**. Closing it puts the Mac to sleep

## Start it

In VS Code: Home, **Deliver milestone**, pick the milestone.

```sh
prodcaptain run deliver-milestone milestone=6
prodcaptain run deliver-milestone milestone="v0.2"
```

## How it chooses and delivers

```mermaid
flowchart TD
  report["Read-only report on<br/>the open issues"]
  pick{"Eligible issue left?<br/>lowest number first"}
  child["Deliver it as<br/>Develop an issue"]
  result{"Result?"}
  wait["Wait for the reset,<br/>then resume it"]
  aside["Set aside with its reason.<br/>Changes kept as a patch"]
  three{"Third in a row, or a cause<br/>that affects every issue?"}
  auto{"auto_merge on?"}
  contract{"Changes a contract<br/>document, other than<br/>adding a description?"}
  approval["Waits for your<br/>Approve and merge"]
  merged["Merged at the<br/>reviewed commit"]
  open["Left ready to merge"]
  failed["Run fails with<br/>a next action"]
  done["Run completes<br/>with a report"]

  round["Round: you approve the<br/>contract changes, or accept<br/>the lists"]
  report --> round --> pick
  pick -->|"no"| done
  pick -->|"yes"| child --> result
  result -->|"usage limit"| wait --> child
  result -->|"failed, blocked<br/>or asks"| aside --> three
  three -->|"yes"| failed
  three -->|"no"| pick
  result -->|"ready"| auto
  auto -->|"no"| open --> pick
  auto -->|"yes"| contract
  contract -->|"yes"| approval --> pick
  contract -->|"no"| merged --> pick

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class round,approval,open you
  class report,child,wait,merged,done work
  class aside,failed stop
  class pick,result,three,auto,contract calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. **Red:** stopped, blocked or ended. Pale: everything else.

An issue is **eligible** when it is open and:

- it has no `release` label, and none in the profile's `exclude_labels`;
- every issue it is "Blocked by" is closed;
- it has no open pull request from an earlier run;
- its merged pull request left no [criteria not confirmed](Develop-an-Issue.md#criteria-the-run-couldnt-confirm) without an outcome;
- you didn't answer **Not yet** for an install or a proof it needs;
- its Project Status is in `ready_statuses`, if you set that.

The report at the start says which issues are ready, look unclear, will need a contract approval, or seem to depend on another. **If the report fails, the run stops before the first issue.** Fix what it says, then run the report again with `prodcaptain resume <run> --from report`.

## The round: approve the contract changes first

The run asks you about **every issue it may deliver**, the ready ones included, **before the first issue starts**. This is the one moment it needs you, so stay until it is done.

- A `designer` agent drafts the changes and asks one question per user journey: "This is the new journey. Do you approve it?" It shows the journey as it will be, what changes in it, the issues that need it, and the exact text of each change to the brief, the architecture and the ADRs. Answer **Approve**, or ask for a change. A technology that isn't in the architecture's Technology set yet is one of these changes.
- It lists the issues that need no contract change. When none needs one, you only accept the lists: there is no gate and no pull request.
- It lists what an issue needs done by hand first, such as a tool to install or a proof on a real device. Answer **Done** or **Not yet**. An issue with a *Not yet* waits for a later run.
- In VS Code the questions show on the Run screen. At the command line, `prodcaptain resume <run> --attach` asks them in a terminal.
- When a document changed, the contracts gate then opens on every changed one: **Approve**, or `prodcaptain approve`.
- The run merges one pull request with all the approved changes, whatever `auto_merge` says, and only then starts the first issue. There is no way to skip the round. Stopping and resuming never asks again for what you approved.
- Text only the work can write, such as an ADR's results, is approved as a part marked to be filled in later. With `auto_merge=true`, the pull request that fills in only that part is merged without asking you again.

Only when the milestone has no issue the run may deliver is there no round. The run then ends and says why.

## Merging: your choice

| | `auto_merge=false`, the default | `auto_merge=true` |
| --- | --- | --- |
| Who merges | You | ProdCaptain, when each is ready |
| Issues that depend on another | Wait until you merge | Continue the same night |
| Conflicts | Likely: several branches from one base | Fewer: each starts from the last merge |
| Who reads the assumptions first | You | **Nobody** |

> [!WARNING]
> With `auto_merge=true`, code reaches your base branch that no person has read. Use it only when your checks are strong, a mistake is easy to revert, and merging doesn't deploy to users.

**A pull request that changes a contract document waits for you,** with two exceptions when `auto_merge=true`:

- it only fills in a part the round marked to be filled in later;
- it only **adds** lines to the architecture that describe its issue. It may not change or remove a line, add a main heading, name a `SEC-` requirement, or touch the Security, Technology set or Production requirements sections.

The run's Output lists each contract edit merged this way, for you to read afterwards. Any other change to the rules, such as one a review finding asks for, needs you. Use **Approve and merge** on it: [Merge a Pull Request](Merge-a-Pull-Request.md).

## In the morning

Open the run's **Output**, or `prodcaptain status <run>`. For each issue you see one of:

| Result | What to do |
| --- | --- |
| **Ready to merge** | Read and merge |
| **Waits for approval** | **Approve and merge** |
| **Set aside** | Read the reason, fix the cause, then `prodcaptain rerun <child run>` |
| **Waits**, with a reason | Usually blocked by another issue. It becomes eligible after that one merges |
| **Waits for an install or a proof by hand** | Do it, then start the milestone again and answer **Done** |
| **Waits for criteria not confirmed** | [Record their outcomes](Develop-an-Issue.md#criteria-the-run-couldnt-confirm) |
| **Merged** | Read it anyway, and any contract edit listed as merged without a separate approval |

When the round merged a contract change for an issue the run didn't deliver, the Output warns: the contracts describe something that isn't built yet. Deliver that issue next.

Merge or close the open pull requests before starting the milestone again. An issue with an open one is skipped.

When you merge one of several, the next may conflict. Resolve that on its branch and run the project's checks again. The readiness comment is about the older commit.

## If the whole run fails

It stops early when going on makes no sense: three issues set aside in a row, a lost sign-in, GitHub unreachable, a required check that no longer exists, or usage limits that outlast the retries. Fix the cause it names, then resume. It continues where it was.

## Limits

One issue at a time, up to 100 per run. It waits for usage limits up to three times by default. Settings are in the profile's `milestone_runner`: see [Profile and Settings Reference](Profile-and-Settings-Reference.md).

## Next

[Merge a Pull Request](Merge-a-Pull-Request.md).
