---
date: 2026-12-31T01:10:08+0000
researcher: Claude (designer role, ProdCaptain run 20261231-005835-e1fd46)
git_commit: ef2962269bf10c85308ed4ad88777f7d63de3b4c
branch: main
repository: lbardelli/prodcaptain
topic: "Linux compatibility (Ubuntu 24.04 and Fedora 44, amd64 and arm64): the codebase as it is today"
tags: [research, codebase, linux-compatibility, platform-guard, engine, interactive, runs, check-sandbox, seatbelt, accounts, install-cli, update, release-tool, ci, doctor, milestone, lima, devices, vscode]
status: complete
last_updated: 2026-12-31
last_updated_by: Claude (designer role, ProdCaptain run 20261231-005835-e1fd46)
---

# Research: Linux compatibility (Ubuntu 24.04 and Fedora 44, amd64 and arm64): the codebase as it is today

**Date**: 2026-12-31T01:10:08+0000
**Researcher**: Claude (designer role, ProdCaptain run 20261231-005835-e1fd46)
**Git Commit**: ef2962269bf10c85308ed4ad88777f7d63de3b4c
**Branch**: main
**Repository**: lbardelli/prodcaptain

## Research Question

Research the codebase for the feature brief `docs/plans/linux-compatibility.brief.json` (rendered as `docs/plans/linux-compatibility.brief.md`). The brief's goal is to run the existing ProdCaptain CLI and VS Code extension on Ubuntu 24.04 and Fedora 44, on amd64 and arm64. It needs a Linux check sandbox that enforces the same boundaries as the macOS seatbelt, one container test suite that runs locally and in one GitHub Actions matrix, and a Go workflow engine that stays independent of the CLI and VS Code interfaces.

This document maps what exists today for each of the brief's architecture areas and journey changes. It answers where the code stands on each, with `path:line` references. It recommends nothing and chooses nothing. Choices are left to the design steps that follow (solution architecture and contract-doc-update).

Web research was not run: the run's factory contract excludes it. Vendor facts are left as open questions. These include the names of Claude Code's and Codex's Linux artifacts, Landlock ABI levels, bubblewrap behaviour, GitHub's `ubuntu-24.04-arm` runners, Fedora 44 images and Codex's Linux sandbox.

## Preconditions

- **Contract documents read:**
  - brief: `docs/brief.md#Non-goals`, `#Constraints` (Deployment and configuration, Security, Implementation), `#Release scope`
  - user_journey: `docs/journeys.md#J1 — Configure a project` (J1.2, J1.3, J1.5), `#J8 — Start a project from scratch` (J8.3), `#J3 — Deliver an issue` (J3.4, J3.5), `#J3b — Deliver a milestone` (J3b.6), `#J5 — Recover` (J5.2, J5.3)
  - architecture: `docs/architecture.md#Constraints`, `#Runtime model`, `#CLI (internal/app)`, `#Engine (internal/engine)`, `#Built-in steps (internal/steps)`, `#Agents, roles and accounts`, `#Project runtime and test devices`, `#CLI installer (internal/install)`, `#Factory core (internal/factory)`, `#Extension interface (CLI commands and watch)`, `#VS Code extension (vscode/)`, `#Doctor and leak check (internal/doctor)`, `#Update and extension install (internal/update, internal/extension)`, `#Release tool (tools/release)`, `#Restart and recovery`, `#Storage and data`, `#Processes and environment`, `#Repository and package layout`, `#Checks`, `#Release, signing and acceptance`, `#External constraints`, `#Technology set`, `#Production requirements`, `#Security`
  - adr_dir: `docs/adr/ADR-002-run-process-model.md`, `ADR-008-accounts-and-quota.md`, `ADR-009-interactive-steps-attach.md`, `ADR-010-local-release-and-ssh-signing.md`, `ADR-014-sandboxed-certification-checks.md`, `ADR-015-install-cli.md`, `ADR-019-interactive-steps-ask-in-the-box.md`, `ADR-021-unattended-milestone-runs.md`, `ADR-024-project-runtime-for-checks.md`, `ADR-025-mobile-test-devices.md`, `ADR-026-hosted-ci-and-protected-refs.md`, `ADR-029-local-or-hosted-ci.md`
- **Missing roles:** none. The profile maps `brief`, `user_journey`, `architecture` and `adr_dir`, and all four exist.
- **Existing doc-vs-code drift:**
  - `docs/architecture.md#Agents, roles and accounts`, at line 367 ("Pinned CLI versions", "It also names the minimum `gh` version"), says the minimum `gh` version is in `internal/agentcli/pins.go`. In the code, `pins.go` holds only `MinLimaVersion` (`internal/agentcli/pins.go:47`). The minimum `gh` version is `MinGHVersion = "2.72.0"` at `internal/doctor/run.go:32`, used by doctor's tool table at `internal/doctor/checks.go:133`.
  - No other doc-vs-code drift was found in the areas this brief touches. See Historical Context for one doc-vs-doc difference: the architecture's check-service-reach block cites ADR-024's proof, but that proof doesn't contain the details.

## Summary

ProdCaptain today is built, tested, released and refused-elsewhere as a darwin/arm64-only product. The pieces the brief touches look like this:

1. **Platform guard.** Every command passes `platformGuard` (`internal/app/app.go:463-468`, called at `:300`). It accepts only `darwin`/`arm64` and refuses everything else with kind `unsupported_platform`, naming the platform it found. Doctor's `platform` check (`internal/doctor/checks.go:89-96`) and Home's labels (`internal/app/home.go:624`) repeat the same rule. `TestPlatformGuard` (`internal/app/app_test.go:79-102`) asserts that linux/amd64 and linux/arm64 are refused.

2. **A `GOOS=linux` build would not compile today.** This is a static reading of the build constraints; no build was run.
   - Five functions exist only in `//go:build darwin` files and have no Linux counterpart:
     - `ReadProcessIdentity` (`internal/engine/interactive/identity_darwin.go:11`)
     - `classifyWaitStatus` (`wait_darwin.go:7`)
     - `readTerminalModes` and `writeTerminalModes` (`terminal_darwin.go:7`, `:11`)
     - `waitForExit` and `groupEnded` (`internal/engine/exec/process_exit_darwin.go:26`, `:47`)
   - They are called from `darwin || linux` files in `interactive` and `exec`. `ReadProcessIdentity` and `ProcessIdentityMatches` are also called from unconstrained files in `internal/runs`, `internal/lima`, `internal/devices`, `internal/factory/checks` and `internal/factory/claim`.
   - Unconstrained files also use darwin/BSD-only `x/sys/unix` symbols:
     - `internal/devices/companion.go:28`, `:35`: `SysctlKinfoProcSlice`, `SysctlRaw`
     - `internal/ptytest/ptytest.go:61`, `:67`: `TIOCPTYGRANT`, `TIOCPTYUNLK`, `TIOCPTYGNAME`
     - `tools/release/release.go:719`, `:917`, `:943`: `TIOCGETA`, `SysctlKinfoProc`, `TIOCSETA`
     - `tools/release/lead.go:189`, `:194`: `SYS___PTHREAD_SIGMASK`
   - The architecture's Cut table records that the absorbed Linux files were deleted (`docs/architecture.md:182`). The shared `darwin || linux` files stayed, so what's missing today is only the Linux half of each per-OS split.

3. **The runtime model is POSIX-generic except for process identity and wait handling.**
   - Generic POSIX parts:
     - the detached driver (`Setsid`, `internal/runs/driver.go:764`)
     - the run lock (`syscall.Flock`, `internal/engine/runlock/flock_unix.go:12`)
     - process groups (`Setpgid`)
     - SIGTERM then SIGKILL after a 3 s grace (`internal/engine/exec/process_supervision_unix.go:127-170`; `internal/engine/interactive/process.go:21`, `:234-260`)
   - Darwin-specific parts:
     - start-time identity, through `kern.proc.pid` (`P_starttime`)
     - group-end detection, through `kern.proc.pgrp` with `SZOMB`
     - the `waitid` siginfo layout
     - the terminal ioctls (`TIOCGETA`/`TIOCSETA`)

4. **Engine independence.** No package under `internal/engine` imports `internal/app`. The engine imports `internal/agentcli`, `internal/steps` and `internal/schema` from outside itself.

5. **The check sandbox is macOS Seatbelt only.**
   - `internal/factory/sandbox` (no build constraint) writes a Seatbelt profile and launches `/usr/bin/sandbox-exec -D … -p <profile> /bin/sh -c <script>` (`sandbox.go:45`, `:281-384`, `:465-477`).
   - Its boundaries:
     - writes allowed only in the worktree, check home and private temp
     - `.git` write-denied, and also read-denied for agent checks
     - home reads denied apart from `PATH` tool folders
     - a credential deny list (`sandbox.go:118-122`)
     - Keychain `mach-lookup` denied (`:274`, `:338-342`)
     - CoreSimulator `mach-lookup` denied
     - Unix sockets confined
     - IP network denied unless `network: true`
   - The environment is reduced to an allowlist (`:425-459`).
   - The six-boundary self-test (`internal/factory/sandbox/selftest.go:33-115`) runs from doctor's `sandbox` check. That check is skipped when `GOOS != "darwin"` (`internal/doctor/checks.go:411-412`). It also runs from `preflight.run` for every `class: edit` workflow (`internal/doctor/preflight.go:134-152`).
   - The tests that need the real seatbelt skip when `sandbox-exec` can't be applied (`internal/factory/sandbox/sandboxtest/sandboxtest.go:20-34`).

6. **Credentials.**
   - The path guard (`internal/accounts/guard.go:112-133`) knows `~/.claude`, `~/.claude.json`, `~/.codex`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `<home>/accounts/<provider>/<n>`.
   - The agents' deny list (`internal/agentcli/readonly.go:62-107`) covers `~/.ssh`, `~/.config/gh`, `~/.gitconfig`, `~/.config/git/credentials`, `~/.git-credentials`, `~/.netrc` and the sign-in folders.
   - Nothing in Go names `.credentials.json`. The P5 lint test forbids it, along with `auth.json` and Keychain APIs (`internal/agentcli/credential_access_test.go:15-22`).
   - The Codex check-service socket is passed in its resolved form, which on macOS is `/private/tmp/…` (`internal/agentcli/codex.go:118`; `internal/factory/checks/service.go:178-197`).

7. **Artifacts and distribution are hard-coded to darwin-arm64.**
   - Pins: `darwin-arm64/claude` and `codex-package-aarch64-apple-darwin.tar.gz` (`internal/agentcli/pins.go:33`, `:38`).
   - Claude manifest key: `Platforms["darwin-arm64"]` (`internal/install/install.go:415`).
   - Update tarball name: `prodcaptain-<tag>-darwin-arm64.tar.gz` (`internal/update/update.go:51`).
   - `update` verifies the signature with `/usr/bin/ssh-keygen` (`internal/update/update.go:43`).
   - The release build uses `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64` and refuses any other build info (`tools/release/release.go:318`, `:970`).
   - `verify-release.sh` expects the darwin-arm64 tarball and darwin build info (`.github/verify-release.sh:44`, `:59`).
   - `extension install` looks `code` up on `PATH` (`internal/app/extensioncmds.go:27`), with no platform path.

8. **CI.**
   - `.github/workflows/ci.yml` runs the Go and extension jobs on `macos-26` (`:43`, `:68`).
   - Its Ubuntu job analyses the darwin target with `GOOS=darwin GOARCH=arm64` govulncheck (`:100`).
   - Actions are pinned by commit SHA.
   - The dependency-allowlist test reads the host's module graph, with no `GOOS` set (`internal/content/checks_test.go:74`, `:79`).
   - No test reads the import graph or classifies build-constrained files.

9. **Other macOS-only pieces the brief names.**
   - `milestone.awake` runs `/usr/bin/caffeinate -i -w <pid>` and `/usr/bin/pmset -g batt`, and turns any failure into a warning (`internal/factory/milestone/awake.go:18-19`, `:36-108`).
   - The Lima runtime and the mobile devices are reached through `limactl`, `xcrun simctl`, `idb`, `emulator` and `adb`, each with a recording stub for tests.
   - Run start never preflights them (`internal/doctor/preflight.go:146-150`).

10. **The VS Code extension has no platform branch.**
    - It finds the binary through `prodcaptain.path`, then `PATH`, then `~/.local/bin` (`vscode/src/binary.ts:37-59`).
    - It opens a terminal only when the Go spec's `shellPath` resolves to the binary itself (`vscode/src/extension.ts:497-503`). Go always sets `shellPath` to the ProdCaptain executable (`internal/app/commands.go:190-200`).
    - The integration test config is written for "this Mac": it probes `/usr/bin/sandbox-exec`, and nothing references Xvfb (`vscode/.vscode-test.mjs:6`, `:28-29`).

## Detailed Findings

### 1. Platform scope and the platform guard

- **The guard** (`internal/app/app.go:461-468`). `platformGuard(goos, goarch)` returns nil only for `darwin`/`arm64`. Otherwise it returns `KindUnsupportedPlatform` (`"unsupported_platform"`, `app.go:61`) with the message "prodcaptain runs only on macOS on Apple silicon (darwin/arm64), not on %s/%s".
  - It runs in `dispatch` at `app.go:300`, after the `--json` scan and before command lookup. Every command passes it, `version` and `doctor --leak-check` included.
  - `Main` passes `runtime.GOOS` and `runtime.GOARCH` in through `env{goos, goarch, getenv}` (`app.go:219`), so tests inject the platform.
- **Its test.** `TestPlatformGuard` (`internal/app/app_test.go:79-102`) checks that darwin/arm64 succeeds. It also checks that `version`, `doctor --leak-check` and an unknown command exit 1 on darwin/amd64, linux/arm64, linux/amd64 and windows/amd64, with and without `--json`, naming the platform and carrying the kind.
  - Most other `internal/app` tests pass `"darwin","arm64"` into `invoke` (`app_test.go:36`) or `env{}`.
- **Doctor's `platform` check** (`internal/doctor/checks.go:89-96`, registered at `internal/doctor/registry.go:321`) applies the same darwin/arm64 test, with the fix "run ProdCaptain on a Mac with Apple silicon".
  - `registry.go:221` treats it specially.
  - `doctor.Env` gets `GOOS`/`GOARCH` from `runtime` at `internal/doctor/preflight.go:72`.
- **Home** shows the result with the labels "This Mac can run ProdCaptain", "Needs an Apple silicon Mac" and "Needs Apple silicon" (`internal/app/home.go:624`).
- **Other `runtime.GOOS` reads:**
  - `internal/factory/testaudit/time.go:67`: a fallback runner label, replaced by `unix.Uname` at `:68-69`
  - `tools/startcost/main.go:461`: a report header
  - `internal/engine/runlock/runlock_test.go:392`: `windows`

### 2. What a `GOOS=linux` build meets: build constraints and platform symbols

This comes from reading the constraints and symbol definitions; no build was run.

**Files with an OS constraint.** No file uses an OS filename suffix other than `_darwin.go`, and none uses an arch constraint.

| File | Constraint | Defines |
| --- | --- | --- |
| `internal/engine/exec/process_exit_darwin.go` | `darwin` | `waitForExit(pid)` (`:26`, raw `SYS_WAITID` with `WEXITED\|WNOWAIT` and a darwin `siginfo`); `groupEnded(pgid)` (`:47`, `kill(-pgid,0)` then `kern.proc.pgrp` looking for `P_stat == 5`, SZOMB) |
| `internal/engine/exec/process_supervision_unix.go` | `darwin \|\| linux` | `AgentGroupSupervisor`, `ConfigureAgentCommand` (`:33`, `Setpgid` at `:40`), `terminate` (`:72`), `AwaitExit` (`:83`), `AwaitExitOrKill` (`:101`), `EndGroup` (`:127`), `groupEndedBy` (`:153`), `terminationGrace` (`:165`, 3 s) |
| `internal/engine/interactive/identity_darwin.go` | `darwin` | `ReadProcessIdentity(pid)` (`:11`): `unix.SysctlKinfoProc("kern.proc.pid", pid)`, returning `P_starttime` as `"%d.%06d"` |
| `internal/engine/interactive/wait_darwin.go` | `darwin` | `classifyWaitStatus` (`:7`) |
| `internal/engine/interactive/terminal_darwin.go` | `darwin` | `readTerminalModes` (`:7`, `IoctlGetTermios(fd, TIOCGETA)`); `writeTerminalModes` (`:11`, `IoctlSetTermios(fd, TIOCSETA)`) |
| `internal/engine/interactive/process.go`, `runner.go`, `terminal_process.go`, `watchdog.go` | `darwin \|\| linux` | the interactive `Supervisor`, `DirectRunner`, `RunTerminal`, `RunWatchdog`, `CleanupProcess` |
| `internal/engine/control/platform_supported.go` | `darwin \|\| linux` | `controlPlatformError()` (nil), `ensurePrivateDir` (`:19-38`, uid and 0700 checks through `syscall.Stat_t`) |
| `internal/engine/runlock/flock_unix.go` | `!windows` | `tryLock` and `unlock` through `syscall.Flock` |
| `internal/engine/stateio/durable_unix.go` | `!windows` | `SyncDirectory` |
| `internal/engine/audit/untracked_open_unix.go` | `!windows` | `openUntrackedFileNoFollow`, `rootOpenNoFollow` (`O_NOFOLLOW`) |
| `vsix_release.go` / `vsix_dev.go` | `release` / `!release` | the embedded VSIX, or nil |

Test files with constraints:
- `internal/engine/exec/process_supervision_unix_test.go` and `shutdown_signals_unix_test.go` (`darwin || linux`)
- `internal/engine/runner/resume_closed_lock_unix_test.go` and `internal/engine/stateio/durability_test.go` (`!windows`)
- `internal/agentcli/readonly_live_test.go` (`live`)

**Darwin-only symbols and their callers.**

| Symbol | Callers in `darwin \|\| linux` files | Callers in unconstrained files |
| --- | --- | --- |
| `waitForExit` | `exec/process_supervision_unix.go:87` | — |
| `groupEnded` | `exec/process_supervision_unix.go:155` | — |
| `classifyWaitStatus` | `interactive/process.go:127` | — |
| `readTerminalModes` | `interactive/process.go:191`, `runner.go:270` | — |
| `writeTerminalModes` | `interactive/process.go:200`, `:220`, `:351` | — |
| `ReadProcessIdentity` | `interactive/runner.go:121`, `terminal_process.go:77`, `watchdog.go:52` | `interactive/identity.go:7`; `internal/runs/process.go:159`; `internal/runs/driver.go:642`; `internal/runs/watch.go:94`; `internal/lima/forward.go:169`; `internal/devices/session.go:341`; `internal/factory/checks/working.go:85`; `internal/factory/claim/claim.go:83`, `:104` |

`ProcessIdentityMatches` (`interactive/identity.go:3-9`) wraps `ReadProcessIdentity`. It is called from:
- `internal/runs/control.go:182`
- `internal/lima/forward.go:77`
- `internal/devices/devices.go:249`
- `internal/factory/checks/working.go:149`
- `internal/factory/claim/claim.go:101`
- `interactive/watchdog.go:49`

The exported symbols of the `darwin || linux` files are used from unconstrained code:
- `ConfigureAgentCommand`, `AwaitExit`, `AwaitExitOrKill` and `EndGroup`:
  - `internal/runs/process.go:61`, `:138`, `:175`
  - `internal/factory/sandbox/sandbox.go:517`, `:522`, `:526`
  - `tools/release/release.go:728`, `:820`, `:861`
- `CleanupProcess`: `internal/runs/control.go:1063` and `internal/engine/runner/runner.go:610`
- `RunWatchdog`: `internal/app/agentcmds.go:114`
- `RunTerminal`: `internal/engine/exec/shell.go:18`
- `NewDirectRunner`: `internal/engine/exec/agent.go:1143`

**Unconstrained files that use darwin/BSD `x/sys/unix` symbols.** The research could not confirm this against `x/sys` v0.51.0's own per-OS files, which are outside the worktree (see Open Questions).
- `internal/devices/companion.go:28`, `:35`: `unix.SysctlKinfoProcSlice("kern.proc.uid")`, `unix.SysctlRaw("kern.procargs2")`. This finds the `idb_companion` processes.
- `internal/ptytest/ptytest.go:61`, `:67`: `TIOCPTYGRANT`, `TIOCPTYUNLK`, `TIOCPTYGNAME`, and the macOS `EREDRIVEOPEN` code at `:20`. Only tests import it: `tools/release/terminal_test.go`, `internal/runs/attach_test.go` and `internal/factory/design_test.go`.
- `tools/release/release.go:719`, `:917`, `:943`: `TIOCGETA`, `SysctlKinfoProc("kern.proc.pid")` with `P_stat`, `TIOCSETA`. `tools/release/lead.go:189`, `:194`: `syscall.SYS___PTHREAD_SIGMASK`.

`golang.org/x/sys v0.51.0` is a direct requirement (`go.mod:17`). No file imports `golang.org/x/term`. `F_FULLFSYNC`, `Statfs`, `Getrusage`, `Kqueue`, `TCGETS` and `Pdeathsig` don't appear anywhere in the Go code. Durability uses plain `os.File.Sync()` (for example `internal/engine/stateio/durable_unix.go:15`).

### 3. Runtime model: detached driver, run lock, signals, process identity, wait status

- **Detached driver.** `runs.Start` (`internal/runs/driver.go:738-769`) runs `<self> internal drive <dir> <seen>`. Stdin is `/dev/null`, output is appended to `driver.log`, and the process gets `SysProcAttr{Setsid: true}` (`:764`). Its entry point is `internalDrive` (`internal/app/runcmds.go:908-915`).
- **Run lock.**
  - `runlock.Acquire` (`internal/engine/runlock/runlock.go:88-123`) calls `tryLock`, which is `syscall.Flock(LOCK_EX|LOCK_NB)`; EWOULDBLOCK or EAGAIN means busy (`flock_unix.go:12`).
  - It checks `os.SameFile`, writes the PID and calls `Sync` (`:167-178`).
  - Status probes use their own `Flock` (`internal/runs/status.go:436-458`).
  - Other `flock` users:
    - `internal/install/install.go:218`
    - `internal/doctor/releases.go:253`
    - `internal/ghx/ghx.go:189`
    - `internal/factory/checks/working.go:74`
    - `internal/factory/publish/issues.go:141`
    - `internal/factory/criteria/criteria.go:324`
- **Stop.** `prodcaptain stop` sends SIGTERM to the driver (`internal/runs/control.go:91`), but only while the driver's recorded identity matches (`driverPID`, `:173-189`). It then polls for up to 30 s (`stopWait`, `:48`). The driver's shutdown context listens for SIGTERM, plus SIGINT and SIGHUP unless they are ignored (`internal/engine/exec/shutdown_signals.go:13-21`).
- **Agent process groups.** `runs/process.go:136-182`:
  - It configures each child through `ConfigureAgentCommand`: `Setpgid`, `WaitDelay` equal to the grace, and a `Cancel` that sends SIGTERM then SIGCONT to `-pgid`.
  - It records the child's identity right after `Start`, and ends the group if the read fails (`:155-171`).
  - It waits with `AwaitExit`, which calls `waitForExit` and leaves the child unreaped.
  - It ends the group with `EndGroup`: SIGTERM, wait up to the grace using `groupEnded`, SIGKILL, wait 1 s more, else `ErrAgentGroupSurvived` (`process_supervision_unix.go:127-151`).
- **Interactive supervisor.** `Supervisor.Terminate` (`internal/engine/interactive/process.go:234-260`) sends `Kill(-pgid, SIGTERM)`, then SIGKILL when the active-runtime timer fires. The timer pauses while the child is stopped. `DefaultTerminationGrace` is 3 s (`:21`).
- **Process identity and orphans.**
  - The identity is `PID` plus the start time string. It is stored as:
    - `model.ProcessIdentity` and `ProcessGroup` (`internal/engine/model/state.go:226`, `:233`)
    - `Lifecycle.Driver` and `Lifecycle.Groups` (`:197`, `:201`)
    - `interactive.ProcessMetadata` (`process.go:34`)
  - `CleanupProcess` (`internal/engine/interactive/watchdog.go:45-74`) kills a group only while the identity matches. It sends SIGTERM, polls `Kill(-pgid,0)` for ESRCH every 25 ms during the grace, sends SIGKILL, then waits up to 5 s.
  - Callers:
    - stop, resume and abandon, through `settle`, `endGroups` and `endOrphan` (`internal/runs/control.go:1028`, `:1048-1066`)
    - the driver's `endOrphans` (`internal/runs/driver.go:572-590`)
    - a crashed interactive attempt on resume (`internal/engine/runner/runner.go:601-618`)
    - the watchdog subprocess `prodcaptain internal watchdog --pid --pgid --start-time --grace` (`process.go:392`; `internal/app/agentcmds.go:100-115`)
- **Wait status.**
  - Interactive steps use `unix.Wait4(pid, &status, WUNTRACED|WCONTINUED)` (`process.go:116`), then `classifyWaitStatus` (`wait_darwin.go:7-20`). If the low byte is `0x7f`, the child stopped; a stop signal of `SIGCONT` is treated as "continued". Otherwise the child exited.
  - `waitStatusExitCode` (`process.go:382-390`) returns the exit status, or 128 plus the signal.
- **Other process-group code outside the engine:**
  - `internal/devices/session.go:378-391`
  - `internal/factory/testaudit/time.go:96`, `:117-127`
  - `internal/app/statusline.go:59-70`
  - `internal/lima/forward.go:84`, `:151`, `:164`
  - `internal/factory/sandbox/sandbox.go:475`
  - `internal/factory/claim/claim.go:107`

### 4. Interactive attach and terminal modes (`resume --attach`)

- **The call chain:**
  - `runs.Attach` (`internal/runs/attach.go:61`) requires a terminal on stdin (`isatty`, `:41`).
  - The engine's agent step builds `interactive.NewDirectRunner` with `Foreground: true` (`internal/engine/exec/agent.go:1143-1148`). Shell steps use `RunTerminal` (`internal/engine/exec/shell.go:124-126`).
- **Starting the child.** `startTerminalChild` (`internal/engine/interactive/runner.go:242-283`) saves the runner's termios with `readTerminalModes`. It starts the child with `SysProcAttr{Setpgid: true, Foreground: true, Ctty: fd}` (`:275`).
- **Restoring.**
  - `writeTerminalModes` restores the modes:
    - when the child stops (`process.go:200`)
    - when the terminal is handed back (`:220`)
    - in `restoreRunnerTerminal` (`:338-356`), on every supervisor exit path (`:109`, `:280`)
    - in `teardownSpawnedChild` (`runner.go:380`)
  - The foreground group uses `TIOCGPGRP` and `TIOCSPGRP` with SIGTTOU ignored (`process.go:372-380`).
  - Job control is in `forwardStop` (`:183-232`) and `recoverTerminalStop` (`:291`).
- The code saves and restores the whole termios. It never sets raw mode itself, and uses no `x/term` and no `TCGETS`.
- **The control socket.** `internal/engine/control/control.go:199-237`:
  - The folder is `<tempDir>/prodcaptain-<uid>`, and the socket is `<24hex>.sock`.
  - Paths of 104 bytes or more are refused with "exceeds macOS sun_path limit" (`:217-219`).
  - The caller fixes `TempDir: "/tmp"` (`internal/engine/exec/agent.go:1184-1188`, E10).
  - `ensurePrivateDir` requires a real folder, owned by the user, mode 0700 (`platform_supported.go:19-38`).
- **Test helpers.** The attach tests use `internal/ptytest`: macOS `/dev/ptmx` with `TIOCPTYGRANT`, `TIOCPTYUNLK` and `TIOCPTYGNAME` (`ptytest.go:26-70`). They also set `Setsid` with `Setctty` (`internal/runs/attach_test.go:81`, `internal/factory/design_test.go:415`, `tools/release/terminal_test.go:218`).

### 5. Engine independence (`internal/engine` and `internal/app`)

- `internal/engine` holds 19 package folders: `ask`, `audit`, `config`, `control`, `exec`, `flowctl`, `interactive`, `loader`, `measurements`, `metrics`, `model`, `prevalidate`, `runlock`, `runner`, `session`, `stateio`, `textfmt`, `validate` and `workflowcatalog`. `ask` has no `doc.go`; it holds `ask.go`, `hook.go` and `prompt.go`.
- **No file under `internal/engine` imports `prodcaptain/internal/app`.**
- From outside itself, the engine's non-test code imports only these:
  - `internal/agentcli`, in several packages, for example `config/config.go`, `loader/loader.go`, `exec/agent.go`, `interactive/runner.go` and `control/control.go`
  - `internal/steps`: `prevalidate/pipeline.go:19`, `model/step.go:13` and `exec/builtin.go:12`
  - `internal/schema`: `config/config.go:10` and `exec/readonly.go:17`
- `internal/steps` holds only registry types and imports none of the factory packages (`docs/architecture.md#Built-in steps (internal/steps)`). `internal/app` registers each package's built-ins at start.
- **No test checks the engine's import graph today** (see section 14).

### 6. The check sandbox (ADR-014): macOS Seatbelt

**Package.** `internal/factory/sandbox`: `sandbox.go` (612 lines), `selftest.go` (143 lines), `sandbox_test.go` and `sandboxtest/sandboxtest.go`. No file has a build constraint. `sandbox.go:475` sets `Setpgid`.

**Constants:**
- `Exec = "/usr/bin/sandbox-exec"` (`:45`)
- `EnvInSandbox = "PRODCAPTAIN_IN_SANDBOX"` (`:48`)
- `UnavailableFix` (`:51-52`, which mentions that the seatbelt can't nest and that "a macOS update may have broken it")
- `ADBPort = 5037` (`:109`)
- `CredentialStore = "Key" + "chain"` (`:127`). The name is split so that `TestNoCredentialAccess` doesn't match this file.

**Credential deny list** (`sandbox.go:118-122`):

```go
".ssh", ".gnupg", ".config/gh", ".config/git", ".gitconfig", ".git-credentials", ".netrc",
".aws", ".azure", ".config/gcloud", ".docker", ".kube", ".npmrc", ".pypirc", ".cargo/credentials.toml",
".claude", ".claude.json", ".codex", "Library/" + CredentialStore + "s",
```

`CredentialPaths` (`:131-137`) puts `/Library/Keychains` first. `ForCheck` adds `<prodcaptain home>/accounts` (`:178`). The list names `~/.claude` as a whole folder, so `~/.claude/.credentials.json` falls under it by path, but no Linux keyring or D-Bus socket is named.

**`ForCheck(home, project, worktree, network, agent, getenv)`** (`:150-183`):
- It refuses a relative `HOME`, and a worktree inside ProdCaptain's home.
- It creates the check home `<home>/checkhome/<project>` with mode 0700.
- It collects the git paths with `git rev-parse --git-dir --git-common-dir` (`:193-210`).
- It makes the `PATH` folders readable, and the parent of each folder named `bin` (`toolDirs`, `:215-236`), never the home folder or `/`.
- It resolves paths with `realPath` (`:241-255`), because the seatbelt matches `/tmp` as `/private/tmp`.

**The profile** (`Spec.Profile`, `:281-384`). Paths are passed as `-D P<n>=<path>` parameters. The rules, in order:
1. `(allow default)`.
2. Writes:
   - `deny file-write*`
   - then `allow` for the worktree, the check home, the private temp folder and the `Writable` folders
   - then `/dev/null`, `/dev/zero`, `/dev/dtracehelper`, `^/dev/tty` and `^/dev/fd/`
3. Home reads:
   - `deny file-read*` on the user's home
   - then `allow` on the writable and `PATH` folders
   - `allow file-read-metadata` on their ancestors
4. Run state: `deny file-write*` on the state folder.
5. Git paths:
   - `deny file-write*` on them, `<worktree>/.git` always included
   - with `HideGit` (agent checks), `deny file-read*` too
6. `deny file-read* file-write*` on the credential paths.
7. Keychain: `deny mach-lookup` of `com.apple.SecurityServer`, `com.apple.securityd`, `com.apple.securityd.xpc` and `com.apple.security.agent` (`:274`, `:338-342`).
8. `deny mach-lookup` of `^com\.apple\.CoreSimulator\.` for every check (`:343`).
9. Unix sockets:
   - deny every Unix socket
   - allow those under the worktree, the check home, the private temp folder and the `Writable` folders
   - allow `/var/run/mDNSResponder` only with network (`:259`, `:349-365`)
   - allow each exact `Sockets` entry
10. Without network:
    - deny IP outbound, inbound and bind (`:367-371`)
    - with `Loopback` (mobile checks), allow bind on any address and connect on `localhost` (`:372-377`)
11. Last: deny `localhost:<port>` for each `DeniedPorts` entry (`:380-382`), which includes 5037 and the emulator ports.

**Launch** (`Command`, `:465-477`):
- The argv is `sandbox-exec <-D…> -p <profile> /bin/sh -c <script> sh <args…>`.
- The working directory is the worktree.
- The environment is `Environment(getenv, CheckHome)` (`:450-459`):
  - kept variables: `PATH`, `LANG`, `TERM`, `TMPDIR`, `USER`, `LOGNAME`, `SHELL`, `LC_ALL`, `LC_COLLATE`, `LC_CTYPE`, `LC_MESSAGES`, `LC_MONETARY`, `LC_NUMERIC` and `LC_TIME` (`:425-428`)
  - added: `HOME=<checkhome>`, `xcrun_db`, `GRADLE_USER_HOME`, `GRADLE_OPTS=-Dorg.gradle.daemon=false` and `PRODCAPTAIN_IN_SANDBOX=1`
  - `TMPDIR` is replaced by the private temp folder
- `Run` (`:501-552`) makes the private folder with `shortTemp("bfc-")` under `/tmp` (`:557-563`). It supervises the process group through `engexec.ConfigureAgentCommand` with a 1 s grace (`:489`, `:517`).

**Probes.**
- `Spec.Probe` applies the spec's own profile to `/usr/bin/true` (`:574-588`).
- The package-level `Probe` applies `(version 1)(allow default)` (`:600-612`).
- The timeout is 15 s (`:567`).

**Callers.** All go through `checks.Runner.specFor` (`internal/factory/checks/checks.go:154-166`), which calls `ForCheck` and then `spec.Probe`. A failure becomes `ErrSandboxUnavailable` (`:149`).
- **`prodcaptain check <id>`** (`internal/app/checkcmds.go:28-64`):
  - It goes to the run's service when `PRODCAPTAIN_CHECK_SOCKET` is set.
  - Otherwise it calls `Runner.Agent` (`internal/factory/checks/agent.go:29-106`). That refuses inside a sandbox, refuses runtime and device checks, forces `Network = false`, and passes `agent=true` so `.git` is hidden.
- **The check service's KindCheck** (`internal/factory/checks/service.go:463-512`). It sends runtime checks to the VM. Every other check is forced off the network and runs as an agent check. Mobile checks get a grant and `mobileSpec`.
- **KindTask** (`checks/runtime.go:109-114`).
- **Certification, `checks.run`** (`internal/factory/checks/builtins.go:89-328`):
  - The network setting comes from the profile.
  - An unavailable sandbox parks the run with `UnavailableFix` (`:156-157`).
  - Each check runs through `certifyOne`, then `runTo` (`checks/runtime.go:154-200`).
- **Prepare steps** run with `Network: true` (`internal/factory/checks/prepare.go:121-133`).
- **`prodcaptain setup --diagnose`**: `internal/factory/checks/diagnose.go:305-320` and `checks/diagnose_env.go:97-165`.
- **Mobile builds**: `mobileSpec` (`internal/factory/checks/mobile.go:57-62`) adds `/usr/bin/getconf DARWIN_USER_TEMP_DIR` and `DARWIN_USER_CACHE_DIR` (`:42-53`) as writable folders.
- **Prompt composition**: `prompt.sandboxUsable` (`internal/factory/prompt/prompt.go:334-348`) names `prodcaptain check` in a prompt only when no sandbox is active and `sandbox.Probe` succeeds.

**Self-test** (`selftest.go:33-115`).
- It runs the trivial probe first, then builds a fixture under `/tmp/prodcaptain-sandbox-*`:
  - a worktree with a minimal `.git`
  - a planted `home/.config/gh/hosts.yml`
  - `home/notes.txt`
  - a planted `home/Library/Keychains/login.keychain-db`
  - `outside/.keep`
- Six boundaries:
  1. writes outside the worktree
  2. writes to `.git`
  3. reads of `~/.config/gh`
  4. reads of other files in the home folder
  5. network: `/usr/bin/nc -v -z -G 3 -w 3 1.1.1.1 443`, with the BSD `-G` flag (`:102`)
  6. the Keychain store's file
- Judging (`judge`, `:124-143`): a boundary holds only when the command failed, printed "Operation not permitted" (`:118`), and left no write target behind.
- The Keychain row notes that store lookups are denied but not probed.

**Doctor and run refusal.**
- Doctor's `sandbox` check (`internal/doctor/checks.go:401-436`, registered at `registry.go:335`):
  - returns `StatusSkipped`, "the check sandbox is macOS's seatbelt", when `GOOS != "darwin"` (`:411-412`)
  - reports a problem with `UnavailableFix` when the self-test errors
  - reports a problem with `sandboxBrokenFix` (`:404-405`) when a boundary isn't held
- `preflight.run` with `class: edit` adds `SandboxCheck` (`internal/doctor/preflight.go:134-152`), and a problem blocks the run (`:182-196`).
- Run-start prerequisites (`internal/app/runcmds.go:528-556`) run only the workflow's listed IDs plus `cli.newer_release`; `develop-issue` lists `platform`, `tool.git`, `tool.gh` and `profiles`.

**Tests.**
- `internal/factory/sandbox/sandbox_test.go`:
  - These need the real seatbelt and use `sandboxtest.Require`, which skips when the trivial probe fails, "as it can't nest" (`sandboxtest.go:20-34`):
    - `TestSelfTestHolds` (`:74`)
    - `TestLoopbackNeedsNetwork` (`:96`)
    - `TestMobileLoopbackDeniesDevicePorts` (`:209`)
    - `TestGitMetadataProtected` (`:430`)
    - `TestStateProtected` (`:476`)
    - `TestUnixSocketsConfined` (`:507`)
  - These check profile text only, or use stubs:
    - `TestProfileSocketRules` (`:138`) and `TestMobileRules` (`:164`), on profile text
    - `TestEnvironment` (`:260`) and `TestForCheck` (`:278`)
    - `TestRunEndsLeftoverProcesses` (`:375`) and `TestRunPrivateTemp` (`:406`), with stubs
    - `TestSelfTestInconclusive` (`:574`)
- `internal/factory/checks/checks_test.go`:
  - `TestCheckReadsGhConfigDenied` (`:631`) and `TestNetworkDeniedByDefault` (`:683`) need the real seatbelt.
  - `TestCheckProfileRefused` (`:595`) uses a stub.
  - `TestAppleToolsAddNoStderr` (`:156`) is also skipped without `/usr/bin/xcrun`.
- Doctor tests fix `GOOS: "darwin"` and a fake self-test (`internal/doctor/registry_test.go:44-63`). `TestSandboxSelfTestReal` (`:677`) is gated by `Require`.
- End-to-end tests swap in a fake `sandbox-exec` when the probe fails (`internal/runs/recover_test.go:47-80`, `:222-226`; `internal/factory/runskill_test.go:49-62`; `internal/factory/develop_test.go:227-231`).

**The release tool runs the full check set unsandboxed** (`tools/release/release.go:565-640`), so the seatbelt-dependent tests run there (`docs/maintainers/releasing.md:102`).

### 7. The check service and the Codex reach probe

- **Socket.**
  - `socketRoot = "/tmp"` (`internal/factory/checks/service.go:167`).
  - `privateDir` (`:178-197`) makes `/tmp/prodcaptain-<uid>` with mode 0700, checks the owner and mode, and returns the resolved path (`EvalSymlinks`), which is `/private/tmp/…` on macOS.
  - `StartService` (`:202-237`) names the socket `<24hex>.check.sock` from the run folder's path and sets mode 0600.
- **Tokens and the step check.**
  - `Access` (`:246-276`) hands out the four `PRODCAPTAIN_CHECK_*` variables.
  - `check` (`:383-405`) verifies the run, the active step and the token, in constant time.
  - Refusals go to `agent-checks/refused.jsonl` (`:417-435`).
- **Codex edit permission profile** (`internal/agentcli/codex.go:123-151`):
  - The profile is `permissions.prodcaptain-edit={extends=":workspace",filesystem={<deny>="deny"…}}`.
  - With a socket, it adds `--enable network_proxy` and `network={enabled=true,mode="limited",unix_sockets={"<socket>"="allow"},domains={}}`. Without one, it adds `network={enabled=false}`.
  - It also sets `default_permissions`, `approval_policy="never"`, and `shell_environment_policy.set.GIT_CONFIG_GLOBAL="/dev/null"`.
  - The comment at `:118` says the socket must be given as the resolved `/private/tmp/…` path.
- **Probe before a Codex edit step.**
  - `probeCodex` (`service.go:654-680`) runs once per service and calls `ProbeCodex` / `probeCodexWith` (`:696-745`).
  - That runs `codex … sandbox -- <exe> internal socket-probe <socket> <other> <port> <denied>`. It must reach the allowed socket and be refused another socket, a TCP port on 127.0.0.1, and a denied file.
  - A failure refuses the step and names Claude as the fallback.
- The live version of this probe, `TestProbeCodexLive` (`internal/factory/checks/codexprobe_live_test.go:14-22`), uses `/private/tmp` and runs only in the release tool.

### 8. Credentials, accounts and the path guard

- **Path guard** (`internal/accounts/guard.go`):
  - Allowed reads (E5) are at `:24-27`: Claude `projects/` and `settings.json`, and Codex `sessions/`.
  - Known sign-in places (`NewGuard`, `:112-133`):
    - `$HOME/.claude`
    - `$HOME/.claude.json`, with no reads allowed
    - `$HOME/.codex`
    - `CLAUDE_CONFIG_DIR` and `CODEX_HOME`
    - `<home>/accounts/<provider>/<n>`, for n = 2 and 3
  - The whole `<home>/accounts` folder is guarded too (`:113-114`).
  - The refusal names P5 and E5 (`:34-35`).
  - The `skills link` exception doesn't go through the guard (`internal/app/extensioncmds.go:48-124`).
- **install-cli's write guard** (`internal/install/guard.go:110-119`) forbids writes in `~/.claude`, `~/.claude.json`, `~/.codex`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `<home>/accounts` and every `PATH` folder.
- **Agents' deny list** (`internal/agentcli/readonly.go`):
  - `credentialFiles` (`:62-69`): `.ssh`, `.config/gh`, `.gitconfig`, `.config/git/credentials`, `.git-credentials` and `.netrc`.
  - `CredentialPaths` (`:78-107`) adds `~/.claude`, `~/.codex`, `<prodcaptainHome>/accounts`, and any explicit `CLAUDE_CONFIG_DIR` and `CODEX_HOME`. Each path is listed both as given and resolved, "because the macOS sandbox matches resolved paths" (`:75-77`).
  - The driver builds the list in `readOnlyDeny` (`internal/runs/driver.go:876-893`) and passes it as `ReadOnlyDeny` (`:223`).
  - It is used for Codex edit steps (`CredentialDeny`, `internal/engine/exec/agent.go:988`) and for the read-only roles of both providers (`:995`).
- **Claude read-only roles** get `--settings {"disableAllHooks":true,"permissions":{"deny":[Read(//p), Read(//p/**)…]}}` (`internal/agentcli/claude.go:189-210`; `readonly.go:146-152`). Claude edit steps get no deny rules in `--settings` (`claude.go:151-154`).
- **Codex read-only roles** get `permissions.prodcaptain-read-only={filesystem={":root"="read",<p>="deny"…},network={enabled=false}}` (`readonly.go:157-165`; `codex.go:173-177`).
- **Names and the P5 lint test.**
  - No Go source names `.credentials.json`.
  - `TestNoCredentialAccess` (`internal/agentcli/credential_access_test.go:14-59`) fails on these terms in any `.go` file of the module, case-insensitively: `"auth" + ".json"`, `".credentials" + ".json"`, `"key" + "chain"`, `"Sec" + "Item"`, `find-generic-password` and `find-internet-password`. It skips `.git`, `node_modules`, `vendor` and `.factory`.
  - The tests spell the name in parts: `internal/accounts/accounts_test.go:20`, `internal/agentcli/claude_statusline_test.go:96-98`, `internal/agentcli/account_home_test.go:164`.
- **Environment cleanup** (`internal/factory/selection/selection.go`):
  - `billingVars` (`:76-79`) and `alwaysDropped` (`:85-90`, `GH_TOKEN`, `GITHUB_TOKEN`, `CLAUDECODE`, `CLAUDE_CODE_*`, `CODEX_SQLITE_HOME`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME`).
  - `CleanEnv` (`:136`).
  - `accounts.ChildEnv` (`internal/accounts/accounts.go:79-85`) adds the account's own variable.
- **Account 1 and the Keychain.** The architecture records that, for account 1, `CLAUDE_CONFIG_DIR` and `CODEX_HOME` stay unset, because "setting `CLAUDE_CONFIG_DIR=~/.claude` explicitly selects a different Keychain entry" (`docs/architecture.md:335`, `:1234`). That is a macOS-observed fact about Claude Code 2.1.326 and later. The code drops both variables and adds only the account's own (`selection.go:85-90`; `accounts.go:79-85`).
- **Live credential tests:** `TestCodexPermissionProfileLive` and `TestClaudeCredentialReadLive` (`internal/agentcli/readonly_live_test.go:30`, `:169`, build tag `live`). They run only in the release tool (`tools/release/release.go:173-174`).

### 9. `install-cli` and the pins

- **Pins** (`internal/agentcli/pins.go:14-42`). The `Pin` struct has `Provider`, `Version`, `Artifact`, `SHA256`, `SizeCap` and `MultiAccount`. `Pins` is keyed by provider only; no GOOS or GOARCH key exists. The values:
  - Claude: `2.1.332`, `Artifact: "darwin-arm64/claude"`, `SizeCap: 383795280` (`:33-35`).
  - Codex: `0.177.4`, `Artifact: "codex-package-aarch64-apple-darwin.tar.gz"`, `SizeCap: 170807262` (`:38-40`).
  - Also in the file: `MinLimaVersion = "2.3.2"` (`:47`), `DockerVersion` (`:51`), and the arm64 Ubuntu 26.04 guest image URL and digest (`:56-59`).
- **The installer struct** (`internal/install/install.go:82-97`) has `Home`, `Getenv`, `Pins`, `ClaudeBase`, `HTTP`, `GH` and `Now`. It has no platform field: tests inject pins and servers, not a target platform.
- **Claude** (`claude()`, `:395-440`):
  - It fetches `<base>/<version>/manifest.json` (at most 1 MiB).
  - The platform key is the literal `manifest.Platforms["darwin-arm64"]` (`:415`); the error text at `:418` names darwin-arm64.
  - The checksum must equal the pin (`:419`), and the size must be within the cap (`:421`).
  - The download URL is `release + pin.Artifact` (`:424`), capped at the manifest size, and its sha256 must equal the pin (`:436`).
  - Requests are HTTPS only, with no cross-host redirect (`:444-461`; `internal/install/latest.go:78-88`).
- **Codex** (`codex()`, `:504-550`):
  - It runs `gh release download rust-v<version> --repo openai/codex --pattern <pin.Artifact> --pattern codex-package_SHA256SUMS` (`:514-515`).
  - It checks the vendor sum and the archive sha256, then extracts (`internal/install/extract.go:21-177`), refusing escaping paths and links and any type other than file, folder, symlink or hardlink.
  - It requires `bin/codex`, `codex-path/rg` and `codex-package.json` (`install.go:60`).
- **Version probe** (`install.go:303-328`; `internal/agentcli/executable.go:182-225`): runs `--version` with temporary `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `HOME`, plus the no-update settings.
- **Tests** (`internal/install/install_test.go`):
  - The local TLS server serves the literal paths `/2.1.332/manifest.json` and `/2.1.332/darwin-arm64/claude` (`:179-200`), with a manifest keyed `"darwin-arm64"` (`:202-207`).
  - The pins are `claudePin` (`:210`) and `codexArtifact` (`:369`), both darwin artifacts.
  - The recording `gh` stub is `internal/ghx/ghtest/ghtest.go:65-126`.
- **Newer releases** (`cli.newer_release`, `internal/doctor/releases.go:24-261`; `internal/install/latest.go:29-74`): compares versions only, with no platform string.

### 10. `prodcaptain update` and `extension install`

- **Update** (`internal/update/update.go`):
  - `SSHKeygen = "/usr/bin/ssh-keygen"` (`:43`, "the one macOS ships, never one found on PATH").
  - `TarballName(tag)` returns the literal `prodcaptain-<tag>-darwin-arm64.tar.gz` (`:51`).
  - `ChecksumLine` is one `<sha256>  <name>` line (`:55-58`), and the sums file must equal it exactly (`:269`), so a multi-line `checksums.txt` wouldn't match today.
  - The steps:
    - `download` (`:238-277`) runs `gh release download` with the three patterns.
    - `verify` (`:296-315`) runs `<keygen> -Y verify -f allowed_signers -I prodcaptain-release -n prodcaptain-release -s <sig>`.
    - `binaryOf` (`:318-344`) requires the tarball to hold only `prodcaptain`.
    - `place` (`:351-404`) writes `.new`, hard-links `.prev`, and renames into place. Its refusal text mentions `chflags nouchg` (`:391`, `:400`).
  - The `Updater` takes `Keygen` and `Executable` overrides (`:112-126`).
  - Tests sign with real keys from `/usr/bin/ssh-keygen` (`internal/update/update_test.go:21-80`).
- **Extension install** (`internal/extension/extension.go:38-66`) runs `code --install-extension <tmp> --force`. The caller finds `code` on `PATH` with `doctor.LookPath` (`internal/app/extensioncmds.go:27`; `internal/doctor/checks.go:245-256`). There is no absolute or app-bundle path. The VSIX is embedded only in `release` builds (`vsix_release.go:1`, `:12-13`).
- **`version --json`** returns `{"version": v}` with no platform field (`internal/app/app.go:401-404`).

### 11. The release tool (`tools/release`)

- **`Build`** (`tools/release/release.go:241-365`):
  - It checks the signed tag, that the tag is at `origin/main`, and that the tree is clean.
  - It runs the profile's checks unsandboxed (`runChecks`, `:565-640`) and the secret scan.
  - It builds a host probe binary with no `GOOS` (`:286-291`), then runs the live tests (`releaseLive`, `:152-176`: `TestDevicesLive`, `TestProbeCodexLive`, `TestCodexPermissionProfileLive`, `TestClaudeCredentialReadLive`).
  - It builds the VSIX (`npm --prefix vscode run package`, `:313`).
  - It builds the binary with `env := []string{"CGO_ENABLED=0", "GOOS=darwin", "GOARCH=arm64"}` (`:318`) and `go build -trimpath -buildvcs=true -tags release -ldflags … ./cmd/prodcaptain` (`:319-320`).
  - It checks build info with `builtFrom` (`:955-974`), refusing anything but `GOOS=darwin`, `GOARCH=arm64`, `CGO_ENABLED=0` (`:970`).
  - It writes one tarball (`writeTarball`, `:979-997`) and a one-line `checksums.txt` (`:342-345`).
  - It signs with `ssh-keygen -Y sign -n prodcaptain-release` (`:347`).
- **`Publish`** (`:368-443`):
  - It checks the tag and the checksums, and runs `builtFrom` on the binary inside the tarball.
  - For a full release, `checkReport` (`:1069-1088`) requires the acceptance report's `binary_sha256` to equal that binary's sha256.
  - It then runs `gh release create … --verify-tag`.
- **The acceptance report** is produced by `internal/factory/acceptance/run.go:40-53` and `verify.go:50-53`. It binds one binary sha256.
- **Process and terminal control in the tool** uses darwin `x/sys` calls (`release.go:717-719`, `:915-944`; `lead.go:175-203`).
- **Tests:**
  - `makeFixture` builds with `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 GOWORK=off` (`tools/release/release_test.go:362-363`).
  - `terminal_test.go` uses `internal/ptytest`, `/bin/ps`, `ssh-agent` and `/usr/bin/pgrep` (`:267`, `:379`, `:414`).
- **`dist/`** (git-ignored) holds, per tag, `checksums.txt`, `checksums.txt.sig`, `prodcaptain` and `prodcaptain-<tag>-darwin-arm64.tar.gz`, and `acceptance-report.json` for `v1.0.0`. **`release/`** holds `allowed_signers`, embedded at `embed.go:18-22`.

### 12. Hosted CI, release verification and repository settings

- **`.github/workflows/ci.yml`:**
  - Triggers are `pull_request`, `push` to `main` and `workflow_dispatch` (`:15-19`). Permissions are `contents: read` (`:21-22`).
  - **`go` job** (`:36-59`):
    - `runs-on: macos-26`, skipped in Local CI and for `RC/` pull requests from the repository's own branches.
    - It runs `sudo xcode-select --switch /Library/Developer/CommandLineTools` (`:54`), `go vet ./...`, `go test -timeout=30m ./...` and the secret scan.
  - **`extension` job** (`:61-83`): `macos-26`, Node 24, `npm --prefix vscode ci` and `npm --prefix vscode test`.
  - **`supply-chain` job** (`:85-102`):
    - `ubuntu-24.04`, with `CGO_ENABLED: "0"`.
    - It builds govulncheck for the host, then runs `GOOS=darwin GOARCH=arm64 "$RUNNER_TEMP/govulncheck" ./...` (`:100`).
    - It runs actionlint (`@v1.7.12`, `:101`) and zizmor (`==1.33.1`, `:102`), both pinned by version.
  - **`result` job** (`:110-143`): `ubuntu-24.04`. It reads the `prodcaptain/local-ci` status in Local CI.
  - Actions are pinned by commit SHA: `actions/checkout@3d3c42e5…` (v7.0.1), `actions/setup-go@d8cbb804…` (v7.1.0) and `actions/setup-node@8fccf151…` (v7.2.0).
  - No job uses a container, and no job runs on an arm64 Linux runner.
- **`.github/workflows/verify-release.yml`** (`:6-39`):
  - Triggers are `release: published`, a weekly cron and `workflow_dispatch`. It runs on `ubuntu-24.04` and calls `.github/verify-release.sh`.
  - **`.github/verify-release.sh`:**
    - It uses `sha256sum`, or `shasum -a 256` (`:18`), and `ssh-keygen` from `PATH` (`:35`, `:51`).
    - It expects exactly `prodcaptain-$tag-darwin-arm64.tar.gz`, `checksums.txt`, `checksums.txt.sig` and, for a full release, `acceptance-report.json` (`:44-48`).
    - It requires `checksums.txt` to equal one line (`:53`).
    - It checks `go version -m` for `GOOS=darwin` and `GOARCH=arm64` (`:58-59`).
    - It checks the report with `jq` (`:63`).
- **`.github/protect.sh` and `.github/rulesets/`** hold only `gh api` calls and JSON. `main-ci.json` requires the `CI result` status check.
- **`.github/dependabot.yml`** covers `gomod` at `/`, `npm` at `/vscode` and `github-actions` at `/`.
- **D11's three shell exceptions** are `.github/protect.sh`, `.github/verify-release.sh` and `docs/maintainers/wiki-publish.sh` (`docs/architecture.md:53`).

### 13. The project's checks (profile) and where they run

The profile's checks are `deps`, `go-vet`, `go-test`, `govulncheck`, `leak-check` and `vscode-test`, each through `/Users/bardelli/.local/bin/prodcaptain check <id>` in the check sandbox on the Mac. Of the brief's check plan, `go-vet-linux`, `govulncheck-linux`, `linux-suite`, `vscode-test-linux` and `linux-release-acceptance` are not in the profile; the brief records this as outstanding.

`docs/architecture.md#Checks` (lines 1080-1088) documents the same set with their network needs. `go-test` and `vscode-test` need the network: the first because tests serve on localhost, which the sandbox blocks without it.

### 14. `internal/content` tests: dependency allowlist, build, format

- **`TestDependencyAllowlist`** (`internal/content/checks_test.go:70-95`):
  - `goCmd` (`:45-57`) runs `go` with `os.Environ()`. The test passes `nil` extra env, so `GOOS` and `GOARCH` are the host's.
  - It reads `go list -deps -f {{with .Module}}{{.Path}}{{end}} ./cmd/prodcaptain` (`:74`), `go list -deps -test … ./...` (`:79`) and `go mod edit -json` (`:85`).
  - The allowlists are at `:22-39`.
- **`TestBuildNoCgo`** (`:98-105`): `CGO_ENABLED=0 go build -trimpath`, then checks `go version -m`. Host target only.
- **`TestGofmt`** (`:109-140`), and `noshell_test.go:23-53` (no `.sh` in the embedded content).
- **Not present:** no test parses imports (`go/parser`, `go/build` or `packages.Load`), and none classifies files by build constraint.

### 15. Doctor's registry and fix actions

The registry (`internal/doctor/registry.go:319-347`), with the macOS-specific content:

| ID | Where | macOS-specific content |
| --- | --- | --- |
| `platform` | `checks.go:90` | darwin/arm64; fix "run ProdCaptain on a Mac with Apple silicon" |
| `tool.git` | `checks.go:132`, `:188` | fix "install git with xcode-select --install" |
| `tool.gh` | `checks.go:129`, `:133`, `:225` | none; the fix links https://github.com/cli/cli#installation; minimum version `MinGHVersion` (`run.go:32`) |
| `tool.node` | `checks.go:138` | warning: "install Node 24 with the official macOS installer from https://nodejs.org …" |
| `sandbox` | `checks.go:401-436` | skipped off darwin; the self-test of section 6 |
| `runtime` | `internal/doctor/runtime.go:59-118` | Lima; fix `brew install lima` (`internal/lima/lima.go:38`) |
| `devices` | `internal/doctor/devices.go:21-58` | Xcode, `xcrun`, `idb`, `emulator`, `adb`; fixes in `internal/devices/devices.go:51-53` (`/Applications/Xcode.app`, `brew tap facebook/fb …`, Android Studio) |
| `ci.local` | `internal/doctor/localci.go:38`, `:130` | its text mentions "the Mac" |

The other IDs have no platform content: `home`, `tool.claude`, `tool.codex`, `cli.unused`, `gh.auth`, `gh.project`, `api_keys`, `skills`, `profiles`, `profiles.documents`, `leak_check`, `cli.newer_release`, `accounts`, `accounts.signin`, `project.new`, `worktree.clean`, `checks.required` and `contracts.approved`. No doctor check mentions the Keychain.

Run-start preflight leaves Lima and the devices out on purpose (`internal/doctor/preflight.go:146-150`). A missing tool means the check that needs it can't run; it refuses no run (`docs/architecture.md:727`).

### 16. Keeping the machine awake (`milestone.awake`)

- **Commands** (`internal/factory/milestone/awake.go`):
  - `Caffeinate = "/usr/bin/caffeinate"` and `Pmset = "/usr/bin/pmset"` (`:18-19`), never looked up on `PATH`.
  - `AwakeCommand(pid)` is `caffeinate -i -w <pid>` (`:36-38`).
  - `MacPower.KeepAwake` starts it and reaps it (`:41-48`).
  - `OnBattery` parses `pmset -g batt` (`:51-64`).
- **Failure.** `keepAwake` (`:81-94`) runs once per run per process. Any failure, or a battery reading, becomes a warning; `awakeStep` always returns OK (`:101-108`).
- **Wiring.**
  - `Runner.Power` defaults to `MacPower{}` (`internal/factory/milestone/milestone.go:395-396`, `:549-551`). It is registered as `milestone.awake` (`:51`, `:416`) and also called from `deliver.go:66`.
  - The workflow step is at `workflows/deliver-milestone-v1.0.yaml:76-78`, and the workflow describes it at `:9`.
- **Tests.** `fakePower` (`milestone_test.go:106-124`) and `TestKeepAwake` (`:1656-1728`).
- **Warning text.** "the Mac needs power and an open lid" (`awake.go:71-75`).

### 17. Project runtime (Lima) and test devices

- **Lima** (`internal/lima`):
  - `Find` uses `PRODCAPTAIN_LIMACTL`, else `limactl` on `PATH` (`lima.go:33-35`, `:97-112`). `LIMA_HOME=<home>/lima` (`:77-94`).
  - The template has `vmType: vz` and `arch: aarch64` (`template.go:32-36`).
  - Port forwards use `/usr/bin/ssh` (`forward.go:18-23`).
  - The recording stub is `internal/lima/limatest/limatest.go:33-84`.
  - The runtime is used from `internal/factory/checks/runtime.go:26-43`, and cleaned up from `internal/runs/driver.go:340`, `:583` and `internal/runs/control.go:1033`.
- **Devices** (`internal/devices`):
  - Stub variables are `PRODCAPTAIN_XCRUN`, `_IDB`, `_IDB_COMPANION`, `_EMULATOR` and `_ADB` (`devices.go:38-46`).
  - `Find` (`:68-106`) also looks under `ANDROID_HOME`, `ANDROID_SDK_ROOT` and `~/Library/Android/sdk` (`:76`).
  - The tools are invoked from:
    - `xcrun simctl`: `session.go:117-236`, `ops.go:286-406`, `preflight.go:65`
    - `idb`: `ops.go:295-310`, `companion.go:24-27`
    - `emulator`: `session.go:326-327`, `preflight.go:50`
    - `adb`: `session.go:257`, `:365`, `ops.go:352-446`, `devices.go:255`, `:280`
  - `xcrun devicectl` is used in `internal/factory/checks/permissions.go:659`.
  - The recording stubs are in `internal/devices/devicestest/devicestest.go:18-117`.
- **Profile detection.** `Profile.Runtime()` (`internal/profile/runtime.go:85-93`), `Profile.Devices()` (`internal/profile/devices.go:47-55`) and `MobilePlatforms` (`:60-71`).
- **No platform branch.** No code path checks `GOOS` before starting `limactl`, `xcrun`, `emulator` or `adb`. The P22 verification ("a run of a profile with no runtime and no mobile check starts no `limactl`, `xcrun simctl`, `emulator` or `adb`", `docs/architecture.md:1357`) depends on the profile, not the platform.

### 18. VS Code extension

- **Finding the binary** (`vscode/src/binary.ts:37-59`):
  - The `prodcaptain.path` setting (`~` is expanded and the path must be absolute), then the `PATH` entries split on `path.delimiter`, then `~/.local/bin/prodcaptain`.
  - `locate()` (`:143-162`) runs `version --json` and checks for `watch` and the Home fields.
- **No platform code.** Nothing in `vscode/src/` uses `process.platform` or mentions `darwin`, `/opt/homebrew` or `/usr/local`. The only "Mac" text is `vscode/webview/Settings.tsx:265` ("on your Mac").
- **Terminals.**
  - `terminalSpec` validation is at `vscode/src/router.ts:339-365`.
  - `openTerminal` (`vscode/src/extension.ts:493-515`) refuses unless `realpathSync(spec.shellPath) === realpathSync(binary)`, then calls `createTerminal({…, isTransient: true})`.
  - Go builds the spec in `(*app).terminal` (`internal/app/commands.go:190-200`) with `ShellPath` set to the ProdCaptain executable and `Env` carrying only `PRODCAPTAIN_HOME`. No shell such as `/bin/zsh` or `$SHELL` is involved.
  - Callers: `account login` (`internal/app/accountcmds.go:288-297`) and `resume` (`internal/app/graph.go:880-900`).
- **`watch`.** The extension spawns it with `shell:false` (`vscode/src/watch.ts:104-110`) and stops it by closing stdin and killing after 2 s (`:95-101`). Go's `runs.Watch` polls (`internal/app/watchcmd.go:13-34`), with no fsnotify, kqueue or inotify.
- **`vscode/package.json`:** `engines.vscode ^1.100.0` (`:9-11`), no `os` or `cpu` fields, scripts at `:135-143`, and `@vscode/test-cli ^0.0.16`, `@vscode/test-electron ^4.0.0` and `playwright-core` (`:152-159`).
- **`vscode/.vscode-test.mjs`:**
  - It describes itself as running "on this Mac only" (`:6`).
  - It probes `/usr/bin/sandbox-exec` to choose between `./cmd/prodcaptain` and the stubbed `./vscode/test/integration/prodcaptain` (`:28-29`; `vscode/test/integration/prodcaptain/main.go:1-22`).
  - It uses VS Code `1.100.0` (`:96`), and `launchArgs` with a macOS login-shell PATH note (`:98-101`).
  - `PATH` is `[bin,'/usr/bin','/bin','/usr/sbin','/sbin']` (`:113`), and `PRODCAPTAIN_CODEX` is `/usr/bin/false` (`:115`).
  - The cached download folder is `vscode/.vscode-test/vscode-darwin-arm64-1.100.0`.
  - The webview is driven through Playwright CDP (`vscode/test/integration/support.ts:4`, `:31`).
  - No Xvfb or `DISPLAY` reference exists in `vscode/` outside `node_modules`.

### 19. User-facing text, workflows and skills that name the Mac

**Go messages** (non-test):
- `internal/app/app.go:125`, `:467`
- `internal/app/home.go:624`
- `internal/doctor/checks.go:92-95`, `:132`, `:138`, `:405`, `:412`
- `internal/doctor/localci.go:130`
- `internal/factory/milestone/awake.go:72-74`
- `internal/factory/sandbox/sandbox.go:52`
- `internal/factory/deliver/localci.go:61`
- `internal/factory/checks/permissions.go:575`
- `internal/profile/permissions.go:153-157`
- `internal/profile/checks.go:131`
- `internal/profile/runtime.go:138`
- `internal/schema/rules.go:899`
- `internal/devices/ops.go:101`, `preflight.go:54`, `devices.go:51`
- `internal/lima/session.go:127`, `probe.go:141`, `forward.go:118`, `:130`, `:166`
- `internal/engine/control/control.go:218`

**Embedded content:**
- `workflows/deliver-milestone-v1.0.yaml:9`, `:76`
- `workflows/README.md:7`
- `skills/milestone-contracts/SKILL.md:41`
- `schemas/` has no platform words.

Editing `workflows/*.yaml` or `workflows/README.md` changes embedded content. Per this repository's recorded practice, that changes the view-model fixture hashes.

### 20. Leak check coverage

`LeakDirs = []string{"skills", "workflows", "schemas", "cmd", "internal", "tools", "vscode", "testdata"}` (`internal/doctor/leak.go:36`).
- It scans tracked files and untracked files that aren't ignored, in those folders (`:230`, `:234`).
- It skips only `internal/engine/NOTICE` (`:40`) and binary files (`:378-381`).
- Any `acceptance.json` in those folders fails (`:284-290`).
- `.github/` (where `ci.yml` lives), `docs/`, `release/` and any new top-level folder are not scanned.

## Code References

- `internal/app/app.go:219`, `:300`, `:461-468`: the platform passed in, the guard call, and `platformGuard`
- `internal/app/app_test.go:79-102`: `TestPlatformGuard`
- `internal/doctor/checks.go:89-96`, `:129-138`, `:401-436`: the `platform` check, tool fixes, and the `sandbox` check, skipped off darwin
- `internal/doctor/preflight.go:72`, `:134-152`, `:146-150`: the doctor env, the edit preflight with the sandbox self-test, and Lima and devices left out
- `internal/doctor/run.go:32`: `MinGHVersion`
- `internal/engine/interactive/identity_darwin.go:11-21`: `ReadProcessIdentity` (`kern.proc.pid`)
- `internal/engine/interactive/identity.go:3-9`: `ProcessIdentityMatches`
- `internal/engine/interactive/wait_darwin.go:7-20`: `classifyWaitStatus`
- `internal/engine/interactive/terminal_darwin.go:7-12`: `TIOCGETA`/`TIOCSETA`
- `internal/engine/interactive/process.go:21`, `:116`, `:183-260`, `:338-392`: the grace, `Wait4`, job control, terminate, restore and watchdog args
- `internal/engine/interactive/runner.go:242-283`: `startTerminalChild`
- `internal/engine/interactive/watchdog.go:45-79`: `CleanupProcess`
- `internal/engine/exec/process_exit_darwin.go:26-56`: `waitForExit`, `groupEnded`
- `internal/engine/exec/process_supervision_unix.go:33-170`: process-group supervision
- `internal/engine/control/control.go:199-237`: the control socket path and the 104-byte limit
- `internal/engine/control/platform_supported.go:1-38`: `darwin || linux`, `ensurePrivateDir`
- `internal/engine/runlock/flock_unix.go:11-19`: `flock`
- `internal/runs/driver.go:738-769`: the detached driver (`Setsid`)
- `internal/runs/driver.go:572-590`, `:631-644`, `:876-893`: orphans, identity recording, credential deny paths
- `internal/runs/process.go:136-182`: agent group lifecycle
- `internal/runs/control.go:48`, `:91`, `:173-189`, `:1028-1066`: stop and orphan cleanup
- `internal/factory/sandbox/sandbox.go:45-52`, `:118-137`, `:150-255`, `:274`, `:281-384`, `:425-477`, `:501-612`: the seatbelt
- `internal/factory/sandbox/selftest.go:33-143`: the self-test
- `internal/factory/sandbox/sandboxtest/sandboxtest.go:20-52`: the nesting skip and the socket root
- `internal/factory/checks/checks.go:103-166`: `specFor`, the `sandbox-exec` override
- `internal/factory/checks/service.go:165-237`, `:246-284`, `:383-435`, `:463-524`, `:654-786`: the check service and the Codex probe
- `internal/factory/checks/mobile.go:42-62`: Darwin user folders for mobile builds
- `internal/agentcli/codex.go:111-151`, `:173-177`: Codex permission profiles
- `internal/agentcli/readonly.go:42`, `:62-107`, `:146-165`: credential deny lists
- `internal/agentcli/credential_access_test.go:14-77`: the P5 lint test
- `internal/accounts/guard.go:14-35`, `:112-133`: the path guard
- `internal/factory/selection/selection.go:76-136`: environment cleanup
- `internal/agentcli/pins.go:14-59`: pins, with darwin artifacts
- `internal/install/install.go:82-97`, `:395-440`, `:504-550`: the installer, the Claude manifest key, Codex
- `internal/install/guard.go:110-119`: install-cli write guard
- `internal/update/update.go:43`, `:51`, `:55-58`, `:238-404`: `ssh-keygen` path, tarball name, the one-line checksum, the update flow
- `internal/extension/extension.go:38-66`; `internal/app/extensioncmds.go:23-38`: extension install
- `tools/release/release.go:241-365`, `:318`, `:368-443`, `:955-974`, `:1069-1088`: build, darwin env, publish, build-info check, report binding
- `tools/release/lead.go:175-203`; `internal/ptytest/ptytest.go:20-70`: darwin terminal and pty helpers
- `internal/devices/companion.go:24-36`: darwin sysctl process scan
- `internal/content/checks_test.go:22-140`: allowlist, no-cgo build, gofmt
- `internal/doctor/leak.go:36-40`: leak-check folders
- `internal/factory/milestone/awake.go:15-108`: keep-awake
- `internal/lima/lima.go:33-120`, `internal/lima/template.go:32-36`, `internal/lima/forward.go:18-23`: Lima
- `internal/devices/devices.go:38-106`: device tools
- `internal/app/commands.go:168-216`: terminal spec
- `vscode/src/binary.ts:37-59`, `:143-162`: binary discovery
- `vscode/src/extension.ts:493-515`: terminals from Go specs
- `vscode/.vscode-test.mjs:6`, `:28-29`, `:96-115`: integration-test config
- `.github/workflows/ci.yml:36-143`: CI jobs
- `.github/workflows/verify-release.yml:6-39`; `.github/verify-release.sh:18-63`: release verification
- `go.mod:3-27`: Go version, tools, requirements

## Architecture Documentation and User/Customer Journey

**How the architecture places platform-specific work today:**

- **The platform is a constraint, not a dimension.** `docs/architecture.md#Constraints` ("macOS 15 or later on Apple silicon (arm64) only"), P1 ("runs locally, on macOS arm64 only"; verification: a unit test of the guard and "the release tool builds one target"), and the brief's Non-goals and Deployment and configuration constraint all state one platform.
  - The code has no notion of a target platform except at the guard, which takes `goos` and `goarch` as injected values.
  - The pins, the install manifest key, the update tarball name, the release env and the verify script each carry darwin-arm64 as a literal.
- **Engine reuse and its notice.** The engine is AR's absorbed code (ADR-001), trimmed by the Cut table, with its MIT notice in `internal/engine/NOTICE`. The per-OS halves of the process, terminal and wait code were cut to darwin (`docs/architecture.md:182`); the shared `darwin || linux` halves stayed.
- **The engine never reaches the CLI layer.** Its outward dependencies are `internal/agentcli`, `internal/steps` (registry types only) and `internal/schema`.
- **One sandbox member, two jobs.** macOS Seatbelt is the technology-set member for the check sandbox, used by both agent checks and certification checks (`docs/architecture.md:1278`; ADR-014). Its boundaries are written in the architecture (`:269-274`) and enforced in one profile builder (`internal/factory/sandbox/sandbox.go:281-384`).
  - The probe is the doctor `sandbox` check, reused by `preflight.run` for editing runs.
  - The "can't nest" property shapes three things: tests skip when the trivial probe fails, the check service runs commands outside Codex's own sandbox, and the release tool runs the full set unsandboxed.
- **Credentials are a deny-list boundary, written in three places with three lists:**
  - the path guard for ProdCaptain's own access (`internal/accounts/guard.go`)
  - the agents' deny list for the read-only roles and Codex edit steps (`internal/agentcli/readonly.go`)
  - the sandbox's credential list for checks (`internal/factory/sandbox/sandbox.go:118-122`)
  
  The Keychain appears only in the sandbox: as a file path, and as mach-lookup service names.
- **Platform tools are fixed absolute paths:**
  - `/usr/bin/sandbox-exec`
  - `/usr/bin/caffeinate`
  - `/usr/bin/pmset`
  - `/usr/bin/ssh-keygen`
  - `/usr/bin/getconf`
  - `/usr/bin/ssh`
  - `/usr/bin/true`
  - `/usr/bin/nc -G`
  
  Optional tools are looked up on `PATH` or through `PRODCAPTAIN_*` stub variables: `limactl`, `xcrun`, `idb`, `emulator`, `adb`, `code`, `gh` and `git`.
- **Test seams.** Each external tool has a recording stub or an injection point:
  - `PRODCAPTAIN_GH`, `PRODCAPTAIN_CLAUDE`, `PRODCAPTAIN_CODEX` and `PRODCAPTAIN_CLOCK_FILE` (`docs/architecture.md:1017`)
  - `PRODCAPTAIN_LIMACTL` and the device variables
  - `UseSandboxExec` and `UseSandboxSelfTest`
  - `Runner.Power`
  - `Updater.Keygen`
  - `Installer.Pins` and `ClaudeBase`
  
  The platform itself is injected only into `internal/app` (`env.goos`, `env.goarch`) and into `internal/doctor` (`Env.GOOS`, `Env.GOARCH`).
- **Release and CI shape.** One binary per release, one tarball, one checksum line, one signature, one acceptance report bound to one binary sha256, all on the operator's Mac (ADR-010). Hosted CI runs the Go and extension tests on `macos-26` and only static analysis on `ubuntu-24.04` (ADR-026, ADR-029).
- **D11.** All repository code and tooling is Go except `vscode/`, with three named shell exceptions. The brief's container suite driver is stated as Go for this reason.

## Impact on journey steps

- **`docs/journeys.md#J1 — Configure a project` J1.2** (`doctor`):
  - the doctor registry, `internal/doctor/registry.go:319-347`
  - the `platform` check, `internal/doctor/checks.go:89-96`
  - the git fix `xcode-select --install`, `checks.go:132`
  - the `gh` fix link, `checks.go:129`
  - the Node macOS installer warning, `checks.go:138`
  - the `sandbox` self-test, skipped off darwin, `checks.go:401-436`
  - the runtime and device checks, `internal/doctor/runtime.go:59-118` and `internal/doctor/devices.go:21-58`
  - the edit-run refusal, `internal/doctor/preflight.go:134-152`
- **J1.3** (`install-cli`, account sign-in):
  - the pins, `internal/agentcli/pins.go:31-42`
  - the installer, `internal/install/install.go:395-550`
  - the install guard, `internal/install/guard.go:110-119`
  - the path guard, `internal/accounts/guard.go:112-133`
  - the sign-in terminal spec, `internal/app/accountcmds.go:288-297` and `internal/app/commands.go:190-200`
  - the environment cleanup, `internal/factory/selection/selection.go:76-136`
  - the P5 lint test, `internal/agentcli/credential_access_test.go:14-59`
- **J1.5** (runtime, tasks, devices):
  - `internal/profile/runtime.go:85-93`, `internal/profile/devices.go:47-71`
  - `internal/lima/lima.go:97-120`, `internal/devices/devices.go:38-106`
  - the fixes, `internal/lima/lima.go:38` and `internal/devices/devices.go:51-53`
- **`#J3 — Deliver an issue` J3.4 and J3.5** (agent checks and certification checks in the sandbox):
  - `internal/factory/sandbox/sandbox.go:150-552`
  - `internal/factory/checks/checks.go:154-166`
  - `internal/factory/checks/builtins.go:89-328`
  - `internal/factory/checks/agent.go:29-106`
  - `internal/factory/checks/service.go:463-524`
  - the Codex reach probe, `service.go:654-786`
- **`#J3b — Deliver a milestone` J3b.6** (keep awake): `internal/factory/milestone/awake.go:15-108`; `workflows/deliver-milestone-v1.0.yaml:76-78`.
- **`#J5 — Recover` J5.2** (Stop):
  - `internal/runs/control.go:48`, `:91`, `:173-189`
  - `internal/engine/exec/process_supervision_unix.go:127-170`
  - `internal/engine/interactive/process.go:234-260`
- **J5.3** (Resume, orphan kill, attach):
  - `internal/runs/control.go:1028-1066`
  - `internal/runs/driver.go:572-590`
  - `internal/engine/interactive/watchdog.go:45-79`
  - `internal/engine/interactive/identity_darwin.go:11-21`
  - `internal/engine/runner/runner.go:601-618`
  - `internal/runs/attach.go:41-104`
  - `internal/engine/interactive/runner.go:242-283`
  - `internal/engine/interactive/terminal_darwin.go:7-12`
- **`#J8 — Start a project from scratch` J8.3** (an interactive step in a terminal with `resume --attach`, or in the box in VS Code):
  - the terminal path, as J5.3
  - the box path, `vscode/src/extension.ts:493-515` and `internal/app/graph.go:880-900`
  - the control socket, `internal/engine/control/control.go:199-237`

## Historical Context (from existing documents)

- **The platform decision.**
  - The 2026-12-14 decision for macOS arm64 only is recorded in `docs/brief.md:50` (Non-goals: "no Linux, no Intel Macs and no Windows. The operator decided this on 2026-12-14") and `docs/brief.md:160` (Deployment and configuration).
  - `docs/maintainers/decisions.md` (D1–D15, lines 7–21) has no D-number for it, and its list of design decisions kept that day (lines 23–28) doesn't mention Linux.
  - `README.md:95-106` (Roadmap) lists "**Linux** | Planned | Planned" (`:100`) and "a desktop version for several platforms" (`:105`).
- **D11** (`docs/maintainers/decisions.md:17`): all repository code and tooling is Go, except `vscode/`; no shell scripts and no `jq`, except the scripts ADR-026 names.
- **ADR-002** (`docs/adr/ADR-002-run-process-model.md:42`): a detached driver with `setsid`. A per-user daemon was rejected, as it "needs launchd management" (`:66`).
- **ADR-008** (`docs/adr/ADR-008-accounts-and-quota.md:56-89`): the account-separation spike's result is "not run yet" (`:72`, `:89`). The Keychain-per-`CLAUDE_CONFIG_DIR` fact is recorded in the architecture (`docs/architecture.md:335`, `:1234`), not in the ADR. The user guide says runs use account 1 only (`docs/user-guide.md:1666`).
- **ADR-009** (`docs/adr/ADR-009-interactive-steps-attach.md:40`): control sockets under `/tmp/prodcaptain-<uid>/`, outside `PRODCAPTAIN_HOME`, "so the path stays under macOS's 104-byte limit".
- **ADR-010** (`docs/adr/ADR-010-local-release-and-ssh-signing.md`):
  - release on the operator's Mac (`:14`, `:44`)
  - Gatekeeper and ad-hoc signing of darwin/arm64 (`:38`)
  - no notarization (`:50`, `:69`)
  - "No release without the Mac" (`:58-59`)
  - superseded in part by ADR-026 (`:20`)
- **ADR-014** (`docs/adr/ADR-014-sandboxed-certification-checks.md`):
  - certification checks use the same seatbelt profile (`:34`)
  - it can't nest, and tests probe and skip (`:40`)
  - the release tool runs unsandboxed (`:41`)
  - "`sandbox-exec` is deprecated, with no removal date. The self-test fails closed" (`:46`)
  - It has no Alternatives section, and considers no Linux mechanism.
- **ADR-015** (`docs/adr/ADR-015-install-cli.md`):
  - the darwin artifacts (`:30-31`)
  - the `codesign -dv` team check when recording a pin (`:54`)
  - a Stage 3 drill that a sign-in shows "without a Keychain prompt" (`:58`)
  - Homebrew rejected (`:64`)
- **ADR-021** (`docs/adr/ADR-021-unattended-milestone-runs.md`):
  - `caffeinate` and `pmset` join the technology set only for keeping the Mac awake (`:37`)
  - `pmset` settings changes were rejected, as they need administrator rights (`:54`)
  - the macOS power API was rejected, as it needs cgo (`:55`)
- **ADR-024** (`docs/adr/ADR-024-project-runtime-for-checks.md`):
  - Codex can't run a check, as the seatbelt can't nest inside Codex's sandbox (`:23`)
  - the Lima decision (`:25`)
  - its Proof section (`:39-73`): an Apple M5 Max on macOS 27.2.1, with Claude Code 2.1.332 and Codex 0.177.4 reaching a stand-in service
  - The detailed Codex reach findings (`--enable network_proxy`, the resolved `/private/tmp/…` path, "Never without `network_proxy`") are in `docs/architecture.md:306-312`, in a block that cites ADR-024's proof. ADR-024's Proof section itself contains neither `/private/tmp` nor `network_proxy`.
- **ADR-025** (`docs/adr/ADR-025-mobile-test-devices.md:23-59`): devices shared by everything on the Mac; the Darwin user folders for `xcodebuild` (`:57`); Swift's inner sandbox turned off because the seatbelt can't nest (`:58`).
- **ADR-026** (`docs/adr/ADR-026-hosted-ci-and-protected-refs.md`):
  - "ProdCaptain builds only on macOS arm64, so its tests need a macOS runner" (`:29`)
  - vet, tests and the extension on macOS, govulncheck and linters on Linux (`:33`)
  - in a private repository, macOS minutes count against the plan (`:48`)
  - a self-hosted runner was rejected (`:55`)
- **ADR-029** (`docs/adr/ADR-029-local-or-hosted-ci.md:37-46`): Local CI skips the macOS jobs, and the Linux jobs still run.
- **User guide** (`docs/user-guide.md`):
  - platform statements at `:11`, `:24`, `:97`, `:335` and `:1655`
  - install steps with `/usr/bin/ssh-keygen` (`:47`), `shasum -a 256 -c` (`:54`), `~/.local/bin` (`:58-66`) and `xattr -d com.apple.quarantine` (`:85`)
  - `xcode-select --install` (`:98`), `~/.zprofile` (`:101-113`), the Node macOS installer (`:129`)
  - Keychain statements (`:460`, `:1520`, `:1539`), `brew install lima` (`:351`, `:530`), and `caffeinate` (`:1002`)
- **Other documents:**
  - `CONTRIBUTING.md:41` ("You need a Mac with Apple silicon …") and `:121-123` (which CI jobs run on macOS and which on Linux)
  - `SECURITY.md:17` ("agents that edit code run under your macOS account")
  - `docs/maintainers/releasing.md:96-117` (the release build with `-ios` and `-avd`, live tests, the darwin tarball, acceptance on the Mac)
  - The wiki pages `docs/wiki/Known-Limitations.md:35`, `Troubleshooting.md:14`, `Doctor-Reference.md:7`, `:11`, `Install-and-Update.md:14`, `:61`, `:79`, `Verify-a-Release.md:15`, `Security-Model.md:15`, `:18` and `What-ProdCaptain-Is.md:40` state the macOS-only scope and its install steps.
- **Untracked local records** (`.factory/runs/`, not in git). `.factory/runs/issue-238/issue.md:90` records that, during the rename, the code "built for macOS and passed `go vet`. On Linux it gave the same Go results as `main` (1,712 passing, the same 41 failing)". `.factory/runs/issue-9/sa.md:216` lists the `*_linux.go`, `*_windows.go` and unsupported-platform files deleted at Stage 1.

## Related Research

None. `docs/research/` didn't exist before this document. The only related design inputs are the feature brief, `docs/plans/linux-compatibility.brief.json` and `.md`.

## Open Questions

What this research could not establish from the worktree, and what the brief leaves open, in no order of preference:

1. **The exact Linux compile errors.** The darwin-only symbols are established by their build constraints. Whether `golang.org/x/sys/unix` v0.51.0 lacks `SysctlKinfoProc`, `SysctlKinfoProcSlice`, `SysctlRaw`, `TIOCGETA`, `TIOCSETA`, `TIOCPTYGRANT`, `TIOCPTYUNLK`, `TIOCPTYGNAME` and `SYS___PTHREAD_SIGMASK` for linux/amd64 and linux/arm64 was not checked against the module's files, which are outside the worktree, and no cross-build was run.
   - The untracked note in `.factory/runs/issue-238/issue.md:90` reports Linux Go test results. It doesn't say how packages that depend on `internal/engine/interactive` were counted.
2. **Linux artifact names and pins.** Claude Code's release bucket platform keys for Linux (glibc or musl, x64 or arm64), and Codex's Linux package names in `openai/codex` releases, weren't researched (no web research in this run). The brief's open question on which builds to pin stays open.
3. **The Linux isolation mechanism.** The brief's first open question is not answered here: Landlock, seccomp and namespaces in the binary without cgo, or bubblewrap. Also open: its minimum kernel and Landlock ABI for network denial, and its behaviour in GitHub Actions container jobs under the runtime's seccomp profile and Ubuntu 24.04's AppArmor restriction on unprivileged user namespaces. Nothing in the repository describes a Linux mechanism, and ADR-014 has no Alternatives section.
4. **The Linux counterparts of the macOS-specific sandbox pieces.**
   - the Keychain mach-lookup names
   - `/var/run/mDNSResponder`
   - `realPath` for `/private/tmp`
   - `/dev/dtracehelper`
   - `xcrun_db`
   - the `DARWIN_USER_*` folders
   - the `nc -G` network probe
   - the "Operation not permitted" text that `judge` requires
   
   This research found no Linux equivalents defined in the code.
5. **Linux credential stores.** No code or document defines them: Claude Code's Linux sign-in file, `gh`'s Secret Service keyring or `hosts.yml`, and the D-Bus session bus socket. The P5 lint test forbids the `.credentials.json` name in Go source (`internal/agentcli/credential_access_test.go:15-22`), which any Go code that names that file would meet.
6. **The Codex check-service reach on Linux.** The `/private/tmp` resolution and the `network_proxy` proof are macOS observations (`docs/architecture.md:306-312`). Whether Codex's Linux sandbox honours `unix_sockets` in a permission profile is unknown here.
7. **Process identity on Linux.** The code compares an opaque start-time string. How a Linux identity would be formed (for example from `/proc/<pid>/stat`) is a design question; nothing in the repository reads `/proc`.
8. **Keeping the machine awake on Linux** (J3b.6), whether a Linux equivalent or the existing warning, remains the brief's open question. `Runner.Power` is the existing seam (`internal/factory/milestone/milestone.go:395-396`).
9. **The release and acceptance binding for several archives.**
   - `update.ChecksumLine` requires a one-line `checksums.txt` (`internal/update/update.go:55-58`, `:269`).
   - `checkReport` binds one `binary_sha256` (`tools/release/release.go:1069-1088`).
   - `verify-release.sh` expects one darwin tarball (`.github/verify-release.sh:44-59`).
   
   How three archives and a Linux acceptance record fit these is open (brief open question 4).
10. **The container runtime and the CI matrix.** The local container runtime (Docker Engine or Podman) on an arm64 Mac, running amd64 containers locally, `ubuntu-24.04-arm` availability and cost for this repository's visibility, and Xvfb for `@vscode/test-electron` are all open (brief open questions 3 and 7). Today `ci.yml` uses no containers and no arm64 Linux runner. `vscode/.vscode-test.mjs` has no display setup.
11. **The guard's scope.** Whether it accepts any linux/amd64 or linux/arm64 system or only the qualified distributions remains the brief's open question. The guard today checks only `GOOS` and `GOARCH`.
12. **Superseding decisions.** Which ADR supersedes the 2026-12-14 platform decision, and which parts of ADR-014, ADR-010 and ADR-026 change, is open (brief open question 10). The decision lives in `docs/brief.md:50`, `:160` and `docs/architecture.md:33`, `:95`, `:1325`, with no D-number.
13. **The GitHub Project for this feature's issues** (Project 14 in the request, 10 in the profile) is outside the code and stays the brief's open question.
14. **The leak check doesn't scan `.github/`** (`internal/doctor/leak.go:36`). The brief's T15 criterion ("the CI workflow included") would meet that folder list as it is.
