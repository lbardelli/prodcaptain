---
id: ADR-001
title: Absorb Agent Runner's engine and own it
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-14-prodcaptain-solution-architecture.md#engine
supersedes: null
---

# ADR-001: Absorb Agent Runner's engine and own it

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

## Context

The brief asks for two things here:

- only the Agent Runner (AR) features the factory runs (Goal 3);
- maximum reuse of AR's engine, adapters, state and locking (Goal 5).

AR is MIT-licensed (brief, Constraints: Existing assets).

At `v0.6.1` (`ce610f2`), the 17 packages the factory needs hold 28,609 lines, and they import 5,409 more. Their 45,414 lines of tests pass today ([research §4 and §7](../research/2026-12-14-prodcaptain-reuse.md)). Together they provide:

- resume;
- nested state, loops and repair;
- sessions;
- the interactive handoff and the control channel;
- the run lock and durable state.

Old Factory (OldFactory) pinned AR as a forked binary, so that it would not have to keep a copy in sync (OldFactory ADR-002). The upstream is archived, so there is nothing left to keep in sync.

## Decision

- **Copy and own.**
  - Copy the 17 kept packages from `ce610f2` into `internal/engine/`: `model`, `loader`, `validate`, `prevalidate`, `runner`, `exec`, `session`, `flowctl`, `textfmt`, `stateio`, `runlock`, `runs`, `audit`, `metrics`, `control` and `config`.
  - Also copy the four packages they import: `interactive`, `pricing`, `workflowcatalog` and `engine`.
  - AR's `cli` package, which holds the Claude and Codex adapters and their shared core, becomes `internal/agentcli`.
  - ProdCaptain owns this code from now on.
- **Cut what the factory doesn't run:**
  - `agentcall`, with the MCP go-sdk and `google/jsonschema-go`;
  - `intakeroute` and `discovery`;
  - `externaluser` and `usersettings`;
  - the `measurements` contract and validator ingestion;
  - AR's built-in workflows;
  - shell and script steps;
  - the copilot, cursor and opencode adapters;
  - `cmd/agent-runner`;
  - AR's private Codex runner home (`cli/completion_plugin.go:84-408`, `cli/codex.go:100-129`).

  The details are in [architecture, Engine](../architecture.md#engine-internalengine).
- **Change the absorbed code** as changes E1–E11 in the same section describe.
- **Keep AR's MIT notice** in `internal/engine/NOTICE` and in each absorbed package's `doc.go`. This closes brief open question 7 (operator, D8).
- **Keep the tests.** The kept packages' tests come along and must keep passing. A test that depends on a cut is rewritten against ProdCaptain fixtures, or deleted, and its PR lists each deleted test.

## Consequences

- **What is owned.** One person owns about 33,000 lines they did not write. The cuts remove about 5,000 lines and two dependency trees.
- **The binary's third-party modules** are `yaml.v3`, `go-toml/v2`, `google/uuid`, `go-isatty`, `golang.org/x/sys` and `rogpeppe/go-internal`, with `go-cmp` for tests. The dependency allowlist test enforces this list.
- **Test time.** The full absorbed suite takes about 2.5 minutes. During development, `go test -short` skips the slow tests.
- **The exit stays open.** Workflows are declarative and built-ins are plain Go, so a custom sequencer remains possible (OldFactory ADR-001).

## Alternatives

- **Keep OldFactory's layering:** AR as a pinned binary, plus a Go CLI and step scripts. **Rejected.** It means:
  - two binaries;
  - a TTY requirement;
  - upgrades that break interrupted runs;
  - shell and `jq`;
  - requalification by hand.

  The brief exists to remove these.
- **Write a new minimal engine** of about 5,000 lines. **Deferred.** It would have to rebuild resume, repair, sessions, interactive handoff and durable state, which AR already tests, and the delivery risk would fall on Stage 1.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
