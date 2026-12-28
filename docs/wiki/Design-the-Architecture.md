<img src="images/idea-to-backlog.png" alt="Idea to backlog. Research, design and a reviewed plan, before any issue is published." width="880">

# Design the Architecture

[Home](Home.md) › Idea to backlog

**ProdCaptain helps you choose the best technologies for your product, and writes down the reasons.**

A new service, a database or an outside provider is expensive to undo. So you compare the options before any code exists, and you decide whether to build for scale or keep it small.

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

**Example.** A tool-lending app must handle 500 loans a day, with pages in under 1 second. One application with one database is easily enough, so the designer should advise against a queue or separate services. If you expect a thousand times that, say so: the same screens would then need another design.

> [!NOTE]
> Simple doesn't mean unfinished. Every option has to meet all the production requirements in scope. What differs is the number of parts.

## Capacity and other production requirements

A target such as "fast" can't be designed for. So each requirement gets a number, and the number is followed through:

| Step | What happens to it |
| --- | --- |
| **The brief** | A new project's interview asks what capacity, performance and availability the product must hold. Each answer is a threshold you can measure, "doesn't apply" with your reason, or an open question that blocks the release. A feature's brief takes over the ones it affects |
| **The architecture** | A table gives each requirement its threshold, how the design meets it, and how that will be verified. Scaling bottlenecks are listed with the risks |
| **The plan** | It becomes a numbered production criterion, with an owner and a time. See [Plans and Plan Review](Plans-and-Plan-Review.md) |
| **The release** | You check that it is met on the release candidate before you approve. See [Release Your Product](Release-Your-Product.md) |

> [!IMPORTANT]
> This isn't a capacity plan. ProdCaptain doesn't forecast growth or work out server sizes. The expected load comes from you, and only a test shows whether the product carries it.

## What you get

- **A solution architecture document**: the options and why each was rejected or chosen, each part with its responsibility, failure behavior and recovery, the technologies with a reason for each, the limits of outside providers, and how each production requirement is met.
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
