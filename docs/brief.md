# ProdCaptain — Product brief

Date: 2026-12-14

Sources: the [project overview](PROJECT_OVERVIEW.md) (cited as §n), the operator interview of 2026-12-14 (cited as *operator*), and the operator's decisions of 2026-12-14 in the [Release 1 plan](plans/2026-12-14-prodcaptain-release-1.md#decisions) (cited as D2–D8).

## Problem

An experienced engineer runs an engineering methodology across GitHub projects with Old Factory, a skill library and Factory CLI driving Agent Runner as its workflow engine. Old Factory works: its MVP was accepted at `307658d` on 22 runs across two projects and requalified at `96cc7ea`. Its own records show what it costs to use and maintain (§1):

- **Too many moving parts.** Two binaries (the Factory CLI and Agent Runner), 29 POSIX shell scripts of about 2,800 lines, `jq`, and versioned YAML that calls scripts that call the Go CLI.
- **Most of the engine goes unused.** Agent Runner has about 63,000 lines of non-test Go, and the factory uses only a small part of it.
- **Gates hurt.** On 2026-12-11, the gate form's hidden button selection turned two intended approvals into rejects, and both runs failed. Design runs still open up to six gates.
- **No real VS Code experience.** The UI is VS Code tasks that open a terminal. Agent Runner refuses to start without a TTY. Gates are answered in a terminal form or with `factory approve --sha256 …`.
- **Upgrades break in-flight runs.** Interrupted runs must be finished or abandoned before pulling an upgrade, because a run's workflow file and scripts can disappear.
- **Requalification is heavy.** Any change to the CLI, scripts, workflows, skills, schemas or the Agent Runner pin voids acceptance for what it touches, and the operator enforces that rule by hand.

## Personas

- **Experienced engineer.** Already runs Claude Code, Codex and the factory skills by hand. Needs ProdCaptain to run their process consistently. It is not a chatbot or a code generator (§3).
- **First-time operator.** New to the factory method, and also new to agent CLIs. Needs help to install and sign in to Claude Code, Codex and `gh` before learning the method, then needs the user guide and the GUI's prerequisites with their fix actions (§6.2, §9). Starts with setup (J1, then J8 or J1b), then uses every journey (*operator*).

## Goals

In priority order (§2):

1. **An improved Old Factory.** The same methodology and journeys, with fewer stops and less friction.
2. **Small and lean.** One binary with a small dependency set, and no daemon, database or required external runtime. A project that needs local services or mobile test devices for its checks can add an optional runtime, which only its runs start and stop (*operator*, 2026-12-28, #258, #259).
3. **Only the Agent Runner features the factory runs.** Everything else is left out.
4. **Go only.** All logic is Go, and the VS Code extension contains no business logic.
5. **Maximum reuse.** Old Factory's skills, schemas, profile format, delivery logic and Go code, and Agent Runner's engine, adapters, state and locking.
6. **A VS Code GUI that follows the ProdCaptain design system** (`docs/design/`; *operator*, 2026-12-22). It has six screens, a sidebar and a status bar item:
   - **Home:** what waits for the operator, the runs in progress, the workflows to start with their prerequisites, and the project's journeys. A delivery pending on a setup requirement is listed in its Waiting for you section, and **Review setup** opens the project's setup.
   - **Start a run:** pick a workflow, see whether it is ready to start, fill in its inputs.
   - **Run:** a canvas of the workflow graph with live status, a next-step bar with the one action to take now, and a side panel per node.
   - **Journeys:** the project's user journeys, each drawn with its steps' details and the issues and pull requests that cite them, and the journeys document's approval (*operator*, 2026-12-23, #169). The journey builder opens from here: guided questions beside a live graph of the journeys.
   - **Contracts:** every contract document, decision records included, with its approval state and what changed, and the review and approval of one, several or all of them (*operator*, 2026-12-23, #177).
   - **Settings:** accounts, models, loop budgets, and where CI runs: GitHub-hosted, or on the operator's Mac (*operator*, 2026-12-29, #325), and, for the open project, its setup: what the operator allowed, what ProdCaptain repaired and what it waits for (*operator*, 2026-12-29, #332).
   - **The sidebar:** Start a run, the navigation, and the runs grouped by status.
   - **The status bar item:** how many runs wait for the operator.

   Blue means ProdCaptain is working, and amber means it is the operator's turn. The screens are host-neutral, so a later desktop version could reuse them.
7. **As few gates as possible.** One approval gate, for contract documents. Everything else either runs or fails closed with a next action (§4).
8. **Production from the start.** Every journey ships at production quality in the first release.

## Non-goals

From §2:

- A visual workflow editor. Workflows ship inside the binary, and the canvas edits node settings only.
- Agent CLIs other than Claude Code and Codex.
- Any platform other than macOS on Apple silicon (arm64): no Linux, no Intel Macs and no Windows. The operator decided this on 2026-12-14 (§10, Decided).
- Cloud or hosted execution, multi-tenancy, a database of ProdCaptain's own, the operator's Docker or a custom LLM gateway. A project's optional runtime, a Lima VM with its own Docker Engine, is not one: it runs only the project's checks and tasks (#258).
- An agent chat UI. The Claude and Codex extensions stay available for interactive work, and the journey builder is a guided question form, not a chat.
- Automatic merging, except the Milestone Runner's opt-in auto-merge.

## Journeys

Journey IDs are kept from Old Factory. The journey builder is J9, on-demand skills are J10 and approving contract documents is J11 (*operator*). Both personas take every journey. The first-time operator starts with J1, then J8 or J1b.

### J1 — Configure a project
- Persona: both personas. The first-time operator starts here.
- Trigger: the open folder has no ProdCaptain profile, so setup runs this as the first step of New project or Onboard existing project. Or the operator checks setup with `doctor`.
- Steps: create the local project profile, then check it against the installed CLIs, the sign-ins and GitHub access. Add a check to the profile when it has none that is required (*operator*, 2026-12-24, #198). Give the project's permissions on its first run (*operator*, 2026-12-29, #332), and diagnose, review and fix its setup at any time with `prodcaptain setup`.
- Outcome: a local project profile, checked against the installed CLIs, the sign-ins and GitHub access (§3, §6.2).

### J8 — Start a project from scratch
- Persona: both personas.
- Trigger: the operator picks New project in a git repository that has at least one commit and no ProdCaptain profile, and confirms that no product is built yet and there is no delivery history. Missing documents alone never send a project here (§6.2).
- Steps: configure the project (J1), with its permissions (J1.8), then produce the product brief, research, project shape, architecture and security baseline. Write the contract documents, with the journeys from the journey builder (J9), and approve them at the contracts gate. Then write the plan and pass its independent review, confirm the project's checks, set up the repository, and create the first backlog.
- Outcome: approved contract documents, a reviewed plan, a set-up repository and the first backlog. The profile becomes active (§3, §6.2).

### J1b — Onboard an existing project
- Persona: both personas.
- Trigger: the operator picks Onboard existing project for a repository on GitHub that has existing software, history or a backlog, or to reassess an active project.
- Steps: configure the project (J1), with its permissions on a first run (J1.8), then make an assessment pinned to a base revision, confirm the checks it found (*operator*, 2026-12-24, #198), and set the security baseline. Draft the contract documents, with the journeys from the journey builder (J9), and approve them at the same contracts gate as every other contract document (D4). Verify the profile, then hand off to one goal or issue. An issue is offered only once the contract documents it cites are approved (*operator*, 2026-12-23, #177).
- Outcome: a verified profile with approved contract documents, handed off to one goal or issue. Old Factory did this by hand; in ProdCaptain it is a workflow (§3).

### J2 — Design a capability
- Persona: both personas.
- Trigger: a goal, or an open issue.
- Steps: feature intake drafts a feature brief and recommends a path. The run follows the recommendation unless the Start a run screen presets architecture, standard design or direct. Design updates the contract documents, which are approved at the contracts gate. Then comes the implementation plan, and its independent plan review must pass.
- Outcome: a feature brief, updated and approved contract documents, and an implementation plan that passed independent review (§3, §4).

### J7 — Plan to backlog
- Persona: both personas.
- Trigger: a plan that passed independent plan review at its current revision.
- Steps: check the plan against the issues that already exist, then publish the new issues with acceptance criteria, dependencies, labels, milestones and Project placement. Publication is tied to the reviewed revision of the plan, so a plan edited after review is blocked as stale. Nothing pauses between a passing plan review and publication, and the risk §4 accepts stands (D5).
- Outcome: deduplicated GitHub issues that cite the journey and step IDs they touch (§3, §4, §6.7).

### J3 — Deliver an issue
- Persona: both personas.
- Trigger: an open issue picked for delivery.
- Steps: implement the issue, run the factory checks with bounded repair, then commit, push and open the PR. Then run the review cycle and post a readiness comment.
- Outcome: a PR at readiness, which the operator merges on GitHub (§3, §4).

### J4 — Review a PR
- Persona: both personas.
- Trigger: an open PR picked for review.
- Steps: review, challenge, remediate only the accepted findings, verify, and post a readiness comment.
- Outcome: a reviewed PR with a readiness comment (§3).

### J5 — Recover
- Persona: both personas.
- Trigger: a run is stopped, failed or blocked, including a run stopped on quota.
- Steps: stop, resume, re-run or abandon the run, optionally on another provider.
- Outcome: the run continues or closes, and no commit, push, PR or issue is ever repeated (§3, §6.5).

### J6 — Reconcile documentation
- Persona: both personas.
- Trigger: on demand only. The operator starts it from Home, the command palette or `prodcaptain run doc-triage`. Nothing schedules it (D2).
- Steps: run doc triage, which turns stale documentation into `docs` issues backed by evidence.
- Outcome: evidence-backed `docs` issues for stale documentation (§3).

### J3b — Deliver a milestone
- Persona: both personas.
- Trigger: a milestone with at least one open issue that nothing blocks (§6.2).
- Steps: report on the issues first, then approve, in one round, every contract change the eligible issues need, a new member of the technology set included, and see what must be installed or proved by hand first (*operator*, 2026-12-28, #276, #288). With no report, no issue starts. Then deliver the eligible ones one at a time (J3 for each), waiting out quota limits and keeping the Mac awake. An issue that can't be delivered is set aside with its reason, and the run goes on (*operator*, 2026-12-25, #205). Merging stays manual unless auto-merge is on. With it on, a pull request whose contract edit only fills in what the round marked, or only adds lines that describe its issue to the architecture, is merged and listed in the run's result; any other contract change waits for **Approve and merge** (*operator*, 2026-12-28, #288). Each milestone is staged on its own release-candidate branch: the round's and the issues' pull requests merge there, and the operator promotes it to the base branch through one pull request when they choose, which closes the delivered issues (*operator*, 2026-12-29, #324). Each question of the round leads with what changes for the operator, today and after delivery (*operator*, 2026-12-29, #321).
- Outcome: the milestone's eligible issues are delivered to its release-candidate branch, or set aside with a reason, with no person needed during the run, and reach the base branch when the operator promotes it (§3, #324).

### J9 — Write user journeys
- Persona: both personas.
- Trigger: on demand, to read, approve or write the journeys; or an active project has no journeys document; or New project or Onboard existing project needs one (§6.7).
- Steps: guided questions, one at a time. Personas come first, then each persona's goals, then a journey for each goal: what starts it, the steps, the decisions, what can go wrong and what success looks like. The journey graph updates after each answer. A suggestion counts only when the operator picks it, and anything unknown becomes an open question. **Done** opens the contracts gate, and approval opens a docs PR. During setup, the document goes into the setup's own contract approval instead. An active project's existing document can also be read and approved from the Journeys screen, at the same contracts gate, without the questions (*operator*, 2026-12-23, #169).
- Outcome: the project's journeys document, with stable journey and step IDs, merged by the operator (§6.7).

### J10 — On demand
- Persona: both personas.
- Trigger: the operator wants to run one skill, or a test audit, with project context.
- Steps: run the chosen skill, or the test audit, with the project's context.
- Outcome: the skill's output for the project (§3).

### J11 — Approve contract documents
- Persona: both personas.
- Trigger: a run is blocked because a contract document it needs isn't approved; or on demand, from the Contracts screen (*operator*, 2026-12-23, #177).
- Steps: see every contract document and its approval state, review one, several or all of those that need approval, and approve them at the contracts gate. A run that was blocked on them then continues.
- Outcome: the documents are approved at their current revision, with nothing committed.

## Release scope
Every delivery increment is production-quality within its scope and advances the intended final product.

### In

ProdCaptain is not an MVP. The first release is the production release: it includes everything below, ready for production use (§2, §9; *operator*).

- Every journey above: J1, J1b, J2, J3, J3b and J4–J11.
- The VS Code GUI: Home, Start a run, Run, Journeys, Contracts and Settings, plus the sidebar and the status bar item (§6).
- A CLI that works without VS Code. Every UI action is also a CLI command, so the UI can do nothing the CLI cannot (§5, §6.5).
- Claude Code and Codex as agent CLIs. Roles can be reassigned per profile or per run. Each provider can have up to three accounts, and a run moves to the next one on quota (§3, §6.3). If a CLI can't keep each account's sign-in separate, or can't tell quota errors apart from other failures, that provider is limited to one account until it can (§9).
- Interactive steps such as interviews, which take input but ask for no approval (§4, §6.6).
- Installation help for the first-time operator. `prodcaptain install-cli [claude|codex]` installs the pinned, verified builds of Claude Code and Codex. ProdCaptain never installs `gh`, git, Lima, Xcode or the Android SDK: `doctor` links to `gh`'s official install instructions, offers `xcode-select --install` for git and `brew install lima` for a project that configures a runtime, and links to the official instructions for Xcode and the Android emulator for a project that registers mobile checks. The user guide covers them all (D3, [ADR-015](adr/ADR-015-install-cli.md), [ADR-024](adr/ADR-024-project-runtime-for-checks.md), [ADR-025](adr/ADR-025-mobile-test-devices.md)).
- Migration from Old Factory. `prodcaptain profile import` converts a Old Factory profile. Old Factory runs are finished in Old Factory, and ProdCaptain never reads their run folders (D7).

The work is done in this order, and nothing ships in between (§9): engine; core and delivery; VS Code extension; design and backlog; project setup; Milestone Runner and doc triage; release qualification. Stage 8 then adds the optional project runtime and test devices (#258, #259), and stage 9 a milestone round that settles every document approval before the first issue (#288) and a delivery that shows what it didn't prove (#289). Both ship in v1.0.1. Stage 10 adds the recovery of a blocked worktree (#319), contract rounds that say what changes for the operator (#321), the review of the secret scan's findings (#322), milestones staged on a release-candidate branch that the operator promotes (#324), a choice of local or GitHub-hosted CI (#325), and review findings that no file edit can fix (#326).

### Later

None. Pricing is not needed and is left out (*operator*). There is no automatic run retention. The operator deletes finished runs by hand, one or several at a time (*operator*, 2026-12-22, #60).

## Constraints

- **Deployment and configuration:** runs locally on the operator's machine, on macOS arm64 (Apple silicon) only (*operator*). The release is a signed binary built from a signed tag, with the VS Code extension package embedded in the signed binary. The release tool builds, accepts and publishes it on the operator's Mac, with no hosted pipeline (§9, [ADR-010](adr/ADR-010-local-release-and-ssh-signing.md)). Distribution is private for now: the operator and invited people only, with no public listing (*operator*). User settings (accounts, models, efforts, role defaults, loop budgets) apply to all projects, and a project's profile can override them. A run pins its selections when it starts (§6.3).
- **Security:** no regulation applies. ProdCaptain's own security baseline is [docs/2026-12-14-security.md](2026-12-14-security.md), with SEC-1 and SEC-2, listed in the architecture's [Security](architecture.md#security) section. ProdCaptain must also meet these rules (§6.3, §8, §9):
  - Each provider CLI does its own sign-in. ProdCaptain never reads, copies or stores tokens.
  - Agents never write externally. ProdCaptain makes commits, pushes, PRs, comments and issues itself, with reconciliation.
  - The reviewer and the challenger are read-only and run separately. Reduced model-family independence is recorded, not hidden.
  - Factory-run checks are the only certification. An agent runs checks, tasks and commands only in a sandbox with no git metadata and no credentials, and with no network except, in a project that configures them, the services its run owns and the test devices assigned to the run (#258, #259). A missing check is never reported as a pass. A check's skipped tests are named, or shown as unknown, never hidden (#289).
  - A project's runtime and test devices belong to its runs. A run reaches only its own project's VM, the services it started and the devices assigned to it, never the operator's Docker, credentials, git metadata, other worktrees or other devices. When the run completes, fails, parks or is stopped, it stops what it started and leaves everything else alone ([ADR-024](adr/ADR-024-project-runtime-for-checks.md), [ADR-025](adr/ADR-025-mobile-test-devices.md)).
  - There is no silent API billing and no silent change of provider or model.
  - A secret scan runs before every commit.
  - Release artifacts are signed (ADR-010). Dependencies and the agent CLIs are pinned, with automated update alerts: Dependabot for the Go and npm modules, and a warning when a pinned agent CLI has a newer release (SEC-2).
  - ProdCaptain is project-agnostic. Skills, workflows, schemas and fixtures contain no project's names, repositories, labels or paths.
- **Reliability:** there are no numeric targets, because ProdCaptain runs locally and has no service to keep up (*operator*). It must meet this behavior:
  - A run survives closing VS Code.
  - Resume uses the run's own workflow snapshot, so an upgrade never forces finishing or abandoning a run.
  - Resume, re-run and retries never repeat a commit, push, PR or issue.
  - Only one run that changes files can hold a worktree at a time.
  - Every loop has a budget with a fixed ceiling. An exhausted budget fails the run with its unresolved items and a next action.
  - Accounts switch only on a quota error the provider reports (§5, §6.3, §6.5, §7, §8).
- **Recovery:** no backup of run state. If run state is lost, a new run reuses the existing branch, PR and issues, and git and GitHub keep the record (*operator*; §6.5). Stop, resume, re-run and abandon are covered by J5.
- **Support:** the operator maintains and supports ProdCaptain, best effort, with no response-time target. Users get help from the user guide and from the operator directly (*operator*). The guide is written for a first-time operator and kept up to date by running doc triage on ProdCaptain itself (§9).
- **Implementation:** Go only. One binary with a small dependency set, and no daemon, database or required external runtime. Two runtimes are optional, for the projects that need them, and only a run starts and stops them: a project's Lima VM with its own Docker Engine (#258, [ADR-024](adr/ADR-024-project-runtime-for-checks.md)), and the iOS Simulator and Android emulator test devices, through Xcode's simulator tools, `idb` and `adb` (#259, [ADR-025](adr/ADR-025-mobile-test-devices.md)). A project that configures neither works as before. The VS Code extension contains no business logic (§2). One repository holds both: the Go module is `prodcaptain`, and the extension lives in `vscode/` (D6, [ADR-011](adr/ADR-011-repository-layout-and-module-path.md)).
- **Agent CLIs:** Claude Code and Codex only. By default Claude designs and implements, and Codex reviews (§3).
- **Gates:** exactly one approval gate, for contract documents. An approval names each document's sha256, and a later edit reopens the gate (FR-09), except an edit a milestone run merges under the rule the operator set once: one that only fills in what its round marked, or only adds lines that describe its issue to the architecture; the run lists each one (#276, #288). Merging on GitHub stays manual, apart from the Milestone Runner's opt-in auto-merge (§4) and **Approve and merge**, the operator's own action at that gate (#205); in a milestone run, both merge into its release-candidate branch, and the operator merges its promotion to the base branch on GitHub (#324).
- **Existing assets:** Old Factory, meaning its skills, handoff schemas, profile format, Factory CLI and scenario tests, and the Agent Runner fork `lbardelli/agent-runner-upstream` v0.6.1. Agent Runner's code is MIT-licensed (§5, §10). Its MIT notice stays in `internal/engine/NOTICE` and in each absorbed package's `doc.go` (D8, [ADR-001](adr/ADR-001-absorbed-engine.md)).
- **Team:** the operator alone, delivering with agents (*operator*).
- **Deadline:** none (*operator*).
- **Budget:** none set (*operator*).

## Success measures

- **Acceptance at release:** `prodcaptain acceptance verify` runs the journeys on two unrelated projects and a sandbox repository. The release tool runs it on the operator's Mac, against the exact bytes it built, and a release is accepted only at the commit it ships (§9, ADR-010).
- **Production thresholds:** none of these have a threshold (*operator*):
  - Reliability: no numeric target, because it is a local tool with no service uptime.
  - Recovery: no backup, data-loss or time-to-restore target, because git and GitHub keep the record and a new run reuses the existing branch, PR and issues.
  - Support: no response-time target, because distribution is private and support is best effort.

## Open questions

None. The operator's decisions of 2026-12-14 answered the seven questions this brief first listed:

1. **J6 trigger.** On demand only, from Home, the command palette or `prodcaptain run doc-triage`. Nothing schedules it (D2).
2. **Installation help for the first-time operator.** `doctor` detects a missing or mismatched CLI and links to its official install instructions, and `prodcaptain install-cli` installs the pinned Claude Code and Codex builds. The user guide covers both (D3, [ADR-015](adr/ADR-015-install-cli.md)).
3. **Contract approval in onboarding** (§10.2). Onboarding contracts are approved at the same contracts gate as every other contract document, with no docs-PR approval (D4).
4. **Plan safety valve** (§10.3). There is none. Nothing pauses between a passing plan review and publication, and the risk §4 accepts stands (D5).
5. **Module path and repository layout** (§10.4). One repository, `lbardelli/prodcaptain`. The Go module is `prodcaptain`, and the extension lives in `vscode/` (D6, [ADR-011](adr/ADR-011-repository-layout-and-module-path.md)).
6. **Migration** (§10.5). `prodcaptain profile import` converts a Old Factory profile. Old Factory runs are finished in Old Factory, and ProdCaptain never reads their run folders (D7).
7. **License and attribution** (§10.6). Agent Runner's MIT notice stays in `internal/engine/NOTICE` and in each absorbed package's `doc.go` (D8, [ADR-001](adr/ADR-001-absorbed-engine.md)).
