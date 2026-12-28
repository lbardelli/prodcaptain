<img src="images/workflows.png" alt="Workflows. Every workflow, when to use it, and when not to." width="880">

# Setup and Journey Workflows

[Home](Home.md) › Workflows

Three workflows that establish what the product is. Two more, *Approve contract documents* and *Save the contracts*, are offered to you when they are needed.

## New project

`project-inception` · step by step in [Start a New Project](Start-a-New-Project.md)

| | |
| --- | --- |
| **Solves** | An idea reaches code before anyone agrees what it is |
| **Use it when** | Nothing is built, and there is no delivery history |
| **Don't use it when** | There is code, a backlog or a release. Onboard it instead |
| **You need** | A checkout with a commit, `origin` on GitHub, no profile. `nothing_built_yet=confirmed` |
| **What it does** | Interviews you, researches, designs, sets a security baseline, writes journeys and contracts, plans, and publishes the first issues |
| **It needs you** | For the brief, architecture, security, journeys, contract text, **one approval**, the plan, and the checks |
| **You get** | Contract documents, a reviewed plan, issues on GitHub, an active profile |
| **Risks and limits** | Issues are published without another pause once the plan's review passes. The documents stay uncommitted until you save them |
| **Next** | **Save the contracts**, merge, then [Develop an Issue](Develop-an-Issue.md) |

## Onboard existing project

`onboard-project` · step by step in [Onboard an Existing Project](Onboard-an-Existing-Project.md)

| | |
| --- | --- |
| **Solves** | Agents work on a project whose rules exist only in people's heads |
| **Use it when** | The project has code, history or a backlog. Also to reassess an active project |
| **Don't use it when** | Nothing is built, or one document is out of date |
| **You need** | The base branch checked out at `origin`'s revision, with no uncommitted changes |
| **What it does** | Gathers evidence from code and GitHub, scans for secrets, assesses, drafts the missing contracts, and activates the profile |
| **It needs you** | To correct the assessment, confirm the checks, answer security and journey questions, **approve the contracts**, and pick the first goal or issue |
| **You get** | An assessment, approved contracts, an active profile and a starting point |
| **Risks and limits** | Moving the checkout during the run can end it. The assessment is one reading of the evidence, so correct it |
| **Next** | **Save the contracts**, merge, then the goal or issue you picked |

## Map user journeys

`journey-builder` · step by step in [Use the Journey Builder](Use-the-Journey-Builder.md)

| | |
| --- | --- |
| **Solves** | Nobody has written down who uses the product and what success means |
| **Use it when** | The journeys are missing, incomplete or need new ones |
| **Don't use it when** | You are changing a journey *because* you will build something. Use [Plan a New Feature](Plan-a-New-Feature.md) |
| **You need** | An active profile that maps a `user_journey` document, and a clean checkout |
| **What it does** | Asks one question at a time, draws the journeys, and reports what isn't covered |
| **It needs you** | For every answer, for **the approval**, and to merge |
| **You get** | A journeys document with stable IDs, and a pull request |
| **Risks and limits** | Up to 200 questions. Suggestions are proposals: accept only what you believe. The profile's checks must pass before the pull request opens |
| **Next** | Merge, then [Plan a New Feature](Plan-a-New-Feature.md) |

## Offered when needed

**Approve contract documents** (`approve-contracts`) opens the contracts gate for documents outside a setup or design. You start it from the Contracts or Journeys screen, from a blocked run, or from a milestone run's **Approve and merge**. See [Approve Contracts](Approve-Contracts.md).

**Save the contracts** (`save-contracts`) appears when a setup run completes. It puts exactly the files that run wrote on one branch, scans them for secrets, and opens a pull request. It doesn't run your other checks, because it saves documents only.

## Next

[Design and Backlog Workflows](Design-and-Backlog-Workflows.md).
