# The operator's decisions

These are the decisions the operator made on 2026-12-14, before the first build issue, cited across the brief, the journeys, the architecture, the ADRs, the workflows and the code as D1 to D15. D1 to D11 are the operator's; D12 to D15 are planning choices the operator kept. They still hold, except where a later ADR says otherwise, and the cited documents carry each one.

| # | Decision | Where it is carried |
| --- | --- | --- |
| D1 | **Contracts before approval.** The first release's plan was approved only after the contract documents were written from the design and approved by the operator: `docs/journeys.md`, `docs/architecture.md` (with `## Technology set`, `## Production requirements` and `## Security`) and `docs/adr/`. The plan then cited them. | — |
| D2 | **Doc triage (J6) runs on demand only.** Home shows the date of the last doc-triage run. With no daemon, nothing can schedule a run. | [brief](../brief.md#open-questions), [journeys](../journeys.md), [architecture](../architecture.md#journey-workflows) |
| D3 | **Installation help.** `doctor` detects a missing or mismatched CLI and links to its official install instructions. `prodcaptain install-cli` also installs the pinned version (D10). The user guide covers both. | [brief](../brief.md#open-questions), [ADR-015](../adr/ADR-015-install-cli.md) |
| D4 | **Onboarding uses the contracts gate.** Onboarding contracts are approved at the same contracts gate as every other contract document, with no docs-PR approval. | [brief](../brief.md#open-questions), [journeys](../journeys.md), [architecture](../architecture.md#human-input) |
| D5 | **No plan safety valve.** Nothing pauses between a passing plan review and publication. | [brief](../brief.md#open-questions), [journeys](../journeys.md) |
| D6 | **One repository.** The Go module is `prodcaptain`, and the extension lives in `vscode/`. | [ADR-011](../adr/ADR-011-repository-layout-and-module-path.md) |
| D7 | **Migration.** `prodcaptain profile import` converts a profile of the earlier format. Runs of the earlier product are finished there, and ProdCaptain never reads their run folders. | [brief](../brief.md#open-questions), [journeys](../journeys.md) (J1.1), [architecture](../architecture.md#settings-and-profiles-internalprofile) |
| D8 | **Licence.** Agent Runner's MIT notice stays in `internal/engine/NOTICE` and in each absorbed package's `doc.go`. | [ADR-001](../adr/ADR-001-absorbed-engine.md) |
| D9 | **A profile for ProdCaptain.** Before the first build issue, the operator created a profile in the earlier format, `~/.factory/projects/prodcaptain.json`, which the native skills used while they built ProdCaptain. | [architecture](../architecture.md#checks) |
| D10 | **`install-cli` downloads pinned, verified builds.** `prodcaptain install-cli [claude\|codex]` downloads the version the release was tested with from the vendor's official release location, using Go's HTTPS client. It checks the sha256 against a value built into the signed binary, and against the vendor's own manifest or checksums file. Claude finishes with its own `claude install <version>`; Codex goes into `~/.local/bin`. It never replaces an install it didn't make unless given `--force`, and never writes inside a sign-in folder. | [ADR-015](../adr/ADR-015-install-cli.md) |
| D11 | **No throwaway code.** All repository code and tooling is Go, except `vscode/`, which is TypeScript as the technology set says. There are no shell scripts and no `jq`, except the maintenance scripts [ADR-026](../adr/ADR-026-hosted-ci-and-protected-refs.md) names. | [architecture](../architecture.md#constraints), [ADR-004](../adr/ADR-004-builtin-steps.md), [ADR-013](../adr/ADR-013-native-skill-distribution.md) |
| D12 | **`run-skill` first.** J10's `run-skill`, in the edit class, came in the first stage, so that stage ended with a usable journey; its read-only class followed with the read-only role transport. | — |
| D13 | **A secret scan before every commit,** with no exceptions and no condition on the architecture document. | [architecture](../architecture.md#built-in-steps-internalsteps) |
| D14 | **Release acceptance runs on two unrelated projects and a sandbox,** never on ProdCaptain itself, which isn't unrelated to itself. The projects are `lbardelli/unit-converter`, taken through J1b, and a new private repository that J8 starts from scratch during acceptance (`lbardelli/j8-accept-<short sha of the release commit>`, with one commit and no profile). The sandbox is `lbardelli/j8-sandbox`. Acceptance works in fresh clones under its temporary `PRODCAPTAIN_HOME`, never in the release worktree, so its branches and claims stay away from the tree the release tool builds. | [architecture](../architecture.md#release-signing-and-acceptance), [ADR-010](../adr/ADR-010-local-release-and-ssh-signing.md) |
| D15 | **The leak check also reads the earlier profiles** in `~/.factory/projects/`, while they are in use: they name the operator's real projects. | [ADR-012](../adr/ADR-012-leak-check-product-vocabulary.md), [architecture](../architecture.md#doctor-and-leak-check-internaldoctor) |

The same day, the operator also kept these decisions of the design:

- GitHub Free;
- no Apple Developer Program;
- up to three accounts per provider, only the operator's own (amended 2026-12-30);
- certification checks run in the sandbox.
