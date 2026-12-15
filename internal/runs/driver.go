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

// Drive executes the run in dir until it completes, fails, parks or ctx is
// canceled, which stops it. It is the driver, `prodcaptain internal drive`: the
// engine takes the run lock, and every write to the run is made under it.
// A run that has not started runs from its snapshot's workflow; one that has
// resumes from its state, which re-runs its incomplete step.
func Drive(ctx context.Context, dir string, out io.Writer) error {
	run, err := ReadRun(dir)
	if err != nil {
		return err
	}
	state, err := readState(dir)
	if err != nil {
		return err
	}
	closed, err := runlock.IsClosed(dir)
	if err != nil {
		return err
	}
	if closed || state.Status == model.StatusAbandoned {
		return fmt.Errorf("%w: %s", ErrClosed, run.ID)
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
	}

	var h *runner.RunHandle
	if state.WorkflowFile == "" {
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

// refuse records why the driver could not start the run, when no other
// process holds it: a run another driver holds is left to that one.
func refuse(dir string, cause error) error {
	if errors.Is(cause, runner.ErrAlreadyCompleted) {
		return settle(dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted })
	}
	if errors.Is(cause, runner.ErrRunClosed) {
		return cause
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

// Launch starts the driver of the run in dir and returns the run's status: once
// the driver holds the run, or, with Wait or Foreground, once the run has
// parked or ended.
func Launch(dir string, o LaunchOptions) (Info, error) {
	if o.Foreground {
		return driveInline(dir, o.Out)
	}
	cmd, err := Start(dir)
	if err != nil {
		return Info{}, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	if o.Wait {
		<-exited
		return Status(dir)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		select {
		case <-exited:
			return Status(dir)
		default:
		}
		if info, err := Status(dir); err != nil || (info.Status == Running && info.driver != nil && info.driver.PID == cmd.Process.Pid) {
			return info, err
		}
	}
	return Status(dir)
}

// Start starts the run's driver, `prodcaptain internal drive <dir>`, detached
// (ADR-002): in its own session, so closing the terminal or VS Code that
// started it doesn't end it, with stdin /dev/null and its output appended to
// driver.log.
func Start(dir string) (*exec.Cmd, error) {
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
