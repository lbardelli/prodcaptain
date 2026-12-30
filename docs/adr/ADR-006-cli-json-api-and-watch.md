---
id: ADR-006
title: The CLI's JSON output is the extension's only API, and prodcaptain watch streams changes
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#extension-interface-cli-commands-and-watch
supersedes: null
---

# ADR-006: The CLI's JSON output is the extension's only API, and prodcaptain watch streams changes

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

This version replaces the first draft of ADR-006, "serve speaks JSON-RPC 2.0 over stdio", before acceptance. An architecture review of the design recommended the change, and the operator accepted it.

## Context

The brief sets three requirements here:

- The VS Code extension holds no business logic.
- Every UI action is also a CLI command, so the UI can do nothing the CLI cannot.
- A run must not depend on VS Code.

The first draft put a `serve` process between the extension and Go. It spoke JSON-RPC 2.0 with LSP framing, and its methods called the same `internal/app` functions as the CLI. That was a second API beside the CLI. It needed:

- its own framing and dispatcher;
- a method table;
- a test to keep the table in step with the CLI;
- a restart policy;
- `vscode-jsonrpc`.

Every `serve` method already had a CLI command, or could be one.

Two VS Code facts still apply:

- A hidden webview receives no messages.
- VS Code never kills an extension's child processes.

## Decision

- **The CLI is the only API.** The extension runs `prodcaptain <command> --json` for every read and every action. Each command returns the JSON envelope `{"v":1, run_id?, result | error{kind, message, next?}}`.
- **Go builds the view models** in `internal/app`. They include Home and the sidebar (`prodcaptain home --json`), and the run graph with the actions allowed now (`prodcaptain status <run> --json --graph`). They also include Config, doctor and the GitHub pickers. The webview only places and draws them.
- **`prodcaptain watch --json` streams changes.** It writes one JSON object per line: `runs_changed`, `run_event`, `config_changed` and, since #350, `setup_changed`.
  - It polls the run folders every 1 s, and tails the `events.jsonl` of every run that has not ended every 250 ms.
  - It reads no input and accepts no requests.
  - It writes nothing, and exits when its stdin closes or its parent dies.
  - The extension runs one per window.
- **The shim spawns without a shell.** It runs `child_process.spawn(binary, argv)`, and builds `argv` only from a fixed command table. Free text goes in as `--flag=value` or after `--`.
- **Versions.** At activation, the shim checks `prodcaptain version --json`, which reports the binary version and the envelope version.
- The command list is in [architecture, Extension interface](../architecture.md#extension-interface-cli-commands-and-watch).

## Consequences

- "The UI can do nothing the CLI cannot" holds by construction. Two tests guard it:
  - a Go test that every allowed action in every view model names a CLI command;
  - a TypeScript test that the shim's command table holds only CLI commands.
- Gone: the JSON-RPC framing and dispatcher (about 300 Go lines), the method table and its mapping test, and `vscode-jsonrpc`.
- A `watch` crash stops only the live updates. The extension restarts it, at most 3 times in 3 minutes, and runs are unaffected.
- Each read starts the static binary. The Stage 3 spike (#38, `tools/startcost`) measured it on 2026-12-20 and kept one process per call, with no `exec(argv)` proxy. The threshold is 100 ms at p95, warm: the slowest warm read, `runs --json`, took 17.1 ms at p95 with 100 runs and 67.9 ms with 500 runs, and grows by about 0.13 ms per run, so it would reach the threshold at about 750 runs. That time is spent reading the runs' `state.json` files, so only a change to how runs are listed would remove it. A new copy of the binary takes 143–266 ms to start the first time, once per installed binary, which a proxy would pay too.
- Polling costs a few `stat` calls a second, and needs no kqueue or fsnotify dependency.
- Terminals (sign-in, interactive steps) are returned as specs, and the extension opens them. When a terminal closes, the extension refreshes the run; nothing is reported back.

## Alternatives

- **Keep `serve`'s JSON-RPC methods beside the CLI.** **Rejected:** it is a second API, and it needs a test to stay equal to the first.
- **A generic `serve` proxy that runs `exec(argv)` for the shim.** **Kept as the fallback** if process starts prove too slow. It still leaves a single API.
- **The extension watches the run folders itself, with a VS Code `FileSystemWatcher`.** **Rejected:** watching outside the workspace is less dependable, and the extension would start a CLI process for each change.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`); revised the same day after the Release 1 architecture review.
- Accepted: pending the operator's approval of the PR.
