<img src="images/workflows.png" alt="Workflows. Every workflow, when to use it, and when not to." width="880">

# Design and Backlog Workflows

[Home](Home.md) › Workflows

Two workflows that turn intent into issues. The design workflows inside *Plan a new feature* are explained in [Choose a Design Path](Choose-a-Design-Path.md) and [Design the Architecture](Design-the-Architecture.md).

## Plan a new feature

`feature-intake` · step by step in [Plan a New Feature](Plan-a-New-Feature.md)

| | |
| --- | --- |
| **Solves** | A request goes straight to code without anyone asking what it changes |
| **Use it when** | You have a goal, or an issue that needs design |
| **Don't use it when** | The issue is already clear, small and approved. Develop it |
| **You need** | An active profile with contract documents, a clean checkout, and one of `goal`, `goal-file` or `issue` |
| **What it does** | Drafts a brief from your documents, researches open questions, recommends how much design is needed, then follows that path to published issues |
| **It needs you** | On a design path: to work on the contract text, **approve it**, and work on the plan. On the architecture path, also to choose the architecture. On the direct path: nothing |
| **You get** | A feature brief, and one issue or a planned set of issues |
| **Risks and limits** | Issues are published without another pause. The brief, contracts and plan stay **uncommitted**, and you commit them |
| **Next** | Commit the documents, then [Develop an Issue](Develop-an-Issue.md) or [Deliver a Milestone](Deliver-a-Milestone.md) |

## Turn a plan into issues

`plan-to-issues` · step by step in [Publish the Backlog](Publish-the-Backlog.md)

| | |
| --- | --- |
| **Solves** | Copying a plan into GitHub by hand loses criteria and creates duplicates |
| **Use it when** | You have a plan written outside a design run, and an independent review of it that passed |
| **Don't use it when** | The plan came from *Plan a new feature*. That run publishes it for you |
| **You need** | The plan and its review, both inside the project. `plan=` and `review=` |
| **What it does** | Checks that the review matches the plan, creates missing labels and milestones, drafts the issues, validates them all, then publishes each once |
| **It needs you** | Only if it is blocked |
| **You get** | Issues with criteria, dependencies, milestones and Project placement, plus closeout and release-readiness issues |
| **Risks and limits** | It creates real issues. Undoing that means closing them by hand. Editing the plan after its review blocks publication |
| **Next** | [Deliver a Milestone](Deliver-a-Milestone.md) |

## Next

[Delivery Workflows](Delivery-Workflows.md).
