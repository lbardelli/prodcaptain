# Contract updates — linux-compatibility

Brief: docs/plans/linux-compatibility.brief.json

Inputs: the research `docs/research/2026-12-31-linux-compatibility-design.md` and the solution architecture `docs/2026-12-31-linux-compatibility-solution-architecture.md`. The operator agreed, on 2026-12-31 in this step, to all five ADRs the architecture proposes (ADR-031 to ADR-035), and to a "Superseded in part" note in each older ADR they change. The operator will edit `docs/brief.md` by hand (below).

## docs/adr/ADR-031-linux-platform-support.md (adr_dir) — new
- Changed: new ADR, Proposed. ProdCaptain runs on Ubuntu 24.04 and Fedora 44 on amd64 and arm64, beside macOS arm64, as a non-root user. The guard accepts exactly `darwin/arm64`, `linux/amd64` and `linux/arm64`, and `doctor` warns on any other distribution and refuses root. OS code is limited to four concerns. The runtime and devices are refused on Linux. Pins and `update` work per platform, with `/usr/bin/ssh-keygen` and a bridge release first. One account per provider on Linux until ADR-008's spike. It supersedes the brief's 2026-12-14 platform decision, and in part ADR-010, ADR-015 and ADR-026.
- Why: brief `architecture_areas` Constraints, CLI, Runtime model, Engine, CLI installer, Update, Repository layout and Technology set; acceptance 1, 2, 8, 9, 11, 12, 15 and 16; the operator's decisions on the guard's warning and the bridge release.

## docs/adr/ADR-032-linux-check-sandbox.md (adr_dir) — new
- Changed: new ADR, Proposed. On Linux, the check sandbox is user, mount, PID, IPC and network namespaces that `prodcaptain internal sandbox-init` sets up in pure Go, with Landlock scoping at ABI 6 or later and a warning below that. The self-test adds the D-Bus, `/proc/<pid>/root` and abstract-socket boundaries. The Ubuntu fix is the AppArmor userns sysctl. There is no unsandboxed fallback. It supersedes ADR-014 in part.
- Why: brief `architecture_areas` Built-in steps and Agents (new boundaries); acceptance 4 and 5; journey J3.5; the operator's choice of namespaces over bubblewrap, of the sysctl fix and of the ABI warning.

## docs/adr/ADR-033-linux-container-suite.md (adr_dir) — new
- Changed: new ADR, Proposed. One Go driver, `tools/linuxsuite`, runs the Ubuntu 24.04 and Fedora 44 containers (pinned by digest, with Xvfb) in ProdCaptain's own Lima runtime on the Mac (arm64), and in a `linux` CI matrix on `ubuntu-24.04` and `ubuntu-24.04-arm`. It widens what Lima, Docker Engine and GitHub's runners own, and supersedes ADR-026 in part.
- Why: brief `architecture_areas` Checks and Technology set (new boundary); acceptance 3, 6, 7 and 12; the operator's choice of the existing runtime over QEMU, with amd64 in CI.

## docs/adr/ADR-034-linux-release-acceptance.md (adr_dir) — new
- Changed: new ADR, Proposed. `prodcaptain acceptance linux [--full]` writes four records, for Ubuntu 24.04 and Fedora 44 on arm64 (desktop VMs in Lima on the Mac, `--full`) and on amd64 (machines the operator provides, headless), each bound to its binary's sha256. `publish` refuses a full release without them, and `verify-release.sh` checks them.
- Why: brief `architecture_areas` Release, signing and acceptance (new boundary); acceptance 15; the operator's choice of the machines.

## docs/adr/ADR-035-keeping-a-linux-machine-awake.md (adr_dir) — new
- Changed: new ADR, Proposed. On Linux, `milestone.awake` holds a `systemd-inhibit` block lock for the driver's lifetime, through `prodcaptain internal wait-pid`, and reads the battery from `/sys/class/power_supply`. A refusal gives the existing warning. It supersedes ADR-021 in part.
- Why: brief `architecture_areas` Factory core, and journey J3b.6, whose open question the solution architecture settled as `systemd-inhibit`.

## docs/adr/ADR-010-local-release-and-ssh-signing.md, ADR-014-sandboxed-certification-checks.md, ADR-015-install-cli.md, ADR-021-unattended-milestone-runs.md, ADR-026-hosted-ci-and-protected-refs.md (adr_dir)
- Changed: one "Superseded in part" paragraph in each Status section, naming the new ADR and the part it replaces: ADR-010 by ADR-031 (three targets), ADR-014 by ADR-032 (the Linux mechanism), ADR-015 by ADR-031 (one artifact per platform), ADR-021 by ADR-035 (Linux power tools), and ADR-026 by ADR-031 and ADR-033 (the Linux CI matrix). Nothing else in them changed. All five are still `status: proposed` in their front matter.
- Why: the operator's answer in this step, following the earlier notes in ADR-010 and ADR-021.

## docs/journeys.md (user_journey)
- Changed, in each step's Trust and edge states, in the document's hand-written table layout. The steps keep their IDs and priority `must`:
  - J1.2: the Linux sandbox self-test and its cause-specific fix; Linux fixes for git (`apt` or `dnf`) and `gh`; the warning for another distribution; the problem as root; runtime and mobile checks reported as not available on Linux.
  - J1.3: `install-cli` installs the pinned Linux build for the machine's architecture; Claude Code's Linux sign-in file is covered as part of its sign-in folder; one account per provider on Linux until qualified.
  - J1.5: the runtime and devices are refused on Linux with the reason, no Linux run starts their tools, a required one leaves the delivery pending, and iOS Simulator support stays on macOS.
  - J3.5: on Linux, checks run in the Linux check sandbox with the same boundaries, the D-Bus session bus included, and never outside it.
  - J3b.6: the step text becomes "Keep the machine awake while the run works", and its success condition "The machine doesn't go to sleep…": `caffeinate` on a Mac, `systemd-inhibit` on Linux, and the warning when it can't start.
  - J5.2: the same on Linux, with none of the run's agent processes left alive.
  - J5.3: the Linux process identity with the boot ID, and `resume --attach` in a Linux terminal, restoring its modes.
  - J8.3: the same on Linux, in the box in VS Code and in a terminal at the command line.
- Why: brief `journey_changes[]`, J1.2, J1.3, J1.5, J3.5, J3b.6, J5.2, J5.3 and J8.3, with J3b.6 settled by ADR-035.

## docs/architecture.md (architecture)
- Changed:
  - **Constraints:** the Platform constraint names macOS arm64, and Ubuntu 24.04 and Fedora 44 on amd64 and arm64, non-root; one static binary per platform; the four OS concerns; the runtime and devices off Linux.
  - **Runtime model:** the per-OS process identity (`"<boot_id>:<start ticks>"` on Linux) and group-end detection; the other rules are POSIX on both platforms.
  - **CLI (internal/app):** the guard's accepted set and refusal text, and `doctor`'s warning and root problem.
  - **Engine:** independence from `internal/app` and `vscode/`, with its test; the Cut table's "Files for other platforms" row records the Linux halves coming back.
  - **Built-in steps:** the check sandbox has two mechanisms with one set of boundaries. The Linux check sandbox is described step by step. The D-Bus boundary is added. The Linux self-test and its three extra boundaries. No fallback. Nesting on Linux.
  - **Agents, roles and accounts:** the check service and the Codex probe's extra target on Linux; the Linux keyring folders and `$XDG_RUNTIME_DIR` join Codex's deny lists; the path guard covers Claude Code's Linux sign-in file; account 1 on Linux; one account per provider on Linux until qualified; pins with one artifact per platform. The minimum `gh` version is now cited as `MinGHVersion` in `internal/doctor`, correcting the drift the research found (it said `pins.go`), here and in Doctor's "Other tools".
  - **Project runtime and test devices:** macOS only in this release, refused at `lima.Find`, `devices.Find`, `profile runtime` and `profile devices`, with the reason.
  - **CLI installer:** the manifest key, the artifact and the required files come from the running platform's pin; how a Linux pin is recorded.
  - **Factory core:** `sandbox` on both platforms; keeping the machine awake on macOS and Linux.
  - **VS Code extension:** unchanged on Linux, with tests under Xvfb.
  - **Doctor and leak check:** the platform check, the Linux `sandbox` cause table, `tool.codex.sandbox`, the runtime and devices on Linux, the Linux fix actions, and `.github` scanned by the leak check.
  - **Update and extension install:** the per-platform archive, a `checksums.txt` of several lines, the build-info platform check, `/usr/bin/ssh-keygen` on both platforms, and the bridge release.
  - **Release tool:** darwin only; three builds, three tarballs, one signed `checksums.txt`; `linux-suite` and `vscode-test-linux` at the tag; `publish` requires the four Linux records.
  - **Processes and environment:** `sandbox-init` and `systemd-inhibit`; `xcrun_db` on macOS only.
  - **Repository and package layout:** `tools/linuxsuite`; `tools/release` darwin only; the allowlist read for the Linux targets; the table of OS-specific files.
  - **Checks:** `go-vet-linux`, `govulncheck-linux`, `linux-suite` and `vscode-test-linux`; the Linux container suite; the `linux` CI matrix and the `supply-chain` job's Linux targets.
  - **Release, signing and acceptance:** the Linux first-install checksum command; Linux acceptance; the contents of a full release and of a pre-release; `verify-release.yml`.
  - **Diagrams:** the system context's sandbox node names both mechanisms.
  - **External constraints:** a Linux list, marked as not fetched (web search was refused) and checked first by the issue that depends on each fact.
  - **Technology set:** the repository-wide default covers a Linux contributor and the suite's driver. New members, each with its ADR: Linux kernel isolation (ADR-032), `systemd-inhibit` and `/sys/class/power_supply` (ADR-035), the container images and Xvfb (ADR-033), and the acceptance machines (ADR-034). Wider ownership, each with its ADR: Lima and Docker Engine (ADR-033, ADR-034), and GitHub's Linux runners (ADR-033). Existing members extended to Linux builds (ADR-031): Go's targets, Claude Code, Codex, the release bucket and `ssh-keygen`. Package managers, `useradd` and `sha256sum` are stated as not members. The existing Xcode, `idb` and Android rows are unchanged.
  - **Production requirements:** the Source line adds the feature brief; a Stage 12 increment, "Linux compatibility", ships in the Linux release, with only `update`'s parser before it in the bridge release, and nothing deferred. Widened: P1, P2, P5, P8, P11, P12, P13 (verification), P20, P22, P25, P27, and the milestone row (the machine kept awake). New rows: the Landlock ABI warning; macOS behaviour unchanged; the runtime and mobile checks unavailable on Linux; the engine's independence and the four OS concerns; the container suite and CI matrix; the platform statements in every document. The `## Security` section and every `SEC-<n>` are unchanged.
- Why: brief `architecture_areas[]`, every entry, and `acceptance[]`; the solution architecture's Recommended Architecture, Technology Set, Production Requirements and "Contract changes this design needs"; ADR-031 to ADR-035.

## Not changed
- `docs/brief.md` (brief): this step may never edit the brief role's document. **The operator edits it by hand before the contracts gate**, so it is approved with the rest; until then it contradicts ADR-031. The proposed text:
  - **Non-goals**, replace the line "Any platform other than macOS on Apple silicon (arm64): no Linux, no Intel Macs and no Windows. The operator decided this on 2026-12-14." with: "Any platform other than macOS on Apple silicon (arm64), and Ubuntu 24.04 and Fedora 44 on amd64 and arm64: no other Linux distribution or version, no Intel Macs and no Windows; and running ProdCaptain as root on Linux. The operator decided this on 2026-12-14, and widened it to Linux on 2026-12-31 ([ADR-031](adr/ADR-031-linux-platform-support.md))."
  - **Constraints, Deployment and configuration**, replace "runs locally on the operator's machine, on macOS arm64 (Apple silicon) only (*operator*). The release is a signed binary built from a signed tag, with the VS Code extension package embedded in the signed binary." with: "runs locally on the operator's machine, on macOS arm64 (Apple silicon), and on Ubuntu 24.04 and Fedora 44 on amd64 and arm64, as a non-root user (*operator*, 2026-12-31, [ADR-031](adr/ADR-031-linux-platform-support.md)). The release is one signed binary per platform, built from a signed tag, with the VS Code extension package embedded in each signed binary."
  - **Constraints, Implementation**: add that a project's runtime and test devices are available on macOS only in this release.
  - **Release scope, In**: add `doctor`'s Linux fix actions, and the Linux compatibility stage (Ubuntu 24.04 and Fedora 44, amd64 and arm64, ADR-031 to ADR-035) after stage 10.
  - **Journeys, J3b**: "keeping the Mac awake" becomes "keeping the machine awake".
- `docs/architecture.md#security`: no `SEC-<n>` added, changed or removed; the security baseline doesn't run on this path. The Ubuntu sysctl that ADR-032's fix sets is a security decision outside the current baseline: the baseline should record it the next time it runs.
- ADR-002, ADR-008, ADR-009, ADR-019, ADR-024, ADR-025 and ADR-029, which the research cited: no edit needed. ADR-008's spike is still not run; ADR-031 keeps one account per provider on Linux until it is.
- `README.md` and `docs/user-guide.md` are canonical documents, not contract documents: their Linux install and setup steps, and the roadmap, are delivery work (the solution architecture's Phase 1, step 7, and the brief's last acceptance criterion).
