---
plan_sha256: d6397c166fb79418543ccf9a19e7b80fa41961a2a11669e0d2b49fd686ec1caf
verdict: pass
---

## Review

### 1) Understanding

**Issue summary.** The feature brief `docs/plans/linux-compatibility.brief.json` asks for the `prodcaptain` CLI and its VS Code extension to run on Ubuntu 24.04 and Fedora 44, on amd64 and arm64, as a non-root user, with macOS unchanged. The plan has six phases:
- Phase 1 is a darwin-only bridge release with a several-line `checksums.txt` parser.
- Phases 2 to 6 ship together as the first Linux release.
- Phase 2 covers the Linux build, the process, terminal and wait-status halves, and the container suite with its CI matrix.
- Phase 3 covers the Linux check sandbox.
- Phase 4 covers `install-cli`, `doctor`, the refusal of runtime and devices, and milestone awake.
- Phase 5 covers the three-target release and the Linux acceptance records.
- Phase 6 covers the platform statements, including the operator-directed brief edit.

**Acceptance criteria.** These are the brief's `acceptance[]` and its eight `journey_changes[]` (J1.2, J1.3, J1.5, J3.5, J3b.6, J5.2, J5.3, J8.3).
- Three static targets build and vet.
- The platform guard accepts exactly three platforms.
- Detached run, stop, resume and attach hold on Linux.
- The sandbox enforces the seatbelt's boundaries, and there is no unsandboxed fallback.
- The representative workflow completes with no repeated external writes.
- The suite runs locally and in a 4-leg CI matrix.
- `install-cli` installs only the pinned Linux builds.
- Three signed archives.
- The allowlist and govulncheck hold for the Linux targets.
- The extension works on Linux.
- macOS is unchanged, and runtime and devices are refused on Linux.
- Engine independence holds.
- The leak check passes.
- Linux release acceptance is bound to sha256.
- The deployment model is unchanged.
- Every platform statement is updated.

### 2) Plan ↔ Requirements coverage

**Previous review (plan_sha256 4d86869d…, blocked).** Each item below is resolved in this revision.
- **Blocker, `dbus-daemon` outside the technology set.** Resolved. Plan line 207 says "no D-Bus implementation: the T4 stub Secret Service is a Go listener, Phase 3 step 6". Phase 3 step 6 (line 334) makes the stub a Go test's own unix-socket listener at `$XDG_RUNTIME_DIR/bus` and at a planted fixture path. Line 611 repeats "no D-Bus program". No step installs or starts a D-Bus program.
- **#2, the `TarballName` caller.** Resolved at plan lines 100 and 128. The release tool's `tarballName` passes `"darwin", "arm64"`, and `go test ./tools/release/` is a Phase 1 check.
- **#3, the Lima VMs provisioned too late.** Resolved at lines 85 and 220, and in Phase 5 step 6 (line 501). Provisioning is now in Phase 2.
- **#4, containers and kernel facts.** Resolved at line 304. The first task runs on the Lima VMs' own kernels, and the plan says the container legs test userland only. P30 covers the amd64 Fedora kernel.
- **#5, Phase 2 usability starting refused edit runs.** Resolved at lines 286 and 264. It uses read-only `doc-triage`, shows `develop-issue` refused, and uses the attach test for J8.3. A person attaches in Phase 3.
- **#6, T14 against the architecture's OS-file table.** Resolved by the descriptive architecture edit in Phase 2 step 4 and the `unavailable_linux.go` exception that Phase 3 deletes.
- **#7, "Not applicable" ID collisions.** Resolved. Each line now reads "architecture P<n>".
- **#8, Phase 5 update source.** Resolved at line 514. The check is darwin-only from the bridge binary, and Linux `update` is covered by T9 and P27.
- **#9 (existing tests assuming macOS paths), #10 (`NoCode`) and #11 (`MultiAccount` per platform).** Resolved in Phase 2 step 15, Phase 4 step 7 and Phase 4 step 2.

**Coverage.** Every `acceptance[]` item maps to a phase with production criteria P1 to P32 and to T1 to T16:
- Phase 2: T1, T2, T3, T10, T11, T12, T14 and T15.
- Phase 3: T4 to T7.
- Phase 4: T8 and T13.
- Phase 5: T9 and T16.
- Phase 6: the platform statements.

**Remaining gaps (none are Blockers).** See §4.

### 3) Codebase alignment

**Key files inspected.**
- `docs/plans/linux-compatibility.brief.json`, and the plan, read in full.
- The previous review.
- Code anchors the previous review verified: `internal/app/app.go:463-468`, `internal/update/update.go:51`, `internal/doctor/leak.go:36`, `internal/factory/sandbox/sandbox.go`, `internal/agentcli/pins.go`, `tools/release/release.go:86`.
- I did not re-read the code, because the plan's anchors are unchanged from the previous review, except the corrected `CredentialPaths` line at `sandbox.go:129-131`.

**Assumptions that match.**
- The guard location and the darwin-only files.
- The `internal` subcommand pattern.
- The `--runtime` and `--network` check flags.
- `TestPlatformGuard`, `TestDependencyAllowlist` and `TestNoCredentialAccess` each live in the package that the plan's `go test` command names. The package-scoped commands at lines 128, 249, 251, 351, 436 and 506 select their tests.

**Assumptions that don't match.** None new.

**Contract fit.**
- **Manifest currency.** I could not recompute `shasum -a 256` in this read-only adapter. The plan's `contract_manifest` hash `e744a19d…` equals the input manifest's hash for `linux-compatibility.contracts.json`. The brief's hash `c02dd468…` is the input manifest's hash for `linux-compatibility.brief.json`. Taken as current, and recorded as an assumption.
- **Journey coverage.** All eight `journey_changes[]` are named on a phase's Journey steps line, each with its success condition in that phase's manual verification and criteria:
  - J1.2: Phases 2, 3 and 4.
  - J1.3 and J1.5: Phase 4.
  - J3.5: Phase 3.
  - J3b.6: Phase 4, live in Phase 5's `--full` acceptance.
  - J5.2, J5.3 and J8.3: Phase 2.
- **Architecture and ADR fit.** The phases follow ADR-031 to ADR-035. The `docs/brief.md` macOS-only text (`:50`, `:160`) is recorded as an operator-directed deviation, applied word for word in Phase 6 in the same release. It is not a contradiction that a phase introduces.
- **Missing roles.** None.

**Delivery requirements.**
- **Release scope.** The scope source is the feature brief's `acceptance[]` and `journey_changes[]`. Each item is built by a phase. The plan states that the operator deferred nothing (plan line 67). One account per provider on Linux is an ADR-031 decision, not a deferral. No phase builds a deferred item.
- **User guide.** Repository `lbardelli/prodcaptain`, path `docs/user-guide.md`, adopted. Registered in `canonical_docs`, and README gains a pointer in Phase 2. Every phase has a usability acceptance block that names journeys, users, tasks done with the guide, and observable outcomes.
- **Production criteria.**
  - P1 to P32 are numbered uniquely and in order across the plan. Each has a threshold, verification, owner and timing.
  - "Not applicable" lines are separate lines that cite "architecture P<n>".
  - Phase 6 says `None apply` for no production requirement. It carries P31 and P32.
- **Technology set.** Docker Engine in the Lima runtime and on GitHub's runners, the images, Xvfb, Node.js 24, `systemd-inhibit`, `ssh-keygen`, the Lima acceptance VMs, and `jq` in the named D11 exception `.github/verify-release.sh` are all members or named exceptions. `dbus-daemon` is gone. No step uses technology outside the set.

### 4) Review comments (actionable)

1. **Severity: Minor**
   - **Location:** Phase 2 step 11 (plan line 224) against Phase 3 step 3 (line 317).
   - **Problem:** `.vscode-test.mjs` calls `prodcaptain internal sandbox-probe` in Phase 2, but the command is registered only in Phase 3.
   - **Recommendation:** The plan already uses a stubbed integration binary on Linux until Phase 3. Say that this stub also covers the missing `sandbox-probe` command, so the Phase 2 `vscode` part doesn't call an unregistered command.
   - **Rationale:** whoever implements Phase 2 can settle this without a scope change.

2. **Severity: Question**
   - **Location:** the contract manifest.
   - **Question:** The reviewer couldn't recompute the sha256 of the manifest or the contract documents (no hashing tool). Certification should recompute them.

3. **Severity: Nit**
   - **Location:** Phase 6 grep (line 564).
   - **Problem:** The pattern misses phrasings like "macOS-only" with a hyphen. `doc-triage` (P32) backs it up.
   - **Recommendation:** Widen the pattern with `macOS.only`.

### 5) Junior-dev readiness check

- Operator setup is listed per phase (line 85, Phase 2 steps 7 and 10, Phase 5 step 6), including the arm64 Lima VMs, which now come first.
- Ordering holds:
  - Phase 1 ships alone.
  - Phase 2 delivers the suite before the phases that use it.
  - Phase 3's first task gates the sandbox work.
  - Phase 4's first task records the pins.
- Verification commands name tests that exist. Agent-run `go-test` and `leak-check` limits are acknowledged, and certification runs are the evidence.
- The Phase 2 usability check can now be completed in its own phase.

### 6) Test & rollout strategy

- **Unit (Mac, `go-test`):**
  - The guard table (T2).
  - `doctor`'s platform check, cause table and ABI warning.
  - The `/proc/<pid>/stat` parser.
  - `update` with several-line `checksums.txt`, and the release tool.
  - `install-cli` per platform (T8).
  - The runtime and devices refusal (T13).
  - `LinuxPower`.
  - Driver argv.
  - T10 and T14.
  - `MultiAccount` per platform.
  - `NoCode` per platform.
  - P12's `specFor` test.
- **Integration (`linux-suite`, 4-leg CI):** the `go`, `install`, `vscode`, `doctor`, `workflow` and `refusal` parts. The stub bus is a Go listener.
- **E2E / acceptance:**
  - The Phase 3 first task on the Lima kernels.
  - The person checks on the Phase 2 VMs.
  - The four Linux records (T16).
- **Negative & security:** T4 boundaries, T5 refusal, the P5 lint, path-guard tests, the Codex session-bus probe, and `publish` refusing missing, failed, wrong-tag and mismatched records.
- **Regression:** macOS required checks and the release tool's live tests at both tags (P2, P11, P19, P26).
- **Rollout and rollback:** bridge release first; a Linux release is withdrawn by publishing the next one; the arm64 CI legs are gated on public visibility.

### Assumptions

- The manifest's hashes are taken as current. They could not be recomputed here, and every consistency check that was possible agrees. Source: null.
- An in-image test program other than the package managers and `useradd` needs a Technology set member, as Xvfb has. Source: `docs/architecture.md#technology-set`.
- OS constraints shared by darwin and linux (`darwin || linux`, `!windows`) are not per-OS files under the four-concerns rule. Source: `docs/architecture.md#repository-and-package-layout`.

### Follow-ups

None.
