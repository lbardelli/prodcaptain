<img src="images/idea-to-backlog.png" alt="Idea to backlog. Research, design and a reviewed plan, before any issue is published." width="880">

# Plan a New Feature

[Home](Home.md) › Idea to backlog

**Plan a new feature** takes a goal or an issue and works out what it changes, how much design it needs, and which issues to create.

## Why there is an intake

A request usually names a solution: "add an export button". Before building it, someone should ask which person needs it, what they do with the file, and whether it changes a promise the product makes. Intake asks your documents these questions, and brings you the ones they can't answer.

## Before you start

- The project is active and its contract documents are mapped. Without them the run is blocked with **Set up contracts**.
- The checkout has no uncommitted changes.

## Start it

In VS Code: **Start a run**, **Plan a new feature**. Describe the goal, choose a file, or pick an open issue.

```sh
prodcaptain run feature-intake goal="Let lenders export their loan history"
prodcaptain run feature-intake goal-file=../notes/export.md
prodcaptain run feature-intake issue=42
```

Give exactly one of the three. A file can be Markdown or plain text, up to 128 KiB. The run keeps its own copy.

**A good goal** says who, what for, and what you already know is out of scope. Leave the design out unless it is a real constraint.

> "Lenders export their loan history as a file their accountant can open. Once a year is enough. No scheduling, no email."

## What happens

1. **The brief.** An agent reads the request and your contract documents, and drafts the feature brief: people affected, journey steps that change, parts of the architecture touched, what done means, what is excluded, and open questions.
2. **Research, if needed.** If open questions prevent a recommendation, an agent researches and the brief is drafted again, up to three times by default.
3. **The path.** The run follows the brief's recommendation: one issue, a standard design, a full architecture design, or stop. See [Choose a Design Path](Choose-a-Design-Path.md).
4. **On a design path:** contract updates with you, **your approval**, a plan with you, an independent plan review, then the issues.

At the command line, the steps with you wait for `prodcaptain resume <run> --attach`.

> [!IMPORTANT]
> After the plan's review passes, issues are created on GitHub with no further prompt. On the direct path, one issue is created with no prompt at all. To decide first, read the brief from a run started with `path=stop`, which publishes nothing.

## After it completes

**Commit the documents.** The brief, research, contracts and plan are left uncommitted, and this workflow opens no pull request for them. Commit what you keep, unchanged, and merge it. Two reasons not to wait:

- the next run that edits files refuses a checkout with uncommitted changes;
- the issues cite the contract documents, so others need them on the base branch.

## If something stops

| What you see | What to do |
| --- | --- |
| `research_budget_exhausted` | Research couldn't settle the brief's open questions. Answer them yourself, in the issue or in a new goal. Move the listed files out of the checkout before starting again |
| A brief already exists | The run doesn't replace a file it didn't write. Move it, then resume |
| `plan_review_budget_exhausted` | See [Plans and Plan Review](Plans-and-Plan-Review.md) |
| **Plan it in *project*** | Another project holds the contracts. Design it there |

## Next

[Choose a Design Path](Choose-a-Design-Path.md), then [Deliver a Milestone](Deliver-a-Milestone.md) or [Develop an Issue](Develop-an-Issue.md).
