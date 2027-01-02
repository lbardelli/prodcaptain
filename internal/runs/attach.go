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
	// completion: the agent ended without `prodcaptain step complete`, or the
	// step failed or was stopped, as when its terminal closed. The run keeps
	// its terminal park, so the next resume --attach runs the step again. No
	// driver starts.
	ErrStepNotRun = errors.New("the interactive step did not complete")
	// ErrStepPassed ends an attach whose run went past its interactive step
	// without running it: a condition skipped it, or a loop ended before it.
	// The run is stopped there, and a plain resume continues it.
	ErrStepPassed = errors.New("the run went past the interactive step without running it")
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
// stopped or failed there, still parked at the step, and no driver starts:
// Resume opens a terminal for it again (J8.3).
func Attach(dir string, out io.Writer) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	// A resume that stopped half-way is finished first: it may have moved
	// the run off its interactive step. A run whose snapshot this binary can't
	// run is refused before that.
	if info, err = startResume(info); err != nil {
		return info, err
	}
	if err := attachable(info); err != nil {
		return info, err
	}
	// The run goes back to the contracts gate first, which a resume does.
	if gate, err := Reopens(dir); err != nil {
		return info, err
	} else if gate != "" {
		return info, fmt.Errorf("%w: the contract documents changed since their approval: run prodcaptain resume %s, which opens the contracts gate %s again", ErrInvalidChange, info.ID, gate)
	}
	if !stdinIsTerminal() {
		return info, fmt.Errorf("%w: run prodcaptain resume %s --attach in a terminal", ErrNoTerminal, info.ID)
	}
	// The run goes on in this terminal: a later interactive step parks it
	// for the next resume --attach, as before (ADR-019).
	if err := setAsking(dir, InTerminal); err != nil {
		return info, err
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
	s, err := execute(ctx, dir, seen, log, nil, &attachment{park: *info.Park})
	if err != nil {
		return info, err
	}
	now, err := Status(dir)
	if err != nil {
		return now, err
	}
	switch {
	case s.UntilRan:
	case atInteractiveStep(now.Park):
		return now, fmt.Errorf("%w: step %s of run %s did not complete, and the run is %s at it; run prodcaptain resume %s --attach in a terminal to run it again", ErrStepNotRun, step, info.ID, now.Status, info.ID)
	case now.Park != nil:
		return now, fmt.Errorf("%w: step %s of run %s did not complete, and the run is %s: %s", ErrStepNotRun, step, info.ID, now.Status, now.Park.Reason)
	default:
		return now, fmt.Errorf("%w: run %s is %s after step %s; run prodcaptain resume %s to continue it", ErrStepPassed, info.ID, now.Status, step, info.ID)
	}
	fmt.Fprintf(out, "prodcaptain: run %s: step %s completed\n", info.ID, step)
	if !s.UntilRemaining {
		return now, nil // the step was the run's last
	}
	// The driver runs the rest of the run, while it still has the state this
	// attach left.
	// The driver may end before launch sees it run: then it is not named, and
	// the status the caller reports says how the run ended.
	// A contract document the step edited sends the run back to the
	// contracts gate first, as a resume does (J8.9).
	if gate, err := Reopens(dir); err != nil {
		return now, err
	} else if gate != "" {
		if now.stamp, err = change(dir, now, Changes{reopen: gate}); err != nil {
			return now, err
		}
	}
	now, err = launch(dir, now.stamp, LaunchOptions{})
	if err == nil && now.Status == Running && now.PID > 0 {
		fmt.Fprintf(out, "prodcaptain: run %s continues in its driver (PID %d)\n", info.ID, now.PID)
	}
	return now, err
}

// attachable refuses an attach to a run that does not wait at an interactive
// step: one parked there, at its terminal or at its question in the box, or
// stopped or failed there. A running run is refused as running.
func attachable(info Info) error {
	switch {
	case info.Status == Running:
		return fmt.Errorf("%w: %s", ErrRunning, info.ID)
	case info.Status == Completed:
		return fmt.Errorf("%w: %s", ErrCompleted, info.ID)
	case info.Status == Abandoned:
		return fmt.Errorf("%w: %s", ErrClosed, info.ID)
	case !atInteractiveStep(info.Park):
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
	case !atInteractiveStep(l.Park) || l.Park.Step != path:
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

// finishAttach records how an attach from park ended, under the run lock.
//   - A park of the run's own, such as quota, and a run that completed, are
//     recorded as the driver records them (finish).
//   - A run that stopped after the step (E3) with steps left is never
//     recorded completed: it is stopped there, with what continues it.
//   - A step that did not complete, because the agent ended without
//     `prodcaptain step complete` or the step failed or was stopped, as when its
//     terminal closed, leaves the run stopped or failed at the step, still
//     parked there: one Resume opens a terminal for it again (J8.3).
func finishAttach(dir, runID string, park model.Park, s runner.PostFinalizationSummary) error {
	switch {
	case s.Park != nil, s.Result == runner.ResultSuccess && !s.UntilRemaining:
		return finish(dir, runID, s)
	case s.Result == runner.ResultSuccess:
		reason := "resume --attach ran step " + park.Step + "; the run's driver continues it"
		if !s.UntilRan {
			reason = "the run went past step " + park.Step + " without running it; run prodcaptain resume " + runID + " to continue it"
		}
		return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
			l.Ending, l.Driver, l.Park = l.Driver, nil, nil // as finish records it
			l.Status, l.StatusReason = model.StatusStopped, reason
		})
	}
	if err := finish(dir, runID, s); err != nil {
		return err
	}
	// A failed step's reason says why it failed; the next action is added to
	// it, in place of the plain resume that a terminal park refuses.
	state, err := readState(dir)
	if err != nil {
		return err
	}
	next := "run prodcaptain resume " + runID + " --attach in a terminal to run it again"
	return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		if l.Park != nil {
			return // a park finish recorded, such as quota
		}
		kept := park
		l.Park = &kept
		switch l.Status {
		case model.StatusStopped:
			l.StatusReason = "step " + park.Step + " did not complete in resume --attach; " + next
		case model.StatusFailed:
			why := state.FailureReason
			if why == "" {
				why = "step " + park.Step + " failed in resume --attach"
			}
			l.StatusReason = why + "; " + next
		}
	})
}
