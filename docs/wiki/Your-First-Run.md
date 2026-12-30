<img src="images/get-started.png" alt="Get started. Install it, sign in, and make a first run that changes nothing." width="880">

# Your First Run

[Home](Home.md) › Get started

Your first run should be one that can't change anything. This one asks an agent a question about a project you already have, and shows you how a run looks from start to end.

## Before you start

- [Check Your Setup](Check-Your-Setup.md) shows `0 problems`.
- The project has a profile. If it has a profile in the earlier profile format, [Import a Profile](Import-a-Profile.md) takes one command. If it has none, do [New or Existing Project](New-or-Existing-Project.md) first: that setup will then be your first run.

## Start it

From the project's folder:

```sh
prodcaptain run run-skill skill=research-codebase class=read-only args="Which parts of this project have no tests?"
```

In VS Code: **Start a run**, choose **Run one skill**, pick `research-codebase` and the class `read-only`, and type the question under `args`.

The command prints the run's ID and returns. The agent works in the background, so you can close the terminal.

## Watch it

```sh
prodcaptain status <run> --follow
```

In VS Code, the run opens by itself and follows the step in progress.

## Read the result

When the run shows `completed`, `prodcaptain status <run>` prints the answer. In VS Code it is under **Output**.

Check it against your own knowledge of the project. The answer comes from an agent, and nothing has verified it.

## What you just used

- **A role.** Read-only skills run as the *drafter*, which can read your checkout but not change it.
- **No claim.** A run that edits files reserves the checkout. This one only reads, so it can work beside another run.
- **A run folder.** The record stays until you delete the run.

## Next

- [Why You Write the Journeys](Why-You-Write-the-Journeys.md), if the project is set up but has no journeys.
- [Develop an Issue](Develop-an-Issue.md), if you have an approved, well-described issue. It makes real changes on a branch and opens a pull request.
- [Choose a Workflow](Choose-a-Workflow.md) for everything else.
