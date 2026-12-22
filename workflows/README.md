# Workflows

ProdCaptain's workflows, one `<name>-vX.Y.yaml` file each, embedded in the binary with `skills/` and `schemas/`. There are:

- `run-skill`: runs one skill, in the edit, the read-only or the interactive class. The interactive class parks the run at its interactive step, which `prodcaptain resume <run> --attach` runs in a terminal (ADR-009).
- `develop-issue`: delivers one GitHub issue as a reviewed pull request.
- `review-pr`: reviews and remediates an open pull request.
- `journey-builder`: writes the user journeys from the operator's answers, one question at a time, and opens a docs pull request once the contracts gate is approved. With `setup=true`, project setup runs it to write the document only (J9).
- `feature-intake`: drafts a feature brief from a goal or an open issue, with a research loop within `budgets.research`, and follows its recommended or preset path; the direct path publishes one issue from the brief (J2).
- `plan-to-issues`: publishes a reviewed plan's issues once each, bound to the revision its review passed, and places them in the profile's GitHub Project (J7).
- `review-cycle`: the review cycle both of them run, as a sub-workflow. It is `hidden: true`, as it is not started on its own.

Only the `deliver.*`, `comment.post`, `publish.issues` and `publish.place` built-ins write to git and GitHub; an agent step that does fails the git-move guard.

A workflow lists the `doctor` checks it needs under a top-level `prerequisites:` field, by check ID. `prodcaptain run` and `prodcaptain rerun` run them before the run has a folder: a problem refuses the start with its fix, and a warning is shown. An unknown ID, or one only a run can run such as `worktree.clean`, refuses the start and names the ID; those run-only checks go in the workflow's `preflight.run` step.
