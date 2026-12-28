<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# Onboard an Existing Project

[Home](Home.md) › Set up your product

Onboarding brings a project with code and history under the same rules as a new one. It assesses what exists, asks you what the evidence can't show, and ends with approved contracts and one thing to work on next.

## Before you start

- [ ] The base branch is checked out and matches `origin`
- [ ] No uncommitted changes
- [ ] `origin` is the project's GitHub repository

> [!WARNING]
> Until the run ends, don't commit, pull or switch branches in this checkout. The assessment is tied to one commit. If the checkout moves while an agent works, that can't be repaired: you abandon the run and start again.

## Start it

In VS Code: **Start a run**, **Onboard existing project**, **Start**.

```sh
prodcaptain run onboard-project
```

## What happens

1. **ProdCaptain gathers evidence.** It records the current commit, has an agent describe the code, reads releases, deployments, pull requests, issues, labels and milestones from GitHub, and scans the files for secrets.
2. **You review the assessment.** The agent shows what appears built, released and in progress. You correct it, decide what to do about each finding, and agree the technology set.
3. **You say where the contracts are.** The agent asks this only when the profile lists no documents. A profile this run has just created already lists the usual paths. The choices are *create*, *map* and *link*, explained in [Where Contracts Live](Where-Contracts-Live.md).
4. **You confirm the checks.** ProdCaptain lists the test commands the assessment found, with where it found them. Keep, change, remove or add. Nothing is saved or run before you confirm. Keep at least one required.
5. **You answer the security questions.** See [Technology Set and Security Baseline](Technology-Set-and-Security-Baseline.md).
6. **You write the journeys**, then the brief, then review the draft architecture and decision records.
7. **You approve the contracts**, all at once. To change one, edit and save it *before* approving, then choose **Resume** so the approval shows the new version.
8. **You choose one goal or one open issue** to start with.

If an issue you choose cites a document that isn't approved, the approval opens again for that document only.

## Why it interviews you about things in the code

Code shows behaviour, not intent. When the assessment finds that lenders can edit a loan after it ends, it can't tell a feature from a bug. Your answer decides whether future agents protect that behaviour or remove it.

Treat each finding as a question: *is this what we want, what we have, or neither?*

## After it completes

The **Output** tab lists each document as approved, drafted and not approved, or missing, and then the next actions in order:

1. **Save the contracts** opens one pull request with the files the run wrote.
2. **Merge the contracts' pull request**, then update your checkout.
3. **Develop issue** or **Feature intake**, prefilled with your choice. Nothing starts until you start it.

If the list begins with **Set up contracts** or **Add a check**, do that first. The project isn't ready without it.

## If something stops

| What you see | What to do |
| --- | --- |
| The checkout isn't at the base commit | `git pull --ff-only` on the base branch, then resume |
| The checkout moved between steps | `git switch --detach <commit>`, with the commit the message names, then resume |
| It moved while an agent worked | Update the checkout, abandon the run, start again |
| Blocked: a New project run is under way | Abandon that run first |

## Next

[Technology Set and Security Baseline](Technology-Set-and-Security-Baseline.md), or [Develop an Issue](Develop-an-Issue.md) when the contracts are merged.
