package runs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"prodcaptain/internal/engine/config"
	engine "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
)

// ErrClosed refuses to drive or resume an abandoned run.
var ErrClosed = errors.New("the run was abandoned")

// errChanged refuses a driver whose run another process changed between the
// driver's first look and the run lock: what that process recorded stands.
var errChanged = errors.New("the run changed while its driver started; nothing was run")

// Drive executes the run in dir until it completes, fails, parks or ctx is
// canceled, which stops it. It is the driver, `prodcaptain internal drive`: the
// engine takes the run lock, and every write to the run is made under it.
// A run that has not started runs from its snapshot's workflow; one that has
// resumes from its state, which re-runs its incomplete step in a new agent
// session. Whether the run is closed, completed, or started is checked again
// under the lock, before anything runs.
func Drive(ctx context.Context, dir string, out io.Writer) error {
	return driveRun(ctx, dir, out, nil)
}

// driveRun is Drive. beforeLock, when set, is called once the driver has
// chosen to start or resume the run, before it takes the run lock.
func driveRun(ctx context.Context, dir string, out io.Writer, beforeLock func()) error {
	run, err := ReadRun(dir)
	if err != nil {
		return err
	}
	state, err := readState(dir)
	if err != nil {
		return err
	}
	fresh := state.WorkflowFile == ""
	drivable := func() error { return checkDrivable(dir, run.ID, fresh) }
	if err := drivable(); err != nil {
		return refuse(dir, err)
	}
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return err
	}
	store, err := config.FromPins(pins.Effective().Roles)
	if err != nil {
		return err
	}
	opts := &runner.Options{
		SessionDir: dir, WorkingDir: run.Worktree, ProjectRoot: run.Worktree,
		Context: ctx, ProfileStore: store, GlobExpander: glob{}, Log: logger{out},
		ProcessRunner: &ProcessRunner{Context: ctx, Stdout: out, Stderr: out, Groups: func(g model.ProcessGroup, running bool) {
			if err := recordGroup(dir, g, running); err != nil {
				fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
			}
		}},
		PostFinalizationHook: func(s runner.PostFinalizationSummary) error { return finish(dir, s) },
		CheckLocked:          drivable,
		NewSessionOnResume:   true, // J5.3
	}
	if beforeLock != nil {
		beforeLock()
	}

	var h *runner.RunHandle
	if fresh {
		file := filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(run.WorkflowFile))
		var workflow model.Workflow
		if workflow, err = loader.LoadWorkflow(file, loader.Options{}); err == nil {
			opts.WorkflowFile = file
			h, err = runner.PrepareRun(&workflow, maps.Clone(run.Params), opts)
		}
	} else {
		h, err = runner.PrepareResume(filepath.Join(dir, StateFile), opts)
	}
	if err != nil {
		return refuse(dir, err)
	}
	// The engine holds the run lock now.
	self := identity(os.Getpid())
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Status, l.StatusReason, l.Park, l.Driver = model.StatusRunning, "", nil, &self
	}); err != nil {
		fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
	}
	result := runner.ExecuteFromHandle(h, opts)
	fmt.Fprintf(out, "prodcaptain: run %s ended: %s\n", run.ID, result)
	return nil
}

// finish records how the run ended. The engine calls it while it still holds
// the run lock.
func finish(dir string, s runner.PostFinalizationSummary) error {
	return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Driver, l.Park, l.StatusReason = nil, s.Park, ""
		switch {
		case s.Park != nil:
			l.Status = model.StatusParked
		case s.Result == runner.ResultSuccess:
			l.Status = model.StatusCompleted
		case s.Result == runner.ResultFailed:
			l.Status = model.StatusFailed
		default:
			l.Status, l.StatusReason = model.StatusStopped, "the run was stopped"
		}
	})
}

// checkDrivable refuses to drive a run that is closed or completed, or that
// was started, or not, unlike the driver found it (fresh).
func checkDrivable(dir, id string, fresh bool) error {
	s, err := readSnapshot(dir)
	if err != nil {
		return err
	}
	switch l := s.state.Lifecycle; {
	case s.closed || l.Status == model.StatusAbandoned:
		return fmt.Errorf("%w: %s", ErrClosed, id)
	case s.state.Completed || l.Status == model.StatusCompleted:
		return fmt.Errorf("%w: %s", runner.ErrAlreadyCompleted, id)
	case fresh != (s.state.WorkflowFile == ""):
		return fmt.Errorf("%w: %s", errChanged, id)
	}
	return nil
}

// refuse records why the driver could not start the run, when no other
// process holds it: a run another driver holds is left to that one, and so is
// a run another process closed or changed meanwhile.
func refuse(dir string, cause error) error {
	if errors.Is(cause, runner.ErrAlreadyCompleted) {
		return settle(dir, "", func(l *model.Lifecycle) { l.Status = model.StatusCompleted })
	}
	for _, kept := range []error{ErrClosed, runner.ErrRunClosed, errChanged, runner.ErrResumeStateChanged} {
		if errors.Is(cause, kept) {
			return cause
		}
	}
	active, err := runlock.Acquire(dir)
	if err != nil || active > 0 {
		return cause
	}
	defer runlock.Delete(dir)
	return errors.Join(cause, stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Status, l.StatusReason, l.Driver = model.StatusFailed, "the driver could not start the run: "+cause.Error(), nil
	}))
}

// recordGroup adds a step's process group to the run's state while it runs,
// and removes it once it has ended.
func recordGroup(dir string, g model.ProcessGroup, running bool) error {
	return stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Groups = slices.DeleteFunc(l.Groups, func(x model.ProcessGroup) bool { return x.PGID == g.PGID })
		if running {
			l.Groups = append(l.Groups, g)
		}
	})
}

// identity is the PID and start time of a process.
func identity(pid int) model.ProcessIdentity {
	started, _ := interactive.ReadProcessIdentity(pid)
	return model.ProcessIdentity{PID: pid, StartTime: started}
}

// LaunchOptions say how a command starts a run's driver.
type LaunchOptions struct {
	// Wait blocks until the run parks or ends.
	Wait bool
	// Foreground runs the driver inline, for debugging, with its output to
	// Out as well as to driver.log.
	Foreground bool
	Out        io.Writer
}

// launchWait is how long Launch waits for a detached driver to take the run.
const launchWait = 10 * time.Second

// Launch starts the driver of the run in dir and returns the run's status: once
// the driver holds the run, or, with Wait or Foreground, once the run has
// parked or ended. A driver that fails, ends without recording how the run
// ended, or doesn't take the run in time, is an error that points to its log.
func Launch(dir string, o LaunchOptions) (Info, error) {
	if o.Foreground {
		return driveInline(dir, o.Out)
	}
	cmd, err := Start(dir)
	if err != nil {
		return Info{}, err
	}
	log := filepath.Join(dir, DriverLog)
	var waitErr error
	exited := make(chan struct{})
	go func() { waitErr = cmd.Wait(); close(exited) }()
	ended := func() (Info, error) {
		info, err := Status(dir)
		switch {
		case waitErr != nil:
			return info, fmt.Errorf("the run's driver failed (%v); its output is in %s", waitErr, log)
		case err == nil && info.Status == Interrupted:
			return info, fmt.Errorf("the run's driver ended without recording how the run ended; its output is in %s", log)
		}
		return info, err
	}
	if o.Wait {
		<-exited
		return ended()
	}
	for deadline := time.Now().Add(launchWait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		select {
		case <-exited:
			return ended()
		default:
		}
		if info, err := Status(dir); err != nil || (info.Status == Running && info.driver != nil && info.driver.PID == cmd.Process.Pid) {
			return info, err
		}
	}
	info, err := Status(dir)
	if err == nil {
		err = fmt.Errorf("the run's driver (PID %d) has not taken the run after %s; its output is in %s", cmd.Process.Pid, launchWait, log)
	}
	return info, err
}

// Start starts the run's driver, `prodcaptain internal drive <dir>`, detached
// (ADR-002): in its own session, so closing the terminal or VS Code that
// started it doesn't end it, with stdin /dev/null and its output appended to
// driver.log. The driver runs in the run folder, so it gets the folder's
// absolute path.
func Start(dir string) (*exec.Cmd, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, DriverLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- the run's log
	if err != nil {
		return nil, err
	}
	defer func() { _ = log.Close() }()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer func() { _ = null.Close() }()
	cmd := exec.Command(self, "internal", "drive", dir) // #nosec G204 -- this binary, with the run's folder
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the run's driver: %w", err)
	}
	return cmd, nil
}

// driveInline is the driver run by the command itself (--foreground). A
// shutdown signal stops the run as it stops a detached driver.
func driveInline(dir string, out io.Writer) (Info, error) {
	log, err := os.OpenFile(filepath.Join(dir, DriverLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- the run's log
	if err != nil {
		return Info{}, err
	}
	defer func() { _ = log.Close() }()
	if out == nil {
		out = io.Discard
	}
	ctx, stop := engine.ShutdownSignalContext()
	defer stop()
	if err := Drive(ctx, dir, io.MultiWriter(out, log)); err != nil {
		return Info{}, err
	}
	return Status(dir)
}

// glob expands a for-each loop's pattern.
type glob struct{}

func (glob) Expand(pattern string) ([]string, error) { return filepath.Glob(pattern) }

// logger writes the engine's messages to the driver's output.
type logger struct{ out io.Writer }

func (l logger) Println(args ...any)               { fmt.Fprintln(l.out, args...) }
func (l logger) Printf(format string, args ...any) { fmt.Fprintf(l.out, format, args...) }
func (l logger) Errorf(format string, args ...any) { fmt.Fprintf(l.out, format, args...) }
