<img src="images/runs.png" alt="Runs. Follow, answer, stop, resume and recover the work." width="880">

# Stop, Resume or End a Run

[Home](Home.md) › Runs

Four commands change a run. None of them undoes work that is already on a branch or on GitHub.

```mermaid
flowchart TD
  running["Running"]
  waiting["Waiting for you"]
  halted["Stopped, failed<br/>or interrupted"]
  completed["Completed"]
  abandoned["Abandoned"]
  gone(["Record removed"])

  running -->|"needs you"| waiting
  waiting -->|"approve, answer<br/>or resume"| running
  running -->|"stop, a failed step<br/>or a crash"| halted
  halted -->|"resume"| running
  waiting -->|"stop"| halted
  running -->|"finishes"| completed
  waiting -->|"abandon"| abandoned
  halted -->|"abandon"| abandoned
  completed -->|"delete"| gone
  abandoned -->|"delete"| gone

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class waiting you
  class running,completed work
  class halted,abandoned,gone stop
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. **Red:** stopped, blocked or ended.

*Waiting for you* stands for five statuses: `approval`, `form`, `terminal`, `blocked` and `quota`. A **completed** run is listed there too while it has [criteria not confirmed](Develop-an-Issue.md#criteria-the-run-couldnt-confirm). The drawing leaves out **Re-run**, which starts a separate new run and abandons a stopped or failed one.

## Which one do I want?

| I want to… | Use |
| --- | --- |
| Pause and continue later | **Stop**, then **Resume** |
| Try again after fixing a problem | **Resume** |
| Start over with current settings and the same input | **Re-run** |
| Get rid of it and free the checkout | **Abandon** |
| Remove a finished run from the lists | **Delete** |

## What each one affects

| | Agent | Files in the checkout | Commits and branches | Pull requests and issues | The run's record | Can it be undone? |
| --- | --- | --- | --- | --- | --- | --- |
| **Stop** | Ended within seconds | Kept | Kept | Kept | Kept | Yes: resume |
| **Resume** | The incomplete step starts again | Kept, and continued from | Reused | Reused | Continued | – |
| **Re-run** | A new run starts | Must be clean, for a run that edits | Reused when found | Reused when found | A new one. A stopped or failed old run is **abandoned** | No |
| **Abandon** | – | Kept, uncommitted | Kept | Kept, and still open | Kept | **No** |
| **Delete** | – | Kept | Kept | Kept | **Removed** | **No** |

> [!WARNING]
> **Abandon and Delete can't be undone.** Abandoning rolls nothing back: half-finished edits and open pull requests stay for you to handle. Deleting removes the evidence of what the run did. To keep a run for later, use **Stop**.

A running run must be stopped before it can be abandoned.

## Commands

```sh
prodcaptain stop <run>
prodcaptain resume <run>
prodcaptain rerun <run>
prodcaptain abandon <run>
prodcaptain delete <run>
```

In VS Code, **Stop** and **Abandon…** are in the run's header, and the rest are under **More actions**. In the sidebar you can select several runs and right-click. Runs that don't allow the action are skipped.

## Resume or re-run?

**Resume** keeps the workflow, skills, agents and budgets the run started with. **Re-run** takes the current ones. So:

- fixed something in the project, or a sign-in: *resume*;
- changed a setting, a profile budget or updated ProdCaptain: *re-run*;
- edited the goal or the issue: *re-run* for an issue, and a new run for a goal, because a re-run keeps the old goal.

## After you abandon a run that edited files

```sh
git status
git diff
```

Keep, stash or discard the changes. The next run that edits files refuses a checkout with uncommitted changes.

## Next

[Recover a Run](Recover-a-Run.md).
