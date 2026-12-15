# ProdCaptain user guide

This guide grows with each stage of Release 1. Each section describes what the current build does, and nothing it doesn't do yet.

## What ProdCaptain is

ProdCaptain runs an engineering methodology across GitHub projects with Claude Code and Codex. It takes a project from setup through design, backlog, delivery, review and recovery. Each of these is a journey you start from the command line or from VS Code. The journeys and their steps are in [journeys.md](journeys.md).

It is one Go binary, `prodcaptain`, plus a thin VS Code extension. The binary does all the work, and every action in the extension is a `prodcaptain` command. Each provider CLI, and `gh`, signs in by itself: ProdCaptain never reads, copies or stores a token.

ProdCaptain runs only on macOS on Apple silicon (darwin/arm64). On any other system, every command refuses to start and names the platform it found.

## Building and installing from source

Until the first release, you install ProdCaptain by building it from a checkout of this repository.

You need:

- a Mac on Apple silicon;
- git;
- Go 1.27.5. `go.mod` names this toolchain, so any Go from 1.21 on downloads it the first time you build, unless you have set `GOTOOLCHAIN=local`.

Build and install the binary into `~/.local/bin`:

```sh
mkdir -p ~/.local/bin
go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain
```

Put `~/.local/bin` on your `PATH` if it isn't there yet, for example with `export PATH="$HOME/.local/bin:$PATH"` in `~/.zprofile`.

Check the install:

```sh
prodcaptain version
```

It prints `prodcaptain` and the version, which for a source build is the module version Go stamps from the checkout. Add `--json` to any command for one JSON document on stdout, in the form `{"v":1,"result":…}` or `{"v":1,"error":{"kind":…,"message":…}}`. A command that fails exits with status 1.

To update, pull the checkout and run the same `go build` command again.

## Importing a profile

A profile tells ProdCaptain about one project: its folder, contract documents, checks, agents and GitHub settings. It is the file `~/.prodcaptain/projects/<id>.json`, and it is never committed.

If the project has a Old Factory profile, import it:

```sh
prodcaptain profile import ~/.factory/projects/<id>.json --network deps
```

- **`--network`** takes the IDs of the checks that need the network, such as one that downloads dependencies, separated by commas. The import sets `network: true` on them. Every other check keeps the default, no network.
- **What changes.** The import adds `"version": 1` and lists each key it folded into another or dropped:

  | Old Factory key | ProdCaptain key |
  | --- | --- |
  | `agent_runner_profile` | none: dropped |
  | `remediation_budget` | `budgets.remediation` |
  | `milestone_runner.quota_retries` | `budgets.quota_retries` |

- **Set the implementer yourself.** `agent_runner_profile` only names a set in Agent Runner's own configuration, which ProdCaptain doesn't read. If that set chose an agent other than the default (Claude Code), set `roles.implementer` and `roles.designer` in the new profile or in your settings.
- **What is refused.** The import writes nothing if the profile has an unknown key, an invalid value or a budget above its ceiling, or if its `worktree` isn't the root of a git checkout. The error names the path, such as `$.remediation_budget`.
- **One profile per checkout.** If another profile already names the same `worktree`, the import is refused and names that file. Delete it first to use the new one.
- **An existing profile is never replaced.** To import again, delete `~/.prodcaptain/projects/<id>.json` first.

Only the profile is converted. Finish Old Factory runs in Old Factory.

`prodcaptain profile show` prints the profile of the checkout you are in, then the roles and budgets that apply once your settings and the defaults are merged in. `prodcaptain profile show <id>` does the same for any project.

## Settings and budgets

Your settings apply to every project. They are in `~/.prodcaptain/config.json`, and you change them with `prodcaptain config`:

```sh
prodcaptain config get
prodcaptain config get budgets.research
prodcaptain config set roles.reviewer.effort high
prodcaptain config set budgets.research 4
prodcaptain config set budgets.research ""
```

`config get` shows your setting, or the default when there is none. An empty value removes a setting.

- **Roles:** `roles.<role>.<field>`. The roles are `implementer`, `designer`, `reviewer`, `challenger`, `verifier` and `drafter`. The fields are:
  - `cli`: `claude` or `codex`. The default is `codex` for the reviewer and `claude` for every other role.
  - `model` and `effort`: when not set, the CLI uses its own default.
  - `label`: a name for the sign-in, shown to you only.
- **Budgets:** `budgets.<name>`, how often a loop may run. Each has a fixed ceiling, and a higher value is refused.

  | Budget | Default | Ceiling |
  | --- | --- | --- |
  | `check_repair` | 2 | 5 |
  | `remediation` | 2 | 20 |
  | `research` | 3 | 5 |
  | `journey_turns` | 200 | 200 |
  | `milestone_issues` | 100 | 100 |
  | `quota_retries` | 3 | 10 |

A profile can set the same `roles` and `budgets`. Each field is decided on its own: the profile first, then your settings, then the default. So a profile that sets only the reviewer's `cli` keeps the `model` from your settings.

This build stores and checks these values. No command starts a run with them yet.

`PRODCAPTAIN_HOME` replaces `~/.prodcaptain` in every path above.

## Commands you don't run yourself

In an interactive step you work with the agent in its own terminal session. ProdCaptain finds out that the step is done through a command the agent runs, not one you run:

- `prodcaptain step complete` ends the agent's current step. The agent runs it when you and it agree that the step is done.
- The `prodcaptain internal` commands are started by ProdCaptain, and by the hooks it gives to the agent CLIs.

Outside an interactive step, `step complete` fails with the kind `control_error` and changes nothing.

The agent reaches its run through a socket in `/tmp/prodcaptain-<your user ID>/`. ProdCaptain creates that folder for you alone. If it finds a link there, a folder of another user, or one that others can open, it refuses to start the step and names the folder. Remove the folder if it is yours, then start the step again.
