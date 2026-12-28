# Contributing

How to build and check ProdCaptain itself. To use it, start with the [README](README.md).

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
