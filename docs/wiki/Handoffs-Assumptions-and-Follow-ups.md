<img src="images/agents.png" alt="Agents. Who writes, who reviews, and why they are never the same session." width="880">

# Handoffs, Assumptions and Follow-ups

[Home](Home.md) › Agents

When an agent finishes, it leaves a *handoff*: a structured report of what it did, what it assumed, and what is left. ProdCaptain checks its form and uses it to write the pull request.

## What is in it

| Part | Why it matters to you |
| --- | --- |
| **Status** | `done`, or `blocked` with the reason |
| **Summary** | What changed |
| **Database changes** | Changes you must apply. ProdCaptain doesn't run them for you |
| **Operator actions** | Things only you can do, such as creating a key |
| **Assumptions** | Choices made where the documents were silent |
| **Follow-ups** | Useful work outside this issue |
| **User guide** | Updated, or why not |
| **Production evidence** | Which registered check verifies which requirement |
| **Release checks due** | What must still be verified later |

A handoff is a claim. When it says a check passed, ProdCaptain uses its own result, not the claim.

## Assumptions

During a delivery the agent never asks you a question. It follows this order:

1. The documents decide.
2. If they are silent or ambiguous, take the smallest option that contradicts none, and record it.
3. If it is outside the issue, don't do it. Record a follow-up.

So assumptions show where your documents have gaps. Each one names the section it rests on, or says the documents are silent.

> [!TIP]
> When you see the same assumption twice, it is a missing rule. Add it to the journeys or the architecture.

**What to do with each:**

| You think | Then |
| --- | --- |
| Right, and it doesn't matter elsewhere | Merge |
| Right, and others will meet it | Merge, and add the rule to a contract |
| Wrong | Don't merge. Correct the issue or the contract, then deliver it again |

## Follow-ups

Follow-ups aren't filed for you. Read them in the readiness comment and create the issues you want. Nothing else remembers the rest.

## When a handoff is blocked

The agent stops when the work contradicts a cited journey step, would change or drop a `SEC-` requirement, or needs a technology outside the set. Resuming alone won't help, because the cause is in the documents or the issue. Decide it, then `prodcaptain abandon <run>` and `prodcaptain rerun <run>`.

## When a handoff is invalid

ProdCaptain sends it back to the agent once by itself. If it is still invalid, the run is blocked and offers **Ask the agent to fix its handoff**:

```sh
prodcaptain resume <run> --fix-handoff
```

The agent's work isn't lost, and you don't need to start over.

## Next

[Develop an Issue](Develop-an-Issue.md).
