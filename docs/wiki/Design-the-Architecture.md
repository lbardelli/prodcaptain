<img src="images/idea-to-backlog.png" alt="Idea to backlog. Research, design and a reviewed plan, before any issue is published." width="880">

# Design the Architecture

[Home](Home.md) › Idea to backlog

Some decisions are expensive to undo: a new service, a database, an outside provider. ProdCaptain helps you compare the options before any code exists. **You choose whether to build for scale or keep it small.** It records why.

## When you go through it

| Situation | How it starts |
| --- | --- |
| **A new project** | It is step 4 of [Start a New Project](Start-a-New-Project.md) |
| **A feature that needs a new service, data store, integration, trust boundary or technology** | [Plan a New Feature](Plan-a-New-Feature.md) recommends the architecture path by itself |
| **You already know it needs design** | Start *Plan a new feature* with `path` set to `architecture` |

```sh
prodcaptain run feature-intake goal="Let customers import a year of invoices at once" path=architecture
```

In VS Code: **Start a run**, **Plan a new feature**, then set `path` to `architecture`.

A smaller change doesn't need this. See [Choose a Design Path](Choose-a-Design-Path.md).

## What happens

This is the architecture path of *Plan a new feature*, after its brief:

```mermaid
flowchart TD
  research["Research the code"]
  options["Designer compares<br/>the options with you"]
  choose["You choose one"]
  contracts["Contract updates and<br/>decision records with you"]
  gate{"You approve<br/>the contracts"}
  plan["Plan, then independent review"]
  issues["Issues published"]

  research --> options --> choose --> contracts --> gate --> plan --> issues

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  class research,options,plan,issues work
  class choose,contracts,gate you
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn.

The designer reads your code and journeys first, and looks up the limits and prices of outside services when the design depends on them. Then you talk it through. In VS Code its questions show on the run's screen. At the command line, the run waits for `prodcaptain resume <run> --attach`.

## Built to scale, or kept small

For each option, the designer looks at how hard it is to build and to run, how you would find and recover from a failure, what it costs, how tied you are to a provider, and whether it carries the load you expect.

It leans toward the simplest option that works, and has to say why simpler ones fail when it recommends a complex one. It can't know your plans, so bring them:

| Tell it | Because it decides |
| --- | --- |
| How many users or records you expect, and by when | Whether a simple design is enough |
| What a bad hour costs you | How much recovery is worth building |
| What you can spend each month | Which services are possible |
| Who will run it | How many moving parts are reasonable |

**Example.** An import of 5,000 invoices takes four minutes. Option A runs it in the app you have and shows progress. Option B adds a queue and a separate worker. With 20 customers and one developer, A is enough. With 2,000 customers importing on the first of the month, B earns its cost. The code looks the same in both cases, so only you can say which one it is.

> [!NOTE]
> Simple doesn't mean unfinished. Every option has to meet all the production requirements in scope. What differs is the number of parts.

## What you get

- **A solution architecture document**: the options, the choice, the parts and what each one does, the technologies, and how each production requirement is met.
- **Decision records (ADRs)**, one for each decision you agree to. The designer proposes them, and they are written during the contract updates.
- **An updated technology set.** A delivery that needs a technology outside it stops and asks for a design decision. See [Technology Set and Security Baseline](Technology-Set-and-Security-Baseline.md).

You approve the changed contract documents and decision records together, once. Issues follow without another pause after the plan's review passes. Nothing is committed for you, so commit the documents yourself. After a new project's setup, use **Save the contracts** instead.

## Before you approve

- [ ] You can say in one sentence why the other options lost
- [ ] The expected load is a number, and you believe it
- [ ] Every new technology has an owner and a reason
- [ ] You know what happens when each new part fails

## When a decision no longer fits

Run the architecture path again. An accepted decision record isn't edited: a new one replaces it, so the reason for the change stays readable.

## Next

[Approve Contracts](Approve-Contracts.md), then [Plans and Plan Review](Plans-and-Plan-Review.md).
