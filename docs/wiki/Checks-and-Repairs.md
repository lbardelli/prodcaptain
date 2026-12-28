<img src="images/deliver.png" alt="Deliver. From an issue to a pull request that is ready for you to merge." width="880">

# Checks and Repairs

[Home](Home.md) › Deliver

After an agent edits code, ProdCaptain runs your checks and the secret scan itself, in a sandbox. The result decides whether there is a commit.

## What counts

- **Every required check must pass** on exactly the files being committed.
- **Missing isn't passed.** A check that didn't run doesn't count.
- **Old isn't passed.** A result from earlier files, or from before the profile changed, is *stale*. It must run again.
- **An agent's own test run isn't evidence.** It helps the agent. ProdCaptain's run decides.
- **The secret scan is always included.** You can't remove it.

An optional check runs and is reported. Its failure doesn't stop the run.

## Repairs

When a required check fails, the implementer gets the failing check's name and the end of its output, and tries to fix it. Two repairs by default, five at most.

If it still fails, the run stops with `check_repair_exhausted`. The uncommitted edits stay in your checkout, so you can look at them.

## When repairs run out

Ask first **whether the code or the check is wrong**.

| Sign | Likely cause | What to do |
| --- | --- | --- |
| It fails on the base branch too | The project was already broken | Fix that first, as its own change |
| It passes outside a run | The sandbox | See [Project Checks](Project-Checks.md) |
| A different failure each time | The issue is too large or unclear | Split it, or add the missing detail |
| The same failure each time | A wrong test, or a rule the agent can't see | Look at the test. Correct it, or write the rule down |
| Passes and fails at random | A flaky test | Fix the test |

Then:

```sh
prodcaptain resume <run>
```

to try again with the edits in place, or discard them and use `prodcaptain rerun <run>`.

> [!WARNING]
> Raising the `check_repair` budget seldom helps after two failed repairs. And watch how a check was made to pass: a deleted or weakened test passes too. Look for changed tests in the pull request.

## Skip a check on purpose

In the profile, `not_applicable_reason` on a check leaves it out of every run and records your reason. Use it when a check truly doesn't apply. A required check that is skipped this way no longer protects anything.

## Next

[Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) for what a check may do, or [Evidence and Readiness](Evidence-and-Readiness.md).
