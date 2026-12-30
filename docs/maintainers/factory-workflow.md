# Building ProdCaptain with its own workflows

ProdCaptain builds itself: each issue of this repository is delivered by a ProdCaptain run in your checkout of `lbardelli/prodcaptain`, the same way it delivers any project's. The [changelog](../../CHANGELOG.md) says what each release changed, and the [user guide](../user-guide.md) is the reference for every workflow below.

## 1. Before you start

- Install a release, as [Installing from a release](../user-guide.md#installing-from-a-release) says, and link its skills with `prodcaptain skills link`. Your Claude Code and Codex then use the skills the release carries.
- Sign in to `gh`, with the `project` scope, to Claude Code and to Codex. `prodcaptain doctor` checks them, with a fix for each problem.
- ProdCaptain's profile for this checkout, `~/.prodcaptain/projects/prodcaptain.json`, holds the repository, `lbardelli/prodcaptain`, the base branch, `main`, the contract documents below, and the six required checks: `deps`, `go-vet`, `go-test`, `govulncheck`, `leak-check` and `vscode-test`. The secret scan runs as well. The checks need the toolchain in [Contributing, Developer setup](../../CONTRIBUTING.md#developer-setup). `prodcaptain profile show` prints the profile.

| Document | Path |
| --- | --- |
| Brief | `docs/brief.md` |
| Journeys | `docs/journeys.md` |
| Architecture | `docs/architecture.md` |
| ADRs | `docs/adr/` |

The decisions the documents cite as D*n* are in [decisions.md](decisions.md).

## 2. Deliver the work

| What | Workflow | Guide |
| --- | --- | --- |
| One issue | `prodcaptain run develop-issue issue=<n>` (J3) | [Delivering an issue](../user-guide.md#delivering-an-issue) |
| A milestone's issues, on its release-candidate branch | `prodcaptain run deliver-milestone milestone=<n>` (J3b), then its promotion | [Delivering a milestone](../user-guide.md#delivering-a-milestone) |
| A pull request a run didn't deliver | `review-pr` (J4) | [Reviewing a pull request](../user-guide.md#reviewing-a-pull-request) |

Each run implements, runs the checks and the secret scan, opens the pull request, and takes it through the review cycle to its readiness comment. Merging is yours, on GitHub or with **Approve and merge**, once every required check passes on the head; a pull request that changes a contract document waits for your approval first.

## 3. Keep going

| When | Workflow |
| --- | --- |
| A new feature or change | `feature-intake` (J2), which drafts a brief and follows its path to a reviewed plan and its issues ([Designing a capability](../user-guide.md#designing-a-capability)) |
| A journey to write or change | `journey-builder` (J9) ([Writing the user journeys](../user-guide.md#writing-the-user-journeys)) |
| After a few merges | `doc-triage` (J6), which opens issues for stale documents ([Reconciling documentation](../user-guide.md#reconciling-documentation)) |
| Slow or growing tests | `audit-tests` (J10) ([Auditing tests](../user-guide.md#auditing-tests)) |
| A release | [Protecting the repository and releasing ProdCaptain](releasing.md) |
