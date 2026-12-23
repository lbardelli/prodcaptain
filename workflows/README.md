# Workflows

ProdCaptain's workflows, one `<name>-vX.Y.yaml` file each, embedded in the binary with `skills/` and `schemas/`. There are:

- `run-skill`: runs one skill, in the edit, the read-only or the interactive class. The interactive class parks the run at its interactive step, which `prodcaptain resume <run> --attach` runs in a terminal (ADR-009).
- `develop-issue`: delivers one GitHub issue as a reviewed pull request.
- `review-pr`: reviews and remediates an open pull request.
- `journey-builder`: writes the user journeys from the operator's answers, one question at a time, and opens a docs pull request once the contracts gate is approved. With `setup=true`, project setup runs it to write the document only (J9).
- `approve-journeys`: approves the existing journeys document alone, from the Journeys screen: `contract.manifest` with `only: user_journey`, then the contracts gate, which shows the diff since the document's last approved revision. It edits no project file, takes no worktree claim, commits nothing and opens no pull request, and is `hidden: true`, as only that screen starts it (J9.7).
- `feature-intake`: drafts a feature brief from a goal or an open issue, with a research loop within `budgets.research`, and follows its recommended or preset path; the direct path publishes one issue from the brief (J2).
- `architecture-design` and `standard-design`: the design paths `feature-intake` follows from the brief: research, `solution-architecture` on the architecture path, `contract-doc-update`, the contracts gate, then the plan and its independent review, within `budgets.research`, and `plan-to-issues` with no pause once the review passes (J2.5–J2.8). Both are `hidden: true`, sub-workflows of `feature-intake`; `architecture-design` runs `standard-design` with `entry=architecture`.
- `project-inception`: sets up a new project once the operator confirms nothing is built yet: the profile, the brief, the research and project shape, the solution architecture, the security baseline, the journeys, the contract documents and their one contracts gate, the plan and its review, then `inception.apply` creates the missing labels and milestones, `plan-to-issues` publishes the first backlog, and `profile.activate` makes the profile active (J8).
- `onboard-project`: brings in an existing project, or reassesses an active one: the profile, the assessment pinned to the base commit (the research, the GitHub evidence and the secret scan ProdCaptain reads, then the operator's assessment), the security baseline, the journeys, the brief and the contract drafts and their one contracts gate, `profile.verify` and `profile.activate`, then the hand-off, which ends the run with next actions that open Start a run prefilled. A reassessment edits no existing contract document, and runs the drafts and the gate only for a missing one (J1b).
- `plan-to-issues`: publishes a reviewed plan's issues once each, bound to the revision its review passed, and places them in the profile's GitHub Project (J7).
- `review-cycle`: the review cycle `develop-issue` and `review-pr` run, as a sub-workflow. It is `hidden: true`, as it is not started on its own.

Only the `deliver.*`, `comment.post`, `publish.issues`, `publish.place` and `inception.apply` built-ins write to git and GitHub; an agent step that does fails the git-move guard.

A workflow lists the `doctor` checks it needs under a top-level `prerequisites:` field, by check ID. `prodcaptain run` and `prodcaptain rerun` run them before the run has a folder: a problem refuses the start with its fix, and a warning is shown. An unknown ID, or one only a run can run such as `worktree.clean`, refuses the start and names the ID; those run-only checks go in the workflow's `preflight.run` step.
