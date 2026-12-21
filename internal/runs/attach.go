package runs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"

	engine "prodcaptain/internal/engine/exec"

	"github.com/mattn/go-isatty"
)

// Refusals and ends of resume --attach. Each wraps the run's ID.
var (
	// ErrNotAtTerminal refuses an attach to a run that does not wait at an
	// interactive step.
	ErrNotAtTerminal = errors.New("the run does not wait at an interactive step")
	// ErrNoTerminal refuses an attach whose standard input is not a terminal:
	// the interactive agent needs one.
	ErrNoTerminal = errors.New("resume --attach runs the interactive step in this terminal, and standard input is not a terminal")
	// ErrStepNotRun ends an attach whose interactive step did not run to its
	// completion: the agent ended without `prodcaptain step complete`, the step
	// failed or was stopped, or the run never reached it. No driver starts.
	ErrStepNotRun = errors.New("the interactive step did not complete")
)

// stdinIsTerminal reports whether this process's standard input is a
// terminal, as the interactive agent needs. A test replaces it.
var stdinIsTerminal = func() bool { return isatty.IsTerminal(os.Stdin.Fd()) }

// Attach is `prodcaptain resume <run> --attach` (ADR-009): it runs the one
// interactive step the run in dir is parked at, in this process's terminal,
// and continues the run.
//
//  1. It takes the run lock, as the driver does, and checks under it that the
//     run still waits at that step.
//  2. It runs the step through the engine's direct interactive runner, with
//     the step's account and the control socket. The agent ends the step
//     with `prodcaptain step complete`.
//  3. The engine checks the step's output as it ends it, and the run stops
//     after that step (E3).
//  4. Only when that step ran and succeeded does it start the detached
//     driver for the rest of the run. Then it exits.
//
// Its engine output goes to the run's driver.log, so the agent has the
// terminal; out gets what it did. A step that did not complete leaves the run
// stopped or failed there, and no driver starts: Resume parks it at the
// step again, so a terminal opens for it again.
func Attach(dir string, out io.Writer) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	if err := attachable(info); err != nil {
		return info, err
	}
	if !stdinIsTerminal() {
		return info, fmt.Errorf("%w: run prodcaptain resume %s --attach in a terminal", ErrNoTerminal, info.ID)
	}
	// A resume that failed half-way is finished first (finishResume).
	seen, err := finishPending(dir, info.stamp)
	if err != nil {
		return info, err
	}
	step := info.Park.Step
	if out == nil {
		out = io.Discard
	}
	fmt.Fprintf(out, "prodcaptain: run %s: running interactive step %s in this terminal\n", info.ID, step)
	log, err := os.OpenFile(filepath.Join(dir, DriverLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- the run's log
	if err != nil {
		return info, err
	}
	defer func() { _ = log.Close() }()
	ctx, stop := engine.ShutdownSignalContext()
	defer stop()
	s, err := execute(ctx, dir, seen, log, nil, &attachment{step: step})
	if err != nil {
		return info, err
	}
	now, err := Status(dir)
	if err != nil {
		return now, err
	}
	if !s.UntilRan {
		return now, fmt.Errorf("%w: step %s of run %s did not complete, and the run is %s; run prodcaptain resume %s to run it again", ErrStepNotRun, step, info.ID, now.Status, info.ID)
	}
	fmt.Fprintf(out, "prodcaptain: run %s: step %s completed\n", info.ID, step)
	if !s.UntilRemaining {
		return now, nil // the step was the run's last
	}
	// The driver runs the rest of the run, while it still has the state this
	// attach left.
	now, err = launch(dir, now.stamp, LaunchOptions{})
	if err == nil {
		fmt.Fprintf(out, "prodcaptain: run %s continues in its driver (PID %d)\n", info.ID, now.PID)
	}
	return now, err
}

// attachable refuses an attach to a run that does not wait at an interactive
// step: one parked there, or stopped or failed there. A running run is
// refused as running.
func attachable(info Info) error {
	switch {
	case info.Status == Running:
		return fmt.Errorf("%w: %s", ErrRunning, info.ID)
	case info.Status == Completed:
		return fmt.Errorf("%w: %s", ErrCompleted, info.ID)
	case info.Status == Abandoned:
		return fmt.Errorf("%w: %s", ErrClosed, info.ID)
	case info.Park == nil || info.Park.Kind != model.ParkTerminal:
		return fmt.Errorf("%w: %s is %s; run prodcaptain resume %s", ErrNotAtTerminal, info.ID, info.Status, info.ID)
	}
	return nil
}

// checkAttachable is checkDrivable for an attach: the run must still be
// parked at the interactive step at path, with the state seen.
func checkAttachable(run Run, dir, seen, path string) error {
	s, err := readSnapshot(dir)
	if err != nil {
		return err
	}
	switch l := s.state.Lifecycle; {
	case s.state.Completed || l.Status == model.StatusCompleted:
		return fmt.Errorf("%w: %s", runner.ErrAlreadyCompleted, run.ID)
	case s.closed || l.Status == model.StatusAbandoned:
		return fmt.Errorf("%w: %s", ErrClosed, run.ID)
	case l.Park == nil || l.Park.Kind != model.ParkTerminal || l.Park.Step != path:
		return fmt.Errorf("%w: %s no longer waits at step %s", ErrNotAtTerminal, run.ID, path)
	case s.stamp != seen:
		return fmt.Errorf("%w: %s", errChanged, run.ID)
	}
	if _, err := os.Stat(filepath.Join(dir, ResumeFile)); err == nil {
		return fmt.Errorf("%w: %s has an unfinished resume; run prodcaptain resume %s to finish it", errChanged, run.ID, run.ID)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// finishAttach records how an attach ended, under the run lock. An attach
// stops after its step (E3), so a run with steps left is never recorded
// completed: it is stopped there, with what continues it. Every other end is
// recorded as the driver records it (finish).
func finishAttach(dir, runID, step string, s runner.PostFinalizationSummary) error {
	if !s.UntilRemaining || s.Park != nil {
		return finish(dir, runID, s)
	}
	reason := "resume --attach ran step " + step + "; the run's driver continues it"
	if !s.UntilRan {
		reason = "resume --attach stopped without completing step " + step + "; run prodcaptain resume " + runID + " to run it again"
	}
	return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Driver, l.Park = nil, nil
		l.Status, l.StatusReason = model.StatusStopped, reason
	})
}
