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

## Commands you don't run yourself

In an interactive step you work with the agent in its own terminal session. ProdCaptain finds out that the step is done through a command the agent runs, not one you run:

- `prodcaptain step complete` ends the agent's current step. The agent runs it when you and it agree that the step is done.
- The `prodcaptain internal` commands are started by ProdCaptain, and by the hooks it gives to the agent CLIs.

Outside an interactive step, `step complete` fails with the kind `control_error` and changes nothing.

The agent reaches its run through a socket in `/tmp/prodcaptain-<your user ID>/`. ProdCaptain creates that folder for you alone. If it finds a link there, a folder of another user, or one that others can open, it refuses to start the step and names the folder. Remove the folder if it is yours, then start the step again.
