# Protecting the repository and releasing ProdCaptain

These one-time settings are for ProdCaptain's own repository, and for whoever builds its releases. See [ADR-010](../adr/ADR-010-local-release-and-ssh-signing.md) and [ADR-026](../adr/ADR-026-hosted-ci-and-protected-refs.md).

## Protecting the branch and the releases

In the checkout, with `gh` signed in as the repository's admin:

```sh
sh .github/protect.sh
```

It turns these on, from the files in `.github/rulesets/`, and can be run again:

- `main` changes only through a pull request, and can't be force-pushed or deleted;
- only an admin creates a `v*` tag, and nobody moves or deletes one, test tags aside;
- the files and the tag of a release published from then on can't be changed;
- the token of GitHub Actions is read-only.

A private repository needs GitHub Pro for the rulesets. Run the script again as soon as the repository is public. It then also requires the check `CI result` on `main`, holds workflows from outside contributors until you approve them, and turns on private vulnerability reporting, secret scanning and push protection.

**With `CI result` required,** a milestone run with auto-merge can't merge a pull request whose CI hasn't finished: GitHub refuses, and the run leaves the issue ready to merge, with the reason. Merge it by hand once CI passes.

## What a release tag must be

The release tool builds a tag only when three things hold:

- its signature verifies against `release/allowed_signers`;
- it is at the commit `origin/main` points to;
- the tree is clean.

## The release key

The key is made once, on the Mac you release from. Its fingerprint is in the table in [Installing from a release](../user-guide.md#installing-from-a-release). These steps make it; to replace it, see [Replacing the release key](#replacing-the-release-key).

1. Make the key, with a passphrase:

   ```sh
   ssh-keygen -t ed25519 -C prodcaptain-release -f ~/.ssh/prodcaptain_release
   ```

   Back up `~/.ssh/prodcaptain_release` offline.
2. In the checkout, set git to sign tags with it:

   ```sh
   git config gpg.format ssh
   git config user.signingkey ~/.ssh/prodcaptain_release.pub
   git config gpg.ssh.allowedSignersFile release/allowed_signers
   ```

   git signs with the key the SSH agent holds, so run `ssh-add ~/.ssh/prodcaptain_release` before you tag.
3. Add the key's line to `release/allowed_signers`, and merge it to `main` through a pull request:

   ```sh
   echo "prodcaptain-release namespaces=\"git,prodcaptain-release\" $(cat ~/.ssh/prodcaptain_release.pub)" >> release/allowed_signers
   ```

   The release tool refuses every tag until that file holds a key. In the same pull request, add the key's fingerprint, which `ssh-keygen -lf ~/.ssh/prodcaptain_release.pub` prints after `256`, to the table in [Installing from a release](../user-guide.md#installing-from-a-release). Until a release has been published, a new key simply takes the place of the old one, in this file and in the table.

### Replacing the release key

Once a release is published, a new key never just takes the place of the old one: every release is checked against the fingerprint the table lists for it, and every installed binary checks updates against the keys it was built with. Make the new key as step 1 says, but under its own file name, such as `~/.ssh/prodcaptain_release_2`, and keep the old key's file; git and the release tool go on signing with the old key until you switch them. Then:

- **While you still have the old key,** let a release signed by the old key announce the new one:
  1. Add the new key's line to `release/allowed_signers`, beside the old one, and merge it to `main` through a pull request. In the same pull request, set the old key's row in the table to end at the next release, `vX.Y.Z`, and add a row for the new key's fingerprint, from the release after it.
  2. Release `vX.Y.Z` with the old key, as [Releasing](#releasing) says.
  3. From then on, tag and build with the new key: `git config user.signingkey ~/.ssh/prodcaptain_release_2.pub`, `ssh-add ~/.ssh/prodcaptain_release_2`, and `go run ./tools/release build -key ~/.ssh/prodcaptain_release_2 <tag>`. When the old key was leaked, also remove its line from `release/allowed_signers` in the first release the new key signs.

  A binary older than `vX.Y.Z` knows only the old key, so it refuses later releases: tell operators to run `prodcaptain update vX.Y.Z` first, then `prodcaptain update`.
- **When the old key is gone,** the user guide is the only announcement of the new one. Put the new key's line in `release/allowed_signers` in place of the old one, end the old key's row at the last release it signed, and add a row for the new key's fingerprint, from the next release. Tag and build with the new key, with the commands of step 3 of the case above. No installed binary knows the new key, so `prodcaptain update` refuses every release it signs: tell operators to install that release again, as [Installing from a release](../user-guide.md#installing-from-a-release) says.

## Releasing

The release tool runs from the checkout, which needs its profile (see [Importing a profile](../user-guide.md#importing-a-profile)): `build` runs that profile's checks, and both commands publish to its `github.repo`.

**Before you tag,** add the release's workflows to `testdata/snapshots/`, through a pull request merged to `main`:

```sh
mkdir -p testdata/snapshots/vX.Y.Z/workflows
cp workflows/*.yaml testdata/snapshots/vX.Y.Z/workflows/
```

A test checks that every release's workflows still work with the current build, so that a run an earlier release started can be resumed after an update ([ADR-003](../adr/ADR-003-run-folder-and-snapshot.md)). When a workflow changes on `main` after this and before the tag, copy them again. A test release has no such folder.

1. Tag `origin/main`'s commit and check it out. Don't push the tag yet: a pushed release tag can't be moved or deleted, so a build that fails would use up the version.

   ```sh
   git fetch origin
   git tag -s vX.Y.Z -m vX.Y.Z origin/main
   git switch --detach vX.Y.Z
   ```

2. Build:

   ```sh
   go run ./tools/release build -ios=<device type>,<runtime> -avd=<name> vX.Y.Z
   ```

   It does these things in order:

   - It checks the tag and the tree. Without `-ios` and `-avd`, or without a `codex` to run, it stops here, before any check: the live tests below need them.
   - It runs every check of the profile, outside the check sandbox, then the secret scan on the tag's tree. So the tests that the check sandbox skips, such as those that need `sandbox-exec`, which can't nest, run here, and one that fails stops the build. For each check, it prints its skipped tests that still skip, by name, or that they are unknown, for a check without `skips` (see [Adding a check](../user-guide.md#adding-a-check)). A profile with no required check stops it, as a missing check is never a pass. A required check that fails stops it, and so does a check that changes the tree: what a check writes belongs in an ignored folder. A check or build command whose processes can't all be ended stops it too, an optional check included: end the processes it left running, then run build again.
   - It runs the live tests, which use the real tools that the other tests replace with stubs: `TestDevicesLive` on the iOS simulator `-ios` names (`<device type>,<runtime>`, as `prodcaptain profile devices ios` takes them) and the Android AVD `-avd` names; `TestProbeCodexLive`, with the `codex` on your `PATH` (or `PRODCAPTAIN_CODEX`) and a `prodcaptain` built from the tag; and `TestCodexPermissionProfileLive` and `TestClaudeCredentialReadLive`, which run real turns with the pinned Codex and Claude Code on your sign-ins. A live test that fails, is skipped or didn't run stops the build, so nothing is published.
   - It builds the VSIX, then the binary, with `CGO_ENABLED=0`, `-trimpath` and `-tags release`. `-ldflags -X` sets the version, the commit and the release repository. The release tag embeds `vscode/dist/prodcaptain.vsix` in the binary, so the release's one signature covers the extension too (see [The extension and the skills of a release](../user-guide.md#the-extension-and-the-skills-of-a-release)).
   - It writes `dist/vX.Y.Z/`, which holds the binary `prodcaptain`, the tarball `prodcaptain-vX.Y.Z-darwin-arm64.tar.gz` that holds it, and `checksums.txt`. It then signs `checksums.txt` into `checksums.txt.sig`, and asks in the terminal for the key's passphrase, unless the SSH agent holds the key.

   `-key <path>` names a key other than `~/.ssh/prodcaptain_release`.

   The bridge release is built this way, darwin only, with a one-line `checksums.txt`. It is the first release whose `prodcaptain update` reads a several-line `checksums.txt` and installs only its own platform's archive. A binary older than it can't read the Linux release's `checksums.txt`, so the bridge release's notes must say that it is the step before the first Linux release: update to it, then to the Linux release.

   Each check and build command gets the terminal while it runs, as in a shell, so one that reads the terminal or changes its settings runs to its end. Ctrl-C stops the command that runs and every process it started, whatever the command does with it, and build refuses, after an optional check too: run it again. Ctrl-Z does the same: it doesn't suspend build. The terminal keeps the settings it had before the command.
3. Run acceptance with the binary you just built, from the checkout (see [Release acceptance](#release-acceptance)):

   ```sh
   dist/vX.Y.Z/prodcaptain acceptance run --wait
   dist/vX.Y.Z/prodcaptain acceptance verify
   ```

   `verify` leaves its report in `dist/vX.Y.Z/acceptance-report.json`: a JSON object whose `binary_sha256` is the sha256 of the binary in the tarball.
4. Push the tag and publish:

   ```sh
   git push origin vX.Y.Z
   go run ./tools/release publish vX.Y.Z
   ```

   It checks the tag's signature, and the signature of `checksums.txt` and the tarball's bytes, against the keys of `release/allowed_signers` as the tag's commit holds them. It refuses while your copy of that file differs from the tag's. It checks that the tag hasn't moved, here or on origin, since the binary was built. It checks that the report names the binary's sha256, and that the repository has no release for the tag. It then creates the release with the tarball, `checksums.txt`, `checksums.txt.sig` and `acceptance-report.json`.

   GitHub then checks the release from outside your Mac, with the **Verify release** workflow: the tag, the signature, the checksum, the commit the binary was built from and the acceptance report. It checks the latest full release again every week, or the newest published beta while there is none. If it fails, tell users not to install that release, and look at what changed. To check any release yourself, run `.github/verify-release.sh <owner/repo> <tag>` from a checkout of `main`.

**A beta** is a tag `vX.Y.Z-beta.N`, for people to try a release before its acceptance. It is built and signed the same way, and published as a pre-release without an acceptance report. Unlike a test release, it stays: its tag and files are protected as a release's are.

**A test release** is a tag `vX.Y.Z-test.N`. It is built and signed the same way, and published as a pre-release without an acceptance report. It exists to test updates and rollback. Delete it afterwards with `gh release delete vX.Y.Z-test.N --cleanup-tag`.

When a command refuses, it says what to do next. It writes nothing outside `dist/<tag>/`, except the ignored build folders that the checks and the VSIX build use. Both commands can be run again:

- `build` starts `dist/<tag>/` afresh, which removes an earlier acceptance report, so run acceptance again after it.
- `publish` refuses a tag that already has a release.

## Release acceptance

Acceptance runs the journeys with the exact bytes `build` made, on two projects that aren't ProdCaptain and on a sandbox repository, then checks what those runs left. Its report is what lets `publish` publish those bytes. Both commands refuse a source build: only a binary that `build` made, with its version, commit and release repository, runs acceptance.

**The spec** is `~/.prodcaptain/acceptance.json`, or the file `--spec <file>` names. It names private repositories, so keep it outside every repository: the leak check fails on any file named `acceptance.json` under a folder it scans, whatever it holds (see [Checking your setup](../user-guide.md#checking-your-setup)). The spec may not name the release repository: ProdCaptain itself is not an acceptance project.

```json
{
  "targets": [
    {"repo": "you/unit-converter", "identity_terms": ["converter"], "runs": [
      {"journeys": ["J1", "J1b"], "workflow": "onboard-project", "params": {"id": "unit-converter"}},
      {"journeys": ["J3"], "workflow": "develop-issue", "params": {"issue": "12"}},
      {"journeys": ["J4"], "workflow": "review-pr", "params": {"pr": "13"}},
      {"journeys": ["J2"], "workflow": "feature-intake", "params": {"goal": "Convert temperatures"}}
    ]},
    {"repo": "you/j8-accept-1a2b3c4", "runs": [
      {"journeys": ["J7", "J8"], "workflow": "project-inception", "params": {"nothing_built_yet": "confirmed", "id": "j8-accept"}}
    ]},
    {"repo": "you/j8-sandbox", "profile": "j8-sandbox.json", "runs": [
      {"journeys": ["J11"], "workflow": "approve-contracts", "params": {"documents": "docs/architecture.md"}},
      {"journeys": ["J9"], "workflow": "journey-builder"},
      {"journeys": ["J6"], "workflow": "doc-triage"},
      {"journeys": ["J10"], "workflow": "run-skill", "params": {"skill": "research-codebase"}},
      {"journeys": ["J3b"], "workflow": "deliver-milestone", "params": {"milestone": "1"}},
      {"journeys": ["J5"], "workflow": "develop-issue", "params": {"issue": "3"}, "expected_state": "abandoned"}
    ]}
  ]
}
```

- The sample passes the spec check as it is. Put your GitHub account in place of `you`, and your own repositories, issues, pull request and milestone in place of its examples.
- `targets` lists at least two repositories. The release's targets are `unit-converter`, taken through J1b and the delivery journeys; a new private repository `j8-accept-<short sha of the release commit>`, which you create with one commit and no profile before the run, and which J8 takes from scratch; and the sandbox `j8-sandbox`, for the other journeys.
- Each run names the journeys it covers, the workflow, its parameters as `prodcaptain run` takes them, and the state it must end in, `completed` unless `expected_state` says `failed`, `stopped`, `interrupted` or `abandoned`, as for a J5 run you stop or abandon by hand. A `project-inception` run needs `"nothing_built_yet": "confirmed"`, your confirmation that nothing is built yet, and fails without it. `artifacts` lists more files, relative to the run folder, that the run must leave.
- Every journey, J1 to J11, needs a run on some target: `acceptance run` refuses a spec that leaves one out, and `verify` fails a journey whose runs didn't all check out.
- `profile` is a profile to import, for a target whose first run doesn't make its own, as J8 and J1b do. It is in ProdCaptain's format, as `~/.prodcaptain/projects/<id>.json` is, or in the earlier profile format. Acceptance imports it with its `worktree` set to the fresh clone. A relative path is read from the spec's folder. Every profile is checked before anything is cloned, and one that fails is refused with the kind `acceptance_refused`, the fault and its fix. So is one that can't be imported later, once its target is cloned, such as a file moved meanwhile.
- `network`, beside `profile`, lists the profile's checks that may use the network, as `prodcaptain profile import --network` takes them: `"network": ["deps"]` works only when the profile has a check named `deps`. Leave it out when no check needs it, or when a profile in ProdCaptain's format already sets `"network": true` on those that do.
- `identity_terms` are words that name the target besides its repository and profile ID. No other target's runs may hold them.

**The agent CLIs.** The runs use a temporary ProdCaptain home, which has none of the CLIs `install-cli` put in yours. Before `acceptance run`, install the pinned ones there, where `<folder>` is the acceptance folder described next:

```sh
PRODCAPTAIN_HOME=<folder>/home dist/vX.Y.Z/prodcaptain install-cli
```

Without them, the runs use the `claude` and `codex` on your `PATH`, and `verify` fails each run whose CLI isn't at the pinned version.

**`acceptance run [--spec <file>] [--home <dir>] [--wait]`** works in a temporary acceptance folder: by default `$TMPDIR/prodcaptain-acceptance-<first 12 characters of the binary's sha256>`, so the same binary always finds it. `--home` names another, but never `~/.prodcaptain`, a folder in it or one holding it, and never a folder in a checkout, such as the release worktree. The folder holds, side by side, the runs' temporary ProdCaptain home, `home/`, never yours; the fresh clones, `clones/`, outside that home, so a run's checks can run in them; and what acceptance has done, `state.json`. For each target, in the spec's order, it:

1. makes a fresh clone, with `gh repo clone`, in `<folder>/clones/<owner>/<name>`;
2. imports the target's profile, when it has one;
3. starts the target's runs one at a time, each once the one before ended as the spec expects.

With `--wait` it waits for each run to end or wait for you. A run that waits for you, fails, or ends in another state than the spec's holds back its target's later runs, and the other targets go on. At the end it lists each run that holds a target back, with why, its next action and the clone to follow it in, and the commands its status allows, all with this binary and under the runs' ProdCaptain home, for example `PRODCAPTAIN_HOME=<folder>/home <release checkout>/dist/vX.Y.Z/prodcaptain answer <run> -- <answer>`, where `<folder>` and `<release checkout>` are absolute paths, so it works from the clone, or `approve <run> --sha256 <manifest sha256>` for a run at the contracts gate. Then run `acceptance run` again: it goes on where it stopped, from `<folder>/state.json`, and never clones a target or starts a run twice. It refuses a folder another binary or another spec started: start again with `--home`.

**`acceptance verify [--spec <file>] [--home <dir>]`** runs in the release checkout, which holds the release commit. It reads the runs, changes nothing in them, and checks each run the spec started and each run that ran within one, as a milestone run's children do (for those, all but the workflow and the expected state):

- **binding:** each spec run was started, by this release (its version and commit), in its target's fresh clone, with one project per target, and it ended in the state the spec expects;
- **pins:** each run's `pins.json` reads, every pinned agent CLI is at the version this release pins (install it in the acceptance home, as above, or put it first on `PATH`), the runs pinned one version of each CLI, and each snapshot file has the sha256 its manifest records;
- **skills_diff:** each run's snapshot holds exactly the workflows, skills and schemas of the release commit;
- **artifacts:** each run left `run.json`, `pins.json`, `state.json`, its snapshot manifest, `events.jsonl` once completed, and the spec's `artifacts`; no file in a run folder is a link;
- **isolation:** no run of one target holds another target's repository, name, profile ID or identity terms, outside the shared snapshot;
- **coverage:** every journey has a run that passed binding.

When every check passes, it writes `acceptance-report.json` beside the binary, in `dist/vX.Y.Z/`. The report names the binary's sha256, its version, the release commit, the CLI versions the runs pinned, each target's runs, and the runs of each journey. When a check fails, it lists each failure under its group and fails with the kind `acceptance_failed`. It also removes any earlier report, so `publish` can't publish bytes whose last check failed. A refusal before any check, such as a source build, a spec it refuses, no acceptance run in the folder, or a checkout without the release commit, fails with `acceptance_refused`.

## Handing off the release

v1.0.1 is the release ProdCaptain builds itself from. With it published, you can do this handoff, the switchover (#84). Until you have done its steps, 1 to 5 below, the earlier product's native skills build ProdCaptain. Once you have, ProdCaptain builds itself. Archiving the earlier product is the switchover's last step, step 5, so it isn't archived before then. Release 1's release-readiness issue, #88, records the handoff (see [Release readiness](../user-guide.md#release-readiness)). Only you close that issue, by hand. In order:

1. Install v1.0.1 as [Installing from a release](../user-guide.md#installing-from-a-release) says, in place of your source build.
2. Check ProdCaptain's profile. The release steps already need it ([Releasing](#releasing)), so it exists. In the checkout, print it:

   ```sh
   prodcaptain profile show
   ```

   The checks `deps`, `go-test`, `govulncheck` and `vscode-test` must each have `"network": true`: `go-test`'s tests serve on `localhost`, which a check can't reach without it. When one doesn't, add `"network": true` to that check in the profile file that the first line names, `~/.prodcaptain/projects/<id>.json`, as you would edit any check in it (see [Adding a check](../user-guide.md#adding-a-check)), and run `prodcaptain profile show` again to see it.

   `go-test` must also run `go test -json ./...` and have `"skips": "go-test-json"`, so that each delivery names the tests it skipped. Without them, its skipped tests show as unknown, and one can hide a failure. When either is missing, change the check's `command` and add the `skips` key in the same file: `profile add-check` doesn't change a check the profile already has.

3. Point the skills at ProdCaptain:

   ```sh
   prodcaptain skills link
   ```

   The earlier product's skills are links into its own checkout, so `skills link` leaves each one untouched and names it, as `left untouched: <path>`. Remove each of those links, such as `rm ~/.claude/skills/develop-gh`, then run `prodcaptain skills link` again, until it leaves none of them untouched.
4. In the checkout, at the release commit, run doc triage on ProdCaptain (see [Reconciling documentation](../user-guide.md#reconciling-documentation)):

   ```sh
   git switch --detach v1.0.1
   prodcaptain run doc-triage --wait
   ```

   It must open no `docs` issue against the user guide. When it opens one, fix the guide through a pull request, then run doc triage again on the fixed `main`.
5. Archive the earlier product's repository, with `gh repo archive <owner>/<repository>`. The agent-runner copy it pins, `lbardelli/agent-runner-upstream`, stays as it is.

6. Once every acceptance criterion of the release-readiness issue holds, among them Stage 7's one closeout closed (#87: documentation reconciliation, test audit and phase overview), record your approval of the release on the issue, and close it. No run closes it.
