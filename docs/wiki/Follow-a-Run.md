<img src="images/runs.png" alt="Runs. Follow, answer, stop, resume and recover the work." width="880">

# Follow a Run

[Home](Home.md) › Runs

A run works in the background. Closing the terminal, the panel or VS Code doesn't stop it. You need to look only when it waits for you.

## The one thing to look at

In VS Code, the bar at the top of a run says what happens next and why, with at most one blue button. **Press that button.** If there is none, ProdCaptain is working.

At the command line, `prodcaptain status <run>` ends with the next action as a command you can copy.

```sh
prodcaptain runs                                # all runs, newest first
prodcaptain runs --status approval,form,blocked # only these statuses
prodcaptain status <run> --follow               # print each change while it runs
prodcaptain status <run> --graph                # every step and its state
```

## Groups in the sidebar

| Group | Meaning |
| --- | --- |
| **Waiting for you** | It can't go on without you, or it completed with criteria only you can confirm |
| **Running** | Nothing to do |
| **Stopped or failed** | Resume, re-run or abandon it |
| **Completed** | Read the output. A next action may be left |
| **Abandoned** | Closed for good |

The status bar's number is the size of the first group.

## Why a run waits

| It waits for | You do | Status |
| --- | --- | --- |
| An approval | [Approve Contracts](Approve-Contracts.md) | `approval` |
| An answer | [Answer a Run's Questions](Answer-a-Runs-Questions.md) | `form` |
| A conversation in a terminal | `prodcaptain resume <run> --attach`, or **Continue here** | `terminal` |
| A problem to be fixed | Do what it says, then resume | `blocked` |
| A usage limit | [Usage Limits](Usage-Limits.md) | `quota` |
| Criteria it couldn't confirm | [Record outcomes](Develop-an-Issue.md#criteria-the-run-couldnt-confirm) | `completed` |

**Blocked isn't failed.** A blocked run found something missing before doing damage. Fix it, resume, and the same step checks again. A failed run tried and didn't succeed.

A waiting run uses no processor time and no agent quota. It can wait for days.

[Run Status and Error Reference](Run-Status-and-Error-Reference.md) lists every status and the actions it allows.

## Reading the steps

Each step's card says who runs it: an agent role, **ProdCaptain**, or **You**. Loops show the pass, such as *Pass 2 of 6*. A step marked *skipped* wasn't needed, for example fixes when the review found nothing.

## Several projects or folders

A run belongs to the project and folder it started in. You can run different projects at the same time. In one checkout, only one run that edits files can work at a time, and read-only runs can work beside it.

## Next

[Stop, Resume or End a Run](Stop-Resume-or-End-a-Run.md).
