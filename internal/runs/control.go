package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/devices"
	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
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

// teardownWait is how long stop waits, once a driver has recorded how the run
// ended, for it to end the check service and stop what the run started in
// the project's VM and on its test devices. It is longer than the limactl and
// device tool calls of that cleanup, of 1 and 2 minutes each.
var teardownWait = 5 * time.Minute

// awaitingTeardown is called when stop starts that wait. A test sets it.
var awaitingTeardown = func() {}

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
//
// A driver that has recorded how the run ended holds the run still, while it
// stops what the run started (#82). Stop doesn't signal it, or count that
// wait against the driver's: it waits for the driver to let the run go, for
// teardownWait, and then stops the run as one with no driver.
func Stop(dir string) (Info, error) {
	info, err := Status(dir)
	if err != nil || info.Status != Running {
		return stopIdle(dir, info, err)
	}
	pid, ending, err := driverPID(dir)
	if err != nil {
		return info, err
	}
	if ending {
		info, err = awaitTeardown(dir, pid)
		return stopIdle(dir, info, err)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return info, fmt.Errorf("signal the run's driver (PID %d): %w", pid, err)
	}
	for deadline := time.Now().Add(stopWait); ; time.Sleep(20 * time.Millisecond) {
		if info, err = Status(dir); err != nil || info.Status != Running {
			break
		}
		if tearingDown(info) { // the stop is recorded
			if info, err = awaitTeardown(dir, pid); err != nil {
				return info, err
			}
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
// signaled. ending says that the driver has recorded how the run ended, and
// stops what the run started (tearingDown).
func driverPID(dir string) (pid int, ending bool, err error) {
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		info, err := Status(dir)
		if err != nil {
			return 0, false, err
		}
		if info.Status != Running {
			return 0, false, fmt.Errorf("the run is %s now; stop it again if it needs stopping", info.Status)
		}
		if d := info.driver; d != nil && d.PID == info.PID && interactive.ProcessIdentityMatches(d.PID, d.StartTime) {
			return d.PID, false, nil
		}
		if tearingDown(info) {
			return info.ending.PID, true, nil
		}
		if time.Now().After(deadline) {
			return 0, false, fmt.Errorf("the process holding the run (PID %d) is not its recorded driver; retry", info.PID)
		}
	}
}

// tearingDown says that the run's lock is held by the driver that recorded
// how the run ended, while its start time matches: it is stopping what the
// run started, and then lets the run go.
func tearingDown(info Info) bool {
	e := info.ending
	return info.Status == Running && e != nil && interactive.ProcessIdentityMatches(e.PID, e.StartTime)
}

// awaitTeardown waits, for teardownWait, until the driver pid, which has
// recorded how the run in dir ended, has stopped what the run started and let
// the run go, and returns the run's status then.
func awaitTeardown(dir string, pid int) (Info, error) {
	awaitingTeardown()
	for deadline := time.Now().Add(teardownWait); ; time.Sleep(20 * time.Millisecond) {
		info, err := Status(dir)
		if err != nil || info.Status != Running {
			return info, err
		}
		if info.driver != nil { // a driver holds the run again
			return info, fmt.Errorf("the run %s was resumed meanwhile; stop it again if it needs stopping", info.ID)
		}
		if time.Now().After(deadline) {
			return info, fmt.Errorf("the run %s has ended, but its driver (PID %d) is still stopping what it started in the project's VM and on its test devices after %s; run prodcaptain stop %s again once it has", info.ID, pid, teardownWait, info.ID)
		}
	}
}

// Resume checks that the run in dir may continue and starts its driver. The
// driver checks again, under the run lock, that the run still has the state
// seen here, ends the process groups an earlier driver left, and re-runs the
// incomplete step from the run's snapshot.
func Resume(dir string, o LaunchOptions) (Info, error) {
	return ResumeWith(dir, Changes{}, o)
}

// Changes are what a resume changes before the run continues.
type Changes struct {
	// From is a read-only node to run again (J5.4), with every later step of
	// its scopes, which read its output: its step IDs from the top of the
	// workflow, as the run's status names its step (review/challenge), or one
	// step ID of a scope the run is in.
	From string
	// Role is the pinned role whose Provider or Model changes (J5.3); given
	// alone, it is the role the incomplete agent step runs as. Each change is
	// recorded in the run's pins.
	Role, Provider, Model string
	// Account is the account of its provider the incomplete agent step runs
	// on, in a new session (J5.3, ADR-008); 0 leaves it as it is. It is
	// recorded in the run's pins, and the provider's later steps run on it
	// too.
	Account int
	// FixHandoff sends the invalid handoff the run is blocked at back to the
	// agent step that wrote it (#175): the run goes back to that step, whose
	// new session is told what was wrong. Its output files stay.
	FixHandoff bool
	// reopen is the contracts gate the run goes back to (Reopens).
	reopen string
	// rerun is the agent step of a blocked handoff the run goes back to, from
	// its prompt (handoff.Rerun, #182).
	rerun string
	// CheckRewind, when set, refuses a From whose node, the agent step node
	// of the run in runDir, can't run again on the worktree as it is now. It
	// is called before anything changes.
	CheckRewind func(runDir, worktree string, node *model.Step) error
}

// ErrInvalidChange refuses a resume whose changes can't be made. Nothing is
// changed and nothing runs.
var ErrInvalidChange = errors.New("invalid resume")

// ResumeWith is Resume after the changes c: under the run lock, and only while
// the run still has the state Resume read, it records each pin change and
// moves the run's position back to c.From through the engine's rewind. A
// change naming the reviewer or the challenger writes the run's
// independence.json again. A change that is refused changes nothing.
func ResumeWith(dir string, c Changes, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	return ResumeAt(info, c, o)
}

// ResumeAt is ResumeWith on the observation info of the run in info.Dir, as
// Record returns it: the run continues only while it still has that state.
//
// A run past a contracts gate whose documents changed since their approval
// goes back to the gate first (Reopens, J8.9), however it is resumed, so it
// never continues on documents nobody approved.
func ResumeAt(info Info, c Changes, o LaunchOptions) (Info, error) {
	// Its changes saved away by another run's recovery, its incomplete step
	// can't go on safely (J5.3, J5.10): a re-run reuses its branch, commits
	// and PR.
	if slices.Contains(info.Actions, ActionResume) {
		why, err := TakenFrom(info.Dir, info.ID)
		if err != nil {
			return info, err
		}
		if why != "" {
			if !slices.Contains(info.Actions, ActionRerun) {
				why += "; stop it with `prodcaptain stop " + info.ID + "` before its re-run"
			}
			return info, fmt.Errorf("%w: %s", ErrRecovered, why)
		}
	}
	// Where the run asks is recorded only by the launch: a resume that is
	// refused leaves it as it was.
	info, seen, err := prepareResume(info, c, o.Asking)
	if err != nil {
		return info, err
	}
	return launch(info.Dir, seen, o)
}

// prepareResume is ResumeAt up to the launch: it checks the resume, makes its
// changes and returns the stamp of the state the driver then runs from.
// asking is where the resume's launch records that the run asks, "" to keep
// what the run records (ADR-019).
func prepareResume(info Info, c Changes, asking string) (Info, string, error) {
	dir := info.Dir
	// A resume that stopped half-way is finished first, so the park and the
	// position this one decides on are the ones it left.
	info, err := startResume(info)
	if err != nil {
		return info, "", err
	}
	if err := allow(info, ActionResume); err != nil {
		return info, "", err
	}
	if c.FixHandoff {
		if c.From != "" {
			return info, "", fmt.Errorf("%w: --fix-handoff and --from each name the step the run goes back to; give one", ErrInvalidChange)
		}
		if !slices.Contains(info.Actions, ActionFixHandoff) {
			return info, "", fmt.Errorf("%w: --fix-handoff: the run %s is not blocked at an invalid handoff; resume it without --fix-handoff", ErrInvalidChange, info.ID)
		}
	}
	reopen, err := Reopens(dir)
	if err != nil {
		return info, "", err
	}
	if reopen != "" && c.From != "" {
		return info, "", fmt.Errorf("%w: --from %s: the contract documents changed since their approval, so the run goes back to the contracts gate %s first; resume without --from", ErrInvalidChange, c.From, reopen)
	}
	if reopen != "" && c.FixHandoff {
		return info, "", fmt.Errorf("%w: --fix-handoff: the contract documents changed since their approval, so the run goes back to the contracts gate %s first; resume without --fix-handoff", ErrInvalidChange, reopen)
	}
	// The interactive step runs in a terminal: the driver can't run it,
	// unless the run will ask in the box once resumed (ADR-019).
	if asking == "" {
		asking = Asking(dir)
	}
	if reopen == "" && info.Park != nil && info.Park.Kind == model.ParkTerminal && asking != InBox {
		return info, "", fmt.Errorf("%w: %s", ErrAttach, info.ID)
	}
	c.reopen = reopen
	// A run blocked by its agent, whose step runs again once the blocker is
	// fixed, goes back to that step, from its prompt (#182), unless --from or
	// the contracts gate names another step.
	if r, ok := handoff.RerunOf(info.Park); ok && reopen == "" && c.From == "" && !c.FixHandoff {
		c.rerun = r.Agent
	}
	seen := info.stamp
	if c.From != "" || c.FixHandoff || c.Role != "" || c.Provider != "" || c.Model != "" || c.Account != 0 || c.reopen != "" || c.rerun != "" {
		if seen, err = change(dir, info, c); err != nil {
			return info, "", err
		}
	}
	if err := recordNewCLIs(dir); err != nil {
		return info, "", err
	}
	return info, seen, nil
}

// recordNewCLIs records in the pins of the run in dir the CLI of each
// provider its roles use and the run has found none of, once there is one: a
// preflight blocked on a missing CLI has the operator install it and resume.
// No agent of the run ran on that provider yet, so the run still uses one
// build of each CLI. One that is still missing is left to the check or the
// launch that needs it.
func recordNewCLIs(dir string) error {
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return err
	}
	found := map[string]profile.CLIPin{}
	for _, role := range pins.Effective().Roles {
		if _, recorded := pins.CLIs[role.Provider]; recorded {
			continue
		}
		if _, done := found[role.Provider]; done {
			continue
		}
		r, err := agentcli.Resolve(context.Background(), role.Provider, os.Getenv)
		if errors.Is(err, agentcli.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		found[role.Provider] = profile.CLIPin{Path: r.Path, Version: r.Version, Source: r.Source}
	}
	if len(found) == 0 {
		return nil
	}
	return profile.AddCLIs(dir, found)
}

// FinishResume is the status of the run in dir once a resume of it that
// stopped half-way is finished (finishFirst): what a command that decides on
// its park, as resume --json does on a terminal park, reads. A run whose
// snapshot this binary can't run is refused first (startResume).
func FinishResume(dir string) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	return startResume(info)
}

// startResume is where every resume of the run info observed starts: it
// refuses a run whose snapshot this binary can't run (checkSnapshot) before it
// changes anything, then finishes a resume that stopped half-way
// (finishFirst).
func startResume(info Info) (Info, error) {
	if err := checkSnapshot(info); err != nil {
		return info, err
	}
	return finishFirst(info)
}

// finishFirst finishes, under the run lock, a resume of the run info observed
// that stopped half-way (finishResume), while the run still has that state,
// and returns the run as it left it; with none, info as it is.
func finishFirst(info Info) (Info, error) {
	if _, err := os.Stat(filepath.Join(info.Dir, ResumeFile)); errors.Is(err, fs.ErrNotExist) {
		return info, nil
	} else if err != nil {
		return info, err
	}
	if _, err := finishPending(info.Dir, info.stamp); err != nil {
		return info, err
	}
	return Status(info.Dir)
}

// reopen is the contracts gate's check, and reopenBuiltin the gate's
// built-in, which contract.Register installs (SetReopen).
var (
	reopen        func(dir string) (string, error)
	reopenBuiltin string
)

// SetReopen installs check as the step a run must go back to before it
// continues, a step of the built-in builtin: the contracts gate, once a
// document it approved changed. It is called once, as the built-ins are
// registered.
func SetReopen(builtin string, check func(dir string) (string, error)) {
	reopen, reopenBuiltin = check, builtin
}

// Reopens is the full path of the step the run in dir must go back to before
// it continues, or "" when it may continue where it is.
func Reopens(dir string) (string, error) {
	if reopen == nil {
		return "", nil
	}
	return reopen(dir)
}

// sameAt reports whether two states of a run are at the same step with the
// same park.
func sameAt(a, b model.RunState) bool {
	pa, _ := json.Marshal(a.CurrentStep)
	pb, _ := json.Marshal(b.CurrentStep)
	ka, _ := json.Marshal(a.Lifecycle.Park)
	kb, _ := json.Marshal(b.Lifecycle.Park)
	return bytes.Equal(pa, pb) && bytes.Equal(ka, kb)
}

// ErrNotRecorded refuses human input to a run that no longer waits as the
// command found it: nothing is written.
var ErrNotRecorded = errors.New("nothing was recorded")

// Record writes human input to the run info observed (architecture, Human input): an
// answer to the question it waits at, or the approval of its contracts gate.
// Under the run lock, while no driver holds the run and it still has the
// state info names, it calls write, then writes the state again, so a command
// that saw the state before, such as a second answer, is refused and writes
// nothing. It returns info at the state it left, for ResumeAt: the driver
// then runs from it. A run that changed is refused, and nothing is written.
func Record(info Info, write func() error) (Info, error) {
	dir := info.Dir
	active, err := runlock.Acquire(dir)
	if err != nil {
		return info, fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return info, fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(dir)
	before, err := readSnapshot(dir)
	if err != nil {
		return info, err
	}
	if before.stamp != info.stamp {
		return info, fmt.Errorf("%w: the run %s changed since it was read: retry", ErrNotRecorded, info.ID)
	}
	// A resume that stopped half-way is finished first (finishResume). One
	// that moved the run's position, or its park, leaves it in another state
	// than the one the input was checked against.
	if _, err := os.Stat(filepath.Join(dir, ResumeFile)); err == nil {
		if err := finishResume(dir); err != nil {
			return info, err
		}
		after, err := readSnapshot(dir)
		if err != nil {
			return info, err
		}
		if !sameAt(before.state, after.state) {
			return info, fmt.Errorf("%w: the run %s had an unfinished resume, which moved it: run prodcaptain status %s", ErrNotRecorded, info.ID, info.ID)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return info, err
	}
	// The input answers the park the run waits at: one of the step it is at.
	if p := before.state.Lifecycle.Park; p == nil || p.Step != currentStep(&before.state) {
		return info, fmt.Errorf("%w: the run %s does not wait at the step it is at: run prodcaptain status %s", ErrNotRecorded, info.ID, info.ID)
	}
	if err := write(); err != nil {
		return info, err
	}
	if err := stateio.UpdateLifecycle(dir, func(*model.Lifecycle) {}); err != nil {
		return info, err
	}
	if info.stamp, err = stateStamp(dir); err != nil {
		return info, err
	}
	return info, nil
}

// change makes the changes c to the run info describes, which the run lock
// fences from any driver, and returns the stamp of the state it leaves. The
// state is written even when only the pins change, so a driver launched from
// the state seen before is refused, and none runs on the old pins.
//
// The pin changes and the position c.From moves the run back to are written
// to ResumeFile first, then made: a resume that fails or crashes between the
// writes is finished by the next command that resumes or launches the run
// (finishResume), so they are made both or neither.
func change(dir string, info Info, c Changes) (string, error) {
	active, err := runlock.Acquire(dir)
	if err != nil {
		return "", fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return "", fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(dir)
	s, err := readSnapshot(dir)
	if err != nil {
		return "", err
	}
	if s.stamp != info.stamp {
		return "", fmt.Errorf("the run %s changed while it was being resumed; nothing was changed: retry", info.ID)
	}
	// An unfinished resume first, so this one starts from what it changed.
	if err := finishResume(dir); err != nil {
		return "", err
	}
	pins, err := pinChanges(dir, c)
	if err != nil {
		return "", err
	}
	var rewound *model.RunState
	if c.From != "" {
		state, _, err := runner.Rewind(filepath.Join(dir, StateFile), c.From)
		if err != nil {
			return "", fmt.Errorf("%w: --from %s: %w", ErrInvalidChange, c.From, err)
		}
		if c.CheckRewind != nil {
			pos, err := runner.IncompleteStep(filepath.Join(dir, StateFile), &state)
			if err != nil {
				return "", err
			}
			if err := c.CheckRewind(dir, info.Worktree, pos.Step); err != nil {
				return "", fmt.Errorf("%w: --from %s: %w", ErrInvalidChange, c.From, err)
			}
		}
		rewound = &state
	} else if c.FixHandoff {
		r, ok := handoff.Pending(info.Park)
		if !ok {
			return "", fmt.Errorf("%w: --fix-handoff: the run %s is not blocked at an invalid handoff", ErrInvalidChange, info.ID)
		}
		state, _, err := runner.RewindAgent(filepath.Join(dir, StateFile), r.Agent)
		if err != nil {
			return "", fmt.Errorf("%w: --fix-handoff: step %s can't run again: %w; end the run with prodcaptain abandon %s and run it again with prodcaptain rerun %s",
				ErrInvalidChange, r.Agent, err, info.ID, info.ID)
		}
		rewound = &state
	} else if c.reopen != "" {
		state, _, err := runner.RewindBuiltin(filepath.Join(dir, StateFile), c.reopen, reopenBuiltin)
		if err != nil {
			return "", fmt.Errorf("the contract documents changed since their approval, and run %s can't go back to the contracts gate %s: %w; restore the approved documents, or end the run with prodcaptain abandon %s and run it again", info.ID, c.reopen, err, info.ID)
		}
		rewound = &state
	} else if c.rerun != "" {
		// As --fix-handoff: nothing delivers before the handoff is checked,
		// so the agent's edits stay, and its new session works on them.
		state, _, err := runner.RewindAgent(filepath.Join(dir, StateFile), c.rerun)
		if err != nil {
			return "", fmt.Errorf("%w: run %s can't run the blocked agent's step %s again: %w; end the run with prodcaptain abandon %s and run it again with prodcaptain rerun %s",
				ErrInvalidChange, info.ID, c.rerun, err, info.ID, info.ID)
		}
		rewound = &state
	}
	// --role alone: the incomplete agent step runs as that role.
	var stepFrom string
	state := rewound
	if state == nil && (c.Role != "" || c.Account != 0) {
		current, err := stateio.ReadState(filepath.Join(dir, StateFile))
		if err != nil {
			return "", err
		}
		state = &current
	}
	if c.Role != "" && c.Provider == "" && c.Model == "" {
		roleChange, err := stepRoleChange(dir, state, c.Role)
		if err != nil {
			return "", err
		}
		if roleChange != nil {
			pins, stepFrom = append(pins, *roleChange), roleChange.From
		}
	}
	if c.Account != 0 {
		accountChange, err := stepAccountChange(dir, info.Project, state, c)
		if err != nil {
			return "", err
		}
		if accountChange != nil {
			pins = append(pins, *accountChange)
		}
	}
	if err := profile.CheckPinChanges(dir, pins); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidChange, err)
	}
	now := time.Now().UTC()
	for i := range pins {
		pins[i].At = now // what a later finishResume finds them recorded by
	}
	// Counted before the run moves: a resume that fails after it leaves the
	// run blocked where it was, and only the automatic send-back is lost.
	if c.FixHandoff {
		if _, err := handoff.SendBack(dir); err != nil {
			return "", err
		}
	}
	pending := pendingResume{Changes: pins}
	if rewound != nil {
		pending.Position = &rewound.CurrentStep
	}
	if err := stateio.WriteJSONDurable(filepath.Join(dir, ResumeFile), pending); err != nil {
		return "", fmt.Errorf("record the resume: %w", err)
	}
	if err := finishResume(dir); err != nil {
		return "", err
	}
	// Written again whenever the reviewer or the challenger is named, or a
	// step of theirs runs as another role, so a retry of a resume that
	// recorded its pin change and then failed leaves it matching the pins
	// for a side that hasn't run (selection.WriteIndependence).
	if c.Role == "reviewer" || c.Role == "challenger" || stepFrom == "reviewer" || stepFrom == "challenger" {
		now, err := profile.ReadPins(dir)
		if err != nil {
			return "", err
		}
		if _, err := selection.WriteIndependence(dir, now); err != nil {
			return "", err
		}
	}
	return stateStamp(dir)
}

// ResumeFile is a resume's changes, written before any of them is made, and
// removed once all are: the pin changes it records and the position it moves
// the run back to.
const ResumeFile = "resume.json"

type pendingResume struct {
	Changes  []profile.PinChange `json:"changes"`
	Position *model.CurrentStep  `json:"position,omitempty"`
}

// finishResume makes the changes of the resume ResumeFile records, those not
// made yet, and removes it; with no ResumeFile it does nothing. The caller
// holds the run lock. The state is written even with no position to move to,
// so a driver launched from the state before is refused.
func finishResume(dir string) error {
	path := filepath.Join(dir, ResumeFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var pending pendingResume
	if err := json.Unmarshal(data, &pending); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if err := profile.CompletePinChanges(dir, pending.Changes); err != nil {
		return fmt.Errorf("finish the resume recorded in %s: %w", path, err)
	}
	if pending.Position != nil {
		// The run goes back: an interactive step's question, reply or
		// session from before is not taken up again; the step starts over
		// when the run reaches it (ADR-019).
		if err := ask.CloseAll(dir); err != nil {
			return fmt.Errorf("finish the resume recorded in %s: %w", path, err)
		}
		// One write moves the run and drops the park of the step it left: at
		// the position it moves to nothing waits yet, and a parked run is
		// stopped there until its driver runs. No reader sees the one
		// without the other.
		if err := stateio.UpdateState(dir, func(s *model.RunState) {
			s.CurrentStep = *pending.Position
			if l := &s.Lifecycle; l.Park != nil {
				l.Park = nil
				if l.Status == model.StatusParked {
					l.Status = model.StatusStopped
				}
			}
		}); err != nil {
			return err
		}
	} else if err := stateio.UpdateLifecycle(dir, func(*model.Lifecycle) {}); err != nil {
		return err
	}
	// The state reaches the disk before ResumeFile goes: a machine crash
	// between them leaves ResumeFile, which the next resume finishes again.
	if err := errors.Join(stateio.SyncDirectory(filepath.Join(dir, StateFile)), stateio.SyncDirectory(dir)); err != nil {
		return fmt.Errorf("make the resumed state durable: %w", err)
	}
	return os.Remove(path)
}

// finishPending finishes, under the run lock, the resume ResumeFile records
// for the run in dir, while the run still has the state the stamp seen names,
// and returns the stamp of the state it leaves.
func finishPending(dir, seen string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, ResumeFile)); errors.Is(err, fs.ErrNotExist) {
		return seen, nil
	}
	active, err := runlock.Acquire(dir)
	if err != nil {
		return "", fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return "", fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(dir)
	if now, err := stateStamp(dir); err != nil || now != seen {
		return "", errors.Join(err, fmt.Errorf("%w: the run changed while it was being launched; retry", errChanged))
	}
	if err := finishResume(dir); err != nil {
		return "", err
	}
	return stateStamp(dir)
}

// pinChanges are the pin changes c makes to the run in dir: its role's
// provider and model, each only when it differs. A provider change with no
// model leaves the model to the new provider's default, as a model pinned for
// one provider names nothing on the other; that is recorded too.
func pinChanges(dir string, c Changes) ([]profile.PinChange, error) {
	if c.Role == "" {
		if c.Provider != "" || c.Model != "" {
			return nil, fmt.Errorf("%w: --provider and --model need --role <role>, the role whose pin changes", ErrInvalidChange)
		}
		return nil, nil
	}
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return nil, err
	}
	pin, err := selection.Role(pins, c.Role)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidChange, err)
	}
	if c.Provider == "" && c.Model == "" {
		return nil, nil // the role runs the incomplete step: stepRoleChange
	}
	key := "roles." + c.Role + "."
	reason := "prodcaptain resume --role " + c.Role
	var out []profile.PinChange
	if c.Provider != "" && c.Provider != pin.Provider {
		out = append(out, profile.PinChange{Key: key + "provider", To: c.Provider, Reason: reason + " --provider " + c.Provider})
		if c.Model == "" && pin.Model != "" {
			out = append(out, profile.PinChange{Key: key + "model", To: "",
				Reason: reason + " --provider " + c.Provider + ": " + pin.Model + " was pinned for " + pin.Provider + ", so " + c.Provider + " runs its default model"})
		}
	}
	if c.Model != "" && c.Model != pin.Model {
		out = append(out, profile.PinChange{Key: key + "model", To: c.Model, Reason: reason + " --model " + c.Model})
	}
	return out, nil
}

// stepRoleChange is the pin change that runs the incomplete step of the run
// in dir, whose state is state, as role (J5.3); nil when it runs as role
// already. It refuses a step that is not an agent step, and a role whose
// permission class, read-only or edit, is not the step's.
func stepRoleChange(dir string, state *model.RunState, role string) (*profile.PinChange, error) {
	pos, err := runner.IncompleteStep(filepath.Join(dir, StateFile), state)
	if err != nil {
		return nil, fmt.Errorf("%w: --role %s: %w", ErrInvalidChange, role, err)
	}
	if pos.Completed {
		return nil, fmt.Errorf("%w: --role %s: the run has completed %s, and a resume runs the step after it; resume the run, or name a read-only node with --from",
			ErrInvalidChange, role, pos.Path)
	}
	if pos.Step.StepType() != "agent" {
		return nil, fmt.Errorf("%w: --role %s: the incomplete step %s is not an agent step; name --provider or --model to change the role's pin",
			ErrInvalidChange, role, pos.Path)
	}
	readOnly, class := pos.Step.ReadOnly != nil, selection.EditRoles
	if readOnly {
		class = selection.ReadOnlyRoles
	}
	if !slices.Contains(class, role) {
		return nil, fmt.Errorf("%w: --role %s: the incomplete step %s runs as a role of class %s (%s)",
			ErrInvalidChange, role, pos.Path, map[bool]string{true: "read-only", false: "edit"}[readOnly], strings.Join(class, ", "))
	}
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return nil, err
	}
	// A retry of a resume that recorded the role and then failed finds it
	// pending, and records nothing again.
	current := pos.Role
	if path, pending := pendingStepRole(pins, state); path == pos.Path {
		current = pending
	}
	if current == role {
		return nil, nil
	}
	return &profile.PinChange{Key: profile.StepRoleKey(pos.Path), From: current, To: role,
		Reason: "prodcaptain resume --role " + role + ": " + pos.Path + " runs as " + role}, nil
}

// stepAccountChange is the pin change that runs the incomplete agent step of
// the run in dir, of project, whose state is state, on account c.Account of
// its provider (J5.3, ADR-008): the provider of the role it runs as, the one
// c.Role names when given alone. It is nil when the provider is on that
// account already. It refuses a step that is not an agent step, a change of
// provider or model in the same resume, an account the run may not use, and
// an API-billed one the profile doesn't allow.
func stepAccountChange(dir, project string, state *model.RunState, c Changes) (*profile.PinChange, error) {
	flag := "--account " + strconv.Itoa(c.Account)
	if c.Provider != "" || c.Model != "" {
		return nil, fmt.Errorf("%w: %s names an account of the incomplete step's provider: change --provider or --model in a resume of its own", ErrInvalidChange, flag)
	}
	pos, err := runner.IncompleteStep(filepath.Join(dir, StateFile), state)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidChange, flag, err)
	}
	if pos.Completed {
		return nil, fmt.Errorf("%w: %s: the run has completed %s, and a resume runs the step after it; resume the run, or name a read-only node with --from",
			ErrInvalidChange, flag, pos.Path)
	}
	if pos.Step.StepType() != "agent" {
		return nil, fmt.Errorf("%w: %s: the incomplete step %s is not an agent step", ErrInvalidChange, flag, pos.Path)
	}
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return nil, err
	}
	role := pos.Role
	if path, pending := pendingStepRole(pins, state); path == pos.Path {
		role = pending
	}
	if c.Role != "" {
		role = c.Role
	}
	provider := pos.Step.CLI
	if role != "" {
		pin, err := selection.Role(pins, role)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidChange, flag, err)
		}
		provider = pin.Provider
	}
	if provider == "" {
		return nil, fmt.Errorf("%w: %s: the provider of the incomplete step %s is not known", ErrInvalidChange, flag, pos.Path)
	}
	effective := pins.Effective()
	i := slices.IndexFunc(effective.AccountOrder(provider), func(a profile.AccountPin) bool { return a.N == c.Account })
	if i < 0 {
		return nil, fmt.Errorf("%w: %s: %s runs on %s, and the run may use no %s account %d: its pins name the accounts %s",
			ErrInvalidChange, flag, pos.Path, provider, provider, c.Account, profile.AccountNumbers(effective.AccountOrder(provider)))
	}
	if effective.AccountOrder(provider)[i].Billing == accounts.BillingAPI {
		allowed, err := allowsAPIBilling(dir, project)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, fmt.Errorf("%w: %s: %s account %d bills the API, and the project's profile does not set billing.allow_api_billing", ErrInvalidChange, flag, provider, c.Account)
		}
	}
	if effective.Account(provider).N == c.Account {
		return nil, nil
	}
	return &profile.PinChange{Key: profile.AccountKey(provider), To: strconv.Itoa(c.Account),
		Reason: fmt.Sprintf("prodcaptain resume %s: %s runs on %s account %d, in a new session", flag, pos.Path, provider, c.Account)}, nil
}

// pendingStepRole is the last step role `resume --role` recorded in pins
// after the changes a driver of the run in state has applied, and the path of
// its step; both "" when there is none.
func pendingStepRole(pins profile.Pins, state *model.RunState) (path, role string) {
	return pins.PendingStepRole(state.PinChangesApplied)
}

// Rerun starts a new run of the run in dir's workflow, with its parameters,
// project, worktree and target branch, from the content and pins in spec. Once it has checked
// what the new run starts from and run its prerequisites, it ends the process
// groups the old run still records, and creates no run when one can't be
// ended: it would share the worktree with the new run's steps. A stopped or
// failed run is abandoned first (J5.5): it is closed for good and its worktree
// claim is released, so the new run can take it; an abandoned run's claim is
// released again, should its abandon have left it. The new run names the old
// one as its parent. The built-in steps find what the old run left in git and
// on GitHub, and reuse it. Once the new run exists, the Info returned is the
// new run's, even when its launch fails; before, it is empty.
func Rerun(dir string, spec Spec, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return Info{}, err
	}
	if err := allow(info, ActionRerun); err != nil {
		return Info{}, err
	}
	spec.Workflow, spec.Params, spec.Project, spec.Worktree, spec.Parent = info.Workflow, info.Params, info.Project, info.Worktree, info.ID
	// A run of a milestone's issue still delivers to its release-candidate
	// branch, never to the base branch (J3b.9).
	if spec.Target, err = ReadTarget(dir); err != nil {
		return Info{}, err
	}
	file, warnings, err := spec.start()
	if err != nil {
		return Info{}, err
	}
	switch info.Status {
	case Stopped, Failed, Abandoned:
		// Abandon ends the groups a stopped or failed run still records.
		if info.Status == Abandoned {
			if err := endRecordedGroups(dir); err != nil {
				return Info{}, err
			}
		}
		if _, err := Abandon(dir); err != nil {
			return Info{}, err
		}
	default:
		if err := endRecordedGroups(dir); err != nil {
			return Info{}, err
		}
	}
	newDir, run, err := create(spec, file, warnings)
	if err != nil {
		return Info{Run: run, Dir: newDir}, err
	}
	launched, err := Launch(newDir, o)
	if launched.ID == "" {
		launched.Run, launched.Dir = run, newDir
	}
	return launched, err
}

// endRecordedGroups ends the process groups the run in dir still records,
// under its lock, while its status still allows a rerun.
func endRecordedGroups(dir string) error {
	groups, err := recordedGroups(dir)
	if err != nil || len(groups) == 0 {
		return err
	}
	return settle(dir, ActionRerun, func(*model.Lifecycle) {})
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

// Idle reads the status of the run in dir while it holds the run's lock, as
// Status gives it when no driver runs the run, and then calls do with it
// before it lets the lock go, so no driver starts the run meanwhile: a
// milestone run cleans up after its child this way (#82). A run a driver
// holds is Running, and do isn't called.
func Idle(dir string, do func(Info) error) (Info, error) {
	active, err := runlock.Acquire(dir)
	if err != nil {
		return Info{}, fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		info, err := Status(dir)
		info.Status = Running // its driver held the lock a moment ago
		return info, err
	}
	defer runlock.Delete(dir)
	run, err := ReadRun(dir)
	if err != nil {
		return Info{}, err
	}
	s, err := readSnapshot(dir)
	if err != nil {
		return Info{}, err
	}
	info := describe(run, dir, s)
	return info, do(info)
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
	// And what it left running in the project's VM (runtime.json): a
	// cleanup that fails records nothing, so a retry stops it.
	if err := lima.Cleanup(context.Background(), dir, io.Discard); err != nil {
		return err
	}
	// And the test devices it booted (devices.json).
	if err := devices.Cleanup(context.Background(), dir, io.Discard); err != nil {
		return err
	}
	return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		change(l)
		l.Groups, l.Driver, l.Ending = nil, nil, nil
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
