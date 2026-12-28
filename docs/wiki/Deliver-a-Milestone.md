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
  contract{"Changes a contract<br/>document?"}
  approval["Waits for your<br/>Approve and merge"]
  merged["Merged at the<br/>reviewed commit"]
  open["Left ready to merge"]
  failed["Run fails with<br/>a next action"]
  done["Run completes<br/>with a report"]

  report --> pick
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
  class approval,open you
  class report,child,wait,merged,done work
  class aside,failed stop
  class pick,result,three,auto,contract calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. **Red:** stopped, blocked or ended. Pale: everything else.

An issue is **eligible** when it is open and:

- it has no `release` label, and none in the profile's `exclude_labels`;
- every issue it is "Blocked by" is closed;
- it has no open pull request from an earlier run;
- its Project Status is in `ready_statuses`, if you set that.

The report at the start warns about issues that look unclear or will need an approval. It never stops the run.

## Merging: your choice

| | `auto_merge=false`, the default | `auto_merge=true` |
| --- | --- | --- |
| Who merges | You | ProdCaptain, when each is ready |
| Issues that depend on another | Wait until you merge | Continue the same night |
| Conflicts | Likely: several branches from one base | Fewer: each starts from the last merge |
| Who reads the assumptions first | You | **Nobody** |

> [!WARNING]
> With `auto_merge=true`, code reaches your base branch that no person has read. Use it only when your checks are strong, a mistake is easy to revert, and merging doesn't deploy to users.

**A pull request that changes a contract document is never merged automatically.** It changes the rules, and only you can agree to that. Use **Approve and merge** on it: [Merge a Pull Request](Merge-a-Pull-Request.md).

## In the morning

Open the run's **Output**, or `prodcaptain status <run>`. For each issue you see one of:

| Result | What to do |
| --- | --- |
| **Ready to merge** | Read and merge |
| **Waits for approval** | **Approve and merge** |
| **Set aside** | Read the reason, fix the cause, then `prodcaptain rerun <child run>` |
| **Waits**, with a reason | Usually blocked by another issue. It becomes eligible after that one merges |
| **Merged** | Read it anyway |

Merge or close the open pull requests before starting the milestone again. An issue with an open one is skipped.

When you merge one of several, the next may conflict. Resolve that on its branch and run the project's checks again. The readiness comment is about the older commit.

## If the whole run fails

It stops early when going on makes no sense: three issues set aside in a row, a lost sign-in, GitHub unreachable, a required check that no longer exists, or usage limits that outlast the retries. Fix the cause it names, then resume. It continues where it was.

## Limits

One issue at a time, up to 100 per run. It waits for usage limits up to three times by default. Settings are in the profile's `milestone_runner`: see [Profile and Settings Reference](Profile-and-Settings-Reference.md).

## Next

[Merge a Pull Request](Merge-a-Pull-Request.md).
