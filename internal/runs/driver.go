package runs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/devices"
	"prodcaptain/internal/engine/config"
	engine "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/loader"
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

// allowsAPIBilling is the billing.allow_api_billing of the profile of the run
// in dir, <home>/runs/<project>/<id>. A project with no profile does not
// allow API billing.
func allowsAPIBilling(dir, project string) (bool, error) {
	home := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	p, err := profile.Load(home, project)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return selection.AllowsAPIBilling(p)
}

// agentTimeout is the timeouts.agent_s of the profile of the run in dir, as
// it is now, so a resume takes a limit raised since. It is 0, the default,
// when the profile doesn't set it or the project has none.
func agentTimeout(dir, project string) (time.Duration, error) {
	p, err := profile.Load(filepath.Dir(filepath.Dir(filepath.Dir(dir))), project)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return p.AgentTimeout()
}

// ErrClosed refuses to drive or resume an abandoned run.
var ErrClosed = errors.New("the run was abandoned")

// errChanged refuses a driver whose run another process changed after the
// command that launched the driver read it: what that process recorded stands.
var errChanged = errors.New("the run changed while its driver started; nothing was run")

// Drive executes the run in dir until it completes, fails, parks or ctx is
// canceled, which stops it. It is the driver, `prodcaptain internal drive`: the
// engine takes the run lock, and every write to the run is made under it.
// seen is the stamp of the state the command that launched the driver saw.
// A run that has not started runs from its snapshot's workflow; one that has
// resumes from its state, which re-runs its incomplete step in a new agent
// session. Under the lock, before anything runs, the driver checks again that
// the run is not closed or completed, not at a terminal park, and still has
// the state seen; and it ends the process groups an earlier driver left.
func Drive(ctx context.Context, dir, seen string, out io.Writer) error {
	return driveRun(ctx, dir, seen, out, nil)
}

// DriveHere drives the run in dir in this process, as its driver, until it
// completes, fails, parks or ctx is canceled, which stops it, and returns its
// status then. It is how a milestone run drives each child run (J3b): a new
// run starts, and one that may resume (interrupted, stopped, failed or
// parked) resumes, as resume would, re-running its incomplete step. A run
// that may not, such as one at an interactive step, or one another driver
// holds, is refused, and nothing runs. The driver's output is appended to the
// run's driver.log.
func DriveHere(ctx context.Context, dir string) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	info, seen, err := prepareResume(info, Changes{}, "")
	if err != nil {
		return info, err
	}
	log, err := os.OpenFile(filepath.Join(dir, DriverLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- the run's log
	if err != nil {
		return info, err
	}
	defer func() { _ = log.Close() }()
	if err := Drive(ctx, dir, seen, log); err != nil {
		return info, err
	}
	return Status(dir)
}

// driveRun is Drive. beforeLock, when set, is called once the driver has
// chosen to start or resume the run, before it takes the run lock.
func driveRun(ctx context.Context, dir, seen string, out io.Writer, beforeLock func()) error {
	for {
		if _, err := execute(ctx, dir, seen, out, beforeLock, nil); err != nil {
			return err
		}
		beforeLock = nil
		next, ok := sendBack(ctx, dir, out)
		if !ok {
			return nil
		}
		seen = next
	}
}

// sendBack sends an invalid handoff the run in dir is now blocked at back to
// the agent step that wrote it, when that handoff has not gone back yet: the
// first invalid handoff of an agent step is the agent's to fix, and only a
// second one waits for a person (#175). ok is whether the driver goes on,
// from the state with the stamp next. A send-back that can't be made leaves
// the run blocked as it is, with the reason in the driver's log.
func sendBack(ctx context.Context, dir string, out io.Writer) (next string, ok bool) {
	if ctx.Err() != nil {
		return "", false
	}
	info, err := Status(dir)
	if err != nil {
		fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
		return "", false
	}
	r, pending := handoff.Pending(info.Park)
	if !pending || r.Sent > 0 || info.Status != string(model.ParkBlocked) {
		return "", false
	}
	fmt.Fprintf(out, "prodcaptain: the handoff of step %s is invalid; sending it back to its agent once\n", r.Agent)
	_, next, err = prepareResume(info, Changes{FixHandoff: true}, "")
	if err != nil {
		fmt.Fprintf(out, "prodcaptain: the handoff could not go back to its agent: %v\n", err)
		return "", false
	}
	return next, true
}

// attachment is what makes an execution an attach (ADR-009): it runs only
// the interactive step the run is parked at, in this process's terminal, and
// stops after it (E3).
type attachment struct {
	// park is the terminal park the run waits at: its step is the path of
	// step IDs of the interactive step.
	park model.Park
}

// execute runs the run in dir, as its detached driver when at is nil, which
// parks the run at any interactive step, or as an attach, which runs the one
// interactive step at.step and stops after it. seen is the stamp of the state
// the launching command saw. It returns how the run ended, as the engine
// summarized it.
func execute(ctx context.Context, dir, seen string, out io.Writer, beforeLock func(), at *attachment) (runner.PostFinalizationSummary, error) {
	var summary runner.PostFinalizationSummary
	run, err := ReadRun(dir)
	if err != nil {
		return summary, err
	}
	state, err := readState(dir)
	if err != nil {
		return summary, err
	}
	check := func() error { return checkDrivable(run, dir, seen) }
	if at != nil {
		check = func() error { return checkAttachable(run, dir, seen, at.park.Step) }
	}
	if err := check(); err != nil {
		return summary, refuse(run, dir, seen, err, at)
	}
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return summary, err
	}
	store, err := config.FromPins(pins.Effective().Roles)
	if err != nil {
		return summary, err
	}
	// Every agent launch, and its billing check, runs the CLI the run started
	// with (ADR-015).
	store.Executables = pins.Executables()
	allowAPIBilling, err := allowsAPIBilling(dir, run.Project)
	if err != nil {
		return summary, err
	}
	agentLimit, err := agentTimeout(dir, run.Project)
	if err != nil {
		return summary, err
	}
	home := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	checkLaunch := selection.Launch(allowAPIBilling, baseEnvironment, selection.RunStatusWith(store.Executables), runAccount(home, dir, allowAPIBilling))
	// The role resume --role recorded for a step (J5.3): it stays pending
	// until the step's agent has started as it.
	rolePath, stepRole := pendingStepRole(pins, &state)
	var finishErr error
	opts := &runner.Options{
		SessionDir: dir, WorkingDir: run.Worktree, ProjectRoot: run.Worktree,
		Context: ctx, ProfileStore: store, GlobExpander: glob{dir: run.Worktree}, Log: logger{out},
		// Edit roles run with AR's edit arguments, and every agent launch is
		// checked for billing, with its environment cleaned (P6, P9). It
		// starts with no handoff, so a session that writes none is not taken
		// for the one before it.
		AutonomousPermissionMode: selection.EditPermissionMode,
		// A read-only role may read neither a credential nor a sign-in
		// folder. Without them, a read-only step fails closed.
		ReadOnlyDeny: readOnlyDeny(dir),
		// A read-only run takes no claim, so an edit run may change the
		// worktree beside it; that change is not the read-only step's.
		ClaimedByOther: func() string { return claimedByOther(run.Worktree, run.ID) },
		// The driver never has a terminal: an interactive step parks the run,
		// and an attach runs it (ADR-009), or it runs headless and asks in
		// the box, when the run asks there (ADR-019).
		ParkInteractive: at == nil,
		AskInBox:        at == nil && Asking(dir) == InBox,
		AgentLaunch: func(ctx context.Context, cli string) (model.AgentLaunch, error) {
			launch, err := checkLaunch(ctx, cli)
			if err != nil {
				return model.AgentLaunch{}, err
			}
			// A turn that goes on with a step in the box keeps the handoff
			// the step's earlier turns wrote (ADR-019).
			if model.GoesOn(ctx) {
				return launch, nil
			}
			return launch, handoff.Discard(run.Worktree, run.ID)
		},
		ProcessRunner: &ProcessRunner{Context: ctx, AgentTimeout: agentLimit, Stdout: out, Stderr: out, Groups: func(g model.ProcessGroup, running bool) error {
			err := errors.Join(recordGroup(dir, g, running),
				trackInClaim(run, claim.Process{PID: g.PID, StartTime: g.StartTime}, running))
			if err != nil {
				fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
			}
			return err
		}},
		PostFinalizationHook: func(s runner.PostFinalizationSummary) error {
			summary = s
			if at != nil {
				finishErr = finishAttach(dir, run.ID, at.park, s)
			} else {
				finishErr = finish(dir, run.ID, s)
			}
			return finishErr
		},
		// The driver lets the run's lock go only once it has ended what the
		// run started (below).
		KeepLock: true,
		CheckLocked: func() error {
			if err := check(); err != nil {
				return err
			}
			// A resume that recorded a pin change and failed before writing
			// independence.json again left it stale: it is written again from
			// the agents that ran and the pins before any step reads it. The run
			// still has the state seen, so the pins are the ones read above.
			if _, err := os.Stat(filepath.Join(dir, selection.IndependenceFile)); err == nil {
				if _, err := selection.WriteIndependence(dir, pins); err != nil {
					return err
				}
			}
			return endOrphans(dir)
		},
		NewSessionOnResume: true, // J5.3
		ProviderChanged:    providerChanged(pins),
		ResumeRole:         stepRole,
		ResumeRolePath:     rolePath,
		AgentStarted: func(path string, started model.AgentRun) {
			if err := stepStarted(dir, pins, path, started, rolePath, stepRole); err != nil {
				fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
			}
		},
	}
	if at != nil {
		opts.Until = at.park.Step
	}
	// The run's check service, served once the engine holds the run lock: an
	// edit step with the check tool gets its access before its agent starts
	// (ADR-024).
	var service CheckService
	opts.CheckService = func(ctx context.Context, path, cli string) (model.CheckAccess, error) {
		if service == nil {
			return model.CheckAccess{}, nil
		}
		return service.Access(ctx, path, cli)
	}
	if beforeLock != nil {
		beforeLock()
	}

	var h *runner.RunHandle
	if state.WorkflowFile == "" { // the run has not started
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
		return summary, refuse(run, dir, seen, err, at)
	}
	// The engine holds the run lock now, and the groups an earlier driver
	// left have ended. The driver holds it until it has ended the check
	// service and stopped what the run started in the project's VM and on
	// its test devices, after the run's end is recorded: whoever takes the
	// lock then, such as a milestone run cleaning up after its child
	// (runs.Idle, #82), finds no driver still using them.
	defer func() {
		// It has: the run no longer records it as ending (finish).
		if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Ending = nil }); err != nil {
			fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
		}
		runlock.Delete(dir)
	}()
	self := identity(os.Getpid())
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Status, l.StatusReason, l.Park, l.Driver, l.Ending, l.Groups = model.StatusRunning, "", nil, &self, nil, nil
	}); err != nil {
		fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
	}
	// A claim the run holds already records this driver too, as its run
	// folder may be lost while it runs (J5.5).
	driver := claim.Process{PID: self.PID, StartTime: self.StartTime}
	if err := trackInClaim(run, driver, true); err != nil {
		fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
	}
	defer func() {
		if err := trackInClaim(run, driver, false); err != nil {
			fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
		}
	}()
	// Whenever the driver exits, whether the run completed, failed, parked
	// or was stopped, it stops what the run started in the project's VM
	// (runtime.json), once the check service below has ended what it runs.
	defer func() {
		if err := lima.Cleanup(context.Background(), dir, out); err != nil {
			fmt.Fprintf(out, "prodcaptain: warning: %v; run prodcaptain stop %s to stop it\n", err, run.ID)
		}
		// And the test devices it booted (devices.json, ADR-025).
		if err := devices.Cleanup(context.Background(), dir, out); err != nil {
			fmt.Fprintf(out, "prodcaptain: warning: %v; run prodcaptain stop %s to stop it\n", err, run.ID)
		}
	}()
	if newCheckService != nil {
		svc, err := newCheckService(dir, run.Worktree, out, func(cli string) string {
			path, _ := store.Executable(cli)
			return path
		})
		if err != nil {
			fmt.Fprintf(out, "prodcaptain: warning: the run's check service could not start, so its agents run no checks: %v\n", err)
		} else {
			service = svc
			defer func() {
				if err := svc.Close(); err != nil {
					fmt.Fprintf(out, "prodcaptain: warning: %v\n", err)
				}
			}()
		}
	}
	result := runner.ExecuteFromHandle(h, opts)
	fmt.Fprintf(out, "prodcaptain: run %s ended: %s\n", run.ID, result)
	if finishErr != nil {
		return summary, fmt.Errorf("the run ended (%s), but its end was not fully recorded; run prodcaptain stop %s to finish recording it: %w", result, run.ID, finishErr)
	}
	return summary, nil
}

// runAccount is the account each agent of the run in dir, in ProdCaptain's
// folder home, launches on (ADR-008): the one the run's pins give its
// provider now, read at each launch, so a switch or resume --account holds
// from the next launch on. Account 1 adds no variable; accounts 2 and 3 set
// the provider's sign-in folder variable to their folder. An API-billed
// account is refused unless the profile allows API billing. Its quota switch
// moves the run to the provider's next account (accounts.SwitchAccount).
func runAccount(home, dir string, allowAPIBilling bool) selection.Account {
	return func(_ context.Context, cli string) (model.AgentLaunch, error) {
		pins, err := profile.ReadPins(dir)
		if err != nil {
			return model.AgentLaunch{}, err
		}
		pin := pins.Account(cli)
		if pin.Billing == accounts.BillingAPI && !allowAPIBilling {
			return model.AgentLaunch{}, fmt.Errorf("%s account %d bills the API, and the project's profile does not set billing.allow_api_billing: run prodcaptain resume with --account naming a subscription account, or allow API billing", cli, pin.N)
		}
		acct := accounts.Account{Provider: cli, N: pin.N, Billing: pin.Billing}
		if pin.N > 1 {
			acct.Dir = accounts.Folder(home, cli, pin.N)
		}
		launch := model.AgentLaunch{Env: acct.Env(), Account: pin.N}
		launch.Switch = func(_ context.Context, q model.Quota) (model.AccountSwitch, error) {
			limit := accounts.Limit{Structured: q.Structured, Evidence: q.Evidence}
			if q.ResetsAt > 0 {
				limit.ResetsAt = time.Unix(q.ResetsAt, 0)
			}
			sw, err := accounts.SwitchAccount(home, os.Getenv, dir, cli, pin.N, limit, allowAPIBilling, time.Now())
			out := model.AccountSwitch{From: sw.From, To: sw.To, Reason: sw.Reason}
			if !sw.ResetsAt.IsZero() {
				out.ResetsAt = sw.ResetsAt.Unix()
			}
			return out, err
		}
		return launch, nil
	}
}

// stepStarted records that the agent of the step at path started as run: the
// role resume --role recorded for rolePath is applied once its step starts as
// it (J5.3). When a step now runs as another role, or on another provider or
// model, than last time, independence.json, if the run has one, is written
// again, so it names the models that produced the review and the challenge
// (J3.8).
func stepStarted(dir string, pins profile.Pins, path string, run model.AgentRun, rolePath, stepRole string) error {
	changed := false
	err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		if path == rolePath && run.Role == stepRole {
			l.PinChangesApplied = len(pins.Changes)
		}
		if l.AgentRuns == nil {
			l.AgentRuns = map[string]model.AgentRun{}
		}
		changed = l.AgentRuns[path] != run
		l.AgentRuns[path] = run
	})
	if err != nil || !changed {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, selection.IndependenceFile)); err != nil {
		return nil // none written yet: review.select writes it
	}
	_, err = selection.WriteIndependence(dir, pins)
	return err
}

// trackInClaim records p among the processes of the run, or removes it, in
// the claim of its worktree, when the run holds that claim (claim.Track).
func trackInClaim(run Run, p claim.Process, running bool) error {
	gitDir, err := claim.GitDir(run.Worktree)
	if errors.Is(err, claim.ErrNoCheckout) {
		return nil // no checkout: no claim to record it in
	}
	if err != nil {
		return err
	}
	return claim.Track(gitDir, run.ID, p, running)
}

// providerChanged names the roles whose provider the pins' changes moved.
func providerChanged(p profile.Pins) map[string]bool {
	out := map[string]bool{}
	for _, c := range p.Changes {
		if role, ok := strings.CutPrefix(c.Key, "roles."); ok {
			if role, ok = strings.CutSuffix(role, ".provider"); ok && c.From != c.To {
				out[role] = true
			}
		}
	}
	return out
}

// writeClosedMarker closes a run whose lock the caller holds. It is a variable
// so a test can make it fail.
var writeClosedMarker = runlock.WriteClosedMarker

// finish records how the run ended, and closes a completed run with the
// closed marker. A run that failed on its account's usage limit is parked as
// quota (quotaPark). The engine calls it while it still holds the run lock,
// which the driver keeps until it has stopped what the run started: the run
// records the driver as ending meanwhile, so Stop waits for it.
func finish(dir, runID string, s runner.PostFinalizationSummary) error {
	park := s.Park
	if park == nil && s.Failure.Kind == model.FailureQuota {
		// The engine wrote the run's position before this hook, so the
		// park names the step resume continues from.
		state, err := readState(dir)
		if err != nil {
			return err
		}
		park = quotaPark(&s, runID, currentStep(&state))
	}
	err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Ending, l.Driver, l.Park, l.StatusReason = l.Driver, nil, park, ""
		switch {
		case park != nil:
			l.Status = model.StatusParked
		case s.Result == runner.ResultSuccess:
			l.Status = model.StatusCompleted
		case s.Result == runner.ResultFailed:
			l.Status = model.StatusFailed
		default:
			l.Status, l.StatusReason = model.StatusStopped, "the run was stopped"
		}
	})
	if err == nil && s.Park == nil && s.Result == runner.ResultSuccess {
		err = writeClosedMarker(dir)
	}
	return err
}

// checkDrivable refuses to drive a run that is completed or closed, that is
// at a terminal park, or whose state was written since the launching command
// saw it. The status alone doesn't say so: a run resumed and stopped again
// meanwhile has the same one.
func checkDrivable(run Run, dir, seen string) error {
	s, err := readSnapshot(dir)
	if err != nil {
		return err
	}
	switch l := s.state.Lifecycle; {
	case s.state.Completed || l.Status == model.StatusCompleted:
		return fmt.Errorf("%w: %s", runner.ErrAlreadyCompleted, run.ID)
	case s.closed || l.Status == model.StatusAbandoned:
		return fmt.Errorf("%w: %s", ErrClosed, run.ID)
	case l.Park != nil && l.Park.Kind == model.ParkTerminal && Asking(dir) != InBox:
		return fmt.Errorf("%w: %s", ErrAttach, run.ID)
	case s.stamp != seen:
		return fmt.Errorf("%w: %s", errChanged, run.ID)
	}
	if err := checkWithin(run); err != nil {
		return err
	}
	// A resume that stopped half-way may have changed the pins and not yet
	// the state, so the stamp alone does not show it: the next resume or
	// launch finishes it (finishResume) before a driver runs.
	if _, err := os.Stat(filepath.Join(dir, ResumeFile)); err == nil {
		return fmt.Errorf("%w: %s has an unfinished resume; run prodcaptain resume %s to finish it", errChanged, run.ID, run.ID)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ErrNotLent refuses to drive a run that runs within another, as a
// milestone run's child does, once that run no longer lends it the worktree's
// claim: another run could then edit the worktree beside it.
var ErrNotLent = errors.New("the run runs within another run, which no longer lends it the worktree")

// checkWithin refuses a run that runs within another (Run.Within) unless the
// worktree's claim is lent to it (claim.Lend). A run on its own is not
// checked.
func checkWithin(run Run) error {
	if run.Within == "" {
		return nil
	}
	gitDir, err := claim.GitDir(run.Worktree)
	if err != nil {
		return err
	}
	owner, err := claim.Holder(gitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s runs within %s, and no run holds the worktree now; abandon it with `prodcaptain abandon %s`", ErrNotLent, run.ID, run.Within, run.ID)
	}
	if err != nil {
		return err
	}
	if !owner.Works(run.ID) {
		return fmt.Errorf("%w: %s runs within %s, and run %s holds the worktree now; resume %s instead, or abandon %s with `prodcaptain abandon %s`", ErrNotLent, run.ID, run.Within, owner.RunID, run.Within, run.ID, run.ID)
	}
	return nil
}

// errOrphan refuses to drive a run while a process group an earlier driver
// left may still run. Nothing is recorded, so the groups stay recorded and
// the next stop, resume or abandon ends them.
var errOrphan = errors.New("a process group an earlier driver left could not be ended; nothing was run")

// endOrphans ends the process groups the run records, which an earlier
// driver left. The caller holds the run lock, and clears them when it records
// itself as the run's driver: the engine reads the state after this check and
// refuses a resume whose state changed since it was prepared.
func endOrphans(dir string) error {
	s, err := readSnapshot(dir)
	if err != nil {
		return err
	}
	if err := endGroups(s.state.Groups); err != nil {
		return fmt.Errorf("%w: %w", errOrphan, err)
	}
	// What a crashed driver left running in the project's VM, as the run's
	// runtime.json records it, stops first; the run starts it again when a
	// check needs it (J5.3).
	if err := lima.Cleanup(context.Background(), dir, io.Discard); err != nil {
		return fmt.Errorf("%w: %w", errOrphan, err)
	}
	if err := devices.Cleanup(context.Background(), dir, io.Discard); err != nil {
		return fmt.Errorf("%w: %w", errOrphan, err)
	}
	return nil
}

// refuse records why the driver could not start the run, when no other
// process holds it: a run another driver holds is left to that one, and so is
// a run another process closed or changed meanwhile, one at a terminal park,
// and one whose orphaned groups could not be ended. The cause may come from
// before the driver's own check under the lock, so refuse checks there itself
// that the run still has the state seen. An attach, at non-nil, records
// nothing.
func refuse(run Run, dir, seen string, cause error, at *attachment) error {
	if at != nil {
		// An attach that could not start leaves the run as it found it: still
		// parked at its interactive step, or as another process left it.
		return cause
	}
	if errors.Is(cause, runner.ErrAlreadyCompleted) {
		if err := settle(dir, "", func(l *model.Lifecycle) { l.Status = model.StatusCompleted }); err != nil {
			return err
		}
		return runlock.Close(dir)
	}
	for _, kept := range []error{ErrClosed, ErrAttach, errOrphan, ErrNotLent, runner.ErrRunClosed, errChanged, runner.ErrResumeStateChanged} {
		if errors.Is(cause, kept) {
			return cause
		}
	}
	active, err := runlock.Acquire(dir)
	if err != nil || active > 0 {
		return cause
	}
	defer runlock.Delete(dir)
	if err := checkDrivable(run, dir, seen); err != nil {
		return errors.Join(err, cause)
	}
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
	// Asking, when set, records where the run's interactive steps ask from
	// now on: InBox or InTerminal (ADR-019).
	Asking string
}

// launchWait is how long Launch waits for a detached driver to take the run.
const launchWait = 10 * time.Second

// Launch starts the driver of the new run in dir, which Create made, and
// returns the run's status: once the driver holds the run, or, with Wait or
// Foreground, once the run has parked or ended. A driver that fails, ends
// without recording how the run ended, or doesn't take the run in time, is an
// error that points to its log.
func Launch(dir string, o LaunchOptions) (Info, error) {
	info, err := Status(dir)
	if err != nil {
		return Info{}, err
	}
	if info.Status != Interrupted { // as a new run shows until a driver holds it
		return Info{}, fmt.Errorf("%w: %s is %s", errChanged, info.ID, info.Status)
	}
	return launch(dir, info.stamp, o)
}

// launch is Launch for a run whose state the command saw with the stamp seen:
// the driver runs it only while it still has that state.
func launch(dir, seen string, o LaunchOptions) (Info, error) {
	if o.Asking != "" {
		if err := setAsking(dir, o.Asking); err != nil {
			return Info{}, err
		}
	}
	// A resume that failed half-way is finished first (finishResume).
	seen, err := finishPending(dir, seen)
	if err != nil {
		return Info{}, err
	}
	if o.Foreground {
		return driveInline(dir, seen, o.Out)
	}
	cmd, err := Start(dir, seen)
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

// Start starts the run's driver, `prodcaptain internal drive <dir> <seen>`,
// detached (ADR-002): in its own session, so closing the terminal or VS Code
// that started it doesn't end it, with stdin /dev/null and its output appended
// to driver.log. The driver runs in the run folder, so it gets the folder's
// absolute path. seen is the stamp of the state the launching command saw.
func Start(dir, seen string) (*exec.Cmd, error) {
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
	env, err := driverEnviron()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "internal", "drive", dir, seen) // #nosec G204 -- this binary, with the run's folder and state stamp
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the run's driver: %w", err)
	}
	return cmd, nil
}

// driverEnviron is the detached driver's environment: this process's, with
// PRODCAPTAIN_HOME set to the home this process resolves (PRODCAPTAIN_HOME, else
// $HOME/.prodcaptain) made absolute against its working directory, so the
// driver, which runs in the run folder, finds the same home even when either
// variable is relative. With neither variable set there is no home to pass,
// and the driver's preflight refuses to run.
func driverEnviron() ([]string, error) {
	env := os.Environ()
	home := os.Getenv("PRODCAPTAIN_HOME")
	if home == "" {
		h := os.Getenv("HOME")
		if h == "" {
			return env, nil
		}
		home = filepath.Join(h, ".prodcaptain")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	return append(env, "PRODCAPTAIN_HOME="+abs), nil
}

// driveInline is the driver run by the command itself (--foreground). A
// shutdown signal stops the run as it stops a detached driver.
func driveInline(dir, seen string, out io.Writer) (Info, error) {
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
	if err := Drive(ctx, dir, seen, io.MultiWriter(out, log)); err != nil {
		return Info{}, err
	}
	return Status(dir)
}

// glob expands a for-each loop's pattern against the run's worktree, dir,
// wherever the driver runs: a relative pattern matches paths in the worktree,
// which it returns relative to it, as the steps run there. An absolute
// pattern is expanded as it is.
type glob struct{ dir string }

func (g glob) Expand(pattern string) ([]string, error) {
	if filepath.IsAbs(pattern) {
		return filepath.Glob(pattern)
	}
	matches, err := filepath.Glob(filepath.Join(escapeGlob(g.dir), pattern))
	if err != nil {
		return nil, err
	}
	for i, m := range matches {
		if matches[i], err = filepath.Rel(g.dir, m); err != nil {
			return nil, err
		}
	}
	return matches, nil
}

// escapeGlob quotes the pattern characters of a path, so filepath.Glob
// matches it literally.
func escapeGlob(path string) string {
	var b strings.Builder
	for _, r := range path {
		if strings.ContainsRune(`*?[\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// logger writes the engine's messages to the driver's output.
type logger struct{ out io.Writer }

func (l logger) Println(args ...any)               { fmt.Fprintln(l.out, args...) }
func (l logger) Printf(format string, args ...any) { fmt.Fprintf(l.out, format, args...) }
func (l logger) Errorf(format string, args ...any) { fmt.Fprintf(l.out, format, args...) }

// readOnlyDeny are the paths a read-only role of the run in dir may not read
// (agentcli.CredentialPaths): the credential files and sign-in folders under
// the home folder, the accounts of the run's ProdCaptain home, and any sign-in
// folder the environment names. With no home folder there are none, and a
// read-only step then refuses to start.
// claimedByOther is the ID of a run other than runID that holds the claim of
// the worktree, or "". A claim that can't be read names no run, so a change
// is then taken as the read-only step's own, and so is one its holder lent
// runID (claim.Lend): the child of a milestone run works under its claim.
func claimedByOther(worktree, runID string) string {
	gitDir, err := claim.GitDir(worktree)
	if err != nil {
		return ""
	}
	owner, err := claim.Holder(gitDir)
	if err != nil || owner.Works(runID) {
		return ""
	}
	return owner.RunID
}

func readOnlyDeny(dir string) []string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	var signIn []string
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		if v := os.Getenv(name); filepath.IsAbs(v) {
			signIn = append(signIn, v)
		}
	}
	// The run folder is <prodcaptain home>/runs/<project>/<id>.
	paths, err := agentcli.CredentialPaths(home, filepath.Dir(filepath.Dir(filepath.Dir(dir))), signIn...)
	if err != nil {
		return nil
	}
	return paths
}
