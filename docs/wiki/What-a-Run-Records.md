<img src="images/runs.png" alt="Runs. Follow, answer, stop, resume and recover the work." width="880">

# What a Run Records

[Home](Home.md) › Runs

Each run keeps a folder that explains what it did. You rarely need to open it, but it is the evidence when someone asks why.

`~/.prodcaptain/runs/<project>/<run>/`

| File | What it answers |
| --- | --- |
| `run.json` | What was started, with which input, on which version of ProdCaptain? |
| `snapshot/` | Which workflows, skills and schemas did it follow? |
| `pins.json` | Which agent, model, effort and account did each role use, with which budgets? What changed later? |
| `events.jsonl` | What happened, in order? |
| `metrics.json` | How long did each step take, and how many tokens? |
| `steps/` | What went into and came out of each step? |
| `checks/` | Which checks passed, on which files? |
| `summary.json`, `readiness.json` | How did it end? |

## Snapshot and pins

A run copies its instructions and settings at the start, and works only from the copy.

**Why.** Without it, updating ProdCaptain or changing a setting in the middle would make the first half of a run follow different rules from the second, and nobody could say later which.

So a settings change applies to the *next* run. To change a run already started, use the options of `resume`. They are recorded in `pins.json`.

## How reproducible is it?

| Fixed | Not fixed |
| --- | --- |
| Steps, instructions, schemas, budgets | What an AI model answers |
| Tool versions, when ProdCaptain's own copies are used | A provider's service behind the model's name |
| The exact files each check ran on | The state of GitHub at the time |

**You can always see what was done. You can't always make it happen again.** Two runs on the same issue produce different code.

## What stays where

- Run folders are only on your Mac, and stay until you delete them.
- Approvals are in `~/.prodcaptain/approvals/`. Deleting a run doesn't remove them.
- Commits, pull requests, issues and readiness comments are on GitHub.

> [!CAUTION]
> Run folders contain prompts, code excerpts and command output from your project. Treat them like the source code. Look through anything you copy out of one before you share it.

`prodcaptain delete <run>` removes one for good, once it is completed or abandoned. Keep the runs behind a release until you no longer need the evidence.

## Next

[Records and JSON Reference](Records-and-JSON-Reference.md).
