---
id: ADR-025
title: Mobile checks run on test devices assigned to the run, the iOS Simulator and the Android emulator
status: proposed
proposed_on: 2026-12-28
accepted_on: null
accepted_commit: null
deciders: operator
issue: 259
evidence: null
supersedes: null
---

# ADR-025: Mobile checks run on test devices assigned to the run, the iOS Simulator and the Android emulator

## Status

**Proposed** on 2026-12-28, with issue #259, in a milestone run's round. It builds on [ADR-024](ADR-024-project-runtime-for-checks.md), and extends [ADR-014](ADR-014-sandboxed-certification-checks.md). As an ADR, it is accepted when the operator approves the PR that adds it.

## Context

- **Mobile verification needs a person.** An issue that needs a native mobile build still needs someone to install the app on an iOS Simulator and an Android emulator, exercise it and collect the evidence (#259).
- **Devices are shared.** The seatbelt keeps project code from device services, and simulators and emulators are shared by everything on the Mac, the operator's own included.
- **The operator's decision** (2026-12-28). The technologies are Xcode's simulator tools (`xcrun simctl`, `xcodebuild`) and the Android emulator with `adb`, only for projects that register mobile checks, and scoped to the test devices assigned to the run.

## Decision

- **Mobile checks.** A check with `devices` (`ios`, `android` or both) is a mobile check, registered with the CLI as any check, and run through ADR-024's check service by the agent and by certification alike. The project's code, the app's build with `xcodebuild` included, runs under the seatbelt.
- **One device per platform, the run's own.** For iOS, ProdCaptain creates a simulator `prodcaptain-<project>` with the device type and OS runtime the profile names, when it is missing. For Android, the profile names an AVD the operator made for the project's tests, and the run starts it read-only, on a port it picks, so the AVD never changes. The run boots each device when a mobile check first needs it, and shuts it down whenever the driver exits.
- **Device operations go through ProdCaptain.** `prodcaptain device <ios|android> <operation>` installs, launches, opens a URL, sends input, takes a screenshot, reads logs and resets the app's data, always on the simulator ID or emulator serial assigned to the run. It refuses any other device, and ProdCaptain never boots, shuts down, erases or reads a device the run didn't start.
- **The run's services.** When a mobile check needs Metro or the local backend, the run forwards their ports to `127.0.0.1` on the Mac, for the rest of the run. The app signs in with seeded test accounts and local fixtures.
- **Evidence.** Screenshots and logs are the check's artifacts on the candidate tree, and the readiness comment cites them by path and sha256.
- **Preflight and doctor.** A missing tool, OS runtime or AVD refuses the run before the agent starts, with a next action. ProdCaptain never installs Xcode or the Android SDK.
- **Certification and cleanup** are ADR-024's: every required mobile check passes on the exact tree before the PR and before each review fix is pushed, and the run releases its devices on completion, failure, a park or Stop.

## Proof

<!-- prodcaptain:later proof -->
#259 fills this in from the proof on a real Mac: for each platform, the device services, Mach and XPC lookups, files and permissions the sandbox needs for the build and the device operations; the test that a run uses its assigned devices and is refused any other; the build, install and sign-in to #259's acceptance screen on both the iOS Simulator and the Android emulator against the run's local services, with no manual device interaction, and the one screenshot per platform it saved; and each device's boot time and memory use.
<!-- prodcaptain:end proof -->

## Consequences

- An issue with a mobile check is verified, fixed and verified again within the run, with no person.
- The Technology set gains Xcode's simulator tools and the Android emulator with `adb`, for those projects only.
- A mobile check's seatbelt profile gains the permissions the proof records, and no other.
- If the proof shows the devices can't be scoped this way, #259 changes the decision itself, which then waits for **Approve and merge** (J3b.7).

## Alternatives

- **Let the check call `simctl` or `adb` itself:** nothing would keep it to the run's devices.
- **Use the operator's booted simulator or emulator:** the run would change the operator's devices and data.
- **Physical devices:** out of scope for #259.

## Approval record

- Proposed: 2026-12-28, with issue #259, in a milestone run's round.
- Accepted as an ADR: pending the operator's approval of the PR.
