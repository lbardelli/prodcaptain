---
id: ADR-031
title: ProdCaptain runs on Ubuntu 24.04 and Fedora 44, on amd64 and arm64, beside macOS arm64
status: proposed
proposed_on: 2026-12-31
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-31-linux-compatibility-solution-architecture.md
supersedes: the brief's platform decision of 2026-12-14; ADR-010 (in part: a darwin/arm64-only build); ADR-015 (in part: darwin-only artifacts); ADR-026 (in part: macOS-only test jobs)
---

# ADR-031: ProdCaptain runs on Ubuntu 24.04 and Fedora 44, on amd64 and arm64, beside macOS arm64

## Status

**Proposed** on 2026-12-31, on the architecture path of the feature brief `docs/plans/linux-compatibility.brief.json`. The operator agreed to it in that run's contract update. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **One platform today.** The operator decided on 2026-12-14 that ProdCaptain runs only on macOS on Apple silicon (`docs/brief.md`, Non-goals and Deployment and configuration). The guard, the pins, `update`, the release tool and `verify-release.sh` each name darwin-arm64 as a literal (research §1, §7).
- **Both personas need to deliver from Linux**, with the same guarantees as on the Mac, and a later desktop version must be able to reuse the Go workflow engine.
- **Most of the code is already POSIX.** `Setsid`, `flock`, process groups, and SIGTERM then SIGKILL after 3 s work as they are. Only four concerns differ: process identity, terminal control, power management and check isolation. The Linux halves of the first two were removed with the engine's cut (architecture, Engine, Cut table).

## Decision

- **Platforms.** macOS 15 or later on arm64, and Ubuntu 24.04 and Fedora 44 on amd64 and arm64, as a non-root user. The two distributions differ only in test setup and installation instructions.
- **The guard** accepts exactly `darwin/arm64`, `linux/amd64` and `linux/arm64`, and refuses every other platform, naming the one it found. `doctor`'s `platform` check warns on a Linux system whose `/etc/os-release` isn't Ubuntu 24.04 or Fedora 44 ("not qualified"), and reports running as root on Linux as a problem (*operator*, 2026-12-31).
- **OS-specific code** is limited to the four concerns, each a pair of `_darwin.go` and `_linux.go` files behind build constraints with one shared interface. Process identity on Linux is `"<boot_id>:<start ticks>"` from `/proc`. Terminal control uses `TCGETS` and `TCSETS`. The wait-status encoding becomes portable. `tools/release` is constrained to darwin, as it runs only on the operator's Mac. A test lists every OS-constrained file against these four concerns, and checks that no package under `internal/engine` imports `internal/app`.
- **Features the brief keeps off Linux** (the project runtime and the test devices) are refused at one choke point each, `lima.Find`, `devices.Find`, `profile runtime` and `profile devices`, with their reason. No Linux run starts `limactl`, `xcrun`, `emulator` or `adb`.
- **One binary per platform.** Three static builds (`CGO_ENABLED=0`), each with the VSIX embedded. No new required daemon, database, language runtime or Go module.
- **Pins per platform.** Each pin keeps one version and gains one artifact per platform, with its sha256, size cap and required files: Claude Code's glibc builds (`linux-x64`, `linux-arm64`) and Codex's Linux musl packages, pending the verification below. `install-cli` takes the artifact for the running platform.
- **`update` per platform.** `checksums.txt` lists the three archives, and `update` installs only the archive for its own GOOS and GOARCH, checked against the archive's build info. It verifies with `/usr/bin/ssh-keygen` on both platforms (`openssh-client` on Ubuntu, `openssh` on Fedora).
- **A bridge release first** (*operator*, 2026-12-31). The parser for a several-line `checksums.txt` ships in a darwin-only release whose own `checksums.txt` is still one line. The first release with Linux archives comes after it.
- **Accounts.** A provider stays at one account on Linux until ADR-008's spike has run on its Linux build. Account 1 keeps `CLAUDE_CONFIG_DIR` and `CODEX_HOME` unset on both platforms.
- **Releases stay on the Mac** (ADR-010): the release tool builds the three targets there.

## Verification before code depends on it

These vendor facts were not fetched when the design was made (web search was refused). The issue that needs each one checks it first:

- Claude Code's release `manifest.json` platform keys for Linux, and Codex's Linux package names and files, read when the pin is recorded.
- That Ubuntu 24.04 and Fedora 44 provide `/usr/bin/ssh-keygen` from the packages named above.

## Consequences

- The brief's Non-goals and its Deployment and configuration constraint change with this decision. The operator edits the brief, which the contract update can't.
- The pins, `update`, the release tool, `verify-release.sh` and the user guide all become per-platform.
- An installed binary older than the bridge release refuses a several-line `checksums.txt`: its operator updates to the bridge release first, as its release notes say.
- Codex edit steps on Linux depend on the check-service probe passing there (ADR-032, architecture's Agents section). When it fails, the step is refused and names Claude.

## Alternatives

- **Accept any linux/amd64 or linux/arm64 system with no warning:** hides that only two distributions are tested.
- **Refuse every distribution but the two qualified ones:** stops operators on close relatives that would likely work. The warning was chosen (*operator*, 2026-12-31).
- **Distribution packages (`.deb`, `.rpm`) or a package repository:** a non-goal of the feature brief.

## Approval record

- Proposed: 2026-12-31, architecture path for `linux-compatibility` (`contract-doc-update`).
- Accepted as an ADR: pending the operator's approval of the PR.
