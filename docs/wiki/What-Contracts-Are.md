<img src="images/contracts.png" alt="Contracts. The documents you approve, and that agents have to follow." width="880">

# What Contracts Are

[Home](Home.md) › Contracts

A contract document is one that agents must follow and only you can approve. The word is used in its everyday sense: it says what was agreed, so that nobody has to guess later.

## Why documents, and not prompts

A prompt is read once, by one agent, and is gone. A contract is read by every agent that works on the project, compared with every change, and can be corrected in one place. When an agent and a contract disagree, the contract is right until you change it.

## The seven roles

The profile maps each role to a file. A project doesn't need all of them.

| Role | Answers | Typical file |
| --- | --- | --- |
| `brief` | What is the product, for whom, and what is out of scope? | `docs/brief.md` |
| `user_journey` | What do people do with it, step by step? | `docs/journeys.md` |
| `customer_journey` | What does the wider experience look like, before and after the product? | Your choice |
| `system_design` | How do the main parts work together? | Your choice |
| `architecture` | What are the components, technology set, security and production requirements? | `docs/architecture.md` |
| `adr_dir` | Which decisions were made, and why? | `docs/adr/` |
| `roadmap` | What comes in which order? | Your choice |

Your user guide and README are not contracts. They describe what exists, and change with ordinary pull requests.

## Which one wins

When documents say different things about the same question:

1. **Behaviour:** the journeys decide.
2. **Design:** the decision records decide, then the architecture.
3. **Size of a change:** the issue decides what is in and out.

Your project's rules files can set a different order. If the documents are silent, the agent takes the smallest option that contradicts none of them, and records it as an assumption.

## An approval is for one exact text

Approving records the document's sha256, a fingerprint of its content, and the commit you were at. Change one character and the approval no longer applies. The states you will see:

| State | Meaning |
| --- | --- |
| Approved | You approved exactly this text |
| Changed since its approval | You approved an earlier text |
| Not approved | No approval is recorded |
| Unknown | The document is missing or can't be read |

This is strict on purpose. If approvals survived edits, an agent could change a rule after you agreed to it.

## What a run does with them

A run on an issue checks each document in the issue's *Contract refs* section: before the work starts, and again before the commit. If one isn't approved at its current text, the run is blocked and offers the approval.

> [!WARNING]
> **ProdCaptain can't tell whether a contract is wise.** An incorrect document is followed as carefully as a correct one. An incomplete document makes agents choose for you. They record those choices, but only you can judge them.

## Next

[Approve Contracts](Approve-Contracts.md).
