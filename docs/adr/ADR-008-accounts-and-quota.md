---
id: ADR-008
title: Accounts are sign-in folders; switch only on a structured quota signal
status: proposed
proposed_on: 2026-12-14
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/architecture.md#agents-roles-and-accounts
supersedes: null
---

# ADR-008: Accounts are sign-in folders; switch only on a structured quota signal

## Status

**Proposed** on 2026-12-14, in project inception. It is accepted when the operator approves the PR that adds it. It names a feasibility spike, below, whose result is recorded here.

## Context

**What the brief asks for:**

- Each provider can have up to three accounts, and a run moves to the next one on quota.
- Accounts switch only on a quota error the provider reports.
- If a CLI can't keep each account's sign-in separate, or can't tell quota errors apart from other failures, that provider is limited to one account until it can.
- Each provider CLI does its own sign-in, and ProdCaptain never reads, copies or stores tokens.

**The operator's decision (2026-12-14):** up to three accounts per provider. *Amended 2026-12-30:* only the operator's own accounts, as the providers' terms require.

**What each CLI reports:**

- **Claude Code** reports quota in structured fields: `rate_limit_event` and the `result` message's `api_error_status`. One open bug exits with only text.
- **Codex** `exec` reports only the message text. `codex app-server` exposes the account's limits through `account/rateLimits/read`.
- **Separate sign-ins.** Each CLI keeps a separate sign-in per `CLAUDE_CONFIG_DIR` or `CODEX_HOME` folder.

## Decision

- **Accounts are sign-in folders.**
  - Account 1 is the CLI's default sign-in, with `CLAUDE_CONFIG_DIR` and `CODEX_HOME` unset.
  - Accounts 2 and 3 use `~/.prodcaptain/accounts/<provider>/<n>/`, which ProdCaptain creates empty.
  - Sign-in and status go only through the CLI's own commands (`prodcaptain account login` and `account status`).
  - A path guard fails any ProdCaptain access under a sign-in folder, except the reads the absorbed adapters need (change E5), and `prodcaptain skills link` ([ADR-013](ADR-013-native-skill-distribution.md), #80), which may create `<sign-in folder>/skills`, and the sign-in folder itself when it is missing, read the links there, and link each skill to `~/.prodcaptain/skills/current/<name>`. Nothing else under a sign-in folder.
- **Switch only on a structured quota signal.** When the only signal is message text, the run stops with `quota` and never switches.
  - For Codex, a text match is confirmed by probing the failing account with `codex app-server` `account/rateLimits/read`. The quota is confirmed when `ordinaryUsageAllowed == false` or `rateLimits.rateLimitReachedType` is set. A match the probe can't confirm stops the run.
  - The signal table is in [architecture, Agents, roles and accounts](../architecture.md#agents-roles-and-accounts).
- **A switch:**
  - marks the account exhausted until its reset, in `~/.prodcaptain/state/quota.json`;
  - picks the next account of the same provider, in the pinned order;
  - restarts the step in a new session, with the same model and effort;
  - records the switch.

  With no account left, the run parks with `quota{resets_at}`. ProdCaptain never resumes a session that another account started.
- **The qualification belongs to the pinned CLI version** ([ADR-015](ADR-015-install-cli.md)). On any other version, a quota signal only stops the run.

## Feasibility spike

The spike runs in Stage 3, before account rotation is built, on the copies `install-cli` installs. For each provider, it records fixtures from the pinned version in `internal/agentcli/testdata/<provider>/<version>/`.

**Pass conditions, per provider:**

1. **Separate sign-ins.** With accounts 1 and 2 signed in to different identities, each account's status reports its own identity. A step run on account 2 uses account 2's sign-in.
2. **Claude Code: structured quota signals.** On a real limit, the pinned version emits a structured quota signal: `rate_limit_event` with `status == "rejected"`, or `result` with `api_error_status == 429` and `usage_limit_reached`.
3. **Codex: the probe.** On the pinned version, `account/rateLimits/read` returns `ordinaryUsageAllowed` for the active account, and `rateLimitReachedType` when a limit is reached.

**Outcome.**

- A provider that passes may have up to three accounts.
- A provider that fails stays at one account until a pinned version passes.
- The result for each provider is recorded below. A failed spike limits that provider; it does not stop the release.

**Result:** not run yet.

## Consequences

- **Terms.** Anthropic's and OpenAI's consumer terms forbid sharing account logins. A provider can suspend an account that someone other than its owner uses, and that risk falls on the owner. ProdCaptain never handles credentials, each owner signs in through the CLI's own login, and the user guide states the risk.
- **The probe's cost.** It is one short `codex app-server` call after a text match. It only reads limits, so it uses no quota.
- **CLI upgrades.** Fixtures are recorded per CLI version, so every CLI upgrade is a deliberate change that records them again.

## Alternatives

- **Codex turns through `codex app-server`,** which gives a structured quota signal directly. Rejected for turns: it needs a new adapter, and its support for output schemas and permission profiles is not verified. It is adopted as the quota probe only.
- **Switching on a message-text match,** as the earlier product's Milestone Runner does. Rejected: that switches on a guess, which the brief forbids.

## Approval record

- Proposed: 2026-12-14, project inception (`contract-doc-update`).
- Accepted: pending the operator's approval of the PR.
- Spike result: pending (Stage 3).
