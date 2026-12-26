# Migration and validation report: user guide to documentation pages

- **Source:** `docs/user-guide.md` at `5a9526e` (2026-12-25), 1,397 lines.
- **Result:** 69 pages with `_Sidebar.md` and `_Footer.md` in [`docs/wiki/`](wiki/Home.md), and a shorter README.
- **Not changed:** the user guide, the product, the contract documents and the repository's settings. Nothing is published.

## Where each part of the guide went

| Guide section | Pages |
| --- | --- |
| What ProdCaptain is | What ProdCaptain Is, How the Pieces Fit |
| Building and installing from source; the VS Code extension | Install and Update, VS Code and the Command Line |
| Updating a release build; the extension and the skills of a release | Install and Update, Verify a Release |
| Setting up for the first time | Sign In to GitHub and the Agents |
| Checking your setup; installing the agent CLIs | Check Your Setup, Doctor Reference |
| Accounts | Billing and Accounts, Usage Limits |
| Importing a profile; adding a check | Import a Profile, Project Checks, Profile and Settings Reference |
| Setting up a project; starting a new project | New or Existing Project, Start a New Project |
| Onboard an existing project; saving the contracts | Onboard an Existing Project, Where Contracts Live, Approve Contracts |
| Reassess a project | Reassess a Project |
| Settings and budgets | Roles and Models, Budgets, Profile and Settings Reference |
| Running one skill; interactive and read-only classes | Your First Run, Maintenance Workflows, Skills Reference, Answer a Run's Questions |
| Delivering an issue | Develop an Issue, Checks and Repairs |
| Delivering a milestone | Deliver a Milestone, Merge a Pull Request |
| Reviewing a pull request; the review cycle; readiness | Review a Pull Request, Independent Review, Evidence and Readiness |
| Writing the user journeys | Use the Journey Builder, Change a Journey |
| Approving contract documents; a run blocked on approvals | Approve Contracts, Unblock a Run Waiting for Approval |
| Designing a capability; the design paths | Plan a New Feature, Choose a Design Path, Plans and Plan Review |
| Planning to backlog; release readiness | Publish the Backlog, Traceability, Release Your Product |
| Reconciling documentation; auditing tests | Keep Docs and Tests Healthy, Maintenance Workflows |
| Runs, following, stopping and resuming | Follow a Run, Stop, Resume or End a Run, Recover a Run, What a Run Records |
| Approving contracts and answering questions | Approve Contracts, Answer a Run's Questions |
| When a run stops on quota | Usage Limits |
| Agents, billing and the worktree | Agent and Credential Boundaries, Handoffs, Assumptions and Follow-ups, Billing and Accounts |
| Checks and the sandbox; the secret scan; the records | Check Sandbox and Secret Scan, Checks and Repairs, Records and JSON Reference |
| What this build doesn't do yet | Known Limitations |

**New, not in the guide:** The Methodology, Your Responsibilities, Why You Write the Journeys, A Journey from Idea to Test, Choose a Workflow and the four catalog pages, What Contracts Are, Four Decisions, Four Owners, Engineering Roles, Security Model, Glossary, Troubleshooting.

**Left in the guide on purpose:**

- release signing, releasing and acceptance, which are maintainers' procedures;
- the JSON view models the extension reads, the skills' internal commands and the hook commands;
- rare edge cases, such as every reason a draft is refused. The pages name the common ones, and the commands print the rest.

## What was checked

| Check | Result |
| --- | --- |
| Links and anchors in the pages, sidebar, footer and README | 506 checked, none broken |
| Every page is in the sidebar and linked from Home | Yes, all 69 |
| `prodcaptain` commands, options, workflows and parameters, against the usage text and the workflow files | 104 checked, none unknown |
| Error kinds in the reference, against `internal/app` | All documented |
| Doctor checks in the reference, against `internal/doctor` | All exist |
| Mermaid diagrams, parsed and rendered with Mermaid 11 | 15 of 15 |
| The Wiki conversion in `wiki-maintenance.md`, run into a temporary folder | All page links resolve |
| Product code | Unchanged, so the Go and extension tests were not run |

**Not checked:**

- The commands weren't run. ProdCaptain builds only on macOS on Apple silicon, and the pages were written on Linux. They were compared with the source and the guide.
- The VS Code screens weren't opened. Button names come from the guide and were compared with the source where a name seemed uncertain.
- The profile's required checks and `prodcaptain secret-scan` need a Mac, and must run before the pull request is merged.
- The pages haven't been tried by a new user.
- Nothing was published, so rendering in a GitHub Wiki is unconfirmed.

## Diagrams and their sources

| Diagram | Page | Compared with |
| --- | --- | --- |
| Engineering lifecycle | The Methodology | All workflow files |
| Product context | How the Pieces Fit | Architecture, system context |
| Workflow chooser | Choose a Workflow | Workflow titles and prerequisites |
| New or existing | New or Existing Project | `project-inception`, `onboard-project` |
| Journey creation | Use the Journey Builder | `journey-builder` |
| Journey traceability | A Journey from Idea to Test | `plan-to-issues`, issue template |
| Design paths | Choose a Design Path | `feature-intake`, its skill, both design workflows |
| Contract approval | Approve Contracts | `approve-contracts`, the contracts gate |
| Plan to backlog | Publish the Backlog | `plan-to-issues` |
| Roles and review | Independent Review | `review-cycle` |
| Issue delivery | Develop an Issue | `develop-issue` |
| Milestone delivery | Deliver a Milestone | `deliver-milestone` |
| Run states | Stop, Resume or End a Run | `internal/runs/status.go` |
| Security boundaries | Security Model | Agent arguments, check sandbox, update |
| Release readiness | Release Your Product | `plan-to-issues` skill, release-readiness issue |

## Findings about the product and its documents

Found while writing. Nothing was changed for them.

1. **Editing agents can read credentials.** Only read-only roles have the credential paths denied. The pages say so.
2. **Approving a changed contract unblocks every issue that cites it**, including issues written for the old text. The check compares the document with its approval, not with the revision the issue names.
3. **The journeys document can diverge from `journeys.json`** after a design run edits it. The next journey-builder run is then blocked.
4. **`timeouts.agent_s`** is accepted in a profile, but no code was found that uses it.
5. **The model lists start empty**, while the architecture describes them as seeded. With default settings, every review reports reduced independence.
6. **`account order`** is missing from the main usage text, and there is no `--help`.
7. **Architecture and code differ on a usage limit:** the architecture's run diagram ends in `stopped`, and the code parks the run as `quota`.
8. **All ADRs have the status "proposed"**, and SEC-1 and SEC-2 are shown as open although both are built.
9. **The old README's status was out of date.** It said Stage 6 was in progress. The new one links to the milestones instead.

## Still to do

- **Recheck after pull request #236**, which adds the release installation to the guide.
- **Recheck the button names** if the VS Code screens are redesigned.
- **Don't merge before v1.0.0**, so that release testing has one guide only.
