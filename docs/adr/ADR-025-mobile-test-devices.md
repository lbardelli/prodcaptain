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
- **iOS input goes through `idb`.** `xcrun simctl` has no operation that taps, types or reads the screen's elements, so ProdCaptain sends iOS input with `idb` and its companion, on the run's simulator ID only. The operator installs it; `doctor` and preflight check it for a project with an iOS check. Every other iOS operation stays with `xcrun simctl`.
- **Project code never reaches a device.** A mobile check's seatbelt denies the simulator service, `adb`'s server and the emulator's ports. Every other check's denies the simulator service too.
- **Device operations go through ProdCaptain.** `prodcaptain device <ios|android> <operation>` installs, launches, opens a URL, sends input, takes a screenshot, reads logs and resets the app's data, always on the simulator ID or emulator serial assigned to the run. It refuses any other device, and ProdCaptain never boots, shuts down, erases or reads a device the run didn't start.
- **The run's services.** When a mobile check needs Metro or the local backend, the run forwards their ports to `127.0.0.1` on the Mac, for the rest of the run. The app signs in with seeded test accounts and local fixtures.
- **Evidence.** Screenshots and logs are the check's artifacts on the candidate tree, and the readiness comment cites them by path and sha256.
- **Preflight and doctor.** `doctor` reports a missing tool, OS runtime or AVD with its fix. A run no longer refuses for it before the agent starts: the change is implemented and every check that can run does. A mobile check that can't run is not run, never a pass (J3.5). ProdCaptain never installs Xcode or the Android SDK: a missing one is an outstanding requirement (#332).
- **Certification and cleanup** are ADR-024's: every required mobile check passes on the exact tree before the PR and before each review fix is pushed, and the run releases its devices on completion, failure, a park or Stop.

## Proof

<!-- prodcaptain:later proof -->
Run by hand on 2026-12-28, on an Apple M5 Max with 36 GB of memory, macOS 27.2.1 and Xcode 27.3, before the feature was built: an agent step can't start a device. The app was an exported copy of an Expo project, built in the check sandbox as it is today, plus the rules below. Its backend was a local Supabase in the project's VM ([ADR-024](ADR-024-project-runtime-for-checks.md#proof)), forwarded to one port on the Mac. The commands are in the [research note](../research/2026-12-28-mobile-devices-proof.md).

**Both platforms reach the signed-in map**, with the VM's seeded data, by the seeded test account, with no manual device interaction and one screenshot each.

| What | iOS Simulator | Android emulator |
| --- | --- | --- |
| Device | iPhone SE (3rd generation), iOS 27.3, created for the proof | The project's AVD (Pixel 8, API 35), `-read-only`, port 5580, no window |
| Full app build in the sandbox, with no internet | 81 s | 59 s |
| Boot | 24 s | 16 s |
| Memory | Not measured reliably, as simulator processes share most of it | 1.6 GB |
| Input and reading the screen | `idb` 1.1.7, companion 1.7.8 | `adb shell input`, `uiautomator` |

**What the sandbox needs:**

| Needed by | Rule | Why |
| --- | --- | --- |
| `xcodebuild` | Read and write the user's `DARWIN_USER_TEMP_DIR` and `DARWIN_USER_CACHE_DIR` | Apple's atomic save uses them, whatever `TMPDIR` says |
| `xcodebuild` | No rule: Swift's own inner sandbox is turned off with build settings | The seatbelt can't nest |
| Gradle, Metro | The Mac's loopback only: bind any address, accept and connect only on `localhost` | Gradle locks its files over a local socket; Metro serves the app |

**Devices outside the run:**

| Tried from the sandbox | Today's rules | With the new rules |
| --- | --- | --- |
| List every simulator, and read one the run doesn't own | **Allowed**, in every check, with no network either | Refused |
| Reach the emulator through `adb`'s server or its own port | Refused with no network; **allowed** with loopback | Refused |
| Build the app | Works | Works, on both platforms |

So project code never needs a device service, and the run's own process does every device operation. Still to prove with the built feature: that `prodcaptain device` refuses another device, the cleanup, and the check run by Claude and by Codex.

Afterwards the proof's simulator and emulator were stopped. The AVD kept nothing: the app on it was still the one installed the day before.
<!-- prodcaptain:end proof -->

## Consequences

- An issue with a mobile check is verified, fixed and verified again within the run, with no person.
- The Technology set gains Xcode's simulator tools, `idb` and the Android emulator with `adb`, for those projects only.
- A mobile check's seatbelt profile gains the permissions the proof records, and no other.
- If the proof shows the devices can't be scoped this way, #259 changes the decision itself, which then waits for **Approve and merge** (J3b.7).

## Alternatives

- **iOS input with an XCUITest runner instead of `idb`:** it needs no new technology, but ProdCaptain would have to ship, build and sign a test bundle for each Xcode.
- **Let the check call `simctl` or `adb` itself:** nothing would keep it to the run's devices.
- **Use the operator's booted simulator or emulator:** the run would change the operator's devices and data.
- **Physical devices:** out of scope for #259.

## Approval record

- Proposed: 2026-12-28, with issue #259, in a milestone run's round.
- Accepted as an ADR: pending the operator's approval of the PR.
- Changed: 2026-12-28, after the proof: `idb` for iOS input, and project code kept from every device.
