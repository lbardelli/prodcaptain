<img src="images/deliver.png" alt="Deliver. From an issue to a pull request that is ready for you to merge." width="880">

# Merge a Pull Request

[Home](Home.md) › Deliver

Merging is where the work becomes your product. ProdCaptain leaves it to you unless you turned on `auto_merge` for a milestone.

## Before you merge

- [ ] **The readiness comment names the current commit.** If someone pushed after it, it no longer applies
- [ ] **Assumptions.** Do you agree with each?
- [ ] **Operator actions and database changes.** Do they come before or after the merge?
- [ ] **Changed tests.** Was a test removed or made weaker?
- [ ] **A *Contract* section.** If there is one, the rules change too
- [ ] **Independence.** If it says *reduced*, read the code more closely
- [ ] **Release checks still due.** Note them for later

Then merge on GitHub as usual.

## When the pull request changes a contract

Sometimes an issue needs an edit to a contract document, for example to record a new command in the architecture. The agent makes the edit in the same pull request and lists it under *Contract*.

**Why these need a person.** The review checks code against the contracts. If the same pull request changes the contract, the code will match whatever it now says. Nobody but you can tell whether the new rule is wanted.

**After a milestone run:** use **Approve and merge** on the run's Output, or:

```sh
prodcaptain run approve-contracts pr=12
```

You see each document as it will be after the merge, compared with the base branch. Approving records the approval and merges. If the pull request changed after you opened it, nothing is merged and you see the new version.

**After a single delivery:** read the document changes, merge on GitHub, update your checkout, then approve the new text on the **Contracts** screen. `pr=` works only for a pull request that a milestone run is waiting on.

## Conflicts

Resolve them on the pull request's branch, and run your checks again. ProdCaptain's readiness was for the earlier commit. For a large conflict, close the pull request and deliver the issue again from the new base.

## After merging

- The issue closes, and issues it blocked become eligible.
- Update your checkout: `git switch <base branch>` and `git pull`.
- File the follow-ups you want to keep.

> [!CAUTION]
> Merging can't be undone, only reverted with another change. If your repository deploys on merge, treat this step as a release and read [Release Your Product](Release-Your-Product.md) first.

## Next

The next issue, or [Release Your Product](Release-Your-Product.md) when the increment is complete.
