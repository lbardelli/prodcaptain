---
id: ADR-032
title: On Linux, the check sandbox is namespaces the binary sets up itself
status: proposed
proposed_on: 2026-12-31
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-31-linux-compatibility-solution-architecture.md#linux-check-sandbox-internalfactorysandbox-linux-half
supersedes: ADR-014 (in part: its mechanism on Linux)
---

# ADR-032: On Linux, the check sandbox is namespaces the binary sets up itself

## Status

**Proposed** on 2026-12-31, on the architecture path of the feature brief `docs/plans/linux-compatibility.brief.json`. The operator agreed to it in that run's contract update. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **The seatbelt is macOS only.** ADR-014 runs agent checks and certification checks under a seatbelt profile (`/usr/bin/sandbox-exec`), which Linux doesn't have.
- **The boundaries must stay the same** on Linux: no writes outside the worktree, the check home and the private temp; no writes to `.git`, and no reads of it for agent checks; no reads of credentials or other home files; no network unless the check has `network: true`; no environment variable outside the documented list. The Keychain boundary's Linux counterpart is the Secret Service on the D-Bus session bus, a path-named socket at `/run/user/<uid>/bus`.
- **Constraints.** No cgo, no new Go module, no new required tool or daemon (ADR-031, D11).

## Decision

- **Mechanism.** `prodcaptain` re-executes itself as `prodcaptain internal sandbox-init`, in new user, mount, PID and IPC namespaces, and a new network namespace unless the check has `network: true`. The spec goes over a pipe as JSON, never on the command line.
- **Inside**, before the check runs:
  - the host's `/` is bound read-only (`mount_setattr` with `AT_RECURSIVE`);
  - empty `tmpfs` mounts hide the home folder, `/run` (the D-Bus session and system buses, keyring and agent sockets), `/tmp`, `/var/tmp`, `/dev/shm`, each credential path outside the home folder and the run-state folder;
  - the worktree, the check home, the private temp and the spec's writable folders are bound back read-write; `PATH` tool folders read-only; `/run/systemd/resolve` read-only with `network: true`. A credential path is never bound back;
  - the git paths are bound read-only, or hidden for agent checks;
  - a new `proc` and a minimal `/dev`, then `pivot_root`;
  - `PR_SET_NO_NEW_PRIVS`, and a Landlock ruleset that scopes abstract unix sockets and signals when the kernel has Landlock ABI 6 or later;
  - the check runs as the operator's own uid, with no capabilities, in a nested user namespace, and can't undo the mounts.
- **Cleanup.** `sandbox-init` is PID 1 of its namespace: when it exits, the kernel ends every process left in it.
- **Below Landlock ABI 6,** a `network: true` check can reach the host's abstract unix sockets. `doctor` and run start warn, naming the kernel and the ABI; it is never a refusal (*operator*, 2026-12-31).
- **The self-test** keeps the six seatbelt boundaries, with `~/.claude/.credentials.json` as the planted credential and a Go probe helper (`prodcaptain internal sandbox-probe`) for the network. It adds three Linux boundaries: the D-Bus session bus, reads through `/proc/<pid>/root`, and, at ABI 6 or later, an abstract socket. It runs in `doctor` and at the start of every editing run, as on macOS.
- **The Ubuntu fix** (*operator*, 2026-12-31). Ubuntu 24.04 restricts unprivileged user namespaces with AppArmor. When `doctor` finds `kernel.apparmor_restrict_unprivileged_userns=1`, its one fix action sets it to 0, now and in `/etc/sysctl.d/`. The user guide states that this lifts the restriction for every program on the machine.
- **No fallback.** A failed probe gives `ErrSandboxUnavailable`, and the run parks with its fix. A check never runs outside the sandbox.
- **Nesting.** User namespaces nest, so on Linux the sandbox's own tests run inside the check sandbox. The seatbelt keeps its probe-and-skip.
- **ADR-014's rules are unchanged**, and so is the seatbelt on macOS: only the Linux mechanism is new.

## Verification before code depends on it

Not fetched when the design was made. The sandbox issue's first task runs the self-test on Ubuntu 24.04's 6.8 kernel, an HWE kernel and Fedora 44, in the Linux suite (ADR-033) and on the acceptance machines (ADR-034):

- unprivileged user namespaces and `mount_setattr` on both distributions' kernels;
- Landlock ABI 6 for abstract-socket scoping;
- the mounts being locked against the less-privileged namespace;
- the AppArmor restriction on stock Ubuntu 24.04, and `doctor` naming the sysctl.

## Consequences

- About 700 lines of careful Linux code, proven on four CI legs and on the acceptance machines.
- On Ubuntu, the operator lowers the machine's protection against user-namespace kernel exploits. The security baseline should record this the next time it runs.
- A container started with Docker's default seccomp profile can't make namespaces: ProdCaptain refuses editing runs there, with its fix.

## Alternatives

- **bubblewrap:** a new required tool at varying versions, with the same Ubuntu restriction, and still needing our probe and Landlock scoping. Rejected.
- **Landlock and seccomp only:** can't deny `.git` inside the worktree, can't hide the path-named D-Bus socket on a 6.8 kernel, and leaves `/proc/<pid>/root` open. It fails the boundary tests. Rejected.
- **An AppArmor profile for the binary in place of the sysctl:** has to be kept in step with the binary's path. Not chosen (*operator*, 2026-12-31).

## Approval record

- Proposed: 2026-12-31, architecture path for `linux-compatibility` (`contract-doc-update`).
- Accepted as an ADR: pending the operator's approval of the PR.
