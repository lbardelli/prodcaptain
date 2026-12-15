package runs

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
)

// Refusals of the run commands. Each wraps the run's ID.
var (
	ErrRunning   = errors.New("the run is running")
	ErrCompleted = errors.New("the run has completed")
	ErrAttach    = errors.New("the run waits at an interactive step")
)

// stopWait is how long stop waits for a signaled driver to record the stop:
// the agent's group gets SIGTERM, then SIGKILL 3 s later, then the run's
// state is written.
var stopWait = 30 * time.Second

// Stop stops the run in dir and returns its status. A running run's driver
// gets SIGTERM: it cancels the running step, whose process group gets SIGTERM
// and then SIGKILL 3 s later, and records the run stopped. A run with no
// driver, interrupted or parked, is recorded stopped, after its orphaned
// process groups are ended. Stopping a run that is not active reports its
// status and changes nothing.
func Stop(dir string) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	switch {
	case info.Status == Running:
		pid, err := driverPID(dir)
		if err != nil {
			return info, err
		}
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return info, fmt.Errorf("signal the run's driver (PID %d): %w", pid, err)
		}
		for deadline := time.Now().Add(stopWait); ; time.Sleep(20 * time.Millisecond) {
			if info, err = Status(dir); err != nil || info.Status != Running {
				return info, err
			}
			if time.Now().After(deadline) {
				return info, fmt.Errorf("the run's driver (PID %d) has not stopped after %s", pid, stopWait)
			}
		}
	case info.Status == Interrupted || parked(info.Status):
		if err := settle(dir, func(l *model.Lifecycle) {
			l.Status, l.StatusReason = model.StatusStopped, "stopped by prodcaptain stop"
		}); err != nil {
			return info, err
		}
		return Status(dir)
	default:
		return info, nil
	}
}

// driverPID is the PID of the driver that holds the run, once it has recorded
// itself, and only while its start time matches, so a reused PID is never
// signaled.
func driverPID(dir string) (int, error) {
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		info, err := Status(dir)
		if err != nil {
			return 0, err
		}
		if info.Status != Running {
			return 0, fmt.Errorf("the run is %s now; stop it again if it needs stopping", info.Status)
		}
		if d := info.driver; d != nil && d.PID == info.PID && interactive.ProcessIdentityMatches(d.PID, d.StartTime) {
			return d.PID, nil
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("the process holding the run (PID %d) is not its recorded driver; retry", info.PID)
		}
	}
}

// Resume checks that the run in dir may continue, ends the process groups an
// interrupted run left, and starts its driver, which re-runs the incomplete
// step from the run's snapshot.
func Resume(dir string, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	switch {
	case info.Status == Running:
		return info, fmt.Errorf("%w: %s", ErrRunning, info.ID)
	case info.Status == Abandoned:
		return info, fmt.Errorf("%w: %s", ErrClosed, info.ID)
	case info.Status == Completed:
		return info, fmt.Errorf("%w: %s", ErrCompleted, info.ID)
	case info.Park != nil && info.Park.Kind == model.ParkTerminal:
		return info, fmt.Errorf("%w: %s", ErrAttach, info.ID)
	case info.Status == Interrupted:
		if err := settle(dir, func(*model.Lifecycle) {}); err != nil {
			return info, err
		}
	}
	return Launch(dir, o)
}

// Rerun starts a new run of the run in dir's workflow, with its parameters,
// project and worktree, from the content and pins in spec. The new run names
// the old one as its parent. The built-in steps find what the old run left in
// git and on GitHub, and reuse it.
func Rerun(dir string, spec Spec, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	if info.Status == Running {
		return info, fmt.Errorf("%w: %s", ErrRunning, info.ID)
	}
	spec.Workflow, spec.Params, spec.Project, spec.Worktree, spec.Parent = info.Workflow, info.Params, info.Project, info.Worktree, info.ID
	newDir, _, err := Create(spec)
	if err != nil {
		return Info{}, err
	}
	return Launch(newDir, o)
}

// AbandonResult is what abandon did.
type AbandonResult struct {
	Info
	// ClaimReleased says whether the run held its worktree's claim, which is
	// released now.
	ClaimReleased bool `json:"claim_released"`
}

// Abandon closes the run in dir for good: it ends the process groups an
// interrupted run left, records the run abandoned, writes the closed marker
// and releases the worktree claim the run holds. Nothing is rolled back.
// Abandoning an abandoned run changes nothing.
func Abandon(dir string) (AbandonResult, error) {
	info, err := Status(dir)
	if err != nil {
		return AbandonResult{Info: info}, err
	}
	switch info.Status {
	case Running:
		return AbandonResult{Info: info}, fmt.Errorf("%w: %s", ErrRunning, info.ID)
	case Completed:
		return AbandonResult{Info: info}, fmt.Errorf("%w: %s", ErrCompleted, info.ID)
	case Abandoned:
		return AbandonResult{Info: info}, nil
	}
	if err := settle(dir, func(l *model.Lifecycle) { l.Status, l.StatusReason = model.StatusAbandoned, "" }); err != nil {
		return AbandonResult{Info: info}, err
	}
	if err := runlock.Close(dir); err != nil {
		return AbandonResult{Info: info}, err
	}
	result := AbandonResult{}
	var releaseErr error
	// A worktree that is no git checkout, or is gone, holds no claim.
	if gitDir, err := claim.GitDir(info.Worktree); err == nil {
		result.ClaimReleased, releaseErr = claim.Release(gitDir, info.ID)
	}
	result.Info, err = Status(dir)
	return result, errors.Join(err, releaseErr)
}

// settle changes the status of a run no driver holds. It takes the run lock,
// so no driver starts meanwhile, ends the process groups a crashed driver
// left, each only while its start time matches, and records change.
func settle(dir string, change func(*model.Lifecycle)) error {
	active, err := runlock.Acquire(dir)
	if err != nil {
		return fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(dir)
	state, err := readState(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, g := range state.Groups {
		errs = append(errs, endOrphan(g))
	}
	errs = append(errs, stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		change(l)
		l.Groups, l.Driver = nil, nil
	}))
	return errors.Join(errs...)
}

// endOrphan ends a process group a driver left, with SIGTERM and then SIGKILL
// 3 s later, only while its leader's start time is the recorded one: a PID
// that now names another process is left alone.
func endOrphan(g model.ProcessGroup) error {
	return interactive.CleanupProcess(interactive.ProcessMetadata{
		ChildPID: g.PID, PGID: g.PGID, StartTime: g.StartTime,
	}, interactive.DefaultTerminationGrace)
}
