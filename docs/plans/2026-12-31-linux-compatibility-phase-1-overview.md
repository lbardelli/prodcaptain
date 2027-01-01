# Linux compatibility, Phase 1 overview: `update` reads a several-line `checksums.txt` (bridge release)

Closeout of Phase 1 of `docs/plans/2026-12-31-linux-compatibility.md`. It compares the plan with what `main` holds at `1893d7b` (2027-01-01), and cites an issue, a pull request, a revision or a check for each claim. The baselines are not edited: the plan is sha256:d6397c166fb79418543ccf9a19e7b80fa41961a2a11669e0d2b49fd686ec1caf and the manifest `docs/plans/linux-compatibility.contracts.json` is sha256:e744a19da1edf22c6dbb0423dba7d9cfbd54936eab9c4ba8f8fdbbbed96b02a0.

## Shipped

Phase 1 was delivered by issue #8, pull request #70 (merged as `394c72b`, 2026-12-31), whose commits are `674e4a6` and the review fixes in `d9d53e2`.

- **Update per platform.** `TarballName(tag, goos, goarch)` returns `prodcaptain-<tag>-<goos>-<goarch>.tar.gz`, and the `Updater` has injectable `GOOS` and `GOARCH`, defaulting to the running platform (`internal/update/update.go`, `674e4a6`). The release tool's `tarballName` passes `"darwin", "arm64"` (`tools/release/release.go`, `674e4a6`), as the plan says until Phase 5.
- **Several-line `checksums.txt`.** The parser reads `<sha256>  <name>` lines, refuses a malformed line, and needs exactly one line for the platform's archive (`674e4a6`; `d9d53e2` for review fixes). Tests: `TestUpdateReadsASeveralLineChecksums` and `TestUpdateInstallsItsOwnPlatform` (`internal/update/platform_test.go`), and the refusal tests `TestRefusesTamperedTarball`, `TestRefusesTamperedSignature` and `TestRefusesSignedAssetsOfAnotherTag` (`internal/update/update_test.go`).
- **Build info check.** After extraction, `debug/buildinfo` of the binary must show the running GOOS, GOARCH and `CGO_ENABLED=0`, or the update refuses and leaves the current binary (`internal/update/update.go`, `674e4a6`).
- **Platform hints.** The `chflags nouchg` hint is given only on darwin (`TestPlatformHintsFollowTheUpdatersPlatform`), and a missing `ssh-keygen` names `openssh-client` (Ubuntu) or `openssh` (Fedora) (`internal/update/update.go`, `674e4a6`).
- **Docs.** `docs/maintainers/releasing.md` says the bridge release is the step before the first Linux release, and the Update section of `docs/user-guide.md` says `update` installs only its own platform's archive and that an older binary updates to the bridge first (`674e4a6`).
- **Bridge release.** The tag `v1.0.2-beta.3` exists (revision `78ca6bc`, 2027-01-01, pull request #77), and its `CHANGELOG.md` entry names it as the step before the first Linux release (`b7e5536`, issue #8).
- **Checks.** This overview adds no code. The registered checks (`go-vet`, `go-test`, `govulncheck`, `leak-check`, `vscode-test`) certify it in its own run; this document records no result of them for #70.

## Approved deviations

None. Every change of the plan's Phase 1 section was made as written, and ADR-031's decision on the bridge release (*operator*, 2026-12-31) is unchanged (`docs/adr/ADR-031-linux-platform-support.md`).

## Unresolved drift

- **Issues #9 and #10 have no merge on `main`.** The audit of the Phase 1 tests (#10) and the Phase 1 docs closeout (#9) appear in no merge of the history at `1893d7b`, and this run could not read their state on GitHub. The overview therefore claims nothing from them.
- **The live bridge-update check is not confirmed.** The plan's manual step, that an installed v1.0.2-beta.2 binary updates to the bridge release with `prodcaptain update`, has no record in the repository. Only a person on that machine can confirm it. The release tool's live tests at the tag (plan P2) also have no record here.
- **Production criteria P1 and P2** are verified by `go test ./internal/update/` and the registered checks in certification; this closeout has no result of its own for them beyond the tests named under Shipped.

## Deferred work

- Phases 2 to 6 of the plan (Linux build and container suite, Linux check sandbox, `install-cli`/`doctor`/milestone runs on Linux, three-target release tool and acceptance, platform statements in every document) are not started by Phase 1. Each is its own issue group of the plan; this repository's history holds no issue for them yet, so they have none to cite.
- The journeys J1.2, J1.3, J1.5, J3.5, J3b.6, J5.2, J5.3 and J8.3 belong to Phases 2 to 4 (`docs/journeys.md`), and Phase 1 delivers none.
- The operator setup the plan lists for Phases 2 to 5 (Lima VMs, `--runtime` checks, downloads permission, release acceptance machines) is outstanding; it is not Phase 1's.

## Closeout outcomes

- Phase 1 is delivered in code, tests and docs (issue #8, PR #70) and released as the bridge `v1.0.2-beta.3` (PR #77).
- Journey steps delivered: none, as the plan states (`docs/journeys.md`).
- `docs/user-guide.md` is already up to date for Phase 1 (`674e4a6`), so this closeout does not change it.
- Open before Phase 2 relies on the bridge: the person-only confirmation under Unresolved drift.
