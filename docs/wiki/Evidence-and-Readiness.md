<img src="images/quality.png" alt="Quality. What was proven, what wasn’t, and what is left before a release." width="880">

# Evidence and Readiness

[Home](Home.md) › Quality

A pull request is **ready** when ProdCaptain has evidence that the process was completed on exactly the commit you would merge.

## The conditions

All of these must hold:

- [x] Every required check passed on this commit's files, under the current profile
- [x] The secret scan passed on them
- [x] The review covered this commit, or every accepted finding was fixed and verified up to it, and verification found nothing new
- [x] Findings that cite the technology set or a `SEC-` requirement were accepted
- [x] Each problem a step reported and didn't fix has an outcome from a review
- [x] The commit on GitHub is the one that was checked

If one doesn't, the run fails with `not ready:` and each reason. There is no "almost ready".

**Why a missing or old check counts as a failure.** If "didn't run" counted as "passed", the easiest way to get to ready would be to break the check. And a result from yesterday's files says nothing about today's.

## The readiness comment

ProdCaptain posts one comment, starting with "Ready to merge". It contains:

| Part | Use it to |
| --- | --- |
| The commit | Confirm it is still the current one |
| Checks and their state | See what was tested, and what optional check failed |
| Skipped tests of each check | See what a passing check didn't run. *Unknown* means the check names no output format to read them from: see [Project Checks](Project-Checks.md) |
| Findings and decisions | See what was rejected, and judge whether you agree |
| Reported problems | See what a step noticed and didn't fix, and what the review decided |
| Criteria not confirmed | Know which acceptance criteria you must confirm yourself |
| User guide | See whether it was updated, or why not |
| Production evidence | See which requirement was verified by which check |
| Release checks due | Know what is still unproven |
| Assumptions and follow-ups | Decide |
| Independence | Judge how much to rely on the review |

## Production criteria

A plan gives requirements numbers such as **P1**, with a threshold, a way to verify them and a time. Evidence comes from a *registered check*, which ProdCaptain ran. An agent saying "I tested it" isn't evidence.

If a requirement can't be tested by a check, for example "a new user can finish this without help", it stays under *Release checks due*, and someone has to do it.

## What ready doesn't mean

- that the feature is what you wanted;
- that the untested parts work, skipped tests included;
- that the criteria listed as not confirmed are met;
- that it can be released.

## Next

[Merge a Pull Request](Merge-a-Pull-Request.md), then [Release Your Product](Release-Your-Product.md).
