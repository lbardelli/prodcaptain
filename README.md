<h1><img src="docs/media/brand/header.svg" alt="ProdCaptain: real software engineering with AI agents, not vibe coding"></h1>

A fully orchestrated development life cycle, with the human in the loop. ProdCaptain takes your GitHub project from idea to reviewed pull request, with Claude Code and Codex doing the work.

You decide what the product should do, approve the contracts and merge. Agents design, build and review. ProdCaptain runs every step in order, runs the checks, makes the commits and opens the pull requests.

Use it from VS Code or the command line. v1.0.1 is the current release, and the [changelog](CHANGELOG.md) says what each release changed and what is on `main`.

<p>
<a href="docs/wiki/Install-and-Update.md"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/brand/button-install-dark.svg"><img src="docs/media/brand/button-install-light.svg" alt="Install"></picture></a>
<a href="docs/wiki/Your-First-Run.md"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/brand/button-first-run-dark.svg"><img src="docs/media/brand/button-first-run-light.svg" alt="Your first run"></picture></a>
<a href="https://github.com/lbardelli/prodcaptain/wiki"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/brand/button-docs-dark.svg"><img src="docs/media/brand/button-docs-light.svg" alt="Documentation"></picture></a>
<a href="docs/wiki/Known-Limitations.md"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/brand/button-limits-dark.svg"><img src="docs/media/brand/button-limits-light.svg" alt="Known limitations"></picture></a>
</p>

[![Journeys, contracts, issues, checks and review run in order, and you approve, merge and release](docs/media/videos/overview.gif)](docs/media/videos/overview.mp4)

_The clips are recreations: ProdCaptain's real program and screens on a demo project, with scripted agents and a simulated GitHub. Select one for the version with sound._

## How it works

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/brand/lifecycle-dark.svg"><img src="docs/media/brand/lifecycle-light.svg" alt="ProdCaptain and its agents map the journeys and design the system with you, plan, publish issues, build, check and review. You approve the contracts, merge and release."></picture>

Blue is ProdCaptain working. Amber is your turn.

By default, nothing is merged without you. If a rule can't be met, the run stops and tells you why. [The methodology](docs/wiki/The-Methodology.md)

## Start from where you are

[![A new project goes from an interview to its first issues, and an existing one from its code to approved contracts](docs/media/videos/onboarding.gif)](docs/media/videos/onboarding.mp4)

- **A new idea.** ProdCaptain interviews you, helps you write the brief, journeys and architecture, and publishes your first backlog. [Start a new project](docs/wiki/Start-a-New-Project.md)
- **A project already under way.** It studies your code, issues and releases, then asks about the intent that code can't show. [Onboard an existing project](docs/wiki/Onboard-an-Existing-Project.md)

## Highlights

### The user journey comes first

[![The journey builder asks one question at a time and draws the journey, which then becomes a contract](docs/media/videos/journeys.gif)](docs/media/videos/journeys.mp4)

**For designers as much as developers.** You describe what people want to do and what can go wrong. The journey builder asks one question at a time and draws the journey as you answer. No code needed. The approved journey then decides how the product behaves, and every planned issue cites it. [Why you write the journeys](docs/wiki/Why-You-Write-the-Journeys.md)

### System design and architecture: built to scale or kept small

[![Two designs are compared, one is chosen and recorded, and runs that go outside it stop](docs/media/videos/complexity.gif)](docs/media/videos/complexity.mp4)

**ProdCaptain helps you choose the best technologies for your product, and writes down the reasons.** The architecture workflow designs the system behind the screens with you. You say how much it must handle, and how reliable it must be. The workflow researches your code and the providers' limits, compares options, and leans towards the simplest one that meets those numbers. You choose.

You end up with a design that agents build from. For example, for a tool-lending app:

| The design covers | Example |
| --- | --- |
| **Capacity and reliability**, as numbers with a test for each | 500 loans a day, pages in under 1 second, proven by a load test |
| **The parts of the system**, with what each does and how it recovers | Web app, database and a daily reminder job that sends what it missed |
| **The technology**, with the reason for each choice | One SQLite database, because one neighbourhood fits in it |
| **The limits**, and where growth will hurt first | The email provider's daily quota |
| **The decisions**, with the options you turned down | "Reminders run in the app", not in a separate queue |

You approve the architecture and its decisions before the work is planned. When the product outgrows one, run the workflow again and replace it.

Between designs, complexity has to earn its place. Small changes skip the design phase, an agent must stop if it needs a technology you haven't approved, and review looks for overengineering. [The architecture workflow and the shorter paths](docs/wiki/Choose-a-Design-Path.md)

### Contracts keep the product in shape

[![A contract changes, the run that relies on it waits, and continues once the new text is approved](docs/media/videos/contracts.gif)](docs/media/videos/contracts.mp4)

Your journeys, architecture and decision records are contracts. Agents work from them, and only you can approve them. The product grows by decisions you made, not by what each prompt happened to add. [What contracts are](docs/wiki/What-Contracts-Are.md)

### Issues with a real project structure

[![A plan becomes GitHub issues on a project board, and ProdCaptain delivers the one marked Ready](docs/media/videos/issues.gif)](docs/media/videos/issues.mp4)

A reviewed plan becomes GitHub issues with acceptance criteria, dependencies, milestones and a place on your GitHub Project. Deliver one, or run a whole milestone one issue at a time. [Publish the backlog](docs/wiki/Publish-the-Backlog.md)

### Reviews that get challenged, by more than one AI

[![Three review findings are challenged, one is accepted and fixed, and two are rejected](docs/media/videos/review.gif)](docs/media/videos/review.mp4)

Don't want to trust Claude alone? Let ChatGPT review the code. By default, Claude Code writes and Codex, OpenAI's coding agent, reviews. A challenger then accepts or rejects each finding, only the accepted ones are fixed, and a verifier checks each fix. You can choose the tool and model for each role. [Independent review](docs/wiki/Independent-Review.md) · [Roles and models](docs/wiki/Roles-and-Models.md)

### Security from scratch

[![A leaked key and an unauthorised commit each stop a run, and a table shows what each role can reach](docs/media/videos/security.gif)](docs/media/videos/security.mp4)

Setup turns each security gap it finds into a numbered requirement, and a review finding that cites one can't be waved away. Your project's checks run in a macOS sandbox, and ProdCaptain scans for secrets before each commit it makes.

One limit to know: agents that edit code run under your macOS account, and ProdCaptain doesn't stop them from reading your credentials. [Security model](docs/wiki/Security-Model.md)

### Budget control

[![43 of 49 steps in a delivery run without a model, and a run stops when its repair budget is spent](docs/media/videos/budget.gif)](docs/media/videos/budget.mp4)

Git, your checks and the secret scan run on your Mac without a model, so they use no tokens. You set how many times a run may repeat repairs, review fixes and research. When a budget runs out, the run stops and shows what is still open. Budgets limit repetition, not money or tokens. Runs use your subscriptions, and API billing is refused unless you allow it. [Budgets](docs/wiki/Budgets.md)

## Roadmap

| | Command line | VS Code extension |
| --- | --- | --- |
| **Mac** (Apple silicon) | Available | Available |
| **Linux** | Planned | Planned |

Also planned:

- full Google Gemini integration;
- a desktop version for several platforms.
- A full Design GUI system for a governed set of reusable UI components, design tokens (like colors, spacing, and typography), UX patterns, code packages, and documentation that keeps digital products consistent across teams and platforms

## Get started

You need a Mac with Apple silicon, git, the GitHub CLI, a Claude subscription and a ChatGPT plan that includes Codex. VS Code is optional.

1. [Install the signed release](docs/wiki/Install-and-Update.md).
2. Run `prodcaptain doctor` to [check your setup](docs/wiki/Check-Your-Setup.md).
3. [Start a new project or bring an existing one](docs/wiki/New-or-Existing-Project.md).

To work on ProdCaptain itself, see [CONTRIBUTING.md](CONTRIBUTING.md). Everyone who takes part follows the [code of conduct](CODE_OF_CONDUCT.md). [docs/README.md](docs/README.md) says which document answers which question.

## License

ProdCaptain is under the [Apache License 2.0](LICENSE). [NOTICE](NOTICE) names its owner. The licence doesn't cover the ProdCaptain name.

ProdCaptain includes MIT-licensed code from an upstream workflow engine. Its notice, which names the source, is kept in `internal/engine/NOTICE`, and the licence is repeated in each absorbed package's `doc.go` (ADR-001).
