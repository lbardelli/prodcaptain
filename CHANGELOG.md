# Changelog

What each release of ProdCaptain changed, newest first. Each entry links the issues that hold the details. To install a release, see [Install and Update](docs/wiki/Install-and-Update.md).

## Unreleased

On `main`, not yet in a release:

- Choose Local CI or GitHub-hosted CI, for all projects or one ([#325](https://github.com/lbardelli/prodcaptain/issues/325)).
- A milestone run delivers to a release-candidate branch, which you then merge to `main` ([#324](https://github.com/lbardelli/prodcaptain/issues/324)).
- Runs prepare a project's setup before its checks, tell a setup failure from a code failure, and repair the setup, from the command line and in VS Code; a check that can't run affects only itself ([#347](https://github.com/lbardelli/prodcaptain/issues/347), [#348](https://github.com/lbardelli/prodcaptain/issues/348), [#349](https://github.com/lbardelli/prodcaptain/issues/349), [#350](https://github.com/lbardelli/prodcaptain/issues/350), [#352](https://github.com/lbardelli/prodcaptain/issues/352) to [#357](https://github.com/lbardelli/prodcaptain/issues/357)).
- The first run asks only for the decisions that are yours ([#332](https://github.com/lbardelli/prodcaptain/issues/332)), and feature intake plans each feature's checks ([#329](https://github.com/lbardelli/prodcaptain/issues/329)).
- The secret scan has an allow list, and its findings can be reviewed in the run screen ([#316](https://github.com/lbardelli/prodcaptain/issues/316), [#322](https://github.com/lbardelli/prodcaptain/issues/322)).
- The review cycle: a finding no file edit can fix no longer loops, a problem found during a fix gets its decision, and a fix round can correct a wrong line in any section ([#326](https://github.com/lbardelli/prodcaptain/issues/326), [#338](https://github.com/lbardelli/prodcaptain/issues/338), [#344](https://github.com/lbardelli/prodcaptain/issues/344)).
- Runs blocked by a dirty worktree or branch can be recovered, and the run screens show the issue and a readable start time ([#319](https://github.com/lbardelli/prodcaptain/issues/319), [#320](https://github.com/lbardelli/prodcaptain/issues/320)).
- A contract change says what changes for users before it asks them ([#321](https://github.com/lbardelli/prodcaptain/issues/321)).

## v1.0.1 — 2026-12-29

The milestones "Stage 8 - v1.01" and "Stage 9 - v1.01 pt2". It was published without an acceptance report: by the maintainer's decision, acceptance wasn't run for it ([#87](https://github.com/lbardelli/prodcaptain/issues/87), [#88](https://github.com/lbardelli/prodcaptain/issues/88)).

- A round approves a milestone's contract changes before its first issue ([#276](https://github.com/lbardelli/prodcaptain/issues/276), [#288](https://github.com/lbardelli/prodcaptain/issues/288)).
- A project's own VM for checks that need containers ([#258](https://github.com/lbardelli/prodcaptain/issues/258)), and mobile checks on the iOS Simulator and the Android emulator ([#259](https://github.com/lbardelli/prodcaptain/issues/259)).
- A project's own roles and budgets in Settings, and `prodcaptain profile set` ([#272](https://github.com/lbardelli/prodcaptain/issues/272)).
- Skipped tests, unfixed problems and criteria not confirmed are shown with each delivery ([#289](https://github.com/lbardelli/prodcaptain/issues/289)).

## v1.0.0 — 2026-12-28

The first release, with an acceptance report that passes. Stages 1 to 7: the workflow engine, the core workflows and delivery, the VS Code extension, design and backlog, project setup, the milestone runner and doc triage, and release qualification. Stage 7 added:

- `tools/release`, which builds and publishes a release ([#78](https://github.com/lbardelli/prodcaptain/issues/78));
- `prodcaptain update` ([#79](https://github.com/lbardelli/prodcaptain/issues/79));
- `prodcaptain extension install` and `prodcaptain skills link`, which install a release's extension and link its skills ([#80](https://github.com/lbardelli/prodcaptain/issues/80));
- `prodcaptain acceptance run` and `prodcaptain acceptance verify` ([#81](https://github.com/lbardelli/prodcaptain/issues/81));
- the guide to installing from a release ([#82](https://github.com/lbardelli/prodcaptain/issues/82));
- the rename to ProdCaptain ([#238](https://github.com/lbardelli/prodcaptain/issues/238), [ADR-022](docs/adr/ADR-022-rename-to-prodcaptain.md));
- in VS Code, an interactive step asks its questions in the box ([ADR-019](docs/adr/ADR-019-interactive-steps-ask-in-the-box.md)).
