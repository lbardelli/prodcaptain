# Plans and Plan Review

[Home](Home.md) › Idea to backlog

A plan splits an approved design into phases that can each be delivered and tested. An independent reviewer must pass it before any issue is created.

## What a plan contains

- **Phases**, each a usable increment, with its journey steps.
- **What it doesn't do.**
- **Success criteria**, automated and manual.
- **Production criteria**, numbered `P1`, `P2`. Each has a threshold, a way to verify it, an owner and a time: in the pull request's checks, at the end of the phase, or before release.
- **The user guide** it keeps up to date.
- **The approved contracts** it is based on, by exact revision.

A production criterion turns "it should be fast" into something that can fail:

> **P2 (Search is fast).** Threshold: 95 % of searches under 300 ms with 10,000 items. Verification: load test `search_p95`. Owner: developer. Timing: end of the phase.

If none applies to a phase, the plan says so and why. Silence isn't accepted.

## Your part

You write the plan together with the designer. **This is your last chance to change the scope before issues appear.** Check that:

- the first phase gives a real person something they can use;
- thresholds are numbers you would defend;
- the excluded list matches what you think is excluded.

## The independent review

A new, read-only session checks the plan against the documents and the code. A serious problem is a **Blocker**.

- With a Blocker, the run returns to the plan. You and the designer revise it, and a new session reviews the new version.
- With none, the review passes and the issues are published.

The `research` budget limits the number of reviews: three by default.

**This review isn't your approval, and doesn't replace it.** It asks whether the plan is complete, consistent and buildable. You already approved *what* to build, at the contracts gate. See [Four Decisions, Four Owners](Four-Decisions-Four-Owners.md).

## If the reviews run out

`plan_review_budget_exhausted` means Blockers remain after the last review. Read them. If they repeat, the contracts and the plan probably disagree, and more reviews won't help.

To continue the same run: fix the plan, run the `implementation-plan-review` skill on it in a new session, save the result at the review path with the plan's `plan_sha256` and `verdict: pass`, then resume.

> [!CAUTION]
> The review file is trusted. Writing `verdict: pass` by hand without a review removes the only independent check of the plan.

## Editing a plan later

A review belongs to one exact version of the plan. Any edit makes it stale, and publication is blocked until the plan is reviewed again.

## Next

[Publish the Backlog](Publish-the-Backlog.md).
