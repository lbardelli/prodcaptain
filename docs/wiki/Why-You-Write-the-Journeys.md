<img src="images/journeys.png" alt="Journeys. Say who uses the product, what they want, and what can go wrong." width="880">

# Why You Write the Journeys

[Home](Home.md) › Journeys

A journey describes one thing a person wants to do with your product: what starts it, each step, the decisions, what can go wrong, and how they know it worked.

**Journeys are the base of the whole process.** They aren't a formality to get past during setup. When documents disagree, journeys decide how the product behaves. Architecture decides how it is built, and an issue only decides the size of one change.

## Why an agent can't write them for you

An agent can read your code and describe what it does. It can't know:

- **who the product is for**, and which of them matters most;
- **what they are trying to achieve**, which is often not what the screen says;
- **which failures are acceptable**, and which would lose a customer;
- **what you have decided not to do**.

ProdCaptain's journey builder helps you phrase answers and suggests options. It is instructed never to add a person, goal or step you didn't give, and a suggestion enters the document only when you pick it.

> [!CAUTION]
> The dangerous journey isn't the missing one. It is the plausible one nobody checked. Agents treat an approved journey as fact. If you accept a suggestion you don't believe, the product will be built, tested and reviewed to match it.

## What a journey influences

| Later step | How it uses the journey |
| --- | --- |
| **Architecture** | Components exist to support the steps |
| **Choosing a design path** | A change to a journey rules out the short path. It needs a design and your approval |
| **Planning** | Each increment names the journey steps it delivers |
| **Acceptance criteria** | Each issue must cite a journey or step. Publishing refuses one that doesn't, when the profile maps a journeys document |
| **Implementation** | The agent must stop on work that contradicts a cited step |
| **Tests** | Success conditions and failures become things to test |
| **Review** | A finding backed by a journey step is always to be accepted |

## The parts, and why each is asked

| Part | The question behind it | Weak answer | Useful answer |
| --- | --- | --- | --- |
| **Persona** | Who, in what situation? | "Users" | "Borrower: a neighbour who needs a tool for a weekend" |
| **Goal** | What do they want done? | "Use the returns page" | "Return a borrowed item" |
| **Trigger** | What makes them start? | "They click Return" | "The loan ends today, or they are finished early" |
| **Steps** | What do they do, and see? | "Return is processed" | "The lender marks the item as received" |
| **Decisions** | Where can it go two ways? | "None" | "Is the item damaged?" |
| **What can go wrong** | What happens on a bad day? | "Errors are handled" | "The lender never confirms, so the loan stays open" |
| **Success** | How do they know it worked? | "The loan is updated" | "The item is available again and the borrower sees the loan closed" |

Describe what the person experiences, not the screens or tables. Then the design can change without rewriting the journey.

## How many do you need?

Start with the few journeys without which the product has no point. Five honest ones with open questions are better than twenty guessed ones. You can add more later.

## Next

[Use the Journey Builder](Use-the-Journey-Builder.md) to write them. [A Journey from Idea to Test](A-Journey-from-Idea-to-Test.md) follows one all the way to a test.
