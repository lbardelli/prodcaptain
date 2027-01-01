# Changelog

What each release of ProdCaptain changed, newest first. Numbers such as #325, up to #374, are issues and pull requests of the private repository where ProdCaptain was built before this one opened. The releases before v1.0.2 stayed there too. To install a release, see [Install and Update](docs/wiki/Install-and-Update.md).

## v1.0.2 — in beta

On `main`, and in the betas, `v1.0.2-beta.N`, which you install by name:

- Betas: a pre-release to try before its acceptance, signed as every release is (#373).
- Choose Local CI or GitHub-hosted CI, for all projects or one (#325).
- A milestone run delivers to a release-candidate branch, which you then merge to `main` (#324).
- Runs prepare a project's setup before its checks, tell a setup failure from a code failure, and repair the setup, from the command line and in VS Code; a check that can't run affects only itself (#347, #348, #349, #350, #352 to #357).
- The first run asks only for the decisions that are yours (#332), and feature intake plans each feature's checks (#329).
- The secret scan has an allow list, and its findings can be reviewed in the run screen (#316, #322).
- The review cycle: a finding no file edit can fix no longer loops, a problem found during a fix gets its decision, and a fix round can correct a wrong line in any section (#326, #338, #344).
- Runs blocked by a dirty worktree or branch can be recovered, and the run screens show the issue and a readable start time (#319, #320).
- A contract change says what changes for users before it asks them (#321).
- On the Run screen, refreshes close together no longer take away the links between the steps or stop **Go to current step** from moving the canvas, from v1.0.2-beta.2 ([issue 3](https://github.com/lbardelli/prodcaptain/issues/3) of this repository).
- On an iOS simulator that was started before, `prodcaptain device ios ui` reads the screen again: its accessibility service could stay silent after a restart, from v1.0.2-beta.2.

From v1.0.2-beta.3:

- **The step before the first Linux release.** `prodcaptain update` reads a `checksums.txt` that lists several platforms, and installs only its own platform's archive. This release is still for macOS on Apple silicon only. Update to it before you update to the first release for Linux: an older program can't read that release's `checksums.txt` ([issue 8](https://github.com/lbardelli/prodcaptain/issues/8) of this repository).
- A plan can name the GitHub Project its issues go to, and `prodcaptain profile set` changes the profile's Project ([issue 65](https://github.com/lbardelli/prodcaptain/issues/65) of this repository).
- A finished feature intake run offers **Save the contracts** for the documents it wrote, so that they don't block the delivery of its issues ([issue 66](https://github.com/lbardelli/prodcaptain/issues/66) of this repository).
- Before an agent edits anything, a delivery run warns of each acceptance criterion that needs a command the agent can't execute, with the command and the reason, in the command line and on the Run screen. The run goes on, the agent doesn't try the command, and the criterion is reported as not confirmed ([issue 68](https://github.com/lbardelli/prodcaptain/issues/68) of this repository).
- A read-only step that wrote to the worktree, or whose Claude session had a tool that can write, always fails the run, even where a failure would only be a warning.
- A milestone run no longer holds an issue for a manual step. What only a person can confirm is reported as not confirmed ([issue 69](https://github.com/lbardelli/prodcaptain/issues/69) of this repository).
- A docs or tests closeout that correctly changes nothing ends with a report on its issue, and closes it, where it used to fail ([issue 71](https://github.com/lbardelli/prodcaptain/issues/71) of this repository).
- In **Review setup**, the **Allow** button works for every permission; only the one for downloads did.
- The plan reviewer and the milestone contracts step are told the length limit of their one-line answers; an answer over it fails the step.

## v1.0.1 — 2026-12-29

The milestones "Stage 8 - v1.01" and "Stage 9 - v1.01 pt2". It was published without an acceptance report: by the maintainer's decision, acceptance wasn't run for it (#87, #88).

- A round approves a milestone's contract changes before its first issue (#276, #288).
- A project's own VM for checks that need containers (#258), and mobile checks on the iOS Simulator and the Android emulator (#259).
- A project's own roles and budgets in Settings, and `prodcaptain profile set` (#272).
- Skipped tests, unfixed problems and criteria not confirmed are shown with each delivery (#289).

## v1.0.0 — 2026-12-28

The first release, with an acceptance report that passes. Stages 1 to 7: the workflow engine, the core workflows and delivery, the VS Code extension, design and backlog, project setup, the milestone runner and doc triage, and release qualification. Stage 7 added:

- `tools/release`, which builds and publishes a release (#78);
- `prodcaptain update` (#79);
- `prodcaptain extension install` and `prodcaptain skills link`, which install a release's extension and link its skills (#80);
- `prodcaptain acceptance run` and `prodcaptain acceptance verify` (#81);
- the guide to installing from a release (#82);
- the rename to ProdCaptain (#238, [ADR-022](docs/adr/ADR-022-rename-to-prodcaptain.md));
- in VS Code, an interactive step asks its questions in the box ([ADR-019](docs/adr/ADR-019-interactive-steps-ask-in-the-box.md)).
