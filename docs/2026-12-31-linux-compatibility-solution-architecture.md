---
date: 2026-12-31T01:33:56+0000
architect: Claude (designer role, ProdCaptain run 20261231-005835-e1fd46)
repository: lbardelli/prodcaptain
topic: "Linux compatibility: the ProdCaptain CLI and VS Code extension on Ubuntu 24.04 and Fedora 44, amd64 and arm64"
tags: [architecture, solution-design, linux-compatibility, check-sandbox, namespaces, platform-guard, engine, install-cli, update, release-tool, ci, linux-suite, release-acceptance, milestone, vscode]
status: complete
last_updated: 2026-12-31
---

# Solution Architecture: Linux compatibility (Ubuntu 24.04 and Fedora 44, amd64 and arm64)

**Branch**: main
**Repository**: lbardelli/prodcaptain

Inputs: the feature brief `docs/plans/linux-compatibility.brief.json` (rendered as `docs/plans/linux-compatibility.brief.md`) and its research, `docs/research/2026-12-31-linux-compatibility-design.md` (cited below as *research §n*). The operator answered eight design questions in this step. Each answer is cited as *operator, 2026-12-31*.

## Objective

Run the existing `prodcaptain` binary and its VS Code extension on Ubuntu 24.04 and Fedora 44, on amd64 and arm64. Both personas can then deliver from a Linux machine with the same guarantees they have on the Mac:

- checks run in a sandbox with the seatbelt's boundaries;
- runs survive, stop, resume and attach as they do today;
- the pinned agent CLIs install verified;
- releases are signed and accepted against their exact bytes.

One Go test driver runs the same Linux container suite on the operator's Mac and in one GitHub Actions matrix. The workflow engine stays independent of the CLI and the extension.

## Scope

The feature brief's `acceptance[]` and `journey_changes[]`, for the release that ships the feature (Scope and release: a feature brief). Everything below is in that release. The brief's Non-goals stay out:

- the project runtime and Android emulation on Linux;
- iOS Simulator support anywhere but macOS;
- other distributions, Windows and Intel Macs;
- running ProdCaptain as root;
- building or publishing releases in hosted CI;
- distribution packages and a Marketplace listing;
- the desktop application itself.

The operator deferred nothing from this release.

Covered:

- the platform guard;
- the per-OS halves of the engine and of the process and terminal code;
- a Linux check sandbox and its self-test;
- the Linux credential stores;
- `install-cli`, `update`, `extension install` and the release tool for three targets;
- `doctor` on Linux;
- keeping a Linux machine awake in a milestone run;
- the Linux container suite, locally and in CI;
- Linux release acceptance;
- the contract changes these need.

## Contract Documents

- **Journey steps served:**
  - `docs/journeys.md#J1 — Configure a project` (J1.2): `doctor` runs the Linux self-test and gives Linux fix actions; runtime and mobile checks are reported as not available on Linux.
  - `docs/journeys.md#J1 — Configure a project` (J1.3): `install-cli` installs the pinned Linux builds; the never-read-tokens rule covers Claude Code's sign-in file.
  - `docs/journeys.md#J1 — Configure a project` (J1.5): the runtime and test devices are refused on Linux, with the reason.
  - `docs/journeys.md#J3 — Deliver an issue` (J3.5): agent and certification checks run in the Linux check sandbox, never outside it.
  - `docs/journeys.md#J3b — Deliver a milestone` (J3b.6): the Linux machine is kept awake with `systemd-inhibit`.
  - `docs/journeys.md#J5 — Recover` (J5.2): Stop ends the agent's process group, SIGTERM then SIGKILL after 3 s.
  - `docs/journeys.md#J5 — Recover` (J5.3): orphans are found by the Linux process identity; `resume --attach` works in a Linux terminal.
  - `docs/journeys.md#J8 — Start a project from scratch` (J8.3): an interactive step in a terminal, or in the box in VS Code on Linux.
- **Architecture documents and ADRs read:**
  - `docs/brief.md`, `docs/journeys.md` and `docs/architecture.md`;
  - `docs/adr/ADR-002`, `ADR-008`, `ADR-009`, `ADR-010`, `ADR-014`, `ADR-015`, `ADR-019`, `ADR-021`, `ADR-024`, `ADR-025`, `ADR-026` and `ADR-029`, through the research's reading of them (research, Preconditions and Historical Context);
  - `ADR-014`, read in full.
- **Missing roles:** none. `brief`, `user_journey`, `architecture` and `adr_dir` are all present.
- **ADRs proposed.** The contract-doc update writes those the operator agrees to. The next free number is 031.
  - `ADR-031-linux-platform-support.md`: ProdCaptain runs on Ubuntu 24.04 and Fedora 44, on amd64 and arm64, beside macOS arm64. In detail:
    - the guard accepts linux/amd64 and linux/arm64, and `doctor` warns on an unqualified distribution;
    - OS-specific code is limited to four concerns;
    - pins exist per platform, and `update` installs per platform, after a bridge release;
    - it uses the Linux system's `/usr/bin/ssh-keygen`;
    - each provider stays at one account on Linux until ADR-008's spike qualifies the Linux build.

    It supersedes the brief's platform decision of 2026-12-14. It supersedes in part ADR-010 (a darwin/arm64-only build), ADR-015 (darwin-only artifacts) and ADR-026 (macOS-only test jobs).
  - `ADR-032-linux-check-sandbox.md`: on Linux, the check sandbox is user, mount, PID, IPC and network namespaces that the binary sets up itself in pure Go. Landlock socket scoping is added where the kernel has it, with a warning where it doesn't. On Ubuntu, the fix action turns off `kernel.apparmor_restrict_unprivileged_userns`. It supersedes ADR-014 in part: its mechanism on Linux. The seatbelt and ADR-014's rules are unchanged.
  - `ADR-033-linux-container-suite.md`: the Linux container suite.
    - A Go driver, `tools/linuxsuite`, runs it.
    - Docker Engine runs it, in ProdCaptain's own project runtime (ADR-024) on the Mac and on GitHub-hosted `ubuntu-24.04` and `ubuntu-24.04-arm` runners.
    - It uses Ubuntu 24.04 and Fedora 44 images pinned by digest, and Xvfb for the extension tests.

    It widens what Lima and Docker Engine own, and supersedes ADR-026 in part (the CI layout).
  - `ADR-034-linux-release-acceptance.md`: Linux release acceptance.
    - linux-arm64: Ubuntu 24.04 and Fedora 44 arm64 desktop VMs in Lima, with real sign-ins and VS Code.
    - linux-amd64: a headless acceptance on amd64 machines the operator provides.
    - Records are bound to each binary's sha256, `publish` refuses a full release without them, and `verify-release` checks them.
  - `ADR-035-keeping-a-linux-machine-awake.md`: `milestone.awake` holds a `systemd-inhibit` block lock for the driver's lifetime, and reads the battery from `/sys/class/power_supply`. It supersedes ADR-021 in part (its power tools).

## Constraints and Assumptions

- **Team.** One operator, delivering with agents (`docs/brief.md#constraints`). Every Linux component must be debuggable from files and logs, and repairable with one command, as on the Mac (`docs/architecture.md#constraints`).
- **Platform.**
  - macOS 15 or later on Apple silicon, plus Ubuntu 24.04 and Fedora 44 on amd64 and arm64.
  - Linux runs as a non-root user.
  - The operator's development and release machine stays an arm64 Mac (ADR-010).
- **Deployment.** One static binary per platform and architecture (`CGO_ENABLED=0`). There is no new required daemon, database or language runtime, and no recurring cost (brief acceptance; `docs/architecture.md#constraints`).
- **D11.**
  - All new code and tooling is Go.
  - The container setup runs `apt-get`, `dnf`, `useradd` and the like as argv from the Go driver, never as shell scripts or Dockerfile `RUN` lines.
  - Workflow `run:` lines stay one command each, as `ci.yml` has today.
  - `.github/verify-release.sh` is one of the three named shell exceptions, and is edited in place.
- **Dependencies.** No new Go module. The Linux code uses `syscall`, `golang.org/x/sys/unix` (already allowed) and the standard library.
- **Repository visibility.** The repository is public: `docs/brief.md#constraints` (Deployment and configuration, #334) makes its releases downloadable by any GitHub account. The arm64 CI leg depends on that, and is skipped if the repository turns private (below).
- **No web research in this step.** The run's permissions refused web search. Every vendor or platform fact below that the codebase can't show is marked **unverified** in [Platform and Provider Constraints](#platform-and-provider-constraints). Each has a named verification, which a delivery issue runs before its code depends on the fact.

## Executive Summary

The binary gets the Linux halves of four OS-specific concerns, behind build constraints:

- **process identity:** `/proc/<pid>/stat` start time plus the boot ID;
- **terminal control:** `TCGETS`/`TCSETS` and Linux pseudo-terminals;
- **power management:** `systemd-inhibit`;
- **check isolation:** namespaces.

Everything else is already POSIX-generic: `Setsid`, `flock`, process groups, and SIGTERM then SIGKILL after 3 s (research §3).

The Linux check sandbox re-executes `prodcaptain` as `internal sandbox-init`, in new user, mount, PID, IPC and (without `network: true`) network namespaces. Before it runs the check as the operator's own uid, with no capabilities:

- it makes the host's filesystem read-only;
- it mounts empty folders over the home folder, `/run`, `/tmp` and the credential paths;
- it mounts `.git` read-only, or hides it for agent checks.

That is the only Linux mechanism that keeps every seatbelt boundary. Landlock alone can't carve `.git` out of the worktree or hide a path-named D-Bus socket on Ubuntu's 6.8 kernel. It adds no tool and no module.

The rest reuses what exists:

- the pins, `update` and the release tool become per-platform;
- `doctor` gains Linux fixes;
- the Linux container suite reuses ProdCaptain's own Lima runtime on the Mac and Docker on GitHub's Linux runners, through one Go driver;
- release acceptance adds Linux records bound to each binary's sha256.

This is the simplest design that meets every acceptance criterion: no new daemon, module or service, two small platform tools (`systemd-inhibit` and Xvfb), and container images for tests only.

## Target Outcome

- **Release assets.**
  - `prodcaptain-<tag>-darwin-arm64.tar.gz`, `prodcaptain-<tag>-linux-amd64.tar.gz` and `prodcaptain-<tag>-linux-arm64.tar.gz`, each holding one `prodcaptain` with the VSIX embedded;
  - one `checksums.txt` listing all three, and its `checksums.txt.sig`;
  - for a full release, `acceptance-report.json` (darwin, unchanged) and four Linux acceptance records: `linux-acceptance-<distro>-<arch>.json` for `ubuntu-24.04` and `fedora-44`, on `arm64` and on `amd64`.
- **On a Linux machine:**
  - `~/.local/bin/prodcaptain`;
  - `~/.prodcaptain/` with the same layout as on the Mac, the pinned Linux Claude Code and Codex under `~/.prodcaptain/cli/`;
  - the extension, installed with `prodcaptain extension install`.
- **In CI:** a `linux` job matrix, {`ubuntu-24.04`, `ubuntu-24.04-arm`} × {`ubuntu-24.04`, `fedora-44`}, on pull requests, feeding `CI result`.
- **On the Mac:**
  - `linux-suite` and `vscode-test-linux` run as runtime checks of ProdCaptain's own profile;
  - `go-vet-linux` and `govulncheck-linux` run in the seatbelt.

## Recommended Architecture

One binary per platform. The CLI, driver, engine, factory and extension interface are unchanged. Platform differences sit behind the four concerns, each a pair of `_darwin.go` / `_linux.go` files with one shared interface. Features the brief keeps off Linux are refused at one choke point each, never by scattered `GOOS` checks:

- the project runtime: `internal/lima.Find`;
- test devices: `internal/devices.Find`;
- the profile commands `profile runtime` and `profile devices`.

| Concern (T14's allowed set) | darwin (unchanged behaviour) | linux (new) |
| --- | --- | --- |
| Process identity | `kern.proc.pid` `P_starttime`; `kern.proc.pgrp` with `SZOMB`; `waitid` darwin `siginfo`; `idb_companion` scan by sysctl | `/proc/<pid>/stat` field 22 (start time in clock ticks), with `/proc/sys/kernel/random/boot_id`, as `"<boot_id>:<ticks>"`; the group ends when no `/proc/*/stat` has `pgrp == pgid` and a state other than `Z`; `unix.Waitid(P_PID, …, WEXITED\|WNOWAIT)`; no companion scan (devices are refused) |
| Terminal control | `TIOCGETA`/`TIOCSETA`; `ptytest` with `TIOCPTYGRANT`/`TIOCPTYUNLK`/`TIOCPTYGNAME` | `TCGETS`/`TCSETS`; `ptytest` with `/dev/ptmx`, `TIOCSPTLCK` and `TIOCGPTN` |
| Power management | `/usr/bin/caffeinate -i -w <pid>`; `/usr/bin/pmset -g batt` | `/usr/bin/systemd-inhibit --what=sleep:idle:handle-lid-switch --who=ProdCaptain --why=<run> --mode=block <self> internal wait-pid <pid>`; battery from `/sys/class/power_supply/*/{type,online,status}` |
| Check isolation | `/usr/bin/sandbox-exec` and the seatbelt profile | `<self> internal sandbox-init` in namespaces ([Linux check sandbox](#linux-check-sandbox-internalfactorysandbox-linux-half)) |

`classifyWaitStatus` becomes one portable file using `syscall.WaitStatus`'s `Stopped`, `StopSignal` and `Continued`. The wait-status encoding is then no longer an OS concern.

`tools/release` gets `//go:build darwin` on every file: the release tool runs only on the operator's Mac (ADR-010). Its darwin `x/sys` calls (research §2) then no longer stop `GOOS=linux go vet ./...`.

## Technology Set

Repository-wide tooling default: the Go toolchain (`go 1.27.0`, `toolchain go1.27.5`), run on the operator's Mac, or on a supported Linux machine for a contributor. It covers checks, developer setup, linting, code generation, the release tool (Mac only), the Linux suite driver and other repository tooling, as `go test`, `go vet`, `go run ./tools/…` and `go tool govulncheck`. Only `vscode/` uses its own npm scripts.

| Technology | Kind | Owns | Justification |
| --- | --- | --- | --- |
| Go 1.27 (`go 1.27.0`, `toolchain go1.27.5`) | language, runtime, build and package toolchain | the `prodcaptain` binary for darwin/arm64, linux/amd64 and linux/arm64 (engine, built-in steps, factory core, CLI and `watch`, schema validation, doctor, leak check, `install-cli`, `update`, acceptance, `internal sandbox-init`); all Go tests and repository tooling, `tools/linuxsuite` included | `docs/brief.md#constraints` (Implementation: Go only); `docs/adr/ADR-001-absorbed-engine.md`; ADR-031-linux-platform-support.md (the Linux targets) |
| Local filesystem: JSON, JSONL and YAML files under `~/.prodcaptain`, run folders, `<git-dir>/factory-claim` | data store | as today, on both platforms; plus `dist/<tag>/linux-acceptance-*.json` on the Mac | `docs/adr/ADR-002-run-process-model.md`; `docs/adr/ADR-003-run-folder-and-snapshot.md`; `docs/adr/ADR-015-install-cli.md`; ADR-034-linux-release-acceptance.md |
| git CLI | external service (local tool) | all git reads and writes, on both platforms | `docs/architecture.md#built-in-steps-internalsteps` |
| GitHub (Free plan), through the `gh` CLI 2.x | external service | as today, plus GitHub-hosted `ubuntu-24.04` and `ubuntu-24.04-arm` runners for the `linux` CI matrix (pull requests only) | `docs/brief.md#journeys` (J3–J7); `docs/adr/ADR-010-local-release-and-ssh-signing.md`; `docs/adr/ADR-015-install-cli.md`; `docs/adr/ADR-026-hosted-ci-and-protected-refs.md`; ADR-033-linux-container-suite.md (the Linux runners) |
| Claude Code CLI (one pinned tested version, at least 2.1.326, run from ProdCaptain's verified copy), for darwin-arm64, linux-x64 and linux-arm64 | external service | the implementer, designer, challenger, verifier and drafter roles by default; interactive steps | `docs/brief.md#constraints` (Agent CLIs); `docs/adr/ADR-015-install-cli.md`; ADR-031-linux-platform-support.md (the Linux builds) |
| Codex CLI (one pinned tested version, run from ProdCaptain's verified copy), for aarch64-apple-darwin and the Linux musl packages for x86_64 and aarch64 | external service | the reviewer role by default; any role reassigned to it; the quota probe | `docs/brief.md#constraints` (Agent CLIs); `docs/adr/ADR-008-accounts-and-quota.md`; ADR-031-linux-platform-support.md (the Linux builds) |
| Claude Code release bucket (`https://downloads.claude.ai/claude-code-releases/`, Anthropic) | external service | `install-cli claude`: the pinned binary for the running platform and its `manifest.json`; `latest` for the SEC-2 check | `docs/adr/ADR-015-install-cli.md`; ADR-031-linux-platform-support.md |
| macOS Seatbelt (`/usr/bin/sandbox-exec`) | runtime (platform service) | the check sandbox **on macOS**: agent checks and tasks through the check service, certification checks, the builds of mobile checks | `docs/adr/ADR-014-sandboxed-certification-checks.md`; `docs/adr/ADR-024-project-runtime-for-checks.md` |
| Linux kernel isolation: user, mount, PID, IPC and network namespaces, `mount_setattr`, `pivot_root`, and Landlock scoping (ABI 6 or later, where present), on the Ubuntu 24.04 and Fedora 44 kernels | runtime (platform service) | the check sandbox **on Linux**: agent checks and tasks through the check service, and certification checks | ADR-032-linux-check-sandbox.md |
| macOS power tools (`/usr/bin/caffeinate`, `/usr/bin/pmset`) | runtime (platform service) | keeping the Mac awake in a milestone run, and the battery reading | `docs/adr/ADR-021-unattended-milestone-runs.md` |
| systemd `systemd-inhibit` (`/usr/bin/systemd-inhibit`, through logind) and the kernel's `/sys/class/power_supply` | runtime (platform service) | keeping a Linux machine awake in a milestone run, and the battery reading | ADR-035-keeping-a-linux-machine-awake.md |
| Lima (`limactl`), installed with Homebrew, at least the minimum version `pins.go` names; optional | runtime (optional, per project) | a project's runtime VM on macOS (as today), which for ProdCaptain's own profile also hosts the Linux container suite; and, on the operator's Mac, the arm64 Ubuntu 24.04 and Fedora 44 desktop VMs for Linux release acceptance | `docs/adr/ADR-024-project-runtime-for-checks.md`; ADR-033-linux-container-suite.md; ADR-034-linux-release-acceptance.md |
| Docker Engine; optional | runtime (optional, per project) | the containers of a project's runtime VM (as today); the Ubuntu 24.04 and Fedora 44 containers of ProdCaptain's own Linux suite, in ProdCaptain's runtime VM and on GitHub's Linux runners | `docs/adr/ADR-024-project-runtime-for-checks.md`; ADR-033-linux-container-suite.md |
| Ubuntu 24.04 and Fedora 44 container images (Docker Hub `ubuntu:24.04` and `registry.fedoraproject.org/fedora:44`, pinned by digest in `tools/linuxsuite`) | runtime (test environment) | the Linux suite's test environments, as a non-root user | ADR-033-linux-container-suite.md |
| Xvfb (from each image's distribution packages) | runtime (test tool) | the virtual display for VS Code's Electron in the Linux extension tests | ADR-033-linux-container-suite.md |
| Ubuntu 24.04 and Fedora 44 machines for release acceptance: arm64 desktop VMs in Lima on the Mac, and amd64 machines or VMs the operator provides | runtime (acceptance environment) | Linux release acceptance against the exact archives | ADR-034-linux-release-acceptance.md |
| TypeScript 5 | language | `vscode/` | `docs/adr/ADR-007-extension-stack.md` |
| Node.js 24 with npm | runtime and package toolchain | `vscode/` build, tests and packaging, on the Mac and in the Linux suite's containers (development and checks only) | `docs/adr/ADR-007-extension-stack.md` |
| VS Code Extension API (`engines.vscode ^1.100.0`) | framework | the extension, on macOS and Linux | `docs/brief.md#goals` (Goal 6); `docs/adr/ADR-007-extension-stack.md`; `docs/adr/ADR-017-extension-design-system.md` |
| React 19 with `@xyflow/react` 12 | framework | the webview screens | `docs/adr/ADR-007-extension-stack.md`; `docs/adr/ADR-017-extension-design-system.md` |
| esbuild and `@vscode/vsce` | build and package toolchain | bundling and packaging the VSIX | `docs/adr/ADR-007-extension-stack.md` |
| OpenSSH `ssh-keygen` (ships with macOS; `/usr/bin/ssh-keygen` from `openssh-client` on Ubuntu and `openssh` on Fedora) | build and package toolchain | signing tags and `checksums.txt` (Mac); verifying them at install and in `prodcaptain update`, on both platforms | `docs/adr/ADR-010-local-release-and-ssh-signing.md`; ADR-031-linux-platform-support.md (the Linux system's copy) |

Each change, at a glance:

- **New members, each with its ADR:**
  - Linux kernel isolation (ADR-032);
  - `systemd-inhibit` (ADR-035);
  - the container images and Xvfb (ADR-033);
  - the acceptance machines (ADR-034).
- **Wider ownership, each with its ADR:**
  - Lima and Docker Engine (ADR-033, ADR-034);
  - GitHub's Linux runners (ADR-033).
- **Existing members extended to Linux builds (ADR-031):** Claude Code, Codex, the release bucket and `ssh-keygen`.
- **Not members:** the distributions' package managers and `useradd` run only inside the test images, so they are part of that member. `sha256sum` appears only in the user guide's first-install steps, as `shasum` does today.

## Production Requirements

Increment: **the Linux release**, the release that ships this feature. The bridge release before it carries only the `update` parser (P2 row), as the operator decided on 2026-12-31. Security rows name no `SEC-<n>`: the security baseline doesn't run on this path. Its open question on the Ubuntu sysctl is in [Risks](#risks-and-operational-notes).

| Requirement | Increment | Threshold | How the design meets it | Verification |
| --- | --- | --- | --- | --- |
| Deployment and configuration (P1): runs locally on macOS arm64, Ubuntu 24.04 and Fedora 44 on amd64 and arm64 | Linux release | The guard accepts exactly darwin/arm64, linux/amd64 and linux/arm64, and refuses every other platform, naming it | [Platform guard](#platform-guard-and-doctors-platform-check); `doctor` warns on an unqualified distribution | T2: Go unit test of the guard over the GOOS/GOARCH table; a `doctor` test with fixture `/etc/os-release` files (Ubuntu 24.04, Fedora 44, Debian 12) |
| Deployment and configuration (P22): one binary per platform and architecture, `CGO_ENABLED=0`, no new required daemon, database or language runtime, no recurring cost | Linux release | Three static binaries; zero new required processes; zero modules outside the allowlist; zero paid services | [Recommended Architecture](#recommended-architecture); the release tool's three builds; the arm64 CI leg skipped on a private repository | T1 `go-vet-linux`; T10 allowlist test for linux/amd64 and linux/arm64; `builtFrom` checks `CGO_ENABLED=0` per target; `actionlint` and zizmor in CI |
| Deployment and configuration (P2): a signed binary per platform from a signed tag, VSIX embedded; `update` installs only its own platform's archive | Bridge release (parser), Linux release (archives) | Zero updates that install another platform's archive, a tampered archive or one with a bad signature; the current binary left in place on each refusal | [Update](#update-and-extension-install) | T9: release-tool and `internal/update` Go tests with fixture releases for three targets, a wrong-platform archive, a tampered archive and a bad `checksums.txt.sig` |
| Deployment and configuration: the first-install steps and the user guide name Ubuntu 24.04 and Fedora 44 | Linux release | Every platform statement in the brief, the architecture, the README roadmap and the user guide's install and setup steps updated; the two distributions differ only in test setup and install instructions | Contract-doc update and the delivery's guide changes | The guide-review criterion on the delivery issues; `doc-triage` at the release commit |
| Security (P8): agent and certification checks run only in the sandbox, which on Linux enforces the seatbelt's boundaries | Linux release | Zero successful writes outside the worktree or to `.git`; zero successful reads of `~/.ssh`, `~/.config/gh`, `~/.claude/.credentials.json`, any account's sign-in folder or other home files; zero connections to the Secret Service on the D-Bus session bus; zero network connections without `network: true`; no environment variable outside the documented list | [Linux check sandbox](#linux-check-sandbox-internalfactorysandbox-linux-half) | T4 in `linux-suite`, on Ubuntu 24.04 and Fedora 44, amd64 and arm64; the self-test in `doctor` and at the start of every editing run; T16 on the acceptance machines |
| Security (P8): no check ever runs outside the sandbox as a fallback | Linux release | Zero checks run unsandboxed after a failed probe; every editing run refused with a next action | `checks.Runner.specFor` → `ErrSandboxUnavailable`, unchanged; `preflight.run` adds the Linux `sandbox` check | T5 in `linux-suite`: a container started with Docker's default seccomp profile, where namespaces can't be made |
| Security: on a kernel without Landlock ABI 6, `network: true` checks can reach abstract unix sockets | Linux release | A warning naming the kernel and ABI in `doctor` and at run start, never a refusal (*operator, 2026-12-31*) | Landlock scoping applied whenever ABI ≥ 6 | Go tests with an injected ABI: the warning at 4, none at 6; on ABI ≥ 6 kernels, T4 adds an abstract-socket probe that must be refused |
| Security (P5): ProdCaptain never reads, copies or stores tokens, Linux stores included | Linux release | Zero ProdCaptain accesses under a sign-in folder beyond E5's reads; zero Go references to `.credentials.json`, `auth.json` or keyring APIs | Unchanged path guard: `~/.claude` as a whole covers `.credentials.json`. Linux keyring folders join the agents' and the sandbox's deny lists, and `/run/user/<uid>` is hidden in the sandbox | The P5 lint test, unchanged; the path guard tests; T4's credential and D-Bus probes; the Codex probe's session-bus target on Linux |
| Security (P27): `install-cli` installs only the pinned, verified Linux build for the machine's architecture | Linux release | Zero installed or executed files whose sha256 differs from the pin or the vendor's checksum; zero writes outside `~/.prodcaptain/cli/` and `~/.prodcaptain/tmp/` | [CLI installer](#cli-installer-and-pins) | T8: `internal/install` Go tests with the platform injected; T16's amd64 and arm64 headless records run `install-cli` for real |
| Security (P11): dependencies pinned; zero reachable vulnerabilities on every target | Linux release | Zero reachable vulnerabilities for linux/amd64, linux/arm64 and darwin/arm64 | `govulncheck-linux` check; the CI `supply-chain` job runs all three | T11 `govulncheck-linux`; the CI job |
| Security (P12): project-agnostic content, the Linux suite and CI included | Linux release | Zero leak-check matches | `.github` joins `LeakDirs`; `tools/linuxsuite` is under `tools`, already scanned | T15 `leak-check` |
| Reliability (P13, P20): a detached run survives its parent; Stop ends the agent's group; resume kills an orphan only on a matching start time; attach restores the terminal | Linux release | Zero agent processes of the run left alive after `stop`; zero kills of a group whose start time differs | [Process identity and terminal control](#process-identity-and-terminal-control-linux-halves) | T3 in `linux-suite` (pseudo-terminal, fixture agents that sleep, ignore SIGTERM or ask) |
| Reliability (P15): resume never repeats an external write, on Linux | Linux release | Zero repeated commits, pushes, pull requests, comments or issues | Unchanged reconciliation | T6: the representative workflow in `linux-suite` with the recording `gh` stub, stopped and resumed after a repaired check |
| Reliability: a milestone run keeps a Linux machine awake | Linux release | The inhibitor held only while the driver lives; the run goes on with a warning when logind refuses | [Keeping the machine awake](#keeping-the-machine-awake-milestoneawake) | Go tests with an injected `Power`: the command line names the driver's PID; refusal gives the warning. Live in T16: `systemd-inhibit --list` shows the lock only while the run works |
| Reliability: macOS behaviour is unchanged | Linux release | Every existing required check passes on macOS arm64, iOS Simulator support included | The darwin halves keep today's code; build constraints only move it | The existing checks (`go-vet`, `go-test`, `vscode-test`, `govulncheck`, `leak-check`); the release tool's live tests |
| Reliability: on Linux, runtime and mobile checks are reported as unavailable, and no run starts their tools | Linux release | Zero starts of `limactl`, `xcrun`, `emulator` or `adb` on Linux | `lima.Find` and `devices.Find` refuse on Linux; `doctor` reports the reason | T13: Go tests with the platform injected as Linux and the recording stubs |
| Implementation: the engine stays independent of the CLI; OS-specific code is limited to four concerns | Linux release | Zero imports of `internal/app` from `internal/engine/...`; zero OS-constrained files outside the four concerns' table | [Repository layout](#storage-and-file-layout) | T14: Go test in `internal/content` |
| Implementation: the same container suite runs locally and in one GitHub Actions matrix, with no secret, a read-only token, `pull_request` only, pinned actions, no paid service | Linux release | All four matrix legs on each pull request (arm64 only while public); zero secrets; zero actions not pinned by SHA | [Linux container suite](#linux-container-suite-toolslinuxsuite); [CI/CD](#cicd-and-pipeline-details) | T7: the CI run, with actionlint and zizmor; the local runtime checks |
| Success measure (P25): acceptance at release, Linux included | Linux release | Two projects and a sandbox on the Mac, as before; plus four Linux records whose `binary_sha256` equals the binary in its archive, all passing | [Linux release acceptance](#linux-release-acceptance) | T16: `publish` tests refusing a missing, failed or mismatched record; the operator's run on the machines |
| Recovery (P19) and Support (P21, P30) | Linux release | Not applicable: no backup, data-loss, restore or response-time target (`docs/brief.md#success-measures`) | Unchanged; `doctor`'s Linux fix actions give one fix per problem | Go tests: every Linux problem has one fix action |
| Gates (P24) | Linux release | Not applicable: no change; one gate | — | Existing tests |

## Main Components

### Platform guard and doctor's platform check

- **Responsibility.** `platformGuard(goos, goarch)` (`internal/app/app.go:461-468`) accepts `darwin/arm64`, `linux/amd64` and `linux/arm64`. The refusal reads "prodcaptain runs on macOS on Apple silicon (darwin/arm64) and on Linux (amd64, arm64), not on %s/%s".
- **Doctor.** `doctor`'s `platform` check (`internal/doctor/checks.go:89-96`):
  - **Problem:** an unsupported GOOS/GOARCH (unreachable after the guard; kept for Home).
  - **Warning:** Linux whose `/etc/os-release` isn't `ID=ubuntu VERSION_ID=24.04` or `ID=fedora VERSION_ID=44` (*operator, 2026-12-31*). The text: "not qualified: ProdCaptain is tested on Ubuntu 24.04 and Fedora 44".
  - **Root:** running as root (uid 0) on Linux is a problem, since it is a non-goal. Its fix: "run ProdCaptain as your own user".
- **Home's labels** (`internal/app/home.go:624`): "This machine can run ProdCaptain", and "Needs macOS on Apple silicon, or Linux on amd64 or arm64".
- **Inputs.** `env.goos` and `env.goarch` as today; `doctor.Env` gains `OSRelease` (read once, injectable).
- **Failure and recovery.** A refusal names the platform found. Nothing to recover.

### Process identity and terminal control (Linux halves)

- **Files:**
  - `internal/engine/interactive/identity_linux.go`, `terminal_linux.go`;
  - `internal/engine/exec/process_exit_linux.go`;
  - `internal/ptytest/ptytest_linux.go` (tests only);
  - the darwin halves of `ptytest` and `internal/devices/companion.go` move into `_darwin.go` files;
  - `wait_darwin.go` becomes a portable `wait.go`.
- **Identity.** `"<boot_id>:<start ticks>"` on Linux, `"%d.%06d"` on darwin. It stays an opaque string: `ProcessIdentityMatches` compares strings, so every caller (research §2's table) is unchanged. Including the boot ID means an identity recorded before a reboot never matches.
- **Group end.** `groupEnded(pgid)` reads `/proc` once per poll. When `kill(-pgid, 0)` returns ESRCH, the group has ended at once.
- **Control socket.** The 104-byte limit stays on both platforms (Linux allows 108). The message drops "macOS": "exceeds the socket path limit". `/tmp` on Linux needs no resolution, and `privateDir`'s `EvalSymlinks` returns it unchanged.
- **Failure behaviour.** As today. A `/proc` read error while recording identity ends the group (`internal/runs/process.go:155-171`).
- **Recovery.** Unchanged: `stop`, `resume` and `abandon` end orphans by identity.

### Linux check sandbox (`internal/factory/sandbox`, Linux half)

**Layout.**
- `sandbox.go` keeps the shared parts:
  - `ForCheck`, `Spec`, `Environment`, `Run`, `CredentialPaths`, the check home and the private temp;
  - supervision through `engexec.ConfigureAgentCommand`.
- `seatbelt_darwin.go` takes today's `Profile`, `Command`, `Probe` and `realPath`.
- `namespaces_linux.go` adds `Command`, `Probe` and the `sandbox-init` entry, which `internal/app` registers as `prodcaptain internal sandbox-init`.

**Launch** (parent side). `Command` returns `exec.Cmd{Path: <own executable>, Args: [… internal sandbox-init], ExtraFiles: [spec pipe]}` with:
- `SysProcAttr.Cloneflags = CLONE_NEWUSER|CLONE_NEWNS|CLONE_NEWPID|CLONE_NEWIPC`, plus `CLONE_NEWNET` unless the spec has `network: true`;
- `UidMappings` and `GidMappings` of `{0 → uid, size 1}`, with `GidMappingsEnableSetgroups: false`;
- `Setpgid`.

The spec (paths, writable folders, hidden folders, the check script, the environment) goes over the pipe as JSON, never on the command line.

**`sandbox-init`** (PID 1 of the new PID namespace, root only inside its user namespace):

1. `mount("", "/", MS_REC|MS_PRIVATE)`.
2. Bind the host's `/` recursively onto a staging root, and make it read-only with `mount_setattr(AT_RECURSIVE, MOUNT_ATTR_RDONLY)`. Reads stay allowed by default, as in the seatbelt's `(allow default)`.
3. Mount empty `tmpfs` over each of these, so all are hidden:
   - the operator's home folder;
   - `/run` (the D-Bus session bus `/run/user/<uid>/bus`, the keyring and gpg-agent sockets, the system bus, `nscd`);
   - `/tmp` and `/var/tmp`, which become the private temp;
   - `/dev/shm`;
   - each credential path outside the home folder (`CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `<prodcaptain home>/accounts` when set elsewhere);
   - the run-state folder.
4. Bind back:
   - **read-only:** each `PATH` folder under the home folder and the parent of each folder named `bin` (`toolDirs`, research §6); and, with `network: true`, `/run/systemd/resolve`, so `/etc/resolv.conf`'s stub works;
   - **read-write:** the worktree, the check home `~/.prodcaptain/checkhome/<project>/`, the private temp and the spec's `Writable` folders.

   A credential path is never bound back, even when it lies under a `PATH` parent: the deny list (`sandbox.go:118-122`, plus the Linux additions below) is applied after the binds.
5. **Git paths** (`git rev-parse --git-dir --git-common-dir`, as today): bind read-only over themselves, so writes are denied. With `HideGit` (agent checks), mount an empty `tmpfs` over them instead, so reads are denied too.
6. Mount a new `proc` for the PID namespace, so `/proc/<host pid>/root` doesn't exist. Make a minimal `/dev` (bind `null`, `zero`, `full`, `random`, `urandom` and `tty`, plus a new `devpts`). Then `pivot_root` into the staging root and `chdir` to the worktree.
7. Set `PR_SET_NO_NEW_PRIVS`. When `landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION)` reports ABI 6 or later, add a ruleset that scopes abstract unix sockets and signals. Then start `/bin/sh -c <script> sh <args…>` in a nested user namespace that maps the operator's uid and gid back (`{uid → 0}`). The check runs as the operator's own uid, with no capabilities, and can't undo the mounts: the kernel locks them for a less-privileged namespace.
8. Forward SIGTERM to the child, reap every process, and exit with the child's status. When PID 1 exits, the kernel kills everything left in the namespace. This makes the "zero processes left" property structural.

**Network.**
- Without `network: true`: a new network namespace with only a loopback that stays down. No IP connection, not even to localhost (the seatbelt denies localhost too), and no abstract unix socket of the host.
- With `network: true`: the host's network. Path-named sockets stay hidden by step 3. Abstract sockets are scoped by Landlock when ABI ≥ 6; otherwise `doctor` and run start warn (*operator, 2026-12-31*).

**Environment.** `Environment` is unchanged on Linux, except that `xcrun_db` is set only on darwin. `DBUS_SESSION_BUS_ADDRESS`, `XDG_RUNTIME_DIR`, `DISPLAY`, `WAYLAND_DISPLAY` and `SSH_AUTH_SOCK` are already outside the allowlist (`sandbox.go:425-428`). The documented list in `docs/architecture.md#processes-and-environment` gains no variable.

**Credential paths.** `sandbox.go:118-122` gains three Linux stores, all under the home folder, so step 3 hides them anyway; listing them keeps the deny list one source:
- `.local/share/keyrings` (GNOME Keyring);
- `.local/share/kwalletd` (KWallet);
- `.password-store`.

**Self-test** (`selftest_linux.go`). The fixture and the six boundaries are the same as on macOS, with two changes:
- the planted credential is `home/.claude/.credentials.json`, built from split string parts as the tests do today, to satisfy the P5 lint test;
- the network probe is `prodcaptain internal sandbox-probe net 1.1.1.1:443`, which replaces the BSD `nc -G`.

It adds three Linux boundaries:
- a connection to the real `$XDG_RUNTIME_DIR/bus`, when it exists, and to a planted fixture bus socket, must fail;
- a read through `/proc/1/root/<home>` and `/proc/<parent pid>/root/<home>` must fail;
- with ABI ≥ 6, a connection to a planted abstract socket must fail.

`judge` reads the probe helper's structured result (denied, allowed, error), not macOS's "Operation not permitted" text.

**`doctor`'s `sandbox` check on Linux.** It no longer skips off darwin (`checks.go:411-412`). When the self-test can't start, the check finds the cause and gives one fix action:

| Cause found | Problem | One fix action |
| --- | --- | --- |
| `/proc/sys/kernel/apparmor_restrict_unprivileged_userns` = 1 (Ubuntu) | "Ubuntu's AppArmor setting keeps ProdCaptain from isolating checks" | `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`, then keep it with `echo kernel.apparmor_restrict_unprivileged_userns=0 \| sudo tee /etc/sysctl.d/60-prodcaptain-userns.conf` (*operator, 2026-12-31*); the guide states that this lifts the restriction for every program |
| `user.max_user_namespaces` = 0 | "user namespaces are turned off" | `sudo sysctl -w user.max_user_namespaces=15000`, kept in `/etc/sysctl.d/` |
| `unshare` refused with EPERM by seccomp (a container) | "this environment forbids namespaces" | "run ProdCaptain outside the container, or start it with namespaces allowed" |
| A boundary not held | as today (`sandboxBrokenFix`) | as today |

Landlock ABI below 6 is a warning, not a problem.

**Nesting.** User namespaces nest, so on Linux ProdCaptain's own sandbox tests run inside the check sandbox. `sandboxtest.Require` keeps its probe-and-skip for the seatbelt only.

**Failure and recovery.** As today: a failed probe gives `ErrSandboxUnavailable`, the run parks with the fix, and `resume` probes again. There is never an unsandboxed fallback.

### Check service and Codex on Linux

- **The socket.** `/tmp/prodcaptain-<uid>/<24hex>.check.sock`, unchanged. On Linux, the resolved path Codex's profile names is `/tmp/…`.
- **The probe.** `probeCodex` runs as today before a Codex edit step is given the service: the allowed socket must be reached, and another socket, a TCP port on 127.0.0.1 and a denied file must be refused. On Linux it adds one target: the real D-Bus session bus path, when one exists, must be refused. A failed probe refuses the step and names Claude as the fallback, as today.
- **Codex's own sandbox** (**unverified**, see Codex below). Codex's Linux sandbox uses its own isolation, which on Ubuntu 24.04 also needs unprivileged user namespaces. The operator's sysctl fix covers it.
- **Codex read-only roles.** Their permission profile fails closed if Codex's sandbox can't start: the step fails with Codex's error. `doctor` gains `tool.codex.sandbox` on Linux, which runs `codex sandbox -- /bin/true` and reports a failure with the same sysctl fix.

### Agents, roles and accounts on Linux

- **Path guard** (`internal/accounts/guard.go`). Unchanged. Claude Code's Linux sign-in, `.credentials.json` inside its config folder, is under `~/.claude` or the account's `CLAUDE_CONFIG_DIR`, which the guard covers as a whole. The P5 lint test stays as it is: no Go code needs to name the file.
- **Agents' deny list** (`internal/agentcli/readonly.go:62-107`) gains:
  - `.local/share/keyrings`, `.local/share/kwalletd` and `.password-store`;
  - `$XDG_RUNTIME_DIR` (`/run/user/<uid>`), so a Codex read-only role or edit step can't read the keyring's or the bus's files.

  `gh` on Linux keeps its token in the Secret Service or `~/.config/gh/hosts.yml`, which are already covered.
- **Accounts.**
  - Account 1 keeps `CLAUDE_CONFIG_DIR` and `CODEX_HOME` unset, on both platforms.
  - A provider stays at one account on Linux until ADR-008's spike has run on the Linux build. ADR-031 records it, and the user guide already says runs use account 1 only (research §Historical Context).

### CLI installer and pins

- **Pins** (`internal/agentcli/pins.go`). The `Pin` struct becomes `Pin{Provider, Version, MultiAccount, Models, Artifacts map[Platform]Artifact}`, where `Artifact{Name, SHA256, SizeCap, Required []string}` and `Platform` is `darwin-arm64`, `linux-amd64` or `linux-arm64`. The version is the same on all three platforms, so the SEC-2 check is unchanged.
  - **Claude Code:** manifest keys `linux-x64` and `linux-arm64`, the glibc builds (**unverified**). Ubuntu 24.04 and Fedora 44 are both glibc. The `-musl` builds aren't pinned.
  - **Codex:** `codex-package-x86_64-unknown-linux-musl.tar.gz` and `codex-package-aarch64-unknown-linux-musl.tar.gz` (**unverified**), with their own `Required` files. Today's `bin/codex`, `codex-path/rg` and `codex-package.json` are confirmed when the pin is recorded.
- **Installer** (`internal/install`). It gains `Platform`, defaulting to the running one and injectable in tests. The manifest key, the artifact path and the required files come from `Pins[p].Artifacts[platform]`. The host, HTTPS, size cap, extraction and version-probe rules are unchanged.
- **Recording a pin.** It stays on the Mac, as a release step. The Linux artifacts' sha256 comes from the vendor's manifest or `SHA256SUMS`, and the downloaded bytes must match it. ADR-015's `codesign -dv` check applies to darwin only. The Linux version probe runs for real in the Linux suite and in T16.

### Update and extension install

- **`update`** (`internal/update`):
  - `TarballName(tag, goos, goarch)`.
  - `checksums.txt` is parsed as lines of `<sha256>  <name>`. Exactly one line must name this platform's archive; any malformed line refuses.
  - After extraction, `debug/buildinfo` must show the same GOOS and GOARCH as the running binary, or the update refuses, so another platform's archive is never installed.
  - It uses the fixed path `/usr/bin/ssh-keygen` on both platforms. When it is missing, the refusal's next action names `openssh-client` (Ubuntu) or `openssh` (Fedora).
  - The `chflags nouchg` hint is darwin only.
- **Bridge release** (*operator, 2026-12-31*). The new parser ships first in a darwin-only release whose own `checksums.txt` is still one line. The first release with Linux archives comes after it. Its release notes tell anyone on an older binary to update to the bridge release first.
- **`extension install`.** Unchanged: `code` on `PATH`, which is `/usr/bin/code` from Microsoft's `.deb` or `.rpm`, or `/snap/bin/code`.

### Release tool (`tools/release`, Mac only)

- **`build`:**
  - It builds the VSIX once, then three binaries with `CGO_ENABLED=0` and `GOOS`/`GOARCH` per target.
  - `builtFrom` checks each one against its own target.
  - It writes three tarballs, and a `checksums.txt` sorted by name, which one signature covers.
  - Its check run includes `linux-suite` and `vscode-test-linux` through the profile's runtime, as runs do (`internal/lima`), so the arm64 Linux suite certifies the tagged commit.
- **`publish`** (full release). Besides today's checks, it requires four Linux acceptance records in `dist/<tag>/`. Each record's `binary_sha256` must equal the sha256 of the `prodcaptain` inside its archive, its `tag` must equal the tag, and its `result` must be `pass`. Pre-releases need none, as they need no acceptance report.
- **`verify-release.sh`** (a D11 exception, edited in place). It expects three tarballs, checks each line of `checksums.txt` against `go version -m`, and, for a full release, checks the four records with `jq`.

### Linux release acceptance

- **Command.** `prodcaptain acceptance linux [--full] --out <file>`, in the release binary, run by the operator on each acceptance machine. It records:
  - the binary's own sha256 (from `/proc/self/exe`), the tag, the archive name, `/etc/os-release`, `uname -r`, the Landlock ABI and the userns sysctls;
  - the results of the extended self-test, T4's boundary list over planted fixtures, `doctor --json`, and `install-cli` for both pinned CLIs with their version probes.
- **`--full`.** Also starts a real `develop-issue` run on a disposable GitHub repository with the operator's real Claude Code, Codex and GitHub sign-ins, then asks the operator to confirm each VS Code item:
  - the extension installed with `prodcaptain extension install`;
  - the binary found;
  - live updates;
  - an interactive step's questions answered in the box;
  - a sign-in terminal opened from the Go spec;
  - `systemd-inhibit --list` holding the lock during a milestone run.

  Each answer is recorded.
- **Machines** (*operator, 2026-12-31*):
  - **linux-arm64:** Ubuntu 24.04 and Fedora 44 desktop VMs in Lima on the Mac (`vmType: vz`, a display), each with `--full`.
  - **linux-amd64:** an Ubuntu 24.04 and a Fedora 44 amd64 machine or VM the operator provides, without `--full` (headless).
- **Transport.** Each record is copied into `dist/<tag>/` (`limactl copy`, or any copy) and attached to the release. The records are unsigned, as `acceptance-report.json` is. Their trust is the operator's Mac, which checks the binding.

### Linux container suite (`tools/linuxsuite`)

- **Driver.** A Go program, run as `go run ./tools/linuxsuite [--distro ubuntu-24.04|fedora-44] [--part go|install|doctor|workflow|vscode|refusal]`. It talks to `docker` through argv only.
- **Images.** It pulls `ubuntu:24.04` and `registry.fedoraproject.org/fedora:44` by the digests pinned in its source. It then installs packages through `docker exec` argv:
  - git, ca-certificates, `openssh-client` or `openssh`, and `dbus-daemon`;
  - Xvfb and VS Code's Electron libraries.

  The official Go `go1.27.5` and Node.js 24 tarballs are downloaded by the driver on the host, checked against sha256 values pinned in its source, and copied in. It then creates a non-root user and copies the worktree's files in, without `.git`; the tests that need git make their own repositories.
- **Container options.** `--security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined`, so the sandbox can make namespaces and mount `proc` (**unverified**; the suite proves it). The refusal container (T5) uses Docker's defaults, which forbid `unshare`.
- **Parts, each as the non-root user:**
  1. `go test ./...` for the native architecture: the Linux halves, the sandbox tests with real namespaces, T3's process and attach tests through `ptytest_linux`, and T4's boundary tests. A stub Secret Service runs on a private session bus the driver starts, and a listener outside the sandbox is the network target.
  2. **Installation:** the user guide's Linux first-install steps against a fixture release the driver signs with a throwaway key.
  3. `doctor --json`: no sandbox problem, and the expected missing-CLI problems.
  4. **The representative workflow** (T6): a Go test under the build tag `linuxsuite`, with fixture agents, the recording `gh` stub, a bare origin and a check that fails once.
  5. **The refusal container** (T5).
  6. **`vscode`:** the driver starts `Xvfb :99` itself and sets `DISPLAY`, then runs `npm --prefix vscode ci` and `npm --prefix vscode test`. `vscode/.vscode-test.mjs` becomes platform-aware: Linux VS Code, `--no-sandbox` for Electron in the container, and the sandbox probe through `prodcaptain internal sandbox-probe` in place of `/usr/bin/sandbox-exec`.
- **Locally, on the Mac** (*operator, 2026-12-31*). ProdCaptain's profile configures the existing runtime (`runtime: lima`, with network). `linux-suite` and `vscode-test-linux` become `runtime` checks, run in the VM `prodcaptain-prodcaptain` on its Docker Engine. That covers arm64; the amd64 legs run in CI and on any amd64 Linux machine with Docker. A runtime setup task sets `kernel.apparmor_restrict_unprivileged_userns=0` in that throwaway guest. Its guest is the arm64 Ubuntu image `pins.go` names, which this design assumes restricts user namespaces as 24.04 does.
- **On a Linux workstation,** where the runtime isn't available: `go run ./tools/linuxsuite` directly. It isn't a profile check there.

### Keeping the machine awake (`milestone.awake`)

- **Linux.** `LinuxPower.KeepAwake` starts `/usr/bin/systemd-inhibit` as in the table above. The inner command is `prodcaptain internal wait-pid <driver pid>`, a new internal command that polls the identity and exits when the driver ends, so no `tail --pid` is needed. The inhibitor's process is reaped and ended with the driver.
- **Battery.** `OnBattery` is true when a `Battery` supply exists and no `Mains` supply is `online`.
- **Failure.** When logind refuses or `systemd-inhibit` is missing, the existing warning applies. The text becomes "keep this machine on power and awake". `awakeStep` stays OK.

### Doctor and runtime features on Linux

| Check | On Linux |
| --- | --- |
| `tool.git` | Fix: `sudo apt install git` (Ubuntu) or `sudo dnf install git` (Fedora), chosen from `ID`; otherwise "install git with your distribution's package manager" |
| `tool.gh` | Fix: the link to `gh`'s official Linux install instructions |
| `tool.node` | Warning text names Node.js 24 from nodejs.org, not the macOS installer |
| `sandbox` | The Linux self-test and the cause table above; the ABI warning |
| `tool.codex.sandbox` (new, Linux only) | `codex sandbox -- /bin/true` with the pinned copy |
| `runtime`, `devices` | For a profile that configures them: a problem, "not available on Linux in this release", with the reason, and "run this project's runtime and mobile checks on macOS" as the fix. `lima.Find` and `devices.Find` return `ErrUnavailableOnLinux` before any exec, and `profile runtime` and `profile devices` refuse on Linux with the same reason. A required runtime or mobile check on Linux blocks certification with that reason: it is never a pass, and nothing is started. |
| `ci.local` | The text says "this machine", not "the Mac" |

### VS Code extension on Linux

Its code is unchanged: binary discovery (`vscode/src/binary.ts:37-59`), `watch`, the box, and terminals from Go specs whose `shellPath` is the binary itself (`internal/app/commands.go:190-200`). Only `vscode/webview/Settings.tsx:265` ("on your Mac" becomes "on this machine") and `.vscode-test.mjs` change.

## End-to-End Pipeline

The user's path on Linux:

1. Download the Linux archive for the machine's architecture with `gh release download`. Verify it with `ssh-keygen -Y verify` and `sha256sum -c --ignore-missing checksums.txt`, then copy it to `~/.local/bin`.
2. `prodcaptain doctor`. On Ubuntu, the one sandbox fix is the sysctl. Install git and `gh` as `doctor` says.
3. `prodcaptain install-cli` installs the pinned Linux Claude Code and Codex. Then `prodcaptain account login claude 1` and `prodcaptain account login codex 1`.
4. `prodcaptain extension install`. VS Code then works as on the Mac.
5. Runs: the detached driver, agent steps, the check service, and certification checks in the namespace sandbox. A milestone run holds a `systemd-inhibit` lock.
6. Stop, resume and attach work as on the Mac.

The release path, on the operator's Mac:

1. Bridge release first (once).
2. Signed tag; `go run ./tools/release build <tag>` runs the checks, `linux-suite` and `vscode-test-linux` in the runtime, and the live tests. It then builds three archives and signs `checksums.txt`.
3. Acceptance on the Mac (unchanged), plus the four Linux records.
4. `go run ./tools/release publish <tag>` checks every binding, then publishes. `verify-release.yml` then checks the release from outside the Mac.

## Restart / Recovery Model

- **A check run that fails in the sandbox** is retried by `resume`, which probes again. A failed probe parks the run with its one fix. It never falls back to running unsandboxed.
- **A crash during `sandbox-init`.** PID 1's exit kills the namespace's processes. Its mounts disappear with the mount namespace. Nothing is written outside the worktree, the check home or the private temp, which is deleted as today.
- **A crashed driver on Linux.** Orphans are found by `"<boot_id>:<ticks>"`. After a reboot, nothing matches, so nothing is killed.
- **A failed `update`** leaves the current binary in place (`.new`, `.prev` and rename, as today). An older binary that refuses a multi-line `checksums.txt` updates to the bridge release first.
- **`install-cli`.** As today: any failure leaves nothing. Run it again.
- **The Linux suite.** Each part is rerunnable. The driver removes its containers on exit and on start (named `prodcaptain-linuxsuite-<distro>-<part>`), so a killed run leaves nothing for the next one.
- **Release acceptance.** A missing or failed record refuses `publish`. Run `acceptance linux` again on that machine against the same archive. A rebuilt archive needs new records, since the sha256 binds them.
- **Idempotency** of every external write is unchanged (P15).

## Storage and File Layout

- `internal/engine/interactive/{identity,terminal}_{darwin,linux}.go`, `wait.go` (portable): the process identity and terminal concerns.
- `internal/engine/exec/process_exit_{darwin,linux}.go`: the process identity concern.
- `internal/factory/sandbox/{sandbox.go, seatbelt_darwin.go, namespaces_linux.go, selftest_darwin.go, selftest_linux.go}`: the check isolation concern.
- `internal/factory/milestone/awake_{darwin,linux}.go`: the power management concern.
- `internal/devices/companion_darwin.go`, `internal/ptytest/ptytest_{darwin,linux}.go`: process identity and terminal control.
- `internal/content/platform_test.go` (T14): the engine's import graph for darwin and linux, and a table of every OS-constrained file and its concern. A file outside the table fails.
- `internal/content/checks_test.go` (T10): the allowlist read with `GOOS=linux` for `amd64` and `arm64`, beside the host.
- `tools/linuxsuite/`: the driver, the pinned digests and tarball sha256s, the fixtures, and the `linuxsuite`-tagged workflow test.
- `tools/release/`: `//go:build darwin` on every file.
- `~/.prodcaptain/checkhome/<project>/`: the check home, on both platforms.
- `/tmp/prodcaptain-<uid>/`: control and check sockets, on both platforms.
- `dist/<tag>/`: three tarballs, `checksums.txt`, `.sig`, `acceptance-report.json` and `linux-acceptance-{ubuntu-24.04,fedora-44}-{arm64,amd64}.json`.
- `internal/doctor/leak.go:36`: `LeakDirs` gains `.github`.

## Containers / Runtime / Shared Volumes

- **ProdCaptain itself runs no container**, on either platform.
- **ProdCaptain's runtime VM** (Mac, `prodcaptain-prodcaptain`, Lima `vz` arm64, from ADR-024): Docker Engine inside, the worktree's files without `.git`, network on to pull images and toolchains. A setup task sets the userns sysctl in the guest. It is stopped whenever the driver exits.
- **Suite containers** (`prodcaptain-linuxsuite-<distro>-<part>`):
  - **Purpose:** the test environments.
  - **Mounts:** none from the operator. The worktree's files are copied in, and so are the toolchains.
  - **Environment:** a temporary `PRODCAPTAIN_HOME`, and `PRODCAPTAIN_GH`, `PRODCAPTAIN_CLAUDE` and `PRODCAPTAIN_CODEX` pointing at the stubs and fixture agents.
  - **Options:** as above. The refusal container uses Docker's defaults.
- **GitHub runners:** the same containers, on the runner's own Docker Engine.

## Diagrams

### System Context

```mermaid
flowchart TD
  OP[Operator on Ubuntu 24.04 / Fedora 44<br/>amd64 or arm64, non-root] --> VS[VS Code + extension]
  OP --> CLI[prodcaptain CLI]
  VS -->|spawn argv, --json, watch| CLI
  CLI -->|Setsid| DRV[Run driver]
  DRV -->|process group, /proc identity| AG[Claude Code / Codex<br/>pinned Linux builds]
  AG -->|check socket /tmp/prodcaptain-uid| SVC[Check service in driver]
  SVC --> SBX[internal sandbox-init<br/>user+mount+PID+IPC+net namespaces]
  DRV -->|certification checks.run| SBX
  SBX --> CHK[/bin/sh -c check<br/>own uid, no caps/]
  DRV -->|milestone run| INH[systemd-inhibit + internal wait-pid]
  DRV --> GH[gh / GitHub]
  DRV --> GIT[git]
  CLI -->|install-cli| BKT[downloads.claude.ai<br/>openai/codex releases]
  CLI -->|update| REL[GitHub release<br/>3 archives, signed checksums.txt]
```

### Linux check sandbox (Pipeline Detail)

```mermaid
flowchart LR
  P[checks.Runner.specFor<br/>ForCheck + Probe] -->|spec over pipe| I0[clone NEWUSER NEWNS NEWPID NEWIPC<br/>+ NEWNET unless network:true]
  I0 --> I1[/ read-only, recursive/]
  I1 --> I2[tmpfs over home, /run, /tmp,<br/>/var/tmp, /dev/shm, credential paths]
  I2 --> I3[bind back: worktree rw, check home rw,<br/>private temp rw, PATH tool dirs ro]
  I3 --> I4[.git ro, or hidden for agent checks]
  I4 --> I5[new /proc, minimal /dev, pivot_root]
  I5 --> I6[no_new_privs; Landlock scope if ABI ≥ 6]
  I6 --> I7[nested userns uid→uid, exec /bin/sh -c]
  I7 --> I8[PID 1 reaps; exit kills the namespace]
```

### Build, test and release

```mermaid
flowchart TD
  PR[Pull request] --> CI1[macos-26: go vet, go test, vscode-test]
  PR --> CI2[ubuntu-24.04: supply-chain<br/>vet + govulncheck × 3 targets, actionlint, zizmor]
  PR --> CI3[linux matrix: ubuntu-24.04 / ubuntu-24.04-arm<br/>× ubuntu-24.04 / fedora-44 containers<br/>go run ./tools/linuxsuite]
  CI1 & CI2 & CI3 --> RES[CI result]
  MAC[Operator's Mac] --> CHK[seatbelt checks: go-vet, go-test, go-vet-linux,<br/>govulncheck, govulncheck-linux, leak-check, vscode-test]
  MAC --> RT[Runtime VM prodcaptain-prodcaptain<br/>linux-suite, vscode-test-linux arm64]
  TAG[Signed tag] --> B[tools/release build<br/>3 archives, signed checksums.txt]
  B --> ACC[acceptance on Mac + 4 Linux records<br/>Lima arm64 VMs --full, amd64 machines headless]
  ACC --> PUB[tools/release publish<br/>binds every sha256]
  PUB --> VR[verify-release.yml]
```

## CI/CD and Pipeline Details

- **`.github/workflows/ci.yml`:**
  - **`supply-chain`** (`ubuntu-24.04`): `go vet ./...` and the cross-builds with `GOOS=linux` for `amd64` and `arm64`, and govulncheck for all three targets (it analyses darwin only today). It already runs on Linux.
  - **New `linux` job:**
    - `strategy.matrix`: `runner: [ubuntu-24.04, ubuntu-24.04-arm]` × `distro: [ubuntu-24.04, fedora-44]`.
    - `if: github.event_name == 'pull_request'`.
    - `ubuntu-24.04-arm` legs only when `!github.event.repository.private`, so a private repository costs nothing.
    - Steps:
      1. `actions/checkout` and `actions/setup-go`, pinned by SHA as today;
      2. `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`, the host's setting, one command;
      3. `go run ./tools/linuxsuite --distro ${{ matrix.distro }}`.
    - `permissions: contents: read`, and no secret.
  - **`result`** requires `linux` as well.
  - **Local CI.** The run certifies only the arm64 legs on the Mac, so the amd64 legs still run hosted in Local CI. ADR-029's rule ("skip what the run certified") decides this; the rule itself is unchanged.
  - **Release-candidate pull requests** (`RC/…`) from the repository's own branches skip the `linux` arm64 legs that the run certified, as they skip the macOS jobs; amd64 runs. The promotion pull request runs everything.
- **The profile (operator actions, `prodcaptain profile add-check`):**
  - `go-vet-linux`: `GOOS=linux GOARCH=amd64 go vet ./... && GOOS=linux GOARCH=arm64 go vet ./...`, plus `CGO_ENABLED=0 go build` for each target. Required, no network.
  - `govulncheck-linux`: required, network.
  - `linux-suite` and `vscode-test-linux`: `--runtime`, required, network.
  - The runtime: `prodcaptain profile runtime lima --network`, plus a setup task for the guest sysctl.
- **Dependabot.** The images' digests and the toolchain tarballs are pinned in Go source, which Dependabot can't update. `tools/linuxsuite` therefore prints a notice when a pinned image digest is older than 30 days, from the registry's manifest date. A new digest is recorded by hand.

## Platform and Provider Constraints

No source in this section was fetched in this step: the run refused web search. Each fact is from the architect's knowledge, marked **unverified**, with its verification and the issue that runs it before code depends on it. Links are the official documents to check.

### Linux kernel: namespaces, Landlock, `mount_setattr`

- **Unprivileged user namespaces.** Available on Ubuntu 24.04 and Fedora 44 kernels. `mount_setattr` with `AT_RECURSIVE` needs Linux 5.12 or later.
- **Landlock ABI.**
  - ABI 4 (6.7) restricts TCP bind and connect only.
  - ABI 6 (6.12) adds `LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET` and `LANDLOCK_SCOPE_SIGNAL`.
  - Path-named unix socket connects aren't restricted by the ABIs Ubuntu 24.04's 6.8 kernel has.
  - Landlock grants rights per folder tree and can't deny a subfolder of a granted tree.
- **Locked mounts.** Mounts made by a more privileged namespace are locked against a less privileged one, so the check can't unmount them.
- **Implications.** Namespaces carry the boundary. Landlock only scopes abstract sockets and signals where ABI ≥ 6, with a warning otherwise.
- **Verification.** The sandbox issue's first task runs the self-test on Ubuntu 24.04's 6.8 kernel, an HWE kernel and Fedora 44, in the suite and on the T16 machines.
- **Sources:**
  - <https://docs.kernel.org/userspace-api/landlock.html>
  - <https://man7.org/linux/man-pages/man7/user_namespaces.7.html>
  - <https://man7.org/linux/man-pages/man2/mount_setattr.2.html>

### Ubuntu 24.04 AppArmor

- **The restriction.** `kernel.apparmor_restrict_unprivileged_userns=1` by default: a program without a profile allowing `userns` gets no capabilities in a new user namespace. Fedora has no such restriction. The fix the operator chose turns it off system-wide.
- **Verification.** T16 on a stock Ubuntu 24.04 desktop: the self-test fails, `doctor` names the sysctl, and after the fix it passes.
- **Source:** <https://ubuntu.com/blog/ubuntu-23-10-restricted-unprivileged-user-namespaces>

### Docker Engine in containers

- **Defaults.** Docker's default seccomp profile refuses `unshare` and `clone` with namespace flags unless `CAP_SYS_ADMIN` is held. Mounting a new `proc` in a container needs `systempaths=unconfined`, as `/proc` has overmounts.
- **Implications.** The suite's option set above; the default container is the T5 refusal case.
- **Verification.** The suite's first run on both runners.
- **Source:** <https://docs.docker.com/engine/security/seccomp/>

### GitHub-hosted runners

- **Availability and cost.** `ubuntu-24.04` (x64) and `ubuntu-24.04-arm` (arm64) are standard runners, free for public repositories. For private repositories, the arm64 Linux runner's availability or cost differs. Docker Engine is preinstalled, and jobs have passwordless `sudo`.
- **Implications.** The arm64 legs are skipped on a private repository; zero recurring cost.
- **Verification.** The CI issue checks the runner labels and the repository's visibility before merging the workflow.
- **Source:** <https://docs.github.com/en/actions/using-github-hosted-runners/using-github-hosted-runners/about-github-hosted-runners>

### Claude Code (release bucket)

- **Manifest keys.** `manifest.json` lists platforms including `linux-x64`, `linux-arm64`, `linux-x64-musl` and `linux-arm64-musl`, each with a checksum and size.
- **Sign-in on Linux.** The sign-in is stored in `.credentials.json` in the config folder, not a keyring.
- **Verification.** The pin issue reads the pinned version's manifest when recording the pin.
- **Source:** <https://downloads.claude.ai/claude-code-releases/> (the pinned version's `manifest.json`)

### Codex (`openai/codex` releases)

- **Packages.** Linux packages are published as musl builds for `x86_64` and `aarch64`, under the same `codex-package-*` naming as the darwin one, listed in `codex-package_SHA256SUMS`.
- **Sandbox.** Codex's Linux sandbox uses its own isolation, which needs unprivileged user namespaces on Ubuntu 24.04. Whether `network_proxy` with `unix_sockets` confines sockets on Linux as on macOS is unknown. The probe decides per machine, and fails closed to Claude.
- **Verification.** The pin issue lists the release's assets and the package's files. T16 runs the probe and `tool.codex.sandbox` on real Ubuntu and Fedora.
- **Source:** <https://github.com/openai/codex/releases>

### systemd-inhibit and logind

- **Behaviour.** `--mode=block` with `sleep:idle:handle-lid-switch` needs the polkit action `org.freedesktop.login1.inhibit-block-*`, allowed by default for an active local session, and may be refused over SSH.
- **Verification.** T16 `--full` on both distributions.
- **Source:** <https://www.freedesktop.org/software/systemd/man/latest/systemd-inhibit.html>

### Secret Service / D-Bus

- **Where it is.** The Secret Service API is reached only over the D-Bus session bus. On Ubuntu 24.04 and Fedora 44 that bus is the path-named socket `/run/user/<uid>/bus`.
- **Verification.** T4 and T16 probe the real bus path.
- **Source:** <https://specifications.freedesktop.org/secret-service-spec/latest/>

### VS Code on Linux and Xvfb

- **Running headless.** `@vscode/test-electron` downloads Linux VS Code. Electron under Xvfb in a container needs `--no-sandbox`, or a working Chromium sandbox.
- **Verification.** The suite's `vscode` part.
- **Source:** <https://code.visualstudio.com/api/working-with-extensions/continuous-integration>

## Codebase Reuse Opportunities

- `internal/app/app.go:219`, `:300` and `:461-468`: the injected `goos`/`goarch` and the guard. Only the accepted set changes.
- `internal/engine/exec/process_supervision_unix.go:33-170`, `internal/engine/interactive/process.go:21` and `:234-260`, `internal/runs/driver.go:738-769`, `internal/engine/runlock/flock_unix.go:12`: already `darwin || linux`, and reused as is.
- `internal/factory/sandbox/sandbox.go:150-255`, `:425-459` and `:501-563`: `ForCheck`, the environment allowlist, `Run`, the private temp and the group supervision are shared; only `Profile`, `Command` and `Probe` split.
- `internal/factory/sandbox/selftest.go:33-143`: the fixture and the six boundaries are reused; `judge` gets the probe helper's result on Linux.
- `internal/factory/checks/checks.go:103-166` and `:149`: `specFor` and `ErrSandboxUnavailable`, with no change, so no fallback can appear.
- `internal/factory/checks/service.go:654-745`: the Codex probe, with one more Linux target.
- `internal/app/runcmds.go:908-915`, `internal/app/agentcmds.go:100-115`: the pattern of `internal` subcommands, reused for `internal sandbox-init`, `sandbox-probe` and `wait-pid`.
- `internal/factory/milestone/milestone.go:395-396`: the `Runner.Power` seam, for `LinuxPower`.
- `internal/install/install.go:82-97`, `:395-550`: the installer's rules, keyed by platform.
- `internal/update/update.go:112-126`: the `Keygen` and `Executable` overrides, for the tests.
- `tools/release/release.go:241-365`, `:955-974` and `:1069-1088`: build, `builtFrom` and the report binding, run once per target.
- `internal/lima` and `internal/profile/runtime.go`: ProdCaptain's own suite reuses the project runtime (ADR-024).
- `internal/ghx/ghtest/ghtest.go:65-126`, `internal/lima/limatest`, `internal/devices/devicestest`: the recording stubs, reused in the suite and T13.
- `internal/content/checks_test.go:45-95`: `goCmd`, extended with `GOOS`/`GOARCH`.

## Trade-offs

- **Namespaces in the binary versus bubblewrap.**
  - About as much Go as a bwrap wrapper needs for its arguments, its probe and its error mapping, but no required tool and no version to qualify on two distributions.
  - The cost is ~700 lines of careful Linux code, proven by the suite on four legs and by T16.
- **Turning off Ubuntu's restriction** (*operator, 2026-12-31*) instead of shipping an AppArmor profile.
  - Simpler, with one command and no profile to keep in step with the binary's path.
  - But it lifts the restriction for every program on the machine. The user guide states this, and [Risks](#risks-and-operational-notes) records it.
- **Abstract sockets with `network: true` on kernels below 6.12.** A warning, not a refusal (*operator, 2026-12-31*), so ProdCaptain's own `go-test` runs on a stock 24.04 kernel.
- **Local suite on arm64 only** (*operator, 2026-12-31*). No QEMU on the Mac. amd64 is covered in CI on every pull request, and on exact bytes by the operator's amd64 headless records.
- **A bridge release** (*operator, 2026-12-31*). One extra release to make, in exchange for no broken `update` on any installed binary.

## Alternatives Considered

### Option A: Namespaces in the binary (accepted)

- **Pros:**
  - every seatbelt boundary held;
  - pure Go, with no new module or tool;
  - the PID namespace ends leftovers structurally;
  - nests, so the sandbox tests run inside the check sandbox.
- **Cons:**
  - Linux-specific code to maintain;
  - needs the Ubuntu sysctl.
- **Accepted** (*operator, 2026-12-31*).

### Option B: bubblewrap

- **Pros:** an established tool; less code of our own.
- **Cons:**
  - a new required tool, which every operator installs, at varying versions;
  - the same Ubuntu restriction;
  - still needs our probe, the error mapping and Landlock scoping.
- **Rejected.**

### Option C: Landlock and seccomp only

- **Pros:** no namespace setup; works on stock Ubuntu.
- **Cons:**
  - can't deny `.git` inside the worktree;
  - can't hide the path-named D-Bus socket on 6.8;
  - leaves `/proc/<pid>/root` open.

  It fails T4.
- **Rejected.**

### Option D (CI): job-level `container:` jobs

- **Pros:** native Actions syntax.
- **Cons:** the host's userns setting can't be changed before the container starts in the same job, and the local run would need another driver.
- **Rejected:** the Go driver runs the containers in both places.

### Option E (local suite): QEMU-emulated amd64, or a Linux machine only

- **Rejected** by the operator in favour of the existing runtime, with amd64 in CI.

### Option F (acceptance): UTM, or the operator's own Linux machines for arm64

- **Rejected** by the operator in favour of Lima VMs on the Mac, with amd64 machines for the headless part.

## Risks and Operational Notes

- **The Ubuntu sysctl lowers that machine's protection.** With `kernel.apparmor_restrict_unprivileged_userns=0`, any local program can again use unprivileged user namespaces, a known source of kernel privilege-escalation exploits. The user guide names the risk and how to undo it.
  - This is a security decision outside the current baseline.
  - The security baseline should record it the next time it runs, as an open question on a `SEC-<n>`. That is a follow-up, not decided here.
- **Unverified vendor facts:**
  - Claude Code's and Codex's Linux artifact names;
  - Codex's Linux sandbox and its socket confinement;
  - Docker's options;
  - the runner labels and cost.

  Each has a verification in [Platform and Provider Constraints](#platform-and-provider-constraints) that runs first in its issue. If a fact is wrong, the design holds and the value changes, except for Codex's socket confinement, where the probe already fails closed to Claude.
- **Codex edit steps may be unavailable on Linux.** If Codex's Linux sandbox doesn't confine unix sockets, the probe refuses Codex edit steps and names Claude. Codex reviews (read-only) don't use the service, and are unaffected.
- **The leak check gains `.github`** (T15). Terms that appear in the CI or ruleset files today, such as the repository owner's name through `github.repo`'s parts, may then match. This step couldn't scan the folder: the shell read was refused. The delivery issue runs `leak-check` first, and fixes or explicitly allows what it finds.
- **The amd64 headless acceptance needs amd64 machines** that the operator provides: an Ubuntu 24.04 one and a Fedora 44 one, or VMs on one amd64 host. Until they exist, no full release with Linux archives can be published.
- **Kernel drift.** Ubuntu 24.04's HWE kernels and Fedora's rolling kernels change Landlock ABIs and namespace behaviour. The self-test runs at every editing run's start, so a regression is refused, not silent.
- **Debugging.**
  - `sandbox-init` writes its setup steps to the check's log on failure, naming the mount that failed and its errno.
  - `prodcaptain internal sandbox-probe` can be run by hand.
  - `doctor --json` shows the cause table's result.
- **Scaling.** One check at a time per run, as today. Namespace setup costs milliseconds, and the PID namespace makes cleanup constant-time.

## Implementation Phasing

### Phase 1

Everything in scope, ordered so that each step is testable. Nothing ships in between, except the bridge release, which the operator chose (*operator, 2026-12-31*).

0. **Bridge release.** `update` parses a checksums file of any length and checks the archive's GOOS/GOARCH. It ships darwin-only, with a one-line `checksums.txt`.
1. **Cross-build:**
   - the four concerns' Linux halves;
   - `tools/release` constrained to darwin;
   - `companion_darwin.go` and `ptytest_linux.go`;
   - the guard and `doctor`'s `platform` check;
   - T14 and T10;
   - the `go-vet-linux` and `govulncheck-linux` checks.
2. **Linux check sandbox:** `sandbox-init`, the self-test, `doctor`'s cause table and the ABI warning; the credential additions; the Codex probe target.
3. **Pins and installer per platform;** `install-cli` on Linux.
4. **`doctor` on Linux:** the fixes, the runtime and devices refusal (T13), `tool.codex.sandbox`; `LinuxPower` and `internal wait-pid`.
5. **`tools/linuxsuite`;** ProdCaptain's runtime profile and the runtime checks; the `.vscode-test.mjs` Linux branch; the CI `linux` matrix; `.github` in `LeakDirs`.
6. **Release tool:** three targets; `acceptance linux`; `publish`'s Linux records; `verify-release.sh`.
7. **Contract and guide updates** (the brief's last acceptance criterion): the brief, the architecture, the README roadmap, the user guide's Linux install and setup, the wiki pages the research lists, `CONTRIBUTING.md` and `SECURITY.md`.

### Phase 2

None: the operator deferred nothing from this release.

## Contract changes this design needs

For the contract-doc update, with the ADRs above:

- **`docs/brief.md`:**
  - Non-goals: "Any platform other than macOS on Apple silicon" becomes "Any platform other than macOS on Apple silicon, and Ubuntu 24.04 and Fedora 44 on amd64 and arm64; running as root on Linux".
  - Constraints, Deployment and configuration: names the three platforms.
  - Constraints, Implementation: the runtime and devices are macOS only.
  - Release scope, In: `doctor`'s Linux fixes.
- **`docs/architecture.md`:**
  - Constraints (Platform);
  - CLI (platform guard);
  - Runtime model (the `/proc` identity);
  - Engine (the Cut table's "Files for other platforms" row: Linux halves restored for the four concerns);
  - Built-in steps (the check sandbox: seatbelt on macOS, namespaces on Linux, the boundaries unchanged, plus the D-Bus and `/proc` boundaries; Nesting);
  - Agents (the Linux deny additions, the Codex probe target, one account on Linux until qualified);
  - Project runtime (macOS only);
  - CLI installer (per-platform pins);
  - Factory core (keeping the machine awake);
  - Doctor (the Linux fixes, `tool.codex.sandbox`, `LeakDirs`);
  - Update (per platform, Linux `ssh-keygen`);
  - Release tool, and Release, signing and acceptance (three archives, Linux records, Linux first install with `sha256sum`);
  - Processes and environment (`sandbox-init`, `systemd-inhibit`);
  - Repository layout (`tools/linuxsuite`, the four concerns);
  - Checks (the four new checks, the CI matrix);
  - External constraints (Linux, Ubuntu AppArmor, Docker, runners);
  - Technology set (above);
  - Production requirements: P1, P2, P5, P8, P22, P25 and P27 widened, plus the new rows above.
- **`docs/journeys.md`:** J1.2, J1.3, J1.5, J3.5, J3b.6, J5.2, J5.3 and J8.3, as the brief's `journey_changes[]` describe, with J3b.6 settled as `systemd-inhibit`.

## References

- **Code:** as cited inline. The research document maps every reference (`docs/research/2026-12-31-linux-compatibility-design.md`, Code References).
- **Internal documents:**
  - `docs/plans/linux-compatibility.brief.json`, `.md`
  - `docs/brief.md`, `docs/journeys.md`, `docs/architecture.md`
  - `docs/adr/ADR-002`, `-008`, `-009`, `-010`, `-014`, `-015`, `-021`, `-024`, `-025`, `-026` and `-029`
- **External** (not fetched in this step; see [Platform and Provider Constraints](#platform-and-provider-constraints)):
  - <https://docs.kernel.org/userspace-api/landlock.html>
  - <https://man7.org/linux/man-pages/man7/user_namespaces.7.html>
  - <https://man7.org/linux/man-pages/man2/mount_setattr.2.html>
  - <https://ubuntu.com/blog/ubuntu-23-10-restricted-unprivileged-user-namespaces>
  - <https://docs.docker.com/engine/security/seccomp/>
  - <https://docs.github.com/en/actions/using-github-hosted-runners/using-github-hosted-runners/about-github-hosted-runners>
  - <https://downloads.claude.ai/claude-code-releases/>
  - <https://github.com/openai/codex/releases>
  - <https://www.freedesktop.org/software/systemd/man/latest/systemd-inhibit.html>
  - <https://specifications.freedesktop.org/secret-service-spec/latest/>
  - <https://code.visualstudio.com/api/working-with-extensions/continuous-integration>
