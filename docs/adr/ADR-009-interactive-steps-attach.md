---
id: ADR-009
title: Interactive steps run as resume --attach in a terminal
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#human-input
supersedes: null
---

# ADR-009: Interactive steps run as resume --attach in a terminal

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

Partly replaced by [ADR-019](ADR-019-interactive-steps-ask-in-the-box.md), when that ADR is accepted: a run the extension starts or resumes asks an interactive step's questions in the extension's box, and the driver runs that step itself. This ADR still holds for a run that asks in a terminal, the command line's, and for `resume --attach` everywhere.

## Context

Interviews and planning are interactive agent sessions. The brief requires interactive steps that take input but ask for no approval.

AR's `interactive.DirectRunner` needs a TTY, and AR refused to start without one. The run driver is detached and never has a TTY ([ADR-002](ADR-002-run-process-model.md)).

## Decision

- **The run parks.** An interactive step parks the run as `terminal{step}`.
- **The attach process.** The extension opens a transient terminal running `prodcaptain resume <run> --attach`. Any terminal can run the same command. The attach process:
  - takes the run lock;
  - runs that one step through the absorbed `DirectRunner` and control socket;
  - stops after that leaf step (change E3).
- **Completion.** The step ends when the agent calls `prodcaptain step complete` over the control socket.
  - **Claude:** the Stop hook `prodcaptain internal turn-committed`, with `--allowedTools Bash(prodcaptain step complete*)`.
  - **Codex:** `-c notify=…` on the command line, never a file in `CODEX_HOME`.
  - **Claude's usage:** Claude's status line runs `prodcaptain internal statusline-record`, which records the step's token usage (change E13).
- **Hand-back.** The attach process validates the step's output, starts the detached driver for the rest of the run, and exits.
- **Control sockets** live at `/tmp/prodcaptain-<uid>/<24 hex>.sock`, with mode 0600 (change E10). The folder is not under `PRODCAPTAIN_HOME`, so the path stays under macOS's 104-byte limit even with a temporary home. It must be a real directory owned by the user, with mode 0700.
- **Terminals** are opened with `isTransient: true`, so VS Code never relaunches an agent session when a workspace reopens.

## Consequences

- If a terminal closes before its step completes, the run can be resumed at that step.
- `prodcaptain resume <run> --json` returns a terminal spec when the next step is interactive, except to the extension, whose runs ask in the box (ADR-019).
- The operator can run any interactive step from a plain terminal, without VS Code.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
