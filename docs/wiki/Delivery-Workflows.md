<img src="images/workflows.png" alt="Workflows. Every workflow, when to use it, and when not to." width="880">

# Delivery Workflows

[Home](Home.md) › Workflows

Three workflows that produce or judge a pull request. All three use the same review cycle, described in [Independent Review](Independent-Review.md). None of them merges unless you turn on `auto_merge` for a milestone.

## Develop an issue

`develop-issue` · step by step in [the delivery page](Develop-an-Issue.md)

| | |
| --- | --- |
| **Solves** | Getting from a clear issue to a pull request you can trust enough to read |
| **Use it when** | The issue says what done means, and the contracts it cites are approved |
| **Don't use it when** | The issue needs design, or its scope is still being argued |
| **You need** | A clean checkout, at least one required check, `gh` signed in. `issue=<n>` |
| **What it does** | Implements on a branch, runs checks, repairs failures, commits, opens the pull request, then has it reviewed, fixed and verified |
| **It needs you** | Only if blocked, and then **to merge** |
| **You get** | A pull request with a readiness comment |
| **Risks and limits** | Ready means the process passed, not that the product is right. If the required checks can't be made to pass, it stops without committing the failing work |
| **Next** | [Merge a Pull Request](Merge-a-Pull-Request.md) |

## Deliver milestone

`deliver-milestone` · step by step in [Deliver a Milestone](Deliver-a-Milestone.md)

| | |
| --- | --- |
| **Solves** | Starting each issue by hand, and nights where nothing happens |
| **Use it when** | A milestone has several clear issues, with their dependencies written down |
| **Don't use it when** | The issues are vague, or you haven't delivered one alone in this project yet |
| **You need** | What *Develop an issue* needs, plus `milestone=<number or title>`. Power, and an open lid |
| **What it does** | Picks eligible issues one at a time, delivers each, waits out usage limits, and sets aside what fails |
| **It needs you** | Afterwards: to merge, approve contract changes, and look at what was set aside |
| **You get** | A pull request for each delivered issue, and a report on the rest |
| **Risks and limits** | With `auto_merge=true`, ready pull requests are merged without you reading them. Without it, pull requests may conflict with each other |
| **Next** | [Merge a Pull Request](Merge-a-Pull-Request.md), then the issues set aside |

## Review a pull request

`review-pr` · step by step in [the review page](Review-a-Pull-Request.md)

| | |
| --- | --- |
| **Solves** | A pull request written elsewhere needs the same scrutiny |
| **Use it when** | A person or another tool opened a pull request in this repository |
| **Don't use it when** | It comes from a fork, or a ProdCaptain run just reviewed it at the same commit |
| **You need** | An open pull request from a branch of the repository. `pr=<n>` |
| **What it does** | Runs your checks, reviews, challenges the findings, **fixes the accepted ones on the pull request's own branch**, and verifies the fixes |
| **It needs you** | Only if blocked, and then to merge |
| **You get** | Fix commits, and a readiness comment if it is ready |
| **Risks and limits** | It pushes to someone's branch, so tell them. There is no comment-only mode in this workflow |
| **Next** | [Merge a Pull Request](Merge-a-Pull-Request.md) |

> [!TIP]
> For a review that changes nothing, run the skill alone: `prodcaptain run run-skill skill=code-review class=read-only schema=findings answer=review.json args="Review the billing import"`.

## Next

[Maintenance Workflows](Maintenance-Workflows.md).
