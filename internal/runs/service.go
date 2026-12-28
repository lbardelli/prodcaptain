package runs

import (
	"context"
	"io"

	"prodcaptain/internal/engine/model"
)

// CheckService is a run's check service (ADR-024), which its driver, or its
// attach process, serves while it runs the run: the edit step that is
// running reaches it to run checks, tasks and exec commands.
type CheckService interface {
	// Access gives the edit step at path, on the CLI cli, its access.
	Access(ctx context.Context, path, cli string) (model.CheckAccess, error)
	// Close stops the service and ends what it runs.
	Close() error
}

// newCheckService serves the check service of the run in dir, on worktree,
// with log the driver's output and cliPath the executable of a CLI the run
// recorded. checks.Register installs it (SetCheckService).
var newCheckService func(dir, worktree string, log io.Writer, cliPath func(string) string) (CheckService, error)

// SetCheckService installs serve as what a driver serves its run's check
// service with. It is called once, as the built-ins are registered.
func SetCheckService(serve func(dir, worktree string, log io.Writer, cliPath func(string) string) (CheckService, error)) {
	newCheckService = serve
}
