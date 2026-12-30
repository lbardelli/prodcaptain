# Contributing

Thank you for helping with ProdCaptain. This page says how to propose, build and test a change. To use ProdCaptain, start with the [README](README.md). What each release changed is in the [changelog](CHANGELOG.md).

## What help is wanted

- **Bug reports**, with the steps that show the bug. Use the [bug form](https://github.com/lbardelli/prodcaptain/issues/new?template=bug.yml).
- **Fixes** for open issues, above all those labelled [`good first issue`](https://github.com/lbardelli/prodcaptain/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).
- **Documentation**: a step that didn't work for you, or a page that is unclear or out of date.
- **Ideas**, as a [feature request](https://github.com/lbardelli/prodcaptain/issues/new?template=feature.yml).

A security problem is never an issue or a pull request: report it privately, as [SECURITY.md](SECURITY.md) says.

**Open an issue before you write code,** unless the change is a typo or a fix of a few lines. Wait for the maintainer's answer when the change:

- adds a command, an option, a workflow, a skill or a screen;
- adds a Go module or an npm package, or a language, framework, service or tool;
- changes a contract document, or needs a decision record (see [Decisions and contracts](#decisions-and-contracts));
- moves or renames files.

That way nobody spends time on a change that can't be merged.

## Where things are

| Path | What it holds |
| --- | --- |
| `cmd/prodcaptain/` | The program's entry point |
| `internal/` | The Go code, one package for each job, such as `internal/engine/` for the workflow engine and `internal/factory/` for the steps of the shipped workflows |
| `vscode/` | The VS Code extension, in TypeScript: `src/`, the webviews in `webview/`, and `test/unit/` and `test/integration/` |
| `workflows/`, `skills/`, `schemas/` | Content the program ships: the workflows, the agents' skills and the JSON schemas |
| `embed.go`, `vsix_dev.go`, `vsix_release.go` | The root package, which embeds that content, and the extension in a release build. Go embeds only files below the package that names them, so these stay in the root |
| `*_test.go` in the root | Tests of the whole module: the embedded content, the shipped workflows' gates, the dependency allowlist and formatting. They are in the root package because they test what it embeds, unexported names included |
| `testdata/` | The workflows of each release, the extension's view-model fixtures and the `watch` fixtures |
| `tools/` | `tools/release`, which builds and publishes a release, and `tools/startcost` |
| `release/` | `allowed_signers`, the keys that sign releases |
| `.github/` | CI, the rulesets, the issue forms, the pull request template, and the scripts that protect the repository and verify a release |
| `docs/` | The documentation: [docs/README.md](docs/README.md) says which document answers which question |

## Developer setup

You need a Mac with Apple silicon (ProdCaptain builds and runs only on macOS arm64), git, Go 1.27.5 and Node.js 24 with npm, from the official macOS installer at nodejs.org. `go.mod` pins the toolchain, so an older Go from 1.21 on downloads it. You need no ProdCaptain profile, account or agent CLI to build and test.

```sh
git clone https://github.com/lbardelli/prodcaptain.git
cd prodcaptain
go mod download && npm --prefix vscode ci
```

To build the binary and try it, follow the user guide's [Building and installing from source](docs/user-guide.md#building-and-installing-from-source).

## Running the tests

**One test.** Name its package and a pattern of its name:

```sh
go test ./internal/update -run TestUpdate -v      # one package, the tests whose name matches
go test . -run TestGofmt -v                        # a test of the whole module, in the root
```

One package takes a few seconds. For the extension, compile it, then run one unit test file:

```sh
npm --prefix vscode run compile
(cd vscode && npx mocha out/test/unit/router.test.js)
```

**The quick checks,** under a minute once the dependencies are downloaded:

```sh
go vet ./...
go run ./cmd/prodcaptain secret-scan    # with nothing staged
```

**The full suite.** These are the project's required checks. Each pull request must pass them on its head:

```sh
go mod download && npm --prefix vscode ci    # deps
go vet ./...                                 # go-vet
go test ./...                                # go-test, formatting and the dependency allowlist included: 3 to 4 minutes
go tool govulncheck ./...                    # govulncheck
npm --prefix vscode test                     # vscode-test, the extension's tests and its packaging: under a minute
go run ./cmd/prodcaptain secret-scan         # the secret scan, with nothing staged
```

The times are those of the maintainer's Mac, with 18 cores; a Mac with fewer takes longer. The Go tests serve on `localhost`, so a firewall that blocks local ports makes some of them fail. `npm --prefix vscode test` builds `prodcaptain` from the checkout and downloads VS Code 1.100.0 into `vscode/.vscode-test/` the first time.

- **The dependency allowlist.** `TestDependencyAllowlist` keeps the binary, the tests and `go.mod` to the modules listed in [architecture, Repository and package layout](docs/architecture.md#repository-and-package-layout). `govulncheck` and `deadcode` are pinned as `go tool`s in `go.mod`, and stay out of the binary. A new module needs an issue first.
- **The leak check is the maintainer's. Skip it.** `go run ./cmd/prodcaptain doctor --leak-check` searches the shipped folders for the names of the maintainer's own projects, taken from their ProdCaptain profiles ([ADR-012](docs/adr/ADR-012-leak-check-product-vocabulary.md)). Without a profile it has nothing to search for and reports `NOT RUN`. The maintainer runs it on each pull request before merging.

## Making a change

1. **Branch.** Fork the repository, and make a branch from `main`, named for the change, such as `fix/update-refuses-test-tag`.
2. **Commit.** Keep each commit to one change, with a message that says what it does, such as `fix: update refuses a test release`. Never commit credentials, tokens or a `.env` file: the secret scan refuses them.
3. **Test.** Add or change the tests with the code. A test that covers a bug fails without the fix. Tests run in parallel: keep each test's files in its own temporary folder (`t.TempDir()`), and wait on a condition, never a fixed sleep.
4. **Document.** Update what describes the change: the [user guide](docs/user-guide.md), the [wiki pages](docs/wiki/Home.md) for a change users see, and the command's help text. When a command, option or screen changes, so do the pages that name it.
5. **Pull request.** Open it against `main`, with the issue it closes, and fill in the template: what changed and why, and what you ran. Run the full suite first.
6. **Contributor License Agreement.** ProdCaptain is under the [Apache License 2.0](LICENSE). Before your first pull request can be merged, agree to the [Contributor License Agreement](CLA.md), with the sentence it gives, in the pull request. You keep your copyright.

## Decisions and contracts

ProdCaptain is built from four contract documents. Where another document disagrees with them, they win:

| Document | What it holds |
| --- | --- |
| [docs/brief.md](docs/brief.md) | The product brief: problem, personas, goals, scope and success measures |
| [docs/journeys.md](docs/journeys.md) | The user journeys and their step IDs |
| [docs/architecture.md](docs/architecture.md) | The architecture, technology set, production requirements and security requirements (`SEC-<n>`) |
| [docs/adr/](docs/adr/) | The architecture decision records |

- **A decision record** is needed when a change makes or reverses a design decision: a new language, framework, service or tool; a new component, or a change of what one owns; a change of how runs, checks, releases or the extension work underneath. Write it as the next `docs/adr/ADR-<n>-<title>.md`, in the form of the existing ones, with the options you turned down.
- **A contract edit** is needed when the change makes a contract document wrong: a journey step behaves differently, a production or security requirement changes, or a component or technology changes. Make it in the same pull request, with the code.

The maintainer approves each contract edit and decision record before the pull request is merged. A change that drops or weakens a security requirement isn't merged.

## What CI runs

GitHub Actions runs on each pull request ([ADR-026](docs/adr/ADR-026-hosted-ci-and-protected-refs.md)):

| Job | What it runs |
| --- | --- |
| `Go tests and secret scan` | `go vet ./...`, `go test ./...` and the secret scan, on macOS |
| `VS Code extension` | `npm --prefix vscode ci` and `npm --prefix vscode test`, on macOS |
| `Vulnerabilities and workflows` | `govulncheck`, and `actionlint` and `zizmor` on the GitHub workflows, on Linux |
| `CI result` | Passes only when the others pass: the one check `main` requires |

**The first time you contribute,** a maintainer approves the run before it starts. Until then, your pull request shows the runs as waiting. A pull request from a fork runs with no secret and a read-only token. The leak check doesn't run in CI.

## Who maintains ProdCaptain

ProdCaptain is maintained by one person, [Leandro Bardelli](https://github.com/lbardelli), who reviews and merges every pull request. Support is best effort, with no promised response time, for issues, pull requests and security reports alike. A pull request with an agreed issue, passing checks and the CLA is reviewed first; one that changes something no issue agreed may be closed with a note saying why.

Everyone who takes part follows the [code of conduct](CODE_OF_CONDUCT.md).

How the maintainer builds and releases ProdCaptain is in [docs/README.md, For maintainers](docs/README.md#for-maintainers).
