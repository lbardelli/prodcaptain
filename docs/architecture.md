# ProdCaptain — Architecture

This is the `architecture` contract document. It states what ProdCaptain is made of: its processes, components, interfaces and data, its approved technology set, its production requirements and its security requirements.

**Sources:**
- the [brief](brief.md) and the [journeys](journeys.md);
- the security baseline, in [Security](#security);
- the operator's decisions of 2026-12-14, cited as D*n* ([decisions](maintainers/decisions.md));
- the ADRs in [`docs/adr/`](adr/).

**Baseline.** **AR** is the Agent Runner fork at `v0.6.1` (`ce610f2`). Code citations such as `runner.go:725-754` refer to it.

## Overview

ProdCaptain runs its delivery method as local workflows, from shaping a project to a reviewed pull request. It has two parts:

- **`prodcaptain`, one Go binary.** It holds three things:
  - AR's workflow engine, copied in and trimmed ([ADR-001](adr/ADR-001-absorbed-engine.md));
  - the factory logic, as typed built-in steps ([ADR-004](adr/ADR-004-builtin-steps.md));
  - the workflows, skills and schemas, embedded as files.
- **A VS Code extension with no business logic.**

How it works:

- **Runs.** A run is a folder plus at most one process. `prodcaptain run` writes the run folder, then starts a detached driver. The driver executes steps until the run finishes, fails, or needs a person.
- **Waiting for a person.** When a run needs a person, the driver records why and exits. A CLI command records the person's input and starts the driver again.
- **No daemon.** There is no inter-process waiting, and no process waits for days. Closing VS Code cannot break a run ([ADR-002](adr/ADR-002-run-process-model.md)).
- **The extension only draws.** It runs `prodcaptain <command> --json` for every read and action, and keeps one read-only `prodcaptain watch --json` open for live updates, so every UI action is a CLI call ([ADR-006](adr/ADR-006-cli-json-api-and-watch.md)).
- **No backup.** Every external write is reconciled against git and GitHub before it happens, so a resume, a re-run or a new run never repeats one.

## Constraints

- **Platform** ([ADR-031](adr/ADR-031-linux-platform-support.md)). macOS 15 or later on Apple silicon (arm64), and Ubuntu 24.04 and Fedora 44 on amd64 and arm64, as a non-root user. The two distributions differ only in test setup and installation instructions. The operator's development and release machine stays an arm64 Mac ([ADR-010](adr/ADR-010-local-release-and-ssh-signing.md)).
  - **One binary per platform and architecture,** static (`CGO_ENABLED=0`), with no new required daemon, database or language runtime on Linux.
  - **OS-specific code** is limited to four concerns, each behind build constraints: process identity, terminal control, power management and check isolation ([Repository and package layout](#repository-and-package-layout)).
  - **Off Linux in this release:** a project's runtime and its test devices ([Project runtime and test devices](#project-runtime-and-test-devices)).
- **From the brief:**
  - one binary, Go only;
  - no daemon, database or required external runtime; a project's runtime and test devices are optional, and only its runs start and stop them ([ADR-024](adr/ADR-024-project-runtime-for-checks.md), [ADR-025](adr/ADR-025-mobile-test-devices.md));
  - an extension with no business logic;
  - Claude Code and Codex as the only agent CLIs;
  - exactly one approval gate.
- **Team.** One operator, delivering with agents. Every component must be debuggable from files on disk and the run's event log, and repairable with one CLI command.
- **Load.** One operator, a handful of projects, and a few runs at once, usually one per worktree. Agent turns and GitHub's write limits set the throughput, so nothing needs a queue, a cache or a database.
- **No recurring cost** (operator, 2026-12-14). ProdCaptain works on GitHub Free with a private repository, without the Apple Developer Program. No run, delivery or release needs a paid service.
  - Two GitHub features check and protect the repository on top of that ([ADR-026](adr/ADR-026-hosted-ci-and-protected-refs.md)):
    - hosted Actions runners check pull requests and published releases. In a private repository, their minutes count against the plan's included usage;
    - rulesets protect `main` and the `v*` tags. A private repository needs GitHub Pro for them.
  - It uses none of these:
    - environments or self-hosted Actions runners;
    - draft PRs or GitHub auto-merge;
    - Apple notarization.
- **Providers.**
  - Agents run on the operator's own Claude and ChatGPT subscriptions, each signed in through its CLI. API billing is refused unless the profile allows it.
  - Each provider can have up to three accounts, only the operator's own (operator, 2026-12-14, amended 2026-12-30). The providers' terms forbid sharing an account's login or making an account available to anyone else ([Anthropic consumer terms](https://www.anthropic.com/legal/consumer-terms) §2, [OpenAI terms of use](https://openai.com/policies/row-terms-of-use/)), so a provider can suspend an account someone other than its owner uses, and that risk falls on the owner. ProdCaptain never handles credentials: each owner signs in through the CLI's own login, and the user guide states the risk.
- **No throwaway code** (D11). All repository code and tooling is Go, except `vscode/`. There are no shell scripts and no `jq`, except three maintenance scripts that no binary, workflow, skill or check of ProdCaptain runs: `.github/protect.sh`, `.github/verify-release.sh`, which also uses `jq`, and `docs/maintainers/wiki-publish.sh` ([ADR-026](adr/ADR-026-hosted-ci-and-protected-refs.md)).

## Runtime model

There are four kinds of process. None is long-lived unless a run is active ([ADR-002](adr/ADR-002-run-process-model.md)).

| Process | Started by | Lifetime | Holds |
| --- | --- | --- | --- |
| `prodcaptain <command> [--json]` (CLI) | the operator, scripts or the extension | one command | nothing: it validates, writes files and starts a driver. It is also the extension's only API. |
| `prodcaptain watch --json` | the extension, one per VS Code window; the operator, for a live view | until its stdin closes or its parent dies | nothing: it only reads run folders, and accepts no requests |
| Run driver, `prodcaptain internal drive <run-dir> <state>` | `run`, `resume`, `approve`, `answer`, `rerun` | until the run completes, fails, is stopped, or needs a person | the run lock (`flock`); the worktree claim when the workflow edits files |
| Attach, `prodcaptain resume <run-id> --attach` | the operator in any terminal | one interactive step | the run lock, while the interactive agent runs in the foreground terminal |

Rules:

1. **Only a driver or an attach process executes steps.** Both take the run lock first (AR `runlock`). A free lock means nobody is executing the run.
2. **The driver is detached.** It is started with `SysProcAttr{Setsid: true}`, stdin `/dev/null`, and stdout and stderr in `<run>/driver.log`. Closing VS Code ends `watch`, never a driver.
3. **A run that needs a person parks, and the driver exits.**
   - The engine supports this already. A step that returns `OutcomeAborted` stays incomplete, `state.json` is written, `run_end` records `stopped`, and the lock is released. Resume re-runs that step (AR `runner.go:725-754`, `model/state.go:239-247`).
   - ProdCaptain adds a park record to `state.json`: `park{kind, step, reason, next, data}`. Its kinds:
     - `approval`: the contracts gate;
     - `form`: a journey-builder question, or an interactive step's question or proposal to finish in a run that asks in the box (ADR-019);
     - `terminal`: an interactive step, in a run that asks in a terminal;
     - `blocked`: a built-in step found a blocker;
     - `quota`: no account left.
4. **Person to command.** Each kind of input is a CLI command that records it, then starts the driver:
   - `approve`, for an approval;
   - `answer`, for a form question, an interactive step's question, or its proposal to finish;
   - `resume --attach`, for an interactive step in a terminal;
   - `resume`, for anything else.
5. **Stopping.** `prodcaptain stop` sends SIGTERM to the driver. The driver cancels its context, and the agent's process group gets SIGTERM, then SIGKILL after 3 s. The run records `stopped`. Once a run's end is recorded, its driver still holds the run lock while it stops what the run started, and `state.json` records it as ending (#82). `stop` then sends no signal, and waits up to 5 minutes, beside its own wait, for the driver to let the run go; it then reports how the run ended, or that the driver is still stopping what the run started.
6. **A crashed driver.** `state.json` still says `running`, but no lock is held, so the run shows as `interrupted`.
   - The driver records each agent child's process group and start time in `state.json`.
   - `stop` and `resume` kill an orphaned group only when that start time matches, so a reused PID is never killed.
   - **The start time is an opaque string, per OS** ([ADR-031](adr/ADR-031-linux-platform-support.md)): `kern.proc.pid`'s `P_starttime` on macOS; on Linux, `"<boot_id>:<start ticks>"`, from `/proc/<pid>/stat` field 22 and `/proc/sys/kernel/random/boot_id`, so an identity recorded before a reboot never matches. A group has ended when `kill(-pgid, 0)` returns ESRCH, or, on Linux, when no `/proc/*/stat` has that process group with a state other than `Z`.

The rules above hold on both platforms: the detached driver, the run lock, the process groups and SIGTERM then SIGKILL after 3 s are POSIX, and only process identity and wait handling have a Linux half.

## Components

### CLI (internal/app)

- **Responsibility.** Every operation is a command. The CLI is the only way to change state.
- **Interface.** Each command returns a JSON envelope `{"v":1, run_id?, result | error{kind, message, next?}}`. There is one Go function per command.
- **The extension's only API.** The CLI also builds the view models for Home, the sidebar, the status bar, Start a run, the run graph, Settings and doctor, the GitHub pickers and the terminal specs ([Extension interface](#extension-interface-cli-commands-and-watch)).
- **Platform guard** ([ADR-031](adr/ADR-031-linux-platform-support.md)). It accepts exactly `darwin/arm64`, `linux/amd64` and `linux/arm64`, and refuses every other platform with kind `unsupported_platform`, naming the platform it found: "prodcaptain runs on macOS on Apple silicon (darwin/arm64) and on Linux (amd64, arm64), not on <os>/<arch>". `doctor`'s `platform` check adds a warning for a Linux distribution other than Ubuntu 24.04 or Fedora 44, and a problem for running as root ([Doctor](#doctor-and-leak-check-internaldoctor)).
- **Failure.** Every input is validated before anything is written. A refusal names the next action.
- **Recovery.** Commands are idempotent. A second `approve` is a no-op, and `stop` on a stopped run reports its state.

### Run lifecycle and driver (internal/runs)

- **Responsibility:**
  - create the run folder, the snapshot and the pins;
  - start the detached driver, take the run lock and execute the engine;
  - write park records;
  - derive the status: `running` means the lock is held, and `interrupted` means `running` without a lock;
  - stop, resume, attach, re-run, re-run node and abandon;
  - `prodcaptain watch --json`, the read-only change stream ([Extension interface](#extension-interface-cli-commands-and-watch)).
- **Data.** `run.json`, `pins.json`, `state.json`, `events.jsonl`, `metrics.json`, `driver.log` and the `closed` marker ([Storage and data](#storage-and-data)).
- **Failure:**
  - SIGTERM cancels the context and stops the agent's process group, with SIGKILL after 3 s.
  - A crash leaves `state.json` at the last step boundary or the last flush inside a step.
- **Recovery:**
  - `resume` re-runs the incomplete step. Built-ins are idempotent. An agent step never reattaches to a conversation its interrupted attempt started (J5.3): it starts a new session, or continues the one the completed steps left.
  - `resume --from <node>` re-runs a read-only node only. That step, and every later step that reads its output, goes back to pending, through the engine's rewind (`exec/rewind.go`).
- **What the run starts** (#258, #259; [ADR-024](adr/ADR-024-project-runtime-for-checks.md), [ADR-025](adr/ADR-025-mobile-test-devices.md)). The driver records in `runtime.json` each VM, service, forwarded port and device it starts, with what identifies it and when it started. Whenever the driver exits, as the run completes, fails, parks or is stopped, it stops them, and only them. After a crash, `stop`, `resume` and `abandon` first stop what `runtime.json` records, matched by the VM's instance name, the device's ID and the start time, never anything else.
- **Recovering the worktree** (J5.10, #319). `prodcaptain recover <run>` serves a run that its checkout blocks: a worktree that isn't clean at preflight, or an issue's branch another checkout is on. It takes the worktree claim, or refuses, naming the live run that holds it. It saves each staged, unstaged and untracked change, ignored files left alone, in `recovered/<n>/` of the folder of the run that left them, when a claim or a run's record names one, and otherwise of the blocked run, with the list of paths; only once they are saved does it clean the checkout. A recovery stopped or run again finds what it saved, and saves nothing twice. A checkout on the issue's branch is named, live or stale: a live one is never detached, and a stale registration is removed only when it holds the issue's branch, its folder is gone and the operator confirmed it; no other registration is pruned. It then resumes the run, which keeps its ID; when the incomplete step can't go on safely, it says why and offers `rerun`. On a milestone run, the children stay serial, and the issues it completed stay as they are.

<!-- prodcaptain:later linked-checkouts -->
- **Linked checkouts** (#319). No delivery path creates a linked checkout (`git worktree add`), and none needs one for isolation. `develop-issue`, `review-pr`, `save-contracts`, `approve-contracts`, the setup runs and each child of a milestone run work in the profile's checkout, under its worktree claim. A milestone run's children use that checkout one at a time, so one checkout per serial milestone stays ([ADR-021](adr/ADR-021-unattended-milestone-runs.md) kept it over a second worktree per issue). The checks need none either: the check sandbox runs in the worktree, and a project's runtime keeps a copy of the worktree's files in its VM, which is not a git checkout ([ADR-024](adr/ADR-024-project-runtime-for-checks.md)). No agent integration asks for one: every agent step starts in the run's worktree.
- **Checkouts ProdCaptain doesn't own.** Two kinds can exist beside the profile's. The first is the disposable detached checkout that the `onboard-project` skill, run natively, has the operator create to research a pinned base commit; the operator removes it at that skill's step 9. The second is a checkout the operator or an agent CLI makes on its own, such as an agent tool's scratch worktree, which its maker removes. ProdCaptain never reuses either for a run, and never moves or prunes them. The one registration it removes is a stale registration on the run's issue branch whose folder is gone, through **Recover the worktree**, after the operator confirms it. It names a live checkout on that branch for the operator to move, and leaves a locked registration to the operator.
<!-- prodcaptain:end linked-checkouts -->

### Run folder and snapshot

See [ADR-003](adr/ADR-003-run-folder-and-snapshot.md). `prodcaptain run` creates `~/.prodcaptain/runs/<project>/<run-id>/` before anything runs:

1. **The snapshot.** It copies the embedded `workflows/`, `skills/` and `schemas/` into `snapshot/`, and writes `snapshot/manifest.json` with each file's sha256. The engine gets absolute paths into the snapshot.
2. **`run.json`,** written once:
   - the run ID, workflow and parameters;
   - the binary version and commit;
   - the project, worktree and parent run;
   - the creation time.
3. **`pins.json`,** from the merged settings and profile:
   - each role's provider, model and effort;
   - each provider's account order;
   - the loop budgets;
   - the CLI version, path and source;
   - the profile's sha256.

   Later changes are appended to `pins.json.changes[]`. Nothing is overwritten silently.

Resume always loads from `snapshot/`. Built-in steps are code, so they are versioned instead of snapshotted:

- **Versioned names.** Every built-in has a versioned name. A change to its inputs or captured outputs registers a new name: `deliver.commit` becomes `deliver.commit@2`. The old name stays registered while any supported release's workflows use it.
- **Compatibility test.** `testdata/snapshots/<version>/` keeps the workflow tree of every shipped release. A test runs `prevalidate` on each against the current registry, and fails when a supported snapshot no longer validates.
- **Support window.** The window starts with v1.0.0. A release drops a snapshot only by saying so in its changelog. Resuming a run whose snapshot was dropped reports "this run needs prodcaptain ≤ vX.Y; finish it with that version or abandon it".

### Engine (internal/engine)

See [ADR-001](adr/ADR-001-absorbed-engine.md).

- **What it does:**
  - loads and validates workflows from the snapshot, and interpolates them;
  - runs agent, interactive, loop, sub-workflow, group, `builtin` and `ui` steps;
  - repairs;
  - writes state durably (atomic and fsynced, through `stateio`);
  - emits events.
- **Outcomes and failure kinds.** A step ends as success, failed, aborted, exhausted or skipped. A failure is `step`, `infrastructure`, `quota` or `model_refused`: an agent whose CLI refused the role's model, which an optional adapter interface, `ModelRefusalClassifier(exit, stdout, stderr)`, finds in a failed turn that isn't quota. No `continue_on_failure`, `warn_on_failure` or `warn_on_quota` tolerates it, and no loop, replay or repair runs the step again on that model; the run fails with `prodcaptain resume <run> --role <role> --model <model>` as its next action (#93, P9).
- **Recovery.** `ResolveResumeStep` either re-runs the incomplete step or moves past it.
- **Independent of the interfaces** ([ADR-031](adr/ADR-031-linux-platform-support.md)). No package under `internal/engine` imports `internal/app` or anything in `vscode/`; outside itself, it imports only `internal/agentcli`, `internal/steps` and `internal/schema`. A test in `internal/content` reads the engine's import graph for the darwin and linux targets, so a later desktop interface can reuse the engine.

**Kept: only the code a journey runs.**

- **16 packages:** `model`, `loader`, `validate`, `prevalidate`, `runner`, `exec`, `session`, `flowctl`, `textfmt`, `stateio`, `runlock`, `audit`, `metrics`, `control` and `config`, plus AR's `cli` package, which becomes `internal/agentcli`. Several are trimmed inside (the Cut table below).
- **From 3 more:** `interactive`; `workflowcatalog`; and from `measurements`, only the record types `metrics` uses (`Record`, `Payload`, `Value` and `Cost`, in `contract.go`).
- **Reachability.** `deadcode` (`golang.org/x/tools/cmd/deadcode`, through go.mod's `tool` directive) runs on the absorbed tree before and after the cut, and Stage 1's PR records its output. A cut that it shows to be reachable is kept.
- **The notice.** AR's MIT notice stays in `internal/engine/NOTICE` and in each absorbed package's `doc.go` (D8).

**Cut.**

| AR code | How it is cut | Effect |
| --- | --- | --- |
| `agentcall`, the MCP go-sdk and `google/jsonschema-go` | Delete `exec/agent_call*.go` and the call-handler branches in `agent.go`. `validateTools` rejects `call_agent`. | Removes the MCP dependency tree |
| `intakeroute` and `discovery` | `isRouteEligible` returns false; delete route handling in `control` | AR's own methodology is gone |
| `externaluser` | Delete `exec/external_user.go` and its branch | — |
| `usersettings` | Replaced by a value carried in the run's pins | Permission mode and backend come from ProdCaptain settings |
| `measurements` canonicalization and validator ingestion | Keep the record types in `contract.go` that `metrics.json` uses. Delete `canonical.go`, the validator path in `contract.go` (`ValidateRecord`), `exec/validator_*.go` and `invocation-v1.schema.json`. | Removes `jsonschema-go` |
| `runs` | Delete. Only cut packages import it. Its status model (a held lock means active) is the design reference for `internal/runs`. | — |
| `pricing` and cost estimation | Delete `pricing`, `metrics/cost_estimation.go` and `CostEstimate` | The brief leaves pricing out |
| `audit` step evidence and summary | Delete `audit/stepevidence.go`, and `audit/summary.go` except `LatestRunCompleted`, which is re-implemented over `events.jsonl` | — |
| `config` layering | Delete `LoadWithProfile`, the YAML layer parsing and `enumerate_clis.go`. E11 builds `config` values from the pins; the types and `Resolve` stay. | One settings source |
| `engine`, the OpenSpec hook | Delete it and its references in `model`, `exec`, `prevalidate` and `runner` | No workflow declares `engine:` |
| Files for other platforms | Delete the Linux, Windows and unsupported-platform files in `interactive`, `runlock`, `stateio`, `audit`, `control` and `exec` | macOS arm64 only. Linux halves come back for process identity and terminal control (`interactive/identity_linux.go`, `terminal_linux.go`, `exec/process_exit_linux.go`), and `classifyWaitStatus` becomes portable ([ADR-031](adr/ADR-031-linux-platform-support.md)). Windows stays cut. |
| `exec/nested_metrics.go`, `exec/agent_deprecation.go` | Delete once `deadcode` confirms them unreachable | — |
| `workflows`, AR's built-in workflows | `IsRef` returns false; workflows load from the run snapshot | Tests that depend on them are rewritten against ProdCaptain fixtures or dropped |
| Shell and script steps, `skip_if: "sh:…"` | Removed from the model. `skip_if` and `break_if` take a capture expression (E12). | No shell in shipped workflows ([ADR-004](adr/ADR-004-builtin-steps.md)) |
| AR's private Codex runner home | Delete `prepareCodexRunnerHome`, `loadCodexSourceConfig`, `ensureCodexSharedState`, `linkCodexHomeEntries` and `inheritCodexHookTrust` (`cli/completion_plugin.go:84-408`), and `CodexAdapter.SpawnEnv`'s private-home branch (`cli/codex.go:100-129`) | A Codex child keeps the `CODEX_HOME` of its own environment. Kept, this code would run an interactive step for account 2 on account 1's sign-in. Interactive Codex steps get `notify` through `-c notify=…` on the command line, never through a file in `CODEX_HOME`. |
| The copilot, cursor and opencode adapters | Delete | — |
| `cmd/agent-runner` | Replaced by `internal/app` and `internal/runs` | — |

**Changes to the absorbed code.**

| # | Change | Where (AR paths) |
| --- | --- | --- |
| E1 | Add the `builtin:` step type, with a `with:` map | `model/step.go`, `prevalidate/pipeline.go`, `exec/dispatch.go`, new `exec/builtin.go` |
| E2 | Add park outcomes. A ProdCaptain `UIStepHandler` returns `Canceled` to park, and built-in, gate and form steps return a typed park. | `exec/ui.go`, `runner.go:725-754,882-906` |
| E3 | Add "stop after this leaf", so attach can run one nested interactive step | `runner.go:174-184,793-800` |
| E4 | Add a `quota` failure kind, and an optional adapter interface `QuotaClassifier(exit, stdout, stderr) (Quota, bool)` | `model/crash.go`, `cli/adapter.go`, `exec/agent.go` |
| E5 | Make the four hard-coded `~/.claude` and `~/.codex` paths honour `CLAUDE_CONFIG_DIR` and `CODEX_HOME` from the child's environment. These reads are the only ones the path guard allows inside a sign-in folder ([Agents, roles and accounts](#agents-roles-and-accounts)): Claude transcripts under `projects/`, Claude's `settings.json` for the interactive status line, and Codex rollouts under `sessions/`. | `cli/claude.go:404-420`, `cli/durability.go:322` and `:335`, `cli/codex.go:475-485`; the reads in `cli/durability.go:318-370`, `cli/claude_statusline.go:91-160` and `cli/codex_context.go:42-58` |
| E6 | Teach the Claude adapter to read `is_error`, `subtype`, `terminal_reason`, `api_error_status` and `rate_limit_event`, and add `--json-schema` for structured output | `cli/claude.go` |
| E7 | Write ProdCaptain's own `ProcessRunner`: context-aware, with process groups, per-step timeouts and signal handling in the driver | replaces `cmd/agent-runner/main.go` and `shutdown.go` |
| E8 | Turn the audit log into real JSONL `events.jsonl`: `{seq, ts, type, path[], data}`. Large prompts and responses move to files that events reference. | `audit/logger.go`, `exec/step_audit.go` |
| E9 | Hash the whole snapshot, not only the root file, and always load workflows from the snapshot | `runner.go:272-281,462`, `resume.go:208-213` |
| E10 | Set `ControlConfig.TempDir` to `/tmp` at its one construction site, and rename the folder prefix to `prodcaptain-`, so sockets live at `/tmp/prodcaptain-<uid>/<24 hex>.sock` whatever `TMPDIR`, `HOME` or `PRODCAPTAIN_HOME` hold (macOS's 104-byte socket path limit). The folder must be a real directory owned by the user, with mode 0700. Add `prodcaptain step complete`, `prodcaptain internal turn-committed` and `prodcaptain internal watchdog`. | `exec/agent.go:930-933`, `control/control.go:254-274`, `agent.go:820-855` |
| E11 | Role resolution builds AR `config` values from the run's pins, not from `~/.agent-runner/config.yaml` | `config/config.go` |
| E12 | Replace `sh:` conditions with a comparator. `skip_if` and `break_if` take AR's keywords (`previous_success`; `success`, `failure`), or a capture expression: `{{capture}} == literal`, `{{capture}} != literal`, or `{{capture}}` alone (true when not empty). A literal is a bare word or a double-quoted string. The loader parses the expression before interpolation, and rejects every other form. | `flowctl/flowctl.go`, `loader`, `prevalidate` |
| E13 | Add `prodcaptain internal statusline-record --report <path>`, which Claude's status line runs during an interactive step, to record its token usage | `cli/claude_statusline.go:175`; ported from AR `cmd/agent-runner/statusline_cmd.go` |

**AR's product strings are renamed at import:** the control variables become `PRODCAPTAIN_CONTROL_*`, `AGENT_RUNNER_EXECUTABLE` becomes `PRODCAPTAIN_EXECUTABLE`, and the completion prompt, the control hints and the socket folder prefix name ProdCaptain. `internal/engine/NOTICE` keeps AR's name, and the leak check skips it.

The kept code's tests come along and must keep passing. The cut code and its tests are deleted before any other test is adapted. They need `sh` and `git`, but no agent CLI, network or TTY.

### Built-in steps (internal/steps)

See [ADR-004](adr/ADR-004-builtin-steps.md).

- **Workflows are declarative YAML:** step order, conditions, loops with budgets, roles and sub-workflows. Every piece of logic is a Go function, registered under a versioned built-in name.
- **The interface.** Each built-in gets typed inputs (`with:`) and a context for cancellation, and returns a typed result:
  - The JSON result is written to `<run>/steps/<step-path>/output.json`.
  - Its scalar fields are captured as a flat `map[string]string`, which conditions read through the E12 comparator, for example `skip_if: "{{review.accepted_count}} == 0"`.
- **Outcomes:** `ok`, `failed{reason, next}` or `blocked{reason, next}`. `blocked` parks the run, with no gate.
- **A blocker is a park, never a skip.** A blocked contract or handoff is the `blocked` outcome of the built-in that checks it (`contract.check`, `handoff.validate`). No condition reads a blocker.
- **Where built-ins live.** Each built-in is registered by the package that owns its logic: mostly `internal/factory/<concern>`, and also `internal/profile`, `internal/journeys` and `internal/doctor` (`preflight.run`). `internal/steps` holds only the registry types (`Outcome`, `Result`, `Func`, `Register`), and imports none of those packages. `internal/app` calls each package's `Register` at start.
- **Idempotence.** An incomplete built-in re-runs on resume, so every built-in is idempotent. External writes reconcile first ([Restart and recovery](#restart-and-recovery)).

| Family | Built-ins |
| --- | --- |
| profile | `profile.init`, `profile.activate`, `profile.verify` |
| preflight | `preflight.run` |
| claim | `claim.take`, `claim.release` |
| pin | `pin.verify` |
| fetch | `fetch.issue`, `fetch.pr` |
| prompt | `prompt.compose`: the FACTORY CONTRACT block and inlined references; `prompt.compose@2` also takes `commands_of`, with which a read-only block lists the commands an edit role's step will grant (#68) |
| criteria | `criteria.commands`: records, before the implementation, each acceptance criterion the read-only step `with.from` found to need a command the implementer can't execute, reading its answer only when that step's last end in `events.jsonl` is a success; warns of them in its ok outcome, and never stops the run (#68) |
| guard | `guard.no_git_moves`, `guard.scope` |
| handoff | `handoff.validate`; with `rerun: "true"`, a blocked handoff parks the run so that resume runs its agent step again from its prompt (#182); a done implementation's record also lists, as not confirmed, each criterion `criteria.commands` recorded (#68) |
| contract | `contract.roles`, `contract.check`, `contract.manifest`, `contract.require_manifest`, `contract.require_on_base`, `contract.continue`, `contract.merge` |
| checks | `checks.run`, `checks.require`, and `checks.confirm`, a park step (#198) |
| deliver | `deliver.branch`, and `deliver.branch@2` (its `carry` a JSON array, and `only`; #242), `deliver.commit`, and `deliver.commit@2` (which checks its tree against `carry` and `only`; #242), `deliver.push`, `deliver.pr`, and `deliver.pr@2` (which checks that check again against origin's base, and that origin's branch is at the commit the run pushed, before it creates or reuses the pull request, then reads the pull request back from GitHub to confirm it shows that comparison; a refusal's next action undoes the save's commit, keeping its files, and runs the save again; #242), and `deliver.description` (#326: it brings ProdCaptain's block of the pull request's description into agreement with the review cycle's fix rounds' handoffs, their `review.description`, proof, criteria not confirmed and evidence, and the findings left as criteria not confirmed, naming the issue as `Part of #<n>` then; nothing outside the block is written, nothing unchanged is written again, and the description as GitHub then has it is recorded for the verifier). The review cycle has no step of its own for it: `deliver.commit` with `pr`, a fix round, does it for that round, and `comment.post` in a run with a review cycle does it before it posts, so the readiness comment follows the findings left as criteria. That `deliver.commit` commits nothing when the round changed no file: HEAD, still certified, is its commit, with the result `unchanged` |
| comment | `comment.post` |
| gate | `gate.contracts`, a park step |
| review | `review.select`, `review.prompt`, `review.next`, `review.readiness`, `review.summary`; `review.prompt@2` also captures `note`, what the fix step is told of the criteria recorded before the implementation (#68) |
| publish | `publish.structure` (creates the labels, milestones and Project Status option publication needs, only adding; #184), `publish.prefetch`, `publish.validate`, `publish.issues`, `publish.place` |
| intake, design, inception, onboarding | `intake.*`, `design.*`, `inception.apply`, `onboarding.*` (`onboarding.contracts` applies the contract setup the assessment records; `onboarding.save@2` captures `carry` as a JSON array, and `files`; #242) |
| milestone | `milestone.awake`, `milestone.issues`, `milestone.report`, `milestone.round`, `milestone.round_save`, `milestone.round_merge`, `milestone.next`, `milestone.deliver`, `milestone.merge` |
| journeys | `journeys.turn_input`, `journeys.render`, `journeys.write` |
| form | `form.ask`, a park step |

**Writes to GitHub and git.** Only these built-ins call git write commands or `gh` writes:

- `deliver.*`, `comment.post` and `publish.*`, `publish.structure` included, in plan-to-issues and onboarding, and `deliver.*` in `save-contracts`, which an operator starts from a completed setup run (#191);
- `publish.structure` and `publish.issues` in `doc-triage` and `audit-tests`, which edit no file of the worktree: `publish.structure` only adds the labels and milestones the run needs. In `doc-triage`, `publish.issues` opens the run's issues and writes each one's `## Dependencies` section where it differs, an issue reused by its marker included; in `audit-tests`, it opens an issue for each actionable finding, or updates the open one found by its marker;
- `inception.apply`;
- `milestone.merge`, and `milestone.deliver`, which only cleans the worktree between issues, after saving what it holds ([Milestone runs](#factory-core-internalfactory));
- in a milestone run's round (J3b.8), `deliver.*`, for its one pull request, `milestone.round_merge`, which merges it only after the operator's approval at the gate, and `milestone.round`, which creates or reuses the milestone's release-candidate branch, records it in the milestone's description, and puts the clean worktree at its head (J3b.9);
- in `promote-milestone` (J3b.11), `milestone.promote`, for the promotion pull request, which it opens, reuses or describes again, and `milestone.promoted`, which closes the promoted issues, each with a comment;
- `contract.merge`, only after the operator's approval at the gate (J3b.7).

**Secret scan.** `deliver.commit` always requires the `secret-scan` check through `checks.require`, with no condition (D13). In `save-contracts` it is the only check run and required (#198): that commit holds only the documents the setup run recorded, and a new project's checks can't pass before its code exists. No other workflow can leave out a required check. The operator accepts a false positive in `.secret-scan-allow`, committed at the repository's root, one entry per line of a file, by its SHA-256 and path (#316). A run takes that list from the commit its branch started from on the base branch, so an agent can't accept its own hit. A hit spends no check repair, whether or not that commit already held it: `checks.run` parks the run as `blocked` at **Review secret-scan findings** (J3.11, #322), before any other check runs, with each finding's path and line, never its value. That holds in every workflow that runs it, `review-pr` included, whose remediations commit. `prodcaptain secret-scan review <run> <path>:<line> threat|false-positive` records the operator's decision in the run folder's `secret-review.json`, with the line's sha256, so a changed line is reviewed again; **False positive** also gives the entry to merge into origin's base branch through a pull request of its own, and writes nothing in the run's worktree, so neither `guard.scope` nor the run's commits see it; the finding stays pending until origin's base branch holds the entry. `resume` runs `checks.run` again, which scans the worktree's tree again: once the operator decided a finding of the run a false positive, with the list of origin's base branch as it is then, fetched, never one from the run's own branch; and goes on only when the scan passes. A scan that passes clears the review's findings.

**Check sandbox** ([ADR-014](adr/ADR-014-sandboxed-certification-checks.md)):

- **`prodcaptain check <id>`**, with `prodcaptain task <id>` and `prodcaptain exec -- <command>`, are the commands an implementing agent may call during an edit step, Claude and Codex alike, through the run's check service ([Agents, roles and accounts](#agents-roles-and-accounts)). A check or task runs under the check sandbox's seatbelt profile, or in the project's VM when it is marked `runtime`, and `exec` always runs in the VM ([Project runtime and test devices](#project-runtime-and-test-devices)). Their records are not delivery evidence.
- **Two mechanisms, one set of boundaries.** On macOS, the check sandbox is the seatbelt (`/usr/bin/sandbox-exec` with ProdCaptain's profile). On Linux, it is namespaces `prodcaptain` sets up itself ([ADR-032](adr/ADR-032-linux-check-sandbox.md), below). Everything this section says of "the profile" holds for both.
- **Certification checks** (`checks.run`, keyed by the candidate tree's SHA) run under the same profile, with three differences:
  - `HOME` is `~/.prodcaptain/checkhome/<project>/`;
  - `PATH` and toolchain folders are readable, and credential paths are always denied;
  - network is denied unless the profile marks the check `network: true`.

  A check that fails with a network error in the sandbox gets the next action "this check may need `network: true`".
- **Runtime checks** ([ADR-024](adr/ADR-024-project-runtime-for-checks.md)). A check marked `runtime` runs in the project's VM, certification included, after its setup tasks. Every other rule of this section holds for it: it is certification only when the factory runs it, and a missing or failed one is never a pass.
- **The boundaries.** The profile allows writes inside the worktree. It denies:
  - writes outside the worktree;
  - writes to `.git`;
  - reads of `~/.config/gh` and of other files in the home folder;
  - network;
  - Keychain lookups on macOS, and on Linux the D-Bus session bus, where the Secret Service keyring is reached, with every other socket under `/run`.
- **The Linux check sandbox** ([ADR-032](adr/ADR-032-linux-check-sandbox.md)). `checks.Runner` starts `prodcaptain internal sandbox-init` in new user, mount, PID and IPC namespaces, and a new network namespace unless the check has `network: true`, with the spec on a pipe, never on the command line. Before the check runs:
  1. the host's `/` is bound read-only, recursively (`mount_setattr`); reads stay allowed by default, as with the seatbelt;
  2. empty `tmpfs` mounts hide the operator's home folder, `/run`, `/tmp`, `/var/tmp`, `/dev/shm`, each credential path outside the home folder (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `<prodcaptain home>/accounts`) and the run-state folder;
  3. the worktree, the check home, the private temp and the spec's writable folders are bound back read-write, and the `PATH` tool folders read-only, with `/run/systemd/resolve` read-only for a `network: true` check. A credential path is never bound back, even under a `PATH` parent;
  4. the git paths are bound read-only, or hidden with an empty `tmpfs` for agent checks;
  5. a new `proc` for the PID namespace and a minimal `/dev`, then `pivot_root` and `chdir` to the worktree;
  6. `PR_SET_NO_NEW_PRIVS`, and, when the kernel has Landlock ABI 6 or later, a ruleset that scopes abstract unix sockets and signals;
  7. the check runs as `/bin/sh -c`, as the operator's own uid with no capabilities, in a nested user namespace that can't undo the mounts.

  `sandbox-init` is PID 1 of its namespace: it forwards SIGTERM, reaps every process and exits with the check's status, and the kernel ends every process left when it exits. Without `network: true`, the network namespace has only a loopback that stays down, so no IP connection is possible, localhost included. With it, the host's network is used: path-named sockets stay hidden, and abstract sockets are scoped by Landlock at ABI 6 or later; below that, `doctor` and run start warn, naming the kernel and the ABI, and never refuse (*operator*, 2026-12-31). The environment allowlist is the same; `xcrun_db` is set on macOS only.
- **Apple's tools.** Apple's `git`, `make`, `python3` and compilers in `/usr/bin` are found through `xcrun`, which caches each lookup in the operator's temporary folder. A check can't write that folder, and each of these tools would print an error on the check's stderr (#249). So a check's environment sets `xcrun_db`, the path of that cache, to a file in the check home. The boundaries stay as they are.
- **Gradle.** Java takes the user's home from the account, not from `HOME`, so Gradle would use the operator's `~/.gradle`, which a check can't write. A check's environment sets `GRADLE_USER_HOME` to `.gradle` in the check home, and `GRADLE_OPTS` to turn off its daemon, which would outlive the check. The boundaries stay as they are.
- **Self-test.** `doctor`, and the start of every editing run, probe these boundaries, through one check in the shared registry ([Doctor](#doctor-and-leak-check-internaldoctor)). A failed probe refuses the run with a next action. For a project with a runtime, the runtime probe also runs before the run first uses the VM, and a failed one refuses the runtime.
  - **On Linux** the self-test keeps the six boundaries, with `~/.claude/.credentials.json` as the planted credential (spelled in parts in Go, for P5's lint test) and `prodcaptain internal sandbox-probe` in place of `nc` for the network. It adds three: a connection to the real `$XDG_RUNTIME_DIR/bus` and to a planted bus socket, a read through `/proc/1/root` and `/proc/<parent>/root`, and, at Landlock ABI 6 or later, a connection to a planted abstract socket. Each must be refused. It judges the probe helper's structured result, not macOS's "Operation not permitted" text.
  - **No fallback.** A probe that fails gives `ErrSandboxUnavailable`, and the run parks with the fix. A check never runs outside the sandbox, on either platform.
- **Nesting.** The seatbelt can't nest. A test that calls `sandbox-exec` itself first probes it with a trivial profile, and skips when the probe fails. The release tool runs the full set unsandboxed, on merged code only. User namespaces nest, so on Linux the sandbox's own tests run inside the check sandbox.

### Agents, roles and accounts

Packages: `internal/agentcli` and `internal/accounts`. See [ADR-008](adr/ADR-008-accounts-and-quota.md) and [ADR-015](adr/ADR-015-install-cli.md).

**Roles.**

- **The roles:** implementer, designer, reviewer, challenger, verifier and drafter.
- **Resolution.** For each role, the provider, model and effort resolve field by field: run override, then profile, then user settings, then the built-in default.
- **Defaults.** Codex reviews, and Claude does everything else.
- **Independence.** `modelFamily` and the independence record are ported unchanged.
- **One transport.** Every role runs as an engine agent step through the absorbed adapters.

| Role class | Claude Code | Codex |
| --- | --- | --- |
| Read-only (reviewer, challenger, verifier, drafter) | `-p --output-format stream-json --verbose --permission-mode dontAsk --permission-prompts none --tools Read,Grep,Glob --disallowedTools "mcp__*" --strict-mcp-config --setting-sources user --settings '{"disableAllHooks":true,"permissions":{"deny":[<credential and account paths>]}}' --json-schema <schema> --no-session-persistence`. The run fails closed unless `system/init.tools` lists exactly `Read`, `Grep` and `Glob`. | `exec --json --ephemeral --output-schema <file> -o <file> -C <worktree> -c default_permissions=<prodcaptain read-only profile> -c web_search="disabled" -c approval_policy="never"`, with no `--sandbox` flag (with it, Codex ignores permission profiles) |
| Edit (implementer, designer when writing) | AR's headless arguments, `acceptEdits`, the session started with `--session-id`. The agent may run `prodcaptain check <id>`, `task <id>` and `exec`, which the run's check service runs (below). | AR's `exec` arguments, with ProdCaptain's permission profile: the workspace's writes, and no reads of the credential paths (below). The agent may run the same commands: the service runs them outside Codex's sandbox, so the seatbelt never nests in it. |
| Interactive (interviews, planning), in a terminal | AR's interactive arguments, the Stop hook `prodcaptain internal turn-committed`, `--allowedTools Bash(prodcaptain step complete*)`, and the `PostToolUse` hook `prodcaptain internal ask-hook post` on `AskUserQuestion` | AR's interactive arguments, with `-c notify=…` |
| Interactive, in the box (ADR-019) | the edit arguments, `-p` and `acceptEdits` on every turn, the `PreToolUse` hook `prodcaptain internal ask-hook pre` on `AskUserQuestion`, and `prodcaptain internal permission-host` as MCP server and `--permission-prompt-tool`, which denies every prompt; a reply continues the session with `--resume` | the edit `exec` arguments; the prompt asks it to end its turn with its questions between `<prodcaptain-questions>` tags; a reply continues it with `exec resume` |

**The check service** (#258, [ADR-024](adr/ADR-024-project-runtime-for-checks.md)). An agent never starts a check, a task or a device operation itself; it asks the run:

- **Where.** The driver, or the attach process, serves it on a socket of its own, apart from the run's control socket: `/tmp/prodcaptain-<uid>/<24hex>.check.sock`, mode 0600, named from the run folder's path, as Codex's permission profile allows one socket alone. An edit step's agent gets `PRODCAPTAIN_CHECK_SOCKET`, the run's ID in `PRODCAPTAIN_CHECK_RUN`, the step in `PRODCAPTAIN_CHECK_STEP`, and the token of the step that is running in `PRODCAPTAIN_CHECK_TOKEN`.
- **What it accepts.** `prodcaptain check <id>`, `prodcaptain task <id>`, `prodcaptain exec -- <command>` and `prodcaptain device <ios|android> <operation>`, only from the edit step that is running, or from a certification check the run is running, each with its own token. A request from another step or run, or after the step ended, is refused and recorded. The IDs are the profile's checks and tasks.
- **What it returns.** The command's output, as it comes, and its exit status. An agent's records go to the run's `agent-checks/`, and are never evidence.
- **The same path for both providers,** in implementation, check repair and review fixes. The seatbelt never nests inside Codex's sandbox: the service runs the command outside it.

<!-- prodcaptain:later check-service-reach -->
From the proof on 2026-12-28 ([ADR-024](adr/ADR-024-project-runtime-for-checks.md#proof)):

- **Claude** runs its Bash commands outside any sandbox of its own, so it reaches the socket with only the permission rule for each `prodcaptain` command, such as `--allowedTools "Bash(<prodcaptain> check:*)"`.
- **Codex** reaches it with `--enable network_proxy` and a permission profile, never `--sandbox`: `permissions.<name>={extends=":workspace",filesystem={"<credential path>"="deny",…},network={enabled=true,mode="limited",unix_sockets={"<socket>"="allow"},domains={}}}`, `default_permissions="<name>"` and `approval_policy="never"`. `<socket>` is the resolved path (`/private/tmp/…`, not `/tmp/…`). Only that socket is reachable: another socket, the internet and the Mac's own ports are refused.
- **Never without `network_proxy`.** The same profile without that feature opens every socket and the whole internet. A probe tries it, with the pinned Codex's `codex sandbox`, before a Codex edit step is given the service: it must reach the socket, and be refused another socket, a port on the Mac and a denied file. A failed probe refuses the step.
<!-- prodcaptain:end check-service-reach -->

**The check service on Linux** ([ADR-031](adr/ADR-031-linux-platform-support.md), [ADR-032](adr/ADR-032-linux-check-sandbox.md)). The socket is the same, `/tmp/prodcaptain-<uid>/<24hex>.check.sock`, and the resolved path Codex's profile names is `/tmp/…`. The proof above was made on macOS only: on Linux, the same probe runs before a Codex edit step is given the service, with one more target, the real D-Bus session bus when one exists, which must be refused. A failed probe refuses the step and names Claude, as on macOS. Codex's read-only roles fail closed when Codex's own sandbox can't start, and `doctor` checks it (`tool.codex.sandbox`).

**Read-only enforcement:**

- **Detecting writes.** HEAD, and the sha256 of `git status --porcelain=v1 -z --untracked-files=all`, are compared before and after each read-only step. A difference is `permission_violation`, and the step fails; so does a worktree whose state can't be read after the step, as no write is then ruled out, and a Claude session whose stream lists a tool besides the read-only ones, whether its turn succeeded or failed. No `continue_on_failure`, `warn_on_failure` or `warn_on_quota` makes that failure a warning, no loop's `break_if` ends the loop on it, and no repair cycle replays past it: the run never goes on past a read-only step's write (#68).
- **Codex reads.** Codex's sandbox restricts writes, not reads. ProdCaptain's permission profiles, of the read-only roles and of the edit steps, therefore deny `~/.ssh`, `~/.config/gh`, `~/.config/git/credentials`, `~/.gitconfig`, `~/.git-credentials`, `~/.netrc` and every account's sign-in folder, and also the Linux keyring stores `~/.local/share/keyrings`, `~/.local/share/kwalletd` and `~/.password-store`, and `$XDG_RUNTIME_DIR` (`/run/user/<uid>`, the session bus and keyring sockets). On Linux, Claude Code keeps its sign-in in `.credentials.json` inside its config folder, which the sign-in folder covers as a whole; `gh` keeps its token in the Secret Service or `~/.config/gh/hosts.yml`, both already covered. An edit step's commands get `GIT_CONFIG_GLOBAL=/dev/null`, as git stops when it can't read `~/.gitconfig`.

**Environment cleanup.** Every agent child's environment drops these variables before launch:

- `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_*` and `ANTHROPIC_PROFILE`;
- `OPENAI_API_KEY`, `CODEX_API_KEY`, `CODEX_ACCESS_TOKEN` and `CODEX_SQLITE_HOME`;
- `GH_TOKEN` and `GITHUB_TOKEN`;
- the `CLAUDECODE` and `CLAUDE_CODE_*` session markers.

The API-billing variables are kept only when `billing.allow_api_billing` is set and the launch passes the billing check.

**Billing check before every launch.** The provider must report a subscription sign-in:

- **Claude:** `claude auth status` with `authMethod` `claude.ai`.
- **Codex:** `codex login status` exits 0 with "Logged in using ChatGPT".

**Accounts.** Each provider can have up to three accounts, stored in `config.json` as `{provider, n, label, dir, billing, order}`. Tokens are never stored.

- **Account 1** is the CLI's default sign-in. For it, `CLAUDE_CONFIG_DIR` and `CODEX_HOME` stay unset: setting `CLAUDE_CONFIG_DIR=~/.claude` explicitly selects a different Keychain entry. They stay unset on Linux too.
- **Accounts 2 and 3** use `~/.prodcaptain/accounts/<provider>/<n>/`, set as `CLAUDE_CONFIG_DIR` or `CODEX_HOME`. ProdCaptain creates the folder empty.
- **Sign-in.** `prodcaptain account login <provider> <n>` runs the CLI's own login (`claude auth login` or `codex login`) under that variable, in a terminal.
- **Status.** `prodcaptain account status` runs `claude auth status` or `codex login status` under the same variable.
- **The path guard.** ProdCaptain never reads, copies or stores tokens. A path guard in `internal/accounts` fails any ProdCaptain access under a sign-in folder, except the three reads E5 names. It covers Claude Code's Linux sign-in file as part of its folder, so no Go code names that file. One command is the exception (#80, [ADR-013](adr/ADR-013-native-skill-distribution.md)): `prodcaptain skills link` may create `<sign-in folder>/skills`, and the sign-in folder itself when it is missing, read the links there, and link each skill to `~/.prodcaptain/skills/current/<name>`. Its sign-in folders are `~/.claude` and `${CODEX_HOME:-~/.codex}`. Nothing else under a sign-in folder.
- **One account until qualified.** A provider whose pinned CLI can't keep each account's sign-in separate, or can't tell quota errors apart from other failures, stays at one account until a pinned version can. ADR-008's spike decides this for each provider. On Linux, a provider stays at one account until the spike has run on its Linux build ([ADR-031](adr/ADR-031-linux-platform-support.md)).

**Quota.** ProdCaptain switches accounts only on a structured quota signal. When the only signal is message text, the run stops with `quota` and never switches.

| Provider | Structured signal that switches account | Text-only match that stops (`quota`, never a switch) | Never quota |
| --- | --- | --- | --- |
| Claude Code | `rate_limit_event` with `rate_limit_info.status == "rejected"` (`resetsAt` in Unix seconds), or `result` with `api_error_status == 429` and `api_error == "usage_limit_reached"` | Exit 1 with no `result`, and "hit your … limit" text on stdout or stderr | `overloaded`, `server_error`, `authentication_failed`, temporary throttling |
| Codex | After a text match, a `codex app-server` probe under the failing account's `CODEX_HOME` (`initialize`, then `account/rateLimits/read` with `excludeResetCreditDetails: true`). The quota is confirmed when `ordinaryUsageAllowed == false` or `rateLimits.rateLimitReachedType` is set. The reset time is the latest `resetsAt` among windows at or above 100 %. | A text match the probe can't confirm: `ordinaryUsageAllowed` is null, the probe fails, or it returns `usageUnavailable`. The text match is `turn.failed` with exit 1, and "hit your usage limit", "out of credits" or "spend cap" anywhere in the message, case-insensitive, with any apostrophe. | "exceeded retry limit … 429", "at capacity", "high demand", 401 and refresh failures, "Not logged in", non-final `error` lines |

**A switch:**

1. The account is marked exhausted until its reset time in `~/.prodcaptain/state/quota.json`, under a `flock`, shared across runs.
2. The next available account of the same provider is picked, in the pinned order.
3. The step restarts in a new session, with the same model and effort.
   - A read-only step starts over.
   - An edit step continues from its partial edits, with a note.
   - The switch is written to `pins.json.changes[]` and `events.jsonl`, and the node shows it.
4. With no account left, the run parks with `quota{resets_at}`.

ProdCaptain never resumes a session started by another account.

**Pinned CLI versions** ([ADR-015](adr/ADR-015-install-cli.md)):

- **The pins.** `internal/agentcli/pins.go` names one tested version of each CLI, the same on every platform, with one vendor artifact per platform (`darwin-arm64`, `linux-amd64`, `linux-arm64`), each with its sha256, size cap and required files ([ADR-031](adr/ADR-031-linux-platform-support.md)):
  - for Claude, the `darwin-arm64/claude` binary, and the glibc builds under the manifest's `linux-x64` and `linux-arm64` keys;
  - for Codex, `codex-package-aarch64-apple-darwin.tar.gz`, and the Linux musl packages for `x86_64` and `aarch64`.

  The Linux artifact names are confirmed against the vendors' releases when the pin is recorded. The minimum `gh` version is `MinGHVersion` in `internal/doctor`.
- **The models of each pin** ([ADR-016](adr/ADR-016-model-list-seed.md)). Each pin also lists the models its version offers: each model's ID, label, the efforts it supports and its model family. The list is data in `pins.go`, recorded with the pin, and it alone drives the settings, the efforts and the families. Only the `models` check (#93) asks a CLI: it reads the models Codex offers an account, with `codex debug models`, to refuse a run whose Codex role's model isn't offered, and a list it can't read refuses nothing.
  - **Claude Code:** both the aliases, such as `opus` and `sonnet`, and the full model names.
  - **Codex:** the models of the pinned version's catalog, except those it hides.
  - **Efforts:** only the ones ProdCaptain accepts, `low`, `medium`, `high` and `xhigh`.
  - **Family:** the one review independence decides from the model's ID.

  These lists seed the user settings' model lists ([Settings and profiles](#settings-and-profiles-internalprofile)).
- **Which executable runs,** in this order:
  1. `PRODCAPTAIN_CLAUDE` or `PRODCAPTAIN_CODEX`, for test stubs;
  2. ProdCaptain's own copy of the pinned version, in `~/.prodcaptain/cli/<provider>/<version>/`;
  3. a `claude` or `codex` on `PATH` that reports the pinned version. The VS Code OpenAI extension's copy is not searched;
  4. any other version, with a `doctor` warning. On that version, a quota signal only stops the run and never switches accounts.
- **What the run records.** The run records the version, the path and the source in `pins.json`. When it found no CLI for a provider one of its roles uses, a resume records the one installed since. A CLI that is recorded never changes.
- **Fixtures.** Quota and output fixtures for each version live in `internal/agentcli/testdata/<provider>/<version>/`.
- **No updates.** Every agent child launches with `DISABLE_UPDATES=1` (Claude) or `-c check_for_update_on_startup=false` (Codex).
- **Newer releases (SEC-2).** The check `cli.newer_release` compares each pin with the vendor's newest release, at most once a day. Claude's newest is `https://downloads.claude.ai/claude-code-releases/latest`, and Codex's is `gh api repos/openai/codex/releases/latest`.
  - `~/.prodcaptain/state/cli-releases.json` keeps the result and when it was checked.
  - `doctor`, Home and the start of every run show a newer version as a warning, naming both versions, and a run records it in `events.jsonl`. It is never a refusal.
  - On Home the operator can dismiss the warning, with `prodcaptain dismiss newer-release <key>`. The key is 16 hex digits of the sha256 of the warning's words, and `~/.prodcaptain/state/dismissed.json` keeps it. Home doesn't show that warning again until its words change: a newer release, or a check that can't reach a vendor. `doctor` and run start still give it.
  - A failed check gives a "couldn't check" warning, and the run starts.
  - The fix action is the release step that records a new pin.
- **Codex's `PATH`.** A Codex child gets its copy's `bin/` and `codex-path/` at the front of `PATH`.
- **Timeouts.** A timeout (`timeouts.agent_s`, default 1800) stops the agent's process group.

### Project runtime and test devices

See [ADR-024](adr/ADR-024-project-runtime-for-checks.md) and [ADR-025](adr/ADR-025-mobile-test-devices.md). Both are optional: a profile with no `runtime` and no mobile check runs exactly as before.

**macOS only in this release** ([ADR-031](adr/ADR-031-linux-platform-support.md)). On Linux, `lima.Find` and `devices.Find` return `ErrUnavailableOnLinux` before any exec, and `profile runtime` and `profile devices` refuse, each with the reason "not available on Linux in this release". `doctor` reports a profile that configures them as a problem with that reason, and "run this project's runtime and mobile checks on macOS" as the fix. A required runtime or mobile check on Linux can't run, so it blocks certification with that reason, as any check that can't run: it is never a pass, and no Linux run starts `limactl`, `xcrun`, `emulator` or `adb`. ProdCaptain's own Linux suite on the Mac uses the runtime there ([Checks](#checks)).

**The runtime** (#258):

- **One VM per project.** A profile's `runtime` (`lima`) gives the project a dedicated Linux VM, `prodcaptain-<project>`, under `LIMA_HOME=~/.prodcaptain/lima/`, so the operator's own Lima instances and Docker Desktop are never touched. Docker Engine runs inside the VM, and the run's containers run on it.
- **When it runs.** The run starts the VM when a check, task or `exec` command first needs it, reuses it for the rest of the run, and stops it, with every service it started, whenever the driver exits. Its disk, with the image cache, stays between runs. The worktree claim makes the run that edits the worktree the VM's only user. A milestone run lends its claim to each child, never its VM: before `milestone.deliver` drives a child, it stops what the milestone run started itself in the VM, with its services and forwards, and on its test devices, as its `runtime.json` and `devices.json` record them, such as with the round's checks (#82). The child starts them again as its own when a check needs them, and its driver stops them when it exits. Whenever the child isn't running, before the step drives it or acts on its outcome, an outcome recorded earlier included, it also stops what the child's records still hold, as when the child driver's own cleanup failed, so no later child meets them. Before it goes on with an issue, it does the same for the children of the ledger's other issues whose folders still record something, so what one left after its outcome was recorded never reaches the next. It reads each child's status and does this cleanup under that child's run lock (`runs.Idle`), so no driver of the child starts meanwhile; a child a driver runs is left as it is, and the step fails with the wait for it. A driver holds its run's lock until it has ended its check service and stopped what its run started, after the run's end is recorded, so that cleanup never meets a driver still stopping them. A cleanup that fails fails the step, with the child's run left as it is and the resume that tries again. A Stop ends the step at once: what the cleanup didn't stop stays recorded, and the driver's exit stops the milestone run's own.
- **What the guest sees.** The worktree's files, without `.git`, at the worktree's path, writable, and the guest's own disk. Never the operator's home, credentials, Docker socket, git metadata or other worktrees. Service ports stay inside the guest, unless a mobile check needs them on the Mac (below). The guest reaches the internet only when the runtime has `network` on, as to pull images; an image that can't be pulled gets the next action "this runtime may need `--network`".
- **Tasks.** A task is an operation the operator registers, with an ID, a command and a timeout, such as a database reset. A task or check marked `runtime` runs in the guest; any other runs under the seatbelt. A task marked `service` keeps running, such as a database or Metro, until the run stops it. `exec` runs a one-off command in the guest, to build, test or diagnose; a project with no runtime refuses it.
- **Clean state for certification.** A runtime check names its setup tasks (`setup`), such as the database reset. Certification always runs them first, on the candidate tree, whatever the agent did with the services.
- **The probe.** Before the run first uses the VM, a probe, from a command in the guest and from a container, checks that neither can read the operator's home, credentials or `.git`, nor reach the Mac's other services or, unless allowed, the internet, and that both reach the run's own services. A failed probe refuses the runtime with a next action. `doctor` runs it for each project with a runtime.

<!-- prodcaptain:later runtime-isolation -->
From the proof on 2026-12-28 ([ADR-024](adr/ADR-024-project-runtime-for-checks.md#proof); the VM's full settings are in `internal/lima/template.go`):

- **The worktree** is copied in, never mounted (`mounts: []`): before each command, the run sends the worktree's files, without `.git`, to the same path in the guest, and removes there what the worktree no longer has. What an agent's check, task or `exec` command writes in the guest stays there for the agent's next command. Before each certification run of a runtime check, before its setup tasks, the run first clears from the guest's copy every file and folder the worktree didn't send, so the setup tasks and the check run on the candidate tree alone. The run copies out only a check's artifacts.
- **Two users in the guest.** The run uses Lima's own user, which has root. Checks, tasks, `exec` and the containers run as `runner`, with no `sudo`, on a rootless Docker Engine, so even a privileged container can't change the firewall or read the guest's root files.
- **Network.** An nftables table in the guest, which only root can change, filters what `runner` and its containers send. The Mac (`192.168.5.2`), private and link-local addresses are always refused; the internet and DNS are allowed only with `network` on. With it off, DNS is refused for every guest user, as the guest's resolver runs as another user than `runner`. Traffic is refused with `reject`, never dropped, so a connection fails at once; a name lookup can still take a few seconds.
- **Ports.** Lima's automatic port forwarding is off (one `ignore: true` rule for every port), so no guest port opens on the Mac unless the run forwards it.
- **Versions.** Ubuntu 26.04 (Lima's `ubuntu-lts` image of 2026-12-12, the one the proof used, pinned by its digest), Docker Engine 29.10.2, which provisioning installs and checks at each start, and Lima 2.3.2 at least, the only version the proof used.
- **Limits.** With `network` on, project code in the guest can send the worktree's files anywhere on the internet. A flaw in macOS Virtualization, Lima or the guest's kernel isn't covered.
<!-- prodcaptain:end runtime-isolation -->

**Test devices** (#259):

- **Mobile checks.** A check with `devices` (`ios`, `android` or both) is a mobile check. The project's code, the app's build included, runs under the seatbelt as for any check; device operations go through ProdCaptain.
- **One device per platform, the run's own.** For iOS, ProdCaptain creates a simulator `prodcaptain-<project>` with `xcrun simctl create`, with the device type and OS runtime the profile names, when it is missing. For Android, the run starts the profile's AVD with `emulator -avd <name> -read-only -port <port>`, on a port it picks, so the AVD never changes. The run boots a device when a mobile check first needs it, and shuts it down whenever the driver exits; a milestone run shuts down its own before it drives each child, as it stops its VM (see the runtime above, #82). The run folder's `devices.json` records each device before it boots (package `internal/devices`), so `stop`, `resume`, `rerun` and `abandon` of a run whose driver crashed shut it down first.
- **Device operations.** `prodcaptain device <ios|android> <operation>` is the only way a check, a task or an agent reaches a device: install, launch, open a URL, send input, take a screenshot, read logs and reset the app's data. ProdCaptain runs it on the simulator ID or the emulator serial assigned to the run, and refuses any other device. It never boots, shuts down, erases or reads a simulator or emulator the run didn't start.
- **Reaching the run's services.** When a mobile check needs Metro or the backend, the run forwards their ports to `127.0.0.1` on the Mac, on ports it picks, for the rest of the run. The simulator reaches them there, and the emulator at `10.0.2.2`. The app signs in with seeded test accounts and local fixtures. The ports are those the profile names for each service task (`ports`), of the services the run started in its VM. Each forward is an `ssh -N -L` through the VM's own `ssh.config`, started by the run's driver when a mobile check runs, and recorded in `runtime.json` with its process's identity; the check gets each Mac port as `PRODCAPTAIN_PORT_<guest port>`. Cleanup stops a forward, while its process is still the one the run started, before it stops the VM.
- **Evidence.** Screenshots and logs are the check's artifacts on the candidate tree (`checks/<tree-sha>/<id>/`).

<!-- prodcaptain:later device-sandbox -->
From the proof on 2026-12-28 ([ADR-025](adr/ADR-025-mobile-test-devices.md#proof)):

- **Every check, mobile or not,** is denied `mach-lookup` of `com.apple.CoreSimulator.*`. Without it, any check controls every simulator on the Mac, the operator's included.
- **An iOS build** also reads and writes `DARWIN_USER_TEMP_DIR` and `DARWIN_USER_CACHE_DIR`, as `getconf` gives them. It can so read other programs' files there. `xcodebuild` runs with Swift's inner sandbox off (`-IDEPackageSupportDisableManifestSandbox=1`, `-IDEPackageSupportDisablePluginExecutionSandbox=1`, and `-disable-sandbox` for the Swift frontend), as the seatbelt can't nest.
- **An Android build and Metro** get the Mac's loopback, not the internet: bind any address, accept and connect on `localhost` only. `adb`'s server (port 5037) and the ports of the run's emulator are denied, last, so loopback never reaches a device. Any other service on the Mac's loopback stays reachable.
- **Device operations** run in the run's own process, outside the seatbelt: `xcrun simctl` and `idb` with the run's simulator ID, `adb` with `-s` and the run's serial.
- **Where the app finds the backend.** The simulator uses `127.0.0.1`. The emulator uses `10.0.2.2`, or `127.0.0.1` after `adb reverse`.
<!-- prodcaptain:end device-sandbox -->

### CLI installer (internal/install)

See [ADR-015](adr/ADR-015-install-cli.md).

**Interface.** `prodcaptain install-cli [claude|codex] [--prune]` puts the pinned build of each agent CLI into `~/.prodcaptain/cli/<provider>/<version>/`, where only ProdCaptain runs it. With no argument, it installs both. It prints one line per CLI: installed, already installed, or the refusal and its reason.

**Steps:**

1. **Already installed?** If the version folder exists with its `install.json`, and the copy reports the pinned version, there is nothing to do.
2. **Temp folder.** Make a new folder, `~/.prodcaptain/tmp/install-<provider>-<version>-<random>/`.
3. **Claude Code:**
   - Fetch `https://downloads.claude.ai/claude-code-releases/<version>/manifest.json` (at most 1 MiB) with Go's `net/http`. Its `platforms[<key>].checksum` must equal the pin, where `<key>` is the running platform's: `darwin-arm64`, `linux-x64` or `linux-arm64` ([ADR-031](adr/ADR-031-linux-platform-support.md)).
   - Fetch `<version>/<key>/claude`, refusing more bytes than the manifest's `size`. The file's sha256 must equal the pin.
   - Requests use HTTPS only, send no cookies or credentials, and refuse a redirect to any host other than `downloads.claude.ai`.
4. **Codex:**
   - Run `gh release download rust-v<version> --repo openai/codex`, for the running platform's package (`codex-package-aarch64-apple-darwin.tar.gz` on macOS, the Linux musl package for `x86_64` or `aarch64` on Linux) and `codex-package_SHA256SUMS`.
   - The archive's line in the checksums file, and the archive's own sha256, must both equal the pin.
   - Extract with `archive/tar` and `compress/gzip`. Refuse absolute paths, `..`, links that point outside the folder, and anything that isn't a file, folder or link.
   - The pin's required files must exist: on macOS `bin/codex`, `codex-path/rg` and `codex-package.json`; on Linux, the files recorded with the Linux pin.
5. **Version probe.** Run `<copy> --version` with `CLAUDE_CONFIG_DIR` or `CODEX_HOME` set to an empty folder inside the temp folder, and with `DISABLE_UPDATES=1`. It must print the pinned version.
6. **Install.** Write `install.json` (`provider`, `version`, `artifact`, `sha256`, `source_url`, `installed_at`), then rename the temp folder into place. A version folder that failed step 1 is ProdCaptain's own, so it is moved aside and replaced.

**The platform.** The installer takes the running platform, injectable in tests, and reads the artifact, manifest key and required files from that platform's pin. The host, HTTPS, size cap, extraction and version-probe rules are the same on every platform. A pin is recorded on the Mac, as a release step: each Linux artifact's sha256 comes from the vendor's manifest or `SHA256SUMS`, and the downloaded bytes must match it; ADR-015's `codesign -dv` check applies to darwin only.

**Never.** It never writes to a `PATH` folder, a sign-in folder or another program's install. It never runs a vendor installer or `claude install`, and never installs `gh`.

**`--prune`** deletes version folders that no current pin and no unfinished run's `pins.json` names.

**Failure.** Any failed check stops before step 6, deletes the temp folder, and leaves everything as it was. Temp folders left by a crash are deleted at the next start.

**Recovery.** Run it again. It downloads from scratch.

### Human input

Exactly one gate exists. All other human input is input, not approval.

| Kind | Step | What parks | How it continues | CLI |
| --- | --- | --- | --- | --- |
| Contracts gate | `gate.contracts` | `approval{manifest, manifest_sha256, git_sha}`, when no approval matches | The operator reads the diff in the node panel, or on the Journeys or Contracts screen (J9.5, J9.7, J11), and presses **Approve**. Go then: (1) recomputes every document's sha256 and HEAD; (2) writes `<run>/approvals/contracts.json` and `~/.prodcaptain/approvals/<project>/<manifest-sha>.contracts.json`; (3) starts the driver. A later edit changes a sha256, so the gate opens again on resume. | `prodcaptain approve <run> --sha256 <manifest-sha>` |
| Form question | `form.ask` (journey builder) | `form{question, options[], open_questions[], multiple, single[], removable[]}`: with `multiple`, the question takes one entry per line and several options can be picked, each of `single` still a whole answer; `removable` are the draft's items by ID | **Answer**, **Back**, **Skip** or **Remove** (one of `removable`, by its ID) writes `<run>/answers/<n>.json`, then starts the driver | `prodcaptain answer <run> --json …` |
| Checks to confirm | `checks.confirm` (J8.10, J1b.3), only when the profile has no required check | `form{kind: "checks", candidates[], source}`: each candidate with its ID, exact command, timeout, required and network | **Confirm** sends the whole list as the operator leaves it, which may be empty. Go validates it, writes the profile's `checks`, then starts the driver. An invalid check is refused, and the run keeps waiting. | `prodcaptain answer <run> '{"action": "confirm", "checks": […]}'` |
| Interactive step, in the box | an agent step with `mode: interactive`, in a run that asks in the box: one the extension started or resumed last ([ADR-019](adr/ADR-019-interactive-steps-ask-in-the-box.md)) | `form{kind: "step", step, n, questions[], summary, answered[]}`: the driver runs the step headless, and parks at each turn's questions, or at its proposal to finish when a turn asks none | **Answer** writes the answers to `<run>/questions/<step>.json`; at a proposal, **Accept** ends the step and **Ask for this change** sends the change; any reply may change an earlier answer. Then the driver continues the same session. | `prodcaptain answer <run> '{"action": "answer", "answers": {…}}'`, or `accept`, or `change` with its text |
| Interactive step, in a terminal | an agent step with `mode: interactive`, in a run that asks in a terminal: one started or resumed last at the command line | `terminal{step}`. The driver never has a TTY, so it parks here. | `prodcaptain resume <run> --attach` in any terminal ([ADR-009](adr/ADR-009-interactive-steps-attach.md)). The step ends when the agent calls `prodcaptain step complete` over the control socket. The attach process then validates the output, stops after that step (E3), starts the detached driver and exits. | `prodcaptain resume <run> --attach`, in any terminal |
| Secret-scan findings (#322) | the secret scan, in `checks.run`, before any other check runs or any check repair is spent; `deliver.commit` refuses a tree no passing scan certified | `blocked{kind: "secret-scan", tree, findings[]}`: each finding's path, line, decision and state, never its value | **Positive threat** or **False positive** for each finding, then **Rescan and resume**, which scans the tree again | `prodcaptain secret-scan review <run> <path>:<line> threat\|false-positive`, then `prodcaptain resume <run>` |
| Blocked | any built-in | `blocked{reason, next}` | The operator fixes the cause and runs Resume, which re-runs the step | `prodcaptain resume <run>` |

- **No Reject button.** **Stop** leaves the gate open. **Abandon** closes the run.
- **The approval record** is `{gate, artifact, sha256 per document, git_sha, decision, decided_at, run_id}`. Go checks three things:
  - the run waits at that gate;
  - every sha256 equals its file;
  - HEAD equals the gate's `git_sha`.
- **Setup.** In J8 and J1b, the setup's one `gate.contracts` approves every contract document at once, the journeys document included (D4). It lists every file under `adr_dir`, whether or not the run changed it, so a project's earlier ADRs are approved with the rest.
- **Chosen documents** (J9.7, J11; *operator*, 2026-12-23, #169 and #177). An active project's existing contract documents can be approved outside a design or setup run. It is another way to reach the one gate, not a second gate:
  - **The command** is `prodcaptain run approve-contracts`, with one of these: `documents=<path>,…`; `for=<run>`, the documents that block that run; or neither, every document that needs approval. It accepts only the profile's contract documents and the files under `adr_dir`. The screen shows that run's gate in place. **Approve** is `prodcaptain approve <run> --sha256 <manifest-sha>`, with the checks and the record above. It replaces `approve-journeys`: the Journeys screen passes the journeys document.
  - The run's manifest lists only those documents, whether or not they changed since the base branch. It goes in `<worktree>/.prodcaptain/runs/<run-id>/`, which git ignores, so approving leaves no change in the worktree. The project's approval record keeps its copy.
  - The gate shows each document's diff since its last approved revision when git still has that revision, and otherwise the whole document.
  - The run edits no project file, so it takes no worktree claim and doesn't need a clean worktree. It works while a blocked run holds the claim. It commits nothing and opens no pull request.
  - **For a pull request** (J3b.7), `pr=<number>` takes the place of these parameters: see **Approve and merge** below.
  - Go offers it only when the profile is `active`, a document isn't approved at its current sha256, and no run of the project waits at a contracts gate that lists that document. When one does, Go names that run as the next action. `run approve-contracts` refuses in the same cases, with the next action.
- **A run blocked on approvals** (J11.3). `contract.check`, and preflight's `contracts.approved`, record the documents that approval would unblock as data in the park, apart from the other blockers:
  - With at least one such document, the run's main action is **Review and approve *n* documents**, `prodcaptain run approve-contracts for=<run>`, in place of **Resume**. The next action the CLI prints is that same command. When another project holds the contracts (ADR-018), the park records the documents apart, as `linked`, and the action is that command in the holder, which opens there on its Contracts screen for that run (`prodcaptain contracts --for=<run>`), whose main action is that run's review whatever else waits there; its `contract.continue` resumes the linked run.
  - A cited file that is gone, a path that isn't one of the project's contract documents, a missing citation, and a contract that changed since the implementer got it are not fixed by an approval. Each keeps its own next action.
  - After the gate, `contract.continue` resumes the blocked run, which runs its check again. The approval is recorded first, so it stays when the run can't be resumed. `contract.continue` does nothing when that run is no longer blocked on approvals, and the summary says so.
- **Approve and merge** (J3b.7; *operator*, 2026-12-25, #205; [ADR-020](adr/ADR-020-contract-edits-in-a-delivery-pull-request.md)). It is `prodcaptain run approve-contracts pr=<number>`, the same gate for the contract documents a pull request changes:
  - Go offers it, and `run` accepts it, only for an open pull request that a milestone run recorded as waiting for approval.
  - The manifest lists each contract document the pull request adds, changes or deletes, as the merge would leave it on the branch the pull request targets, computed in git without touching the worktree. That is the text later runs check. A deleted document is listed as deleted. The gate shows each one's diff against the base branch, and the head it was read at. A merge with conflicts blocks the run, and its next action is to resolve them on the pull request's branch.
  - Above the diffs, the gate shows the explanation the pull request's run recorded for its contract edits, as the round's has it, when it can be established from the pull request or its run (#321); with none, the documents and diffs show as before. The approval still binds the same documents, head and merge result.
  - **Approve** makes the three checks above against that merge result, and the pull request's head in place of the worktree's HEAD. When one changed, it records nothing, and the gate opens again with the new changes.
  - `contract.merge` then merges at that head through the REST API, with the profile's merge method and `sha=<head>`, as `milestone.merge` does. It reads the pull request first, so a resume never merges twice. The approval is recorded first, so it stays when GitHub refuses the merge.
  - The run takes no worktree claim, so it works while the milestone run holds it.
- **A milestone run's round** (J3b.8; [ADR-023](adr/ADR-023-milestone-contract-round.md), [ADR-027](adr/ADR-027-descriptive-contract-edits.md)) reaches the same gate once, before the first issue, for the contract changes the milestone's issues need: see [Factory core](#factory-core-internalfactory). When a pull request later only fills in a part the round marked to be filled in later, the record `milestone.merge` writes for the filled-in document is that approval applied, not a second gate. When it only adds lines that describe its issue to the architecture, under ADR-027's rule, the record names that rule, which the operator set once (*operator*, 2026-12-28, #288): it is not a second gate, and the run's result lists the edit. Its gate shows, above the diffs, the explanation the round's step wrote: for each issue, its number, title and link, the step, and **Today** and **After delivery** (#321). `contract.manifest` keeps it with the manifest, so a review stopped and reopened shows the one of that revision; a run that saved none shows its documents as before.
- **The project's checks** (J1.4, J1b.3, J8.10; *operator*, 2026-12-24, #198). A check is a command ProdCaptain runs, so only the operator puts one in a profile. Confirming it is input, not an approval:
  - **Candidates.** The agent of the assessment, and of the plan in J8, writes the checks it found to a file in the run's folder, each with where it found it. Go validates the file and shows the candidates as text. A candidate is never run as a check, and never reaches the profile, before the operator confirms it.
  - **Who writes.** Besides `profile import`, only `checks.confirm`, after the operator's answer, and `prodcaptain profile add-check` write `checks`. No agent step is told of `add-check` or granted it, as with `approve` and `answer`.
  - **Validation.** The ID is unique and isn't the reserved `secret-scan`, the command isn't empty, and the timeout is a whole number of seconds, at least 1. The rest is the profile's schema. A refused check leaves the file as it was.
- **A run blocked with no required check** (J1.4). `checks.required` in the preflight records its blocker as data in the park, apart from the others, wherever the preflight runs it:
  - The run's main action is **Add a check**, `prodcaptain profile add-check … --for=<run>`, in place of **Resume**. Its parameters come prefilled with the first required candidate of the project's last setup run, when there is one.
  - The command saves the check, then resumes that run, which runs its preflight again and reads the profile as it is then. The check is saved first, so it stays when the run can't be resumed. `--for` does nothing more when that run is no longer blocked on its checks, and the result says so.
  - With documents to approve as well (J11.3), **Review and approve *n* documents** stays the main action and **Add a check** shows beside it. Whichever the operator does first, the run then stops only on the other.
  - `checks.required` itself is unchanged: nothing skips it.

### Factory core (internal/factory)

The factory logic, split by concern:

- `claim`, the worktree claim;
- `sandbox`, the check sandbox: the seatbelt on macOS, namespaces on Linux;
- `checks`;
- `deliver`, which reconciles the branch, commit, push and PR;
- `review`: select, budget, next, readiness and summary;
- `publish`: the publish lock, plan binding, markers, ledger, dependencies, Project placement and GitHub rate-limit handling;
- `contract`, `intake`, `design`, `inception` and `onboarding`;
- `milestone`: the report on the issues, selection, failure classification, setting issues aside, the contract check before a merge, auto-merge at the approved head, the quota wait, and keeping the machine awake;
- `acceptance`: the release's acceptance, behind `prodcaptain acceptance run` and `verify` (#81);
- `selection`: roles, billing and independence;
- `fetch`: `fetch.issue` and `fetch.pr`, which read a run's issue or pull request from GitHub into the run folder;
- `criteria`: the record of an issue's criteria not confirmed and their outcomes (J3.10), which `deliver.pr`, `review.readiness`, `milestone.next`, `milestone.round` and `prodcaptain criteria` share; and `criteria.commands`, the criteria found before the implementation to need a command the implementer can't execute (#68);
- `form`: `form.ask`, which parks the run until `prodcaptain answer`;
- `guard`: `guard.no_git_moves` and `guard.scope` around an edit step;
- `handoff`: where an agent writes its handoff, and `handoff.validate`;
- `prompt`: `prompt.compose`, the pinned skill and its FACTORY CONTRACT block;
- `secretscan`: the secret scan behind `prodcaptain secret-scan` and the `secret-scan` check;
- `testaudit`: the audit's rank, merge, render, time and publish, behind `prodcaptain audit-tests`.

Notes:

- **External writes.** Every external write checks git or GitHub first.
- **Criteria not confirmed** (J3.10; *operator*, 2026-12-28, #289). The criteria a delivery's handoff lists as not confirmed are kept in `~/.prodcaptain/criteria/<project>/<issue>.json`, with the run and the pull request. The run's result lists them as not confirmed, after the merge too, and **Waiting for you** lists the run, with **Record outcomes** as its main action, until each has an outcome. `prodcaptain criteria <run> <n> confirmed|not-met [--note=<text>]` records one. ProdCaptain posts each outcome on the issue as a comment with a marker, so a retry never posts it twice, and closes the issue once every criterion is confirmed. A criterion the review cycle moved there from an accepted finding (#326) is kept with the finding's ID, and handled the same way.
- **Milestone runs.** `milestone.deliver` runs each child `develop-issue` run in-process, with its own run folder and lock, under the milestone run's worktree claim. After its round, a milestone run never parks for a person ([ADR-021](adr/ADR-021-unattended-milestone-runs.md), [ADR-023](adr/ADR-023-milestone-contract-round.md)):
  - **An issue's result** is one of: merged, ready to merge, waiting for approval, or set aside with its reason and next action. An issue that isn't picked keeps its reason to wait. The run folder's `milestone.json` holds them.
  - **Set aside.** A child that fails, blocks, asks a question, is stopped on its own or is interrupted a second time is set aside, and so is an issue closed on GitHub during its delivery with its pull request unmerged. `milestone.deliver` saves the worktree's uncommitted changes, untracked files included and ignored ones left alone, as `uncommitted.patch` in the child's run folder. Only once they are saved does it clean the worktree. It then abandons the child, so nothing shows as waiting for the operator. The child's commits, branch and pull request stay, and its next action is to fix the cause, then `prodcaptain rerun <child>`, once the milestone run has released the worktree.
  - **The release-candidate branch** (J3b.9–J3b.11; *operator*, 2026-12-29, #324; [ADR-028](adr/ADR-028-milestone-release-candidate-branch.md)). A milestone run delivers into a branch of its own, never into the base branch. Before the round, `milestone.round` creates `RC/<slug>` on origin from origin's base branch, the slug being the milestone's title in lowercase with each run of characters other than letters and digits one `-`, or reuses the branch the run recorded. It records the branch in `milestone.json` and as a marker line in the milestone's description on GitHub, so a resume, a `rerun` and a later run of the same milestone, renamed or not, reuse it. A name that holds a branch the milestone didn't record gives `RC/<slug>-<milestone number>`; when that one is taken too, the run fails before the round, naming both, and changes neither. The round's pull request and each child's target it: the children run with it as their base branch, so each issue's branch starts from it, with every issue merged there before. `milestone.round_merge`, `milestone.merge` and **Approve and merge** merge into it, under the same rules, with the required checks and rules GitHub applies to it. An issue whose pull request is merged into it is delivered, for this run and later runs of the milestone, and stays open. When the run ends, its output shows the overview: the branch, its compare link to the base branch, the round's and each issue's pull request, and each issue as merged there, waiting or set aside, with its reason and next action. **Promotion** (`prodcaptain run promote-milestone run=<milestone run>`) opens one pull request from the branch to the base branch, or reuses the open one, with the overview and the issues it promotes, and parks as `blocked` until the operator merges it on GitHub, where the base branch's required checks and rules apply. `resume` reads the pull request: when the branch or the base moved, it updates the description with the new changes, or names the conflict; once it is merged, it records it and its outcome in the milestone run's `milestone.json`, closes each issue whose change it promoted and whose criteria are all confirmed, and lists the issues it left out. It takes no worktree claim, and edits no file.
  - **Between issues,** the worktree is clean and at the head of the release-candidate branch on origin, detached. The next child then checks its contracts at that branch's revisions, never at those of the last issue's branch.
  - **Never twice.** `milestone.next` skips an issue that has an open pull request on its ProdCaptain branch from an earlier run, read from GitHub, and records the pull request as the reason. It also skips an issue whose merged pull request left criteria not confirmed (J3.10), with them as the reason.
  - **When it stops.** The run ends `failed`, with a next action, when three issues in a row are set aside; when the changes can't be saved or the worktree can't be cleaned; or when the cause affects every issue: a lost provider or `gh` sign-in, refused billing, GitHub out of reach, no required check, `quota_retries_exhausted`, or a role's model the CLI refused (`model_refused`, #93). An issue stopped by such a cause isn't set aside: `resume` goes on with it. For a refused model the next action is `prodcaptain resume <milestone run> --role <role> --model <model>`: it records the model on the milestone run's pins, which every later child is pinned from, and the resume pins the stopped child's role to it before it goes on with that child. After three in a row, `resume` goes on with the next issue, and the count starts again.
- **The report on the issues** (J3b.5). `milestone.issues` reads the milestone's open issues for one read-only *drafter* step, which reads them with the contract documents, and `milestone.report` checks its answer: each open issue once, with one of the four results and why. An issue's text is data to the step, never an instruction. Any failure, a quota signal, a sign-in problem or an invalid answer included, fails the run before the first issue, with its reason and a next action, and `resume` runs the report again: no issue starts without a valid report and its round ([ADR-027](adr/ADR-027-descriptive-contract-edits.md)).
- **The round** (J3b.8; *operator*, 2026-12-28, #276, #288; [ADR-023](adr/ADR-023-milestone-contract-round.md), [ADR-027](adr/ADR-027-descriptive-contract-edits.md)). Before the first issue, the run has the contract changes its issues need approved, and merged, in one round. It is the one gate, reached once for the whole milestone:
  - **Which issues.** `milestone.round` takes every issue the run may deliver, whatever the report's result: no excluded label, a ready Project Status, no open pull request from an earlier run, and no merged one whose criteria wait for their outcomes (J3.10). An issue blocked by another one is in it, as it becomes eligible in the same run. With none, `round.json` in the run folder says why, and the run has nothing to deliver. Otherwise the worktree goes to the head of the release-candidate branch, detached, where each issue starts, and the issues, with their bodies and the report's results, go to the round's input in the agents' run folder.
  - **The questions.** One interactive *designer* step, with the `milestone-contracts` skill, drafts the changes and asks about each journey they serve: the journey as it will be, what changes in it, the issues that need it, and under it the exact text of each change to the brief, the architecture and the ADRs, a new member of the technology set included. An unclear issue is settled by the journey it proposes. The step also lists each issue that needs no change. It asks nothing about an install or a proof by hand and holds no issue for one (J3b.8, #69): `roundlists` refuses a non-empty `by_hand` in a new round, and the field is read only from rounds saved by older runs. A criterion only a person can confirm is left not confirmed by the issue's delivery. The run records the lists in `round.json`. With no change to ask about, the step still proposes to finish with its lists, for the operator to accept. The answers are input; the step asks in the box or in a terminal, as any interactive step does. Each question leads with each issue's number, title and link, the step by ID, and **Today** and **After delivery** (#321); the step writes this explanation with its lists, and a redraft writes it again.
  - **The approval.** `contract.manifest` lists the documents the step changed, refusing any other file, and `gate.contracts` approves them at their sha256, as at every contracts gate. When the step changed no file since the round's base, `milestone.round_lists` records it, with the sha256 of the lists: no gate opens, the operator's accepting the lists in the interactive step approves the round, and `milestone.round_save` records it approved, with no manifest and no pull request. A described edit after such a round (below) then records the lists as what its round approved. No step skips the round: `milestone.next` starts no issue while `round.json` has a change not approved and merged. A resume never asks again for what the gate approved: the round's steps run only until then.
  - **Text the work fills in later.** A part only the work can write, such as the results of a proof an ADR records, is marked between `<!-- prodcaptain:later <id> -->` and `<!-- prodcaptain:end <id> -->`. `milestone.round_save` keeps each approved document's text, and the IDs of its marked parts, in the run folder (`round/<sha256>`), so the approval outlives a stop and a resume.
  - **One pull request, merged first.** The deliver steps commit the approved documents and the manifest on `docs/milestone-<run>`, after the required checks and the secret scan, and open one pull request. `milestone.round_merge` merges it, whatever `auto_merge` says, through the REST API at the head the run pushed, only when the merge leaves each document at its approved sha256 on the release-candidate branch, and reads the pull request first, so a resume never merges twice. It then records the approved documents as settled (`contracts-settled.json`), so a later change on the base branch never takes the run back to its gate, and puts the worktree at the head of the release-candidate branch. Anything that keeps it from merging fails the step with its next action. A round that changed no document opens none.
  - **The result.** The run's output shows the round: its issues, those that needed no change, its documents with their marked parts, its pull request, and each issue whose contract change is merged though the run didn't deliver it, as the contracts then describe something that isn't built. It also lists each contract edit `milestone.merge` merged without a separate approval (below), with its document and pull request.
- **Contracts before a merge** (J3b.4, [ADR-020](adr/ADR-020-contract-edits-in-a-delivery-pull-request.md), [ADR-027](adr/ADR-027-descriptive-contract-edits.md)). `milestone.merge` lists the files the pull request changes at the approved head, against its merge base, with a rename counted as both its paths. When one is in the profile's `context.docs` or under `adr_dir`, it doesn't merge, and records the issue as waiting for approval, unless every such document, as the merge would leave it, meets one of the two rules below. When the list, or a document's text, can't be read, it doesn't merge either.
  - **A fill** (J3b.8). A document the round approved, with only its marked parts changed and every marker kept: the round's approval covers it.
  - **A descriptive edit** (*operator*, 2026-12-28, #288). The profile's `architecture` document, whose text on the branch the pull request merges into is approved at its sha256, and to which the merge only adds lines: compared line by line with that text, no line is changed or removed, except inside a part the round marked, whose two markers stay. No added line is a `#` or `##` heading or a `prodcaptain:` marker line, names a `SEC-<n>`, or falls under the `## Security`, `## Technology set` or `## Production requirements` heading. The brief, the journeys and every ADR, a new one included, never meet this rule.

  `milestone.merge` then records the project's approval of those documents at their new sha256, a record of the contracts gate whose warning names the run and the rule that covers it, the round's approval or ADR-027's, so later runs that cite them find them approved, and merges it.
- **Keeping the machine awake** (J3b.6). `milestone.awake` keeps the machine awake once per driver, a resumed run's included, until the driver ends, however that ends. When it can't start, the run goes on with a warning, "keep this machine on power and awake", and the step stays OK.
  - **macOS:** `/usr/bin/caffeinate -i -w <driver's process ID>`; `/usr/bin/pmset -g batt` tells whether the Mac is on battery, for the other warning.
  - **Linux** ([ADR-035](adr/ADR-035-keeping-a-linux-machine-awake.md)): `/usr/bin/systemd-inhibit --what=sleep:idle:handle-lid-switch --who=ProdCaptain --why=<run> --mode=block <self> internal wait-pid <driver's process ID>`. `prodcaptain internal wait-pid` exits when the driver ends, matched by its process identity, and the inhibitor's process is reaped with it. The machine is on battery when a `Battery` supply exists under `/sys/class/power_supply` and no `Mains` supply is `online`. logind may refuse the lock over SSH: that gives the warning.
- **Quota inside a milestone.** On a child's `quota` park, the milestone run sleeps in the driver until `resets_at`, then resumes the child. The wait backs off 15, 30 and 60 minutes, up to `quota_retries` (default 3). **Stop** cancels the sleep.

### Settings and profiles (internal/profile)

- **Files.**
  - `~/.prodcaptain/config.json` holds the user settings: accounts, models and efforts, role defaults and budgets. They apply to every project.
  - `~/.prodcaptain/projects/<id>.json` holds the profiles.
- **The profile format** is the earlier profile format, plus `"version": 1`:
  - `agent_runner_profile` is removed and folded into `roles`;
  - `doc_triage_max_items` is allowed;
  - budgets and account overrides are added.
- **Merge order:** run override, then profile, then settings, then defaults.
- **A project's own values** (#272). `prodcaptain profile set <key> [--profile=<id>] [--] <value>` sets one `roles.<role>.<field>` or `budgets.<name>` of a profile, by default the open folder's, and an empty value removes it, so the settings or the default apply again. It is checked as `config set` checks a setting: known roles, fields and efforts, the budget ceilings, and the merged roles against the merged model lists. A refusal changes nothing. The write keeps every other key of the profile and the file's permissions. A project's model lists stay an edit of the file. `config get` resolves the open folder's project the way a run resolves its pins (`profile.Explain`, the same merge as `profile.Resolve`), so Settings shows, for each key, the value the next run pins and its source: this project, the settings or the default. A run already started keeps its pins.
- **Where CI runs** (J1.6; *operator*, 2026-12-29, #325; [ADR-029](adr/ADR-029-local-or-hosted-ci.md)). `ci.mode` is `hosted`, the default, or `local`. It is a user setting, `config set ci.mode`, and `profile set ci.mode` overrides it for one project, checked and written as the other keys of `profile set`; an empty value removes it. `config get` shows the mode the next run pins and its source, and a run pins it at start, so a resume keeps it. Neither command changes a setting of the repository. Choosing a mode reads at once what it affects (#81): `config set ci.mode` and `profile set ci.mode` answer with `ci`, the setup of each project whose next run takes the mode from the change, named (for `config set`, every project that sets no mode of its own; for `profile set`, its project), as `internal/doctor` reads it for `doctor` and preflight, step by step: a workflow that runs on pull requests, the Actions variable, the gate in the workflow, a ruleset that requires a status check, and `hosted_ci`. In Local CI, a project is ready only once every step but the ruleset, a note, is done; a repository with no workflow on pull requests is told Local CI has nothing to replace there. Back on GitHub-hosted CI, the variable still set to `local` is a warning, with the fix. Local CI comes with a notice: the repository's own pull requests then wait for a local result, so one opened by hand needs Review a PR. `config get` carries the setup of every project on Local CI, read now, and `prodcaptain ci status` one project's. A step ProdCaptain can do carries its command: `prodcaptain ci variable local|hosted --profile=<id> --confirm=<owner/repo>` sets or deletes the variable, and runs only when `--confirm` names the repository, as the operator's confirmation of a change Settings names, repository and change, first; `setup --allow=hosted_ci --profile=<id>` allows `hosted_ci`, which changes nothing on GitHub. The gate takes a pull request: its step gives the text to add, the user guide's.
- **Setup** (#332; J1.7, J1.8). The profile's `permissions` hold what the operator allowed: accounts, services and infrastructure, downloads into ProdCaptain's folders, and the source of evidence for each platform. Only the operator writes them, with the first run's questions or `prodcaptain setup`; no agent step is told of them or granted them. A profile with no `permissions` key grants nothing. The format is `permissions.downloads` (true or absent), `permissions.uses` (`runtime`, `hosted_ci`) and `permissions.evidence.<ios|android>` (`simulator`, `device`, `hosted_ci`, `person`); `prodcaptain setup --allow` and `--deny` name each as `downloads`, the use, or `<platform>.<source>`. The first run asks them at its `checks.confirm` step, on a profile at lifecycle `inception` in a setup workflow, as a form of its own (`kind: permissions`) before the checks; the answer goes to the profile under the run lock, and the step then tries each one given, once per run, without installing anything: the download hosts the project's preparation names, `limactl --version`, GitHub's Actions setting with `gh`, the simulator tools, the device tools. One that doesn't work is in the step's note and output and on the checks form, and is recorded as an outstanding requirement naming the permission, which `setup --fix` tries again: it is met only when that permission's own trial works, and `--deny` drops it. A run uses nothing the profile doesn't allow: the project's VM only with `runtime` (the VM session refuses otherwise), a mobile check and each device operation only with `<platform>.simulator`, and, in Local CI, the rerun of a head's failed hosted jobs only with `hosted_ci`. A check refused for want of a permission is not run, and a required one leaves a pending delivery; each lack is an outstanding requirement answered with `prodcaptain setup --allow=<permission>`. What ProdCaptain worked out and repaired is kept apart, in `~/.prodcaptain/setup/<project>.json`: each repair with the run that made it and the tool versions it depended on, and each outstanding requirement once, in one plain sentence, with the deliveries waiting for it. A repair is tried again before it is trusted when those versions change.
- **Model lists.** Each provider has one list: each model's ID, label, supported efforts and model family. A profile's list for a provider replaces the settings' list for it, and a run pins the lists it resolved. The settings' lists start from the pins ([ADR-016](adr/ADR-016-model-list-seed.md)):
  - **The seed.** A provider with no list in `config.json` reads as its pin's list ([Agents, roles and accounts](#agents-roles-and-accounts)). Reading writes nothing.
  - **An edit.** Editing any field of a provider's list stores the whole list in `config.json` as the operator's. No later read, run or upgrade overwrites a field the operator set.
  - **A pin change.** When a release changes a provider's pin, that provider's list, seeded or edited, gains the models the new version offers that it lacks. A model the new version no longer offers stays in the list, marked historic. No model is deleted.
  - **Roles.** Seeding never sets or changes a role's model or effort. A role with none set still runs its CLI's default.
- **Migration** (D7). `prodcaptain profile import <earlier-profile.json>` converts a profile in the earlier format. Runs of the earlier product are finished there, and ProdCaptain never reads their run folders.
- **Linked contracts** ([ADR-018](adr/ADR-018-linked-contracts.md)). `context.contracts_project` names the profile that holds a project's contract documents, its own `context.docs` then empty. The link is followed once. A run of the linked project reads the holder's documents in the holder's worktree, with the holder's approvals, and only a run of the holder changes or approves them.
- **No contracts.** A profile that maps no contract role and links no project has no contracts: `contract.roles` blocks feature intake at its preflight, before the claim and any agent step, with **Set up contracts** (`onboard-project`) as its action, and resume then goes on with the same goal. Onboarding asks the operator to create, map or link them (J1b.3) and records the choice in the profile.
- **Checks** (#198). `prodcaptain profile add-check <id> [<profile>] --command=<command> [--timeout=<seconds>] [--optional] [--network] [--skips=go-test-json] [--runtime] [--setup=<task>,…] [--devices=ios,android] [--for=<run>]` adds one check to the profile, by default the open folder's, required unless `--optional`. `--skips` names the format of the check's output, from which ProdCaptain reads its skipped tests: `go-test-json`, for a command that runs `go test -json`, is the one format, and the log still shows the tests' output as text. A check with no `skips`, or whose output can't be read that way, has its skipped tests as unknown, never as none (#289). `--runtime` runs it in the project's VM, `--setup` names the tasks certification runs before it, and `--devices` makes it a mobile check ([Project runtime and test devices](#project-runtime-and-test-devices)). It only adds: changing or removing a check stays an edit of the file. The same check again changes nothing; the same ID with other values is refused, and so is a runtime check in a profile with no runtime, an unknown setup task, or a mobile check for a platform the profile has no device for. A check the operator confirms in `prodcaptain setup --confirm=<check>` (#349) also holds `runner`, `services` and `seed`, the tool that runs its tests, the services they need and the commands that seed their data, which `prodcaptain setup` shows; certification uses the check's `runtime` and `setup` tasks as before.
- **Runtime and tasks** (#258). `prodcaptain profile runtime lima [<profile>] [--network]` gives the project its VM, and `prodcaptain profile runtime none [<profile>]` removes it. `prodcaptain profile add-task <id> [<profile>] --command=<command> [--timeout=<seconds>] [--runtime] [--service] [--ports=<port,…>] [--network]` adds a task, an operation the operator registers, such as a database reset, and only adds, as `add-check` does. `--ports` names the ports a service task listens on in the VM, which the run forwards to the Mac for a mobile check (#259). An ID is unique among the profile's checks and tasks.
- **Test devices** (#259). `prodcaptain profile devices ios [<profile>] --device-type=<id> --runtime=<id>` names the simulator ProdCaptain creates for the project, and `prodcaptain profile devices android [<profile>] --avd=<name>` names the AVD the operator made for its tests. `none` in place of the values removes one.
- **Who writes them.** Only the operator, with these commands or by editing the file. No agent step is told of them or granted them, as with `add-check`.
- **Failure.** An invalid file is refused, with the failing path.
- **Recovery.** Writes are atomic (a temp file, then a rename) under a `flock`.

### Schema validation (internal/schema)

See [ADR-005](adr/ADR-005-schema-validation-in-go.md).

- **What it validates:** handoffs, profiles, roles, backlogs, journeys and the other documents.
- **How.** It supports a subset of JSON Schema: `$schema`, `type`, `enum`, `required`, `properties`, `additionalProperties`, `items` and `minimum`. Any other keyword is an error. The extra rules a schema can't state are Go functions.
- **Inputs and outputs.** It takes a schema file from the snapshot and a document, and returns errors with JSON paths.
- **Failure.** It fails closed.

### Journeys (internal/journeys)

- **Responsibility:**
  - the journeys draft model;
  - stable IDs (`J<n>`, `J<n>.<m>`), never reused;
  - the question order: personas first, then each persona's goals, then one journey for each goal;
  - rendering the journeys document: a section per journey, with step text and a Mermaid flowchart;
  - the graph view model, of a draft and of the project's journeys document;
  - a one-time conversion of a hand-written document, which the operator confirms.
- **Inputs and outputs.** It takes the validated `journeys` JSON. It writes the document at the profile's `user_journey` path, with `journeys.json` beside it.
- **Reading a document** (J9.6). Go parses the `user_journey` document into journeys, with each step's text, success condition, edge states and priority, and draws one graph per journey:
  - when `journeys.json` renders to exactly the document as it stands, the graph has its trigger, steps, decisions, failures and success;
  - otherwise, as for a hand-written or since edited document, the graph has only the steps, in order. Go never infers a decision or a failure from prose.
- **A document an agent step changed** (J2.5, J3b; #248). An agent edits only the document, never `journeys.json`. When the document changed since the run's base and `journeys.json` beside it was there (at the base, or written earlier in the run), `contract.manifest` reads the document back in the layout `journeys.render` writes, keeping every ID, retiring each one the document no longer holds, and writes `journeys.json` from it. It draws the Mermaid flowcharts and the retired IDs line again, so the document is exactly what `journeys.json` renders to, and the gate shows it that way. Any other text outside the layout fails the step before the gate, naming the line, with the two ways back in step: the change kept in the layout, or `journeys.json` removed, which the next `journey-builder` converts once (J9.1). A document with no `journeys.json` is hand-written, and left as it is. With the document unchanged, an edit to `journeys.json` is refused, as for any file outside `context.docs`; with it changed, `journeys.json` is written from it, whatever the agent did to it. The milestone round's branch takes the change to `journeys.json` with the document, written or removed.
- **The loop.** The journey builder runs at most 200 turns. Each turn is:
  1. a headless designer turn, in a fresh session given the full state, returning JSON validated against the `journeys` schema;
  2. `journeys.render`;
  3. `form.ask`.
- **Suggestions.** A suggestion enters the document only when the operator picks it. "Don't know", or a slot still empty at **Done**, becomes an open question. A list slot takes several picks, one per line.
- **No answers and removal.** At "anyone else?", **No, that's all**, or a "no" such as "none" or "nobody" in any case, adds no persona; an answer that may be a "no" but says more waits for an `unclear` question before it is added. A **Remove** takes a persona with its journeys, a journey with its steps, a step or an entry out of the draft, and retires its IDs.
- **Review.** **Done** first asks a `review` question: Go lists each persona with its journeys and each persona with none, and the designer's turn returns `uncovered`, what the brief, the research or the code describes that no journey covers. A `persona: goal` answer adds journeys, and one that may be a "no" but says more waits for an `unclear` question; **Done** or a "no" there finishes, each uncovered part an open question starting "No journey covers: ". The contracts gate shows the journeys document's open questions and those parts beside it.
- **Failure.** An invalid turn output is retried once in a new session, then the run fails. Resume continues at the same question.

### Extension interface (CLI commands and watch)

See [ADR-006](adr/ADR-006-cli-json-api-and-watch.md). The extension reaches Go only through CLI commands, so every UI action is a CLI command by construction.

- **Reads,** each returning a view model built in `internal/app`:
  - `prodcaptain home --json`: the project, progress, journeys, workflows with prerequisites evaluated in Go, each workflow's Start a run readiness checklist, the sidebar's runs grouped by display status, and the count of runs waiting for the operator;
    - it also carries how many contract documents need approval (J11.1);
    - its journeys part carries, for J9.6 and J9.7: each journey's graph and step details, what cites each step, and the document's approval state, with a sentence that says what it means and the main action;
    - its `docs` part carries, for J6.3 (D2): the profile's docs label; `open_issues`, the count of open issues with that label in every profile repository doc triage publishes to, `github.repo` and each `github.repos[]`, or null with the problem when the profile names no docs label or one of them couldn't be read; and `last_triage`, the local date the last completed `doc-triage` run ended, or `never`;
  - `prodcaptain contracts [--for=<run>] --json` (J11.1): each contract document and ADR, with its role, approval state, what that state means, the open issues whose Contract refs cite it, and the actions allowed now; with `--for`, a blocked run of a project whose contracts these are, the main action is that run's review (J11.3);
  - `prodcaptain runs --json`;
  - `prodcaptain status <run> --json --graph`: the graph view model (nodes, edges, sub-workflow groups, state, iteration against budget, badges) and the actions allowed now;
  - `prodcaptain config get --json` and `prodcaptain doctor --json`; `config get` also carries the open folder's project, with each key's next-run value and source, or why there is none (#272), and the CI setup of each project on Local CI, with the notice Local CI comes with (#81);
  - `prodcaptain setup --review --json` (J1.7, #350): the setup view's view model, which runs no check. Beside the review, it carries the diagnosis or fix at work with the check it is on, the run in progress a fix waits for, the view's buttons (Diagnose, Fix, and Stop while one works), each with its command, whether it is available and when it will be, and each outstanding requirement's answer buttons, each with its command and params;
  - `prodcaptain pick issues|prs|milestones --json`, which read GitHub through `gh`, with no cache;
  - `prodcaptain text-file --json -- <path>` (#189): the name and text of a Markdown or plain text file the operator chose for a long value, such as a goal; an empty, unreadable or binary file, or one over 128 KiB, is refused, and the file is only read.
- **What the design system needs from Go** ([ADR-017](adr/ADR-017-extension-design-system.md)). Every run in these view models carries:
  - its display status: Waiting for you, Running, Stopped, Failed, Completed or Abandoned;
  - the next-step headline and its supporting line;
  - its main action, the one blue button, chosen by Go from the run's state by the design's status table;
  - at a contracts gate, the documents, each with its role (contract or reference) and its change (changed, new or no change), and, when the run recorded one, the explanation of what changes for the operator (#321).

  A parked step carries its own main action. The extension never derives any of these.
- **Long values** (#189). A workflow parameter marked `long: true`, such as feature-intake's `goal` or run-skill's `args`, comes in the run action's params with `format: "text"`. `prodcaptain run` also takes it as `<name>-file=<path>`: it reads the file as `text-file` does, and the run keeps the text and the file's name, never its path, in its parameters.
- **Actions:** `run`, `stop`, `resume`, `resume --from <node>`, `rerun`, `recover` (J5.10), `secret-scan review` (J3.11), `abandon`, `delete`, `approve`, `answer`, `config set`, `profile set <key> --profile=<id>` (#272), `account login`, `profile import <file>`, `profile add-check` (J1.4), `setup --diagnose`, `setup --fix [--for=<run>]`, `setup --stop` and `setup --allow=<permission> --fix [--for=<run>]` (J1.7, #350), `setup --allow=hosted_ci --profile=<id>` and `ci variable local|hosted --profile=<id> --confirm=<owner/repo>` (#81), and `dismiss newer-release <key>`, each with `--json`. `ci variable` is offered only as a step of a project's CI setup, after the operator confirms the change Go names, with the repository. `profile set` is offered only on Settings' This project, for the project `config get` names. `delete` removes the folder of an abandoned or completed run, and nothing in git or on GitHub. `runs --json` takes `--status` to filter by status. `profile import` is offered only as the fix of a checkout no profile names, with the one earlier profile in `~/.factory/projects/` that names it as the file (D7); the extension never chooses the file. `dismiss newer-release <key>` is offered only with Home's newer-release warning, its key naming that warning's words.
  - `account login` returns a terminal spec, and so does `resume` when the next step is interactive and the caller is not the extension.
  - **Where a run asks** (ADR-019). The extension sets `PRODCAPTAIN_ASK=box` on every command it runs. `run`, `resume` and `rerun` record it in the run's `asking.json`, `box`, or `terminal` without it; `resume --attach` records `terminal`, and `approve` and `answer` keep it. The driver of a run that asks in the box runs its interactive steps itself, so the extension never opens a terminal for one.
  - **What the agent is doing.** While an interactive step runs in the box, `status --graph` carries a line that says what its agent is doing, from `<run>/activity.json`, and `watch` reports a change to that file as a change of the run.
- **`prodcaptain watch --json`** writes one JSON object per line, `{"v":1, "type": …}`:
  - `runs_changed`: run folders are polled every 1 s;
  - `run_event{run_id, event}`: the `events.jsonl` of every run that has not ended is tailed every 250 ms;
  - `config_changed`;
  - `setup_changed` (#350): a project's setup file, or the record of a diagnosis or fix at work, changed, polled with the run folders; the setup view reads `setup --review` again.

  It reads no input, accepts no requests and writes nothing. It exits when its stdin closes or its parent dies.
- **Versions.** `prodcaptain version --json` reports the binary version and the envelope version.
- **Failure.** A `watch` crash stops only the live updates. The extension restarts it, at most 3 times in 3 minutes, and runs are unaffected.

### VS Code extension (vscode/)

See [ADR-007](adr/ADR-007-extension-stack.md) and, for the sidebar, the screens and the design system, [ADR-017](adr/ADR-017-extension-design-system.md). The extension is a TypeScript shim with a React webview. It holds no state and makes no decisions.

The shim:

1. **Finds `prodcaptain`:** the `prodcaptain.path` setting, then `PATH`, then `~/.local/bin`, and checks `prodcaptain version --json`. On a version mismatch or a missing binary, it shows a fix action instead of starting.
2. **Runs commands** with `child_process.spawn(binary, argv)`, never through a shell, with `PRODCAPTAIN_ASK=box` in their environment (ADR-019), and parses the JSON envelope. `argv` is built only from a fixed command table, free text goes in as `--flag=value` or after `--`, and webview messages are validated against the table. For a long value's **Choose a file…**, the webview names only the parameter: the shim opens VS Code's file dialog, and reads the chosen file with `text-file` (#189).
3. **Starts one `prodcaptain watch --json`** per window, and on each event refreshes with `prodcaptain status <run> --json --graph` or `prodcaptain runs --json`.
4. **Registers** these, each fed by `prodcaptain home --json`:
   - the commands, each under the "ProdCaptain" category in the command palette;
   - the sidebar, a `WebviewView` built from the panel's bundle. It holds Refresh, **Start a run**, the navigation (Home, Workflows, Journeys, Contracts, Settings), the runs grouped by display status with at most one worded action each, and the live-updates state. Several selected runs can be stopped, abandoned or deleted together. The shim makes one CLI call per run that allows the action, skips the others, and reports the totals;
   - a status bar item, "ProdCaptain: *n* waiting for you", in amber when *n* > 0, which opens Home.
5. **Hosts one `WebviewPanel`,** with a serializer and an internal router for six screens:
   - Home;
   - Start a run, which the navigation's Workflows also opens;
   - Run;
   - Journeys, which has two views:
     - the project's journeys: the list, the selected journey's drawing, the selected step's details and citations (open ones first, closed and merged ones collapsed), and the document's approval with its main action, the contracts gate included (J9.6, J9.7). **Open document** has the shim open the profile's `user_journey` document, and no other path;
     - the journey builder of a run (J9.1–J9.5);
   - Contracts: the contract documents and ADRs with their states, the selection to review, and the contracts gate in place (J11.1, J11.2). **Open document** has the shim open a document `prodcaptain contracts --json` lists, and no other path;
   - Settings, in two scopes (#272): This project, the open folder's profile, each role field and budget with the value the next run pins and its source, changed with `profile set`; and All projects, the user settings, changed with `config set`, each saying when the project overrides it. Without a project, only All projects shows, with the reason. Where CI runs asks before Local CI is turned on, with Go's notice, and shows each project on Local CI as ready or not ready, never as simply on, each step with its fix, the button of a step ProdCaptain can do, and the text a pull request adds (#81). For the open project, a setup view shows the last known results of `prodcaptain setup --review`, with **Diagnose**, **Fix** and **Stop**, each running the matching command, and each outstanding requirement as a question with its answer buttons and the deliveries waiting for it. **Review setup** opens it from Home, from This project and from the command palette (#332).

   For both webviews:
   - `retainContextWhenHidden` is off;
   - each asks for a fresh snapshot whenever it becomes visible.
6. **Opens terminals** only from Go-supplied `{name, shellPath, shellArgs, cwd, env}`, with `isTransient: true`: for a sign-in, and never for an interactive step, whose questions show in the box (ADR-019). When a terminal closes, it refreshes the run; nothing is reported back.

The webview:

- **Drawing.** Go computes the graph, the allowed actions and each run's main action. The webview only places and draws them, and disables every action Go doesn't allow.
  - **The Run screen.** `@xyflow/react` 12 and `@dagrejs/dagre` draw the steps as cards, top to bottom, with sub-workflows as groups. The current step is selected on open.
  - **The box** (ADR-019). At an interactive step's questions, This step shows each question in a fieldset: its context, a Markdown table as a table in a region that scrolls on its own and takes the keyboard focus, its options as radio buttons or checkboxes with their descriptions, and a free answer. The step's earlier answers can each be changed. At a proposal to finish, it shows the summary, **Accept** and **Ask for this change**. While the agent works, the next-step bar says what it is doing.
  - **Checks** (#198). The checks to confirm, in setup, and **Add a check** use one form: the exact command in the editor's monospace font, the timeout, **Required** and **Needs the network**, each candidate with where it was found.
  - **The layout.** The header holds the status, Stop, Abandon… and More actions. The next-step bar sits below it, and the tabs This step, Output and Variables sit on the right.
  - **The Journeys screen.** It draws a journey's graph on the same canvas as the journey builder, read-only.
  - **Narrow panels.** In a narrow panel, each screen is one column, and the Run screen's Steps becomes a tab.
- **The design system.** The source is `docs/design/prodcaptain-design-system.html`, and the rules are in ADR-017:
  - **Colours.** One token file. The neutral tokens map to the editor theme's `--vscode-*` colours. Only blue (ProdCaptain working), amber (the operator's turn) and danger are ProdCaptain's own.
  - **Fonts.** The editor's own fonts. Nothing is loaded from the network.
  - **Buttons.** Every button has a word label. An action that can't be undone asks for confirmation. An unavailable action says when it will become available.
- **Host-neutral screens.** Screens reach VS Code only through one host interface: send a message, receive a snapshot, keep view state. Only the panel's and the sidebar's entry points bind it to the VS Code API, so another host could reuse the screens.
- **Security.** It gets a nonce-based CSP, and `localResourceRoots` is limited to `dist/`.
- **Requirements.** `engines.vscode` is `^1.100.0`.
- **On Linux** ([ADR-031](adr/ADR-031-linux-platform-support.md)). The extension's code, its TypeScript stack and its CLI interface are the same: it finds the Linux binary through `prodcaptain.path`, `PATH` or `~/.local/bin`, shows `watch` updates, asks interactive steps' questions in the box, and opens sign-in terminals from Go's specs, whose `shellPath` is the binary itself. Only text that names the Mac says "this machine". Its integration tests run under Xvfb in the Linux suite ([Checks](#checks)).

### Doctor and leak check (internal/doctor)

**One check registry.** Every check has an ID and is written once. `doctor` runs all of them. `preflight.run`, which `internal/doctor` registers, runs the ones its run needs, and adds its run-specific checks: a clean worktree, at least one required check, approved contracts, the issue's required checks, each a check of the profile, and, in Local CI, the repository's setup for it (#325). Run start runs the workflow's prerequisites from the same registry.

**Workflow prerequisites.**

- **Declared** in the workflow file, as a top-level `prerequisites:` list of check IDs. Home reads the same list.
- **Checked** by `run` and `rerun` with `Registry.Prerequisites`, before the run folder is created: a refused start leaves no folder, and no step runs.
- **A problem** refuses the start, naming each problem with its fix (`setup_problem`). A warning is shown and refuses nothing; under `--json` the started run's result carries it in `prerequisite_warnings`.
- **Read in the run's worktree,** wherever `run` or `rerun` is called from.
- **An unknown ID, or a run-only check,** refuses the workflow, naming the ID. Run-only checks stay in `preflight.run`.

**Doctor checks:**

- **Agent CLIs.** ProdCaptain's copy of each pinned CLI is present, and its `--version` matches. A `PATH` install at the pinned version also passes.
- **Platform.** A supported GOOS and GOARCH; on Linux, a warning when `/etc/os-release` isn't Ubuntu 24.04 or Fedora 44 ("not qualified: ProdCaptain is tested on Ubuntu 24.04 and Fedora 44"), and a problem when running as root, with "run ProdCaptain as your own user" as its fix ([ADR-031](adr/ADR-031-linux-platform-support.md)).
- **Other tools.** `gh` is at or above the minimum version `internal/doctor` names (`MinGHVersion`), and git is present.
- **Unused CLI folders.** Folders under `~/.prodcaptain/cli/` that no pin and no unfinished run uses are listed, with `prodcaptain install-cli --prune` as the fix.
- **Sign-ins:** each account's sign-in and billing, and `gh`'s sign-in with the `project` scope.
- **Environment:** API-key variables.
- **Content:** skills (name, version, required files), and profiles (valid, worktree present, documents missing).
- **The sandbox self-test and the leak check.** On Linux the `sandbox` check runs the Linux self-test, no longer skipped there ([ADR-032](adr/ADR-032-linux-check-sandbox.md)). When the self-test can't start, it finds the cause and gives one fix action:

  | Cause found | Problem | One fix action |
  | --- | --- | --- |
  | `kernel.apparmor_restrict_unprivileged_userns` = 1 (Ubuntu) | Ubuntu's AppArmor setting keeps ProdCaptain from isolating checks | `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`, kept in `/etc/sysctl.d/60-prodcaptain-userns.conf` (*operator*, 2026-12-31); the guide states that this lifts the restriction for every program |
  | `user.max_user_namespaces` = 0 | user namespaces are turned off | `sudo sysctl -w user.max_user_namespaces=15000`, kept in `/etc/sysctl.d/` |
  | `unshare` refused with EPERM, as by a container's seccomp profile | this environment forbids namespaces | run ProdCaptain outside the container, or start it with namespaces allowed |
  | a boundary not held | as on macOS | as on macOS |

  A Landlock ABI below 6 is a warning, not a problem.
- **Codex's own sandbox on Linux** (`tool.codex.sandbox`, Linux only): `codex sandbox -- /bin/true` with the pinned copy; a failure is a problem with the same sysctl fix.
- **Project runtimes and test devices** (#258, #259). On Linux, a profile that configures them gets a problem, "not available on Linux in this release", with its reason ([Project runtime and test devices](#project-runtime-and-test-devices)). For each profile with a runtime: `limactl` at or above the minimum version in `pins.go`, and the runtime probe. For each profile with a mobile check: `xcrun simctl`, `xcodebuild` and `idb` for iOS; the Android `emulator`, `adb` and the profile's AVD for Android. A profile with neither is not checked for them. A missing tool is a problem with its fix, and refuses no run: the check that needs it can't run (#332).
- **Newer releases** of the pinned CLIs (`cli.newer_release`, SEC-2), a warning only.
- **Roles' models** (`models`, #93). For each project's next run, as its profile and the settings merge its roles: a role whose model belongs to another provider, as the model lists or its family say, is a problem; so is a Codex role's model that `codex debug models`, run as a launch is on the run's first Codex account, doesn't list, with the models it lists. Each fix sets the model in the layer it comes from. A list that can't be read is a warning that the model wasn't checked. Every run start runs it too, as it runs `cli.newer_release`, so a problem refuses the run before it has a folder: there it checks the roles the new run pins, from the profile layer and the settings its pins were resolved from, and lists the models on the Codex account the pins name first, with the API-billing variables only when the project allows API billing, as the launch does. Start a run lists it in every workflow's Ready to start list.

- **Setup** (#332). `doctor` checks the Mac, the tools and the accounts. Whether a project's own checks can run is `prodcaptain setup`'s diagnosis, which uses the diagnosis and repair of the develop-issue pipeline, and it points to `doctor`'s fix for a tool or an account.

**Fix actions.** Every problem has one fix action, and these feed Home's prerequisites:

- `prodcaptain install-cli <provider>` for Claude Code and Codex;
- the official install link for `gh`, its Linux instructions on Linux;
- `xcode-select --install` for git (D3) on macOS; on Linux, `sudo apt install git` on Ubuntu or `sudo dnf install git` on Fedora, chosen from `/etc/os-release`, and otherwise "install git with your distribution's package manager";
- `brew install lima` for Lima, and the official install instructions for Xcode and the Android SDK; ProdCaptain installs none of them;
- for Node.js, Node.js 24 from nodejs.org, not the macOS installer, on Linux.

Text that names the Mac, such as `ci.local`'s, says "this machine" on Linux.

**Leak check** ([ADR-012](adr/ADR-012-leak-check-product-vocabulary.md)):

- **Where the terms come from.** Every profile in `~/.prodcaptain/projects/` and, while earlier profiles are in use, `~/.factory/projects/` (D15). From each profile it takes:
  - `id`;
  - `github.repo` and its parts, and `repos[]`;
  - `identity_terms[]`;
  - `leak-terms.txt`.
- **The product's own name.** `prodcaptain` is then removed from the term set, and the check reports what it dropped.
- **What it scans:** `skills`, `workflows`, `schemas`, `cmd`, `internal`, `tools`, `vscode`, `testdata` and `.github` (the CI workflows, added with the Linux suite), except `internal/engine/NOTICE`, which must keep AR's name ([ADR-012](adr/ADR-012-leak-check-product-vocabulary.md)).

### Update and extension install (internal/update, internal/extension)

**`prodcaptain update [<tag>]`:**

1. downloads, with `gh`, the archive for the platform it runs on, `prodcaptain-<tag>-<os>-<arch>.tar.gz`, with `checksums.txt` and its signature ([ADR-031](adr/ADR-031-linux-platform-support.md));
2. verifies the signature with `/usr/bin/ssh-keygen`, the fixed system path on both platforms, against the embedded `allowed_signers`. On Linux, when it is missing, the refusal's next action names `openssh-client` (Ubuntu) or `openssh` (Fedora);
3. checks the sha256: `checksums.txt` is read as lines of `<sha256>  <name>`, exactly one of which must name this platform's archive, and any malformed line refuses;
4. checks that the binary's build info shows the running binary's GOOS and GOARCH, so another platform's archive is never installed;
5. writes `prodcaptain.new`, keeps the current binary as `prodcaptain.prev`, and renames the new one into place.

Each refusal leaves the current binary in place. **A bridge release** (*operator*, 2026-12-31): the parser for a several-line `checksums.txt` ships first in a darwin-only release whose own `checksums.txt` is still one line; the first release with Linux archives comes after it, and its notes tell anyone on an older binary to update to the bridge release first.

It renames, never overwrites in place. Running drivers keep the old file, and the next driver start uses the new one. The release repository is set at build time with `-ldflags -X`, so no repository name appears in the source.

**`prodcaptain extension install`** writes the VSIX embedded in the binary (build tag `release`) to a temp file and runs `code --install-extension`, with `code` found on `PATH`, on Linux too. Dev builds install the extension from `vscode/`.

### Release tool (tools/release)

The release tool is repository tooling and is not shipped ([ADR-010](adr/ADR-010-local-release-and-ssh-signing.md)). It runs only on the operator's Mac, so every file of `tools/release` is built for darwin only.

**`go run ./tools/release build <tag>`:**

1. checks that the tag's SSH signature verifies against `release/allowed_signers`;
2. checks that the tag is at `origin/main` and the tree is clean;
3. runs the full check set outside the check sandbox, so the tests the sandbox skips run there, and lists each check's skipped tests; then runs the live tests of the device tools and the agent CLIs: `TestDevicesLive` on the iOS simulator and the Android AVD the operator names with `--ios=<device type>,<runtime>` and `--avd=<name>`, and `TestProbeCodexLive` and the other agent CLI live tests with the pinned Claude Code and Codex. A check or live test that fails, or a live test that didn't run, refuses the build, so nothing is published (#289);
4. builds the VSIX once, then three binaries, for `darwin/arm64`, `linux/amd64` and `linux/arm64` (`CGO_ENABLED=0`, `-trimpath`, `-tags release`, with version, commit and release repository set by `-ldflags -X`), and checks each one's build info against its own target ([ADR-031](adr/ADR-031-linux-platform-support.md));
5. writes the three tarballs, `prodcaptain-<tag>-<os>-<arch>.tar.gz`, and one `checksums.txt` listing them, sorted by name, to `dist/<tag>/`;
6. signs `checksums.txt`.

Its check run in step 3 includes `linux-suite` and `vscode-test-linux` in ProdCaptain's runtime, as runs do, so the arm64 Linux suite certifies the tagged commit ([Checks](#checks)).

**`go run ./tools/release publish <tag>`:**

1. checks the signature;
2. for a full release (`vX.Y.Z`) only, checks that the acceptance report names the same binary sha256 as the darwin archive's, and that the four Linux acceptance records exist, each with `result: pass`, the tag, and a `binary_sha256` equal to the binary in its archive ([ADR-034](adr/ADR-034-linux-release-acceptance.md)); a beta (`vX.Y.Z-beta.N`) or a test release (`vX.Y.Z-test.N`) has neither;
3. checks that the tag hasn't moved;
4. runs `gh release create <tag> dist/<tag>/* --verify-tag`, with `--prerelease` for a beta or a test release.

**Failure and recovery.** Each command refuses with a next action and writes nothing outside `dist/<tag>/`. Both can be run again, and `publish` refuses a release that already exists.

### Embedded content and native skills

See [ADR-013](adr/ADR-013-native-skill-distribution.md).

- **What is embedded:** the skills, the workflows (`workflows/<name>-vX.Y.yaml`) and the schemas, embedded by `embed.go`.
  - **Imported skills (17):** `audit-tests`, `challenge-cr`, `code-review`, `contract-doc-update`, `develop-gh`, `feature-intake`, `implement-cr`, `implementation-plan`, `implementation-plan-review`, `onboard-project`, `plan-to-issues`, `project-intake`, `project-shape`, `project-status-doc-triage`, `research-codebase`, `security-baseline` and `solution-architecture`. ProdCaptain's own: `user-journeys`, `milestone-report`, `milestone-contracts`, `criteria-commands` (#68), and the `plan-to-issues` skill's `references/release-readiness-issue.md`.
  - **Imported schemas (14):** `approval`, `backlog`, `challenge`, `check-result`, `contract-manifest`, `feature-brief`, `findings`, `handoff`, `ledger`, `onboarding-approval`, `remediation`, `summary`, `test-audit` and `verification`, with their fixtures in `internal/schema/testdata/`. ProdCaptain's own: `journeys`, `plan-review`, `issue-report`, `round-lists`, `test-audit-review` and `criteria-commands` (#68), the fixtures of those six, and the `profile-1` and `settings` fixtures. The kind `profile` is the earlier profile format, which only `prodcaptain profile import` reads; `profile-1` is ProdCaptain's.
  - `internal/schema` checks, in Go and with no `jq`, the rules the JSON schemas can't state ([ADR-005](adr/ADR-005-schema-validation-in-go.md)).
- **What changes after import.** The Factory Mode text of each skill, where it names scripts, gates or commands, the handoff fields, or the rules a stage of ProdCaptain added; each change is in the pull request that made it.
- **`prodcaptain skills link`:**
  - extracts the binary's `skills/` into `~/.prodcaptain/skills/<version>/`, and points `~/.prodcaptain/skills/current` at it;
  - links `~/.claude/skills/<name>` and `${CODEX_HOME:-~/.codex}/skills/<name>` to `current/<name>`;
  - leaves foreign entries untouched;
  - with `--from <checkout>`, links a checkout instead.
- **The skills' scripts become subcommands:**

  | Script | Becomes |
  | --- | --- |
  | secret-scan.sh | `prodcaptain secret-scan` |
  | greenfield-guard.sh | `prodcaptain guard greenfield` |
  | verify-approval.sh | `prodcaptain onboarding verify-approval` |
  | check-citations.sh | `prodcaptain onboarding check-citations` |
  | audit.sh | `prodcaptain audit-tests rank`, `merge`, `render` and `time` |
  | publish.sh | `prodcaptain audit-tests publish` |

**Names kept, for reconciliation:**

- the commit trailers `Factory-Run`, `Factory-Step` and `Factory-Issue` or `Factory-PR`;
- the issue markers `factory-item:`, `factory-intake:`, `factory-doc:` and `test-audit-key:`;
- the comment marker `<!-- factory:… -->`;
- the worktree claim folder `<git-dir>/factory-claim/`.

Existing projects and runs use these paths and formats, so a ProdCaptain run reconciles with the branches, PRs and issues they made, and the native skills and ProdCaptain can't both edit one worktree at once. The agent scratch folder is `<worktree>/.prodcaptain/`, so ProdCaptain's run files never collide with the native skills' `.factory/`.

## Journey workflows

Built-ins are in `code`, and agent roles are in *italics*. Each journey's steps and success conditions are in [journeys.md](journeys.md).

| Journey | Workflow | Shape |
| --- | --- | --- |
| J1 | `doctor`; `profile.init` inside J8 and J1b | `profile.init` → `doctor` checks (CLIs, sign-ins, `gh` access); `install-cli`, `account login` and `profile import` as fix actions; `prodcaptain setup` (diagnose, review, fix; #332) |
| J8 | `project-inception` | `profile.init` → *project-intake* (interactive) → *research* → *project-shape* → *solution-architecture* (interactive) → *security-baseline* (interactive) → `journey-builder` (setup mode) → *contract-doc-update* → `gate.contracts` → *implementation-plan* (interactive) → plan-review loop (*reviewer*, research budget) → `checks.confirm` (first the project's permissions, each tried once given, J1.8; then the plan's test commands; #198, #332) → `inception.apply` (labels and milestones, create only) → `plan-to-issues` → `profile.activate` → `onboarding.files` (the files the run leaves uncommitted, which **Save the contracts** saves, as in J1b; #191) |
| J1b | `onboard-project` | `profile.init` → assessment pinned to a base revision (*research*) → `checks.confirm` (on a first run, the project's permissions, each tried once given, J1.8; then the checks it found, skipped when the profile has a required one; #198, #332) → *security-baseline* → `journey-builder` (setup mode) → contract drafts → `gate.contracts` (D4) → `profile.verify` → `publish.structure` (the labels, milestones and Status option publication needs, created where missing; #184) → hand-off to one goal or issue. At the hand-off, for a chosen issue: `contract.check` of the documents it cites, then `contract.manifest` of those not approved → `gate.contracts`, skipped when all are approved. On an active profile, it reassesses: `profile.init` is skipped, no existing contract document is edited, and drafts and their gate run only for a missing role. `onboarding.finish` records the files the run leaves uncommitted; while origin's base branch doesn't hold them, **Save the contracts** is the first next action, and Develop issue and Feature intake wait for it (#191). With no required check, **Add a check** comes before Develop issue, which waits for it (#198). |
| J1b.8, J8.12 | `save-contracts` (hidden) | `claim.take` → `preflight.run` (read-only class: the worktree holds the files) → `onboarding.save@2` (the setup run's recorded files, unchanged) → `deliver.branch@2` (carrying exactly those files onto `docs/contracts-<run>`; an existing branch that holds any other change, or another version of one, is refused, and so is an index the commit would refuse) → `checks.run` (the secret scan only; #198) → `deliver.commit@2` (the tree it commits, or the commit it keeps on a resume, holds every pending file at its recorded version, and nothing else; #242) → `deliver.push` → `deliver.pr@2` (the same check, against origin's base and branch as they are then) → `onboarding.saved` (the pull request, in the setup run's folder) → `review.summary` → `claim.release`. Any other uncommitted change blocks it, and approvals stay, as they are by content. |
| J2 | `feature-intake`, then `architecture-design`, `standard-design` or direct | *feature-intake* → research loop (research budget) → path (automatic, or preset) → *research-codebase* → *solution-architecture* (interactive, architecture path only) → *contract-doc-update* (interactive) → `gate.contracts` → *implementation-plan* (interactive) → plan-review loop → `plan-to-issues`, with no pause before publication (D5). Direct path: `intake.briefToIssue` → `publish.validate` → `publish.issues`, linking the source issue when there is one. *feature-intake* maps each testing criterion to a check or test plan (#329), and the direct path and the design paths carry it into the issue. |
| J7 | `plan-to-issues` | `publish.structure` (plan reviewed at its current sha256, each production criterion with its own `**P<n>`; creates the `release` label, the profile's labels and milestones, and the configured Status option where missing, only adding) → `publish.prefetch` → drafter → `publish.validate` (refuses duplicates, unknown dependencies, missing acceptance, and a draft issue that drops a testing criterion's check or test plan from its plan, #329; a delivery item with no production criterion must say `No production criterion applies: <reason>`) → `publish.issues` (one at a time, at least 1 s apart, each with each testing criterion's check or test plan) → `publish.place` |
| J3 | `develop-issue` | [Pipeline: develop-issue](#pipeline-develop-issue-j3) |
| J4 | `review-pr` | `preflight.run` → `claim.take` → `fetch.pr` (with the required checks the PR's closing issue lists) → `review-cycle` → `review.readiness` → `comment.post` → `claim.release` |
| J3.8, J4.2 | `review-cycle` (hidden, #326) | reviewer → `review.bind` → challenger → `review.select` → loop (`budgets.remediation`) { `review.prompt@2` → *implementer* (`implement-cr`) → checks with repair → `handoff.validate` → `contract.check` → `deliver.commit` (`unchanged` for a round that changed no file; it then writes the round's part of the description, as `deliver.description` does) → `deliver.push` → `review.remediation` → `comment.post` → *verifier* (with `pr-body.md`, the description as GitHub has it, and `fix-handoff.json`) → `review.next` (`later_review`) → when it asks for one, the later review (#338): reviewer (`review.inputs` with the cycle, given `reported-problems.json` and `decided-problems.json`) → `review.bind` (`findings-<n>.json`) → challenger (`answers/decisions-<n>.json`) → `review.select` with the cycle, which ends the loop when it accepts nothing }; the readiness comment's `comment.post` writes the findings left as criteria into the description first. The fix round's handoff `review` gives the description's Summary, its proof, the evidence no step can produce (`missing_evidence`) and what only the operator can do (`operator_needed`); the agent never writes to GitHub. `review.next` counts a round with no file change, no proof and no description as resolving nothing; leaves a finding as a criterion not confirmed (`review-cycle.json` `unconfirmed`, then the issue's criteria record with the finding's ID) only when the fix step listed it in `missing_evidence`, the verifier answered `not_confirmable` naming the criterion, the run delivers an issue and the finding cites no `SEC-<n>` or the technology set; and parks the run `blocked` when every finding left is one the fix step named in `operator_needed`, with that work as the next action: `resume` starts another fix round, beyond the budget up to its ceiling, which checks it again. A failed or exhausted cycle's next action corrects the open pull request by hand and reviews it again with `review-pr`, never a re-run of the whole delivery. A blocked fix step, at `handoff.validate` or during its check repair, parks the run with a `resume` that runs the fix step again (`handoff.Rerun`). |
| J5 | (commands) | `stop`, `resume [--from <node>] [--role/--provider/--model/--account]`, `rerun`, `recover` (J5.10), `abandon` |
| J6 | `doc-triage` | on demand only, with nothing scheduling it (D2), and no worktree claim → `preflight.run` (read-only class) → `pin.verify` → `publish.structure` (`kind: docs`: the profile's labels, its docs label among them, and its milestones, created where missing, only adding) → `publish.prefetch` (each profile repository's labels, milestones and issues) → *drafter* (read-only, `project-status-doc-triage`) → `publish.validate` (refuses an item without evidence, or more than `doc_triage_max_items` items, before any issue; its next action resumes from the drafter) → `publish.issues` (one issue per item, with its `factory-doc:` marker and the docs label; an issue found by its marker is reused). Home shows the date of the last completed run. |
| J3b | `deliver-milestone` | `claim.take` → `preflight.run` → `milestone.awake` → `milestone.issues` → *report* (drafter, read-only) → `milestone.report` → `milestone.round` (the release-candidate branch, created or reused; J3b.9) → round, until approved { *designer* (interactive, `milestone-contracts`, between the git-move guards) → `handoff.validate` → `milestone.round_lists` (the designer's lists; lists that aren't valid go back to it, as an invalid handoff does) → `contract.manifest` → `gate.contracts`, both only when the designer changed a file } → `milestone.round_save` → round pull request, until merged { `deliver.branch`, `checks.run`, `deliver.commit`, `deliver.push`, `deliver.pr` } → `milestone.round_merge` → loop (at most 100 issues) { `milestone.next` → `milestone.deliver` (child `develop-issue`; sets it aside when it can't be delivered) → `milestone.merge` when auto-merge is on, which leaves a contract change waiting for approval, unless it only fills in what the round marked, or only adds lines that describe its issue to the architecture (ADR-027) } → `claim.release`, then the overview (J3b.10). A failure of `milestone.awake` is a warning, and the run goes on; a failure of the report's three steps fails the run before the first issue, with a next action. |
| J3b.7 | `approve-contracts` with `pr=<number>` | `contract.manifest` (the contract documents the pull request changes) → `gate.contracts` → `contract.merge`. No agent and no worktree claim; its one write is the merge. |
| J3b.11 | `promote-milestone` | the promotion pull request, opened or reused → a park until the operator merges it on GitHub → the promoted issues closed, and the outcome recorded on the milestone run. No agent and no worktree claim. |
| J9.1–J9.5 | `journey-builder` | loop (at most 200 turns) { *designer* turn → `journeys.render` → `form.ask` } → `journeys.write` → `gate.contracts` → `deliver.branch`, `deliver.commit`, `deliver.push`, `deliver.pr` (docs PR). In setup mode (`setup: true`, from J8 and J1b), **Done** runs only `journeys.write`, and the setup's gate approves the document. |
| J9.6 | (command) | `home --json`, which reads the document and draws each journey; no run |
| J9.7, J11 | `approve-contracts`, without `pr` | `contract.manifest` (the chosen documents only) → `gate.contracts` → `contract.continue`, only for a blocked run. No agent, no worktree claim, and no write to git or GitHub. |
| J10 | `run-skill` | `prompt.compose` → the chosen skill's role (edit class under the claim, with `guard.no_git_moves` around it; or read-only) → `handoff.validate` → `review.summary` |
| J10 (test audit) | `audit-tests` | no worktree claim → `preflight.run` (read-only class) → `pin.verify` → `publish.structure` (the run's label, created where `github.repo` lacks it, only adding) → `publish.prefetch` (`prodcaptain audit-tests rank` of the named reports) → *drafter* (read-only) reviews the top-ranked candidates per `test-audit-review`, skipped with no candidate → `publish.validate` (`prodcaptain audit-tests merge` and `render`; the report must pass `schemas/test-audit.json`, and a refusal's next action resumes from the review) → `publish.issues` (`prodcaptain audit-tests publish`: one issue per actionable finding, with its `test-audit-key:` marker; an open one found by its marker is updated or left alone) → `review.summary` (the report). No `handoff.validate`. |

### Generic run

1. **Start.** `prodcaptain run <workflow> [inputs]`:
   - checks the workflow's `prerequisites:` from the doctor registry, and refuses the start on a problem, before anything is written;
   - resolves the pins;
   - creates the run folder and snapshot;
   - takes the worktree claim if the workflow edits files;
   - starts the driver.

   It returns the run ID. With `--wait`, it blocks until the run parks or ends.
2. **Drive.** The driver executes steps from `state.json`, and appends to `events.jsonl` after every step event.
3. **Park or end.**
   - On a park, the driver writes the park record and exits.
   - On an end, it writes `completed`, or `failed` with `unresolved[]` and `next`. It releases the claim when the run is terminal, and exits.
4. **Continue.** `approve`, `answer`, `resume` or `resume --attach` records the input and starts the driver, back at step 2.

### Pipeline: develop-issue (J3)

1. **`preflight.run`** checks:
   - the profile;
   - `gh` access and scope;
   - billing per role;
   - the pinned CLIs;
   - a clean worktree;
   - at least one required check;
   - the issue's `Required checks:`: each a check of the profile (a missing runtime or device tool refuses nothing, #332);
   - in Local CI, that the repository is set up to honour it (#325);
   - that every contract the issue cites is approved at its current revision.
2. **`claim.take`,** then `pin.verify`, then `fetch.issue`. In a re-run, `fetch.issue` also gives the implementer the accepted findings the run it re-runs left unresolved, with their problem, remedy and invariant (`unresolved-findings.json`, #326).
3. **`contract.check`.** A changed contract parks the run as `blocked`.
4. **`deliver.branch`.** A new branch descends from `origin/<base>`, and an existing one is reused. An existing one that holds no commit `origin/<base>` lacks, here or on origin, such as one a run left when it stopped before its first commit, is moved to `origin/<base>`'s head, and the step's ok outcome says so in the run's events and driver log (#290). One with a commit of its own is never moved or deleted: off the base, it is refused as before. A branch another checkout is on is refused, naming that checkout.
5. **Implement.** Before any edit, a read-only *drafter* with the `criteria-commands` skill, given the issue and the commands the implementer's step will grant (`prompt.compose@2` with `commands_of`), lists each acceptance criterion whose verification needs a command the implementer can't execute, with the command and the reason. `criteria.commands` records them in `criteria-commands.json` and warns of them in the run's events and driver log, and `prodcaptain status` and the Run screen show the warning. The run goes on: nothing waits for the operator, the implementer is told not to try those commands, and `handoff.validate` adds each criterion to the implementation's criteria not confirmed (J3.10). A criterion that isn't word for word one of the issue's acceptance criteria, a whole task list item, bullet or numbered, read with its Markdown blocks so that none in a fenced or indented code block counts, at any list depth, when the issue has any, is left out and named in the warning, and each is recorded once. The drafter's failure, a usage limit, a missing CLI or one whose process doesn't start included, is a warning that the criteria weren't checked, so preflight doesn't check the drafter's CLI, and an answer an earlier attempt left is never read for a failed one. A drafter that writes to the worktree fails the run: a read-only step's permission violation is never a warning (P7). The drafter is told of no check registered as not applicable, which never runs. Each recorded criterion reaches the criteria not confirmed once: an agent's entry stands for it only when it names the whole criterion, a hyphenated word going on with it, and the outcome record and the description keep one entry for it whichever step, fix rounds included, names it again. The review cycle's fix step and verifier are told of the recorded criteria too: a finding whose only gap is proof from one of their commands goes to that criterion, as evidence no step can produce (J3.8), with its finding's ID on the criterion's one entry, and never parks the run. The run's record stands for the fix step's side of that agreement, so a fix step that asks the operator for that proof all the same is answered by the verifier naming the criterion (#68). Then `prompt.compose`, then *implement* (the implementer role, edit). An edit to a contract document that the issue needs is part of the change (ADR-020). When another project holds the contracts (ADR-018), it can't be, and the handoff is blocked. Its handoff lists each problem the agent found and didn't fix, and each acceptance criterion it couldn't confirm (#289). An agent blocked on something it couldn't run runs again once that is fixed, with its edits kept, told what changed (#332).
6. **Check repair.** `checks.run` runs every required check, the issue's included, on the candidate tree, each runtime check after its setup tasks. On failure, a repair turn runs in the same session, within the check-repair budget. Before it, the run prepares the tools and versions the checks need, within the project's permissions. A failed check is classified as a setup failure or a code failure; a setup failure is repaired and run again within its own budget of 2 per check, spending none of the check-repair budget, and one whose repair changes nothing is a code failure. A repair never changes a check's command, required flag or permissions. A check that can't run is recorded as not run with its reason, never as a pass. When a required one can't run, nothing is committed: the run parks as `blocked` with an outstanding requirement, keeps its patch and evidence, and its delivery is pending (#332).
7. **Guards.** `guard.no_git_moves` and `guard.scope`, then `handoff.validate`. A blocked handoff parks the run as `blocked`. `contract.check` then runs again: each cited contract must be at the revision the implementer was given, at the point where the branch leaves the base branch. The branch's own edit of one passes, and is approved before it is auto-merged (J3b.4).
8. **Deliver.**
   - `deliver.commit`: `checks.require` requires a pass of every required check, the issue's included, and of `secret-scan`, on the exact tree it commits, and records each one's ID, result, skipped tests, log and artifacts; the commit carries the `Factory-*` trailers.
   - `deliver.push`: never forced, and never to the base branch.
   - `deliver.pr`: reuses an open PR. When the handoff lists criteria not confirmed, the PR's body names the issue as `Part of #<n>`, never with a closing keyword, so the merge doesn't close it. Only ProdCaptain writes the description: it replaces its own block and keeps every byte outside it, and on a PR with no such block it never writes over a person's text (#326).
9. **The `review-cycle` loop,** within the remediation budget. Each round:
   1. *review* (reviewer, read-only), which also receives each problem a step of the run reported and didn't fix, and makes it a finding or rejects it with a reason; a fix step's goes to the later review below; then *challenge* (challenger, read-only);
   2. `review.select` binds decisions to HEAD, and forces findings that cite `#technology-set` or `SEC-<n>` to accepted;
   3. if any finding is accepted: *remediate* (edit), check repair, the guards, then commit and push, which require every required check, the issue's included, to pass again on the new tree, each runtime check after its setup tasks; then *verify* (verifier, read-only). A fix step's handoff can say what the description must say (#326): ProdCaptain then writes its block again from the latest handoffs, the closing keyword or `Part of #<n>`, the criteria not confirmed, the contract edits, the user guide and the evidence included, and *verify* reads the description as GitHub then has it, read again after every round, whether or not ProdCaptain wrote it. A blocked fix step parks the run with a `resume` that runs it again and keeps the earlier steps, as the PR is open: never an abandon and a re-run. A fix step's handoff can also name an accepted finding, a section of the block and an exact line to replace or remove (#344): ProdCaptain validates it against the finding, changes only that line, leaves it alone with the reason when it changed by hand, is missing or matches more than once, never edits the criteria not confirmed, and gives the verifier the description read back from GitHub; the final sync keeps the correction. A round that changes only the description commits nothing, and the head stays the one the checks passed on. A finding whose only remedy left is evidence no step can produce, for an acceptance criterion of the issue, becomes a criterion not confirmed when the fix step says what is missing and why and *verify* agrees that no file edit is left, naming the criterion; evidence a registered check can produce never does. Any other finding no step can fix doesn't stop the fixes of the others, and the run then parks, naming it and what the operator must do; `resume` checks it again;
   4. `review.next`. With every accepted finding resolved and a problem a fix step reported with no outcome, it asks for the *later review* (#338): *review* again (reviewer, read-only, a fresh session) at the head the cycle ended on, given the problems with no outcome and those that have one, with their reasons, so a reworded one is rejected as decided; then *challenge* (challenger, read-only) of the findings it makes, and `review.select` of them. The accepted ones go to the next round, within the same budget, whose verification checks them with the earlier ones; with none accepted, the cycle is done, and a rejection uses no round. Rounds count across the run, so the loop always ends: a later review follows only a round, and accepting a finding after the last round of the budget fails the run with `remediation_budget_exhausted`, naming it. The later review after round `<n>` is kept in `findings-<n>.json` and `answers/decisions-<n>.json` beside the first review's, and `review-cycle.json` lists it with the SHA-256 of each, so the selection, the earlier findings, decisions, verifications and problem outcomes all stay, and a resume never selects it twice. `review.next` asks for it only when the workflow says it runs it (`later_review`): a run pinned before it resumes with its own workflow.
10. **Readiness.** `review.readiness`, which refuses while a reported problem has no outcome. An optional check that couldn't run is shown as not run and never refuses readiness, including when a fix step reports it after the last review (#332). In a run pinned before the later review, a fix step's problem has none: with the PR open and its checks passed, its next action is `review-pr` on the PR, whose review receives those problems from the latest earlier run on it, never a re-run of the delivery (#326). Then `comment.post`, which posts the readiness comment once, found by its marker. The readiness comment lists each check's result, skipped tests, log and artifacts, by their path in the run folder and their sha256, each reported problem with its outcome, and the criteria not confirmed. Then `claim.release`, and the run completes with the PR at readiness.

## Restart and recovery

| Failure | What remains | Recovery |
| --- | --- | --- |
| Driver crash, reboot, or sleep in the middle of a step | `state.json` at the last boundary or flush; the incomplete step; the agent's process group recorded | The run shows `interrupted`. `resume` kills the orphaned group if its start time matches, then re-runs the step. A built-in reconciles first. An agent step never reattaches to a conversation its interrupted attempt started (J5.3), and edit steps keep the worktree edits. |
| Operator Stop | `stopped`; the files, commits and PR stay | `resume`, or `abandon` (no rollback) |
| Agent CLI failure that isn't quota | the step `failed`, with `failure_kind` and the end of stderr | `resume`, optionally with another role, provider, model or account (recorded in the pins), or `rerun` |
| Quota, with another account available | — | Automatic switch: same provider and model, a new session, recorded |
| Quota, no account left | parked as `quota{resets_at}` | `resume` after the reset. Inside `deliver-milestone`, the driver waits it out. |
| A child of a milestone run that can't be delivered (#205) | the issue set aside; the child `abandoned`, with its `uncommitted.patch`, commits, branch and PR | The milestone run goes on by itself. Later, fix the cause, then `prodcaptain rerun <child>` |
| Three issues set aside in a row, a worktree that can't be cleaned, or a cause that affects every issue (#205) | the milestone run `failed`, with its results so far | Fix the cause, then `resume` |
| A release-candidate name held by a branch the milestone didn't record, twice (#324) | the milestone run `failed` before its round | Rename or remove one of the two branches, then `resume` |
| A promotion pull request not merged yet, or whose branches moved (#324) | `promote-milestone` parked as `blocked` | Merge it on GitHub once its checks pass, or resolve the conflict on the release-candidate branch, then `resume`, which records the outcome and closes the promoted issues |
| A pull request that changed during **Approve and merge**, or that GitHub refuses to merge (#205) | the pull request, open; the approval only if it was already recorded | Review the new changes at the gate; or fix what GitHub reports, then `resume` |
| Check failure after the repair budget | `failed`, with the unresolved checks and the next action | Fix the code or the profile's check, then `resume` |
| Secret-scan findings (#322) | parked as `blocked`, each finding by path and line; the run's edits in the worktree | Decide each one at **Review secret-scan findings**: remove a real secret, or merge the allow list's entry on the base branch; then **Rescan and resume** (`resume`). When the run can't resume, `rerun`, which reuses the branch and PR |
| Remediation budget spent, or a finding no step can fix (#326) | `failed`, with the unresolved findings; or parked as `blocked`, naming the finding and what the operator must do | The shortest next action that keeps the work: `resume` after the operator's fix, which checks the finding again; never abandon and `rerun` while the PR is open and its checks passed. A `rerun` gives its implementer the accepted findings the last run didn't fix |
| Contract changed during the run, other than by its own pull request | parked as `blocked` at `contract.check` or `checks.require` | Approve the new contracts (a new design run), then `resume` |
| A contracts agent blocked, such as on a role the profile doesn't map (#182) | parked as `blocked` at its `handoff.validate`, with `rerun` | Fix the cause, such as mapping the role, then `resume`: the agent step runs again from its prompt, with the profile as it is then, as `--fix-handoff` sends an invalid handoff back. The run keeps its brief, research and architecture. |
| No required check (#198) | parked as `blocked` at `preflight.run` | **Add a check**, which saves it and resumes the run |
| A worktree that isn't clean at preflight, or an issue's branch another checkout is on (#319) | parked as `blocked` at `preflight.run` or `deliver.branch`, naming the checkout and each changed or untracked path, or the other checkout, live or stale | **Recover the worktree** (`prodcaptain recover <run>`), which saves the changes, then cleans the checkout, or removes a stale registration of the branch once the operator confirms, then resumes the run; when it can't resume, `rerun` |
| A setup run's files, uncommitted (#242) | parked as `blocked` at `preflight.run`. When its fix is one `save-contracts` run, it releases the worktree claim the run holds itself, as the run has edited nothing. When two setup runs left files, no save can take them, and the run keeps the claim. A milestone run's child holds none and offers no save: the claim stays the milestone run's, which fails at that issue, as every child would block. A base branch git never fetched in the checkout is fetched first, then `resume` says how to save. | **Save the contracts**, which takes the claim, after the steps the block lists before it; with two setup runs' files, or under a milestone run, commit them yourself and open a pull request. Merge it and update the checkout, then `resume` the run, or the milestone run, whose `preflight.run` takes the claim again, or blocks naming the run that holds it |
| No contract roles (#182) | parked as `blocked` at `contract.roles`, before the claim | **Set up contracts**, then `resume`, which keeps the goal |
| Drafts refused at `publish.validate` (#184) | `failed`, with the problems recorded in the run's `publish/refused-drafts.md` | `prodcaptain resume <run> --from <path>/drafter`: the drafter, a read-only step, drafts again from the plan as it is then, told the problems; the run keeps its brief, research, architecture, contracts and plan review. A corrected plan is reviewed again first, as `publish.prefetch` parks a plan changed since its review. |
| GitHub refuses to create a label, milestone or Status option at `publish.structure` (#184) | `failed` before any issue is created, naming the item and its fix | Create the item or grant the permission, then `resume`: the step reads what exists again and creates only what is still missing |
| GitHub rate limit (403 or 429) | — | The built-in waits for `retry-after`, else 60 s, backing off up to 15 min. After that the step fails, `resume` continues it, and publication continues from its ledger. |
| A runtime or device that can't start, a failed runtime probe, or a missing Lima, Xcode or Android tool (#258, #259, #332) | the check not run, with its reason; when it is required, the run parked as `blocked` at the checks with an outstanding requirement, its patch and evidence kept, and the delivery pending | **Fix setup** (`prodcaptain setup --for=<run>`): once the check can run, the run continues by itself with the same run ID from that check; when the base branch moved, the required checks run again on the updated tree |
| An agent blocked on something it couldn't run (#332) | parked as `blocked` at `handoff.validate`, its edits kept | **Fix setup**; once fixed, the agent's step runs again with its edits kept and is told what changed. When the cause isn't setup, it says so and offers the action that fits |
| A driver crash with a VM, service or device running (#258, #259) | `runtime.json`, and what it records still running | `stop`, `resume` or `abandon` first stops what `runtime.json` records, matched by name, ID and start time |
| Run folder lost | git and GitHub keep the record | `prodcaptain run` again: everything is reused or skipped by its key (below) |
| `watch` or extension crash | nothing; runs are unaffected | The extension restarts `watch`, and the webview asks for a fresh snapshot |
| Upgrade in the middle of a run | the run's `snapshot/` | `resume` with the new binary |
| `prodcaptain update` interrupted | the current binary, or `prodcaptain.prev` beside the new one | Run `update` again. To roll back, rename `prodcaptain.prev` into place. |
| Release interrupted between build and publish | `dist/<tag>/`, and the report once accepted | Run `release publish` again. If the tree changed or the tag moved, build again. |

**Idempotence keys:**

| Write | Key | Before writing |
| --- | --- | --- |
| Commit | `Factory-Step: <run>/<step>/<attempt>` | Skip when HEAD already carries this step's trailer |
| Push | the SHA that was read | Push that SHA, never force, and check that the push URL matches the fetch identity |
| PR | the head branch | Reuse an open PR on the right base; a closed or merged one counts for nothing, and a new PR is opened (#217) |
| Issue | `factory-item: <sha7(plan)>/<item_id>`, `factory-intake:` or `factory-doc:` | Search a fresh `gh issue list`, under the publish lock in `~/.prodcaptain/locks/` |
| Issue (test audit) | `test-audit-key: <key>` | Search a fresh `gh issue list` of the open issues with the run's label, under the publish lock; update the issue that carries the marker, or leave it alone when it already says the same |
| Comment | `<!-- factory:<run>:<step>:<attempt> -->` | The list fails closed. After posting, the comment's ID is stored in `delivery.json`. |

## Storage and data

`PRODCAPTAIN_HOME` overrides `~/.prodcaptain`, for tests and acceptance.

| Path | Contents | Written by | Notes |
| --- | --- | --- | --- |
| `~/.prodcaptain/config.json` | User settings: accounts (label, folder, billing, order), model lists per provider (stored once edited; until then read from the pins, ADR-016), role defaults, loop budgets | CLI (`config set`, `account …`) | Atomic, under `flock`; never tokens |
| `~/.prodcaptain/accounts/<provider>/<n>/` | Sign-in folders for accounts 2 and 3 | the provider's own CLI only | ProdCaptain creates the empty folder |
| `~/.prodcaptain/projects/<id>.json` | Profiles (format version 1) | CLI, `profile.*` built-ins | Never committed |
| `~/.prodcaptain/setup/<project>.json` | The repairs ProdCaptain made, each with its run and the versions it depended on, and the outstanding requirements with the deliveries waiting for them | runs, `prodcaptain setup` | Atomic, under `flock`. Safe to delete: the next run works the repairs out again, and an answer is asked again |
| `~/.prodcaptain/setup/working/<project>.json` | The diagnosis or fix at work for the project (#350): its form, the check it is on, and its process, by PID and start time, which `setup --stop` interrupts | `prodcaptain setup --diagnose` and `--fix` | Atomic; one at a time per project, under `flock` of `<project>.json.lock`. Removed when the work ends; one whose process has ended is no work in progress |
| `~/.prodcaptain/setup/output/<project>/<check>.out` | What the check reported, when the last diagnosis that ran it found it failing because of the project's code | `prodcaptain setup --diagnose` and `--fix` | Overwritten by the next diagnosis that finds a code failure, and removed by one that finds anything else. Safe to delete |
| `~/.prodcaptain/runs/<project>/<run-id>/` | One run (below) | driver or attach, under the run lock; CLI for approvals and answers | Kept until the operator deletes them |
| `~/.prodcaptain/approvals/<project>/<manifest-sha>.contracts.json` | Contract approvals reused across runs | `approve` | Bound to the sha256s and `git_sha` |
| `~/.prodcaptain/criteria/<project>/<issue>.json` | The acceptance criteria a delivery couldn't confirm, with their run, pull request and outcomes (J3.10) | `deliver.pr`, `review.readiness` (again, from the same handoff), `prodcaptain criteria` | Atomic, under `flock`; kept when the run is deleted |
| `~/.prodcaptain/state/quota.json` | Per account: exhausted until | drivers | `flock`, shared across runs |
| `~/.prodcaptain/state/cli-releases.json` | The newest published version of each pinned CLI, and when it was checked (SEC-2) | `doctor`, Home and run start | `flock`; at most one check a day |
| `~/.prodcaptain/state/dismissed.json` | The key of the newer-release warning the operator dismissed on Home (SEC-2) | `dismiss` | Written atomically; one key, the latest |
| `~/.prodcaptain/locks/` | Publish lock per project; `writes.lock`: when the last GitHub write ended | `publish.issues`; the gh and git write wrappers | `flock`. `writes.lock` is held across the 1 s gap and the write, so every process's GitHub writes run one at a time |
| `~/.prodcaptain/skills/<version>/`, `current` | Extracted skills | `skills link` | |
| `~/.prodcaptain/cli/<provider>/<version>/` | ProdCaptain's verified copy of each pinned agent CLI, with `install.json` | `install-cli` | Never on `PATH`; never updated in place |
| `~/.prodcaptain/tmp/` | Downloads and extraction in progress | `install-cli` | Safe to delete |
| `~/.prodcaptain/checkhome/<project>/` | `HOME` for sandboxed checks: build, module and test-tool caches | check children | Safe to delete |
| `~/.prodcaptain/lima/` | `LIMA_HOME` of the projects' VMs: each VM's disk, with its image cache (ADR-024) | the run, through `limactl` | Never the operator's `~/.lima`. `limactl delete prodcaptain-<project>`, under this `LIMA_HOME`, frees it |
| `/tmp/prodcaptain-<uid>/<24hex>.sock` | Control sockets for interactive steps in a terminal | attach process | Not under `PRODCAPTAIN_HOME`, so the path stays under 104 bytes. The folder must be a real directory owned by the user, mode 0700; sockets have mode 0600. |
| `<git-dir>/factory-claim/owner.json` | Worktree claim | `claim.take`, `claim.release`, an edit run's `preflight.run` | Shared with the native skills on purpose |
| `<worktree>/.prodcaptain/runs/<run-id>/` | What an agent reads during a step: inputs and scratch copies | built-ins | Added to `.git/info/exclude` |

Inside a run folder:

```text
<run-id>/
├── run.json             written once: workflow, params, binary version/commit, project, worktree, parent, created_at
├── snapshot/            workflows/ skills/ schemas/ + manifest.json (sha256 per file)
├── pins.json            roles, account order, models, efforts, budgets, CLI version/path/source, profile sha256; changes[]
├── state.json           engine state + status + park{kind, step, reason, next, data}
├── events.jsonl         {seq, ts, type, path[], data}, tailed by watch
├── metrics.json         per step attempt: outcome, duration, usage, account
├── driver.log           driver stdout/stderr
├── lock                 run lock (flock + PID); closed marker on abandon/complete
├── steps/<step-path>/   prompt.md, inputs.json (path + sha256), stdout.jsonl, stderr.txt, output.json, provenance.json
├── checks/<tree-sha>/   <id>.json, <id>.out, <id>/ (certification; <id>/ holds its artifacts, such as screenshots)
├── agent-checks/        <id>.json (sandboxed, not evidence)
├── approvals/           contracts.json
├── answers/             <n>.json (journey builder)
├── asking.json          {"in": "box"|"terminal"}: where the run's interactive steps ask (ADR-019)
├── questions/           <step>.json: an interactive step's session, questions, replies and answers (box and terminal)
├── activity.json        {step, doing, at}: what the agent of a step that asks in the box is doing (ADR-019)
├── independence.json    reviewer/challenger families and status
├── delivery.json        ledger: branch, commits, PR, comment IDs, issues created
├── secret-review.json   the operator's decision on each secret-scan finding, by path, line and the line's sha256, never its value (J3.11)
├── runtime.json         the VMs, services, forwarded ports and devices the run started, each with what identifies it; stopped whenever the driver exits
├── milestone.json       a milestone run's issues, each with its result and reason; its release-candidate branch; its promotion's pull request and outcome
├── issue-report.json    a milestone run's report on its issues, or why it isn't valid
├── criteria-commands.json  a delivery's acceptance criteria that need a command the implementer can't execute, each with the command and the reason, found before the implementation, or why they weren't checked (#68)
├── round.json           a milestone run's round: its issues, its lists, the documents it approved, its pull request, or why there is none (J3b.8)
├── round/<sha256>       the text of each document the round approved, which its parts marked to be filled in later are checked against
├── contracts-settled.json  the run's approved documents are merged to the base branch: Reopen never goes back to its gate
├── uncommitted.patch    a child set aside: the changes it left uncommitted (#205)
├── recovered/<n>/       what a worktree recovery saved: the staged and unstaged changes, the untracked files and their paths (J5.10)
└── readiness.json, summary.json
```

## Processes and environment

ProdCaptain itself runs no container. A project that configures a runtime has its containers in its own VM, and only while a run needs them ([Project runtime and test devices](#project-runtime-and-test-devices)).

| Process | Reads and writes | Environment |
| --- | --- | --- |
| VS Code extension host | nothing directly: everything comes through `prodcaptain` commands and `watch` | the optional `prodcaptain.path` setting |
| `prodcaptain <command> --json` | reads `~/.prodcaptain/**` and the worktree's git state; writes only through `internal/app` | `PRODCAPTAIN_HOME`, optional |
| `prodcaptain watch --json` | reads the run folders and `config.json`; writes nothing | `PRODCAPTAIN_HOME`, optional |
| Run driver | its run folder (holding the lock), the worktree (holding the claim), `quota.json`, the approvals (read) and the publish lock. It runs `git`, `gh`, `claude`, `codex`, and `/usr/bin/sandbox-exec` on macOS or `prodcaptain internal sandbox-init` on Linux; in a milestone run `/usr/bin/caffeinate` and `/usr/bin/pmset` on macOS, or `/usr/bin/systemd-inhibit` on Linux; for a project with a runtime `limactl`; and for a mobile check `xcrun simctl`, `idb`, the Android `emulator` and `adb`. It serves the check service on its own socket, `/tmp/prodcaptain-<uid>/<24hex>.check.sock`, apart from the control socket, during edit steps and certification checks. | To agents it passes `CLAUDE_CONFIG_DIR` or `CODEX_HOME` per account, `PRODCAPTAIN_CONTROL_SOCKET`, `_RUN_ID`, `_STEP_ID`, `_ATTEMPT_ID` and `_TOKEN`, and `PRODCAPTAIN_EXECUTABLE`; to an edit step's agent, the check service's `PRODCAPTAIN_CHECK_SOCKET`, `_RUN`, `_STEP` and `_TOKEN` |
| `/usr/bin/caffeinate -i -w <driver's process ID>` (macOS), or `/usr/bin/systemd-inhibit … <self> internal wait-pid <driver's process ID>` (Linux) | nothing | started by a milestone run's driver; ends with it |
| Attach process | the same as the driver, for one interactive step. It owns the control socket and the foreground terminal. | as the driver |
| `prodcaptain internal ask-hook pre\|post <run-dir> <step>` | the step's record in `<run>/questions/`: `pre` reads it, and defers or answers the question tool; `post` adds the answers given in a terminal | started by Claude as a hook of the step |
| `prodcaptain internal permission-host` | nothing: an MCP server on stdin and stdout that denies every permission prompt | started by Claude for a step that asks in the box |
| Agent CLI children | their own process group, `cwd` at the worktree, a per-step timeout. Sessions live under the account's `CLAUDE_CONFIG_DIR/projects/` or `CODEX_HOME/sessions/`. | the cleaned environment ([Agents, roles and accounts](#agents-roles-and-accounts)) |
| Check children (`sandbox-exec -p <profile> /bin/sh -c <check command>` on macOS; on Linux, `prodcaptain internal sandbox-init`, PID 1 of the check's namespaces, then `/bin/sh -c <check command>` as the operator's uid with no capabilities) | the worktree; `HOME` is `~/.prodcaptain/checkhome/<project>/` | only `PATH`, `LANG`, `TERM`, `TMPDIR`, `USER`, `LOGNAME`, `SHELL` and `LC_*`, plus `xcrun_db` (macOS only), `GRADLE_USER_HOME`, `GRADLE_OPTS` and `PRODCAPTAIN_IN_SANDBOX=1`; a mobile check also gets its devices' ID and serial (`PRODCAPTAIN_IOS_UDID`, `ANDROID_SERIAL`), and the control socket with a token of its own, for `prodcaptain device` |
| The project's VM (`limactl`, Lima's host agent and the guest) | its own disk under `~/.prodcaptain/lima/`, and the worktree's files without `.git` | started by the run that first needs it; stopped whenever the driver exits |
| Runtime children: checks, tasks and `exec` commands in the guest, and their containers on the guest's Docker Engine | the worktree's files and the guest; the run's own services | only the check's or task's own variables; no credentials and no Docker socket of the Mac |
| Test devices: the simulator `prodcaptain-<project>`, and an emulator started read-only from the profile's AVD | the app the run installs, and its data | booted by the run when a mobile check needs them; shut down whenever the driver exits |

- **Test overrides:** `PRODCAPTAIN_GH`, `PRODCAPTAIN_CLAUDE`, `PRODCAPTAIN_CODEX` and `PRODCAPTAIN_CLOCK_FILE`.
- **Concurrency:**
  - Different worktrees run in parallel.
  - Within a worktree, one run that edits files at a time, guarded by the claim. `claim.take` takes it, and an edit run's `preflight.run` takes it again each time it runs, as it releases the claim the run itself holds when it blocks and its fix is a `save-contracts` run (#242). A claim a milestone run lent its child stays the milestone run's. Read-only workflows such as `doc-triage` can run beside it.
  - Shared files are guarded: `quota.json` and `config.json` by `flock`, approvals by atomic create, and publication by the publish lock.

## Repository and package layout

See [ADR-011](adr/ADR-011-repository-layout-and-module-path.md) and, for the names, [ADR-022](adr/ADR-022-rename-to-prodcaptain.md) and [ADR-030](adr/ADR-030-earlier-names-leave-the-files.md). It is one repository, `lbardelli/prodcaptain`, with module path `prodcaptain` (D6).

```text
prodcaptain/
├── go.mod                  module prodcaptain · go 1.27.0 · toolchain go1.27.5
├── embed.go                package prodcaptain: //go:embed skills workflows schemas → Content fs.FS
├── vsix_release.go         package prodcaptain, build tag release: //go:embed vscode/dist/prodcaptain.vsix → VSIX
├── cmd/prodcaptain/           main.go → internal/app.Main
├── internal/
│   ├── app/                command dispatcher, flags, JSON envelope; one function per command; view models, pickers, terminal specs
│   ├── runs/               run folder, snapshot, pins, lifecycle, status, driver spawn, watch
│   ├── engine/             absorbed AR packages + NOTICE (MIT)
│   ├── agentcli/           absorbed AR adapters (claude, codex, shared), pins.go, quota classifiers, environment cleanup, testdata per CLI version
│   ├── accounts/           account registry, sign-in status, quota.json, rotation, path guard
│   ├── install/            install-cli
│   ├── steps/              built-in registry types only; versioned names
│   ├── factory/            each of these registers its own built-ins: checks/ claim/ contract/ deliver/ design/ fetch/ form/ guard/ handoff/ inception/ intake/ milestone/ onboarding/ prompt/ publish/ review/; these register none: acceptance/ criteria/ sandbox/ secretscan/ selection/ testaudit/
│   ├── lima/               a project's runtime (ADR-024): its Lima VM, the worktree's copy in the guest, guest commands, the probe, runtime.json and its cleanup
│   ├── profile/            profiles, user settings, merge and pins, format version and import
│   ├── schema/             JSON Schema subset validator + per-schema rules
│   ├── journeys/           journeys draft model, IDs, rendering, graph model
│   ├── doctor/             one check registry (doctor, preflight.run, run start), leak check, sandbox self-test
│   ├── ghx/ gitx/          gh and git wrappers: write pacing, rate-limit handling, test stubs
│   ├── gotest/             reads go test -json as it streams: the tests' output as text, each test's end, a check's skipped tests (#289)
│   ├── content/            tests only: the embedded content, the dependencies, the build and the formatting of the whole module
│   ├── extension/          extension install: writes the root package's embedded VSIX and runs code --install-extension
│   └── update/             prodcaptain update
├── skills/<name>/          imported skills + ProdCaptain's own (embedded; see Embedded content and native skills)
├── workflows/              <name>-vX.Y.yaml (embedded)
├── schemas/                imported handoff schemas + ProdCaptain's own, draft-07, Codex-strict where agents write them
├── testdata/snapshots/     workflow trees of shipped releases
├── vscode/                 package.json, package-lock.json, src/ (shim), webview/ (React), esbuild config, tests
├── tools/release/          release tool (not shipped; darwin only)
├── tools/linuxsuite/       the Linux container suite's Go driver, its pinned image digests and toolchain sha256s, and its fixtures (not shipped; ADR-033)
├── release/allowed_signers public half of the release key (also embedded)
├── docs/                   brief, journeys, architecture, adr/, user-guide.md, wiki/, maintainers/, media/, design/
└── .github/                dependabot.yml, workflows/ (CI, release verification), rulesets/ and protect.sh (repository settings)
```

**Dependency allowlist.** A test checks three module graphs separately:

| Graph | How it is read | Allowed modules |
| --- | --- | --- |
| The binary | `go list -deps -f '{{with .Module}}{{.Path}}{{end}}' ./cmd/prodcaptain` | `gopkg.in/yaml.v3`, `github.com/pelletier/go-toml/v2`, `github.com/google/uuid`, `github.com/mattn/go-isatty`, `golang.org/x/sys`, `github.com/rogpeppe/go-internal` |
| The tests | the same command with `-test ./...` | those, plus `github.com/google/go-cmp` |
| `go.mod`'s requirements | `go.mod` | those, plus govulncheck's tool modules, which the `tool` directive adds as indirect requirements: `golang.org/x/vuln`, `x/mod`, `x/sync`, `x/telemetry` and `x/tools` |

No tool module may appear in the binary graph or the test graph. The binary and test graphs are read for the host and also with `GOOS=linux` for `amd64` and `arm64` ([ADR-031](adr/ADR-031-linux-platform-support.md)).

**OS-specific files** ([ADR-031](adr/ADR-031-linux-platform-support.md)). Only four concerns have per-OS files, each a `_darwin.go` and `_linux.go` pair with one shared interface:

| Concern | Files |
| --- | --- |
| Process identity | `internal/engine/interactive/identity_*.go`, `internal/engine/exec/process_exit_*.go`, `internal/devices/companion_darwin.go` |
| Terminal control | `internal/engine/interactive/terminal_*.go`, `internal/ptytest/ptytest_*.go` (tests only) |
| Power management | `internal/factory/milestone/awake_*.go` |
| Check isolation | `internal/factory/sandbox/seatbelt_darwin.go`, `namespaces_linux.go`, `selftest_*.go` |

`tools/release` is constrained to darwin as a whole. A test in `internal/content` lists every OS-constrained file against this table, and fails on any other.

## Checks

ProdCaptain's checks run twice: on the operator's Mac, and in hosted CI on each pull request ([ADR-026](adr/ADR-026-hosted-ci-and-protected-refs.md)).

- **Where the certification checks run.** ProdCaptain's own checks are factory-run certification checks, run on the operator's Mac in the sandbox, like any project's.
- **The profile.** While the native skills build ProdCaptain, the checks belong to the profile in the earlier format, `~/.factory/projects/prodcaptain.json` (D9). After the switchover, they belong to a ProdCaptain profile for ProdCaptain, which the leak check allows ([ADR-012](adr/ADR-012-leak-check-product-vocabulary.md)).

| Check ID | Command | Network |
| --- | --- | --- |
| `deps` | `go mod download && npm --prefix vscode ci` | yes |
| `go-vet` | `go vet ./...`, and no file that `gofmt` would change | no |
| `go-test` | `go test -json ./...`, with `"skips": "go-test-json"` | yes: its tests serve on localhost, which the check sandbox blocks without network |
| `govulncheck` | `go tool govulncheck ./...`, in text mode; a reachable vulnerability fails | yes, for the vulnerability database |
| `leak-check` | `go run ./cmd/prodcaptain doctor --leak-check` | no |
| `vscode-test` | typecheck; the command-table test; the webview tests against recorded JSON envelope and `watch` fixtures; `@vscode/test-cli` against a real `prodcaptain` binary | yes, while `@vscode/test-electron` downloads VS Code into the check home |
| `secret-scan` | the reserved secret scan | no |
| `go-vet-linux` | `CGO_ENABLED=0 go build ./cmd/prodcaptain` and `go vet ./...`, with `GOOS=linux` for `GOARCH=amd64` and `arm64` | no |
| `govulncheck-linux` | `go tool govulncheck ./...` with `GOOS=linux` for `GOARCH=amd64` and `arm64`; a reachable vulnerability fails | yes, for the vulnerability database |
| `linux-suite` | `go run ./tools/linuxsuite`, a runtime check in ProdCaptain's own VM: the Go tests, installation, `doctor`, the representative workflow and the refusal container, in the Ubuntu 24.04 and Fedora 44 containers as a non-root user (arm64) | yes, to pull images and toolchains |
| `vscode-test-linux` | `go run ./tools/linuxsuite --part vscode`, a runtime check: the extension's `@vscode/test-cli` suite against the Linux binary, under Xvfb, in both containers | yes, while `@vscode/test-electron` downloads Linux VS Code |

**The Linux container suite** ([ADR-033](adr/ADR-033-linux-container-suite.md)). One Go driver, `tools/linuxsuite`, talks to `docker` through argv only, and runs the same parts locally and in CI:

- **Images:** `ubuntu:24.04` and `registry.fedoraproject.org/fedora:44`, pinned by digest in its source. Packages and the non-root user are set up through `docker exec` argv, never shell scripts or Dockerfile `RUN` lines (D11). The official Go `go1.27.5` and Node.js 24 tarballs are downloaded on the host, checked against sha256 values pinned in its source, and copied in, with the worktree's files without `.git`. It prints a notice when a pinned digest is older than 30 days; a new one is recorded by hand.
- **Container options:** `seccomp=unconfined`, `apparmor=unconfined` and `systempaths=unconfined`, so the check sandbox can make namespaces and mount `proc`. The refusal container keeps Docker's defaults, where namespaces can't be made, to show that `doctor` and editing runs refuse.
- **Parts,** each as a non-root user: `go test ./...` with real namespaces, the process and attach tests through a pseudo-terminal, and the sandbox boundary tests (planted credentials, a stub Secret Service on a private session bus, a listener outside the sandbox); installation from a fixture release signed with a throwaway key; `doctor --json`; the representative workflow, under the build tag `linuxsuite`, with fixture agents, the recording `gh` stub and a check that fails once; the refusal container; and the extension under Xvfb. Containers are named `prodcaptain-linuxsuite-<distro>-<part>` and removed on start and exit, so each part can run again.
- **On the Mac** (*operator*, 2026-12-31): ProdCaptain's profile has the runtime (`runtime: lima`, with network), whose setup task sets the guest's `kernel.apparmor_restrict_unprivileged_userns=0`. `linux-suite` and `vscode-test-linux` run there, on arm64; the amd64 legs run in CI. On a Linux workstation, the driver runs directly, not as a profile check.

- **Hosted CI.** `.github/workflows/ci.yml` runs `go-vet`, `go-test`, the secret scan, `vscode-test` and `govulncheck`, and checks the workflows themselves. The Go and extension jobs run on macOS arm64. It has no secret and a read-only token. The leak check stays on the Mac, because its terms name private projects. A pull request into a milestone's release-candidate branch (`RC/…`) from one of the repository's own branches runs none of the macOS jobs, as the Mac certified its exact tree; the promotion pull request into the base branch runs every job, and `CI result` stays required there; one from a fork runs every job, whatever its target ([ADR-028](adr/ADR-028-milestone-release-candidate-branch.md)).
  - **Linux** ([ADR-033](adr/ADR-033-linux-container-suite.md)). The `supply-chain` job on `ubuntu-24.04` also vets and cross-builds for `linux/amd64` and `linux/arm64`, and runs govulncheck for all three targets. A `linux` job matrix, runners `ubuntu-24.04` and `ubuntu-24.04-arm` × distributions `ubuntu-24.04` and `fedora-44`, runs on pull requests only: each leg sets the host's userns sysctl in one command, then runs `go run ./tools/linuxsuite --distro <distro>`, with `contents: read`, no secret and actions pinned by commit. The arm64 legs run only while the repository is public, so the matrix costs nothing. `CI result` requires the `linux` job. In Local CI and on a release-candidate pull request from the repository's own branches, the arm64 legs the run certified on the Mac are skipped, as the macOS jobs are; the amd64 legs always run hosted.
- **Local CI** (J1.6, #325; [ADR-029](adr/ADR-029-local-or-hosted-ci.md)). For a project whose run pinned `local`, a pull request from one of the repository's own branches runs none of the hosted jobs whose checks the run certified on the Mac, and the base branch's required check passes only on a passing local result for its exact head, which names the tree it tested and where it ran. A missing, stale or failed result blocks it, with a next action. A pull request from a fork, or from any branch outside the repository, runs every hosted job, whatever its branch name, labels or text, and never a job on the Mac. `doctor` and preflight read whether the repository's one-time setup is done, and name what is missing.
- **Readiness.** The readiness comment lists these results for the PR's head tree, and the operator merges only at readiness.
- **The tag.** The release tool runs the full set again on the tagged commit.
- **Repository settings** (one-time, in `docs/maintainers/releasing.md`):
  - Dependabot alerts on, and `.github/dependabot.yml` for `gomod` and for `npm` in `/vscode`, with grouped updates;
  - the rulesets in `.github/rulesets/` and immutable releases, applied by `.github/protect.sh`;
  - Actions' default `GITHUB_TOKEN` permission set to read-only;
  - in git, `gpg.format=ssh`, `user.signingkey=~/.ssh/prodcaptain_release.pub` and `gpg.ssh.allowedSignersFile=release/allowed_signers`.

## Release, signing and acceptance

See [ADR-010](adr/ADR-010-local-release-and-ssh-signing.md). Building, acceptance, signing and publishing all run on the operator's Mac, at no cost. No release key or publishing right is in hosted CI. After a release is published, `.github/workflows/verify-release.yml` checks it from outside that Mac, and every week checks the latest full release again, or, while there is none, the newest published beta ([ADR-026](adr/ADR-026-hosted-ci-and-protected-refs.md)).

**The signing key.** One dedicated ed25519 SSH key with a passphrase, `~/.ssh/prodcaptain_release`, signs two things:

- the release tag (`git tag -s`, with `gpg.format=ssh`);
- `checksums.txt` (`ssh-keygen -Y sign -n prodcaptain-release`).

Its public half is committed in `release/allowed_signers` and embedded in the binary. To rotate the key, a release signed by the old key adds the new key to `allowed_signers`.

**A signed tag.** The signature, not GitHub, decides what is released. The release tool builds only a tag that meets three conditions:

- its signature verifies against `allowed_signers`;
- it is at `origin/main`;
- the tree is clean.

`deliver.push` never pushes tags. Once pushed, a `vX.Y.Z` or a beta's `vX.Y.Z-beta.N` tag can't be moved or deleted (a ruleset; a test release's tag can), and a published release's files can't be changed (immutable releases), so the operator pushes the tag only after acceptance.

**No Apple notarization.** The Go linker signs every darwin/arm64 binary ad hoc. Gatekeeper checks only files with the quarantine flag, and `gh` doesn't set it.

**First install,** from the user guide:

1. `gh release download`, of the archive for the machine's platform;
2. `ssh-keygen -Y verify`, against the key whose fingerprint the guide prints;
3. `shasum -a 256 -c checksums.txt` on macOS, or `sha256sum -c --ignore-missing checksums.txt` on Linux;
4. copy the binary to `~/.local/bin`.

After that, `prodcaptain update`. For a binary downloaded with a browser on macOS, the guide gives the fix: `xattr -d com.apple.quarantine prodcaptain`.

**The extension.** The VSIX is embedded in the signed binary, so one signature covers both, and they can never disagree on the CLI commands and envelope version.

**Acceptance** (D14):

- **When it runs.** On the same Mac, against the exact bytes the release tool built, with a temporary `PRODCAPTAIN_HOME`, in fresh clones and never in the release worktree.
- **The targets:**
  - two unrelated projects: `lbardelli/unit-converter`, taken through J1b, and a new private repository that J8 starts from scratch, `lbardelli/j8-accept-<short sha of the release commit>`, with one commit and no profile;
  - the sandbox repository `lbardelli/j8-sandbox`.

  ProdCaptain itself is not an acceptance project.
- **The steps:**
  1. `dist/<tag>/prodcaptain acceptance run --wait` imports each target's profile, in ProdCaptain's format or the earlier one (#242), and starts the headless journeys. Runs that need a person park and show in Home, and `--wait` lists the pending actions.
  2. `prodcaptain acceptance verify` checks binding, pins, artifacts, isolation and the skills diff. The baseline is the tag's commit, and the binary and CLI versions replace `agent_runner_version`.
  3. It writes `acceptance-report.json`, which includes the binary's sha256.

**Linux acceptance** ([ADR-034](adr/ADR-034-linux-release-acceptance.md)). The Mac's acceptance stays as it is. Beside it, the operator runs `prodcaptain acceptance linux [--full] --out <file>`, from the release binary, on four machines, against the exact archives the release tool built:

- **linux-arm64:** Ubuntu 24.04 and Fedora 44 desktop VMs in Lima on the Mac (`vmType: vz`, with a display), each with `--full`;
- **linux-amd64:** an Ubuntu 24.04 and a Fedora 44 amd64 machine or VM the operator provides, headless.

Each run records the binary's own sha256, the tag, the archive, `/etc/os-release`, the kernel, the Landlock ABI and the userns sysctls, and the results of the extended self-test, the sandbox boundary tests over planted fixtures, `doctor --json`, and `install-cli` for both pinned CLIs with their version probes. `--full` also starts a real `develop-issue` run on a disposable GitHub repository with the operator's real Claude Code, Codex and GitHub sign-ins, and records the operator's confirmation of each VS Code item: the extension installed, the binary found, live updates, an interactive step's questions in the box, a sign-in terminal, and `systemd-inhibit --list` holding the lock during a milestone run. Each record, `linux-acceptance-<distro>-<arch>.json`, is copied into `dist/<tag>/`. The records are unsigned, as the report is: the Mac checks the binding.

A full release (`vX.Y.Z`) holds the three tarballs, `checksums.txt`, `checksums.txt.sig`, the acceptance report and the four Linux acceptance records. `verify-release.yml` checks the three archives against `checksums.txt` and their build info, and a full release's records.

**Pre-releases.** A beta (`vX.Y.Z-beta.N`) and a test release (`vX.Y.Z-test.N`) are built and signed like a release. They are published as GitHub pre-releases with no acceptance report or Linux record, so they hold the three tarballs, `checksums.txt` and `checksums.txt.sig`, and `prodcaptain update` installs one only when it is named. A beta stays, and its tag is protected like a release's; a test release exists only to test update and rollback, and is deleted afterwards.

## Diagrams

### System context

```mermaid
flowchart LR
  OP([Operator])
  subgraph VSC["VS Code"]
    WV["Webview panel: Home, Start a run, Run, Journeys, Contracts, Settings"]
    EXT["Extension shim (TypeScript, no logic)"]
    TREE["Sidebar webview and status bar item"]
    TERM["Transient terminal: sign-in"]
  end
  subgraph BIN["prodcaptain (one Go binary)"]
    APP["prodcaptain CMD --json (internal/app): the only API and the only mutation path"]
    WATCH["prodcaptain watch --json: read-only stream, one per window"]
  end
  DRV["Run driver: one detached process per active run"]
  ATT["resume --attach: one interactive step"]
  HOME[("~/.prodcaptain: config, accounts, profiles, runs, approvals, quota, cli")]
  WT[("Project worktree and git-dir claim")]
  CLIS["claude / codex: ProdCaptain's pinned copies, one sign-in folder per account"]
  SBX["Check sandbox: agent and certification checks (sandbox-exec on macOS, namespaces on Linux)"]
  VM["Project VM (Lima, optional): Docker Engine, the run's services"]
  DEV["Test devices assigned to the run (optional): iOS Simulator, Android emulator"]
  GH["GitHub through gh"]

  OP --> WV
  OP --> TERM
  OP -. "or any terminal" .-> APP
  WV <-->|postMessage| EXT
  TREE --- EXT
  EXT -->|"argv in, JSON envelope out"| APP
  EXT -->|"one per window"| WATCH
  WATCH -->|"polls run folders, tails events.jsonl"| HOME
  APP --> HOME
  APP -->|"spawn, setsid"| DRV
  OP -. "an interactive step at the command line" .-> ATT
  ATT -->|"spawns the rest of the run"| DRV
  DRV -->|"an interactive step in the box: headless turns, questions to the run folder"| CLIS
  DRV --> HOME
  DRV --> WT
  DRV -->|"headless, own process group"| CLIS
  ATT -->|"foreground TTY, control socket"| CLIS
  DRV -->|"certification checks"| SBX
  CLIS -->|"prodcaptain check, task, exec, device: the check service"| DRV
  DRV -->|"runtime checks, tasks, exec"| VM
  DRV -->|"device operations, scoped to the run's devices"| DEV
  DRV -->|"reconciled writes"| GH
```

### Run lifecycle

```mermaid
stateDiagram-v2
  [*] --> running: prodcaptain run
  running --> awaiting_approval: contracts gate, no matching approval
  running --> awaiting_input: form question, interactive step's question in the box, or interactive step in a terminal
  running --> blocked: built-in found a blocker
  running --> stopped: stop, or quota with no account left
  running --> interrupted: driver died (state says running, lock free)
  running --> failed: step failed or budget exhausted
  running --> completed
  awaiting_approval --> running: approve (sha256 and HEAD match)
  awaiting_input --> running: answer, resume, or resume --attach
  awaiting_approval --> stopped: stop (gate stays open)
  blocked --> running: resume
  stopped --> running: resume
  interrupted --> running: resume
  failed --> running: resume
  stopped --> abandoned: abandon
  failed --> abandoned: abandon
  blocked --> abandoned: abandon
  interrupted --> abandoned: abandon
  completed --> [*]
  abandoned --> [*]
```

## External constraints

These limits shape the design. They were found in the vendors' documentation and the pinned CLIs when the design was made, on 2026-12-14.

**Claude Code:**

- Authentication precedence puts every API-key and token variable before the subscription login, so every agent environment drops them.
- `CLAUDE_CONFIG_DIR` gives each folder its own login and Keychain entry, fixed from 2.1.326. Setting it to `~/.claude` selects a different entry from leaving it unset.
- `-p` refuses to continue another account's session unless `--allow-account-switch` is passed. ProdCaptain never passes it.
- `DISABLE_UPDATES` blocks every update path.

**Codex:**

- The sandbox restricts writes, not reads. Permission profiles can deny paths, but `--sandbox` disables them.
- `CODEX_HOME` must exist, and `CODEX_API_KEY` and `CODEX_ACCESS_TOKEN` override the stored login.
- `--output-schema` is strict: every property is required, `additionalProperties: false`, and the root is an object.
- `exec` reports quota as text only. `codex app-server` exposes the account's limits.

**GitHub:**

- Secondary limits allow 80 content-creating requests a minute and 500 an hour, so ProdCaptain writes one at a time, at least 1 s apart.
- Projects v2 needs the `project` scope.
- GitHub Free on a private repository has no protected branches, rulesets, environments or artifact attestations.

**Apple:**

- Gatekeeper checks only quarantined files.
- An ad-hoc signature is enough to run on arm64.
- `sandbox-exec` is deprecated with no removal date, and can't nest.

**Linux** (2026-12-31, from the architect's knowledge, not fetched: web search was refused. Each is checked first by the issue that depends on it; [ADR-031](adr/ADR-031-linux-platform-support.md) to [ADR-035](adr/ADR-035-keeping-a-linux-machine-awake.md)):

- Unprivileged user namespaces exist on Ubuntu 24.04 and Fedora 44 kernels; `mount_setattr` with `AT_RECURSIVE` needs Linux 5.12. Mounts made by a more privileged namespace are locked against a less privileged one.
- Landlock ABI 4 (6.7) restricts TCP bind and connect only; ABI 6 (6.12) adds abstract-socket and signal scoping. No ABI on Ubuntu 24.04's 6.8 kernel restricts path-named socket connects, and Landlock can't deny a subfolder of a tree it grants.
- Ubuntu 24.04 sets `kernel.apparmor_restrict_unprivileged_userns=1`: a program with no AppArmor profile allowing `userns` gets no capabilities in a new user namespace. Fedora has no such restriction.
- Docker's default seccomp profile refuses namespace creation without `CAP_SYS_ADMIN`, and mounting a new `proc` in a container needs `systempaths=unconfined`.
- GitHub's `ubuntu-24.04` and `ubuntu-24.04-arm` runners are free for public repositories, with Docker Engine and passwordless `sudo`.
- Claude Code's release manifest lists `linux-x64` and `linux-arm64` (glibc) and `-musl` variants; on Linux its sign-in is `.credentials.json` in its config folder. Codex publishes Linux musl packages for `x86_64` and `aarch64`; its Linux sandbox needs unprivileged user namespaces, and whether its `unix_sockets` rule confines sockets as on macOS is unknown, so the probe decides on each machine.
- `systemd-inhibit --mode=block` needs logind's polkit action, allowed by default for an active local session and possibly refused over SSH.
- The Secret Service is reached only over the D-Bus session bus, the path-named socket `/run/user/<uid>/bus`.
- Electron under Xvfb in a container needs `--no-sandbox`.

**VS Code:**

- `deactivate` gets at most 5 s.
- Child processes are never killed for the extension.
- Terminals are relaunched on restore unless `isTransient` is set.
- Hidden webviews receive no messages.
- A side-loaded VSIX is not signature-checked.

## Technology set

Repository-wide tooling default: the Go toolchain (`go 1.27.0`, `toolchain go1.27.5`), run on the operator's Mac, or on a supported Linux machine for a contributor — checks, developer setup, linting, code generation, the release tool (Mac only), the Linux suite's driver and other repository tooling, as `go test`, `go vet`, `go run ./tools/…` and `go tool govulncheck` (pinned with go.mod's `tool` directive). Only `vscode/` uses its own npm scripts.

| Technology | Kind | Owns | Justification |
| --- | --- | --- | --- |
| Go 1.27 (`go 1.27.0`, `toolchain go1.27.5`) | language, runtime, build and package toolchain | the `prodcaptain` binary for `darwin/arm64`, `linux/amd64` and `linux/arm64`: engine, built-in steps, factory core, CLI and `watch`, schema validation, doctor, leak check, `install-cli`, `update`, acceptance, `internal sandbox-init`; all Go tests and repository tooling, `tools/linuxsuite` included | `docs/brief.md#constraints` (Implementation: Go only); `docs/adr/ADR-001-absorbed-engine.md`; `docs/adr/ADR-031-linux-platform-support.md` (the Linux targets) |
| Local filesystem: JSON, JSONL and YAML files under `~/.prodcaptain`, run folders, `<git-dir>/factory-claim` | data store | settings, profiles, account registry, quota state, runs, snapshots, events, approvals, claims, installed CLI copies, on both platforms; the Linux acceptance records in `dist/<tag>/` on the Mac | `docs/adr/ADR-002-run-process-model.md`; `docs/adr/ADR-003-run-folder-and-snapshot.md`; `docs/adr/ADR-015-install-cli.md`; `docs/adr/ADR-034-linux-release-acceptance.md` |
| git CLI | external service (local tool) | all git reads and writes: branches, trees, commits, pushes, worktree state | `docs/architecture.md#built-in-steps-internalsteps` |
| GitHub (Free plan), through the `gh` CLI 2.x (REST, GraphQL, Projects v2, Dependabot, Releases) | external service | issues, PRs, comments, labels, milestones, Project placement, pickers, dependency alerts, public release hosting and download; the download of the pinned Codex package from the public `openai/codex` releases (`install-cli codex`), and the newest Codex release for the SEC-2 check; GitHub-hosted `ubuntu-24.04` and `ubuntu-24.04-arm` runners for the `linux` CI matrix, on pull requests only | `docs/brief.md#journeys` (J3–J7); `docs/adr/ADR-010-local-release-and-ssh-signing.md`; `docs/adr/ADR-015-install-cli.md`; `docs/adr/ADR-026-hosted-ci-and-protected-refs.md`; `docs/adr/ADR-033-linux-container-suite.md` (the Linux runners) |
| Claude Code CLI (one pinned tested version, at least 2.1.326, run from ProdCaptain's verified copy), for `darwin-arm64`, `linux-x64` and `linux-arm64` | external service | the implementer, designer, challenger, verifier and drafter roles by default; interactive steps | `docs/brief.md#constraints` (Agent CLIs); `docs/adr/ADR-015-install-cli.md`; `docs/adr/ADR-031-linux-platform-support.md` (the Linux builds) |
| Codex CLI (one pinned tested version, run from ProdCaptain's verified copy), for `aarch64-apple-darwin` and the Linux musl packages for `x86_64` and `aarch64` | external service | the reviewer role by default; any role reassigned to it; the quota probe (`codex app-server`) | `docs/brief.md#constraints` (Agent CLIs); `docs/adr/ADR-008-accounts-and-quota.md`; `docs/adr/ADR-031-linux-platform-support.md` (the Linux builds) |
| Claude Code release bucket (`https://downloads.claude.ai/claude-code-releases/`, Anthropic) | external service | `install-cli claude`: the pinned binary for the running platform and its release `manifest.json`; the `latest` version for the SEC-2 check | `docs/adr/ADR-015-install-cli.md`; `docs/adr/ADR-031-linux-platform-support.md` |
| macOS Seatbelt (`/usr/bin/sandbox-exec`) | runtime (platform service) | the check sandbox **on macOS**: the checks and tasks an agent runs through the run's check service (`prodcaptain check`, `prodcaptain task`), factory-run certification checks, and the builds of mobile checks; every check or task that doesn't run in a project's VM | `docs/adr/ADR-014-sandboxed-certification-checks.md`; `docs/adr/ADR-024-project-runtime-for-checks.md` |
| Linux kernel isolation: user, mount, PID, IPC and network namespaces, `mount_setattr`, `pivot_root`, and Landlock scoping (ABI 6 or later, where present), on the Ubuntu 24.04 and Fedora 44 kernels | runtime (platform service) | the check sandbox **on Linux**: the checks and tasks an agent runs through the run's check service, and factory-run certification checks | `docs/adr/ADR-032-linux-check-sandbox.md` |
| macOS power tools (`/usr/bin/caffeinate`, `/usr/bin/pmset`) | runtime (platform service) | keeping the Mac awake while a milestone run's driver works, and reading whether it is on battery | `docs/adr/ADR-021-unattended-milestone-runs.md` |
| systemd's `systemd-inhibit` (`/usr/bin/systemd-inhibit`, through logind) and the kernel's `/sys/class/power_supply` | runtime (platform service) | keeping a Linux machine awake while a milestone run's driver works, and reading whether it is on battery | `docs/adr/ADR-035-keeping-a-linux-machine-awake.md` |
| Lima (`limactl`), installed with Homebrew, at least the minimum version `pins.go` names; optional | runtime (optional, per project) | the dedicated Linux VM of a project that configures a runtime, on macOS: the guest of its runtime checks, tasks and `exec` commands; for ProdCaptain's own profile, that VM also hosts the Linux container suite; and, on the operator's Mac, the arm64 Ubuntu 24.04 and Fedora 44 desktop VMs for Linux release acceptance | `docs/adr/ADR-024-project-runtime-for-checks.md`; `docs/adr/ADR-033-linux-container-suite.md`; `docs/adr/ADR-034-linux-release-acceptance.md` |
| Docker Engine, inside the project's Lima VM; optional | runtime (optional, per project) | the containers of the services a run owns in its project's VM, such as a local database; never the operator's Docker Desktop; the Ubuntu 24.04 and Fedora 44 containers of ProdCaptain's own Linux suite, in ProdCaptain's runtime VM and on GitHub's Linux runners | `docs/adr/ADR-024-project-runtime-for-checks.md`; `docs/adr/ADR-033-linux-container-suite.md` |
| Ubuntu 24.04 and Fedora 44 container images (`ubuntu:24.04` and `registry.fedoraproject.org/fedora:44`, pinned by digest in `tools/linuxsuite`) | runtime (test environment) | the Linux suite's test environments, as a non-root user | `docs/adr/ADR-033-linux-container-suite.md` |
| Xvfb (from each image's distribution packages) | runtime (test tool) | the virtual display for VS Code's Electron in the Linux extension tests | `docs/adr/ADR-033-linux-container-suite.md` |
| Ubuntu 24.04 and Fedora 44 machines for release acceptance: arm64 desktop VMs in Lima on the Mac, and amd64 machines or VMs the operator provides | runtime (acceptance environment) | Linux release acceptance against the exact archives | `docs/adr/ADR-034-linux-release-acceptance.md` |
| Xcode's simulator tools (`xcrun simctl`, `xcodebuild`); optional | runtime and build toolchain (platform tool, optional, per project) | for a project that registers mobile checks: building its iOS app in the check sandbox, and the iOS Simulator assigned to the run | `docs/adr/ADR-025-mobile-test-devices.md` |
| `idb` and `idb_companion`; optional | runtime (platform tool, optional, per project) | for a project that registers an iOS check: input to the iOS Simulator assigned to the run, and reading its screen's elements, which `simctl` can't do | `docs/adr/ADR-025-mobile-test-devices.md` |
| Android emulator and `adb` (Android SDK); optional | runtime (optional, per project) | for a project that registers mobile checks: the Android emulator assigned to the run, and its device operations | `docs/adr/ADR-025-mobile-test-devices.md` |
| TypeScript 5 | language | `vscode/`: the extension shim and the webview UI | `docs/adr/ADR-007-extension-stack.md` |
| Node.js 24 with npm | runtime and package toolchain | `vscode/` build, tests and packaging, on the Mac and in the Linux suite's containers (development and checks only; the shim runs in VS Code's extension host) | `docs/adr/ADR-007-extension-stack.md` |
| VS Code Extension API (`engines.vscode ^1.100.0`) | framework | the extension's commands, sidebar webview view, status bar item, webview panel and terminals, on macOS and Linux | `docs/brief.md#goals` (Goal 6); `docs/adr/ADR-007-extension-stack.md`; `docs/adr/ADR-017-extension-design-system.md` |
| React 19 with `@xyflow/react` 12 (layout by `@dagrejs/dagre`, a library) | framework | the webview screens: the sidebar, Home, Start a run, Run, Journeys, Contracts, Settings | `docs/adr/ADR-007-extension-stack.md`; `docs/adr/ADR-017-extension-design-system.md` |
| esbuild and `@vscode/vsce` | build and package toolchain | bundling the shim and webview; packaging the VSIX | `docs/adr/ADR-007-extension-stack.md` |
| OpenSSH `ssh-keygen` (ships with macOS; `/usr/bin/ssh-keygen` from `openssh-client` on Ubuntu and `openssh` on Fedora) | build and package toolchain | signing release tags and `checksums.txt` (Mac); verifying them at install and in `prodcaptain update`, on both platforms | `docs/adr/ADR-010-local-release-and-ssh-signing.md`; `docs/adr/ADR-031-linux-platform-support.md` (the Linux system's copy) |

Supporting components (startup, installation, build, test, CI, migration and operational tooling) use the technology of the component they support, or the repository-wide default. In create mode, an initial member justified in the design rationale needs no ADR. Only a design decision recorded in an ADR adds a member or lets a member serve components it does not own. Ordinary libraries within an approved language are not members; they stay under normal review and the security baseline.

The distributions' package managers and `useradd` run only inside the test images, as part of that member; `sha256sum` appears only in the user guide's Linux first-install steps, as `shasum` does for macOS. Neither is a member.

These are libraries inside approved languages, not members:

- **Go, kept from AR:** `yaml.v3`, `go-toml/v2`, `google/uuid`, `go-isatty`, `golang.org/x/sys`, `rogpeppe/go-internal`, and `go-cmp` (tests only). The [dependency allowlist](#repository-and-package-layout) enforces this list.
- **TypeScript:** `@dagrejs/dagre`, `@vscode/test-cli`, `@vscode/test-electron`, and Playwright (tests).

## Production requirements

Source: docs/brief.md (Constraints, Release scope and Success measures); the security baseline, in [Security](#security) (SEC-1, SEC-2); the operator's decisions D2, D3, D13, D14 and D15 (docs/maintainers/decisions.md); ADR-015; the feature brief docs/plans/linux-compatibility.brief.json (`acceptance[]`), with its solution architecture docs/2026-12-31-linux-compatibility-solution-architecture.md and ADR-031 to ADR-035.

The increments are the brief's build stages:

| Stage | Increment |
| --- | --- |
| 1 | engine |
| 2 | core and delivery |
| 3 | VS Code extension |
| 4 | design and backlog |
| 5 | project setup |
| 6 | Milestone Runner and doc triage |
| 7 | release qualification |
| 8 | v1.0.1: project runtime and test devices |
| 9 | v1.0.1: the milestone round settles every approval, and a delivery shows what it didn't prove |
| 10 | gen improvements 1: worktree recovery, secret-scan review, release-candidate branches, local CI, and review findings no file edit can fix |
| 11 | setup and milestone: the project's setup and permissions, and each feature's checks planned at intake |
| 12 | Linux compatibility: Ubuntu 24.04 and Fedora 44, on amd64 and arm64 (ADR-031 to ADR-035) |

Nothing ships between stages 1 to 7, so their rows ship in release 1.0; the rows of stages 8 and 9 ship in v1.0.1. The rows of stages 10 and 11 ship in the release after v1.0.1. The rows of stage 12 ship in the Linux release, the first with Linux archives; only `update`'s parser for a several-line `checksums.txt` ships before it, in a darwin-only bridge release (*operator*, 2026-12-31). The operator deferred nothing of stage 12. The owner of every requirement is the operator.

Code, tests and messages cite a requirement by its ID, P1 to P31; P28 is the table of delivery requirements below. A row with no ID (—) is cited by its issue, where it names one.

| ID | Requirement | Increment | Threshold | Met by | Verification |
| --- | --- | --- | --- | --- | --- |
| P1 | Deployment and configuration: runs locally, on macOS arm64, and on Ubuntu 24.04 and Fedora 44 on amd64 and arm64 as a non-root user | Stage 1 (macOS); Stage 12 (Linux) | The guard accepts exactly `darwin/arm64`, `linux/amd64` and `linux/arm64`, and refuses every other platform, naming it | [CLI (internal/app)](#cli-internalapp) platform guard; `doctor`'s `platform` check (a warning on another distribution, a problem as root); the release tool builds the three targets; no hosted component; ADR-031 | Unit test of the guard over a GOOS/GOARCH table (`darwin/arm64`, `linux/amd64`, `linux/arm64`, `darwin/amd64`, `windows/amd64`, `linux/386`, `freebsd/arm64`); a `doctor` test with fixture `/etc/os-release` files (Ubuntu 24.04, Fedora 44, Debian 12) and uid 0; acceptance on the operator's Mac (Stage 7) and the four Linux records (P25) |
| P2 | Deployment and configuration: a signed binary per platform built from a signed tag, with the extension package embedded in it; `update` installs only its own platform's archive | Stage 7; Stage 12 (three platforms; the parser in the bridge release before it) | On GitHub Free, "protected" is met as "signed by the release key" (ADR-010). Zero updates that install another platform's archive, a tampered archive or one with a bad signature; the current binary left in place on each refusal | [Release, signing and acceptance](#release-signing-and-acceptance); [Release tool](#release-tool-toolsrelease); [Update](#update-and-extension-install-internalupdate-internalextension); ADR-031 | Release-tool tests: it refuses an unsigned tag, a tag signed by another key, a tag not at `origin/main`, and a dirty tree; it builds three archives, each checked against its target, listed in one signed `checksums.txt`. `prodcaptain update` tests, with the platform injected and fixture releases for three targets: it refuses a tampered archive, a bad `checksums.txt.sig` and a wrong-platform archive. |
| P3 | Deployment and configuration: public distribution from `lbardelli/prodcaptain` | Stage 7 | Not applicable: no numeric target (brief) | Public releases of `lbardelli/prodcaptain` on GitHub Free, which any GitHub account can download, no Marketplace; `gh release download`, then `prodcaptain update`; `prodcaptain extension install`; `prodcaptain skills link` | Stage 7 walkthrough: a first-time operator installs from the release using only the user guide |
| P4 | Deployment and configuration: user settings for all projects, profile overrides, and pins at run start | Stage 3 | Not applicable: no numeric target (brief) | [Settings and profiles](#settings-and-profiles-internalprofile); [Run folder and snapshot](#run-folder-and-snapshot) | Go tests of the merge order and of pin immutability. Extension end-to-end test: a model changed mid-run leaves the running node on its pin, and the next run uses the new one. |
| P23 | Implementation: every UI action is also a CLI command | Stage 3 | Not applicable: no numeric target (brief) | [Extension interface](#extension-interface-cli-commands-and-watch): the CLI is the extension's only API (ADR-006) | Go test: every allowed action in every view model names a CLI command. TypeScript test: the shim's command table holds only CLI commands, and builds `argv` with no shell. |
| P5 | Security: each provider CLI signs in itself; ProdCaptain never reads, copies or stores tokens, Linux stores included | Stage 3; Stage 12 (Linux stores) | Not applicable: a rule with no numeric target; the security baseline sets no threshold for it. On Linux: zero ProdCaptain accesses under a sign-in folder beyond E5's reads, Claude Code's `.credentials.json` included; zero Go references to `.credentials.json`, `auth.json` or keyring APIs | [Agents, roles and accounts](#agents-roles-and-accounts): the path guard, which covers each sign-in folder as a whole; the Linux keyring folders and `$XDG_RUNTIME_DIR` in the agents' and the sandbox's deny lists | On Linux, besides the tests below: the sandbox boundary tests' credential and D-Bus probes (P8) and the Codex probe's session-bus target. Go test: the path guard in `internal/accounts` fails any ProdCaptain access under a sign-in folder except the three reads E5 names and `prodcaptain skills link`'s exception: it creates only `<sign-in folder>/skills`, and the sign-in folder when it is missing, reads only the links there, and makes only links to `~/.prodcaptain/skills/current/<name>`. Lint test: no `auth.json`, `.credentials.json` or Keychain API reference in Go code. Manual sign-in drill per provider (Stage 3). |
| P6 | Security: agents never write externally; ProdCaptain makes every external write, with reconciliation | Stage 2 | Not applicable: a rule with no numeric target; the security baseline sets no threshold for it | [Built-in steps](#built-in-steps-internalsteps) (writes to GitHub and git); environment cleanup; `guard.no_git_moves` after every edit step | Go tests with the recording `gh` stub: writes occur only inside the listed built-ins; a fixture agent that commits fails the guard |
| P7 | Security: the reviewer and challenger are read-only and run separately; reduced independence is recorded | Stage 2 | Not applicable: a rule with no numeric target; the security baseline sets no threshold for it | [Agents, roles and accounts](#agents-roles-and-accounts): read-only argument sets, the fail-closed tool check, the Codex permission profile, separate sessions, `independence.json`, the readiness comment | Fixture tests: an attempted write gives `permission_violation`; the credential-read fixtures for both CLIs, in fresh and resumed sessions |
| P8 | Security: factory-run checks are the only certification, and run in the sandbox; agent checks run only in the sandbox, which on Linux enforces the seatbelt's boundaries; no check ever runs outside the sandbox as a fallback; a missing check is never a pass; only the operator adds a check to a profile | Stage 2 (the operator's confirmation: Stage 5); Stage 12 (the Linux sandbox) | On macOS: not applicable, a rule with no numeric target; the security baseline sets no threshold for it. On Linux, for agent and certification checks alike: zero successful writes outside the worktree or to `.git`; zero successful reads of `~/.ssh`, `~/.config/gh`, `~/.claude/.credentials.json`, any account's sign-in folder or other home files; zero connections to the Secret Service on the D-Bus session bus; zero network connections without `network: true`; no environment variable outside the documented list; zero checks run unsandboxed after a failed probe | [Built-in steps](#built-in-steps-internalsteps) (check sandbox); [Human input](#human-input); ADR-014; ADR-032 | Go tests: an unconfirmed candidate is neither run as a check nor written to the profile, and no composed prompt or step permission names `add-check`. Ported require-checks scenarios as Go tests; a seatbelt probe test of the boundaries in `doctor` and the release tool; a fixture check that tries to read `~/.config/gh` fails. On Linux: the sandbox boundary tests in `linux-suite`, on Ubuntu 24.04 and Fedora 44, amd64 and arm64, with planted fake credentials, a stub Secret Service and a listener outside the sandbox; the refusal container, where namespaces can't be made, refuses `doctor` and editing runs with their fix; the self-test in `doctor` and at the start of every editing run; the Linux acceptance records (P25) |
| P9 | Security: no silent API billing; no silent change of provider or model | Stage 2 (billing), Stage 3 (accounts) | Not applicable: a rule with no numeric target; the security baseline sets no threshold for it | [Agents, roles and accounts](#agents-roles-and-accounts): the billing check before every launch, environment cleanup, `pins.json.changes[]`, a quota switch that keeps provider and model, the account on the node badge | Go tests: an API-key variable is refused without `allow_api_billing`; a quota switch keeps the model and records the change |
| P10 | Security: a secret scan runs before every commit | Stage 2 | Not applicable: a rule with no numeric target; the security baseline sets no threshold for it | `secret-scan`, a reserved check ID ported to Go (`prodcaptain secret-scan`), always required by `checks.require` in `deliver.commit` (D13) | Go test: a planted fixture secret refuses the commit; the scan prints paths, never values |
| — | Security: release artifacts are signed | Stage 7 | Not applicable: a rule with no numeric target; the security baseline sets no threshold for it | [Release, signing and acceptance](#release-signing-and-acceptance): the SSH-signed tag and `checksums.txt.sig` | The release-tool and `prodcaptain update` tests above |
| P11 | Security: dependencies are pinned, with automated update alerts (Go and npm) | Stage 1; Stage 12 (the Linux targets) | Zero reachable vulnerabilities, and no module outside the dependency allowlist, for `darwin/arm64`, `linux/amd64` and `linux/arm64` | `go.sum` and `package-lock.json`; Dependabot alerts and version updates for `gomod` and `npm`; the `govulncheck` and `govulncheck-linux` checks; the [dependency allowlist](#repository-and-package-layout), read for the three targets | The `govulncheck` and `govulncheck-linux` checks fail on a reachable vulnerability, on every PR (the CI `supply-chain` job, for the three targets) and in the release tool; the allowlist test, for the host and `GOOS=linux` on `amd64` and `arm64`; `.github/dependabot.yml` present |
| — | Security: the operator is alerted automatically when a newer release of a pinned agent CLI is published (SEC-2) | Stage 3 | A warning within a day of the release, at the operator's next `doctor`, Home view or run start | [Agents, roles and accounts](#agents-roles-and-accounts) (newer releases): `cli.newer_release` in the shared check registry, using the Claude release bucket's `latest` and `gh`'s latest `openai/codex` release, which those two members own (ADR-015) | Go tests against a local HTTPS server and the recording `gh` stub: a newer version warns, naming both versions; the same version is silent; a second check within 24 h makes no request; a network failure gives a "couldn't check" warning, and the run starts |
| P26 | Security: `.gitignore` ignores `.env` and `.env.local` | Stage 1 | Both files ignored | SEC-1 | The security baseline's check: `git check-ignore --no-index -q .env` and `git check-ignore --no-index -q .env.local` both exit 0 |
| P12 | Security: project-agnostic content, the Linux suite, its fixtures and the CI workflows included | Stage 1 onward; Stage 12 (`.github`) | Zero leak-check matches | [Doctor and leak check](#doctor-and-leak-check-internaldoctor), with the product's name removed (ADR-012) and earlier profiles read while they are in use (D15); `.github` scanned, and `tools/linuxsuite` under `tools` | The `leak-check` factory check and the release tool; unit tests: a `prodcaptain` self-profile does not match, and a planted project term fails |
| P27 | Security: `install-cli` installs only the pinned, verified vendor build for the running platform and architecture, and writes only in ProdCaptain's own folders | Stage 3; Stage 12 (the Linux builds) | Zero installed or executed files whose sha256 differs from the pin or the vendor's checksum; zero writes outside `~/.prodcaptain/cli/` and `~/.prodcaptain/tmp/` | [CLI installer (internal/install)](#cli-installer-internalinstall); ADR-015 | Go tests against a local HTTPS server and the recording `gh` stub: a tampered binary, a vendor-checksum mismatch, a body over the size cap, a redirect to another host, and an archive entry or link escaping the folder are each refused with nothing installed. The path guard fails any write under a sign-in folder or a `PATH` folder. Manual drill (Stage 3) on a macOS user with no CLIs: install both; `--version` matches the pins; `~/.claude`, `~/.codex` and `~/.local/bin` are unchanged. On Linux: the same Go tests with the platform injected as `linux-amd64` and `linux-arm64`, with fixture Linux artifacts; the Linux acceptance records run `install-cli` for real on both architectures (P25). |
| P13 | Reliability: a run survives closing VS Code | Stage 1 (driver), Stage 3 (UI) | Not applicable: no numeric target (brief) | [Runtime model](#runtime-model): the detached driver; the extension only observes | Go test: a run started from a parent process completes after the parent's process group is killed, on macOS and, in `linux-suite`, on Ubuntu 24.04 and Fedora 44 on amd64 and arm64. Extension end-to-end test: the window closed mid-run and reopened shows the run running or completed. |
| P14 | Reliability: resume uses the run's snapshot, so an upgrade never forces finishing or abandoning a run | Stage 1 | Not applicable: no numeric target (brief) | [Run folder and snapshot](#run-folder-and-snapshot) | Go test: resume after the embedded content changed loads the snapshot; the compatibility test prevalidates every `testdata/snapshots/<version>` |
| P15 | Reliability: resume, re-run and retries never repeat a commit, push, PR, comment or issue | Stage 2 (deliver), Stage 4 (publish) | Not applicable: no numeric target (brief) | [Restart and recovery](#restart-and-recovery): the idempotence keys | Crash-after-write Go tests: the driver is killed right after each external write, resumed, and exactly one write exists; acceptance J5 run |
| P16 | Reliability: only one run that changes files holds a worktree at a time | Stage 2 | Not applicable: no numeric target (brief) | The claim under `<git-dir>/factory-claim/`, shared with the native skills | Go test: of two concurrent starts, the second is refused with the owner's run ID |
| P17 | Reliability: every loop has a budget with a fixed ceiling; an exhausted budget fails the run with its unresolved items and a next action | Stage 1 (engine), Stage 3 (settings) | Default and ceiling: check repair 2 and 5; remediation 2 and 20; research 3 and 5; journey turns 200 and 200; milestone issues 100 and 100; quota retries 3 and 10 | The loader rejects any `loop` without `max`; budgets resolve from settings, clamped to the ceiling | Go tests: a loop without `max` fails validation; a budget above its ceiling is refused; exhaustion writes the unresolved items and a next action |
| — | Reliability: a milestone run works unattended: it never waits for a person, one issue never stops the others, and the machine stays awake (#205; Linux: ADR-035) | Stage 6; Stage 12 (Linux) | Stops only after 3 issues in a row are set aside, or on a cause that affects every issue | [Factory core](#factory-core-internalfactory) (milestone runs); ADR-021 | Go tests: a child that blocks, fails or asks is set aside, its changes kept and the worktree clean, and the next issues are delivered; three in a row, and a cause that affects every issue, stop the run; the report's warnings and its failure don't; `caffeinate` gets the driver's process ID, and the run goes on when it can't start. Live: `pmset -g assertions` lists `caffeinate` only while the run works. On Linux, Go tests with an injected power seam: the `systemd-inhibit` command line names the driver's process ID, and a refusal gives the warning; live, in the `--full` Linux acceptance, `systemd-inhibit --list` shows the lock only while the run works. |
| P18 | Reliability: accounts switch only on a quota error the provider reports | Stage 3 | Not applicable: no numeric target (brief) | [Agents, roles and accounts](#agents-roles-and-accounts): the structured-signal rule and the Codex probe; ADR-008 | Fixture tests from recorded outputs of the pinned CLIs: a switch only on structured fixtures; text-only gives a `quota` stop; overload, auth and 429-retry fixtures never switch. Codex probe fixtures: `ordinaryUsageAllowed: false` switches; null or a probe error stops. |
| P31 | Reliability: a provider whose pinned CLI can't keep each account's sign-in separate, or can't tell quota errors apart, stays at one account until a pinned version can | Stage 3 | Not applicable: no numeric target (brief) | ADR-008, its feasibility spike | The spike's result, recorded in ADR-008 per provider, before rotation is built |
| — | Reliability: every run uses the pinned CLI build, whatever the operator's own installs do | Stage 3 | Not applicable: no numeric target (brief) | [Agents, roles and accounts](#agents-roles-and-accounts): the executable order, the update-disabling settings, and `pins.json` | Go tests: with ProdCaptain's copy present and another version on `PATH`, the adapter launches the copy and records it; on an off-pin version a structured quota signal stops the run without switching; `doctor` warns when no pinned build is found |
| P19 | Recovery: no backup; if run state is lost, a new run reuses the existing branch, PR and issues | Stage 2 | Not applicable: no backup, data-loss or restore target (brief) | [Restart and recovery](#restart-and-recovery): reconciliation reads git and GitHub, never run state | Drill (Go test and acceptance): delete a run folder after its PR opens, re-run; the same branch and PR are reused and no comment is duplicated |
| P20 | Recovery: stop, resume, re-run, re-run node and abandon (J5); on Linux too, Stop ends the agent's process group, resume kills an orphan only on a matching start time, and attach restores the terminal | Stage 1 (CLI), Stage 3 (UI); Stage 12 (Linux) | On macOS: not applicable, no numeric target (brief). On Linux: zero of the run's agent processes alive after `stop`; zero kills of a group whose recorded start time differs; the terminal's modes restored after every `resume --attach` | [Run lifecycle and driver](#run-lifecycle-and-driver-internalruns); the allowed actions computed in Go; the Linux process identity ([Runtime model](#runtime-model)) | Go tests for each transition of the run lifecycle; acceptance J5. On Linux, in `linux-suite` as a non-root user on Ubuntu 24.04 and Fedora 44, amd64 and arm64: fixture agents that sleep, ignore SIGTERM or ask; a recorded orphan whose start time matches and one whose doesn't; `resume --attach` through a pseudo-terminal |
| P24 | Gates: exactly one approval gate; an approval names each document's sha256 and HEAD, and a later edit reopens the gate | Stage 4 | Not applicable: no numeric target (brief) | [Human input](#human-input) | Test: no embedded workflow holds a gate other than `gate.contracts`. Go tests: an approval with a wrong sha256 or HEAD is refused; an edited document reopens the gate on resume; an approval from `approve-contracts` satisfies `contract.check` for the documents it lists and no other, and leaves the worktree unchanged; every workflow step that checks contract approvals offers J11.3 when it blocks; a first onboarding has exactly one approval; with auto-merge on, a pull request that changes a contract document is not merged before its approval, whichever step made the edit; **Approve and merge** refuses a head that moved (Stage 6). |
| P21 | Support: best effort by the operator; a user guide for first-time operators, kept current by doc triage on ProdCaptain itself | Stage 7 | Not applicable: no response-time target (brief) | `docs/user-guide.md`; `doctor` fix actions; a ProdCaptain profile for ProdCaptain, made possible by ADR-012 | Stage 7 guide walkthrough; one `doc-triage` run on ProdCaptain at the release commit |
| P30 | Support: installation help for the first-time operator (D3) | Stage 3 (`doctor`, `install-cli`), Stage 7 (guide) | Not applicable: no numeric target (brief) | [Doctor and leak check](#doctor-and-leak-check-internaldoctor): one fix action per missing or off-pin CLI; [CLI installer](#cli-installer-internalinstall) | Go tests: every CLI problem has a fix action. Stage 3 walkthrough: a first-time operator, on a Mac with only `gh` installed and signed in, sets up from the guide. |
| P29 | Support: doc triage (J6) runs on demand only, and Home shows the date of the last run (D2) | Stage 6 | Not applicable: no numeric target (brief) | [Journey workflows](#journey-workflows), J6 | Test: no embedded workflow starts `doc-triage` from a hook, a timer or another workflow. Test: Home shows the date of the last doc-triage run. |
| P22 | Implementation: Go only, one binary per platform and architecture, a small dependency set, and no daemon, database or required external runtime, on Linux too; a project's runtime and test devices are optional; the extension holds no business logic; no recurring cost | Stage 1 onward (the optional runtime and devices: Stage 8; Linux: Stage 12) | Three static binaries (`CGO_ENABLED=0`); zero new required processes; zero modules outside the allowlist; zero paid services. Otherwise not applicable: no numeric target (brief) | [Engine](#engine-internalengine) cuts; the [dependency allowlist](#repository-and-package-layout); `CGO_ENABLED=0`; [Project runtime and test devices](#project-runtime-and-test-devices); ADR-031; the arm64 CI legs skipped on a private repository | Factory checks: the allowlist test on the binary, test and `go.mod` graphs, for the host and `linux/amd64` and `linux/arm64`; `go-vet-linux`, which cross-builds with `CGO_ENABLED=0` and vets for both Linux targets; the release tool's build-info check of `CGO_ENABLED=0` per target; actionlint and zizmor in CI. Go test: a run of a profile with no runtime and no mobile check starts no `limactl`, `xcrun simctl`, `emulator` or `adb`. |
| — | Security: a project's runtime and test devices belong to its run: the guest and its containers see no credentials, git metadata, other worktrees or the operator's Docker; agent checks reach only the run's own services; device operations reach only the devices assigned to the run (#258, #259) | Stage 8 | Zero reads of a credential path, `.git` or another worktree from the guest or a container; zero check-service requests accepted outside the running edit step or certification check; zero device operations on a device outside the run's assignment | [Project runtime and test devices](#project-runtime-and-test-devices); [Agents, roles and accounts](#agents-roles-and-accounts) (the check service); ADR-024; ADR-025 | The runtime probe, from a command in the guest and from a container, in `doctor` and before the run first uses the VM; a failed probe refuses the runtime. Go tests: the check service refuses a request from another step, another run or after the step ended; `prodcaptain device` refuses any other device's ID. The proofs on a real Mac, recorded in ADR-024 and ADR-025. |
| — | Security: required checks, the issue's included, certify the exact tree before the PR opens and before each review fix is pushed, from clean service state, and their evidence is recorded (#258, #259) | Stage 8 | Zero PRs opened, and zero review fixes pushed, with a required check that didn't pass on that tree | [Pipeline: develop-issue](#pipeline-develop-issue-j3); [Project runtime and test devices](#project-runtime-and-test-devices) | Go tests: an unknown required check, or a missing runtime or device tool, refuses the run before the agent starts; a required check that still fails after repair blocks the PR and the push; certification runs a runtime check's setup tasks first; the readiness comment lists each check's ID, result, log and artifacts. #258's and #259's acceptance on a real Mac, with Claude and with Codex. |
| — | Performance: the runtime's start-up time and memory use (#258) | Stage 8 | Not applicable: a local run with no service target; ADR-024's proof records both, and the operator weighs them before the runtime is built on | ADR-024 | The proof on a real Mac, recorded in ADR-024 |
| — | Reliability: a run stops every VM, service, forwarded port and device it started when it completes, fails, parks or is stopped, and nothing else (#258, #259) | Stage 8 | Zero run-owned VMs, containers, forwarded ports or devices left running after the driver exits, or after `stop`, `resume` or `abandon` of a crashed run; zero of the operator's own stopped or changed | [Run lifecycle and driver](#run-lifecycle-and-driver-internalruns): `runtime.json` and `devices.json` | Go tests with recording `limactl`, `xcrun simctl`, `emulator` and `adb` stubs: completion, failure, a park, Stop, and a crash followed by `stop`, each stop exactly what `runtime.json` and `devices.json` record; an instance, simulator or emulator the run didn't start is never touched. The proofs on a real Mac (ADR-024, ADR-025). |
| — | Gates: a milestone run merges a contract edit with no approval of its own only when it fills in what its round marked, or only adds lines that describe its issue to the architecture; with no valid report, no issue starts (#288) | Stage 9 | Zero contract edits merged with no approval that change or remove a line outside a marked part, add a line under Security, Technology set or Production requirements or one that names a `SEC-<n>`, or change the brief, the journeys or an ADR; zero issues started after a failed report | [Factory core](#factory-core-internalfactory): the report, the round and contracts before a merge; ADR-027 | Go tests: a milestone with an issue reported ready whose delivery adds an architecture paragraph merges it with no approval and lists it in the result; an edit that changes a line, adds one under each of the three headings, names a `SEC-<n>`, or touches the brief, the journeys or an ADR waits for **Approve and merge**; a failed or unreadable report starts no issue and gives its reason and next action; a resume never asks again for an approved change. |
| — | Reliability: a delivery hides nothing it didn't prove: each check's skipped tests, each problem a step reported and didn't fix, and each criterion it couldn't confirm are shown; the release runs the tests the sandbox skips and the live tests of the stubbed tools (#289) | Stage 9 | Zero readiness comments that omit a check's skipped tests, as a count and names or as unknown, or a reported problem with its outcome; zero issues closed by ProdCaptain with a criterion not confirmed; zero releases built with a failed, skipped or missing live test | [Pipeline: develop-issue](#pipeline-develop-issue-j3); [Release tool](#release-tool-toolsrelease) | Go tests: a check with skipped tests shows the number and names in its result and the readiness comment; a check with no `skips` shows unknown; a fix step that reports an unfixed problem sends it to the reviewer, and readiness waits for its outcome; a handoff with criteria not confirmed opens its PR with `Part of #<n>` and lists them after the merge until an outcome is recorded. Release-tool tests: a failing sandbox-skipped test, and a failed or skipped live test, refuse the build. |
| — | Recovery: recovering a blocked worktree keeps every change, and touches nothing else (#319) | Stage 10 | Zero staged, unstaged or untracked changes lost by a recovery, a stopped or repeated one included; zero ignored files changed; zero live checkouts detached, and zero registrations removed other than a stale one on the run's issue branch, after the operator confirmed | [Run lifecycle and driver](#run-lifecycle-and-driver-internalruns) (recovering the worktree); [Restart and recovery](#restart-and-recovery) | Go tests: a dirty preflight with untracked files is recovered and resumed with the same run ID; active and stale linked checkouts on the branch; a recovery interrupted before its resume or re-run, run again, saves nothing twice and leaves one active run; a milestone run resumes with its completed issues kept |
| — | Security: a secret-scan finding is decided by the operator, and its value is never copied (#322) | Stage 10 | Zero check repairs spent on a secret-scan hit; zero commits or pushes without a passing scan on that exact tree; zero findings cleared by an agent or by an entry the base branch doesn't hold; zero matched values in logs, the allow list, review records or saved files | [Built-in steps](#built-in-steps-internalsteps) (secret scan); [Human input](#human-input) | Go tests: both decisions, mixed findings, a changed finding reviewed again, a milestone child's finding listed in the parent's result, and a recovery to readiness without abandoning a run; a planted value appears in no file the run writes |
| — | Reliability: a review finding no file edit can fix doesn't stop the run (#326) | Stage 10 | Zero runs failed, blocked or set aside for a finding about the description alone; zero findings made criteria not confirmed without the verifier's agreement, or whose evidence a registered check can produce; zero bytes of a person's text in a description overwritten | [Pipeline: develop-issue](#pipeline-develop-issue-j3) | Go tests: a run with one finding about a missing part of the description, and one with a wrong closing keyword, each reach readiness with no commit; a run whose two findings need a device reaches readiness with two criteria not confirmed; the verifier's disagreement keeps the finding blocking; a stop and a resume write the description once |
| — | Deployment and configuration: a milestone run delivers to its release-candidate branch, and only the operator's promotion reaches the base branch (#324) | Stage 10 | Zero pull requests of a milestone run merged into the base branch before promotion; zero issues closed before their change reaches the base branch; zero macOS hosted jobs on a pull request into a `RC/` branch from the repository's own branches; fewer hosted minutes for a milestone of several issues than when delivered to the base branch, as ADR-028 records | [Factory core](#factory-core-internalfactory) (the release-candidate branch); [Checks](#checks); ADR-028 | Go tests: the branch is created, reused on resume and re-run, named again on a collision, and refused with both names taken; the round's and the issues' pull requests target it; promotion opens or reuses one pull request, sees a moved branch, and closes only the eligible issues. The comparison of a representative milestone, recorded in ADR-028 |
| — | Security: in Local CI, only the repository's own pull requests skip hosted checks, and no pull request starts a job on the operator's Mac (#325) | Stage 10 | Zero jobs started on the operator's Mac by a pull request; zero pull requests from a fork with a hosted job skipped; zero merges into the base branch in Local CI without a passing local result for the head; zero repository settings changed by the setting, or by any command the operator didn't confirm naming the repository (#81) | [Settings and profiles](#settings-and-profiles-internalprofile); [Checks](#checks); ADR-029 | Go tests: global inheritance and overrides both ways, a run keeping its pinned mode on resume, and preflight naming a missing setup. On GitHub: a trusted internal pull request in Local CI, a fork's pull request under the same settings, and a protected pull request without a valid local result, recorded in ADR-029 |
| — | Reliability: each testing criterion of a planned feature reaches its delivery with the check that covers it or its test plan, and a planned check that hasn't run is never shown as passing (#329) | Stage 11 | Zero issues published, by the direct path or `plan-to-issues`, that drop a testing criterion's check or test plan from their brief or plan; zero planned checks shown as passing before a run of them passed; zero plans published that assume a check can run while its prerequisite or access is unresolved and not shown as an outstanding requirement | [Journey workflows](#journey-workflows), J2 and J7: *feature-intake*, `intake.briefToIssue`, `publish.validate` | Workflow tests: a container-backed check with setup and seeded data is carried into the published issue on the direct path and on a design path; a draft that drops it is refused at `publish.validate`; a test toolchain outside the approved set goes to the technology approval path; an unresolved prerequisite shows as an outstanding requirement before publication; a planned check shows as planned, never as passing |
| — | Security: on a kernel without Landlock ABI 6, a `network: true` check can reach the host's abstract unix sockets (ADR-032) | Stage 12 | A warning naming the kernel and the ABI in `doctor` and at run start, never a refusal (*operator*, 2026-12-31) | [Built-in steps](#built-in-steps-internalsteps) (the Linux check sandbox): Landlock scoping whenever ABI ≥ 6 | Go tests with an injected ABI: the warning at 4, none at 6; on ABI ≥ 6 kernels, the sandbox boundary tests add an abstract-socket probe that must be refused |
| — | Reliability: macOS behaviour is unchanged by Linux support (ADR-031) | Stage 12 | Every existing required check passes on macOS arm64, iOS Simulator support included | The darwin halves keep today's code; build constraints only move it | The existing checks (`go-vet`, `go-test`, `vscode-test`, `govulncheck`, `leak-check`) and the release tool's live tests |
| — | Reliability: on Linux, a project's runtime and mobile checks are reported as not available, and no run starts their tools (ADR-031) | Stage 12 | Zero starts of `limactl`, `xcrun`, `emulator` or `adb` on Linux; every profile that configures them reported with the reason | [Project runtime and test devices](#project-runtime-and-test-devices): `lima.Find` and `devices.Find` refuse on Linux | Go tests of `internal/doctor` and the run driver with the platform injected as Linux, fixture profiles with a runtime, an iOS check and an Android check, and the recording `limactl`, `xcrun simctl`, `emulator` and `adb` stubs |
| — | Implementation: the engine stays independent of the CLI and the extension; OS-specific code is limited to process identity, terminal control, power management and check isolation (ADR-031) | Stage 12 | Zero imports of `internal/app` from `internal/engine/...`; zero OS-constrained files outside the four concerns | [Engine](#engine-internalengine); [Repository and package layout](#repository-and-package-layout) (OS-specific files) | Go test in `internal/content`: the engine's import graph for darwin and linux, and every OS-constrained file against the concerns' table |
| — | Implementation: the same Linux container suite runs locally and in one GitHub Actions matrix, with no secret, a read-only token, `pull_request` only, pinned actions and no paid service (ADR-033) | Stage 12 | All four matrix legs on each pull request (arm64 only while the repository is public); zero secrets; zero actions not pinned by commit; a representative workflow that completes after a repaired check and a stop and resume, with zero run processes left and zero repeated commits, pushes, pull requests, comments or issues | [Checks](#checks): `tools/linuxsuite`, the `linux` CI job | The CI run, with actionlint and zizmor; the `linux-suite` and `vscode-test-linux` runtime checks on the Mac; the representative-workflow test with the recording `gh` stub |
| — | Deployment and configuration: every platform statement names Ubuntu 24.04 and Fedora 44 on amd64 and arm64 | Stage 12 | The brief's platform scope, this document's Platform constraint, P1 and Technology set, the README roadmap and the user guide's install and setup steps updated; the two distributions differ only in test setup and install instructions | This document; the operator's edit of the brief; the delivery's guide changes | The guide-review criterion on the delivery issues; `doc-triage` at the release commit |
| P25 | Success measure: acceptance at release, on two unrelated projects and a sandbox, at the commit it ships; and on Linux, on Ubuntu 24.04 and Fedora 44, on amd64 and arm64, against the exact archives | Stage 7; Stage 12 (Linux) | Two projects and one sandbox (brief; targets in D14); plus four passing Linux records, each binding the binary in its archive | [Release, signing and acceptance](#release-signing-and-acceptance): `publish` refuses unless the acceptance report names the sha256 of the bytes in `dist/<tag>/`, and, for a full release, unless the four Linux records each name the sha256 of the binary in their archive and pass; ADR-034 | Release-tool test: a report for different bytes is refused; `publish` tests refusing a missing, failed or mismatched Linux record; the report and the records are attached to the release; the operator's runs on the four acceptance machines |

**Delivery requirements (P28).** These came with the imported skills, and none is closed as superseded.

| Requirement | Where ProdCaptain meets it | Stage |
| --- | --- | --- |
| Production intent; the approved technology set; onboarding's technology decisions; the plan's user guide and evidence rules | Imported with the skills. `intake.checkReview` keeps the Go `verdict: pass` check. | 2, 4 |
| Generated issues carry the guide-review item and the plan's production criteria | The `plan-to-issues` skill and template. `publish.validate` requires the guide criterion for the listed change kinds before any write. | 4 |
| The direct-intake issue carries the guide review | `intake.briefToIssue` appends the guide-review criterion after the brief's acceptance | 4 |
| Delivery evidence is recorded; implementation is bound to the technology set | Handoff schema fields `guide_disposition`, `production_evidence` and `release_checks_due`. `develop-gh` and `implement-cr` hand off `blocked` on an out-of-set technology, which parks the run as `blocked`. | 2 |
| Review covers the guide and evidence; technology-set findings stay blocking | In the skills, and enforced in Go: `review.select` forces "accepted" for a finding that cites `#technology-set` or `SEC-<n>`; `review.readiness` refuses while one is unresolved; the readiness comment shows the guide disposition and evidence | 2 |
| An operator-owned release-readiness issue | `plan-to-issues` drafts one per release increment with the `release` label, blocked by all delivery and closeout items. The Milestone Runner always skips it, whatever `milestone_runner.exclude_labels` holds. | 4, 6 |
| The release-readiness handoff is documented | `docs/maintainers/releasing.md` (Handing off the release), the user guide's Release readiness, and this document | 7 |
| Closeouts: documentation reconciliation, test audit, phase overview | `plan-to-issues` closeout items, per stage of ProdCaptain's own plan | 4, every stage |

## Security

Report: the security baseline of 2026-12-14, under [Baseline](#baseline) below
Project type: CLI or desktop tool

### Requirements
- SEC-1: The repository's `.gitignore` ignores `.env` and `.env.local`. — Open
- SEC-2: The operator is alerted automatically when a newer release of a pinned agent CLI (Claude Code or Codex) is published. — Open

### Baseline

The `security-baseline` skill set the baseline on 2026-12-14, and ran again the same day for the `install-cli` design ([ADR-015](adr/ADR-015-install-cli.md)), so its checklist covers the download-and-install path. Its findings:

- **Answers.** CLI or desktop tool: one Go binary and a VS Code extension. No sign-in of its own: each provider CLI and `gh` signs in itself. Neither personal data nor payments. Not a service: it runs locally, with no hosted execution. Distribution was private when the baseline was set.
- **Hardcoded secrets.** The secret scan of the tracked files passed, and no `.env` or `.env.local` was tracked. `.env` wasn't ignored by git: a Medium gap, which SEC-1 closes.
- **Repository visibility.** Private, as expected then.
- **Checklist.**

  | Item | Standard | Result | Where the design meets it |
  | --- | --- | --- | --- |
  | Authentication, authorization | OWASP Top 10 A07, A01; API Top 10 API1 | n/a | No sign-in; not a web app or API |
  | Input validation and output encoding | OWASP Top 10 A03 | n/a | Not a web app or API |
  | Transport (TLS) | OWASP Top 10 A02 | n/a | Not a service. `install-cli`'s downloads use HTTPS only, with one allowed host for Claude ([CLI installer](#cli-installer-internalinstall)) |
  | Secrets | OWASP Top 10 A02, MASVS-STORAGE | pass | Sign-in stays with each CLI, ProdCaptain never opens a sign-in folder, and token variables are removed from agent environments ([Agents, roles and accounts](#agents-roles-and-accounts)); `config.json` holds no tokens ([Storage and data](#storage-and-data)); the release key lives in `~/.ssh` with a passphrase, and no secret is stored in GitHub ([Release, signing and acceptance](#release-signing-and-acceptance)); a secret scan runs before every commit; `install-cli`'s downloads send no cookies or credentials, the `gh` token goes only to GitHub through `gh`, and the version probe runs with throwaway config folders |
  | Personal data, payments | OWASP Top 10 A02, A04 | n/a | Neither |
  | Rate limiting and resource limits | API Top 10 API4 | n/a | Not an API or a service |
  | Local storage on the device | MASVS-STORAGE | n/a | Not a mobile app |
  | Dependencies: Go and npm modules | OWASP Top 10 A06 | pass | `go.sum`, `package-lock.json`, Dependabot alerts for `gomod` and `npm`, and `govulncheck` as a required check |
  | Dependencies: the agent CLIs ProdCaptain pins and installs | OWASP Top 10 A06 | gap (Medium) | Every run uses the pinned build, and nothing else alerted the operator to a newer release, which may carry a security fix. SEC-2 closes it. |
  | Logging | OWASP Top 10 A09 | n/a | Not a web app, API or mobile app |
  | Release integrity: signed releases | OWASP Top 10 A08 | pass | An SSH-signed tag and an SSH-signed `checksums.txt`, verified at install and by `prodcaptain update` |
  | Release integrity: the agent CLIs `install-cli` installs | OWASP Top 10 A08 | pass | The download's sha256 must equal both the pin built into the signed binary and the vendor's checksum; HTTPS with one allowed host and no cross-host redirect; size caps; extraction that refuses absolute paths, `..`, escaping links and special files; a version probe; one rename into `~/.prodcaptain/cli/`. Vendor install scripts are never run ([CLI installer](#cli-installer-internalinstall)). |

### Run-owned services and devices

These rules come with [ADR-024](adr/ADR-024-project-runtime-for-checks.md) and [ADR-025](adr/ADR-025-mobile-test-devices.md) (#258, #259). They hold only for a project that configures a runtime or mobile checks, and they change no `SEC-<n>`:

- A check, task or command an agent runs reaches only the services its run owns, in its project's VM, and the devices assigned to the run; the internet only as the profile allows.
- The guest and its containers never see the operator's home, credentials, Docker, git metadata or other worktrees. A failed runtime probe refuses the runtime.
- Device operations reach only the simulator ID and the emulator serial assigned to the run.
- The check service accepts a request only from the edit step, or the certification check, that is running.
- Changing or dropping a `SEC-<n>` still needs the operator's approval at the contracts gate.

### Open questions
- None.
