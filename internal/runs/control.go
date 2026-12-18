package runs

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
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
	// ErrActive refuses to re-run a run that has not ended: it is
	// interrupted or parked.
	ErrActive = errors.New("the run has not ended; stop or abandon it first")
)

// stopWait is how long stop waits for a signaled driver to record the stop:
// the agent's group gets SIGTERM, then SIGKILL 3 s later, then the run's
// state is written.
var stopWait = 30 * time.Second

// allow refuses action when the run's status doesn't list it, with the error
// that says why.
func allow(info Info, action string) error {
	if slices.Contains(info.Actions, action) {
		return nil
	}
	var kind error
	switch {
	case info.Status == Running:
		kind = ErrRunning
	case info.Status == Abandoned:
		kind = ErrClosed
	case info.Status == Completed:
		kind = ErrCompleted
	case action == ActionResume && info.Park != nil && info.Park.Kind == model.ParkTerminal:
		kind = ErrAttach
	case action == ActionRerun:
		kind = ErrActive
	default:
		return fmt.Errorf("the run %s is %s, which does not allow %s", info.ID, info.Status, action)
	}
	return fmt.Errorf("%w: %s", kind, info.ID)
}

// Stop stops the run in dir and returns its status. A running run's driver
// gets SIGTERM: it cancels the running step, whose process group gets SIGTERM
// and then SIGKILL 3 s later, and records the run stopped. A driver that died
// before it recorded the stop leaves the run interrupted, which is then
// stopped as one with no driver is. A run with no driver, interrupted or
// parked, is recorded stopped, after its orphaned process groups are ended.
// Stopping a run that is not active reports its status and changes nothing,
// except that it ends the process groups the run still records and writes the
// closed marker a completed run lacks. Stop reports success only once the run
// records no process group.
func Stop(dir string) (Info, error) {
	info, err := Status(dir)
	if err != nil || info.Status != Running {
		return stopIdle(dir, info, err)
	}
	pid, err := driverPID(dir)
	if err != nil {
		return info, err
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return info, fmt.Errorf("signal the run's driver (PID %d): %w", pid, err)
	}
	for deadline := time.Now().Add(stopWait); ; time.Sleep(20 * time.Millisecond) {
		if info, err = Status(dir); err != nil || info.Status != Running {
			break
		}
		if time.Now().After(deadline) {
			return info, fmt.Errorf("the run's driver (PID %d) has not stopped after %s", pid, stopWait)
		}
	}
	if err != nil || info.Status == Interrupted {
		return stopIdle(dir, info, err)
	}
	// The driver recorded how the run ended. A group it still records is one
	// whose end its cleanup could not confirm.
	if groups, err := recordedGroups(dir); err != nil || len(groups) > 0 {
		return info, errors.Join(err, leftGroupsError(info.ID, groups))
	}
	return info, nil
}

// stopIdle stops the run in dir, which no driver held when its status, info,
// was read.
func stopIdle(dir string, info Info, err error) (Info, error) {
	if err != nil {
		return info, err
	}
	if !slices.Contains(info.Actions, ActionStop) {
		// Not active: nothing to stop, but what its driver could not finish.
		if info.Status == Completed {
			if closed, err := runlock.IsClosed(dir); err != nil {
				return info, err
			} else if !closed {
				if err := runlock.Close(dir); err != nil {
					return info, err
				}
			}
		}
		if groups, err := recordedGroups(dir); err != nil || len(groups) == 0 {
			return info, err
		}
		if err := settle(dir, "", func(*model.Lifecycle) {}); err != nil {
			return info, err
		}
		return Status(dir)
	}
	err = settle(dir, ActionStop, func(l *model.Lifecycle) {
		l.Status, l.StatusReason = model.StatusStopped, "stopped by prodcaptain stop"
	})
	now, statusErr := Status(dir)
	if err != nil && statusErr == nil && !slices.Contains(now.Actions, ActionStop) {
		return stopIdle(dir, now, nil) // the run ended meanwhile: there is nothing to stop
	}
	if err != nil {
		return info, err
	}
	return now, statusErr
}

// recordedGroups are the process groups the run's state records.
func recordedGroups(dir string) ([]model.ProcessGroup, error) {
	state, err := readState(dir)
	return state.Groups, err
}

// leftGroupsError says that the run's driver left the groups running, maybe,
// and what ends them.
func leftGroupsError(id string, groups []model.ProcessGroup) error {
	if len(groups) == 0 {
		return nil
	}
	pgids := make([]string, len(groups))
	for i, g := range groups {
		pgids[i] = strconv.Itoa(g.PGID)
	}
	return fmt.Errorf("the run's driver has left the run, but could not confirm that its process group %s ended; run prodcaptain stop %s again to end it", strings.Join(pgids, ", "), id)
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

// Resume checks that the run in dir may continue and starts its driver. The
// driver checks again, under the run lock, that the run still has the state
// seen here, ends the process groups an earlier driver left, and re-runs the
// incomplete step from the run's snapshot.
func Resume(dir string, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	if err := allow(info, ActionResume); err != nil {
		return info, err
	}
	return launch(dir, info.stamp, o)
}

// Rerun starts a new run of the run in dir's workflow, with its parameters,
// project and worktree, from the content and pins in spec. Once it has checked
// what the new run starts from and run its prerequisites, it ends the process
// groups the old run still records, and creates no run when one can't be
// ended: it would share the worktree with the new run's steps. The new run
// names the old one as its parent. The built-in steps find what the old run
// left in git and on GitHub, and reuse it. Once the new run exists, the Info
// returned is the new run's, even when its launch fails; before, it is empty.
func Rerun(dir string, spec Spec, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return Info{}, err
	}
	if err := allow(info, ActionRerun); err != nil {
		return Info{}, err
	}
	spec.Workflow, spec.Params, spec.Project, spec.Worktree, spec.Parent = info.Workflow, info.Params, info.Project, info.Worktree, info.ID
	file, err := spec.start()
	if err != nil {
		return Info{}, err
	}
	if groups, err := recordedGroups(dir); err != nil {
		return Info{}, err
	} else if len(groups) > 0 {
		if err := settle(dir, ActionRerun, func(*model.Lifecycle) {}); err != nil {
			return Info{}, err
		}
	}
	newDir, run, err := create(spec, file)
	if err != nil {
		return Info{Run: run, Dir: newDir}, err
	}
	launched, err := Launch(newDir, o)
	if launched.ID == "" {
		launched.Run, launched.Dir = run, newDir
	}
	return launched, err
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
// Abandoning an abandoned run writes the marker and releases the claim again,
// both of which change nothing when done, so it finishes an abandon that
// failed or crashed half-way.
func Abandon(dir string) (AbandonResult, error) {
	info, err := Status(dir)
	if err != nil {
		return AbandonResult{Info: info}, err
	}
	if info.Status != Abandoned {
		if err := allow(info, ActionAbandon); err != nil {
			return AbandonResult{Info: info}, err
		}
		err := settle(dir, ActionAbandon, func(l *model.Lifecycle) { l.Status, l.StatusReason = model.StatusAbandoned, "" })
		if err != nil && !errors.Is(err, ErrClosed) { // ErrClosed: another abandon got there first
			return AbandonResult{Info: info}, err
		}
	}
	if err := runlock.Close(dir); err != nil {
		return AbandonResult{Info: info}, err
	}
	result := AbandonResult{}
	var releaseErr error
	switch gitDir, err := claim.GitDir(info.Worktree); {
	case err == nil:
		result.ClaimReleased, releaseErr = claim.Release(gitDir, info.ID)
	case errors.Is(err, claim.ErrNoCheckout): // a worktree that is gone, or no git checkout, holds no claim
	default:
		releaseErr = err
	}
	result.Info, err = Status(dir)
	return result, errors.Join(err, releaseErr)
}

// settle changes the status of a run no driver holds. It takes the run lock,
// so no driver starts meanwhile, and checks under it that the run's status
// still allows action, unless action is empty. It then ends the process
// groups a crashed driver left, each only while its start time matches, and
// records change. When a group's cleanup fails it records nothing, so the
// groups stay recorded and a retry ends them.
func settle(dir, action string, change func(*model.Lifecycle)) error {
	active, err := runlock.Acquire(dir)
	if err != nil {
		return fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(dir)
	s, err := readSnapshot(dir)
	if err != nil {
		return err
	}
	if action != "" {
		run, err := ReadRun(dir)
		if err != nil {
			return err
		}
		if err := allow(describe(run, dir, s), action); err != nil {
			return err
		}
	}
	if err := endGroups(s.state.Groups); err != nil {
		return err
	}
	return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		change(l)
		l.Groups, l.Driver = nil, nil
	})
}

// endGroups ends each of the process groups a driver left with endOrphan, and
// reports every one whose cleanup failed.
func endGroups(groups []model.ProcessGroup) error {
	var errs []error
	for _, g := range groups {
		if err := endOrphan(g); err != nil {
			errs = append(errs, fmt.Errorf("end the orphaned process group %d: %w", g.PGID, err))
		}
	}
	return errors.Join(errs...)
}

// endOrphan ends a process group a driver left, with SIGTERM and then SIGKILL
// 3 s later, only while its leader's start time is the recorded one: a PID
// that now names another process is left alone, and a group that outlived its
// leader is an error. It is a variable so a test can make a cleanup fail.
var endOrphan = func(g model.ProcessGroup) error {
	return interactive.CleanupProcess(interactive.ProcessMetadata{
		ChildPID: g.PID, PGID: g.PGID, StartTime: g.StartTime,
	}, interactive.DefaultTerminationGrace)
}
