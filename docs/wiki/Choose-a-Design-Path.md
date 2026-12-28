<img src="images/idea-to-backlog.png" alt="Idea to backlog. Research, design and a reviewed plan, before any issue is published." width="880">

# Choose a Design Path

[Home](Home.md) › Idea to backlog

Not every change deserves the same design. The path decides how much thinking happens before code, and whether you must approve anything.

```mermaid
flowchart TD
  brief["Feature brief"]
  block{"Questions that block<br/>the decision?"}
  research["Research pass"]
  worth{"Worth doing now?"}
  bound{"New boundary, integration<br/>or technology?"}
  journey{"Does a journey change,<br/>or is it more than small?"}
  stop["Stop<br/>nothing published"]
  arch["Architecture<br/>solution design with you"]
  std["Standard design"]
  direct["Direct<br/>one issue"]
  contracts["Contract updates with you"]
  gate{"You approve<br/>the contracts"}
  plan["Plan, then independent review"]
  issues["Issues published"]

  brief --> block
  block -->|"yes, budget left"| research --> brief
  block -->|"no"| worth
  worth -->|"no"| stop
  worth -->|"yes"| bound
  bound -->|"yes"| arch
  bound -->|"no"| journey
  journey -->|"yes"| std
  journey -->|"no"| direct
  arch --> contracts
  std --> contracts
  contracts --> gate --> plan --> issues
  direct --> issues

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  classDef stop fill:#A81E26,stroke:#A81E26,color:#FFFFFF
  class gate,contracts,arch you
  class research,std,direct,plan,issues work
  class stop stop
  class brief,block,worth,bound,journey calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. **Red:** stopped, blocked or ended. Pale: everything else.

Both design paths begin with a research pass on the code, which the drawing leaves out.

| Path | When | What you do | What you get |
| --- | --- | --- | --- |
| **Direct** | Small, with no effect on journeys or architecture | Nothing | One issue |
| **Standard design** | A journey changes, within today's architecture. Or the work is more than small | Contract text, approval, plan | A plan and its issues |
| **[Architecture](Design-the-Architecture.md)** | A new service, data store, integration, trust boundary or technology | The same, plus choosing the solution | Also a solution architecture and decision records |
| **Stop** | Unclear value, superseded, or against the roadmap | Decide whether you agree | A brief that says why |

## Why the levels differ

The cost of being wrong differs. A direct change can be reverted in one commit. A journey change alters a promise to users, so you approve it. A new service brings hosting, security, cost and data that are hard to remove, so options are compared before one is chosen.

## Direct doesn't mean unchecked

The issue still needs acceptance criteria, and its delivery is checked and reviewed. What it skips is contract approval and a plan, because nothing in the contracts changes.

## Override the recommendation

Set `path` when you start: `architecture`, `standard_design`, `direct` or `stop`. The default, `auto`, follows the recommendation.

- **Going up a level is safe.** It costs time.
- **Going down is risky.** Forcing `direct` on a change that alters a journey publishes an issue that contradicts your documents, or stops because the brief has no acceptance criteria.

If you disagree with a recommendation, first read its rationale in the brief. It names the rule and the change that triggered it. Often the goal says more than you meant.

## What is written on a design path

| File | Holds |
| --- | --- |
| `<slug>.brief.md` | The feature brief |
| `<date>-<slug>-design.md` | Research on the code |
| `<date>-<slug>-solution-architecture.md` | Options, choice and proposed decision records. Architecture path only |
| The contract documents and new ADRs | The changes you approve |
| `<slug>.contracts.md` | What changed in the contracts, and why |
| `<slug>.contracts.json` | The exact revisions you approved |
| `<date>-<slug>.md` and `.review.md` | The plan and its review |

An **ADR**, or architecture decision record, keeps one decision with its context and consequences. It is a contract too: later work must follow it, or replace it with a new one.

## Next

On the architecture path, [Design the Architecture](Design-the-Architecture.md). Otherwise [Approve Contracts](Approve-Contracts.md), then [Plans and Plan Review](Plans-and-Plan-Review.md).
