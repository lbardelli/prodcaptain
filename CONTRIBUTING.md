# Contributing

How to build and check ProdCaptain itself. To use it, start with the [README](README.md).

## Status

v1.0.1 is the current release, published on 2026-12-29 from a99c168 as a private GitHub release with its tarball, `checksums.txt` and `checksums.txt.sig`. It has no `acceptance-report.json`: by the operator's decision, acceptance wasn't run for it ([#87](https://github.com/lbardelli/prodcaptain/issues/87), [#88](https://github.com/lbardelli/prodcaptain/issues/88)). v1.0.0, of 2026-12-28, has one that passes. Install it as the user guide's [Installing from a release](docs/user-guide.md#installing-from-a-release) says. A source build is for working on ProdCaptain itself.

v1.0.1 holds the milestones "Stage 8 - v1.01" and "Stage 9 - v1.01 pt2". Among what they added:

- a round that approves a milestone's contract changes before its first issue ([#276](https://github.com/lbardelli/prodcaptain/issues/276), [#288](https://github.com/lbardelli/prodcaptain/issues/288));
- a project's own VM for checks that need containers ([#258](https://github.com/lbardelli/prodcaptain/issues/258)), and mobile checks on the iOS Simulator and the Android emulator ([#259](https://github.com/lbardelli/prodcaptain/issues/259));
- a project's own roles and budgets in Settings, and `prodcaptain profile set` ([#272](https://github.com/lbardelli/prodcaptain/issues/272));
- skipped tests, unfixed problems and criteria not confirmed, shown with each delivery ([#289](https://github.com/lbardelli/prodcaptain/issues/289)).

Stages 1 to 6 are built, and their closeouts are done. Stage 7 delivered:

- `tools/release`, which builds and publishes a release ([#78](https://github.com/lbardelli/prodcaptain/issues/78));
- `prodcaptain update` ([#79](https://github.com/lbardelli/prodcaptain/issues/79));
- `prodcaptain extension install` and `prodcaptain skills link`, which install a release's extension and link its skills ([#80](https://github.com/lbardelli/prodcaptain/issues/80));
- `prodcaptain acceptance run` and `prodcaptain acceptance verify` ([#81](https://github.com/lbardelli/prodcaptain/issues/81));
- the guide to installing from a release ([#82](https://github.com/lbardelli/prodcaptain/issues/82));
- the rename to ProdCaptain ([#238](https://github.com/lbardelli/prodcaptain/issues/238), [ADR-022](docs/adr/ADR-022-rename-to-prodcaptain.md));
- the published v1.0.0 ([#83](https://github.com/lbardelli/prodcaptain/issues/83)).

In VS Code, an interactive step asks its questions in the box ([ADR-019](docs/adr/ADR-019-interactive-steps-ask-in-the-box.md)).

What is left of Release 1 is what is still open of these: the switchover, after which ProdCaptain builds itself ([#84](https://github.com/lbardelli/prodcaptain/issues/84)); Stage 7's one closeout ([#87](https://github.com/lbardelli/prodcaptain/issues/87)), which also carries out #85 and #86; and release readiness ([#88](https://github.com/lbardelli/prodcaptain/issues/88)). Until #84 is closed, the factory skills build ProdCaptain, as [docs/factory-workflow.md](docs/factory-workflow.md) describes.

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

These are the project's required checks. Each pull request must pass them, and the secret scan, on its head. GitHub Actions runs them on each pull request too, except the leak check, which only the maintainer can run ([ADR-026](docs/adr/ADR-026-hosted-ci-and-protected-refs.md)). Its result is the check `CI result`. The first time you contribute, the maintainer approves the run before it starts.

- **The dependency allowlist.** `TestDependencyAllowlist` keeps the binary, the tests and `go.mod` to the modules listed in [architecture, Repository and package layout](docs/architecture.md#repository-and-package-layout). `govulncheck` and `deadcode` are pinned as `go tool`s in `go.mod`, and stay out of the binary.
- **The leak check.** It searches `skills workflows schemas cmd internal tools vscode testdata`, ignoring case, for terms that name a real project ([ADR-012](docs/adr/ADR-012-leak-check-product-vocabulary.md)). The terms come from every profile in `$PRODCAPTAIN_HOME/projects/` (default `~/.prodcaptain`) and `~/.factory/projects/`, and from a `leak-terms.txt` in either folder. ProdCaptain's own name is left out, and the report says so. The check passes only after a scan with at least one term.

Building and installing the binary are in the [user guide](docs/user-guide.md#building-and-installing-from-source).

## Licence of contributions

ProdCaptain is under the [Apache License 2.0](LICENSE). Before your first pull request can be merged, agree to the [Contributor License Agreement](CLA.md). You keep your copyright.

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
| [docs/factory-workflow.md](docs/factory-workflow.md) | How ProdCaptain is built until the switchover to itself ([#84](https://github.com/lbardelli/prodcaptain/issues/84)) |
| [docs/project-shape.md](docs/project-shape.md) | Repository and GitHub project structure, as recommended before the build |
| [docs/imports.md](docs/imports.md) | Where each imported file came from |
| [docs/PROJECT_OVERVIEW.md](docs/PROJECT_OVERVIEW.md) | The original project overview |
| [docs/research/](docs/research/) | Research, test audits and the qualification record |
