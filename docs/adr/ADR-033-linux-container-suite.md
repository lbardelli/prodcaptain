---
id: ADR-033
title: One Linux container suite, driven by Go, runs on the Mac's runtime and in GitHub Actions
status: proposed
proposed_on: 2026-12-31
accepted_on: null
accepted_commit: null
deciders: operator
issue: null
evidence: docs/2026-12-31-linux-compatibility-solution-architecture.md#linux-container-suite-toolslinuxsuite
supersedes: ADR-026 (in part: the CI layout)
---

# ADR-033: One Linux container suite, driven by Go, runs on the Mac's runtime and in GitHub Actions

## Status

**Proposed** on 2026-12-31, on the architecture path of the feature brief `docs/plans/linux-compatibility.brief.json`. The operator agreed to it in that run's contract update. As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **The Linux behaviour can't be tested in the seatbelt on the Mac.** The process, terminal and sandbox code needs a real Linux kernel, as a non-root user, on Ubuntu 24.04 and Fedora 44, on amd64 and arm64.
- **CI runs the Go and extension tests on macOS only** (ADR-026), and its Linux job only analyses the darwin target.
- **No shell scripts** (D11), no paid service and no secret in CI.
- **The operator's own Docker is excluded** (brief, Non-goals). Lima and Docker Engine are adopted only as a project's optional runtime (ADR-024).

## Decision

- **A Go driver,** `go run ./tools/linuxsuite [--distro ubuntu-24.04|fedora-44] [--part go|install|doctor|workflow|vscode|refusal]`. It talks to `docker` through argv only. Package installation and user creation are argv from the driver, never shell scripts or Dockerfile `RUN` lines.
- **Images.** `ubuntu:24.04` and `registry.fedoraproject.org/fedora:44`, pinned by digest in the driver's source. The official Go `go1.27.5` and Node.js 24 tarballs are downloaded on the host, checked against sha256 values pinned in the source, and copied in. The driver prints a notice when a pinned digest is older than 30 days.
- **Parts,** each as a non-root user: `go test ./...` (the Linux halves, the sandbox with real namespaces, the process and attach tests, the sandbox boundary tests); installation from a fixture release; `doctor --json`; the representative workflow; a refusal container with Docker's default options; and the extension's `@vscode/test-cli` suite under **Xvfb**.
- **Container options:** `seccomp=unconfined`, `apparmor=unconfined` and `systempaths=unconfined`, so the sandbox can make namespaces and mount `proc`. The refusal container keeps Docker's defaults.
- **On the Mac** (*operator*, 2026-12-31). ProdCaptain's own profile gets the existing runtime (`runtime: lima`, with network). `linux-suite` and `vscode-test-linux` are runtime checks, run on the Docker Engine of the VM `prodcaptain-prodcaptain`. This covers arm64; a setup task sets the guest's userns sysctl. No QEMU.
- **In CI.** A `linux` job matrix in `ci.yml`: runners `ubuntu-24.04` and `ubuntu-24.04-arm` × distributions `ubuntu-24.04` and `fedora-44`, on pull requests only, with `contents: read`, no secret, actions pinned by commit. Each leg sets the host's userns sysctl, then runs the driver. The arm64 legs run only while the repository is public. `CI result` requires the `linux` job. The `supply-chain` job also vets and runs govulncheck for `linux/amd64` and `linux/arm64`.
- **Local CI and release-candidate pull requests** skip the arm64 legs the run certified on the Mac, as they skip the macOS jobs (ADR-028, ADR-029); the amd64 legs always run hosted.
- **On a Linux workstation,** where the runtime isn't available, `go run ./tools/linuxsuite` runs directly. It isn't a profile check there.

## Verification before code depends on it

Not fetched when the design was made. The CI issue checks the runner labels and that the repository is public before merging the workflow. The suite's first run on both runners proves the container options.

## Consequences

- Lima and Docker Engine also own ProdCaptain's own suite, on the Mac and on GitHub's Linux runners. The container images and Xvfb join the technology set, for tests only.
- The amd64 legs run only in CI, or on an amd64 Linux machine with Docker.
- Image digests and toolchain tarballs live in Go source, which Dependabot can't update: they are recorded by hand.
- If the repository turns private, the arm64 legs are skipped, so the matrix stays free.

## Alternatives

- **Job-level `container:` jobs in Actions:** the host's userns setting can't change before the container starts, and the local run would need another driver. Rejected.
- **QEMU-emulated amd64 on the Mac, or a Linux machine only:** rejected by the operator in favour of the existing runtime, with amd64 in CI.
- **Podman:** no advantage over the Docker Engine already in the runtime VM and on GitHub's runners.

## Approval record

- Proposed: 2026-12-31, architecture path for `linux-compatibility` (`contract-doc-update`).
- Accepted as an ADR: pending the operator's approval of the PR.
