---
id: ADR-006
title: serve speaks JSON-RPC 2.0 over stdio, and Go builds the view models
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#serve-and-the-extension
supersedes: null
---

# ADR-006: serve speaks JSON-RPC 2.0 over stdio, and Go builds the view models

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

The brief sets three requirements here:

- The VS Code extension holds no business logic.
- Every UI action is also a CLI command, so the UI can do nothing the CLI cannot.
- A run must not depend on VS Code.

The extension's options are constrained:

- `vscode-jsonrpc` 10 speaks only `Content-Length` framing.
- A hidden webview receives no messages.
- VS Code never kills an extension's child processes.

## Decision

- **The protocol.** `prodcaptain serve --stdio` speaks JSON-RPC 2.0 over stdio, with LSP framing. It is a standard-library Go implementation: framing, a dispatcher and notifications.
- **The process.** There is one `serve` per workspace. It exits when its input closes or its parent dies.
- **Go builds the view models.** These include the run graph (nodes, edges, state, budgets, badges) and the actions allowed now. The webview only places and draws them.
- **Every mutation calls the same `internal/app` function as its CLI command.** A table test asserts that every mutation method maps to a CLI command.
- **Events.** Run folders are polled every 1 s, and each subscribed run's `events.jsonl` is tailed every 250 ms. The GitHub pickers are cached for 60 s per `serve`.
- **The methods** are listed in [architecture, serve](../architecture.md#serve-internalserve).

## Consequences

- Polling costs a few `stat` calls a second, and needs no kqueue or fsnotify dependency.
- A `serve` crash affects only the UI. The extension restarts it, at most 3 times in 3 minutes.
- Terminals (sign-in, interactive steps) are returned as specs, and the extension opens them.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
