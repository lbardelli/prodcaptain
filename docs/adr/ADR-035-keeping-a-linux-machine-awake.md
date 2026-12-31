---
id: ADR-035
title: A milestone run keeps a Linux machine awake with systemd-inhibit
status: proposed
proposed_on: 2026-12-31
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-31-linux-compatibility-solution-architecture.md#keeping-the-machine-awake-milestoneawake
supersedes: ADR-021 (in part: its power tools, on Linux)
---

# ADR-035: A milestone run keeps a Linux machine awake with systemd-inhibit

## Status

**Proposed** on 2026-12-31, on the architecture path of the feature brief `docs/plans/linux-compatibility.brief.json`. The operator agreed to it in that run's contract update. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **ADR-021** keeps the Mac awake during a milestone run with `/usr/bin/caffeinate -i -w <driver's PID>`, and reads the battery with `/usr/bin/pmset -g batt`. Both are macOS only.
- **The feature brief left open** whether a Linux machine is kept awake, or the run goes on with the existing warning (J3b.6).
- **No cgo and no new module** (ADR-031).

## Decision

- **Keeping awake.** On Linux, `milestone.awake` starts `/usr/bin/systemd-inhibit --what=sleep:idle:handle-lid-switch --who=ProdCaptain --why=<run> --mode=block <self> internal wait-pid <driver's PID>`, once per driver. `prodcaptain internal wait-pid` exits when the driver ends, matched by its process identity, so the lock is held only for the driver's lifetime.
- **Battery.** The machine is on battery when a `Battery` supply exists under `/sys/class/power_supply` and no `Mains` supply is `online`.
- **Failure.** When logind refuses, as it may over SSH, or `systemd-inhibit` is missing, the existing warning applies, worded "keep this machine on power and awake". The step stays OK, and the run goes on.
- **macOS is unchanged.**

## Verification before code depends on it

Not fetched when the design was made. That `--mode=block` with these `--what` values is allowed by default for an active local session is checked by the acceptance's `--full` run on both distributions (ADR-034).

## Consequences

- `systemd-inhibit` joins the technology set, for Linux only.
- A Linux run started over SSH may only warn.

## Alternatives

- **Only the warning on Linux:** a milestone run overnight would stop progressing when the machine sleeps.
- **The logind D-Bus API from Go:** needs a D-Bus client module, outside the dependency allowlist.

## Approval record

- Proposed: 2026-12-31, architecture path for `linux-compatibility` (`contract-doc-update`).
- Accepted as an ADR: pending the operator's approval of the PR.
