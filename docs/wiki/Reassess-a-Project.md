<img src="images/set-up.png" alt="Set up your product. Turn an idea or an existing repository into an approved starting point." width="880">

# Reassess a Project

[Home](Home.md) › Set up your product

A reassessment compares an active project with its contract documents: what is built, released and in progress now, and where the documents have fallen behind.

## When it is worth doing

- Work was merged without ProdCaptain for some time.
- You inherited the project, or are returning after months away.
- Before planning a large phase.
- The documents and the product visibly disagree.

For a single outdated document, use [Doc triage](Keep-Docs-and-Tests-Healthy.md) instead. It is smaller and changes nothing in the checkout.

## Start it

Run onboarding again on the active project:

```sh
prodcaptain run onboard-project
```

In VS Code it stays under **Start a run**, though Home no longer shows its card. The same rule applies as the first time: leave the checkout alone until it ends.

## What is different from the first time

| | First onboarding | Reassessment |
| --- | --- | --- |
| Profile and checks | Created and confirmed | Kept. You confirm checks only if none is required |
| Existing contract documents | Mapped or drafted | **Not edited** |
| Missing contract documents | Drafted | Drafted, then approved |
| Journey builder | Runs | Runs only if the journeys document is missing |

## What to do with the result

The assessment doesn't fix anything by itself. Its next actions send each finding to the right place:

- a stale document goes to **Doc triage**, which files issues;
- a proposed contract change goes to **Feature intake**, with its summary as the goal, so it is designed and approved like any other change.

## Next

[Plan a New Feature](Plan-a-New-Feature.md), or [Keep Docs and Tests Healthy](Keep-Docs-and-Tests-Healthy.md).
