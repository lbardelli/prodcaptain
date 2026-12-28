# ProdCaptain

ProdCaptain runs an engineering process on GitHub projects with Claude Code and Codex. It takes a project from setup through design, backlog, delivery, review and recovery. You approve what the product should do. Agents do the work within it, and ProdCaptain makes every commit, push, pull request and issue itself.

It is one Go binary, `prodcaptain`, with a thin VS Code extension. Everything the extension does is a `prodcaptain` command.

> [!IMPORTANT]
> **v1.0.0** is the current release. [Install and Update](docs/wiki/Install-and-Update.md) covers the signed release and the source build.

## Documentation

**[Start here: ProdCaptain documentation](docs/wiki/Home.md)**

| I want to… | Read |
| --- | --- |
| Install it | [Install and Update](docs/wiki/Install-and-Update.md) |
| Understand the process | [The Methodology](docs/wiki/The-Methodology.md) |
| Choose a workflow | [Choose a Workflow](docs/wiki/Choose-a-Workflow.md) |
| Fix a stuck run | [Recover a Run](docs/wiki/Recover-a-Run.md) |
| Know what it can't do | [Known Limitations](docs/wiki/Known-Limitations.md) |

[docs/user-guide.md](docs/user-guide.md) is the detailed guide that releases are tested against. Where it and the documentation pages disagree, the guide is right.

## Requirements

- a Mac with Apple silicon, the only supported platform;
- git, and the GitHub CLI `gh`;
- a Claude subscription, and a ChatGPT plan that includes Codex;
- VS Code 1.100 or later, for the extension.

## Developer setup

You also need Go 1.27.5 and Node.js 24 with npm, from the official macOS installer at nodejs.org. `go.mod` pins the toolchain, so an older Go from 1.21 on downloads it. From the checkout:

```sh
go mod download && npm --prefix vscode ci    # deps
go vet ./...                                 # go-vet
go test ./...                                # go-test, formatting and the dependency allowlist included
go tool govulncheck ./...                    # govulncheck
go run ./cmd/prodcaptain doctor --leak-check    # leak-check
npm --prefix vscode test                     # vscode-test: the extension's tests and its packaging
go run ./cmd/prodcaptain secret-scan            # the secret scan, with nothing staged
```

`npm --prefix vscode test` builds `prodcaptain` from the checkout and downloads VS Code 1.100.0 into `vscode/.vscode-test/` the first time.

These are the project's required checks. Each pull request must pass them, and the secret scan, on its head. There is no hosted CI ([ADR-010](docs/adr/ADR-010-local-release-and-ssh-signing.md)).

- **The dependency allowlist.** `TestDependencyAllowlist` keeps the binary, the tests and `go.mod` to the modules listed in [architecture, Repository and package layout](docs/architecture.md#repository-and-package-layout). `govulncheck` and `deadcode` are pinned as `go tool`s in `go.mod`, and stay out of the binary.
- **The leak check.** It searches `skills workflows schemas cmd internal tools vscode testdata`, ignoring case, for terms that name a real project ([ADR-012](docs/adr/ADR-012-leak-check-product-vocabulary.md)). The terms come from every profile in `$PRODCAPTAIN_HOME/projects/` (default `~/.prodcaptain`) and `~/.factory/projects/`, and from a `leak-terms.txt` in either folder. ProdCaptain's own name is left out, and the report says so. The check passes only after a scan with at least one term.

Building and installing the binary are in the [user guide](docs/user-guide.md#building-and-installing-from-source).

## Contracts and design

The contract documents decide. Where another document disagrees with them, they win.

| Document | What it holds |
| --- | --- |
| [docs/brief.md](docs/brief.md) | The product brief: problem, personas, goals, scope and success measures |
| [docs/journeys.md](docs/journeys.md) | The user journeys and their step IDs (contract) |
| [docs/architecture.md](docs/architecture.md) | The architecture, technology set, production requirements and security (contract) |
| [docs/adr/](docs/adr/) | Architecture decision records (contract) |
| [docs/plans/2026-12-14-prodcaptain-release-1.md](docs/plans/2026-12-14-prodcaptain-release-1.md) | The Release 1 plan. Progress is in its [milestones](https://github.com/lbardelli/prodcaptain/milestones) and the [ProdCaptain project](https://github.com/users/lbardelli/projects/10) |
| [docs/2026-12-14-prodcaptain-solution-architecture.md](docs/2026-12-14-prodcaptain-solution-architecture.md) | The research and the alternatives. Parts predate later decisions |
| [docs/2026-12-14-security.md](docs/2026-12-14-security.md) | The security baseline |
| [docs/factory-workflow.md](docs/factory-workflow.md) | How ProdCaptain was built up to v1.0.0 |
| [docs/project-shape.md](docs/project-shape.md) | Repository and GitHub project structure, as recommended before the build |
| [docs/imports.md](docs/imports.md) | Where each imported file came from |
| [docs/PROJECT_OVERVIEW.md](docs/PROJECT_OVERVIEW.md) | The original project overview |
| [docs/research/](docs/research/) | Research, test audits and the qualification record |

## License

This is a private repository. ProdCaptain includes MIT-licensed code from an upstream workflow engine. Its notice, which names the source, is kept in `internal/engine/NOTICE`, and the licence is repeated in each absorbed package's `doc.go` (ADR-001).
