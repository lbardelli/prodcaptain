<img src="images/deliver.png" alt="Deliver. From an issue to a pull request that is ready for you to merge." width="880">

# Review a Pull Request

[Home](Home.md) › Deliver

**Review a pull request** puts a pull request that ProdCaptain didn't write through the same review cycle.

> [!IMPORTANT]
> This workflow **changes the pull request**. It fixes accepted findings with commits on the pull request's own branch, and it comments there. Tell the author first.

## Before you start

- The pull request is open, and its branch is in the profile's repository. Forks are refused.
- Your checkout has no uncommitted changes.
- Contracts cited by issues the pull request closes are approved.

## Start it

In VS Code: **Start a run**, **Review a pull request**, choose from **List open pull requests**.

```sh
prodcaptain run review-pr pr=17
```

## What happens

1. ProdCaptain checks out the pull request's branch and runs your checks.
2. **A failing check doesn't stop the review.** The reviewer is told about it.
3. The [review cycle](Independent-Review.md) runs: findings, challenge, fixes, verification.
4. If every condition holds, ProdCaptain posts the readiness comment.

If a required check still fails at the end, the pull request isn't ready.

## Only want an opinion?

This makes no commit and posts no comment:

```sh
prodcaptain run run-skill skill=code-review class=read-only schema=findings answer=review.json args="Review the changes on this branch compared with main"
```

Read the answer with `prodcaptain status <run>`.

## If something stops

| What you see | What to do |
| --- | --- |
| The branch moved during the run | Someone pushed. Start a new run |
| Your local branch is ahead of GitHub | Push or remove your local commits |
| Blocked on a contract | [Unblock a Run Waiting for Approval](Unblock-a-Run-Waiting-for-Approval.md) |

## Next

[Merge a Pull Request](Merge-a-Pull-Request.md).
