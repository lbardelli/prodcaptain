package exec

import (
	"path/filepath"

	"prodcaptain/internal/engine/model"
)

// workdir is the folder a step's process runs in: the step's workdir, resolved
// against the run's working directory, which is also the folder of a step that
// names none. A step never runs where the driver does: a detached driver runs
// in the run folder.
func workdir(step *model.Step, ctx *model.ExecutionContext) string {
	if ctx.WorkingDir == "" || filepath.IsAbs(step.Workdir) {
		return step.Workdir
	}
	return filepath.Join(ctx.WorkingDir, step.Workdir)
}
