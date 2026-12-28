<img src="images/understand.png" alt="Understand. What ProdCaptain does, why it works this way, and what stays yours." width="880">

# The Methodology

[Home](Home.md) › Understand

ProdCaptain follows one idea: **agree on what is true before writing code, then hold every later step to it.** Mistakes in intent are cheap to fix in a document and expensive to fix in code, so the process puts your attention at the start.

## The lifecycle

```mermaid
flowchart TD
  setup["Set up the project<br/>New project or Onboard existing project"]
  journeys["Write the user journeys"]
  gate{"You approve<br/>the contract documents"}
  idea["Plan a new feature"]
  path{"How much design?"}
  design["Research, design and<br/>contract updates"]
  plan["Plan, then<br/>independent review"]
  backlog["Issues on GitHub"]
  deliver["Develop an issue<br/>or Deliver milestone"]
  review["Independent review,<br/>fixes and readiness"]
  merge{"You merge"}
  release{"You approve the release"}
  upkeep["Doc triage, Audit tests,<br/>reassessment"]

  setup --> journeys --> gate
  gate -->|"setup"| idea
  idea --> path
  path -->|"small"| backlog
  path -->|"standard or architecture"| design
  design --> gate
  gate -->|"design"| plan --> backlog
  backlog --> deliver --> review --> merge
  merge --> release
  merge --> upkeep
  upkeep --> idea

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef you fill:#FFB224,stroke:#E0A62E,color:#1A1200
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  class journeys,gate,merge,release you
  class setup,idea,design,plan,backlog,deliver,review,upkeep work
  class path calm
```

**Blue:** ProdCaptain and its agents work. **Amber:** your turn. Pale: everything else.

Diamonds are decisions. You own three of them: approving the contract documents, merging, and approving a release. The fourth, how much design a change needs, is recommended by an agent, and you can preset it.

The drawing leaves out one thing: a new project also plans and publishes its first backlog as part of its setup.

## The five principles

**1. Documents decide.** Journeys, architecture and decision records are *contract documents*. Agents follow them before they follow the wording of an issue. See [What Contracts Are](What-Contracts-Are.md).

**2. One approval gate.** ProdCaptain asks for formal approval in one kind of place only: the contracts gate. The other prompts you see are questions, not approvals. See [Approve Contracts](Approve-Contracts.md).

**3. The writer never certifies its own work.** Checks are run by ProdCaptain, not trusted from the agent's report. Review is done in a new, read-only session. See [Independent Review](Independent-Review.md).

**4. Writes happen once.** ProdCaptain looks for what already exists before it commits, pushes, or creates an issue. Resuming doesn't duplicate it. See [Recover a Run](Recover-a-Run.md).

**5. Stop and say so.** When a rule can't be met, the run stops with a reason and a next action. It doesn't guess its way past the problem.

## Which workflow does what

| Stage | Workflows you start |
| --- | --- |
| Set up | New project, Onboard existing project |
| Define | Map user journeys |
| Design and plan | Plan a new feature, Turn a plan into issues |
| Deliver | Develop an issue, Deliver milestone, Review a pull request |
| Maintain | Doc triage, Audit tests |
| Any time | Run one skill |

Five more workflows run inside these or are offered by a button when a run needs them: standard design, architecture design, the review cycle, Approve contract documents, and Save the contracts. You never have to choose them from a list.

## Next

See how the parts relate in [How the Pieces Fit](How-the-Pieces-Fit.md), or pick a workflow in [Choose a Workflow](Choose-a-Workflow.md).
