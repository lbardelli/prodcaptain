---
id: ADR-024
title: A project's checks can use its own runtime, a Lima VM with Docker Engine, through the run's check service
status: proposed
proposed_on: 2026-12-28
accepted_on: null
accepted_commit: null
deciders: operator
issue: 258
evidence: null
supersedes: null
---

# ADR-024: A project's checks can use its own runtime, a Lima VM with Docker Engine, through the run's check service

## Status

**Proposed** on 2026-12-28, with issue #258, in a milestone run's round. It extends [ADR-014](ADR-014-sandboxed-certification-checks.md), which stands for every check that doesn't use the runtime. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **Checks that need services can't run.** ADR-014 runs every check under the seatbelt, with no network unless the check has `network: true`. A check that needs a local database, such as a Supabase reset and its SQL tests, can't run there, so an issue that needs one stops before it is verified (#258).
- **Codex can't run a check at all.** The seatbelt can't nest inside Codex's sandbox, so a Codex implementer is never offered `prodcaptain check`.
- **The brief allowed no container or external runtime,** and ProdCaptain has no daemon.
- **The operator's decision** (2026-12-28). The technology is Lima: each project that needs it gets a dedicated Linux VM with its own Docker Engine, apart from the operator's Docker Desktop. ProdCaptain may require Lima installed with Homebrew. A proof on a real Mac must confirm that it works with Supabase and with both agent providers.

## Decision

- **The check service.** An agent never starts a check itself. `prodcaptain check <id>`, `prodcaptain task <id>` and `prodcaptain exec -- <command>` ask the run, through the check service's own socket, apart from the run's control socket, as Codex's permission profile allows one socket alone, with the token of the edit step that is running. The agent gets them in `PRODCAPTAIN_CHECK_SOCKET`, `PRODCAPTAIN_CHECK_RUN`, `PRODCAPTAIN_CHECK_STEP` and `PRODCAPTAIN_CHECK_TOKEN`. The driver runs the command, under the seatbelt or in the project's VM, and returns its output and exit status. It refuses a request from another step or run, or after the step ended. Claude and Codex use the same path, in implementation, check repair and review fixes, and the seatbelt never nests inside Codex's sandbox. Agent results are never evidence.
- **An optional runtime per project.** A profile's `runtime` (`lima`) gives the project one VM, `prodcaptain-<project>`, under `LIMA_HOME=~/.prodcaptain/lima/`, with Docker Engine inside it. The operator's Lima instances and Docker Desktop are never touched. A profile with no runtime works as before.
- **Started by a run, stopped with it.** The run starts the VM when a check, task or `exec` command first needs it, reuses it for the rest of the run, and stops it, with every service it started, whenever the driver exits: on completion, failure, a park or Stop. The VM's disk keeps the image cache between runs. ProdCaptain stays one binary with no daemon. A run uses only a VM it started itself, so the VM has one owner at a time. A milestone run lends each child its worktree claim, never its VM: before it drives a child, it stops what it started itself in the VM, such as with its round's checks, and the child starts the VM again as its own when a check needs it. Before it acts on a child's outcome, it also stops what the child's own cleanup left (#82). A VM another run, a crashed run or the operator started is still refused.
- **What the guest sees.** The worktree's files, without its git metadata, and the guest's own disk. Never the operator's home, credentials, Docker socket or other worktrees. Service traffic stays inside the guest, and the guest reaches the internet only when the runtime has `network` on.
- **Tasks.** A task is an operation the operator registers, with an ID, a command and a timeout, such as a database reset; a `service` task keeps running until the run stops it. A check or task marked `runtime` runs in the guest; any other runs under the seatbelt. `exec` runs one-off commands in the guest, to build, test and diagnose. The operator configures the runtime, the tasks and the checks with the CLI.
- **Required checks from the issue.** An issue's `Required checks:` line adds its IDs to the profile's required checks. Preflight refuses an unknown ID, or a missing tool, before the agent starts, naming the fix.
- **Certification from clean state.** A runtime check names its setup tasks, and certification always runs them first. The factory runs every required check again on the exact tree it commits, before the PR opens and before each review fix is pushed, within the check-repair budget. It records each check's ID, result, log and artifacts, and the readiness comment cites them. A check that can't run, as on a VM that can't start, is never a pass.
- **The probe.** Before the run first uses the VM, and in `doctor`, a probe from a command in the guest and from a container checks the isolation above. A failed probe refuses the runtime, with a next action.
- **Pinned and checked, never installed.** `pins.go` names the minimum Lima version. `doctor` and preflight check it for a project with a runtime, with `brew install lima` as the fix. No Go module is added.

## Proof

<!-- prodcaptain:later proof -->
Run by hand on 2026-12-28, on an Apple M5 Max with 36 GB of memory and macOS 27.2.1, before the runtime was built: an agent step can't start a VM. A small stand-in served the check service on a Unix socket, with a token, and ran each command in the VM. The project was an exported copy of one with a local Supabase of nine containers, 7 SQL test files and one planted bug. The VM's settings the proof used are built into `internal/lima/template.go`.

**Lima meets the decision.**

| What | Result |
| --- | --- |
| Claude Code 2.1.332 | Saw the SQL check fail (exit 3), read the assertion's message, fixed the migration, ran the reset task, and passed the check in the same session, in 47 s |
| Codex 0.177.4 | The same, in 29 s, from inside its own sandbox. An earlier try stopped to ask a question, as its prompt allowed it only the two commands |
| Requests the service must refuse | A wrong token and an unknown ID were refused |
| VM creation, first time | 80 s, with the image download and the Docker Engine install |
| Supabase start, first time | 38 s, with its images |
| VM stop, then start | 5 s, then 6 s; the containers come back by themselves |
| Database reset; SQL tests | About 7 s; under 1 s |
| Memory | 8 GiB given to the VM; the VM's process on the Mac used 8.2 GB, as the guest's file cache fills it. In use inside the guest: 1.9 GB, of which the containers about 1.1 GB |
| Disk | 11 GB |

**Isolation**, each tried from a command in the guest and from a container:

| Tried | Result | Enforced by |
| --- | --- | --- |
| The operator's home, credentials and `.git` | Not in the guest | No mounts; the files are copied in without `.git` |
| A port on the Mac's `127.0.0.1` | Refused, from a privileged container on the guest's network too. The guest's root user does reach it, so the rule is what stops it | nftables in the guest, which `runner` can't change |
| The operator's network | Refused | The same |
| The internet and DNS, `network` off | Refused, while the database reset and the SQL tests pass from the cached images | The same |
| The run's own database, from the guest and a container | Reached | |
| The guest's ports from the Mac | Closed | Lima's port forwarding ignored |
| Root in the guest, from `runner` or a privileged container | Refused | No `sudo`; rootless Docker Engine |

**What the proof changed in the settings:** DNS had to be refused for every guest user, as the resolver runs as its own; dropped traffic made `npx` hang, so it is rejected; and a project's tool that looks for updates, as `npx` does, needs its offline mode when `network` is off.

**Versions:** Ubuntu 26.04 (image of 2026-12-12), Docker Engine 29.10.2 rootless, Lima 2.3.2, which is the minimum version. How each provider reaches the service: [Agents, roles and accounts](../architecture.md#agents-roles-and-accounts).
<!-- prodcaptain:end proof -->

## Consequences

- A project's checks can use local services, and both providers can run checks while they work.
- The brief, the architecture and the Technology set gain an optional runtime; ProdCaptain itself still needs none.
- Each run that uses the VM, and each resume, pays its start-up time, and the memory the proof records.
- `sandbox-exec` stays the boundary of every check outside the VM, as ADR-014 has it.
- If the proof shows Lima can't meet this decision, #258 changes the decision itself, which then waits for **Approve and merge** (J3b.7), never a merge on this round's approval.
- Mobile test devices build on this service: [ADR-025](ADR-025-mobile-test-devices.md).

## Alternatives

- **The operator's Docker Desktop:** it shares the operator's containers, images and credentials with the project's code.
- **Another container engine on the Mac:** every engine on macOS runs its containers in a VM; Lima gives ProdCaptain a VM per project that it alone owns.
- **Let the agent run `docker` or `limactl` itself:** the agent would reach the VM outside the run's control, and Codex still couldn't from its sandbox.
- **A VM that stays up between runs:** faster starts, but a process that outlives the run, which the brief rules out.

## Approval record

- Proposed: 2026-12-28, with issue #258, in a milestone run's round.
- Accepted as an ADR: pending the operator's approval of the PR.
- Amended: 2027-01-02, so that a milestone run stops what it started in the VM, and on its test devices, before each child it drives, as a child was refused the VM its milestone run's round had started (#82).
