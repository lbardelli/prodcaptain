# ProdCaptain

**Real software engineering with AI agents, not vibe coding.**

A fully orchestrated development life cycle, with the human in the loop. ProdCaptain takes your GitHub project from idea to reviewed pull request, with Claude Code and Codex doing the work.

You decide what the product should do, approve the contracts and merge. Agents design, build and review. ProdCaptain runs every step in order, runs the checks, makes the commits and opens the pull requests.

Use it from VS Code or the command line.

[Install](docs/wiki/Install-and-Update.md) · [Your first run](docs/wiki/Your-First-Run.md) · [Documentation](https://github.com/lbardelli/prodcaptain/wiki) · [Known limitations](docs/wiki/Known-Limitations.md)

[![An idea becomes an approved contract, an issue, a reviewed change and a pull request](docs/videos/overview.gif)](docs/videos/overview.mp4)

_The clips are recreations: ProdCaptain's real program and screens on a demo project, with scripted agents and a simulated GitHub. Select one for the version with sound._

## How it works

```mermaid
flowchart LR
  define["Write the<br/>user journeys"] --> approve{"You approve<br/>the contracts"}
  approve --> plan["Plan, then<br/>review the plan"] --> issues["GitHub issues"]
  issues --> build["Build<br/>and check"] --> review["Review, challenge,<br/>fix, verify"] --> merge{"You merge"}
```

By default, nothing is merged without you. If a rule can't be met, the run stops and tells you why. [The methodology](docs/wiki/The-Methodology.md)

## Start from where you are

- **A new idea.** ProdCaptain interviews you, helps you write the brief, journeys and architecture, and publishes your first backlog. [Start a new project](docs/wiki/Start-a-New-Project.md)
- **A project already under way.** It studies your code, issues and releases, then asks about the intent that code can't show. [Onboard an existing project](docs/wiki/Onboard-an-Existing-Project.md)

## Highlights

### The user journey comes first

<!-- video: journeys -->

**For designers as much as developers.** You describe what people want to do and what can go wrong. The journey builder asks one question at a time and draws the journey as you answer. No code needed. The approved journey then decides how the product behaves, and every planned issue cites it. [Why you write the journeys](docs/wiki/Why-You-Write-the-Journeys.md)

### Built to scale or kept small: you choose

[![A run stops at a technology outside the architecture](docs/videos/complexity.gif)](docs/videos/complexity.mp4)

For a change that needs new architecture, the design workflow researches your code, compares options for your expected load, cost and effort, and leans towards the simplest one that works. You choose, and each decision you agree to is recorded.

After that, complexity has to earn its place. Small changes skip the design phase, an agent must stop if it needs a technology you haven't approved, and review looks for overengineering. [Choose a design path](docs/wiki/Choose-a-Design-Path.md)

### Contracts keep the product in shape

[![A contract changes, and the run that relies on it waits for approval](docs/videos/contracts.gif)](docs/videos/contracts.mp4)

Your journeys, architecture and decision records are contracts. Agents work from them, and only you can approve them. The product grows by decisions you made, not by what each prompt happened to add. [What contracts are](docs/wiki/What-Contracts-Are.md)

### Issues with a real project structure

[![A plan becomes three GitHub issues, and a milestone run delivers the first](docs/videos/issues.gif)](docs/videos/issues.mp4)

A reviewed plan becomes GitHub issues with acceptance criteria, dependencies, milestones and a place on your GitHub Project. Deliver one, or run a whole milestone one issue at a time. [Publish the backlog](docs/wiki/Publish-the-Backlog.md)

### Reviews that get challenged, by more than one AI

[![Three findings are challenged, one is fixed, two are rejected](docs/videos/review.gif)](docs/videos/review.mp4)

Don't want to trust Claude alone? Let ChatGPT review the code. By default, Claude Code writes and Codex, OpenAI's coding agent, reviews. A challenger then accepts or rejects each finding, only the accepted ones are fixed, and a verifier checks each fix. You can choose the tool and model for each role. [Independent review](docs/wiki/Independent-Review.md) · [Roles and models](docs/wiki/Roles-and-Models.md)

### Security from scratch

[![A leaked key and an unauthorised commit each stop a run](docs/videos/security.gif)](docs/videos/security.mp4)

Setup turns each security gap it finds into a numbered requirement, and a review finding that cites one can't be waved away. Your project's checks run in a macOS sandbox, and ProdCaptain scans for secrets before each commit it makes.

One limit to know: agents that edit code run under your macOS account, and ProdCaptain doesn't stop them from reading your credentials. [Security model](docs/wiki/Security-Model.md)

### Budget control

You set how many times a run may repeat repairs, review fixes and research. When a budget runs out, the run stops and shows what is still open. Budgets limit repetition, not money or tokens. Runs use your subscriptions, and API billing is refused unless you allow it. [Budgets](docs/wiki/Budgets.md)

## Roadmap

| | Command line | VS Code extension |
| --- | --- | --- |
| **Mac** (Apple silicon) | Available | Available |
| **Linux** | Planned | Planned |

Also planned:

- full Google Gemini integration;
- a desktop version for several platforms.

## Get started

You need a Mac with Apple silicon, git, the GitHub CLI, a Claude subscription and a ChatGPT plan that includes Codex. VS Code is optional.

1. [Install the signed release](docs/wiki/Install-and-Update.md).
2. Run `prodcaptain doctor` to [check your setup](docs/wiki/Check-Your-Setup.md).
3. [Start a new project or bring an existing one](docs/wiki/New-or-Existing-Project.md).

To work on ProdCaptain itself, see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

This is a private repository. ProdCaptain includes MIT-licensed code from an upstream workflow engine. Its notice, which names the source, is kept in `internal/engine/NOTICE`, and the licence is repeated in each absorbed package's `doc.go` (ADR-001).
