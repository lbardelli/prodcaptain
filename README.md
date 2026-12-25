# ProdCaptain

ProdCaptain runs an engineering methodology across GitHub projects with Claude Code and Codex. It takes a project from setup through design, backlog, delivery, review and recovery, and every step is a journey you can start from the command line or from VS Code.

It is one Go binary, `prodcaptain`, plus a thin VS Code extension with no business logic. It replaces Old Factory and its workflow-engine fork with fewer moving parts and one approval gate.

> **Status: Stage 6 in progress.** Stages 1 to 5, the engine, delivery, the VS Code extension, design and backlog, and project setup, are built, and their closeouts are done. Their verification issues, [#14](https://github.com/lbardelli/ProdCaptain/issues/14), [#28](https://github.com/lbardelli/ProdCaptain/issues/28), [#49](https://github.com/lbardelli/ProdCaptain/issues/49), [#59](https://github.com/lbardelli/ProdCaptain/issues/59) and [#67](https://github.com/lbardelli/ProdCaptain/issues/67), are closed, but none has the record of the operator's acceptance that its Verification asks for ([Stage 1](docs/plans/stage-1-engine-overview.md#unconfirmed-operator-acceptance), [Stage 2](docs/plans/stage-2-core-and-delivery-overview.md#unconfirmed-operator-acceptance), [Stage 3](docs/plans/stage-3-vs-code-extension-overview.md#unconfirmed-operator-acceptance), [Stage 4](docs/plans/stage-4-design-and-backlog-overview.md#unconfirmed-operator-acceptance), [Stage 5](docs/plans/stage-5-project-setup-overview.md#unconfirmed-operator-acceptance)). From the command line, `prodcaptain run develop-issue` takes an issue to a reviewed pull request, `prodcaptain run review-pr` reviews and remediates an open one, and `prodcaptain run run-skill` runs one skill, interactive ones included, through `prodcaptain resume <run> --attach`. ProdCaptain makes every commit, push, pull request and comment itself, after the profile's checks and the secret scan pass in the check sandbox, and a run can be stopped, resumed, re-run from one read-only node, re-run, abandoned or deleted without repeating a write. `prodcaptain runs --status` filters the runs, and the extension's sidebar groups them by status and stops, abandons or deletes several at once (J5.7–J5.9). `prodcaptain install-cli` installs the pinned Claude Code and Codex, `prodcaptain doctor` checks the whole setup, sign-ins included, with one fix for each problem, `prodcaptain config` sets roles, models and budgets, and a run stops on a usage limit and resumes after it. The VS Code extension, built from source, shows Home, Config and each run's canvas, and every action in it is a `prodcaptain` command. Each provider has one account in this build: the account commands for a second and a third exist, but no pinned CLI is qualified for several yet. `prodcaptain run journey-builder` writes the user journeys one question at a time, the contracts gate and `prodcaptain approve` approve contract documents, `prodcaptain answer` answers a run's questions, `prodcaptain run feature-intake` turns a goal or an issue into a feature brief and follows its direct, standard design or architecture path, and `prodcaptain run plan-to-issues` publishes a reviewed plan's issues once each. The extension adds the Journey builder screen, which approves, stops and abandons a run and links its docs pull request, and Home's user journeys and design and backlog parts. A run opens on the step waiting for your approval or answer, and every Abandon asks first. A design run leaves its documents uncommitted, for you to commit. Stage 5 added project setup: `prodcaptain run project-inception` sets up a new project from its brief to its first backlog and an active profile, with one contracts approval, and `prodcaptain run onboard-project` brings in an existing project, or reassesses an active one, and hands off to one goal or issue. Like a design run, neither commits its documents during the run: **Save the contracts** then opens one pull request with exactly those files ([#191](https://github.com/lbardelli/ProdCaptain/issues/191)). In a folder no profile names, Home offers only **New project** and **Onboard existing project**. The skills' bundled scripts are now `prodcaptain` subcommands. The extension's Journeys screen draws each journey with its steps, and its Contracts screen approves contract documents, through `prodcaptain run approve-contracts`, and continues a run that was blocked on them. Stage 6's delivery issues are merged. `prodcaptain run deliver-milestone`, or **Deliver milestone** on Home, delivers a milestone's eligible issues one at a time, unattended ([#71](https://github.com/lbardelli/ProdCaptain/issues/71), [#205](https://github.com/lbardelli/ProdCaptain/issues/205)). It takes the milestone by its number or its title ([#203](https://github.com/lbardelli/ProdCaptain/issues/203)), reports on the milestone's issues before the first one starts, and keeps the Mac awake with `caffeinate`. An issue that fails or needs you is set aside with its reason, and the run goes on. With `auto_merge=true` it merges each pull request at readiness, but never one that changes a contract document: that issue waits for **Approve and merge**, `prodcaptain run approve-contracts pr=<n>`, which approves the pull request's contract changes and merges it ([#205](https://github.com/lbardelli/ProdCaptain/issues/205)). `prodcaptain run doc-triage`, or **Doc triage** on Home, files stale documentation as `docs` issues, and Home's Docs part shows the date of the last triage ([#72](https://github.com/lbardelli/ProdCaptain/issues/72)). `prodcaptain run audit-tests`, or **Audit tests** on Home, files the test audit's findings as issues ([#73](https://github.com/lbardelli/ProdCaptain/issues/73)). An issue whose pull request was closed without merging is delivered again with a new pull request ([#217](https://github.com/lbardelli/ProdCaptain/issues/217)), and a milestone run that waits out a quota limit says so, and until when ([#218](https://github.com/lbardelli/ProdCaptain/issues/218)). Stage 6's live qualification, [#74](https://github.com/lbardelli/ProdCaptain/issues/74), is closed, with its [record](docs/research/2026-12-25-stage-6-qualification.md): every live run was made from the command line, and Home's cards and the other VS Code screens were not used, so the operator still decides three of its criteria (Home's last triage date seen on the screen; the usability tasks started from Home's **Deliver milestone**, **Doc triage** and **Audit tests** cards; J3b.5's report seen on the Run screen and J3b.7 run through the **Approve and merge** button) and confirms the manual testing. What is left of Stage 6 is its three closeouts, [#75](https://github.com/lbardelli/ProdCaptain/issues/75) to [#77](https://github.com/lbardelli/ProdCaptain/issues/77): documentation reconciliation, test audit and phase overview. The first release, v1.0.0, is the production release. Until then, nothing is released, and you can only build from source ([docs/user-guide.md](docs/user-guide.md)).

## What it does

This is Release 1's scope, what v1.0.0 will do. The status above says which parts the current build has.

| Journey | What you get in Release 1 |
| --- | --- |
| J1 — Configure a project | A project profile with the checks you confirmed, itself checked by `prodcaptain doctor` against the installed CLIs, sign-ins and GitHub access |
| J8 — Start a project from scratch | Brief, research, architecture, security baseline, journeys, contracts, plan and a first backlog, with one approval |
| J1b — Onboard an existing project | An assessment, security baseline, journeys and contracts for a project that already exists, then a hand-off to one goal or issue |
| J9 — Write user journeys | Guided questions beside a live journey graph, with stable journey and step IDs, and a Journeys screen that shows each journey and approves the document |
| J2 — Design a capability | Feature intake, then the direct, standard or architecture path through to a reviewed plan |
| J7 — Plan to backlog | Deduplicated GitHub issues bound to the reviewed plan revision, placed in the Project |
| J3 — Deliver an issue | Branch, implementation, factory checks, commit, PR, review cycle and a readiness comment |
| J3b — Deliver a milestone | A milestone's eligible issues delivered one at a time and unattended, waiting out quota limits: each one merged, ready to merge, waiting for **Approve and merge** of its contract changes, or set aside with its reason |
| J4 — Review a PR | Review, challenge, remediation of accepted findings only, verification and readiness |
| J5 — Recover | Stop, resume, re-run one node, re-run, abandon or delete a run, or stop, abandon or delete several at once, without repeating a commit, push, PR or issue |
| J6 — Reconcile documentation | Stale documentation found with evidence and filed as `docs` issues |
| J10 — On demand | One skill, or the test audit, run with the project's context |
| J11 — Approve contract documents | Every contract document with its approval state, approved in the app, and the run that was blocked on them continues |

The steps of each journey are in [docs/journeys.md](docs/journeys.md).

## How it works

- **One binary, no daemon.** Each active run has one detached driver process. When a run needs a person, it parks and the driver exits; a CLI command records the input and starts it again. A run survives closing VS Code.
- **One gate.** Contract documents are approved once, bound to each document's sha256 and HEAD. Everything else runs, or fails closed with a next action.
- **The CLI is the API.** The extension runs `prodcaptain <command> --json` for every read and action, and follows live changes with `prodcaptain watch --json`. Every UI action is a CLI command.
- **Agents never write externally.** ProdCaptain makes every commit, push, PR, comment and issue itself, and reconciles each one, so resume and re-run never repeat a write.
- **Checks are the certification.** Factory checks run in a macOS sandbox with no credentials. A secret scan runs before every commit.
- **Pinned agent CLIs.** ProdCaptain runs the Claude Code and Codex versions it was tested with, installed by `prodcaptain install-cli` into its own folder. Each provider CLI signs in itself; ProdCaptain never reads, copies or stores tokens.
- **No recurring cost.** GitHub Free, no hosted CI, no paid Apple program. Releases are built, accepted and signed on the operator's Mac.

## Requirements

Once released, ProdCaptain will need:

- a Mac on Apple silicon (macOS arm64 is the only platform);
- git and the GitHub CLI `gh`;
- a Claude subscription for Claude Code and a ChatGPT subscription for Codex (API billing is refused unless you allow it);
- VS Code 1.100 or later, for the extension.

## Documentation

| Document | What it holds |
| --- | --- |
| [docs/user-guide.md](docs/user-guide.md) | The user guide: building and installing, and each journey as it lands |
| [docs/brief.md](docs/brief.md) | The product brief: problem, personas, goals, scope and success measures |
| [docs/journeys.md](docs/journeys.md) | The user journeys and their step IDs (contract) |
| [docs/architecture.md](docs/architecture.md) | The architecture, technology set, production requirements and security (contract) |
| [docs/adr/](docs/adr/) | Architecture decision records ADR-001 to ADR-021 (contract) |
| [docs/2026-12-14-prodcaptain-solution-architecture.md](docs/2026-12-14-prodcaptain-solution-architecture.md) | The full solution architecture, with research and alternatives |
| [docs/2026-12-14-security.md](docs/2026-12-14-security.md) | The security baseline (SEC-1, SEC-2) |
| [docs/plans/2026-12-14-prodcaptain-release-1.md](docs/plans/2026-12-14-prodcaptain-release-1.md) | The Release 1 implementation plan |
| [docs/project-shape.md](docs/project-shape.md) | Repository and GitHub project structure, as recommended before the build; the architecture replaces parts of it |
| [docs/factory-workflow.md](docs/factory-workflow.md) | How ProdCaptain is built with the factory skills |
| [docs/imports.md](docs/imports.md) | Where each file imported from Old Factory and the absorbed engine came from |
| [docs/PROJECT_OVERVIEW.md](docs/PROJECT_OVERVIEW.md) | The original project overview |
| [docs/research/](docs/research/) | Research on reusing Old Factory and its engine, the CLI start-cost spike, each stage's test audit, and Stage 6's qualification record |

The contract documents decide: where the solution architecture or the Release 1 plan disagrees with [docs/architecture.md](docs/architecture.md) or its ADRs, the architecture and its ADRs win, and the GitHub issues follow them. The solution architecture keeps the research and the alternatives, and parts of it predate later decisions, such as its J3b row, written before [#205](https://github.com/lbardelli/ProdCaptain/issues/205). Where the Release 1 plan and the solution architecture disagree on what the contract documents don't settle, the solution architecture wins. The user guide, [docs/user-guide.md](docs/user-guide.md), gains a section with each stage.

## Roadmap

Release 1 is built in seven stages, one [milestone](https://github.com/lbardelli/ProdCaptain/milestones) each, tracked in the [ProdCaptain project](https://github.com/users/lbardelli/projects/10). Each stage ends with a verification issue that the next stage waits for, then its three closeout issues: a documentation reconciliation, a test audit and a phase overview. A stage is done only when its verification is merged and its three closeouts are closed; the table lists what each stage builds, not when it is done. The plan's Phases 3–5 share Stage 3, and get one set of closeouts, after Phase 5.

| Stage | What it builds |
| --- | --- |
| 1 — Engine | The upstream engine is absorbed and trimmed, runs have snapshots and detached drivers, and one skill runs end to end |
| 2 — Core and delivery | Delivery, review and recovery (J3, J4, J5) work from the CLI, with sandboxed checks |
| 3 — VS Code extension | Pinned CLI installs, accounts and quota rotation, `watch`, and the extension's Home, Config, canvas and interactive steps |
| 4 — Design and backlog | The journey builder, feature intake, the design paths, the contracts gate and publication |
| 5 — Project setup | Project inception and onboarding run as workflows |
| 6 — Milestone Runner and doc triage | Both, and the test audit, qualified with live runs |
| 7 — Release qualification | Signed release, update, acceptance on two projects and a sandbox, and the complete user guide |

## Developer setup

You need a Mac on Apple silicon, git, `gh`, Go 1.27.5, and Node.js 24 with npm, from the official macOS installer at nodejs.org. `go.mod` pins the toolchain, so an older Go from 1.21 on downloads it. Then, from the checkout:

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

These are the factory profile's required checks. Each PR must pass them, and the secret scan, on its head. There is no hosted CI ([ADR-010](docs/adr/ADR-010-local-release-and-ssh-signing.md)).

- **The dependency allowlist.** `TestDependencyAllowlist` keeps the binary, the tests and `go.mod` to the modules listed in [architecture, Repository and package layout](docs/architecture.md#repository-and-package-layout). `govulncheck` and `deadcode` are pinned as `go tool`s in `go.mod`, and stay out of the binary.
- **The leak check.** It searches `skills workflows schemas cmd internal tools vscode testdata`, ignoring case, for terms that name a real project ([ADR-012](docs/adr/ADR-012-leak-check-product-vocabulary.md)). The terms come from every profile in `$PRODCAPTAIN_HOME/projects/` (default `~/.prodcaptain`) and `~/.factory/projects/`, and from a `leak-terms.txt` in either folder. ProdCaptain's own name is left out, and the report says so. The check passes only after a scan with at least one term.

Building and installing the binary are in the [user guide](docs/user-guide.md#building-and-installing-from-source).

## How it is built

Until v1.0.0, Old Factory's skills build ProdCaptain ([docs/factory-workflow.md](docs/factory-workflow.md)). Each issue goes through `develop-gh`, `code-review`, `challenge-cr` and `implement-cr`, and the operator merges a PR only when every required check and the secret scan pass on its head. After v1.0.0, ProdCaptain builds itself.

## License

This is a private repository. ProdCaptain includes MIT-licensed code from an upstream workflow engine. Its notice, which names the source, is kept in `internal/engine/NOTICE`, and the licence is repeated in each absorbed package's `doc.go` (ADR-001).
