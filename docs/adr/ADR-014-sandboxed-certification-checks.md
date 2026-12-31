---
id: ADR-014
title: Factory-run certification checks run in the seatbelt too
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#built-in-steps-internalsteps
supersedes: null
---

# ADR-014: Factory-run certification checks run in the seatbelt too

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it.

**Superseded in part** by [ADR-032](ADR-032-linux-check-sandbox.md): on Linux, the check sandbox is namespaces that `prodcaptain` sets up itself, not the seatbelt, and it nests. The rules of this decision, and the seatbelt on macOS, are unchanged.

## Context

The brief sets three rules for checks:

- factory-run checks are the only certification;
- an agent runs checks only in a sandbox with no network, no git metadata and no credentials;
- a missing check is never reported as a pass.

The earlier product runs its certification checks with the operator's full rights, and those checks execute code an agent has just written. A test file could therefore read `~/.ssh`, or push with the operator's `gh` sign-in, even though the agent itself can do neither.

It already runs agent checks under a seatbelt profile. The operator decided on 2026-12-14 that certification checks run in the sandbox too.

## Decision

- **The same seatbelt profile.** Certification checks (`checks.run`, keyed by the candidate tree's SHA) run under the profile used for `prodcaptain check`, with three differences:
  - `HOME` is a persistent check home per project, `~/.prodcaptain/checkhome/<project>/`, so build and module caches survive between runs;
  - the folders on `PATH` and the toolchain folders are readable, and credential paths are always denied;
  - network is denied unless the profile marks that check `network: true`.
- **A network hint.** A check that fails with a network error gets the next action "this check may need `network: true`".
- **The self-test.** `doctor`, and the start of every editing run, probe the sandbox's boundaries. A failed probe refuses the run, with a next action.
- **Nesting.** The seatbelt can't nest. A test that calls `sandbox-exec` itself first probes it with a trivial profile, and skips when the probe fails.
- **The release tool** runs the full set unsandboxed, on merged code only, so no test is skipped there.

## Consequences

- **First setup.** Some projects' checks will fail in the sandbox at first, because of network access, caches or toolchains under the home folder. The next action names `network: true`, or the folder to allow.
- **`sandbox-exec` is deprecated,** with no removal date. The self-test fails closed, so a macOS update that breaks the seatbelt stops checks visibly. Certification then can't run until the seatbelt works again, or this decision is superseded.
- **The security baseline** records this decision as a requirement.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
