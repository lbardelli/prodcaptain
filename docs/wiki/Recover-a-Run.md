<img src="images/runs.png" alt="Runs. Follow, answer, stop, resume and recover the work." width="880">

# Recover a Run

[Home](Home.md) › Runs

Nothing is lost when a run stops. Its answers, commits and approvals are kept, and continuing doesn't create a second commit, pull request or issue.

## Start here

Read the reason and the next action: `prodcaptain status <run>`, or the bar on the run's screen. Do that first. The rest of this page is for when it isn't enough.

| The run shows | It means | Usually |
| --- | --- | --- |
| **Interrupted** | The Mac restarted, or the process ended unexpectedly | **Resume** |
| **Blocked** | A condition isn't met | Fix it, then **Resume** |
| **Failed** | A step didn't succeed | Read why. **Resume** after a fix |
| **Quota** | A usage limit | **Resume** after the reset. See [Usage Limits](Usage-Limits.md) |
| **Stopped** | You stopped it | **Resume** |

## Why resuming is safe

Before each write, ProdCaptain looks for its own earlier result: a branch by name, a commit by a line in its message, a pull request by its branch, comments and issues by a hidden marker. If it finds one, it uses it.

An interrupted *agent* step starts again from its beginning, in a new session. Edits it had made are still in the checkout.

## Change something before continuing

**Another model or tool**, when one keeps failing at the same point:

```sh
prodcaptain resume <run> --role implementer --provider codex
prodcaptain resume <run> --role reviewer --model <model>
```

The change applies from the incomplete step on, and is recorded. A new provider needs a sign-in. If you change the reviewer or the challenger, the statement about independence is worked out again.

**Another role for one step:**

```sh
prodcaptain resume <run> --role designer
```

Only a role of the same kind: an editing role for an editing step, a read-only role for a read-only step.

**Repeat one judgement**, for example a review you think was poor:

```sh
prodcaptain resume <run> --from review/challenge
```

Only read-only steps can be repeated this way, and only while nothing after them has edited files. Later steps that used the answer run again too.

In VS Code: **Resume on another role, model or account…** under **More actions**, and **Re-run *step* from here** on a step.

## Special cases

| Situation | What to do |
| --- | --- |
| Another run holds the checkout | Finish or abandon that one. `status` names it |
| A handoff is invalid | **Ask the agent to fix its handoff**, or `resume --fix-handoff` |
| The agent changed git's state | Put it back as the message says, then abandon and re-run |
| Files staged by an agent | `git restore --staged .`, then resume |
| `stop` or `resume` says a process can't be ended | It names the processes and the commands to check them. End them, then repeat |
| Started by an older version of ProdCaptain | Resume works: the run has its own copy of the workflow. If its format is no longer supported, the message says which version can finish it |

## If the run's folder is gone

Start the same workflow again with the same input. It finds the branch, commit, pull request and issues on GitHub and continues from them. If the lost run still holds the checkout, the new one is blocked and names it. Run `prodcaptain abandon <lost run>` in the project's folder, then resume the new one.

## When not to resume

- The issue or contract was wrong. Correct it, abandon, then start again.
- The same failure came back twice without anything changing.
- The base branch has moved so far that the work no longer fits.

## Next

[Troubleshooting](Troubleshooting.md) for specific messages.
