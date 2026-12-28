<img src="images/journeys.png" alt="Journeys. Say who uses the product, what they want, and what can go wrong." width="880">

# Change a Journey

[Home](Home.md) › Journeys

A journey change is a product decision. It affects every document, issue and test that relies on the step, so ProdCaptain makes you approve it again.

## Choose the way

| The change | Use |
| --- | --- |
| You will build something new or different | [Plan a New Feature](Plan-a-New-Feature.md). The design updates the journey, and you approve it before planning |
| You are adding journeys, or correcting what the document says, with nothing to build yet | **Map user journeys** ([Use the Journey Builder](Use-the-Journey-Builder.md)) |
| An issue's implementation shows the document is wrong or out of date | The edit can travel in that issue's pull request. See [Merge a Pull Request](Merge-a-Pull-Request.md) |

Avoid editing the document by hand. If you do, approve it afterwards on the **Contracts** or **Journeys** screen.

## What happens when the document changes

1. **Its approval no longer matches.** An approval is for one exact text. Any edit, even a typo, makes the document *changed since its approval*.
2. **Home shows a banner** with the open issues that cite it.
3. **Runs on issues that cite it are blocked** until you approve the new revision.

The approval covers the whole file, so a change to J5 also blocks issues that cite only J2.

> [!WARNING]
> **Approving the new revision unblocks the old issues too.** ProdCaptain checks that the cited document is approved now. It doesn't check that an issue written for the old text still makes sense. Before approving, open each issue the Journeys screen lists for the changed step, and update or close it.

## A checklist for a changed step

- [ ] Is it the same step with new detail? Keep the ID. A different intent? Remove it and add a new one
- [ ] Do other journeys rely on the same rule?
- [ ] Which open issues cite it? Update their acceptance criteria
- [ ] Which merged code does the old behaviour? Plan the change
- [ ] Do existing tests check the old behaviour? They will now protect the wrong thing
- [ ] Does it touch a `SEC-` requirement?

## The builder and design runs together

The journey builder keeps its own data in `journeys.json`, beside the document. A design run or a delivery edits the document directly, so the two can stop matching. The next **Map user journeys** run then stops before asking anything. Choose one:

- **Keep the edited document:** remove `journeys.json` and resume. The builder converts the document and asks you to confirm.
- **Drop the edit:** restore the document with `git checkout`, then resume.

## Next

[Approve Contracts](Approve-Contracts.md), or [Traceability](Traceability.md) to find what cites a step.
