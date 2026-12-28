# ProdCaptain

**Real software engineering with AI agents, not vibe coding.**

ProdCaptain runs Claude Code and Codex through a full development life cycle on your GitHub project. You decide what the product should do. Agents design, build and review it. ProdCaptain runs the checks, makes the commits and opens the pull requests.

Use it from VS Code or the command line.

[Install](docs/wiki/Install-and-Update.md) · [Your first run](docs/wiki/Your-First-Run.md) · [Documentation](https://github.com/lbardelli/prodcaptain/wiki) · [Known limitations](docs/wiki/Known-Limitations.md)

<!-- video: overview -->

## How it works

```mermaid
flowchart LR
  define["Write the<br/>user journeys"] --> approve{"You approve<br/>the contracts"}
  approve --> plan["Plan, then<br/>review the plan"] --> issues["GitHub issues"]
  issues --> build["Build<br/>and check"] --> review["Review, challenge,<br/>fix, verify"] --> merge{"You merge"}
```

By default, nothing is merged without you. If a rule can't be met, the run stops and tells you why. [The methodology](docs/wiki/The-Methodology.md)

## Highlights

### Security from scratch

<!-- video: security -->

Setup asks what you are building and turns each security gap it finds into a numbered requirement. A review finding that cites one can't be waved away. Your project's checks run in a macOS sandbox, and ProdCaptain scans for secrets before each commit it makes.

One limit to know: agents that edit code run under your macOS account, and ProdCaptain doesn't stop them from reading your credentials. [Security model](docs/wiki/Security-Model.md)

### Reviews that get challenged

<!-- video: review -->

1. A reviewer that never saw the coding session looks for problems.
2. A challenger accepts or rejects each finding.
3. Only the accepted findings are fixed, and the checks run again.
4. A verifier confirms each fix. If any is still open, the cycle repeats, up to a limit.

[Independent review](docs/wiki/Independent-Review.md)

### Contracts keep the product in shape

<!-- video: contracts -->

Your journeys, architecture and decision records are contracts. Every agent works from them, and only you can approve them. Change one character and the approval no longer applies. The product grows by decisions you made, not by what each prompt happened to add. [What contracts are](docs/wiki/What-Contracts-Are.md)

### Complexity has to earn its place

<!-- video: complexity -->

- **Small changes stay small.** They skip the design phase and become one issue.
- **New technology needs your approval.** An agent that needs a tool outside your approved set must stop.
- **Gaps get the smallest answer.** When your documents are silent, the agent is told to take the smallest option they allow and list it as an assumption.
- **Overengineering is a review finding.** The challenger also rejects suggestions that only add layers.

[Choose a design path](docs/wiki/Choose-a-Design-Path.md)

### Issues with a real project structure

<!-- video: issues -->

A reviewed plan becomes GitHub issues with acceptance criteria, dependencies, milestones and a place on your GitHub Project. Each one cites the journey steps and contracts it delivers. Deliver one issue, or let a whole milestone run one issue at a time. [Publish the backlog](docs/wiki/Publish-the-Backlog.md)

## Get started

You need a Mac with Apple silicon, git, the GitHub CLI, a Claude subscription and a ChatGPT plan that includes Codex. VS Code is optional.

1. [Install the signed release](docs/wiki/Install-and-Update.md).
2. Run `prodcaptain doctor` to [check your setup](docs/wiki/Check-Your-Setup.md).
3. [Start a new project](docs/wiki/Start-a-New-Project.md) or [bring an existing one](docs/wiki/Onboard-an-Existing-Project.md).

To work on ProdCaptain itself, see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

This is a private repository. ProdCaptain includes MIT-licensed code from an upstream workflow engine. Its notice, which names the source, is kept in `internal/engine/NOTICE`, and the licence is repeated in each absorbed package's `doc.go` (ADR-001).
