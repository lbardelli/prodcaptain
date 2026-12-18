# Workflows

ProdCaptain's workflows, one `<name>-vX.Y.yaml` file each, embedded in the binary with `skills/` and `schemas/`. So far there is `run-skill`, which runs one skill; its read-only class arrives in Stage 2.

A workflow lists the `doctor` checks it needs under a top-level `prerequisites:` field, by check ID. `prodcaptain run` and `prodcaptain rerun` run them before the run has a folder: a problem refuses the start with its fix, and a warning is shown. An unknown ID, or one only a run can run such as `worktree.clean`, refuses the start and names the ID; those run-only checks go in the workflow's `preflight.run` step.
