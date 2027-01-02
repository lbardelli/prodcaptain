package exec

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
)

// ErrRewindRefused is a rewind of a run's position that can't be made: the
// node is not one the run has reached and still holds the position of, or it
// is not a read-only node.
var ErrRewindRefused = errors.New("the run can't be rewound to that node")

// ErrNotReadOnly is a rewind to a node that is not read-only (J5.4): only a
// read-only node can run again on its own, as only its re-run changes nothing
// outside the run folder.
var ErrNotReadOnly = errors.New("only a read-only node can be re-run")

// Children are the steps a container step runs: a sub-workflow's, a group's
// or a loop body's. A step that is no container has none.
type Children func(step *model.Step) ([]model.Step, error)

// RewindState moves a run's recorded position back to the node at path, a
// read-only agent step, so a resume runs it again, and after it every later
// step of its scopes, which read its output. It is the operator's form of the
// rewind a rerun-form repair makes: the target goes back to pending with the
// captures of the steps before it, and the steps after it run again as the
// sequencers reach them. The steps before the node that make its inputs run
// again first (InputsStart), so it reads them from the current revision.
//
// path is the node's step IDs from the top of the workflow, as the run's
// status names its step (review/challenge). A single ID that is not a
// top-level step is looked for in the scopes the run's position is in. The
// node's scopes must be the ones the run is in now: a sub-workflow, group or
// loop iteration the run has left keeps no position or captures to rewind to.
// The node must be at or before the run's position in its scope. It returns
// the node's full path and the node.
func RewindState(state *model.RunState, steps []model.Step, path []string, children Children) ([]string, *model.Step, error) {
	return rewindState(state, steps, path, children, func(node *model.Step) bool { return node.ReadOnly != nil }, ErrNotReadOnly, InputsStart, true)
}

// ErrNotBuiltin is a rewind to a built-in that names a step of another kind.
var ErrNotBuiltin = errors.New("not a built-in step")

// RewindBuiltin is RewindState to the step at path, which must be the
// built-in name and need not be read-only: the caller names it because it
// must run again, as the contracts gate must once a document it approved
// changed (J8.9). The checks on the steps after it are RewindState's: none of
// them may have edited the worktree.
func RewindBuiltin(state *model.RunState, steps []model.Step, path []string, children Children, name string) ([]string, *model.Step, error) {
	return rewindState(state, steps, path, children, func(node *model.Step) bool { return node.Builtin == name }, fmt.Errorf("%w %s", ErrNotBuiltin, name), InputsStart, true)
}

// ErrNotAgent is a rewind to an agent step that names a step of another kind.
var ErrNotAgent = errors.New("not an agent step")

// RewindAgent is RewindState to the agent step at path, which need not be
// read-only: the caller names it because its handoff, which the step at the
// run's position checks, is invalid, and only its agent can write it again
// (#175). Unlike RewindState it lets the step and those after it have edited
// the worktree: the caller holds that none of them has delivered anything,
// as nothing delivers before the handoff is checked, and the new session
// works on the worktree as they left it. Before the step, only the steps
// that make its prompt run again (PromptStart): never a delivery or another
// agent step.
func RewindAgent(state *model.RunState, steps []model.Step, path []string, children Children) ([]string, *model.Step, error) {
	return rewindState(state, steps, path, children, func(node *model.Step) bool { return node.StepType() == "agent" }, ErrNotAgent, PromptStart, false)
}

// rewindState is RewindState to a node that ok accepts; kind refuses another.
// start is the first step that runs again with the node. checkEdits refuses
// a node that an edit has run at or after.
func rewindState(state *model.RunState, steps []model.Step, path []string, children Children, ok func(*model.Step) bool, kind error, start func([]model.Step, int) int, checkEdits bool) ([]string, *model.Step, error) {
	if len(path) == 0 || slices.Contains(path, "") {
		return nil, nil, fmt.Errorf("%w: name the node by its step IDs, as review/challenge", ErrRewindRefused)
	}
	// The position is changed only once the rewind is made.
	top := state.CurrentStep.Nested
	if top == nil {
		if state.CurrentStep.StepID == "" {
			return nil, nil, fmt.Errorf("%w: the run has not started", ErrRewindRefused)
		}
		top = &model.NestedStepState{StepID: state.CurrentStep.StepID}
	}
	if len(path) == 1 && indexOfStep(steps, path[0]) < 0 {
		found, err := findInChain(top, steps, path[0], children)
		if err != nil {
			return nil, nil, err
		}
		path = found
	}
	entry, scope := top, steps
	for depth, id := range path {
		target := indexOfStep(scope, id)
		if target < 0 {
			return nil, nil, fmt.Errorf("%w: %s has no step %q", ErrRewindRefused, scopeName(path[:depth]), id)
		}
		at := indexOfStep(scope, entry.StepID)
		if at < 0 {
			return nil, nil, fmt.Errorf("%w: the run's position %q is not a step of %s", ErrRewindRefused, entry.StepID, scopeName(path[:depth]))
		}
		node := &scope[target]
		if target > at {
			return nil, nil, fmt.Errorf("%w: the run has not reached %s", ErrRewindRefused, strings.Join(path[:depth+1], "/"))
		}
		if depth == len(path)-1 {
			if !ok(node) {
				return nil, nil, fmt.Errorf("%w: %s is not one", kind, strings.Join(path, "/"))
			}
			// The state keeps the outcome of the step the run was at, not of
			// the one before the first re-run step: a skip_if reading it
			// would decide on the wrong step's outcome, as in a repair replay.
			first := &scope[start(scope, target)]
			if first.SkipIf == "previous_success" {
				return nil, nil, fmt.Errorf(`%w: %s runs again from %s, whose skip_if "previous_success" reads the outcome of the step before it, which the run no longer records; rerun the run instead`,
					ErrRewindRefused, strings.Join(path, "/"), first.ID)
			}
			// The steps from the node to the run's position run again. One
			// that has edited the worktree may have delivered its edits under
			// its step's keys, as a remediation pass its commit and comment:
			// run again, as a loop's first pass again, it would deliver other
			// edits under the same keys (J5).
			edited := ""
			if checkEdits {
				var err error
				if edited, err = editRan(scope[target:at+1], entry, children); err != nil {
					return nil, nil, err
				}
			}
			if edited != "" {
				return nil, nil, fmt.Errorf("%w: %s has edited the worktree since %s ran, and running it again could deliver other edits under the keys it used; rerun the run instead",
					ErrRewindRefused, scopeName(append(slices.Clone(path[:len(path)-1]), edited)), strings.Join(path, "/"))
			}
			rewindEntry(entry, first.ID)
			state.CurrentStep = model.CurrentStep{Nested: top}
			return path, node, nil
		}
		// The node is inside this step: the run must still be in it.
		if target != at || entry.Completed {
			return nil, nil, fmt.Errorf("%w: the run has left %s, so %s can't run again on its own; rerun the run instead",
				ErrRewindRefused, strings.Join(path[:depth+1], "/"), strings.Join(path, "/"))
		}
		inner, err := children(node)
		if err != nil {
			return nil, nil, err
		}
		if entry.Child == nil {
			return nil, nil, fmt.Errorf("%w: the run has not reached %s", ErrRewindRefused, strings.Join(path, "/"))
		}
		entry, scope = entry.Child, inner
	}
	return nil, nil, fmt.Errorf("%w: no node", ErrRewindRefused) // unreachable: path is not empty
}

// rewindEntry makes entry, a scope's position, the pending step id, with the
// captures and sessions the scope has now. What belongs to the step the scope
// was at goes: its inner position, loop iteration, repair frame and attempt.
func rewindEntry(entry *model.NestedStepState, id string) {
	entry.StepID, entry.Completed = id, false
	entry.Child, entry.Iteration, entry.LoopVar, entry.Budget = nil, nil, nil, nil
	entry.Repair, entry.InteractiveAttempt, entry.PreviousStep, entry.LastAgent = nil, nil, nil, nil
}

// InputsStart is the index in scope of the first step a re-run of the node at
// target runs: the earliest step before it whose capture the node reads,
// directly or through another such step, as review-inputs and review-prompt
// for review. Their captures describe the revision they ran on, so they run
// again with the node, on the current one (J5.4). The search stops at an edit
// step or a container, which only a rerun runs again: the captures made
// before them, such as a loop pass's number, stay.
func InputsStart(scope []model.Step, target int) int {
	return inputsStart(scope, target, func(step *model.Step) bool { return isContainer(step) || isEdit(step) })
}

// PromptStart is InputsStart for an agent step that runs again for its
// handoff (RewindAgent): the search also stops at any other agent step, a
// read-only one too, and at a delivery built-in (deliver.*). Those ran on
// the run's way to the step and hold what it was given, as the branch it
// works on or the brief it researches; run again, they would refuse its
// uncommitted edits or decide on a new answer (#175).
func PromptStart(scope []model.Step, target int) int {
	return inputsStart(scope, target, func(step *model.Step) bool {
		return isContainer(step) || isEdit(step) || step.StepType() == "agent" || strings.HasPrefix(step.Builtin, "deliver.")
	})
}

// inputsStart is InputsStart with the search stopping at a step stop
// accepts.
func inputsStart(scope []model.Step, target int, stop func(*model.Step) bool) int {
	first, reads := target, captureRefs(&scope[target])
	for i := target - 1; i >= 0; i-- {
		step := &scope[i]
		if stop(step) {
			break
		}
		if (step.Capture != "" && reads[step.Capture]) || (step.OutcomeCapture != "" && reads[step.OutcomeCapture]) {
			first = i
			maps.Copy(reads, captureRefs(step))
		}
	}
	return first
}

// captureRefRe matches a {{name}} or {{name.field}} reference, as the
// engine interpolates them.
var captureRefRe = regexp.MustCompile(`\{\{(\w+)(?:\.\w+)?\}\}`)

// captureRefs are the names step reads through {{name}} or {{name.field}},
// in any of its fields.
func captureRefs(step *model.Step) map[string]bool {
	refs := map[string]bool{}
	data, err := json.Marshal(step)
	if err != nil {
		return refs
	}
	for _, m := range captureRefRe.FindAllSubmatch(data, -1) {
		refs[string(m[1])] = true
	}
	return refs
}

// isEdit reports whether step edits the worktree: an agent step without
// read_only, or a step whose repair runs an agent.
func isEdit(step *model.Step) bool {
	agent := step.StepType() == "agent" && step.ReadOnly == nil
	repair := step.Repair != nil && (step.Repair.Prompt != "" || step.Repair.Agent != "")
	return agent || repair
}

// editRan is the ID of the first of steps, which run in order up to the
// position entry, that has edited the worktree: a completed edit step, or a
// container holding one with a pass the run has completed or gone past the
// edit in. The edit step the run is at has delivered nothing yet. "" when
// none has.
func editRan(steps []model.Step, entry *model.NestedStepState, children Children) (string, error) {
	at := indexOfStep(steps, entry.StepID)
	for i := range at + 1 {
		step := &steps[i]
		if i < at || entry.Completed {
			if edits, err := holdsEdit(step, children); edits || err != nil {
				return step.ID, err
			}
			continue
		}
		if !isContainer(step) {
			return "", nil
		}
		if entry.Iteration != nil && *entry.Iteration > 0 { // an earlier pass ran in full
			if edits, err := holdsEdit(step, children); edits || err != nil {
				return step.ID, err
			}
		}
		if entry.Child == nil {
			return "", nil
		}
		inner, err := children(step)
		if err != nil {
			return "", err
		}
		if edited, err := editRan(inner, entry.Child, children); edited != "" || err != nil {
			return step.ID + "/" + edited, err
		}
	}
	return "", nil
}

// holdsEdit reports whether step edits the worktree, or is a container with a
// step that does.
func holdsEdit(step *model.Step, children Children) (bool, error) {
	if isEdit(step) {
		return true, nil
	}
	if !isContainer(step) {
		return false, nil
	}
	inner, err := children(step)
	if err != nil {
		return false, err
	}
	for i := range inner {
		if edits, err := holdsEdit(&inner[i], children); edits || err != nil {
			return edits, err
		}
	}
	return false, nil
}

func isContainer(step *model.Step) bool {
	switch step.StepType() {
	case "loop", "group", "sub-workflow":
		return true
	}
	return false
}

// findInChain is the full path of the step id in the scopes the run's
// position, entry in steps, is in, from the top down.
func findInChain(entry *model.NestedStepState, steps []model.Step, id string, children Children) ([]string, error) {
	var prefix []string
	for entry != nil {
		if indexOfStep(steps, id) >= 0 {
			return append(prefix, id), nil
		}
		at := indexOfStep(steps, entry.StepID)
		if at < 0 || entry.Child == nil {
			break
		}
		inner, err := children(&steps[at])
		if err != nil {
			return nil, err
		}
		prefix = append(prefix, entry.StepID)
		entry, steps = entry.Child, inner
	}
	return nil, fmt.Errorf("%w: no step %q is in the scopes the run is in", ErrRewindRefused, id)
}

func scopeName(path []string) string {
	if len(path) == 0 {
		return "the workflow"
	}
	return strings.Join(path, "/")
}

// takeRewind pops and clears ctx.PendingRewind, reporting nil when none is set.
func takeRewind(ctx *model.ExecutionContext) *model.RewindRequest {
	rw := ctx.PendingRewind
	ctx.PendingRewind = nil
	return rw
}

// indexOfStep returns the index of the step with the given ID in steps, or
// -1 if not found.
func indexOfStep(steps []model.Step, id string) int {
	for i := range steps {
		if steps[i].ID == id {
			return i
		}
	}
	return -1
}

// extendedRepairNesting returns basePath with one more segment naming the
// owning check and the attempt about to run, so a rerun-form replay's steps
// (the target, any intermediates, and the check itself) audit under
// [..., checkID, attempt:N, <step>].
func extendedRepairNesting(basePath []model.NestingSegment, checkID string, attempt int) []model.NestingSegment {
	extended := make([]model.NestingSegment, len(basePath)+1)
	copy(extended, basePath)
	extended[len(basePath)] = model.NestingSegment{StepID: checkID, RepairAttempt: &attempt}
	return extended
}

// PrimeReplayResume extends ctx.NestingPath for a repair frame that was
// restored on resume in phase replaying, so the sequencer's own basePath
// (captured just before this call by the caller) sees the same "currently
// mid-replay" nesting a live run would have produced via AfterStepDispatch's
// takeRewind handling. It is a no-op when there is no open frame, the frame
// is not replaying, or the path is already extended (a live run reaching
// this scope again with a still-open frame from an earlier call). The
// resumed attempt is frame.Attempts+1, matching a fresh rewind.
//
// The rerun target executed next may need the repair evidence preface (see
// agent.go's ctx.LastFailure check), and ctx.LastFailure is never persisted,
// so it is rebuilt from audit here, at the nesting depth (including any
// enclosing group/loop/sub-workflow) this scope actually owns the check at.
// Callers must propagate a non-nil error instead of dispatching the replay
// target: without the rebuilt evidence, a resumed agent would silently lose
// the repair-evidence preface and could repeat the original failing action.
func PrimeReplayResume(ctx *model.ExecutionContext, basePath []model.NestingSegment) error {
	frame := ctx.RepairFrame
	if frame == nil || frame.Phase != model.RepairPhaseReplaying {
		return nil
	}
	if len(ctx.NestingPath) > len(basePath) {
		return nil
	}
	// A resumed replay is a repair attempt already under way, so the check's
	// recorded output predates it. A frame persisted before this flag existed
	// lacks it.
	frame.CheckBeforeLastRepair = true
	attempt := frame.Attempts + 1
	ctx.NestingPath = extendedRepairNesting(basePath, frame.CheckID, attempt)
	return RestoreLastFailureForResume(ctx)
}

// inReplay reports whether ctx is currently within a rerun-form replay
// range: the sequencer has pushed an attempt-nesting segment beyond
// basePath and the frame is still mid-replay.
func inReplay(ctx *model.ExecutionContext, basePath []model.NestingSegment) bool {
	return len(ctx.NestingPath) > len(basePath) &&
		ctx.RepairFrame != nil && ctx.RepairFrame.Phase == model.RepairPhaseReplaying
}

// isBlockingOutcome reports whether outcome would ordinarily stop the
// enclosing scope for step: an abort always blocks, and a failure blocks
// unless the step's own continue_on_failure or warn_on_failure lets it
// through. Only a blocking outcome inside a replay range counts as a failed
// repair attempt; a replayed step whose own flow control tolerates its
// failure proceeds through ordinary sequencing instead.
// ownsRepairFrame reports whether the scope at basePath holds frame's check,
// by the check's audit prefix, so a nested step that only shares the check's
// ID is not taken for it. A frame saved before the prefix was recorded is
// matched by the check's ID alone, as before.
func ownsRepairFrame(frame *model.RepairFrame, basePath []model.NestingSegment) bool {
	if frame.OwnerPrefix == "" {
		return true
	}
	return audit.BuildPrefix(nestingSegmentsToAuditInfo(basePath), frame.CheckID) == frame.OwnerPrefix
}

// replayOpen reports whether ctx or an enclosing scope is replaying a
// rerun-form repair cycle.
func replayOpen(ctx *model.ExecutionContext) bool {
	for c := ctx; c != nil; c = c.ParentContext {
		if frame := c.RepairFrame; frame != nil && frame.Phase == model.RepairPhaseReplaying {
			return true
		}
	}
	return false
}

// isBlockingOutcome reports whether step's outcome stops the enclosing
// scope. A quota failure, which ctx's step failure names, always does, even
// on a step whose continue_on_failure or warn_on_failure tolerates other
// failures: the run parks at the step until the limit resets (ADR-008). Only
// a step with warn_on_quota as well makes it a warning (ADR-021). A read-only
// step's permission violation always does, with no exception.
func isBlockingOutcome(ctx *model.ExecutionContext, step *model.Step, outcome StepOutcome) bool {
	if outcome == OutcomeAborted {
		return true
	}
	if quotaFailure(ctx, step, outcome) || modelRefusal(ctx, outcome) {
		return true
	}
	// A read-only step that wrote always stops the scope (P7).
	if permissionFailure(ctx, outcome) {
		return true
	}
	return outcome == OutcomeFailed && !step.ContinueOnFailure && !IsWarningOutcome(step, outcome)
}

// permissionFailure reports whether a failed outcome is one ctx's step
// failure names as a read-only step's permission violation, or a write check
// that couldn't run: no flow control tolerates it, and no loop break or
// repair replay goes on past it (P7).
func permissionFailure(ctx *model.ExecutionContext, outcome StepOutcome) bool {
	return outcome == OutcomeFailed && ctx.StepFailure.Kind == model.FailurePermission
}

// modelRefusal reports whether a failed outcome is one ctx's step failure
// names as the CLI refusing the step's model (#93): no flow control tolerates
// it, warn_on_quota included, and no loop, replay or repair runs the role
// again on that model.
func modelRefusal(ctx *model.ExecutionContext, outcome StepOutcome) bool {
	return outcome == OutcomeFailed && ctx.StepFailure.Kind == model.FailureModel
}

// quotaFailure reports whether a failed outcome of step is one ctx's step
// failure names as quota: the account hit its usage limit, so the run parks.
// On a step with warn_on_quota it is not: that step's quota failure is a
// warning, as its other failures are.
func quotaFailure(ctx *model.ExecutionContext, step *model.Step, outcome StepOutcome) bool {
	return outcome == OutcomeFailed && ctx.StepFailure.Kind == model.FailureQuota && (step == nil || !step.WarnOnQuota)
}

// terminalReplayBlocked marks the frame terminally blocked when the rerun
// target's own response declares REPAIR_BLOCKED. It is tested immediately
// after the target step completes and before any later replay step runs, so
// a marker from an unrelated agent later in the replay range is never
// consulted.
func terminalReplayBlocked(ctx *model.ExecutionContext, checkStep *model.Step, response string) {
	ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
	frame := ctx.RepairFrame
	owningPrefix := auditBuildPrefixForOwningCheck(ctx, frame.CheckID)
	// The blocking replay is the attempt it started; count it, as
	// terminalBlocked does for the other blocked forms.
	if frame.CheckBeforeLastRepair {
		frame.Attempts++
	}
	emitRepairBlocked(ctx, owningPrefix, frame.Attempts, response)
	record := failFrame(ctx, frame, owningPrefix)
	record.Blocked = true
	record.BlockedBy = response
	flushState(ctx)
	emitReplayTerminalEnd(ctx, checkStep, owningPrefix, true)
}

// failFrame marks frame terminally failed and installs the owning check's
// failure record on ctx, updated with the attempt count and the guarded
// execution's identity. The record keeps the check's own failing output:
// ctx.LastFailure when it still belongs to the check, otherwise one rebuilt
// from audit (a replayed step's own failure may have replaced it), and only
// as a last resort a bare record. Callers add blocked details when relevant
// and flush state afterwards.
func failFrame(ctx *model.ExecutionContext, frame *model.RepairFrame, owningPrefix string) *model.FailureRecord {
	frame.Phase = model.RepairPhaseFailed
	record := ctx.LastFailure
	if record == nil || record.StepID != frame.CheckID || record.Prefix != owningPrefix {
		record = nil
		if err := RestoreLastFailureForResume(ctx); err == nil {
			record = ctx.LastFailure
		}
	}
	if record == nil {
		record = &model.FailureRecord{StepID: frame.CheckID, Prefix: owningPrefix}
	}
	record.RepairAttempts = frame.Attempts
	record.OutputBeforeRepair = frame.CheckBeforeLastRepair
	if record.Guarded == nil && frame.Guarded != nil {
		ref := *frame.Guarded
		record.Guarded = &model.AgentExecutionRecord{Ref: ref}
	}
	ctx.LastFailure = record
	return record
}

// emitReplayTerminalEnd closes the owning check when a rerun-form replay
// stops before the check reruns (the target declared blocked, or a replayed
// step's failure used up the budget): the check's single step_start already
// exists, so this is its one terminal step_end, carrying the check's own
// failing run and the repair fields exactly as the check's own terminal
// path would.
func emitReplayTerminalEnd(ctx *model.ExecutionContext, checkStep *model.Step, owningPrefix string, blocked bool) {
	frame := ctx.RepairFrame
	if checkStep == nil || frame == nil {
		return
	}
	startTime := frame.StartedAt
	if startTime.IsZero() {
		startTime = time.Now()
	}
	endData := repairEndData(checkEndData(checkStep, lastResultFromFailure(ctx.LastFailure)), frame, blocked)
	addGuardedLinkage(endData, OutcomeFailed, ctx)
	if frame.Guarded != nil {
		endData["guarded_prefix"], endData["guarded_attempt"] = frame.Guarded.Prefix, frame.Guarded.Attempt
	}
	emitStepEnd(ctx, owningPrefix, startTime, "failed", endData, checkStep)
}

// RewindOutcome tells a sequencer what to do after checking for a pending
// rewind following one DispatchStep call.
type RewindOutcome struct {
	// Rewound is true when the sequencer should set its loop index to
	// NextIndex and `continue`, without applying its ordinary per-step
	// handling (skip/break/continue_on_failure) for the just-dispatched step.
	Rewound   bool
	NextIndex int
	// Stopped is true when a replay-range failure exhausted the check's
	// repair budget: the sequencer must stop its scope now, reporting the
	// owning check as a blocking failure (ctx.LastFailure is already set).
	Stopped bool
}

// AfterStepDispatch centralizes the rewind/replay bookkeeping shared by all
// four sequencers (top-level runner, loop body, sub-workflow, group). Call it
// immediately after DispatchStep returns for steps[i], before applying the
// sequencer's ordinary outcome handling:
//
//   - If ctx is currently replaying a rerun-form repair attempt (the
//     sequencer previously extended ctx.NestingPath past basePath for this
//     check) and outcome is a blocking failure or abort, it is absorbed as a
//     failed repair attempt via AbsorbReplayFailure instead of the
//     sequencer's ordinary handling for steps[i]. absorbed reports this: the
//     caller must skip its own failure/abort handling for steps[i] whenever
//     absorbed is true, whether or not the result says to stop or rewind.
//   - Otherwise, if ctx.PendingRewind is now set (by the check itself, or
//     just now by AbsorbReplayFailure), ctx.NestingPath is extended for the
//     replay and Rewound is true with NextIndex naming the rerun target.
//   - Otherwise, if ctx.NestingPath was extended for a replay that has now
//     concluded (the check's own re-entry cleared or terminally failed the
//     frame), it is restored to basePath.
func AfterStepDispatch(ctx *model.ExecutionContext, steps []model.Step, i int, basePath []model.NestingSegment, outcome StepOutcome) (result RewindOutcome, absorbed bool) {
	// A step the operator stopped, or a shutdown signal ended, is never a
	// failed repair attempt: the abort reaches the sequencer as it is, so the
	// run stops at the step and resume runs it again (J5.2). An abort from a
	// park or a reached --until keeps the replay's handling.
	if outcome == OutcomeAborted && ctx.Interrupted() {
		return RewindOutcome{}, false
	}
	// Only the scope that holds the owning check is the replaying scope. A
	// group nested in the replay range shares the frame, but it leaves the
	// failure to that scope, as a loop or sub-workflow body does.
	var checkStep *model.Step
	if inReplay(ctx, basePath) && ownsRepairFrame(ctx.RepairFrame, basePath) {
		if idx := indexOfStep(steps, ctx.RepairFrame.CheckID); idx >= 0 {
			checkStep = &steps[idx]
		}
	}
	replaying := checkStep != nil
	if replaying && steps[i].ID == ctx.RepairFrame.Target && outcome == OutcomeSuccess {
		if response, blocked := targetDeclaredBlocked(ctx, ctx.RepairFrame); blocked {
			ctx.NestingPath = basePath
			terminalReplayBlocked(ctx, checkStep, response)
			return RewindOutcome{Stopped: true}, true
		}
	}

	// A quota failure ends the cycle even on a step whose continue_on_failure
	// or warn_on_failure would let the replay go on (ADR-008).
	quota := quotaFailure(ctx, &steps[i], outcome) || modelRefusal(ctx, outcome)
	if replaying && isBlockingOutcome(ctx, &steps[i], outcome) {
		absorbed = true
		if stop := AbsorbReplayFailure(ctx, checkStep, steps[i].ID, outcome); stop {
			ctx.NestingPath = basePath
			return RewindOutcome{Stopped: true}, true
		}
	}
	// In a container that an enclosing scope is replaying, the quota failure
	// stops the container with the failure kept, so the replaying scope
	// absorbs it and ends the cycle.
	if !replaying && quota && replayOpen(ctx) {
		return RewindOutcome{Stopped: true}, true
	}

	if rw := takeRewind(ctx); rw != nil {
		targetIndex := indexOfStep(steps, rw.Target)
		attempt := 1
		if ctx.RepairFrame != nil {
			attempt = ctx.RepairFrame.Attempts + 1
		}
		ctx.NestingPath = extendedRepairNesting(basePath, rw.CheckID, attempt)
		return RewindOutcome{Rewound: true, NextIndex: targetIndex}, absorbed
	}

	if len(ctx.NestingPath) > len(basePath) && (ctx.RepairFrame == nil || ctx.RepairFrame.Phase != model.RepairPhaseReplaying) {
		ctx.NestingPath = basePath
	}
	return RewindOutcome{}, absorbed
}

// AbsorbReplayFailure records a blocking failure or abort of a step inside a
// rerun-form replay range as one failed repair attempt owned by the check,
// instead of letting the sequencer terminate the scope directly. It emits
// repair_attempt_end for the failed step, increments the frame's completed
// attempt count, and either re-arms ctx.PendingRewind for another attempt
// (returns false) or marks the frame terminally failed, commits
// ctx.LastFailure, and emits the owning check's terminal step_end (returns
// true — the sequencer must stop the scope with a failed outcome for the
// owning check). checkStep is the owning check's definition, used for that
// terminal step_end.
func AbsorbReplayFailure(ctx *model.ExecutionContext, checkStep *model.Step, failingStepID string, outcome StepOutcome) (stop bool) {
	frame := ctx.RepairFrame
	if frame == nil {
		return true
	}
	frame.LastAttemptCrashed = ctx.StepFailure.Kind.FromCrash()
	frame.LastCrashPrefix = ""
	if frame.LastAttemptCrashed && ctx.StepFailure.Origin != nil {
		frame.LastCrashPrefix = ctx.StepFailure.Origin.Prefix
	}
	owningPrefix := auditBuildPrefixForOwningCheck(ctx, frame.CheckID)

	frame.Attempts++
	emitAudit(ctx, audit.Event{
		Timestamp: formatAuditTimestamp(time.Now()), Prefix: owningPrefix, Type: audit.EventRepairAttemptEnd,
		Data: map[string]any{
			"attempt": frame.Attempts, "form": frame.Form, "outcome": string(outcome),
			"failed_step": failingStepID,
		},
	})

	// A quota failure ends the cycle whatever budget is left: no further
	// replay runs on an account that hit its usage limit (ADR-008). A
	// read-only step's write ends it too, with its kind kept: no replay runs
	// again past the write (P7).
	violated := ctx.StepFailure.Kind == model.FailurePermission
	if frame.Attempts >= frame.Budget || ctx.StepFailure.Kind == model.FailureQuota || ctx.StepFailure.Kind == model.FailureModel || violated {
		if violated {
			// Kept: the run fails on the write, never on the budget.
		} else if frame.LastAttemptCrashed && frame.LastCrashPrefix != "" {
			ctx.StepFailure = model.CrashFailure(ctx.Crashes.FindPrefix(frame.LastCrashPrefix))
		} else {
			ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		}
		failFrame(ctx, frame, owningPrefix)
		flushState(ctx)
		emitReplayTerminalEnd(ctx, checkStep, owningPrefix, false)
		return true
	}

	emitAudit(ctx, audit.Event{
		Timestamp: formatAuditTimestamp(time.Now()), Prefix: owningPrefix, Type: audit.EventRepairAttemptStart,
		Data: map[string]any{"attempt": frame.Attempts + 1, "form": frame.Form, "target": frame.Target},
	})
	armRerunReplay(ctx, frame)
	return false
}

// ToleratedFailure reports whether a failed outcome for step is one its own
// continue_on_failure or warn_on_failure lets the enclosing scope advance
// past; a quota failure never is. The sequencers use it to close the step's
// repair frame (if any) and record the step as completed instead of stopping.
func ToleratedFailure(ctx *model.ExecutionContext, step *model.Step, outcome StepOutcome) bool {
	return outcome == OutcomeFailed && !isBlockingOutcome(ctx, step, outcome)
}

// ClearToleratedFailure clears a tolerated step's failure evidence and repair
// frame before sequencing advances. A replayed intermediate step must keep
// the owning check's open frame and evidence for the remaining repair cycle.
// It reports whether flow control tolerates the step's outcome.
func ClearToleratedFailure(ctx *model.ExecutionContext, step *model.Step, outcome StepOutcome) bool {
	if !ToleratedFailure(ctx, step, outcome) {
		return false
	}
	if frame := ctx.RepairFrame; frame != nil && frame.Phase == model.RepairPhaseReplaying && frame.CheckID != step.ID {
		return true
	}
	ctx.RepairFrame = nil
	ctx.LastFailure = nil
	ctx.ClearInheritedFailure()
	return true
}
