# ProdCaptain — User journeys

This is the `user_journey` contract document. It holds the [brief's journeys](brief.md#journeys), with step IDs, success conditions, edge states and priorities.

Sources:
- the [brief](brief.md);
- the [architecture](architecture.md), which the [solution architecture](2026-12-14-prodcaptain-solution-architecture.md) feeds;
- the operator's decisions of 2026-12-14 ([plan, Decisions](plans/2026-12-14-prodcaptain-release-1.md#decisions)), cited as D*n*.

## How to read this document

- **IDs.** Journey IDs come from Old Factory (OldFactory). The journey builder is J9, on-demand skills are J10, and approving contract documents is J11. A step ID has the form `J<n>.<m>`. IDs are stable: an ID is never reused, even after its step is removed. Issues and plans cite steps by these IDs.
- **Personas.** The brief has two: the *experienced engineer* and the *first-time operator*. Both take every journey. A first-time operator starts with J1, then J8 or J1b.
- **Priority.** Every step is `must`. The brief puts every journey in the first release, and that release is the production release.
- **The one gate.** The contracts gate is the only approval, whichever screen or run opens it, **Approve and merge** (J3b.7) included. All other human input is input, not approval. A run that needs a person parks: it records why and stops, and the operator's action continues it.
- **Interactive steps** ([ADR-019](adr/ADR-019-interactive-steps-ask-in-the-box.md)). A step marked *interactive* is a session with an agent that asks the operator questions. In VS Code, each question shows in the box on the Run screen, and no terminal opens: up to four related questions at a time, each with its context, a table or a long text shown readably, its suggestions with what each means, a choice of several where it takes several, and a free answer. The Run screen says what the agent is doing while it works. The agent proposes to finish with a summary, and the step ends only when the operator accepts it, or goes on after a change they ask for; an earlier answer can be changed with any reply. At the command line, the same step runs in a terminal with `prodcaptain resume <run> --attach`, as before. A step begun in one place can go on in the other, from the same step, and no answered question is asked again. Closing the panel or VS Code loses nothing. An answer, an accept or a change is input, never an approval; the agent's permissions don't grow, and a permission question is never answered for the operator.
- **CLI and UI.** Every action below is also a CLI command, so the VS Code GUI can do nothing the CLI cannot.
- **The next action in the GUI** ([ADR-017](adr/ADR-017-extension-design-system.md)). These rules hold on every screen:
  - every run screen opens with one sentence and one main button for what to do now;
  - amber marks the operator's turn, and nothing else;
  - each action has one place, the same on every screen, and every button carries a word label;
  - an action that is not available says when it will be.

## J1 — Configure a project

- **Persona:** both personas. The first-time operator starts here.
- **Trigger:** the open folder has no ProdCaptain profile, so setup runs this journey as the first step of New project (J8) or Onboard existing project (J1b). The operator can also check their setup at any time with `doctor`.
- **Outcome:** a local project profile, checked against the installed CLIs, the sign-ins and GitHub access.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J1.1 | Create the local project profile (`profile.init`), or import a OldFactory profile with `prodcaptain profile import` (D7) | `~/.prodcaptain/projects/<id>.json` exists, passes validation, and names the open folder as its worktree | An invalid profile is refused, and the error names the failing path. An import converts the profile only: OldFactory runs are finished in OldFactory, and ProdCaptain never reads a OldFactory run folder (D7). When no profile names the open folder and one OldFactory profile in `~/.factory/projects/` does, Home's setup card, the sidebar and Start a run offer **Import OldFactory's profile**, which runs that import; the operator never types the file's path. | must |
| J1.2 | Check the setup (`doctor`) against the installed CLIs, the sign-ins and GitHub access | `doctor` lists every problem with one fix action, and Home shows each prerequisite as ✓ or ✗ | `doctor` checks ProdCaptain's pinned copy of Claude Code and Codex, `gh` (at least the minimum version, signed in, with the `project` scope), git, each account's sign-in and billing, API-key variables, skills, profiles, the sandbox self-test and the leak check. A CLI at another version gets a warning: runs still work, but on that version a quota signal stops the run and never switches accounts. A failed sandbox self-test refuses editing runs, with a next action. | must |
| J1.3 | Install the pinned agent CLIs (`prodcaptain install-cli [claude\|codex]`) and sign in to each account (`prodcaptain account login <provider> <n>`) | `install-cli` prints one line per CLI (installed, already installed, or refused with its reason). Each account shows as signed in. A second `doctor` run shows no problem. | `install-cli` installs only a build whose sha256 equals the pin in the signed binary and the vendor's checksum. Any failed check installs nothing and leaves the machine as it was. Running it again starts over, and the first download is about 550 MB. ProdCaptain never installs `gh` or git: `doctor` links to `gh`'s official instructions and offers `xcode-select --install` for git (D3, [ADR-015](adr/ADR-015-install-cli.md)). Sign-in runs the CLI's own login in a terminal, and ProdCaptain never reads, copies or stores a token. Account 1 is the CLI's default sign-in. A provider stays at one account until its pinned version is qualified for several ([ADR-008](adr/ADR-008-accounts-and-quota.md)). | must |
| J1.4 | Add a check to the profile (**Add a check**, or `prodcaptain profile add-check`) | The profile holds the check as the operator confirmed it: its ID, command, timeout, whether it is required and whether it needs the network. A run that was blocked because no check is required then continues with no other action. | Offered when an active profile has no required check: as the blocked run's action, the same on Home, in the sidebar and on its Run screen, and in a setup run's next actions. The form starts with the check the project's last setup run found, when there is one. An invalid check, or an ID the profile already uses, is refused with its fix, and the profile stays as it was. When something else still blocks the run, it says what. When the run can't continue, the check stays saved and the operator sees why. | must |

## J8 — Start a project from scratch

- **Persona:** both personas.
- **Trigger:** the operator picks New project in a git repository with at least one commit and no ProdCaptain profile, and confirms that no product is built yet and there is no delivery history. Missing documents alone never send a project here.
- **Outcome:** approved contract documents, a reviewed plan, a set-up repository and the first backlog. The profile becomes active.
- **Workflow:** `project-inception`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J8.1 | Pick New project and confirm its prerequisites | The run starts, and Home shows it | When a prerequisite fails, New project is disabled and says which one. A repository with software, history or a backlog goes to J1b instead. | must |
| J8.2 | Configure the project (J1) | The profile exists, at lifecycle `inception` | As J1. | must |
| J8.3 | Write the product brief (*project-intake*, interactive) | The brief exists at the profile's `brief` path | In VS Code, the interview's questions show in the box, and no terminal opens; at the command line, it runs in a terminal (`resume --attach`). If the terminal closes before the step completes, `resume --attach` opens it again at the same step, with the answers given so far. Unknowns become open questions in the brief. | must |
| J8.4 | Research and project shape (*research*, *project-shape*) | The research and project-shape documents exist | A failed agent step fails the run with a next action. Resume re-runs the step in a new session. | must |
| J8.5 | Solution architecture (*solution-architecture*, interactive) | The architecture output exists, with its proposed ADRs | As J8.3. | must |
| J8.6 | Security baseline (*security-baseline*, interactive) | The security report exists, with its `SEC-<n>` requirements | A hit in the secret scan stops the step until the operator resolves it. The report records each hit by `path:line` only, never by value. | must |
| J8.7 | Write the journeys (J9, in setup mode) | The journeys document exists, with stable journey and step IDs | Its approval waits for J8.9, so there is one gate for all contract documents. | must |
| J8.8 | Write the contract documents (*contract-doc-update*) | The journeys, architecture and ADR documents exist | — | must |
| J8.9 | Approve the contract documents at the contracts gate | The approval record names each document's sha256 and HEAD | The gate lists each document with its role (contract or reference) and its change (changed, new or no change). **Open diff** shows the change in the editor's diff view, and **Approve this version** approves exactly the listed versions. There is no Reject: **Stop** leaves the gate open, and **Abandon** closes the run. An edit made after approval reopens the gate on resume. | must |
| J8.10 | Write the plan and pass its independent review, then confirm the project's checks | The plan review has `verdict: pass` at the plan's current sha256. The profile holds the checks the operator confirmed. | The review runs read-only, in its own session. The review loop has a budget. When the budget is spent, the run fails with the unresolved findings and a next action. The checks are the test commands the plan names, confirmed as in J1b.3. The code doesn't exist yet, so a check isn't expected to pass before the first issue delivers it. | must |
| J8.11 | Set up the repository (`inception.apply`) | The project's labels and milestones exist on GitHub | It creates only what is missing and never deletes. | must |
| J8.12 | Create the first backlog (J7), then activate the profile | The issues exist on GitHub, and the profile is `active` | As J7. The run ends as J1b.8 does: saving the documents it wrote, uncommitted, is the first next action, **Add a check** comes before Develop issue when no check is required, and a mapped ADR folder that doesn't exist means no ADR yet (J1b.7). | must |

## J1b — Onboard an existing project

- **Persona:** both personas.
- **Trigger:** the operator picks Onboard existing project for a GitHub repository with existing software, history or a backlog. The same journey reassesses an active project.
- **Outcome:** a verified profile with approved contract documents, handed off to one goal or issue.
- **Workflow:** `onboard-project`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J1b.1 | Pick Onboard existing project | The run starts, and Home shows it | — | must |
| J1b.2 | Configure the project (J1) | The profile exists, at lifecycle `inception` | On an active profile (a reassessment), this step is skipped: the profile stays `active` and keeps its settings. | must |
| J1b.3 | Assess the project, pinned to a base revision (*research*) | The assessment names the repository and its base commit | The assessment is interactive, as J8.3, and so are the security baseline, the brief, the contract drafts and the hand-off of this journey. A reassessment pins the current base revision. When the profile maps no contract documents and names no project that holds them, the assessment asks the operator to create them, map the documents the project has, or link the ProdCaptain project that holds them, from the list of existing profiles; nobody is asked to create a profile that exists. The run records the choice in the profile before it goes on. When the profile has no required check, the run then shows the checks the assessment found, each with its exact command, and the operator accepts, changes, adds or refuses each one. ProdCaptain writes the confirmed ones to the profile; no command found in the repository is saved or run as a check before the operator confirms it. With none found, or none confirmed as required, the run says that no issue can be developed until one is, and goes on. A profile that has a required check keeps its checks, and isn't asked. | must |
| J1b.4 | Set the security baseline (*security-baseline*) | The security report exists | As J8.6. | must |
| J1b.5 | Write the journeys (J9, in setup mode) | The journeys document exists, with stable IDs | On a reassessment, this runs only when the journeys document is missing. | must |
| J1b.6 | Draft the contract documents and approve them at the contracts gate (D4) | The approval record names each document's sha256 and HEAD, the journeys document included | This is the setup's only approval, so it also lists the ADRs the project already has, changed or not. There is no docs-PR approval (D4). On a reassessment, no existing contract document is edited, and drafting and this gate run only for a missing role, or for the documents the run mapped in J1b.3, which this gate approves, drafted or not. Contracts created in J1b.3 are drafted from the project's own assessment, research and security report, and the run stops at this gate. A project linked in J1b.3 drafts and approves none here: its contracts change only in a run of the project that holds them. The report lists stale documents, with a next action that opens Doc triage (J6). It lists proposed contract changes, technology-set changes included, with a next action that opens Feature intake (J2). | must |
| J1b.7 | Verify the profile (`profile.verify`) | The profile verifies, and the project has the structure publication needs, as J7.4 sets it up | A failed check names what failed and its fix. A mapped ADR folder that doesn't exist means no ADR yet, here and in every other check of the mapped documents: the folder comes with the first ADR, and no placeholder is added. A path there that isn't a folder is still refused. The structure is created only where missing, as in J7.4, so a later plan seldom has to create it (#184). | must |
| J1b.8 | Hand off to one goal or issue | The run ends with a next action that opens Feature intake (for a goal) or Develop issue (for an issue), prefilled. Every contract document the chosen issue cites is approved at its current revision. The last screen lists each contract document with its state: approved, drafted and not approved, or missing, and the project that holds it. | When one isn't, the run opens the contracts gate for those documents before it ends, and offers Develop issue only once they are approved. This happens on a reassessment, or when a document changed after J1b.6; otherwise J1b.6 has approved them all, and no gate opens. The run never ends as completed without saying that no contracts are mapped. While a contract document is missing or not approved, the first next action sets them up (**Set up contracts**) or reviews them (**Review and approve the contracts**, after Develop issue), and Feature intake isn't offered; it comes back once every document is approved. When another project holds them, that action opens that project. The documents the run wrote stay uncommitted: while they are, or their pull request isn't merged into the base branch, saving them is the first next action, and it lists them. **Save the contracts** opens one pull request with exactly those files after one confirmation; the operator can commit them instead. Nothing is committed without that choice, and their approval stays. Saving them runs the secret scan, and none of the project's checks: the files are documents, and in a new project the checks can't pass yet. When the profile has no required check, **Add a check** (J1.4) comes before Develop issue, which says it waits for it. Develop issue and Feature intake say they wait for the save, and Develop issue starts without blocking once the pull request is merged and the checkout is up to date. A run blocked by those uncommitted files names them as the run's approved contracts and offers to save them, never to remove them; any other uncommitted file still blocks it. | must |

## J2 — Design a capability

- **Persona:** both personas.
- **Trigger:** a goal, or an open issue.
- **Outcome:** a feature brief, updated and approved contract documents, and an implementation plan that passed independent review.
- **Workflows:** `feature-intake`, then `architecture-design`, `standard-design` or the direct path.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J2.1 | Start from a goal, typed on the Start a run screen or loaded there from a Markdown or text file, or from an open issue picked there | The run starts, and its Run screen opens. The run keeps its own copy of the goal, line breaks, headings and lists included. For an issue, the brief records its number. | The goal box shows about 10 lines, grows with the text and can be resized; Enter adds a line, and only **Start** starts the run. A file, inside or outside the project, loads into the box, where the operator can edit it; text already typed is replaced only once they agree, and an empty, unreadable, binary or too large file is refused with the text kept. A later change to the file changes neither the run, nor its resume or re-run. From Start a run, the run keeps only the text, which the operator may have edited. On the command line, `goal-file=<path>` reads the file the same way, and the run also records the file's name, never its path; more than one of `goal`, `goal-file` and `issue` is refused, naming them. The Start a run screen may preset the path: architecture, standard design or direct. A project with no contract roles, its own or those of the project its profile links, blocks at preflight, before any agent step; its main action is **Set up contracts**, and resume then goes on with the same goal. A design in a project that links another one blocks at its start: it is planned in the project that holds the contracts. | must |
| J2.2 | Feature intake drafts a feature brief and recommends a path, after a research loop | The feature brief exists, with a recommended path and its rationale | The research loop has a budget (default 3, ceiling 5). | must |
| J2.3 | Follow the path: the recommendation, unless the Start a run screen preset one | The run shows the path it took | — | must |
| J2.4 | Direct path: publish one issue drafted from the brief | One issue exists, with the brief's acceptance and the guide-review criterion. When intake started from an issue, the new issue links to it. | Publication goes through J7's validation and markers, so it never creates a duplicate. | must |
| J2.5 | Design: research (*research-codebase*), then *solution-architecture* on the architecture path only, then *contract-doc-update* | The contract documents are updated, with new ADRs on the architecture path | *solution-architecture* and *contract-doc-update* are interactive (as J8.3). When *contract-doc-update* blocks, for example on a missing role, resume runs it again from its prompt once the cause is fixed, with no file edited by hand, and the run keeps its brief, research and architecture. | must |
| J2.6 | Approve the contract documents at the contracts gate | The approval record names each document's sha256 and HEAD | As J8.9. | must |
| J2.7 | Write the implementation plan and pass its independent plan review | The plan review has `verdict: pass` at the plan's current sha256 | As J8.10. Writing the plan is interactive, as J8.3. | must |
| J2.8 | Continue to the backlog (J7) | `plan-to-issues` starts with no pause | Nothing pauses between a passing plan review and publication (D5). | must |

## J7 — Plan to backlog

- **Persona:** both personas.
- **Trigger:** a plan that passed independent plan review at its current revision.
- **Outcome:** deduplicated GitHub issues that cite the journey and step IDs they touch.
- **Workflow:** `plan-to-issues`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J7.4 | Set up what publication needs, before the drafter runs (`publish.structure`) | Each profile repository has the `release` label and the profile's labels and milestones, and the GitHub Project has the configured Status option. The run records what it created and shows it to the operator. | It only adds: existing labels, milestones and Status options, and the items that use them, stay unchanged, and a second run creates nothing. A label or milestone the drafter invents is not created. When GitHub refuses a write, the run stops before any issue is created, naming the item and its fix, and continues on resume once it is fixed (#184). | must |
| J7.1 | Check the plan and its draft issues against the issues that already exist (`publish.validate`) | The validation passes with no write to GitHub | A plan edited after its review is blocked as stale. A plan whose production criteria don't each start with their own `**P<n>`, unique across the plan, is refused before its review, naming the lines. Duplicates, unknown dependencies and missing acceptance criteria are refused before any write. So is a missing guide-review criterion on the change kinds that need one (OldFactory #124), and a delivery item with no production criterion that doesn't say why none applies (`No production criterion applies: <reason>`, as in a phase whose criteria say None apply). Refused drafts are drafted again by a resume from the drafter, which keeps the run's earlier work; the next action never suggests abandoning the run (#184). | must |
| J7.2 | Publish the new issues (`publish.issues`) | Each issue exists once, with its acceptance criteria, dependencies, labels, milestone and the journey and step IDs it touches. A release-readiness issue labelled `release` exists for each release increment (OldFactory #128). | Writes go one at a time, at least 1 s apart. On a GitHub rate limit, the step waits and retries, then fails, and resume continues from the publication ledger. An issue found by its `factory-item:` marker is never created again. | must |
| J7.3 | Place the issues in the GitHub Project (`publish.place`) | Every new issue is in the Project | This needs the `project` scope, which `doctor` checks. | must |

## J3 — Deliver an issue

- **Persona:** both personas.
- **Trigger:** an open issue picked for delivery.
- **Outcome:** a PR at readiness, which the operator merges on GitHub.
- **Workflow:** `develop-issue`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J3.1 | Pick an open issue, and pass preflight | The run starts | Preflight checks the profile, `gh` access and scope, billing for each role, the pinned CLIs and a clean worktree. It also needs at least one required check, and every contract the issue cites approved at its current revision. A failure refuses the run, with a next action. For contracts that aren't approved, that action is J11.3. For no required check, it is **Add a check** (J1.4), never Resume alone; a run with both blockers shows both, the approval first. Before the run starts, the Start a run screen shows the checks Go can make in advance as a **Ready to start** list, each failing item with its fix. | must |
| J3.2 | Claim the worktree, then fetch the issue and check its contracts | The run holds the worktree | A second run that edits files in the same worktree is refused, with the owner's run ID. A contract that changed parks the run as `blocked`. | must |
| J3.3 | Branch | The branch exists, descending from `origin/<base>` | An existing branch for the issue is reused. | must |
| J3.4 | Implement (the implementer role) | The worktree holds the change | When the issue needs an edit to a contract document, the agent makes it with the code, in the same pull request ([ADR-020](adr/ADR-020-contract-edits-in-a-delivery-pull-request.md)). Work that contradicts a contract, or changes or drops a `SEC-<n>`, still blocks. The agent may run `prodcaptain check <id>` in the sandbox, but those results are not evidence. A timeout stops the agent's process group. On a quota signal, the account switches as [ADR-008](adr/ADR-008-accounts-and-quota.md) allows, or the run parks on `quota`. | must |
| J3.5 | Run the factory checks, with bounded repair | Every required check passes on the candidate tree | Checks run in the sandbox, with no credentials. On failure, a repair turn runs, within the check-repair budget (default 2, ceiling 5). When the budget is spent, the run fails with the unresolved checks and a next action. A missing check never counts as a pass. | must |
| J3.6 | Guard the change and validate the handoff | No git moves, changes in scope only, and a valid handoff | A blocked handoff parks the run as `blocked`. One example is a technology outside the approved set. A cited contract that changed outside the run's own pull request parks it too; the pull request's own edit of one doesn't. | must |
| J3.7 | Commit, push and open the PR | The PR is open, and its commit carries the `Factory-*` trailers | The secret scan runs before every commit, and a hit refuses the commit. It prints paths, never values. A push is never forced and never goes to the base branch. An open PR for the branch is reused. Resume never repeats a commit, push or PR. | must |
| J3.8 | Run the review cycle | Every accepted finding is fixed and verified, within the remediation budget | The reviewer and challenger are read-only and run in separate sessions. Reduced model-family independence is recorded and shown. Findings that cite `#technology-set` or a `SEC-<n>` are always accepted. The budget defaults to 2, with a ceiling of 20. When it is spent, the run fails with the unresolved findings and a next action. | must |
| J3.9 | Post the readiness comment | The PR has one readiness comment, listing the check results for its head tree, the guide disposition and the evidence. The claim is released. | The comment is posted once, found again by its marker. The operator merges on GitHub. | must |

## J4 — Review a PR

- **Persona:** both personas.
- **Trigger:** an open PR picked for review.
- **Outcome:** a reviewed PR with a readiness comment.
- **Workflow:** `review-pr`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J4.1 | Pick an open PR, pass preflight, claim the worktree and fetch the PR | The run starts and holds the worktree | As J3.1 and J3.2. | must |
| J4.2 | Review, challenge, remediate only the accepted findings, and verify | Every accepted finding is fixed and verified | As J3.8. | must |
| J4.3 | Post the readiness comment | The PR has one readiness comment, and the claim is released | As J3.9. | must |

## J5 — Recover

- **Persona:** both personas.
- **Trigger:** a run is stopped, failed or blocked, including a run stopped on quota; or the operator tidies finished runs.
- **Outcome:** the run continues or closes, and no commit, push, PR, comment or issue is ever repeated.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J5.1 | See the run's state and the actions it allows | The run shows one state, with only its allowed actions enabled. The states are running, awaiting approval, awaiting input, blocked, stopped, interrupted, failed, completed and abandoned. The GUI shows them as six display statuses:<br>• **Waiting for you:** awaiting approval, awaiting input and blocked;<br>• **Running**;<br>• **Stopped:** stopped and interrupted;<br>• **Failed**;<br>• **Completed**;<br>• **Abandoned**.<br>Each run has a next-step bar with one main action, which Go chooses. | A run whose driver died shows as `interrupted`, with Resume enabled. A running run has no main action, and the bar says nothing is needed. Abandon and Delete, which can't be undone, ask for confirmation. The confirmation for Abandon names Stop as the way to keep the run. | must |
| J5.7 | See which runs need the operator | Every run waiting for the operator is listed, with its reason and its main action. The list is in three places: the sidebar's **Waiting for you** group, Home's **Waiting for you** section, and the status bar's count. Choosing a run opens it on the step that waits. | With no run waiting, the status bar item shows no count in amber. A run parked on quota says when it can resume. | must |
| J5.2 | Stop the run (`prodcaptain stop`) | The run shows `stopped`. Its files, commits and PR stay. | The agent's process group gets SIGTERM, then SIGKILL after 3 s. | must |
| J5.3 | Resume the run (`prodcaptain resume`), optionally on another role, provider, model or account | The run continues from its incomplete step | A built-in step checks git and GitHub before writing. An agent step never reattaches to a conversation its interrupted attempt started, whatever its session strategy: a `session: new` step, or the first step of a named session, starts a new session, and a step that continues an earlier conversation (`resume`, `inherit` or a named session) continues the one the completed steps left. Completed steps keep their session records. Any change of role, provider, model or account is recorded in the run's pins. A run parked on `quota` resumes after its reset time. An orphaned agent process is killed only when its recorded start time matches. A run from a release whose snapshot is no longer supported says which version can finish it. | must |
| J5.4 | Re-run one node (`prodcaptain resume --from <node>`) | That step, and the later steps that read its output, run again | Only a read-only node can be re-run. | must |
| J5.5 | Re-run (`prodcaptain rerun`), including after the run folder is lost | A new run reuses the existing branch, PR and issues | The branch is found by name and descent, a commit by its step trailer, the PR by its head, and issues and comments by their markers. | must |
| J5.6 | Abandon (`prodcaptain abandon`) | The run shows `abandoned`, and its claim is released | Nothing is rolled back. | must |
| J5.8 | Delete a run (`prodcaptain delete`) | The run's folder is removed, and the run leaves every list | Only an abandoned or completed run can be deleted. Nothing in git or on GitHub is removed. The GUI asks for confirmation first. A run whose processes are still alive is refused, with a next action. | must |
| J5.9 | Act on several runs at once: select them in the sidebar, then Stop, Abandon or Delete | The action runs on each selected run that allows it, one CLI call per run, and a summary says how many runs it ran on, how many were skipped and how many failed | A selected run that doesn't allow the action is skipped, and the confirmation says so before anything runs. When no selected run allows the action, it is refused. One failure doesn't stop the others. | must |

## J6 — Reconcile documentation

- **Persona:** both personas.
- **Trigger:** on demand only. The operator starts it from Home, the command palette or `prodcaptain run doc-triage`. Nothing schedules it (D2).
- **Outcome:** evidence-backed `docs` issues for stale documentation.
- **Workflow:** `doc-triage`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J6.1 | Start doc triage | The run starts | It is read-only, so it can run beside a run that edits files in the same worktree. | must |
| J6.2 | Find stale documentation, with evidence (the *doc triage* role, read-only) | Each stale document is listed with its evidence | — | must |
| J6.3 | Publish `docs` issues | Each finding is one issue with a `factory-doc:` marker, up to `doc_triage_max_items`. Home shows the date of the last doc-triage run. | An issue found by its marker is never created again. | must |

## J3b — Deliver a milestone

- **Persona:** both personas.
- **Trigger:** a milestone with at least one open issue that nothing blocks.
- **Outcome:** each eligible issue is merged, ready to merge, waiting for approval, or set aside with its reason. Once the contract changes its issues need are approved, before the first issue, the run never waits for a person, so it can work overnight ([ADR-021](adr/ADR-021-unattended-milestone-runs.md), [ADR-023](adr/ADR-023-milestone-contract-round.md)).
- **Workflows:** `deliver-milestone` (J3b.1–J3b.6, J3b.8) and `approve-contracts` (J3b.7).

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J3b.1 | Pick the milestone | The run starts | Issues labelled `release` are never picked (OldFactory #128). An issue whose pull request from an earlier run is still open isn't delivered again, and the run says so. | must |
| J3b.5 | Report on the issues, before the first one starts | For each open issue of the milestone, the report says one of: ready, will need a contract approval, unclear, or seems to depend on another issue without saying so. It shows on the Run screen and in `prodcaptain status`. | One read-only agent step. The report asks nothing and changes nothing on GitHub. Its contract approvals and unclear issues make the round (J3b.8); when the step fails, the run goes on with no round. It can't foresee a contract edit that comes from a review finding: J3b.4 checks each pull request. | must |
| J3b.6 | Keep the Mac awake while the run works | The Mac doesn't go to sleep by itself until the run ends or stops | When this can't start, the run goes on with a warning. A run that starts on battery warns that the Mac needs power and an open lid: closing the lid still puts it to sleep. | must |
| J3b.8 | Approve the contract changes the issues need, in one round, before the first issue starts | The round asks one question per user journey: "This is the new journey. Do you approve it?", with the journey as it will be, what changes in it, the issues that need it, and under it the exact text of each change to the brief, the architecture and the ADRs. An issue the report calls unclear is settled by the journey the run proposes for it. Once the contracts gate approves every change, one pull request with all of them is merged to the base branch, and every issue then works from the approved contracts. | The round holds the eligible issues the report says will need a contract approval or are unclear, an issue blocked by another one of them included. With none, or with no report, the run starts delivering with no round. The round is never skipped: no issue starts until every change in it is approved and merged, and neither the extension nor the CLI offers a way past it. The operator approves, or asks for a change, which the round drafts again. Stopping and resuming never asks again for a change already approved. Text that only the work can write, such as an ADR's results, is approved as a marked part to be filled in later: the run keeps the approval, and a pull request that only fills it in needs no other (J3b.4). A merge the base branch has made other than approved, or that GitHub refuses, stops the run with its next action. The run's result names each issue whose contract change is merged though it wasn't delivered. | must |
| J3b.2 | Deliver the eligible issues one at a time (J3 for each) | Each eligible issue has a PR at readiness, is merged, or is set aside with its reason and next action | At most 100 issues per run. An interrupted child run is resumed once automatically. A child that fails for any other reason, blocks or asks a question is set aside, and so is an issue closed on GitHub during its delivery: its uncommitted changes are kept in the child's run folder, the worktree is left clean, and the run goes on with the next eligible issue. An issue blocked by one that isn't merged waits. The run stops, as failed with a next action, only when going on is pointless: three issues in a row are set aside, the worktree can't be cleaned, or the cause affects every issue, such as a lost sign-in or spent quota retries. | must |
| J3b.3 | Wait out quota limits | The run continues after the reset | When a child parks on `quota`, the milestone run waits until the reset time, retrying after 15, 30 and 60 minutes, up to `quota_retries` (default 3, ceiling 10). **Stop** cancels the wait. | must |
| J3b.4 | Merge | Merging stays manual, unless auto-merge is on. With auto-merge on, each PR that changes no contract document is merged at the head its readiness approved, and so is one that only fills in the parts the round marked to be filled in later (J3b.8), on the round's approval; the issues it blocked become eligible in the same run. One that changes a contract document otherwise isn't merged: its issue waits for approval (J3b.7), and the run goes on. | Go compares the files the PR changes with the project's contract documents, every ADR included, whichever step made the edit. When it can't tell, the PR isn't merged. A filled-in document must keep every other byte of the text the round approved, and both markers of each part; it is then approved at its new revision, also after the run was stopped and resumed. A head that moved since readiness, or a merge GitHub refuses, leaves the issue ready to merge with the reason, and the run goes on. | must |
| J3b.7 | Press **Approve and merge** on an issue that waits for approval | The contracts gate opens with the PR's contract changes. Approving records each document's sha256, and the PR is merged at the head shown. | It works while the milestone run still works, and after it ends. When the PR's head or the result of the merge changed since the review, nothing is recorded or merged, and the gate shows the new changes; a head other than the one readiness approved says so, with the commits added since. When GitHub refuses the merge, the approval stays and Resume tries it again. Stopping or abandoning the review leaves the PR open. | must |

## J9 — Write user journeys

- **Persona:** both personas.
- **Trigger:** on demand, to read, approve or write the journeys; or an active project has no journeys document; or New project or Onboard existing project needs one.
- **Outcome:** the project's journeys document, with stable journey and step IDs, approved at the contracts gate. A document the builder writes is merged by the operator.
- **Workflows:** `journey-builder` (J9.1–J9.5) and `approve-contracts` (J9.7). J9.6 needs no run.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J9.1 | Start the journey builder | The first question shows beside the journey graph | A hand-written journeys document is converted once, and the operator confirms the result. | must |
| J9.2 | Answer guided questions, one at a time: personas first, then each persona's goals, then a journey for each goal (what starts it, the steps, the decisions, what can go wrong, what success looks like) | Each **Answer**, **Back**, **Skip** or **Remove** is recorded, and the next question shows | The question order is fixed. At most 200 turns. An invalid turn is retried once in a new session, then the run fails. Resume continues at the same question. A question about a list takes several entries: the operator picks several suggestions, changes them and adds their own, one per line. "Anyone else?" offers **No, that's all**, and "no", "none" or "nobody", in any case, means the same: no persona is added. An answer that may be a "no" but says more is asked about before it is added. **Remove** takes a persona with its journeys, a journey with its steps, a step or an entry out of the draft. | must |
| J9.3 | See the journey graph update after each answer | The graph shows the answer | — | must |
| J9.4 | Pick suggestions; leave unknowns open | A suggestion enters the document only when the operator picks it | An answer of "don't know", or a slot still empty at **Done**, becomes an open question in the document. | must |
| J9.5 | Press **Done** | **Done** first shows the review: each persona with its journeys, each persona with no journey, and what the brief, the research or the code describes that no journey covers. The operator adds a journey for it, removes what is wrong, or presses **Done** again to finish anyway. Then the journeys document and `journeys.json` exist, with stable IDs. On demand, the contracts gate opens, showing the document's open questions and what no journey covers beside it, and approval opens a docs PR for the operator to merge. | IDs are never reused once assigned, a removed one included. Each part no journey covers that the operator finished without becomes an open question. In setup mode (J8.7, J1b.5), **Done** only writes the document, and the setup's contracts gate approves it with the other contract documents. | must |
| J9.6 | Read the journeys on the Journeys screen | With no run open, picking a journey shows its drawing, and picking a step shows its text, success condition, edge states and priority, with the issues and pull requests that cite it. The screen says what the document's approval state means and what to do next. **Open document** opens the document in the editor. | A hand-written document draws as its steps in order: no decision or failure is invented. A missing or unreadable document, a journey with no steps, and citations that can't be read each say so, with a next action where there is one. | must |
| J9.7 | Approve the existing journeys document from the Journeys screen | **Review and approve** opens the contracts gate on the screen, with the journeys document alone. Approving records its sha256 and HEAD, and the screen shows it as approved. | Offered only when the document isn't approved at its current revision. When a run already waits at a contracts gate that lists the document, the screen leads to that gate instead. An approval is refused when the document or HEAD changed since the review. Nothing is committed and no pull request opens. During setup, the document waits for the setup's own gate (J8.9, J1b.6). | must |

## J10 — On demand

- **Persona:** both personas.
- **Trigger:** the operator wants to run one skill, or a test audit, with project context.
- **Outcome:** the skill's output for the project.
- **Workflows:** `run-skill` and `audit-tests`.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J10.1 | Pick a skill, or the test audit, and its inputs | The run starts | A skill that edits files claims the worktree and needs it clean. | must |
| J10.2 | Run it with the project's context | The skill's handoff validates | An edit-class skill is guarded against git moves before and after. A read-only one runs with read-only access. An interactive-class skill asks its questions in the box in VS Code, and in a terminal at the command line, as J8.3. | must |
| J10.3 | Read the output | The run's summary shows the skill's output | — | must |

## J11 — Approve contract documents

- **Persona:** both personas.
- **Trigger:** a run is blocked because a contract document it needs isn't approved at its current revision; or on demand, from the Contracts screen.
- **Outcome:** the documents are approved at the contracts gate, at their current revision.
- **Workflow:** `approve-contracts`. J11.1 needs no run.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J11.1 | See the contract documents on the Contracts screen | Every contract document of the profile is listed, and each ADR, changed or not. Each has its role, its approval state and what that state means, and the open issues that cite it. **Open document** opens it in the editor. Home and the navigation say how many need approval. | The count isn't in amber: nothing waits for the operator until a run needs the approval. A document that is missing or can't be read, and citations that can't be read, each say so. With no contract document mapped, the screen, Home and `prodcaptain contracts` say so, never that every document is approved, and offer **Set up contracts**. When the profile links the project that holds its contracts, the screen lists that project's documents and approval states, each with the project; they are approved and changed only in a run of that project, which their actions open. | must |
| J11.2 | Review and approve one, several or all of the documents that need it | The contracts gate opens on the screen with exactly those documents. Each shows its diff since its last approved revision, or the whole document when git no longer has that revision. Approving records each one's sha256 and HEAD, and the screen shows them as approved. | A document that a waiting gate already lists leads to that gate instead. An approval is refused when a listed document or HEAD changed since the review, and nothing is recorded. Nothing is committed and no pull request opens. The contract changes of a pull request that waits for approval are approved with **Approve and merge** (J3b.7). During setup, the documents wait for the setup's own gate (J8.9, J1b.6). | must |
| J11.3 | Approve what a blocked run needs | The run's main action is **Review and approve *n* documents**, the same on Home, in the sidebar and on its Run screen. It opens the gate with exactly the documents that block the run. After the approval, the blocked run continues with no other action. | This holds for every workflow that checks contract approvals, and for a project whose contracts another project holds, where the action opens that project's review of them for this run (ADR-018). A blocker that approval can't fix keeps its own next action, and a run with both kinds shows both. When the blocked run can't continue, the approval stays recorded and the operator sees why. Stopping or abandoning the review leaves the blocked run as it was. | must |

## Open questions

None.
