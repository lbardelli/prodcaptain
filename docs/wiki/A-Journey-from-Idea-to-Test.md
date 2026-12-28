<img src="images/journeys.png" alt="Journeys. Say who uses the product, what they want, and what can go wrong." width="880">

# A Journey from Idea to Test

[Home](Home.md) › Journeys

This page follows one change through ProdCaptain, to show what each document contributes. The product, *ToolShare*, is fictional: neighbours lend each other tools.

```mermaid
flowchart LR
  step["Journey step<br/>J2.4"]
  brief["Feature brief<br/>step added"]
  contract["Approved contracts<br/>recorded by sha256"]
  plan["Plan phase and<br/>criterion P1"]
  issue["Issue 57<br/>delivers J2.4"]
  pr["Pull request 61<br/>evidence and assumptions"]
  test["Test in the<br/>project's checks"]

  brief --> step --> contract --> plan --> issue --> pr
  pr --> test
  step -.->|"cited by"| issue
  step -.->|"success condition"| test

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  class step,contract you
  class issue,pr,test work
  class brief,plan calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. Pale: everything else.

## 1. The journey today

Part of ToolShare's approved `docs/journeys.md`:

> **J2 — Return a borrowed item**
>
> - **Persona:** P1 Borrower
> - **Trigger:** The loan ends today, or the borrower is finished early
> - **Success:** The item is available again and the borrower sees the loan closed
>
> | ID | Step |
> | --- | --- |
> | J2.1 | The borrower opens the loan and chooses Return |
> | J2.2 | The borrower and the lender agree a time to hand it over |
> | J2.3 | The lender marks the item as received |
>
> **What can go wrong:** The lender never marks the item as received
>
> **Open question:** What happens when the item comes back damaged?

That open question came from a **Don't know**. It matters later.

## 2. The idea

Lenders complain that damage is disputed weeks later. The owner starts **Plan a new feature**:

```sh
prodcaptain run feature-intake goal="Lenders record the condition of an item when it is returned, so damage isn't disputed later"
```

The brief records one journey change, a step added to J2, and no new part of the system. That is a *journey change within the current architecture*, so the recommendation is **standard design**.

Had the owner asked for photos of the damage, ToolShare would need file storage it doesn't have. The recommendation would have been **architecture**, with a longer discussion first. See [Choose a Design Path](Choose-a-Design-Path.md).

## 3. The contract

With the owner, the designer adds a step with an observable result and its failure:

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J2.4 | The lender records the item's condition: good, worn or damaged | Both people see the recorded condition on the closed loan | The loan can't close without a condition. If saving fails, the loan stays open and says so | must |

The run stops at the contracts gate and shows this as a diff. The owner reads it and approves. The approval belongs to exactly this text.

## 4. The plan and the issue

The plan has a phase for the step. Its production criterion is numbered:

> **P1 (No loan closes without a condition).** Requirement: J2.4. Threshold: zero. Verification: automated test `test_close_requires_condition`. Owner: developer. Timing: PR checks.

After an independent review of the plan, ProdCaptain publishes the issue. In short:

> **Record an item's condition on return**
>
> Acceptance criteria
> - [ ] The lender must choose good, worn or damaged before the loan closes
> - [ ] Both people see the condition on the closed loan
> - [ ] Delivers journey steps J2.4 (`docs/journeys.md`)
> - [ ] **P1 (No loan closes without a condition).** …
>
> Contract refs
> - user_journey `docs/journeys.md` sha256:…

## 5. The pull request

`prodcaptain run develop-issue issue=57` checks that the cited document is approved, implements the step, runs the checks and opens the pull request. Its body reports the evidence for P1, and one assumption:

> The condition can't be changed after the loan closes. *Source: none; the documents are silent.*

The owner reads this and disagrees: a wrong tap should be correctable for a day. Better here than in a complaint. They don't merge yet. The rule goes into the journey first, because the next feature will meet the same silence.

## 6. What the change touches

One new rule in J2.4 affects:

| Artifact | What must happen |
| --- | --- |
| `docs/journeys.md` | A new revision, so a new approval |
| Issue 57 | A new acceptance criterion |
| Every other issue citing that document | Blocked until the new revision is approved. Its text should be read again |
| The test | A new case: a correction within a day, and a refusal after it |
| Pull request 61 | Updated or replaced |

If the assumption had passed unread, none of these would show a problem. The checks would pass, the review would find code that matches the documents, and the product would still be wrong.

## What to take from this

- **An open question is a warning with an address.** The damage question was visible from the first day.
- **Success conditions become tests.** "Both people see the condition" can be tested. "Damage is handled" can't.
- **Read assumptions first** in every pull request.

## Next

[Change a Journey](Change-a-Journey.md) explains step 6 in general.
