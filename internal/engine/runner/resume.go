package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
)

// ErrAlreadyCompleted is returned by PrepareResume and ResumeWorkflow when
// the recorded state indicates the workflow finished on a previous run.
// Callers use errors.Is to distinguish it from other setup errors.
var ErrAlreadyCompleted = errors.New("workflow already completed")

var ErrSessionNotFound = errors.New("session not found")

var ErrResumeStateChanged = errors.New("run state changed during resume; retry")

// ErrRunClosed is returned by PrepareResume and ResumeWorkflow when the run
// directory carries the closed marker (see runlock.ClosedMarkerName).
var ErrRunClosed = errors.New("run is closed and cannot be resumed")

// refuseClosedRun returns ErrRunClosed, naming the run, when sessionDir has
// been closed.
func refuseClosedRun(sessionDir string) error {
	closed, err := runlock.IsClosed(sessionDir)
	if err != nil {
		return err
	}
	if closed {
		return fmt.Errorf("%w: %s", ErrRunClosed, filepath.Base(sessionDir))
	}
	return nil
}

// RefuseClosedResume returns ErrRunClosed, naming the run, when the run is
// closed and a resume would still execute a step. A closed run that already
// finished stays inspectable, as an open one does: its state or event log
// says it completed, or its last recorded step completed. A workflow that
// cannot be resolved counts as steps left, so the closed run is refused.
func RefuseClosedResume(stateFilePath string) error {
	closedErr := refuseClosedRun(filepath.Dir(stateFilePath))
	if !errors.Is(closedErr, ErrRunClosed) {
		return closedErr
	}
	state, err := stateio.ReadState(stateFilePath)
	if err == nil && (resumeAlreadyCompleted(stateFilePath, &state) || recordedStepsDone(filepath.Dir(stateFilePath), &state)) {
		return nil
	}
	return closedErr
}

// recordedStepsDone reports whether a resume would find no step left, as
// PrepareResume resolves it.
func recordedStepsDone(runDir string, state *model.RunState) bool {
	workflow, err := loadRecordedWorkflow(runDir, state.WorkflowFile)
	if err != nil {
		return false
	}
	resumeState := restoreResumeContext(state)
	reopenLegacyTerminalRepairFrame(state, resumeState.repairFrame)
	resolved, err := model.ResolveResumeStep(workflow.Steps, resumeState.fromStep, resumeState.completed, resumeState.repairFrame)
	return err == nil && resolved.AllDone
}

// PrepareResume loads the workflow state from stateFilePath, resolves the
// resume step, and calls PrepareRun to initialize the session. Returns a
// RunHandle that callers can pass to ExecuteFromHandle.
func PrepareResume(stateFilePath string, opts *Options) (*RunHandle, error) {
	state, err := stateio.ReadState(stateFilePath)
	if err != nil {
		return nil, err
	}

	if resumeAlreadyCompleted(stateFilePath, &state) {
		return nil, completedResumeError(filepath.Dir(stateFilePath), &state, opts.Until)
	}
	if err := RefuseClosedResume(stateFilePath); err != nil {
		return nil, err
	}
	snapshot, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}

	runDir := filepath.Dir(stateFilePath)
	hash, err := workflowHash(runDir, state.WorkflowFile)
	if err != nil {
		return nil, err
	}
	workflow, err := loadRecordedWorkflow(runDir, state.WorkflowFile)
	if err != nil {
		return nil, err
	}
	if hash != state.WorkflowHash && opts.Log != nil {
		opts.Log.Printf("prodcaptain: warning: the run's workflows have changed since the last run\n")
	}

	resumeState := restoreResumeContext(&state)
	reopenLegacyTerminalRepairFrame(&state, resumeState.repairFrame)

	// Resolve which step to actually resume from — advance past completed steps.
	resolved, err := model.ResolveResumeStep(workflow.Steps, resumeState.fromStep, resumeState.completed, resumeState.repairFrame)
	if err != nil {
		return nil, fmt.Errorf("step no longer exists in workflow: %w", err)
	}
	if resolved.AllDone {
		return nil, completedResumeError(runDir, &state, opts.Until)
	}
	if resolved.StepID != resumeState.fromStep {
		// The recorded step finished; its sub-workflow or loop position belongs
		// to that step and must not steer the step resume now starts.
		resumeState.childState = nil
	}
	var saved *model.NestedStepState
	if resolved.StepID == resumeState.fromStep {
		// Resume re-enters the recorded step, so its saved position counts.
		saved = state.CurrentStep.Nested
	}
	resumeState.fromStep = resolved.StepID
	untilLoops, err := validateResumeUntil(&workflow, runDir, state.WorkflowFile, opts.Until, resolved.StepID, saved)
	if err != nil {
		return nil, err
	}
	var previousStep *model.PreviousStepRecord
	if state.CurrentStep.Nested != nil {
		previousStep = state.CurrentStep.Nested.PreviousStep
	}

	intakeHandoffDelivered := state.IntakeHandoffDelivered
	if !intakeHandoffDelivered && state.IntakeHandoffContents != "" {
		intakeHandoffDelivered = nestedStateHasAgentSession(state.CurrentStep.Nested)
	}
	resumeOpts := &Options{
		From:                   resumeState.fromStep,
		WorkflowFile:           state.WorkflowFile,
		SessionDir:             runDir,
		Resume:                 true,
		BeforeResumeLock:       opts.BeforeResumeLock,
		ResumeSnapshot:         snapshot,
		CheckLocked:            opts.CheckLocked,
		NewSessionOnResume:     opts.NewSessionOnResume,
		ResumeRole:             opts.ResumeRole,
		ResumeRolePath:         opts.ResumeRolePath,
		AgentStarted:           opts.AgentStarted,
		preparedHash:           hash,
		IntakeHandoffContents:  state.IntakeHandoffContents,
		IntakeHandoffDelivered: intakeHandoffDelivered,
		IntakeParentRunID:      state.IntakeParentRunID,
		AgentOverride:          state.AgentOverride,
		Until:                  opts.Until,
		untilLoops:             untilLoops,
		SessionIDs:             resumeState.sessionIDs,
		SessionProfiles:        resumeState.sessionProfiles,
		CapturedVariables:      resumeState.capturedVars,
		LastSessionStepID:      resumeState.lastSessionStepID,
		LastAgent:              resumeState.lastAgent,
		RepairFrame:            resumeState.repairFrame,
		NamedSessions:          resumeState.namedSessions,
		NamedSessionDecls:      resumeState.namedSessionDecls,
		StartedSessions:        resumeState.startedSessions,
		SessionCLIs:            resumeState.sessionCLIs,
		ProviderChanged:        opts.ProviderChanged,
		ChildState:             resumeState.childState,
		Crashes:                state.Crashes,
		PreviousStep:           previousStep,
		InteractiveAttempt:     resumeInteractiveAttempt(&state),
		ProcessRunner:          opts.ProcessRunner,
		GlobExpander:           opts.GlobExpander,
		Log:                    opts.Log,
		SuspendHook:            opts.SuspendHook,
		ResumeHook:             opts.ResumeHook,
		PrepareStepHook:        opts.PrepareStepHook,
		UIStepHandler:          opts.UIStepHandler,
		ProfileStore:           opts.ProfileStore,
		Context:                opts.Context,
		WorkingDir:             opts.WorkingDir,
		ProjectRoot:            opts.ProjectRoot,
		PostFinalizationHook:   opts.PostFinalizationHook,

		AutonomousBackend:        opts.AutonomousBackend,
		AutonomousPermissionMode: opts.AutonomousPermissionMode,
		ReadOnlyDeny:             opts.ReadOnlyDeny,
		ClaimedByOther:           opts.ClaimedByOther,
		ParkInteractive:          opts.ParkInteractive,
		AskInBox:                 opts.AskInBox,
		AgentLaunch:              opts.AgentLaunch,
		CheckService:             opts.CheckService,
	}

	return PrepareRun(&workflow, state.Params, resumeOpts)
}

func nestedStateHasAgentSession(state *model.NestedStepState) bool {
	if state == nil {
		return false
	}
	if state.LastSessionStepID != "" || len(state.SessionIDs) != 0 || len(state.NamedSessions) != 0 {
		return true
	}
	return nestedStateHasAgentSession(state.Child)
}

type restoredResumeContext struct {
	fromStep          string
	sessionIDs        map[string]string
	sessionProfiles   map[string]string
	capturedVars      map[string]model.CapturedValue
	lastSessionStepID string
	namedSessions     map[string]string
	namedSessionDecls map[string]string
	startedSessions   map[string]string
	sessionCLIs       map[string]string
	childState        *model.NestedStepState
	completed         bool
	lastAgent         *model.ExecutionRef
	repairFrame       *model.RepairFrame
}

func restoreResumeContext(state *model.RunState) restoredResumeContext {
	if state.CurrentStep.Nested == nil {
		return restoredResumeContext{fromStep: state.CurrentStep.StepID}
	}
	nested := state.CurrentStep.Nested
	result := restoredResumeContext{
		fromStep:          nested.StepID,
		sessionIDs:        nested.SessionIDs,
		sessionProfiles:   nested.SessionProfiles,
		capturedVars:      nested.CapturedVariables,
		lastSessionStepID: nested.LastSessionStepID,
		namedSessions:     nested.NamedSessions,
		namedSessionDecls: nested.NamedSessionDecls,
		startedSessions:   nested.StartedSessions,
		sessionCLIs:       nested.SessionCLIs,
		completed:         nested.Completed,
		lastAgent:         nested.LastAgent,
		repairFrame:       nested.Repair,
	}
	if nested.Iteration != nil {
		// Top-level loop step captured mid-iteration. Carry the iteration (and
		// any deeper chain) through as ChildState for ExecuteLoopStep to resume.
		result.childState = &model.NestedStepState{
			StepID: nested.StepID, Iteration: nested.Iteration, LoopVar: nested.LoopVar, Child: nested.Child,
		}
	} else {
		result.childState = nested.Child
	}
	return result
}

// reopenLegacyTerminalRepairFrame converts a replaying rerun frame saved by an
// older runner into the terminal failed phase. Those runners kept failed only in
// memory, so a blocked or exhausted run was saved still replaying with the
// replayed step completed. Resume rewrites state.json without a failure kind,
// so a recorded failure kind means the last invocation finalized as failed
// rather than being interrupted; a hard error leaves the step incomplete and
// keeps resuming that step as before.
func reopenLegacyTerminalRepairFrame(state *model.RunState, frame *model.RepairFrame) {
	nested := state.CurrentStep.Nested
	if frame == nil || nested == nil || !nested.Completed || state.FailureKind == "" {
		return
	}
	if frame.Phase == model.RepairPhaseReplaying && frame.Form == string(model.RepairRerun) {
		frame.Phase = model.RepairPhaseFailed
	}
}

func resumeAlreadyCompleted(stateFilePath string, state *model.RunState) bool {
	if state.Completed {
		return true
	}
	return auditShowsCompleted(filepath.Join(filepath.Dir(stateFilePath), audit.EventsFile))
}

// auditShowsCompleted treats an unreadable or malformed audit as inconclusive;
// only a successfully parsed run_end can override incomplete persisted state.
func auditShowsCompleted(auditPath string) bool {
	file, err := os.Open(auditPath) // #nosec G304 -- audit path is derived from the selected state file.
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	completed, err := audit.LatestRunCompleted(file)
	return err == nil && completed
}

func loadRecordedWorkflow(runDir, workflowFile string) (model.Workflow, error) {
	workflow, err := loadCheckedWorkflow(runDir, workflowFile, loader.Options{})
	if err == nil {
		return workflow, nil
	}
	return model.Workflow{}, fmt.Errorf("cannot reload workflow: %w", err)
}

func resumeInteractiveAttempt(state *model.RunState) *model.InteractiveAttemptMetadata {
	if state.CurrentStep.Nested == nil {
		return nil
	}
	return state.CurrentStep.Nested.InteractiveAttempt
}

// Rewind is the run's state at stateFilePath with its position moved back to
// the read-only node from (exec.RewindState), so a resume runs that node again
// and every later step of its scopes. It writes nothing: the caller, holding
// the run lock, writes the state it returns with stateio.WriteState. It also
// returns the node's full path. A completed run has no position to move.
func Rewind(stateFilePath, from string) (model.RunState, string, error) {
	state, err := stateio.ReadState(stateFilePath)
	if err != nil {
		return state, "", err
	}
	if resumeAlreadyCompleted(stateFilePath, &state) {
		return state, "", ErrAlreadyCompleted
	}
	return RewindState(filepath.Dir(stateFilePath), state, from)
}

// RewindState is Rewind on state, already read from the run folder runDir and
// not completed. It reads only the run's snapshot, and changes nothing state
// points to, so a caller can try several nodes on one observation of the run.
func RewindState(runDir string, state model.RunState, from string) (model.RunState, string, error) {
	return rewindState(runDir, state, from, exec.RewindState)
}

// RewindBuiltin is Rewind to the step at the full path from, which must be
// the built-in name and need not be read-only (exec.RewindBuiltin).
func RewindBuiltin(stateFilePath, from, name string) (model.RunState, string, error) {
	state, err := stateio.ReadState(stateFilePath)
	if err != nil {
		return state, "", err
	}
	if resumeAlreadyCompleted(stateFilePath, &state) {
		return state, "", ErrAlreadyCompleted
	}
	return rewindState(filepath.Dir(stateFilePath), state, from,
		func(state *model.RunState, steps []model.Step, path []string, children exec.Children) ([]string, *model.Step, error) {
			return exec.RewindBuiltin(state, steps, path, children, name)
		})
}

// RewindAgent is Rewind to the agent step at the full path from, which need
// not be read-only (exec.RewindAgent): its handoff is invalid, and its agent
// writes it again in a new session.
func RewindAgent(stateFilePath, from string) (model.RunState, string, error) {
	state, err := stateio.ReadState(stateFilePath)
	if err != nil {
		return state, "", err
	}
	if resumeAlreadyCompleted(stateFilePath, &state) {
		return state, "", ErrAlreadyCompleted
	}
	return rewindState(filepath.Dir(stateFilePath), state, from, exec.RewindAgent)
}

// rewindState is RewindState with the engine's rewind given.
func rewindState(runDir string, state model.RunState, from string,
	rewind func(*model.RunState, []model.Step, []string, exec.Children) ([]string, *model.Step, error)) (model.RunState, string, error) {
	// exec.RewindState changes the entries of the position in place.
	for entry := &state.CurrentStep.Nested; *entry != nil; entry = &(*entry).Child {
		own := **entry
		*entry = &own
	}
	steps, children, err := recordedSteps(runDir, &state)
	if err != nil {
		return state, "", err
	}
	path, _, err := rewind(&state, steps, strings.Split(from, "/"), children)
	if err != nil {
		return state, "", err
	}
	return state, strings.Join(path, "/"), nil
}

// recordedSteps are the steps of the workflow the run in runDir records, and
// the steps of each of its containers, its sub-workflows reloaded from the
// run's snapshot.
func recordedSteps(runDir string, state *model.RunState) ([]model.Step, exec.Children, error) {
	workflow, err := loadRecordedWorkflow(runDir, state.WorkflowFile)
	if err != nil {
		return nil, nil, err
	}
	// Each step's workflow file, so a sub-workflow is found beside the
	// workflow that names it.
	files := map[*model.Step]string{}
	var note func(steps []model.Step, file string)
	note = func(steps []model.Step, file string) {
		for i := range steps {
			files[&steps[i]] = file
			note(steps[i].Steps, file)
		}
	}
	note(workflow.Steps, state.WorkflowFile)
	children := func(step *model.Step) ([]model.Step, error) {
		if step.Workflow == "" {
			return step.Steps, nil
		}
		if strings.Contains(step.Workflow, "{{") {
			return nil, fmt.Errorf("%w: step %s names its sub-workflow with a template", exec.ErrRewindRefused, step.ID)
		}
		file := loader.ResolveRelativeWorkflowPath(files[step], step.Workflow)
		sub, err := loadCheckedWorkflow(runDir, file, loader.Options{})
		if err != nil {
			return nil, fmt.Errorf("cannot reload sub-workflow %s: %w", step.Workflow, err)
		}
		note(sub.Steps, file)
		return sub.Steps, nil
	}
	return workflow.Steps, children, nil
}

// Position is the step a resume of a run runs first: its path from the top of
// the workflow (checks/repair), the step, and, for an agent step, the pinned
// role it runs as. Completed is a run between two steps, at the one it
// completed: a resume runs the step after it.
type Position struct {
	Path      string
	Step      *model.Step
	Role      string
	Completed bool
}

// IncompleteStep is the step the run in state, whose state file is at
// stateFilePath, is at: the one a resume runs first. A run between two steps
// is at the one it completed. A run at the first of the steps that make a
// read-only node's inputs, where a rewind to the node leaves it
// (exec.InputsStart), is at the node: the first agent step it runs.
func IncompleteStep(stateFilePath string, state *model.RunState) (Position, error) {
	steps, children, err := recordedSteps(filepath.Dir(stateFilePath), state)
	if err != nil {
		return Position{}, err
	}
	entry := state.CurrentStep.Nested
	if entry == nil {
		entry = &model.NestedStepState{StepID: state.CurrentStep.StepID}
	}
	var path []string
	var sessions *model.NestedStepState // the deepest scope that records its sessions
	for {
		at := slices.IndexFunc(steps, func(s model.Step) bool { return s.ID == entry.StepID })
		if at < 0 {
			return Position{}, fmt.Errorf("the run's position %q is not a step of its workflow", entry.StepID)
		}
		if entry.LastSessionStepID != "" {
			sessions = entry
		}
		step := &steps[at]
		if !entry.Completed && step.StepType() != "agent" {
			if node := inputsOf(steps, at); node >= 0 {
				step = &steps[node]
			}
		}
		path = append(path, step.ID)
		if entry.Child == nil || entry.Completed || step.StepType() == "agent" {
			pos := Position{Path: strings.Join(path, "/"), Step: step, Completed: entry.Completed}
			if step.StepType() == "agent" {
				pos.Role = stepRole(step, state, sessions)
			}
			return pos, nil
		}
		if steps, err = children(step); err != nil {
			return Position{}, err
		}
		entry = entry.Child
	}
}

// inputsOf is the index in steps of the read-only node whose inputs start
// at the step at index at: the first agent step after it, when it is
// read-only and its inputs start there; -1 otherwise.
func inputsOf(steps []model.Step, at int) int {
	for i := at + 1; i < len(steps); i++ {
		if steps[i].StepType() != "agent" {
			continue
		}
		if steps[i].ReadOnly != nil && exec.InputsStart(steps, i) == at {
			return i
		}
		return -1
	}
	return -1
}

// stepRole is the role an agent step runs as, as the engine resolves it: its
// agent for a new session, a named session's declared one, or for one it
// continues, that of the step that started the session.
func stepRole(step *model.Step, state *model.RunState, sessions *model.NestedStepState) string {
	switch {
	case model.IsNamedSession(step.Session):
		if top := state.CurrentStep.Nested; top != nil {
			return top.NamedSessionDecls[string(step.Session)]
		}
		return ""
	case step.Session == model.SessionResume || step.Session == model.SessionInherit:
		if sessions != nil {
			return sessions.SessionProfiles[sessions.LastSessionStepID]
		}
		return ""
	default:
		return step.Agent
	}
}

// ResumeWorkflow resumes a workflow from a state file.
// This is a thin wrapper around PrepareResume + ExecuteFromHandle; existing tests
// and non-TUI callers use this unchanged signature.
func ResumeWorkflow(stateFilePath string, opts *Options) (WorkflowResult, error) {
	h, err := PrepareResume(stateFilePath, opts)
	if err != nil {
		// "already completed" is not an error for the caller
		if errors.Is(err, ErrAlreadyCompleted) {
			if opts.Log != nil {
				opts.Log.Println("prodcaptain: workflow already completed")
			}
			return ResultSuccess, nil
		}
		return ResultFailed, err
	}
	result := ExecuteFromHandle(h, opts)
	if h.rs.ctx.Halt.UntilRefused() {
		return result, errUntilPassed(opts.Until)
	}
	return result, nil
}

// validateResumeUntil refuses an --until step the resume point is already
// past. saved is the recorded state of the step resume starts at, when resume
// re-enters it; a nested --until inside that step is checked against it. The
// check it returns names the for-each loops that finish the decision when the
// run re-enters them.
func validateResumeUntil(workflow *model.Workflow, runDir, workflowFile, until, from string, saved *model.NestedStepState) (model.UntilLoopCheck, error) {
	if err := validateUntilStep(workflow, runDir, workflowFile, until); err != nil {
		return model.UntilLoopCheck{}, err
	}
	if until == "" {
		return model.UntilLoopCheck{}, nil
	}
	fromIndex, untilIndex := -1, -1
	for i := range workflow.Steps {
		if workflow.Steps[i].ID == from {
			fromIndex = i
		}
		if workflow.Steps[i].ID == untilTopLevelID(until) {
			untilIndex = i
		}
	}
	if untilIndex < fromIndex {
		return model.UntilLoopCheck{}, fmt.Errorf("--until step %q is already past the resume point %q", until, from)
	}
	path := nestedUntil(until)
	if path == nil || untilIndex != fromIndex || saved == nil {
		return model.UntilLoopCheck{}, nil
	}
	check, err := nestedUntilCheck(workflow.Steps, runDir, workflowFile, path, saved)
	if err != nil {
		return model.UntilLoopCheck{}, err
	}
	if check.Passed && len(check.Loops) == 0 {
		return model.UntilLoopCheck{}, errUntilPassed(until)
	}
	return check, nil
}

func errUntilPassed(until string) error {
	return fmt.Errorf("--until step %q is already past the resume point inside %q", until, untilTopLevelID(until))
}

func completedResumeError(runDir string, state *model.RunState, until string) error {
	if until == "" {
		return ErrAlreadyCompleted
	}
	workflow, err := loadRecordedWorkflow(runDir, state.WorkflowFile)
	if err != nil {
		return err
	}
	if err := validateUntilStep(&workflow, runDir, state.WorkflowFile, until); err != nil {
		return err
	}
	return fmt.Errorf("--until step %q is already past the resume point: workflow completed", until)
}
