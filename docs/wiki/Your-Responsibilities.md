<img src="images/understand.png" alt="Understand. What ProdCaptain does, why it works this way, and what stays yours." width="880">

# Your Responsibilities

[Home](Home.md) › Understand

ProdCaptain automates the work between decisions. The decisions stay with you, because nobody else has the information to make them, or because they can't be undone.

| Decision | Why it is yours | What goes wrong if you skip it |
| --- | --- | --- |
| **What the product is for** | Code shows what exists, not what it should be | Agents optimise for behaviour nobody wants |
| **Whether a contract document is right** | Approval turns text into a rule for every later run | A mistake is implemented consistently, in every issue |
| **Which checks are required** | Only you know which commands show the project works | Broken work passes, because nothing tested it |
| **Whether to merge** | Merging changes the shared branch | Unread assumptions become product behaviour |
| **Whether to release** | It affects your users | Passing checks are mistaken for a working product |
| **Which accounts and spending to allow** | You pay for them | Unexpected charges |

## What ProdCaptain takes care of

- running steps in order, and stopping when a condition isn't met;
- running your checks in a sandbox, and scanning for secrets before a commit;
- creating branches, commits, pull requests, issues and comments, once each;
- starting a new session for each review;
- recording what was done, by which agent and model, with what result.

## What neither of you can assume

> [!WARNING]
> A run that completes tells you its steps passed. It doesn't tell you the product is correct, secure or ready for users.

What ProdCaptain protects against, and what it doesn't, is in [Security Model](Security-Model.md).

Three habits matter most:

1. **Read the contract diff before you approve it.** It is the cheapest moment to change your mind.
2. **Read the assumptions in the pull request.** They are the places where your documents were silent.
3. **Keep the checks honest.** ProdCaptain can enforce only what your checks test.

## Next

[Four Decisions, Four Owners](Four-Decisions-Four-Owners.md) explains how contract approval, plan review, readiness and release approval differ. To begin, go to [Install and Update](Install-and-Update.md).
