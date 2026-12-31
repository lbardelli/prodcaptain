---
id: ADR-034
title: Linux release acceptance is recorded per distribution and architecture, bound to each binary's sha256
status: proposed
proposed_on: 2026-12-31
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-31-linux-compatibility-solution-architecture.md#linux-release-acceptance
supersedes: null
---

# ADR-034: Linux release acceptance is recorded per distribution and architecture, bound to each binary's sha256

## Status

**Proposed** on 2026-12-31, on the architecture path of the feature brief `docs/plans/linux-compatibility.brief.json`. The operator agreed to it in that run's contract update. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **Acceptance binds one binary** today: `acceptance-report.json` names the darwin binary's sha256, and `publish` refuses a full release without it (D14, P25).
- **Containers prove the code, not the release.** The sandbox's enforcement on real distributions and kernels, and the extension with real sign-ins, must be checked against the exact archives the release tool built.
- **The release tool runs only on the Mac** (ADR-010). The operator's Mac is arm64.

## Decision

- **A command in the release binary,** `prodcaptain acceptance linux [--full] --out <file>`, run by the operator on each acceptance machine. It records the binary's own sha256, the tag, the archive name, `/etc/os-release`, the kernel, the Landlock ABI and the userns sysctls, and the results of the extended self-test, the sandbox boundary tests over planted fixtures, `doctor --json`, and `install-cli` for both pinned CLIs with their version probes.
- **`--full`** also starts a real `develop-issue` run on a disposable GitHub repository with the operator's real Claude Code, Codex and GitHub sign-ins, then asks the operator to confirm each VS Code item: the extension installed, the binary found, live updates, an interactive step's questions in the box, a sign-in terminal, and `systemd-inhibit --list` holding the lock during a milestone run. Each answer is recorded.
- **Machines** (*operator*, 2026-12-31):
  - **linux-arm64:** Ubuntu 24.04 and Fedora 44 desktop VMs in Lima on the Mac (`vmType: vz`, with a display), each with `--full`;
  - **linux-amd64:** an Ubuntu 24.04 and a Fedora 44 amd64 machine or VM the operator provides, headless.
- **Four records,** `linux-acceptance-{ubuntu-24.04,fedora-44}-{arm64,amd64}.json`, copied into `dist/<tag>/` and attached to the release. They are unsigned, as `acceptance-report.json` is; the operator's Mac checks the binding.
- **`publish`** of a full release refuses unless all four exist, each with `result: pass`, the release's tag, and a `binary_sha256` equal to the sha256 of the `prodcaptain` inside its archive. Pre-releases need none.
- **`verify-release.sh`** (a D11 exception, edited in place) checks the three archives against `checksums.txt` and their build info, and the four records of a full release.

## Consequences

- Lima also owns the arm64 desktop acceptance VMs on the Mac, beside a project's runtime. The acceptance machines join the technology set.
- No full release with Linux archives can be published until the operator has the two amd64 machines or VMs.
- A rebuilt archive needs new records, since the sha256 binds them.

## Alternatives

- **UTM, or the operator's own Linux machines for arm64:** rejected by the operator in favour of Lima VMs on the Mac.
- **Containers as acceptance:** they don't show the stock distributions' kernels, AppArmor or a desktop session.
- **Signed records:** the Mac already checks the binding to signed bytes, as for the darwin report.

## Approval record

- Proposed: 2026-12-31, architecture path for `linux-compatibility` (`contract-doc-update`).
- Accepted as an ADR: pending the operator's approval of the PR.
