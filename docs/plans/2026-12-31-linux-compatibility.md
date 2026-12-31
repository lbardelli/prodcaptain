---
contract_manifest: docs/plans/linux-compatibility.contracts.json@e744a19da1edf22c6dbb0423dba7d9cfbd54936eab9c4ba8f8fdbbbed96b02a0
---

# Linux compatibility (Ubuntu 24.04 and Fedora 44, amd64 and arm64) Implementation Plan

## Overview

Run the existing `prodcaptain` binary and its VS Code extension on Ubuntu 24.04 and Fedora 44, on amd64 and arm64, as a non-root user, with the same guarantees as on macOS arm64. Checks run in a Linux check sandbox with the seatbelt's boundaries. Runs survive, stop, resume and attach as they do today. The pinned agent CLIs install verified. Releases are signed and accepted against their exact bytes. One Go driver runs the same Linux container suite on the operator's Mac and in one GitHub Actions matrix, and the workflow engine stays independent of the CLI and the extension.

The design is settled by the feature brief `docs/plans/linux-compatibility.brief.json`, the solution architecture `docs/2026-12-31-linux-compatibility-solution-architecture.md` (cited as *SA*), the research `docs/research/2026-12-31-linux-compatibility-design.md` (cited as *research §n*), and ADR-031 to ADR-035. This plan orders the build; it changes none of those decisions.

## Current State Analysis

- **Contract inputs.** All four roles are present: `brief` (`docs/brief.md`), `user_journey` (`docs/journeys.md`), `architecture` (`docs/architecture.md`) and `adr_dir` (`docs/adr/`). No role is missing. The approved manifest lists the brief, the journeys, the architecture and ADR-010, -014, -015, -021, -026 and -031 to -035.
- **The brief is not yet edited.** `docs/brief.md:50` (Non-goals) and `:160` (Deployment and configuration) still say macOS arm64 only, "no Linux". The contract update expected the operator to edit it by hand before the contracts gate; the manifest approved it unedited (`changed: false`). The operator decided on 2026-12-31, in this step, that a Phase 6 issue applies the proposed text of `docs/plans/linux-compatibility.contracts.md` ("Not changed") word for word. Until then the brief contradicts ADR-031.
- **The product is darwin/arm64-only today** (research Summary):
  - the guard accepts only `darwin/arm64` (`internal/app/app.go:463-468`);
  - five functions exist only in `_darwin.go` files, so `GOOS=linux` doesn't build (`internal/engine/interactive/identity_darwin.go`, `wait_darwin.go`, `terminal_darwin.go`, `internal/engine/exec/process_exit_darwin.go`);
  - unconstrained files use darwin `x/sys` symbols (`internal/devices/companion.go:28`, `:35`; `internal/ptytest/ptytest.go:61`, `:67`; `tools/release/release.go:719`, `:917`, `:943`; `tools/release/lead.go:189`, `:194`);
  - the check sandbox is the seatbelt only (`internal/factory/sandbox/sandbox.go:45`, `:281-384`), and `doctor`'s `sandbox` check skips off darwin (`internal/doctor/checks.go:411-412`);
  - pins, the installer's manifest key, the update tarball name, the release build and `verify-release.sh` carry darwin-arm64 as literals (`internal/agentcli/pins.go:33`, `:38`; `internal/install/install.go:415`; `internal/update/update.go:51`; `tools/release/release.go:318`, `:970`; `.github/verify-release.sh:44`, `:59`);
  - `update` requires a one-line `checksums.txt` (`internal/update/update.go:55-58`, `:269`);
  - `milestone.awake` uses `caffeinate` and `pmset` (`internal/factory/milestone/awake.go:18-19`);
  - CI runs the Go and extension jobs on `macos-26` only, and its Ubuntu job analyses the darwin target (`.github/workflows/ci.yml:43`, `:68`, `:100`);
  - the leak check doesn't scan `.github` (`internal/doctor/leak.go:36`).
- **Already POSIX and reused as is:** `Setsid` (`internal/runs/driver.go:764`), `flock` (`internal/engine/runlock/flock_unix.go:12`), process groups and SIGTERM then SIGKILL after 3 s (`internal/engine/exec/process_supervision_unix.go:127-170`; `internal/engine/interactive/process.go:21`, `:234-260`).
- **Engine independence holds today:** no package under `internal/engine` imports `internal/app`, but no test checks it (research §5, §14).
- **The user guide** exists at `docs/user-guide.md` and is in the profile's `context.canonical_docs`. The profile has no `context.rules[]` file, and `README.md` doesn't name the guide's path.
- **Checks.** The profile has `deps`, `go-vet`, `go-test`, `govulncheck`, `leak-check` and `vscode-test`. The check plan's `go-vet-linux`, `govulncheck-linux`, `linux-suite`, `vscode-test-linux` and `linux-release-acceptance` are not in the profile; only the operator adds them, as each check plan line says. The profile configures no runtime.

## Desired End State

- A release has three archives, `prodcaptain-<tag>-{darwin-arm64,linux-amd64,linux-arm64}.tar.gz`, each with one static `prodcaptain` (`CGO_ENABLED=0`) and the VSIX embedded, one signed `checksums.txt` listing all three, and, for a full release, `acceptance-report.json` plus four Linux acceptance records bound to each Linux binary's sha256.
- On Ubuntu 24.04 or Fedora 44, amd64 or arm64, as a non-root user, an operator installs from the guide, runs `doctor` (one fix per problem, the Ubuntu sysctl included), `install-cli`, signs in, installs the extension, and delivers issues and milestones as on the Mac. Checks run in the namespace sandbox and never outside it. The runtime and test devices are refused with their reason.
- On macOS arm64 every existing required check still passes and behaviour is unchanged.
- The `linux` CI matrix (`ubuntu-24.04`, `ubuntu-24.04-arm` × `ubuntu-24.04`, `fedora-44`) runs `go run ./tools/linuxsuite` on every pull request and feeds `CI result`; `linux-suite` and `vscode-test-linux` run as runtime checks on the Mac.
- Every platform statement (brief, architecture, README, user guide, wiki, `CONTRIBUTING.md`, `SECURITY.md`) names Ubuntu 24.04 and Fedora 44 on amd64 and arm64.

Verify it with the check plan (T1 to T16), each phase's production criteria, and the release's Linux acceptance records.

### Key Discoveries:

- The platform is injected only into `internal/app` (`env.goos`, `env.goarch`, `internal/app/app.go:219`) and `internal/doctor` (`Env.GOOS`, `Env.GOARCH`, `internal/doctor/preflight.go:72`); other packages get injection seams of their own (`Installer.Platform`, `Updater` platform, `Runner.Power`), never scattered `runtime.GOOS` checks (SA, Recommended Architecture).
- Every check goes through `checks.Runner.specFor` (`internal/factory/checks/checks.go:154-166`), which turns a failed probe into `ErrSandboxUnavailable` (`:149`): keeping that single path is what makes "no fallback" structural.
- `ProcessIdentityMatches` compares opaque strings (`internal/engine/interactive/identity.go:3-9`), so a Linux identity `"<boot_id>:<start ticks>"` changes no caller.
- The P5 lint test forbids `.credentials.json`, `auth.json` and keyring API names in any Go file (`internal/agentcli/credential_access_test.go:15-22`): Linux fixtures spell the names in parts, as existing tests do (`internal/accounts/accounts_test.go:20`).
- The `internal` subcommand pattern (`internal/app/runcmds.go:908-915`, `internal/app/agentcmds.go:100-115`) is reused for `internal sandbox-init`, `internal sandbox-probe` and `internal wait-pid`.
- Recording stubs exist for `gh` (`internal/ghx/ghtest/ghtest.go:65-126`), `limactl` (`internal/lima/limatest/limatest.go:33-84`) and the device tools (`internal/devices/devicestest/devicestest.go:18-117`); the suite and T13 reuse them.
- Editing `workflows/*.yaml` or `workflows/README.md` changes the embedded content's hashes and the view-model fixtures (`status-*.json`); editing `skills/` needs `docs/imports.md`'s list and regex updated. Phase 4 and Phase 6 carry both.
- Agent-run `go-test` panics in `internal/doctor`, `internal/install` and `internal/app` tests that need a port, and agent `leak-check` can't scan without `.git`: the certification runs of these checks are the evidence, not an agent's own run.
- New spawning tests in `vscode/` use `SPAWNING_MS`, as the steadied binary-lookup tests do.

## What We're NOT Doing

The feature brief's non-goals:

- The project runtime (Lima VM with Docker Engine) and Android emulation on Linux; optional project runtimes are outside this stage.
- iOS Simulator support anywhere but macOS.
- Windows, Intel Macs, and Linux distributions or versions other than Ubuntu 24.04 and Fedora 44.
- Running ProdCaptain as root on Linux.
- Building, signing or publishing releases in hosted CI; releases stay built, accepted, signed and published on the operator's Mac (ADR-010, ADR-026).
- New required daemons, databases or language runtimes, or a change of the CLI's JSON interface the extension uses.
- The desktop application itself; this stage only keeps the Go workflow engine independent of the CLI and VS Code interfaces.
- Distribution packages (`.deb`, `.rpm`), a package repository or a Marketplace listing.

The operator deferred nothing from this release (SA, Scope; `docs/architecture.md#production-requirements`, Stage 12). Two things stay as they are by decision, not deferral: a provider stays at one account on Linux until ADR-008's spike runs on its Linux build (ADR-031), and the `## Security` section and every `SEC-<n>` are unchanged (the security baseline doesn't run on this path).

## User guide

- Repository: `lbardelli/prodcaptain`
- Path: `docs/user-guide.md`
- Adopted: the existing guide at that path. Each phase updates the sections its change touches; Phase 6 sweeps every remaining platform statement.
- Registered in: profile `context.canonical_docs` (already), and `README.md`, which gains a line naming `docs/user-guide.md` in Phase 2 (the profile has no `context.rules[]` file).

## Implementation Approach

- **Four OS concerns, one choke point each.** Platform differences sit behind build constraints, in pairs of `_darwin.go` / `_linux.go` files with one shared interface: process identity, terminal control, power management and check isolation (ADR-031). Features kept off Linux are refused at `lima.Find`, `devices.Find`, `profile runtime` and `profile devices`.
- **Prove Linux behaviour in the suite as it lands.** The operator chose to build the Linux halves and the container suite in one phase (Phase 2), so every later phase is checked by `linux-suite` on a real kernel as it lands. The suite grows one part per phase.
- **Bridge release first.** Phase 1 ships alone, darwin only, as the bridge release (*operator*, 2026-12-31; ADR-031). Phases 2 to 6 ship together in the Linux release, the first with Linux archives.
- **Vendor facts are checked first.** Each fact the design couldn't fetch (SA, Platform and Provider Constraints) is verified by the first step of the phase whose code depends on it. A fact that fails changes the value, or, for the sandbox's kernel facts, stops the phase for ADR-032 to be revisited.
- **D11.** All new code and tooling is Go. Container setup is argv from the Go driver. `ci.yml` `run:` lines stay one command each. `.github/verify-release.sh` is a named D11 exception, edited in place.
- **No new module.** `syscall`, `golang.org/x/sys/unix` (already allowed) and the standard library.
- **Publication.** The operator decided on 2026-12-31 that this plan's issues go to the GitHub Project at <https://github.com/users/lbardelli/projects/14>, not the profile's Project 10. Publication follows the profile, so the operator adds the issues to Project 14 (see the handoff's operator actions).
- **Operator setup the check plan needs** (each is an outstanding requirement until done): add `go-vet-linux` and `govulncheck-linux` (Phase 2); configure `prodcaptain profile runtime lima --network` with a setup task for the guest's userns sysctl, and add `linux-suite` and `vscode-test-linux` as `--runtime` checks (Phase 2); give permission for the suite's downloads (images, Go and Node.js tarballs, Linux VS Code, Xvfb) and for the hosted `linux` matrix (Phase 2); provision the arm64 Ubuntu 24.04 and Fedora 44 desktop VMs in Lima, which Phases 2 to 4 verify on and Phase 5's acceptance reuses, and a disposable arm64 Ubuntu 24.04 Lima VM with the HWE kernel for Phase 3's first task (Phase 2); provision the two amd64 machines or VMs and a disposable GitHub repository, and add `linux-release-acceptance` (Phase 5).

## Phase 1: `update` reads a several-line `checksums.txt` (bridge release)

### Overview

`prodcaptain update` parses a `checksums.txt` of any length, installs only the archive for its own platform, and checks the extracted binary's build info against the running GOOS and GOARCH. It ships darwin only, in the bridge release whose own `checksums.txt` is still one line, so every installed binary can read the Linux release's checksums file before it exists (ADR-031, *operator*, 2026-12-31).

**Journey steps**: none

### Changes Required:

#### 1. Update per platform
**File**: `internal/update/update.go`
**Changes**:
- `TarballName(tag, goos, goarch string)` returns `prodcaptain-<tag>-<goos>-<goarch>.tar.gz`. Its other caller, the release tool's `tarballName` (`tools/release/release.go:86`), passes `"darwin", "arm64"` until Phase 5 builds three targets. The `Updater` gains `GOOS` and `GOARCH`, defaulting to `runtime.GOOS` and `runtime.GOARCH`, injectable in tests beside `Keygen` and `Executable` (`:112-126`).
- `checksums.txt` is parsed as lines of `<64 hex>  <name>`. Any malformed line refuses. Exactly one line must name this platform's archive; zero or two refuse. The archive's sha256 must equal it.
- After extraction, `debug/buildinfo` of the extracted `prodcaptain` must show the running GOOS and GOARCH (and `CGO_ENABLED=0`), or the update refuses and the current binary stays in place (`place`, `:351-404`, unchanged).
- `SSHKeygen` stays `/usr/bin/ssh-keygen`; its comment no longer says "the one macOS ships". When it is missing, the refusal's next action names `openssh-client` (Ubuntu) or `openssh` (Fedora) on Linux.
- The `chflags nouchg` hint (`:391`, `:400`) is given only when `GOOS` is darwin.

```go
// TarballName is the release archive for one platform.
func TarballName(tag, goos, goarch string) string {
	return "prodcaptain-" + tag + "-" + goos + "-" + goarch + ".tar.gz"
}
```

#### 2. Tests
**File**: `internal/update/update_test.go`
**Changes**: fixture releases signed with a throwaway key (as today, `:21-80`) with one, three and malformed `checksums.txt` files: a three-line file installs the darwin-arm64 archive; a missing line, a duplicate line, a malformed line, a tampered archive, a bad signature, and an archive whose build info is linux/amd64 under a darwin/arm64 updater each refuse and leave the current binary byte-identical.

#### 3. Release notes and maintainer docs
**File**: `docs/maintainers/releasing.md`
**Changes**: the bridge release's notes say that a binary older than the bridge release must update to it before the first release with Linux archives.

#### 4. User guide
**File**: `docs/user-guide.md`
**Changes**: the Update section says `update` installs only the archive for the platform it runs on, and that a binary older than the bridge release updates to it first.

### Success Criteria:

#### Automated Verification:
- [ ] Unit tests pass: `go test ./internal/update/ ./tools/release/`
- [ ] Required checks pass: `prodcaptain check go-vet`, `prodcaptain check go-test`, `prodcaptain check govulncheck`, `prodcaptain check leak-check`, `prodcaptain check vscode-test`

#### Manual Verification:
- [ ] The bridge release is built and published with the release tool, darwin only, with a one-line `checksums.txt`, and an installed v1.0.2-beta.2 binary updates to it with `prodcaptain update`.
- [ ] The bridge release's notes name it as the step before the first Linux release.

#### Production criteria:
- [ ] **P1 (update installs only its own platform's archive).** `docs/architecture.md#production-requirements` P2, the parser part shipped in the bridge release. Threshold: zero updates that install another platform's archive, a tampered archive or one with a bad signature; the current binary left in place on each refusal. Verification: `go test ./internal/update/` with the fixture releases above. Owner: operator. Timing: PR checks.
- [ ] **P2 (macOS unchanged in the bridge release).** `docs/architecture.md#production-requirements`, "Reliability: macOS behaviour is unchanged by Linux support". Threshold: every existing required check passes on macOS arm64. Verification: `go-vet`, `go-test`, `vscode-test`, `govulncheck` and `leak-check` in certification, and the release tool's live tests at the bridge tag. Owner: operator. Timing: PR checks, and before the bridge release.
- Not applicable — architecture P8 (the check sandbox): this phase changes no check isolation.
- Not applicable — architecture P25 (Linux acceptance records): the bridge release has no Linux archive; its darwin acceptance is unchanged.

#### Usability acceptance:
- Journeys: none in the brief; the user guide's Update section.
- Users and starting conditions: an experienced engineer on macOS arm64 with v1.0.2-beta.2 installed in `~/.local/bin`.
- Setup and tasks: following only `docs/user-guide.md`, run `prodcaptain update`, then `prodcaptain version`.
- Observable outcomes: the binary is the bridge release; the guide tells them a binary older than the bridge must update to it first.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 2: Linux build, process control and the Linux container suite

### Overview

The binary builds and passes `go vet` for linux/amd64 and linux/arm64. The guard accepts the three platforms. The process identity, terminal and wait-status concerns get their Linux halves, and `tools/linuxsuite` proves them on a real kernel, as a non-root user, in the Ubuntu 24.04 and Fedora 44 containers: locally in ProdCaptain's runtime VM (arm64) and in the `linux` CI matrix (amd64 and arm64). The extension runs on Linux under Xvfb. The leak check covers `.github`. Linux checks still can't run until Phase 3: on Linux the sandbox probe fails, so editing runs are refused with their fix and never run a check outside the sandbox.

**Journey steps**: `docs/journeys.md#J5 — Recover — J5.2`; `docs/journeys.md#J5 — Recover — J5.3`; `docs/journeys.md#J8 — Start a project from scratch — J8.3`; `docs/journeys.md#J1 — Configure a project — J1.2` (the platform check: a warning on another distribution, a problem as root)

### Changes Required:

#### 1. Platform guard, Home and `doctor`'s platform check
**Files**: `internal/app/app.go:463-468`, `internal/app/app_test.go:79-102`, `internal/app/home.go:624`, `internal/doctor/checks.go:89-96`, `internal/doctor/preflight.go:72`, `internal/doctor/registry_test.go`
**Changes**:
- `platformGuard` accepts `darwin/arm64`, `linux/amd64` and `linux/arm64`; the refusal reads "prodcaptain runs on macOS on Apple silicon (darwin/arm64) and on Linux (amd64, arm64), not on %s/%s", with kind `unsupported_platform`.
- `TestPlatformGuard` becomes the T2 table: accept darwin/arm64, linux/amd64, linux/arm64; refuse darwin/amd64, windows/amd64, linux/386 and freebsd/arm64, naming the platform, with and without `--json`.
- Home's labels: "This machine can run ProdCaptain", "Needs macOS on Apple silicon, or Linux on amd64 or arm64".
- `doctor.Env` gains `OSRelease` (the parsed `/etc/os-release`, read once, injectable) and `UID`. On Linux the `platform` check warns "not qualified: ProdCaptain is tested on Ubuntu 24.04 and Fedora 44" unless `ID=ubuntu VERSION_ID=24.04` or `ID=fedora VERSION_ID=44`, and reports uid 0 as a problem with the fix "run ProdCaptain as your own user". Tests with fixture `os-release` files (Ubuntu 24.04, Fedora 44, Debian 12) and uid 0.

#### 2. Process identity and wait status (Linux halves)
**Files**: `internal/engine/interactive/identity_linux.go` (new), `internal/engine/interactive/wait.go` (replaces `wait_darwin.go`), `internal/engine/exec/process_exit_linux.go` (new)
**Changes**:
- `ReadProcessIdentity` on Linux returns `"<boot_id>:<start ticks>"` from `/proc/sys/kernel/random/boot_id` and field 22 of `/proc/<pid>/stat` (parsed after the last `)` so a command name with spaces can't shift fields). After a reboot no recorded identity matches.
- `classifyWaitStatus` becomes one portable file using `syscall.WaitStatus`'s `Stopped`, `StopSignal` and `Continued`.
- `waitForExit` uses `unix.Waitid(P_PID, pid, …, WEXITED|WNOWAIT)`. `groupEnded(pgid)` returns true at once when `kill(-pgid, 0)` gives ESRCH, otherwise when no `/proc/*/stat` has `pgrp == pgid` in a state other than `Z`.
- Unit tests in each package for the `/proc/<pid>/stat` parser (fixture lines, a name with `) (`), which run on the Mac too.

#### 3. Terminal control (Linux halves)
**Files**: `internal/engine/interactive/terminal_linux.go` (new), `internal/ptytest/ptytest_darwin.go` (today's `ptytest.go`), `internal/ptytest/ptytest_linux.go` (new), `internal/engine/control/control.go:217-219`
**Changes**: `readTerminalModes` / `writeTerminalModes` with `TCGETS` / `TCSETS`. `ptytest` on Linux opens `/dev/ptmx`, unlocks with `TIOCSPTLCK` and names the follower with `TIOCGPTN`. The control socket's message drops "macOS": "exceeds the socket path limit"; the 104-byte limit stays on both platforms.

#### 4. Darwin-only code behind constraints
**Files**: `internal/devices/companion_darwin.go` (today's `companion.go`), `internal/devices/companion_linux.go` (returns no companions; devices are refused on Linux in Phase 4), every file in `tools/release/` (`//go:build darwin`)
**Changes**: the darwin `x/sys` symbols leave unconstrained files, so `GOOS=linux go vet ./...` passes. The release tool runs only on the operator's Mac (ADR-010).

**Descriptive architecture edit**: `docs/architecture.md#repository-and-package-layout`, the OS-specific files table: the Process identity row names `internal/devices/companion_*.go` in place of `companion_darwin.go`, and a line under the table says that files with a constraint shared by darwin and linux (`//go:build darwin || linux`, `!windows`, as `internal/engine/exec/process_supervision_unix.go`, `internal/engine/interactive/process.go`, `runner.go`, `terminal_process.go`, `watchdog.go`, `internal/engine/control/platform_supported.go`, `internal/engine/runlock/flock_unix.go`, `internal/engine/stateio/durable_unix.go` and `internal/engine/audit/untracked_open_unix.go` have today) are POSIX code, not per-OS files, and the test accepts them. It describes the tree and decides nothing new. As a change to a contract document, its PR waits for the operator's **Approve and merge**.

#### 5. Sandbox on Linux until Phase 3
**Files**: `internal/factory/sandbox/sandbox.go`, `internal/factory/sandbox/seatbelt_darwin.go` (new: today's `Profile`, `Command`, `Probe`, `realPath`), `internal/factory/sandbox/unavailable_linux.go` (new, replaced in Phase 3), `internal/doctor/checks.go:411-412`
**Changes**: on Linux, `Probe` returns an error naming the missing Linux check sandbox, so `specFor` gives `ErrSandboxUnavailable` and editing runs are refused with their fix. `doctor`'s `sandbox` check no longer skips off darwin: it reports the problem. `unavailable_linux.go` is transitional and is not in T14's table: T14 lists it as the one allowed exception until Phase 3, whose change deletes both the file and the exception.

#### 6. Engine independence and the allowlist for Linux (T14, T10)
**Files**: `internal/content/platform_test.go` (new), `internal/content/checks_test.go:45-95`
**Changes**:
- T14: read the import graph of `./internal/engine/...` with `go list -deps` for `GOOS=darwin` and `GOOS=linux` and fail on `prodcaptain/internal/app` or `prodcaptain/vscode`; list every file with a `_darwin.go`/`_linux.go` suffix or a `//go:build` OS constraint and fail on any file missing from a table that maps it to one of the four concerns (process identity, terminal control, power management, check isolation). `tools/release`'s darwin constraint is recorded in the table as the release tool's host restriction (ADR-031), and the `!windows` / `darwin || linux` POSIX files as shared, as the architecture edit in step 4 describes them.
- T10: `goCmd` takes extra env; `TestDependencyAllowlist` runs for the host and for `GOOS=linux` with `GOARCH=amd64` and `arm64`.

#### 7. Linux checks and CI's supply-chain job (T1, T11)
**Files**: `.github/workflows/ci.yml:85-102`, `docs/architecture.md#checks` (no edit: already lists them)
**Changes**:
- Operator action: `prodcaptain profile add-check go-vet-linux --command='CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /dev/null ./cmd/prodcaptain && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/prodcaptain && GOOS=linux GOARCH=amd64 go vet ./... && GOOS=linux GOARCH=arm64 go vet ./...'` (required, no network), and `govulncheck-linux` with `GOOS=linux GOARCH=amd64 go tool govulncheck ./... && GOOS=linux GOARCH=arm64 go tool govulncheck ./...` (required, `--network`), each with the profile's `GOMODCACHE` prefix as the existing checks have.
- `supply-chain`: `go vet ./...` and `CGO_ENABLED=0 go build` for `GOOS=linux` on `amd64` and `arm64`, and govulncheck for all three targets, one command per `run:` line.

#### 8. The Linux container suite driver
**Files**: `tools/linuxsuite/` (new): `main.go`, `docker.go`, `images.go` (pinned digests and toolchain tarball sha256s), `parts.go`, `linuxsuite_test.go`
**Changes**:
- `go run ./tools/linuxsuite [--distro ubuntu-24.04|fedora-44] [--part go|install|vscode]`; Phase 3 adds `doctor`, `workflow` and `refusal`. Without flags it runs every part on both distributions.
- It talks to `docker` through argv only. It pulls `ubuntu:24.04` and `registry.fedoraproject.org/fedora:44` by the digests in `images.go`, installs packages through `docker exec` argv (git, ca-certificates, `openssh-client` or `openssh`, Xvfb and VS Code's Electron libraries; no D-Bus implementation: the T4 stub Secret Service is a Go listener, Phase 3 step 6), downloads the official `go1.27.5` and Node.js 24 tarballs on the host, checks them against the pinned sha256s, copies them in, creates a non-root user, and copies the worktree's files in without `.git`.
- Container options `--security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined`, and `--tmpfs /run/user/<uid>:uid=<uid>,gid=<gid>,mode=0700` for the non-root user, so its session-bus path `/run/user/<uid>/bus` exists as on a desktop. Containers are named `prodcaptain-linuxsuite-<distro>-<part>` and removed on start and on exit, so a killed run leaves nothing.
- It prints a notice when a pinned digest is older than 30 days.
- `linuxsuite_test.go` (runs on the Mac): the argv the driver builds for each part, the digest and sha256 checks, and the cleanup of named containers, against a recording `docker` stub.
- **Parts in this phase**, each as the non-root user: `go` (`go test ./...` for the native architecture: the Linux halves, T3's process and attach tests through `ptytest_linux`, and the `internal/runs` detached-driver tests; it passes only with step 15's platform gating); `install` (the guide's Linux first-install steps against a fixture release the driver signs with a throwaway key); `vscode` (starts `Xvfb :99`, sets `DISPLAY`, runs `npm --prefix vscode ci` and `npm --prefix vscode test`).

#### 9. Linux process and attach tests (T3)
**Files**: `internal/runs/attach_test.go`, `internal/runs/recover_test.go`, `internal/engine/exec/process_supervision_unix_test.go`, `internal/engine/interactive/*_test.go`
**Changes**: the existing tests run on Linux through `ptytest_linux`. Added, for both platforms: a run started from a parent process completes after the parent's process group is killed; `stop` leaves zero of the run's agent processes alive with fixture agents that sleep and that ignore SIGTERM; `resume` kills a recorded orphan group whose start time matches and leaves one whose start time doesn't; `resume --attach` through a pseudo-terminal answers a fixture agent's question and restores the terminal's modes (compared before and after).

#### 10. Runtime checks on the Mac
**Operator action**: `prodcaptain profile runtime lima --network`, a setup task that sets `kernel.apparmor_restrict_unprivileged_userns=0` in the guest, and `prodcaptain profile add-check linux-suite --runtime --network --command='go run ./tools/linuxsuite'` and `vscode-test-linux --runtime --network --command='go run ./tools/linuxsuite --part vscode'`, both required. That covers arm64; amd64 runs in CI.

**Operator action**: provision, in Lima on the Mac, the arm64 Ubuntu 24.04 and Fedora 44 desktop VMs (`vmType: vz`, with a display, stock kernels, AppArmor's userns restriction left on in Ubuntu), which this phase's person check, Phases 3 and 4 and Phase 5's acceptance use, and a disposable arm64 Ubuntu 24.04 VM with the HWE kernel (`linux-generic-hwe-24.04`) for Phase 3's first task, deleted after it.

#### 11. The extension on Linux (T12)
**Files**: `vscode/.vscode-test.mjs`, `vscode/webview/Settings.tsx:265`
**Changes**: `.vscode-test.mjs` is platform-aware: Linux VS Code, `--no-sandbox` for Electron in the container, and the sandbox probe through `prodcaptain internal sandbox-probe` in place of `/usr/bin/sandbox-exec` (until Phase 3 lands, the stubbed integration binary is used on Linux, as today when the probe fails). "on your Mac" becomes "on this machine". Extension tests cover binary discovery through `prodcaptain.path`, `PATH` and `~/.local/bin` on Linux, `watch --json` updates, an interactive step's questions answered in the box, and a sign-in terminal opened from the Go spec. New spawning tests use `SPAWNING_MS`.

#### 12. The `linux` CI matrix
**File**: `.github/workflows/ci.yml`
**Changes**:
- First, check that `ubuntu-24.04-arm` is the runner label and that the repository is public (ADR-033's verification), and record the result in the PR.
- A `linux` job: `strategy.matrix` `runner: [ubuntu-24.04, ubuntu-24.04-arm]` × `distro: [ubuntu-24.04, fedora-44]`; `if: github.event_name == 'pull_request'`; the arm64 legs only when `!github.event.repository.private`; `permissions: contents: read`; no secret; steps: `actions/checkout` and `actions/setup-go` pinned by commit as today, `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`, `go run ./tools/linuxsuite --distro ${{ matrix.distro }}`.
- `result` requires `linux`. In Local CI and on `RC/` pull requests from the repository's own branches, the arm64 legs the run certified are skipped, as the macOS jobs are; amd64 runs (ADR-029's rule, unchanged).

#### 13. Leak check covers `.github` (T15)
**File**: `internal/doctor/leak.go:36`
**Changes**: `LeakDirs` gains `.github`. Run `leak-check` first; fix each match in `.github` (for example a project term in a ruleset), or allow it explicitly where the term is the product's own, and add a unit test that a planted project term under `.github` fails.

#### 14. User guide and README
**Files**: `docs/user-guide.md`, `README.md`
**Changes**: the guide gains the Linux first-install steps (download the archive for the machine's architecture with `gh release download`, `ssh-keygen -Y verify`, `sha256sum -c --ignore-missing checksums.txt`, copy to `~/.local/bin`, PATH in `~/.profile` or `~/.bashrc`) and the platform check's warning and root problem. `README.md` gains a line naming `docs/user-guide.md` as the user guide.

#### 15. Existing tests that assume macOS paths
**Files**: `internal/doctor/registry_test.go`, `internal/factory/sandbox/sandbox_test.go`, `internal/factory/checks/checks_test.go`, `internal/agentcli/checkservice_test.go`, and any other test the `go` part's first Linux run fails on a darwin path (`/usr/bin/sandbox-exec`, `/private/tmp`, …)
**Changes**: inventory them from that run; each either takes its paths from the platform seam it tests (so it runs on both), or skips on Linux with a reason naming the seatbelt or macOS path it covers. The macOS runs of these tests are unchanged.

### Success Criteria:

#### Automated Verification:
- [ ] T1 (check plan) passes: `prodcaptain check go-vet-linux`
- [ ] T2 (check plan) passes: `go test -run TestPlatformGuard ./internal/app/`, within `prodcaptain check go-test`
- [ ] T3 (check plan) passes: `prodcaptain check linux-suite` on the Mac (arm64), and the `linux` CI job's four legs
- [ ] T10 (check plan) passes: `go test -run TestDependencyAllowlist ./internal/content/`, within `prodcaptain check go-test`
- [ ] T11 (check plan) passes: `prodcaptain check govulncheck-linux`
- [ ] T12 (check plan) passes: `prodcaptain check vscode-test-linux`, and the `vscode` part in the `linux` CI legs
- [ ] T14 (check plan) passes: the new test in `./internal/content/` (`platform_test.go`), within `prodcaptain check go-test`
- [ ] T15 (check plan) passes: `prodcaptain check leak-check`
- [ ] Doctor platform tests pass: `go test ./internal/doctor/`
- [ ] Driver tests pass: `go test ./tools/linuxsuite/`
- [ ] Existing required checks pass: `prodcaptain check go-vet`, `prodcaptain check go-test`, `prodcaptain check govulncheck`, `prodcaptain check vscode-test`
- [ ] Workflow linters pass in CI: actionlint and zizmor in `supply-chain`

#### Manual Verification:
- [ ] J5.2's success condition holds on Linux, as `docs/journeys.md` states it: "The run shows `stopped`. Its files, commits and PR stay.", and none of the run's agent processes is left alive (T3's stop test, in the suite).
- [ ] J5.3's success condition holds on Linux: "The run continues from its incomplete step"; an orphan is killed only when its start time matches, and `resume --attach` restores the terminal's modes (T3).
- [ ] J8.3's success condition holds on Linux: "The brief exists at the profile's `brief` path" after an interactive step run in a Linux terminal with `resume --attach`, reopened at the same step after the terminal closes (the `internal/runs` attach test with a fixture interview agent, which starts no editing run, so Phase 2's sandbox refusal doesn't apply), and with its questions shown in the box in VS Code (T12). A person repeats the attach on Linux in Phase 3's usability check, once editing runs start there.
- [ ] On a Linux container, `prodcaptain doctor` warns on Debian 12 and reports root as a problem (J1.2's platform part); an editing run on Linux is refused with the sandbox's fix and runs no check.
- [ ] The CI run on the PR shows the four `linux` legs feeding `CI result`, with no secret.
- [ ] The architecture's OS-specific files table, with step 4's descriptive edit, lists the same files and categories as T14's table.

#### Production criteria:
- [ ] **P3 (platform guard and platform check).** `docs/architecture.md#production-requirements` P1. Threshold: the guard accepts exactly `darwin/arm64`, `linux/amd64` and `linux/arm64`, and refuses every other platform, naming it; `doctor` warns on a distribution other than Ubuntu 24.04 and Fedora 44, and reports uid 0 as a problem. Verification: T2's table test and the `doctor` tests with fixture `/etc/os-release` files (Ubuntu 24.04, Fedora 44, Debian 12) and uid 0. Owner: operator. Timing: PR checks.
- [ ] **P4 (one static binary per platform).** `docs/architecture.md#production-requirements` P22. Threshold: three static binaries (`CGO_ENABLED=0`); zero new required processes; zero modules outside the allowlist; zero paid services. Verification: T1 `go-vet-linux` (cross-builds with `CGO_ENABLED=0`), T10 for linux/amd64 and linux/arm64, the arm64 CI legs skipped on a private repository (the job's `if:` checked by actionlint and read in review). Owner: operator. Timing: PR checks.
- [ ] **P5 (zero reachable vulnerabilities on every target).** `docs/architecture.md#production-requirements` P11. Threshold: zero reachable vulnerabilities, and no module outside the allowlist, for `darwin/arm64`, `linux/amd64` and `linux/arm64`. Verification: `govulncheck` and T11 `govulncheck-linux`; the CI `supply-chain` job for the three targets; T10. Owner: operator. Timing: PR checks.
- [ ] **P6 (detached run survives its parent on Linux).** `docs/architecture.md#production-requirements` P13. Threshold: a run started from a parent process completes after the parent's process group is killed, on Ubuntu 24.04 and Fedora 44, amd64 and arm64. Verification: T3 in `linux-suite` and the `linux` CI legs. Owner: operator. Timing: PR checks.
- [ ] **P7 (stop, resume and attach on Linux).** `docs/architecture.md#production-requirements` P20. Threshold: zero of the run's agent processes alive after `stop`; zero kills of a group whose recorded start time differs; the terminal's modes restored after every `resume --attach`. Verification: T3 in `linux-suite`, as a non-root user, with fixture agents that sleep, ignore SIGTERM or ask, and the two recorded orphans. Owner: operator. Timing: PR checks.
- [ ] **P8 (engine independence and four OS concerns).** `docs/architecture.md#production-requirements`, "Implementation: the engine stays independent of the CLI and the extension". Threshold: zero imports of `internal/app` from `internal/engine/...`; zero OS-constrained files outside the four concerns' table. Verification: T14 in `internal/content`. Owner: operator. Timing: PR checks.
- [ ] **P9 (leak check covers the suite and CI).** `docs/architecture.md#production-requirements` P12. Threshold: zero leak-check matches, `.github`, `tools/linuxsuite` and its fixtures included. Verification: T15 `leak-check`; the unit test with a planted term under `.github`. Owner: operator. Timing: PR checks.
- [ ] **P10 (CI matrix is free and locked down).** `docs/architecture.md#production-requirements`, "Implementation: the same Linux container suite runs locally and in one GitHub Actions matrix", the CI part. Threshold: all four matrix legs on each pull request (arm64 only while the repository is public); zero secrets; zero actions not pinned by commit; `pull_request` only; `contents: read`. Verification: the PR's CI run; actionlint and zizmor in `supply-chain`; the runner-label and visibility check recorded in the PR. Owner: operator. Timing: PR checks.
- [ ] **P11 (macOS unchanged by the Linux build).** `docs/architecture.md#production-requirements`, "Reliability: macOS behaviour is unchanged by Linux support". Threshold: every existing required check passes on macOS arm64, iOS Simulator support included. Verification: `go-vet`, `go-test`, `vscode-test`, `govulncheck` and `leak-check` in certification; the release tool's live tests at the Linux release tag. Owner: operator. Timing: PR checks, and before release.
- [ ] **P12 (no check runs unsandboxed on Linux before the sandbox exists).** `docs/architecture.md#production-requirements` P8, "no check ever runs outside the sandbox as a fallback". Threshold: zero checks run on Linux while the Linux sandbox is unavailable; every editing run refused with a next action. Verification: a Go test with the platform's probe failing: `specFor` returns `ErrSandboxUnavailable` and `preflight.run` refuses an editing run; `doctor`'s `sandbox` check reports a problem on Linux. Owner: operator. Timing: PR checks.
- Not applicable — architecture P27 (`install-cli` for the Linux builds): the pins and installer change in Phase 4.
- Not applicable — architecture P25 (Linux acceptance records): built in Phase 5.

#### Usability acceptance:
- Journeys: `docs/journeys.md#J5 — Recover — J5.2`, `J5.3`; `docs/journeys.md#J8 — Start a project from scratch — J8.3`; `docs/journeys.md#J1 — Configure a project — J1.2` (platform check).
- Users and starting conditions: an experienced engineer on the arm64 Ubuntu 24.04 Lima VM provisioned in step 10 (or the suite's container), non-root, with git and `gh` installed, and no ProdCaptain.
- Setup and tasks: following only `docs/user-guide.md`, install the Linux binary from a fixture release (the suite's `install` part does this mechanically; the person repeats it once on the arm64 Lima VM), run `prodcaptain doctor`, then, in a disposable repository with fixture agents, start the read-only `doc-triage` workflow, stop it, and resume it; then start `develop-issue` and see it refused. The interactive step's attach is the suite's attach test here (J8.3 above); a person attaches in Phase 3.
- Observable outcomes: the install verifies the signature and checksum; `doctor` lists the missing sandbox as a problem with its next action; the `doc-triage` run stops with no agent process left and resumes from its incomplete step; `develop-issue` is refused with the sandbox's next action and runs no check.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 3: The Linux check sandbox

### Overview

On Linux, agent checks and certification checks run in user, mount, PID, IPC and (without `network: true`) network namespaces that `prodcaptain internal sandbox-init` sets up in pure Go, with the seatbelt's boundaries plus the D-Bus session bus, `/proc/<pid>/root` and, at Landlock ABI 6 or later, abstract sockets (ADR-032). `doctor` runs the Linux self-test with a cause table and one fix per cause. The suite gains its `doctor`, `workflow` and `refusal` parts, which completes it.

**Journey steps**: `docs/journeys.md#J3 — Deliver an issue — J3.5`; `docs/journeys.md#J1 — Configure a project — J1.2` (the Linux sandbox self-test and its cause-specific fix)

### Changes Required:

#### 1. First task: verify ADR-032's kernel facts
Before the rest of the phase, a minimal `sandbox-init` (steps 1 to 6 below) and a probe run directly, as a non-root user, on the kernels ADR-032's facts are about: the stock arm64 Ubuntu 24.04 Lima VM (Ubuntu's 6.8 kernel), the arm64 Fedora 44 Lima VM (Fedora 44's kernel) and the disposable arm64 Ubuntu 24.04 Lima VM with the HWE kernel, all provisioned in Phase 2. They also run in the suite's `go` part, on both architectures, to show the container options suffice. A container shares its host's kernel, so the suite's legs test each distribution's userland, not its kernel: the local legs run on the runtime guest's kernel (Ubuntu 26.04, `internal/agentcli/pins.go:57`) and the CI legs on the runners' Ubuntu 24.04 kernel. The amd64 Fedora kernel is verified against the archives in the acceptance records (P30). They must show: unprivileged user namespaces and `mount_setattr(AT_RECURSIVE)` work under the suite's container options; the mounts are locked against the nested, less-privileged namespace (an `umount` from the check fails); Landlock reports its ABI, and at ABI 6 or later an abstract-socket connect is refused; on stock Ubuntu 24.04, `kernel.apparmor_restrict_unprivileged_userns=1` makes the probe fail and setting it to 0 makes it pass. Record the kernels, ABIs and results in the PR. **If any of these fails, stop the phase and revisit ADR-032 with the operator before writing more of the sandbox.**

#### 2. Sandbox package split
**Files**: `internal/factory/sandbox/sandbox.go` (shared: `ForCheck`, `Spec`, `Environment`, `Run`, `CredentialPaths`, the check home, the private temp, supervision), `seatbelt_darwin.go` (Phase 2), `namespaces_linux.go` (new; replaces `unavailable_linux.go`, which is deleted with its T14 exception in this change), `selftest.go` (shared fixture and judging), `selftest_darwin.go`, `selftest_linux.go` (new)
**Changes**:
- `Command` on Linux returns `exec.Cmd{Path: <own executable>, Args: [… internal sandbox-init], ExtraFiles: [spec pipe]}` with `Cloneflags = CLONE_NEWUSER|CLONE_NEWNS|CLONE_NEWPID|CLONE_NEWIPC` plus `CLONE_NEWNET` unless `network: true`, `UidMappings`/`GidMappings` `{0 → uid, size 1}`, `GidMappingsEnableSetgroups: false`, and `Setpgid`. The spec goes over the pipe as JSON, never on the command line.
- `sandbox-init` (PID 1 of the new PID namespace), as SA, "Linux check sandbox", steps 1 to 8: private mounts; host `/` bound read-only recursively; empty `tmpfs` over the home folder, `/run`, `/tmp`, `/var/tmp`, `/dev/shm`, each credential path outside home and the run-state folder; bind back the `PATH` tool folders read-only, `/run/systemd/resolve` read-only with `network: true`, and the worktree, check home, private temp and `Writable` folders read-write; the deny list applied after the binds, so a credential path is never bound back; git paths read-only, or hidden with `HideGit`; new `proc`, minimal `/dev`, `pivot_root`, `chdir`; `PR_SET_NO_NEW_PRIVS` and, at Landlock ABI ≥ 6, a ruleset scoping abstract unix sockets and signals; the check started as `/bin/sh -c <script> sh <args…>` in a nested user namespace mapping the operator's uid back, with no capabilities; SIGTERM forwarded, every process reaped, the child's status returned. On failure it writes the failing mount and its errno to the check's log.
- `Environment`: `xcrun_db` set only on darwin; no variable added to the documented list.
- `CredentialPaths` (`sandbox.go:129-131`) gains `.local/share/keyrings`, `.local/share/kwalletd` and `.password-store`.
- `sandboxtest.Require` keeps its probe-and-skip for the seatbelt only; on Linux the sandbox tests run nested inside the check sandbox.

#### 3. Internal commands
**Files**: `internal/app/runcmds.go` or `internal/app/agentcmds.go` (the `internal` subcommand table)
**Changes**: register `internal sandbox-init` (Linux only; refused elsewhere) and `internal sandbox-probe <kind> <target>` (net connect, unix connect, abstract connect, file read, file write), which prints a structured result (`denied`, `allowed`, `error`) that the Linux self-test's `judge` reads, in place of macOS's "Operation not permitted" text.

#### 4. Linux self-test and `doctor`'s `sandbox` check
**Files**: `internal/factory/sandbox/selftest_linux.go`, `internal/doctor/checks.go:401-436`, `internal/doctor/preflight.go:134-152`, run start
**Changes**:
- The six boundaries with `home/.claude/.credentials.json` (spelled in parts for the P5 lint test) as the planted credential and `internal sandbox-probe net 1.1.1.1:443` as the network probe, plus three Linux boundaries: the real `$XDG_RUNTIME_DIR/bus` when it exists and a planted fixture bus socket must be refused; reads through `/proc/1/root/<home>` and `/proc/<parent pid>/root/<home>` must fail; at ABI ≥ 6, a planted abstract socket must be refused.
- `doctor`'s Linux cause table, each with one fix: `apparmor_restrict_unprivileged_userns=1` → `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`, kept with `/etc/sysctl.d/60-prodcaptain-userns.conf`; `user.max_user_namespaces=0` → `sudo sysctl -w user.max_user_namespaces=15000`, kept in `/etc/sysctl.d/`; `unshare` refused with EPERM → "run ProdCaptain outside the container, or start it with namespaces allowed"; a boundary not held → `sandboxBrokenFix`.
- Landlock ABI below 6 is a warning in `doctor` and at run start, naming the kernel and the ABI; never a refusal.
- Unit tests with injected `/proc/sys` values and an injected ABI: the right cause and fix for each, the warning at 4, none at 6.

#### 5. Agents' deny list and the Codex probe
**Files**: `internal/agentcli/readonly.go:62-107`, `internal/factory/checks/service.go:654-745`
**Changes**: the agents' deny list gains `.local/share/keyrings`, `.local/share/kwalletd`, `.password-store` and `$XDG_RUNTIME_DIR` (`/run/user/<uid>`). `probeCodex` on Linux adds one target: the real D-Bus session bus path, when it exists, must be refused. A failed probe refuses the Codex edit step and names Claude, as today.

#### 6. The suite's remaining parts
**Files**: `tools/linuxsuite/parts.go`, `tools/linuxsuite/workflow_test.go` (build tag `linuxsuite`), `tools/linuxsuite/fixtures/`
**Changes**:
- `go` part: a stub Secret Service on a private session bus, which is a Go test's own unix-socket listener at the session-bus path `$XDG_RUNTIME_DIR/bus` (`/run/user/<uid>/bus`, the driver's `--tmpfs`) and at a planted fixture bus path, started outside the sandbox before the probe and recording each accepted connection. The boundary is that a sandboxed connect is refused, so the stub speaks no D-Bus protocol and no D-Bus program is installed or started. Also planted fake credentials (`~/.ssh/id_ed25519`, `~/.config/gh/hosts.yml`, `~/.claude/.credentials.json`, an account sign-in folder), and a listener outside the sandbox as the network target, for the T4 boundary tests in `internal/factory/sandbox` and `internal/factory/checks`.
- `doctor` part: `prodcaptain doctor --json` shows no sandbox problem and the expected missing-CLI problems.
- `workflow` part (T6): a disposable git repository with a bare origin, a fixture profile with one required check that fails on the first candidate and passes after the fixture repair turn, recorded agent handoffs, `PRODCAPTAIN_HOME` in a temporary folder, `PRODCAPTAIN_GH`, `PRODCAPTAIN_CLAUDE` and `PRODCAPTAIN_CODEX` at the recording stub and fixture agents; the run is stopped and resumed, completes, leaves zero run processes, and the recording stub shows each commit, push, pull request, comment and issue exactly once.
- `refusal` part (T5): a container with Docker's default options, where namespaces can't be made: `doctor` reports the sandbox problem with its one fix, and an editing workflow is refused with a next action and runs no check.

#### 7. User guide
**File**: `docs/user-guide.md`
**Changes**: the check sandbox on Linux; `doctor`'s Linux sandbox fixes, with the Ubuntu sysctl's effect stated (it lifts the restriction for every program on the machine) and how to undo it (`sudo rm /etc/sysctl.d/60-prodcaptain-userns.conf` and `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=1`); the Landlock ABI warning; that a check never runs outside the sandbox.

### Success Criteria:

#### Automated Verification:
- [ ] T4 (check plan) passes: `prodcaptain check linux-suite`, and the `linux` CI job's four legs
- [ ] T5 (check plan) passes: the `refusal` part in `prodcaptain check linux-suite` and in CI
- [ ] T6 (check plan) passes: the `workflow` part in `prodcaptain check linux-suite` and in CI
- [ ] T7 (check plan) passes: the `linux` CI job runs every part (go, install, doctor, workflow, refusal, vscode) on all four legs, with actionlint and zizmor passing
- [ ] Sandbox unit tests pass on the Mac: `go test ./internal/factory/sandbox/ ./internal/factory/checks/ ./internal/doctor/ ./internal/agentcli/`
- [ ] The P5 lint test passes: `go test -run TestNoCredentialAccess ./internal/agentcli/`
- [ ] Existing required checks pass: `prodcaptain check go-vet`, `prodcaptain check go-test`, `prodcaptain check go-vet-linux`, `prodcaptain check govulncheck`, `prodcaptain check govulncheck-linux`, `prodcaptain check leak-check`, `prodcaptain check vscode-test`, `prodcaptain check vscode-test-linux`

#### Manual Verification:
- [ ] The first task's record (kernels, ABIs, results, from the three Lima VMs and the suite's legs) is in the PR, and every fact held.
- [ ] J3.5's success condition holds on Linux, as `docs/journeys.md` states it: "Every required check, the issue's included, passes on the candidate tree, and the run records each one's ID, result, skipped tests, log and artifacts" (T6's run), with the checks in the Linux check sandbox and never outside it (T4, T5).
- [ ] J1.2's success condition holds for the sandbox on Linux: "`doctor` lists every problem with one fix action, and Home shows each prerequisite as ✓ or ✗": on the stock Ubuntu 24.04 Lima VM, `doctor` names the AppArmor sysctl as the one fix, and after it the sandbox shows ✓.

#### Production criteria:
- [ ] **P13 (Linux sandbox boundaries).** `docs/architecture.md#production-requirements` P8, the Linux threshold. Threshold: for agent and certification checks alike, zero successful writes outside the worktree or to `.git`; zero successful reads of `~/.ssh`, `~/.config/gh`, `~/.claude/.credentials.json`, any account's sign-in folder or other home files; zero connections to the Secret Service on the D-Bus session bus; zero network connections without `network: true`; no environment variable outside the documented list. Verification: T4 in `linux-suite` on Ubuntu 24.04 and Fedora 44, amd64 and arm64; the self-test in `doctor` and at the start of every editing run. Owner: operator. Timing: PR checks; again on the acceptance machines before release (Phase 5).
- [ ] **P14 (no unsandboxed fallback).** `docs/architecture.md#production-requirements` P8, "zero checks run unsandboxed after a failed probe". Threshold: zero checks run unsandboxed after a failed probe; every editing run refused with a next action. Verification: T5, the refusal container; a Go test that `specFor` returns `ErrSandboxUnavailable` on a failed Linux probe. Owner: operator. Timing: PR checks.
- [ ] **P15 (Landlock ABI warning).** `docs/architecture.md#production-requirements`, "Security: on a kernel without Landlock ABI 6". Threshold: a warning naming the kernel and the ABI in `doctor` and at run start, never a refusal. Verification: Go tests with an injected ABI (the warning at 4, none at 6); on ABI ≥ 6 kernels, T4's abstract-socket probe must be refused. Owner: operator. Timing: PR checks.
- [ ] **P16 (Linux credential stores).** `docs/architecture.md#production-requirements` P5, the Linux stores. Threshold: zero ProdCaptain accesses under a sign-in folder beyond E5's reads, Claude Code's `.credentials.json` included; zero Go references to `.credentials.json`, `auth.json` or keyring APIs. Verification: the P5 lint test; the path guard tests in `internal/accounts`; T4's credential and D-Bus probes; the Codex probe's session-bus target test. Owner: operator. Timing: PR checks.
- [ ] **P17 (resume never repeats an external write on Linux).** `docs/architecture.md#production-requirements` P15. Threshold: zero repeated commits, pushes, pull requests, comments or issues. Verification: T6 with the recording `gh` stub, stopped and resumed after a repaired check. Owner: operator. Timing: PR checks.
- [ ] **P18 (the complete suite runs locally and in CI).** `docs/architecture.md#production-requirements`, "Implementation: the same Linux container suite runs locally and in one GitHub Actions matrix". Threshold: all four matrix legs on each pull request (arm64 only while public); zero secrets; zero actions not pinned by commit; a representative workflow that completes after a repaired check and a stop and resume, with zero run processes left and zero repeated external writes. Verification: T7 (the CI run, actionlint, zizmor); the `linux-suite` and `vscode-test-linux` runtime checks on the Mac. Owner: operator. Timing: PR checks.
- [ ] **P19 (macOS seatbelt unchanged).** `docs/architecture.md#production-requirements`, "Reliability: macOS behaviour is unchanged by Linux support". Threshold: every existing required check passes on macOS arm64; the seatbelt profile's text is byte-identical for the same spec. Verification: the existing seatbelt tests (`TestProfileSocketRules`, `TestMobileRules`, `TestSelfTestHolds` and the rest in `internal/factory/sandbox`) in `go-test`; the release tool's unsandboxed run at the tag. Owner: operator. Timing: PR checks, and before release.
- Not applicable — architecture P27 (`install-cli` for the Linux builds): Phase 4.

#### Usability acceptance:
- Journeys: `docs/journeys.md#J3 — Deliver an issue — J3.5`; `docs/journeys.md#J1 — Configure a project — J1.2`; and, by a person for the first time, `docs/journeys.md#J8 — Start a project from scratch — J8.3`'s attach, delivered in Phase 2.
- Users and starting conditions: a first-time operator on the stock arm64 Ubuntu 24.04 Lima VM provisioned in Phase 2, non-root, ProdCaptain installed from Phase 2's steps, AppArmor's userns restriction on.
- Setup and tasks: following only `docs/user-guide.md`, run `prodcaptain doctor`, apply the one sandbox fix it names, run `doctor` again, then run `prodcaptain check go-test` in a disposable project whose profile has that check; then, in a disposable repository with fixture agents, start `project-inception`, attach to its interview step with `resume --attach` in a terminal, answer, close the terminal mid-step, and attach again.
- Observable outcomes: `doctor` names the AppArmor setting with one fix; after it, the sandbox shows ✓; the check runs and passes, and the guide has told them what the sysctl changes and how to undo it; the interview reopens at the same step, the brief exists at the profile's `brief` path, and the terminal is usable after the attached step ends.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 4: `install-cli`, `doctor` and milestone runs on Linux

### Overview

Pins become per-platform and `install-cli` installs the pinned Linux builds of Claude Code and Codex for the machine's architecture. `doctor` gives Linux fixes for git, `gh` and Node.js, checks Codex's own Linux sandbox, and reports a profile's runtime and mobile checks as not available on Linux; no Linux run starts `limactl`, `xcrun`, `emulator` or `adb`. A milestone run keeps a Linux machine awake with `systemd-inhibit` (ADR-035).

**Journey steps**: `docs/journeys.md#J1 — Configure a project — J1.2`; `docs/journeys.md#J1 — Configure a project — J1.3`; `docs/journeys.md#J1 — Configure a project — J1.5`; `docs/journeys.md#J3b — Deliver a milestone — J3b.6`

### Changes Required:

#### 1. First task: record the Linux pins
On the operator's Mac, for the pinned versions (Claude Code `2.1.332`, Codex `0.177.4`, or the versions pinned when this phase starts): read Claude Code's `manifest.json` and confirm the `linux-x64` and `linux-arm64` keys (glibc builds) with their checksums and sizes; list the `rust-v<version>` assets of `openai/codex` and confirm `codex-package-x86_64-unknown-linux-musl.tar.gz` and `codex-package-aarch64-unknown-linux-musl.tar.gz`, their `codex-package_SHA256SUMS` lines and their files (today's `bin/codex`, `codex-path/rg`, `codex-package.json`). Download each, check its bytes against the vendor's checksum, and record the sha256, size cap and required files. If a name differs, use the real one (ADR-031: the design holds, the value changes) and say so in the PR. This settles T8's outstanding requirement.

#### 2. Pins per platform
**File**: `internal/agentcli/pins.go:14-42`
**Changes**: `Pin{Provider, Version, Models, Artifacts map[Platform]Artifact}`, `Artifact{Name, SHA256, SizeCap, Required []string, MultiAccount bool}`, `Platform` one of `darwin-arm64`, `linux-amd64`, `linux-arm64`. One version per provider on all three platforms, so the SEC-2 check (`cli.newer_release`) is unchanged. `MultiAccount` moves to `Artifact`, false for every artifact as today, so a later qualification of a darwin build doesn't extend to Linux (ADR-031: one account until ADR-008's spike runs on the Linux build); `agentcli.MultiAccount(provider, platform)` and its readers (`internal/app/accountcmds.go:53`, `internal/doctor/accounts.go:40-57`, `internal/doctor/setup.go:133`) pass the running platform. A test that each provider's value is read per platform.

#### 3. Installer per platform (T8)
**Files**: `internal/install/install.go:82-97`, `:395-550`, `internal/install/install_test.go`
**Changes**: `Installer.Platform`, defaulting to the running one and injected in tests. The Claude manifest key, the artifact path and the Codex package and required files come from `Pins[p].Artifacts[platform]`; host, HTTPS, size cap, extraction, write guard and version-probe rules are unchanged. ADR-015's `codesign -dv` check applies to darwin only. Tests for `linux-amd64` and `linux-arm64` with fixture Linux artifacts, a tampered binary, a checksum mismatch, an oversize body, a cross-host redirect and an escaping archive entry, each refused with nothing installed, and zero writes outside `~/.prodcaptain/cli/` and `~/.prodcaptain/tmp/`.

#### 4. `doctor` on Linux
**Files**: `internal/doctor/checks.go:129-138`, `:188`, `:225`, `internal/doctor/localci.go:38`, `:130`, `internal/doctor/registry.go`
**Changes**:
- `tool.git`: `sudo apt install git` (Ubuntu) or `sudo dnf install git` (Fedora), chosen from `OSRelease.ID`; otherwise "install git with your distribution's package manager". Nothing is installed by ProdCaptain.
- `tool.gh`: the link to `gh`'s official Linux install instructions.
- `tool.node`: the warning names Node.js 24 from nodejs.org, not the macOS installer.
- `tool.codex.sandbox` (new, Linux only): `codex sandbox -- /bin/true` with the pinned copy; a failure is a problem with the same sysctl fix as the sandbox's cause table.
- `ci.local`: "this machine", not "the Mac".
- A Go test that every Linux `doctor` problem has exactly one fix action.

#### 5. Runtime and test devices refused on Linux (T13)
**Files**: `internal/lima/lima.go:97-112`, `internal/devices/devices.go:68-106`, `internal/profile/runtime.go`, `internal/profile/devices.go`, `internal/doctor/runtime.go:59-118`, `internal/doctor/devices.go:21-58`, `internal/factory/checks/runtime.go`, `internal/factory/checks/mobile.go`
**Changes**: `lima.Find` and `devices.Find` return `ErrUnavailableOnLinux` before any exec (their platform injected). `profile runtime` and `profile devices` refuse on Linux with the reason. `doctor` reports a profile that configures them as a problem: "not available on Linux in this release", fix "run this project's runtime and mobile checks on macOS". A required runtime or mobile check on Linux is a check that can't run: never a pass, nothing started, and the delivery is left pending with that reason (J3.5). Tests with the platform injected as Linux, fixture profiles with a runtime, an iOS check and an Android check, and the recording `limactl`, `xcrun simctl`, `emulator` and `adb` stubs asserting zero invocations; the macOS tests unchanged.

#### 6. Keeping a Linux machine awake
**Files**: `internal/factory/milestone/awake.go` (shared: `keepAwake`, `awakeStep`, the warning), `awake_darwin.go` (`MacPower`, today's code), `awake_linux.go` (new: `LinuxPower`), `internal/factory/milestone/milestone.go:395-396`, internal command `wait-pid` in `internal/app`
**Changes**:
- `LinuxPower.KeepAwake` starts `/usr/bin/systemd-inhibit --what=sleep:idle:handle-lid-switch --who=ProdCaptain --why=<run> --mode=block <self> internal wait-pid <driver pid>` once per driver and reaps it; `prodcaptain internal wait-pid <pid>` polls the driver's identity and exits when it ends.
- `OnBattery` is true when a `Battery` supply exists under `/sys/class/power_supply` and no `Mains` supply is `online` (root injectable in tests).
- When logind refuses or `systemd-inhibit` is missing, the existing warning applies, worded "keep this machine on power and awake"; `awakeStep` stays OK.
- Tests with an injected `Power` and a fake `/sys/class/power_supply`: the command line names the driver's PID; a refusal gives the warning and the run goes on.
- `workflows/deliver-milestone-v1.0.yaml:9`, `:76` and `workflows/README.md:7` say "Keep the machine awake", matching J3b.6; the embedded content's hashes and the view-model fixtures (`status-*.json`) are updated from `go test`'s output.

#### 7. Go messages that name the Mac
**Files** (research §19): `internal/factory/deliver/localci.go:61`, `internal/factory/checks/permissions.go:575`, `internal/profile/permissions.go:153-157`, `internal/profile/checks.go:131`, `internal/schema/rules.go:899`
**Changes**: messages that apply on both platforms say "this machine". Messages about the runtime and devices, which stay macOS only (`internal/lima/*`, `internal/devices/*`, `internal/profile/runtime.go:138`), keep naming the Mac.

`internal/extension/extension.go:22` (`NoCode`): the next action is chosen by platform. macOS keeps today's text; on Linux it reads "install VS Code from code.visualstudio.com or your distribution's package, which puts `code` on PATH, then run prodcaptain extension install again in a new terminal". A test with the platform injected as Linux and as darwin.

#### 8. User guide
**File**: `docs/user-guide.md`
**Changes**: `install-cli` on Linux; `doctor`'s Linux fixes for git, `gh` and Node.js; Claude Code's Linux sign-in file is in its config folder, which ProdCaptain never reads and checks and agents can't read; one account per provider on Linux until qualified; the runtime and test devices are macOS only in this release; a milestone run keeps a Linux machine awake with `systemd-inhibit`, and over SSH may only warn.

### Success Criteria:

#### Automated Verification:
- [ ] T8 (check plan) passes: `go test ./internal/install/`, within `prodcaptain check go-test`
- [ ] T13 (check plan) passes: `go test ./internal/doctor/ ./internal/runs/ ./internal/lima/ ./internal/devices/ ./internal/profile/`, within `prodcaptain check go-test`
- [ ] Milestone tests pass: `go test ./internal/factory/milestone/`
- [ ] Per-platform `MultiAccount` and `NoCode` tests pass: `go test ./internal/agentcli/ ./internal/extension/`
- [ ] The suite passes with the per-platform pins: `prodcaptain check linux-suite` (its `doctor` part reports the expected missing-CLI problems with the Linux fixes, and no other problem; the real Linux `install-cli` runs in the acceptance records, Phase 5)
- [ ] Existing required checks pass: `prodcaptain check go-vet`, `prodcaptain check go-vet-linux`, `prodcaptain check go-test`, `prodcaptain check govulncheck`, `prodcaptain check govulncheck-linux`, `prodcaptain check leak-check`, `prodcaptain check vscode-test`, `prodcaptain check vscode-test-linux`

#### Manual Verification:
- [ ] The pins' record (manifest keys, package names, sha256s, files) is in the PR.
- [ ] J1.3's success condition holds on the arm64 Ubuntu Lima VM, as `docs/journeys.md` states it: "`install-cli` prints one line per CLI (installed, already installed, or refused with its reason). Each account shows as signed in. A second `doctor` run shows no problem."
- [ ] J1.2's success condition holds on Linux: "`doctor` lists every problem with one fix action, and Home shows each prerequisite as ✓ or ✗", with the `apt`/`dnf` fix for git and the Linux link for `gh`.
- [ ] J1.5's Linux states hold: `profile runtime` and `profile devices` refuse with the reason, `doctor` reports a profile that configures them the same way, and no run starts `limactl`, `xcrun`, `emulator` or `adb` (T13); its success condition "A second `doctor` run shows no problem for them" holds on macOS, unchanged.
- [ ] J3b.6's success condition holds on Linux: "The machine doesn't go to sleep by itself until the run ends or stops": `systemd-inhibit --list` shows the lock only while a milestone run's driver lives (live check in Phase 5's `--full` acceptance).

#### Production criteria:
- [ ] **P20 (install-cli installs only the pinned Linux build).** `docs/architecture.md#production-requirements` P27. Threshold: zero installed or executed files whose sha256 differs from the pin or the vendor's checksum; zero writes outside `~/.prodcaptain/cli/` and `~/.prodcaptain/tmp/`. Verification: T8, with the platform injected as `linux-amd64` and `linux-arm64`; the Linux acceptance records run `install-cli` for real on both architectures (Phase 5). Owner: operator. Timing: PR checks; the records before release.
- [ ] **P21 (runtime and mobile checks unavailable on Linux).** `docs/architecture.md#production-requirements`, "Reliability: on Linux, a project's runtime and mobile checks are reported as not available". Threshold: zero starts of `limactl`, `xcrun`, `emulator` or `adb` on Linux; every profile that configures them reported with the reason. Verification: T13 with the recording stubs. Owner: operator. Timing: PR checks.
- [ ] **P22 (no runtime started without a profile that needs it).** `docs/architecture.md#production-requirements` P22, "a run of a profile with no runtime and no mobile check starts no `limactl`, `xcrun simctl`, `emulator` or `adb`". Threshold: zero starts, on both platforms. Verification: the existing Go test, run with the platform injected as Linux and as darwin. Owner: operator. Timing: PR checks.
- [ ] **P23 (milestone run keeps a Linux machine awake).** `docs/architecture.md#production-requirements`, "Reliability: a milestone run works unattended … the machine stays awake", the Linux part. Threshold: the inhibitor held only while the driver lives; the run goes on with a warning when logind refuses. Verification: Go tests with an injected power seam (the command line names the driver's PID; a refusal gives the warning); live, `systemd-inhibit --list` in the `--full` Linux acceptance (Phase 5). Owner: operator. Timing: PR checks; the live check before release.
- [ ] **P24 (one fix action per Linux problem).** `docs/architecture.md#production-requirements` P30, installation help. Threshold: every Linux `doctor` problem has exactly one fix action, and none installs git or `gh`. Verification: the Go test over the registry with the platform injected as Linux, Ubuntu and Fedora `os-release` fixtures. Owner: operator. Timing: PR checks.
- [ ] **P25 (Linux sign-in file never read).** `docs/architecture.md#production-requirements` P5. Threshold: zero ProdCaptain accesses under `~/.claude` (or an account's `CLAUDE_CONFIG_DIR`) beyond E5's reads, `.credentials.json` included. Verification: the path guard tests in `internal/accounts` with a planted Linux sign-in file (name spelled in parts); the P5 lint test. Owner: operator. Timing: PR checks.
- [ ] **P26 (macOS unchanged by per-platform pins).** `docs/architecture.md#production-requirements`, "Reliability: macOS behaviour is unchanged by Linux support". Threshold: every existing required check passes on macOS arm64, iOS Simulator support included; the darwin pins' values unchanged. Verification: the required checks in certification; `install-cli` tests for `darwin-arm64`; the release tool's live device tests (`TestDevicesLive`) at the tag. Owner: operator. Timing: PR checks, and before release.
- Not applicable — architecture P8 (the sandbox boundaries): delivered and verified in Phase 3; this phase changes no isolation.

#### Usability acceptance:
- Journeys: `docs/journeys.md#J1 — Configure a project — J1.2`, `J1.3`, `J1.5`; `docs/journeys.md#J3b — Deliver a milestone — J3b.6`.
- Users and starting conditions: a first-time operator on the arm64 Fedora 44 Lima VM, non-root, ProdCaptain installed, no git, no agent CLIs; and an experienced engineer whose profile has a runtime and an iOS check.
- Setup and tasks: following only `docs/user-guide.md`, run `doctor`, install git as it says, run `prodcaptain install-cli`, sign in with `prodcaptain account login claude 1` and `codex 1`, run `doctor` again; the engineer runs `doctor` with the mobile profile.
- Observable outcomes: `doctor` names `sudo dnf install git`; `install-cli` prints one line per CLI; the second `doctor` shows no problem; the mobile profile shows "not available on Linux in this release" with its reason, and nothing starts.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 5: Release tool for three targets and Linux release acceptance

### Overview

The release tool builds three archives and one signed `checksums.txt`, and runs `linux-suite` and `vscode-test-linux` at the tag. `prodcaptain acceptance linux [--full]` records acceptance on the four Linux machines, each bound to its binary's sha256, and `publish` refuses a full release without them. `verify-release.sh` checks the three archives and the four records (ADR-034).

**Journey steps**: none

### Changes Required:

#### 1. Release build
**Files**: `tools/release/release.go:241-365`, `:955-974`, `:979-997`, `tools/release/release_test.go:362-363`
**Changes**: build the VSIX once, then three binaries with `CGO_ENABLED=0` and `GOOS`/`GOARCH` per target; `builtFrom` checks each against its own target; three tarballs; `checksums.txt` sorted by name, one `.sig`. The check run includes `linux-suite` and `vscode-test-linux` through the profile's runtime, as runs do. Tests with three fixture targets.

#### 2. `acceptance linux`
**Files**: `internal/factory/acceptance/linux.go` (new), `internal/app` (command registration), `schemas/linux-acceptance.json` (new, with `docs/imports.md`'s list and regex updated)
**Changes**: `prodcaptain acceptance linux [--full] --out <file>` records the binary's own sha256 (`/proc/self/exe`), the tag, the archive name, `/etc/os-release`, `uname -r`, the Landlock ABI and the userns sysctls, and the results of the extended self-test, T4's boundary list over planted fixtures, `doctor --json`, and `install-cli` for both pinned CLIs with their version probes, with `result: pass` only when all pass. `--full` also starts a real `develop-issue` run on a disposable GitHub repository and asks the operator to confirm each VS Code item (extension installed with `prodcaptain extension install`, binary found, live updates, an interactive step's questions in the box, a sign-in terminal from the Go spec, `systemd-inhibit --list` holding the lock during a milestone run), recording each answer. Refused on darwin. Go tests with injected probes.

#### 3. `publish` requires the four records
**File**: `tools/release/release.go:368-443`, `:1069-1088`
**Changes**: a full release requires `linux-acceptance-{ubuntu-24.04,fedora-44}-{arm64,amd64}.json` in `dist/<tag>/`, each with `result: pass`, the release's tag, and a `binary_sha256` equal to the sha256 of the `prodcaptain` inside its archive; all are attached. Pre-releases need none. Tests refusing a missing, failed, wrong-tag and mismatched record.

#### 4. `verify-release.sh` and `verify-release.yml`
**Files**: `.github/verify-release.sh` (D11 exception, edited in place), `.github/workflows/verify-release.yml`
**Changes**: expect three tarballs, check each `checksums.txt` line and each binary's `go version -m` against its target, and, for a full release, the four records with `jq`.

#### 5. Maintainer and user docs
**Files**: `docs/maintainers/releasing.md:96-117`, `docs/user-guide.md`
**Changes**: the release path with three archives, the Linux acceptance machines (Lima arm64 desktop VMs `vmType: vz` with a display, `--full`; the operator's amd64 Ubuntu 24.04 and Fedora 44 machines or VMs, headless), copying records into `dist/<tag>/`; the guide's "Verify a release" for Linux (`sha256sum`).

#### 6. Operator setup
The two arm64 desktop VMs in Lima exist since Phase 2. Provision the two amd64 machines or VMs and a disposable GitHub repository, and add `linux-release-acceptance` as T16 names. Until the amd64 machines exist, no full release with Linux archives can be published (ADR-034).

### Success Criteria:

#### Automated Verification:
- [ ] T9 (check plan) passes: `go test ./tools/release/ ./internal/update/`, within `prodcaptain check go-test`
- [ ] Acceptance tests pass: `go test ./internal/factory/acceptance/`
- [ ] Imports bookkeeping holds for the new schema (the `docs/imports.md` check run by hand)
- [ ] Existing required checks pass: `prodcaptain check go-vet`, `prodcaptain check go-vet-linux`, `prodcaptain check go-test`, `prodcaptain check govulncheck`, `prodcaptain check govulncheck-linux`, `prodcaptain check leak-check`, `prodcaptain check vscode-test`, `prodcaptain check linux-suite`, `prodcaptain check vscode-test-linux`

#### Manual Verification:
- [ ] T16 (check plan) passes: the four records exist for the release's archives, each passing, and `publish` accepts them.
- [ ] `verify-release.yml` passes on the published release.
- [ ] On the Mac, an installed bridge-release binary runs `prodcaptain update` to the published release and installs the `darwin-arm64` archive from its three-line `checksums.txt`. (No earlier Linux build exists to update from: on Linux, `update` per platform is verified by T9 and P27.)

#### Production criteria:
- [ ] **P27 (a signed archive per platform).** `docs/architecture.md#production-requirements` P2. Threshold: three archives, each checked against its target and listed in one signed `checksums.txt`, VSIX embedded; zero updates that install another platform's archive, a tampered archive or a bad signature. Verification: T9; `verify-release.yml` on the release. Owner: operator. Timing: PR checks; `verify-release.yml` after publication.
- [ ] **P28 (Linux release acceptance).** `docs/architecture.md#production-requirements` P25. Threshold: two projects and one sandbox on the Mac, as before; plus four passing Linux records, each binding the binary in its archive. Verification: `publish` tests refusing a missing, failed or mismatched record; T16, the operator's runs on the four machines. Owner: operator. Timing: before release.
- [ ] **P29 (static builds per target in the release).** `docs/architecture.md#production-requirements` P22. Threshold: three static binaries (`CGO_ENABLED=0`), each with the target's GOOS and GOARCH. Verification: `builtFrom` per target in the release-tool tests and at `publish`. Owner: operator. Timing: PR checks, and at `publish`.
- [ ] **P30 (Linux sandbox on real distributions).** `docs/architecture.md#production-requirements` P8, the acceptance records. Threshold: the same zero thresholds as P13, on stock Ubuntu 24.04 and Fedora 44 kernels, amd64 and arm64, against the exact archives. Verification: the records' extended self-test and boundary results (T16). Owner: operator. Timing: before release.
- Not applicable — architecture P11 (vulnerabilities): unchanged by the release tool; verified in Phase 2 on every PR and by the release tool's check run.

#### Usability acceptance:
- Journeys: none in the brief; the release path in `docs/maintainers/releasing.md` and the guide's "Verify a release".
- Users and starting conditions: the operator, on the Mac, with a signed tag at `origin/main`, the four acceptance machines and a disposable repository.
- Setup and tasks: following only `docs/maintainers/releasing.md` and the guide, run `go run ./tools/release build <tag>`, run `prodcaptain acceptance linux` (`--full` on the arm64 VMs) on each machine, copy the records, run `go run ./tools/release publish <tag>`; a user verifies a Linux archive with the guide's steps.
- Observable outcomes: `publish` refuses with a missing record and names it, then publishes with all four; the user's verification passes.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 6: Platform statements in every document

### Overview

Every platform statement names macOS arm64 and Ubuntu 24.04 and Fedora 44 on amd64 and arm64, with the two distributions differing only in test setup and installation instructions. This includes the brief's text, which the operator decided on 2026-12-31 this phase applies word for word.

**Journey steps**: none

### Changes Required:

#### 1. The brief
**File**: `docs/brief.md`
**Changes**: apply the five edits of `docs/plans/linux-compatibility.contracts.md` ("Not changed", `docs/brief.md`) word for word: Non-goals (line 50), Constraints, Deployment and configuration (line 160), Constraints, Implementation (runtime and devices macOS only), Release scope, In (`doctor`'s Linux fixes and the Linux compatibility stage), and Journeys, J3b ("keeping the machine awake"). As a change to the brief, its PR waits for the operator's **Approve and merge**.

#### 2. README, wiki and repository documents
**Files**: `README.md:95-106` (the Linux roadmap row and the platform statement), `CONTRIBUTING.md:41`, `:121-123`, `SECURITY.md:17`, `docs/wiki/Known-Limitations.md:35`, `Troubleshooting.md:14`, `Doctor-Reference.md:7`, `:11`, `Install-and-Update.md:14`, `:61`, `:79`, `Verify-a-Release.md:15`, `Security-Model.md:15`, `:18`, `What-ProdCaptain-Is.md:40`
**Changes**: name the three platforms; CONTRIBUTING says a Linux contributor runs `go run ./tools/linuxsuite`, and which CI jobs run where; SECURITY says agents run under the operator's own account on macOS or Linux, and states the Ubuntu sysctl's effect.

#### 3. User guide sweep
**File**: `docs/user-guide.md` (`:11`, `:24`, `:97`, `:335`, `:1655`, the Keychain statements `:460`, `:1520`, `:1539`, `caffeinate` `:1002`, and any left)
**Changes**: every remaining platform statement names the three platforms; Keychain statements say what holds on Linux.

#### 4. Embedded skill text
**File**: `skills/milestone-contracts/SKILL.md:41`
**Changes**: the platform wording, with `docs/imports.md`'s list and regex updated and its check run by hand.

### Success Criteria:

#### Automated Verification:
- [ ] `prodcaptain check leak-check` passes
- [ ] `prodcaptain check go-test` passes (embedded-content tests, view-model fixtures)
- [ ] No platform statement says macOS only: `grep -rn -i -E "apple silicon|macOS arm64|macOS only|only on macOS|the Mac|your Mac|no Linux" README.md CONTRIBUTING.md SECURITY.md docs/brief.md docs/user-guide.md docs/wiki/` lists only lines that also name Linux, that describe the runtime, devices or release tool, or that are about the operator's own Mac in the release path

#### Manual Verification:
- [ ] The brief's five edits match the proposed text word for word, and the operator approves them.
- [ ] `doc-triage` on ProdCaptain at the release commit finds no stale platform statement.

#### Production criteria:
- [ ] **P31 (every platform statement names Linux).** `docs/architecture.md#production-requirements`, "Deployment and configuration: every platform statement names Ubuntu 24.04 and Fedora 44 on amd64 and arm64". Threshold: the brief's platform scope, the architecture's Platform constraint, P1 and Technology set, the README roadmap and the user guide's install and setup steps updated; the two distributions differ only in test setup and install instructions. Verification: the guide-review criterion on the delivery issues; `doc-triage` at the release commit. Owner: operator. Timing: before release.
- [ ] **P32 (user guide current at release).** `docs/architecture.md#production-requirements` P21. Threshold: zero stale platform statements in `docs/user-guide.md` at the release commit. Verification: one `doc-triage` run on ProdCaptain at the release commit. Owner: operator. Timing: before release.
- Not applicable — architecture P8, P27 and P25 (the check sandbox, `install-cli` for the Linux builds, Linux acceptance records): this phase changes documents only.

#### Usability acceptance:
- Journeys: `docs/journeys.md#J1 — Configure a project — J1.2`, `J1.3` (as documented), for a reader choosing a platform.
- Users and starting conditions: a first-time operator with a Fedora 44 amd64 machine who has never used ProdCaptain.
- Setup and tasks: reading only `README.md` and `docs/user-guide.md`, decide whether their machine is supported, then install and set up.
- Observable outcomes: the README and guide say Fedora 44 amd64 is supported, the install steps for it are complete, and the runtime and test devices are stated as macOS only.

---

## Check plan

- **T1 (check plan).** Check: `go-vet-linux`. Criterion: The `prodcaptain` binary builds with `CGO_ENABLED=0` for linux/amd64 and linux/arm64 as well as darwin/arm64, and `go vet ./...` passes for each of the three targets. Runner: A new check that cross-builds `./cmd/prodcaptain` with `CGO_ENABLED=0` and runs `go vet ./...` with `GOOS=linux` for `GOARCH=amd64` and `arm64`, in the check sandbox on the operator's Mac, with no network. Setup: none: the `deps` check has already downloaded the modules into the shared module cache. Data, none needed: none. Outstanding requirements: the check `go-vet-linux` is not in the profile: add it with `prodcaptain profile add-check go-vet-linux --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T2 (check plan).** Check: `go-test`. Criterion: The platform guard accepts darwin/arm64, linux/amd64 and linux/arm64 and refuses every other platform, naming the platform it found. Runner: A Go unit test of the platform guard, run by `go test` in the check sandbox on the operator's Mac. Setup: none. Data, a seeded fixture: A table of GOOS/GOARCH pairs passed to the guard (darwin/arm64, linux/amd64, linux/arm64, darwin/amd64, windows/amd64, linux/386, freebsd/arm64), with the expected accept or refusal message. Outstanding requirements: none. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T3 (check plan).** Check: `linux-suite`. Criterion: On Ubuntu 24.04 and Fedora 44, on amd64 and arm64, as a non-root user: a detached run completes after the parent's process group is killed; `prodcaptain stop` sends SIGTERM, then SIGKILL after 3 s, to the agent's process group and leaves zero of the run's agent processes alive; `resume` kills an orphaned group only when its recorded start time matches; and `resume --attach` runs an interactive step in a terminal and restores the terminal's modes when it ends. Runner: The shared Linux container suite, driven by a Go tool in the repository (no shell script, D11), which runs the Linux build's Go tests in the Ubuntu 24.04 and Fedora 44 containers as a non-root user, locally and in the GitHub Actions matrix; not the check sandbox, which can't start containers. Setup: Ubuntu 24.04 and Fedora 44 container images with git and the pinned Go toolchain (go1.27.5), a non-root user, and a pseudo-terminal for the attach test. Data, a seeded fixture: A disposable git repository, fixture agent CLIs that sleep, ignore SIGTERM or ask a question, and a recorded run state with an orphaned group whose start time matches and one whose start time doesn't. Technology outside the technology set: a container runtime (Docker Engine or Podman) with Ubuntu 24.04 and Fedora 44 container images. Outstanding requirements: No container runtime is available to ProdCaptain's checks: the check sandbox can't start containers, and the ProdCaptain profile configures no runtime; The operator hasn't given permission to download the Ubuntu 24.04 and Fedora 44 images and the Linux Go toolchain into the suite's environment; the profile records no `permissions`; Running the amd64 containers locally needs an amd64 Linux host or emulation, which the operator's arm64 Mac doesn't provide natively; the check `linux-suite` is not in the profile: add it with `prodcaptain profile add-check linux-suite --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T4 (check plan).** Check: `linux-suite`. Criterion: On Ubuntu 24.04 and Fedora 44, on amd64 and arm64, the Linux check sandbox enforces the seatbelt's boundaries for agent checks and certification checks alike: zero successful writes outside the worktree or to `.git`; zero successful reads of `~/.ssh`, `~/.config/gh`, `~/.claude/.credentials.json`, any account's sign-in folder or other files in the home folder; zero successful connections to the Secret Service on the D-Bus session bus; zero network connections unless the check has `network: true`; and no environment variable outside the documented list. Runner: Sandbox boundary tests in the shared Linux container suite, run as a non-root user in the Ubuntu 24.04 and Fedora 44 containers on amd64 and arm64, locally and in the GitHub Actions matrix. Setup: A non-root user's home with planted fake credential files (`~/.ssh/id_ed25519`, `~/.config/gh/hosts.yml`, `~/.claude/.credentials.json`, an account sign-in folder), a D-Bus session bus with a stub Secret Service, and a local listener outside the sandbox as the network target. Data, a seeded fixture: Planted fake credentials and marker files, and fixture checks that each try one forbidden write, read, connection or environment read, with and without `network: true`. Technology outside the technology set: a container runtime (Docker Engine or Podman) with Ubuntu 24.04 and Fedora 44 container images. Outstanding requirements: No container runtime is available to ProdCaptain's checks: the check sandbox can't start containers, and the ProdCaptain profile configures no runtime; The operator hasn't given permission to download the Ubuntu 24.04 and Fedora 44 images into the suite's environment; the profile records no `permissions`; The container settings the Linux isolation mechanism needs (for example user namespaces or seccomp under the container runtime's default profile, and Ubuntu 24.04's AppArmor restriction on unprivileged user namespaces on the runner host) are undecided until the architecture chooses the mechanism; the check `linux-suite` is not in the profile: add it with `prodcaptain profile add-check linux-suite --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T5 (check plan).** Check: `linux-suite`. Criterion: On Linux, `doctor` runs the sandbox self-test and reports a failed probe as a problem with one fix action, and every editing run refuses to start with a next action when isolation can't be enforced; no check ever runs outside the sandbox as a fallback. Runner: Tests in the shared Linux container suite, run as a non-root user in the Ubuntu 24.04 and Fedora 44 containers, locally and in the GitHub Actions matrix. Setup: One container where the isolation mechanism works, and one started without the kernel feature or permission it needs, so the probe fails. Data, a seeded fixture: A disposable repository with an active fixture profile and one required check, and an editing workflow started in each container. Technology outside the technology set: a container runtime (Docker Engine or Podman) with Ubuntu 24.04 and Fedora 44 container images. Outstanding requirements: No container runtime is available to ProdCaptain's checks: the check sandbox can't start containers, and the ProdCaptain profile configures no runtime; The operator hasn't given permission to download the Ubuntu 24.04 and Fedora 44 images into the suite's environment; the profile records no `permissions`; the check `linux-suite` is not in the profile: add it with `prodcaptain profile add-check linux-suite --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T6 (check plan).** Check: `linux-suite`. Criterion: A representative workflow, run as a non-root user in the Ubuntu 24.04 and Fedora 44 containers on amd64 and arm64 with a disposable repository, agent fixtures and the recording `gh` stub, completes after a failed check is repaired and the run is stopped and resumed; it leaves zero run processes alive and repeats zero commits, pushes, pull requests, comments or issues. Runner: The representative-workflow test of the shared Linux container suite, run as a non-root user in the Ubuntu 24.04 and Fedora 44 containers on amd64 and arm64, locally and in the GitHub Actions matrix. Setup: The Linux `prodcaptain` binary installed for the non-root user, `PRODCAPTAIN_HOME` in a temporary folder, `PRODCAPTAIN_GH`, `PRODCAPTAIN_CLAUDE` and `PRODCAPTAIN_CODEX` pointing at the recording stub and fixture agents. Data, a seeded fixture: A disposable git repository with a bare origin, a fixture profile with one required check that fails on the first candidate and passes after the fixture repair turn, and recorded agent handoffs. Technology outside the technology set: a container runtime (Docker Engine or Podman) with Ubuntu 24.04 and Fedora 44 container images. Outstanding requirements: No container runtime is available to ProdCaptain's checks: the check sandbox can't start containers, and the ProdCaptain profile configures no runtime; The operator hasn't given permission to download the Ubuntu 24.04 and Fedora 44 images and the Linux Go toolchain into the suite's environment; the profile records no `permissions`; Running the amd64 containers locally needs an amd64 Linux host or emulation, which the operator's arm64 Mac doesn't provide natively; the check `linux-suite` is not in the profile: add it with `prodcaptain profile add-check linux-suite --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T7 (check plan).** Check: `linux-suite`. Criterion: The same container suite (the Go tests, installation, `doctor` and the representative workflow) runs locally and in one GitHub Actions matrix of the Ubuntu 24.04 and Fedora 44 containers on `ubuntu-24.04` (amd64) and `ubuntu-24.04-arm` (arm64), with no secret, a read-only token, `pull_request` only, every action pinned by commit, and no paid service. Runner: GitHub Actions container jobs in `.github/workflows/ci.yml`: a matrix of the Ubuntu 24.04 and Fedora 44 containers on `ubuntu-24.04` and `ubuntu-24.04-arm`, running the same Go suite driver as the local run, with the workflow linters checking its permissions and pins. Setup: The container images pulled by the runner, the pinned Go toolchain, and no secret. Data, a seeded fixture: The same disposable repositories, agent fixtures and recording `gh` stub as the local run. Technology outside the technology set: a container runtime (Docker Engine or Podman) with Ubuntu 24.04 and Fedora 44 container images. Outstanding requirements: The operator hasn't given permission for hosted CI to run the Linux container matrix on `ubuntu-24.04` and `ubuntu-24.04-arm`; the profile records no `permissions`; Whether `ubuntu-24.04-arm` runners and the Linux minutes stay free depends on the repository being public, which the contract documents don't confirm; the check `linux-suite` is not in the profile: add it with `prodcaptain profile add-check linux-suite --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T8 (check plan).** Check: `go-test`. Criterion: `prodcaptain install-cli` on Linux installs only the pinned Linux builds of Claude Code and Codex for the machine's architecture: zero installed or executed files whose sha256 differs from the pin or the vendor's checksum, and zero writes outside `~/.prodcaptain/cli/` and `~/.prodcaptain/tmp/`. Runner: Go tests of `internal/install` with the target platform injected, run by `go test` in the check sandbox on the operator's Mac, against a local HTTPS server and the recording `gh` stub. Setup: A local HTTPS server and the recording `gh` stub, as the existing install-cli tests use. Data, a seeded fixture: Fixture Linux artifacts for amd64 and arm64: a Claude release manifest with Linux platforms, Codex Linux packages and their SHA256SUMS, plus a tampered binary, a checksum mismatch, an oversize body, a cross-host redirect and an escaping archive entry. Outstanding requirements: The pinned Linux artifacts are not chosen yet (Claude Code's glibc or musl build, and Codex's Linux package for each architecture), so the pins' sha256 values don't exist. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T9 (check plan).** Check: `go-test`. Criterion: The release tool builds signed `linux-amd64` and `linux-arm64` archives beside the `darwin-arm64` one, each listed in the signed `checksums.txt` with the VSIX embedded in its binary; `prodcaptain update` installs only the archive for the platform it runs on, and refuses another platform's archive, a tampered archive or a bad signature, leaving the current binary in place. Runner: Release-tool and `internal/update` Go tests, run by `go test` in the check sandbox on the operator's Mac, with the target platform injected. Setup: A throwaway SSH signing key and `allowed_signers` generated by the test, and the recording `gh` stub. Data, a seeded fixture: Fixture releases with archives for darwin-arm64, linux-amd64 and linux-arm64, a tampered archive, a wrong-platform archive and a bad `checksums.txt.sig`. Outstanding requirements: none. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T10 (check plan).** Check: `go-test`. Criterion: The module graphs of the binary and the tests for linux/amd64 and linux/arm64 hold no module outside the dependency allowlist. Runner: The dependency allowlist test in `internal/content`, extended to read `go list -deps` with `GOOS=linux` for amd64 and arm64, run by `go test` in the check sandbox on the operator's Mac. Setup: none. Data, none needed: none. Outstanding requirements: none. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T11 (check plan).** Check: `govulncheck-linux`. Criterion: `govulncheck` reports zero reachable vulnerabilities for linux/amd64 and linux/arm64, as for darwin/arm64. Runner: A new check that runs `go tool govulncheck ./...` with `GOOS=linux` for `GOARCH=amd64` and `arm64`, in the check sandbox on the operator's Mac. Setup: none. Data, real external data: The Go vulnerability database. Access: vuln.go.dev over HTTPS, which the check reaches only with `network: true`, as the existing `govulncheck` check does. Outstanding requirements: the check `govulncheck-linux` is not in the profile: add it with `prodcaptain profile add-check govulncheck-linux --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T12 (check plan).** Check: `vscode-test-linux`. Criterion: In VS Code on Ubuntu 24.04 and Fedora 44, the extension installed with `prodcaptain extension install` finds the Linux binary through `prodcaptain.path`, `PATH` or `~/.local/bin`, shows run updates from `prodcaptain watch --json`, answers an interactive step's questions in the box, and opens a sign-in terminal from the Go-supplied terminal spec. Runner: The extension's `@vscode/test-cli` suite against the Linux `prodcaptain` binary, run under Xvfb in the Ubuntu 24.04 and Fedora 44 containers by the shared Linux suite, locally and in the GitHub Actions matrix. Setup: Node.js 24 with npm, the Linux `prodcaptain` binary, Xvfb, and `@vscode/test-electron`'s download of Linux VS Code into the check home. Data, a seeded fixture: Recorded JSON envelope and `watch` fixtures, a fixture run parked on an interactive step's questions, and a fixture sign-in terminal spec. Technology outside the technology set: Xvfb. Outstanding requirements: No container runtime is available to ProdCaptain's checks: the check sandbox can't start containers, and the ProdCaptain profile configures no runtime; The operator hasn't given permission to download Linux VS Code, Xvfb and the container images into the suite's environment; the profile records no `permissions`; the check `vscode-test-linux` is not in the profile: add it with `prodcaptain profile add-check vscode-test-linux --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T13 (check plan).** Check: `go-test`. Criterion: On macOS arm64, every existing required check still passes and behaviour is unchanged, iOS Simulator support included; on Linux, `doctor` reports a profile's runtime or mobile check as not available on Linux in this release, with its reason, and no run starts `limactl`, `xcrun`, `emulator` or `adb`. Runner: Go tests of `internal/doctor` and the run driver with the platform injected as Linux, run by `go test` in the check sandbox on the operator's Mac, beside the unchanged macOS tests. Setup: Recording `limactl`, `xcrun simctl`, `emulator` and `adb` stubs, as the Stage 8 tests use. Data, a seeded fixture: Fixture profiles with a runtime, an iOS check and an Android check. Outstanding requirements: none. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T14 (check plan).** Check: `go-test`. Criterion: No package under `internal/engine` imports `internal/app`, so a later desktop interface can reuse the engine; OS-specific code is limited to process identity, terminal control, power management and check isolation, behind build constraints. Runner: A Go test in `internal/content` that reads the import graph of `internal/engine/...` for darwin and linux targets, and lists the files with OS build constraints against the allowed concerns, run by `go test` in the check sandbox on the operator's Mac. Setup: none. Data, none needed: none. Outstanding requirements: none. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T15 (check plan).** Check: `leak-check`. Criterion: The leak check reports zero matches, the Linux container suite, its fixtures and the CI workflow included. No new test: the check covers the criterion as it is. Outstanding requirements: none. Status: planned, not run; it passes only when a delivery's run of the check passes.
- **T16 (check plan).** Check: `linux-release-acceptance`. Criterion: For release acceptance, the operator verifies sandbox enforcement directly on an Ubuntu 24.04 VM and a Fedora 44 host or VM, and the VS Code extension on Linux with real Claude Code, Codex and GitHub sign-ins on a disposable project, against the exact archives the release tool built; a release whose Linux archives lack that record is not published. Runner: The operator on an Ubuntu 24.04 VM and a Fedora 44 host or VM, running the Linux archives the release tool built, with the sandbox boundary tests and a VS Code session; the result is recorded against each archive's sha256 for the release tool's `publish`. Setup: An Ubuntu 24.04 VM and a Fedora 44 host or VM with VS Code, git and `gh`; `install-cli` for the pinned Claude Code and Codex; a disposable GitHub repository. Data, real external data: Real Claude Code, Codex and GitHub sign-ins on a disposable project. Access: The operator's own Claude, ChatGPT and GitHub accounts, signed in through each CLI's own login on the VMs, with internet access from the VMs to Anthropic, OpenAI and GitHub. Technology outside the technology set: Ubuntu 24.04 and Fedora 44 virtual machines for release acceptance. Outstanding requirements: No Ubuntu 24.04 VM or Fedora 44 host or VM is provisioned, and the technology to host them is not chosen; The operator hasn't given permission for evidence from a person on these machines, or for the VMs' sign-ins to the operator's accounts; the profile records no `permissions`; No disposable GitHub repository for Linux acceptance exists yet; How the Linux acceptance record is bound to the archives' sha256 and required by `publish` is not designed yet; the check `linux-release-acceptance` is not in the profile: add it with `prodcaptain profile add-check linux-release-acceptance --command=<command>` before this issue's delivery, which runs it. Status: planned, not run; it passes only when a delivery's run of the check passes.

Where a line's outstanding requirement is now settled by an approved ADR, the line still stands as written, and the requirement stays outstanding until the operator acts: ADR-033 chose Docker Engine in ProdCaptain's own Lima runtime and amd64 in CI (T3 to T7, T12), and the operator still configures the runtime and gives the download permissions; ADR-032 chose the namespace mechanism and the container options (T4); ADR-034 chose the machines and the record binding (T16), and the operator still provisions them; Phase 4's first task records the pins (T8). No phase assumes a check can run before its outstanding requirements are met.

## Testing Strategy

### Unit Tests:
- On the Mac, in `go-test`: the guard table; `doctor`'s platform, Linux fixes, cause table and ABI warning with injected `/etc/os-release`, `/proc/sys` and ABI; the `/proc/<pid>/stat` parser; `update` and the release tool with three fixture targets; `install-cli` with the platform injected; the runtime and devices refusal with recording stubs; `LinuxPower` with an injected seam and a fake `/sys/class/power_supply`; the driver's argv; T14 and T10; `MultiAccount` per platform; `extension.NoCode` per platform.
- Key edge cases: a process name containing `) (`; a zombie-only group; an identity recorded before a reboot; a malformed or duplicate `checksums.txt` line; a wrong-platform archive; Landlock ABI 4 versus 6; a credential path under a `PATH` parent; root on Linux; an unqualified distribution.

### Integration Tests:
- In `linux-suite` (Ubuntu 24.04 and Fedora 44, amd64 in CI and arm64 locally and in CI): the Linux halves, attach through a pseudo-terminal, the sandbox boundaries with planted credentials and a stub Secret Service (a Go listener at the session-bus path, no D-Bus program), the refusal container, installation from a fixture release, `doctor --json`, the representative workflow with stop and resume, and the extension under Xvfb.
- On the arm64 Lima VMs, from Phase 3: ADR-032's kernel facts on the stock Ubuntu 24.04, HWE Ubuntu 24.04 and Fedora 44 kernels.
- On the acceptance machines: the four Linux records, with `--full` on the arm64 VMs.

### Manual Testing Steps:
1. On the stock Ubuntu 24.04 arm64 Lima VM, install from the guide, run `doctor`, apply the sysctl fix, and confirm the sandbox shows ✓.
2. Run `install-cli`, sign in to account 1 of each provider, run `doctor` again: no problem.
3. Install the extension, start `develop-issue` on the disposable repository, answer an interactive step in the box, stop and resume the run.
4. Start a milestone run and confirm `systemd-inhibit --list` shows the lock only while it works.
5. On a profile with a runtime and an iOS check, confirm `doctor` says "not available on Linux in this release" and nothing starts.

## Performance Considerations

- Namespace setup adds milliseconds per check; one check at a time per run, as today. The PID namespace makes cleanup constant-time.
- `groupEnded` reads `/proc` once per poll only after `kill(-pgid, 0)` reports the group alive.
- The suite's runtime grows CI time by four Linux legs per pull request, on free runners for a public repository; Local CI and `RC/` pull requests skip the arm64 legs the run certified.

## Migration Notes

- **Bridge release first.** A binary older than the bridge release refuses a several-line `checksums.txt`; its operator updates to the bridge release first, as its notes and the guide say.
- **Pins.** The `Pin` struct changes shape; every reader moves to `Artifacts[platform]` in the same change. The darwin values are unchanged.
- **Process identity** strings recorded on macOS are unchanged; Linux records are new, so no stored run changes format.
- **Rollback.** A Linux release can be withdrawn by publishing the next darwin-and-Linux release; the bridge parser accepts both. No stored state needs migration.
- **Ubuntu machines** keep the sysctl file the fix wrote until the operator removes it, as the guide says.

## References

- Feature brief: `docs/plans/linux-compatibility.brief.json` (rendered `docs/plans/linux-compatibility.brief.md`)
- Contract manifest: `docs/plans/linux-compatibility.contracts.json`; contract update summary: `docs/plans/linux-compatibility.contracts.md`
- Research: `docs/research/2026-12-31-linux-compatibility-design.md`
- Solution architecture: `docs/2026-12-31-linux-compatibility-solution-architecture.md`
- ADRs: `docs/adr/ADR-031-linux-platform-support.md`, `ADR-032-linux-check-sandbox.md`, `ADR-033-linux-container-suite.md`, `ADR-034-linux-release-acceptance.md`, `ADR-035-keeping-a-linux-machine-awake.md`; superseded in part: ADR-010, ADR-014, ADR-015, ADR-021, ADR-026
- Contract documents: `docs/brief.md`, `docs/journeys.md`, `docs/architecture.md#production-requirements`, `docs/architecture.md#technology-set`
- Similar implementations: the guard `internal/app/app.go:463-468`; the seatbelt `internal/factory/sandbox/sandbox.go:281-384`; the `internal` subcommands `internal/app/agentcmds.go:100-115`; the power seam `internal/factory/milestone/milestone.go:395-396`
- GitHub Project for this plan's issues: <https://github.com/users/lbardelli/projects/14> (*operator*, 2026-12-31)
