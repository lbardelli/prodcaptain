package exec

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
)

// DispatchStep routes a step to the correct executor based on its type.
func DispatchStep(
	step *model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	glob GlobExpander,
	log Logger,
) (StepOutcome, error) {
	if ctx.Halt.StopReached() {
		// The --until leaf has completed (change E3): no further step starts.
		// The step ends aborted, so resume starts it.
		return OutcomeAborted, nil
	}
	if ctx.Interrupted() {
		return OutcomeAborted, nil
	}
	outcome, err := runClassified(ctx, func() (StepOutcome, error) {
		outcome, err := dispatchStep(step, ctx, runner, glob, log)
		if errors.Is(err, ErrRunInterrupted) {
			// The run was told to stop while this step ran. The step stays
			// incomplete, so resume re-runs it.
			return OutcomeAborted, nil
		}
		return outcome, err
	})
	if err == nil && isLeafStep(step) && !isBlockingOutcome(ctx, step, outcome) {
		ctx.Halt.LeafCompleted(StepIDPath(ctx, step))
	}
	if err == nil && isLeafStep(step) && outcome == OutcomeSuccess {
		ctx.Halt.LeafSucceeded(StepIDPath(ctx, step))
	}
	return outcome, err
}

func isLeafStep(step *model.Step) bool {
	return step.Loop == nil && len(step.Steps) == 0 && step.Workflow == ""
}

// markSkippedLeaf counts a skipped --until leaf as reached (change E3), as a
// skipped top-level --until step stops the run.
func markSkippedLeaf(ctx *model.ExecutionContext, step *model.Step) {
	if isLeafStep(step) {
		ctx.Halt.LeafCompleted(StepIDPath(ctx, step))
	}
}

// groupPosition is the member a group is at, and whether it completed. A
// group shares its parent's context, so it saves its position as the nested
// entry its parent records for it, the shape a sub-workflow saves for its
// child step. Resume then starts the group at that member, and never runs a
// completed member again (J5.3).
type groupPosition struct {
	member    *model.Step
	completed bool
}

func (p *groupPosition) at(member *model.Step, completed bool) {
	p.member, p.completed = member, completed
}

// trackGroupPosition wraps ctx.FlushState so every flush while the group runs
// saves the group's member position above the member's own nested position.
// The returned restore puts the flush back and leaves the final position on
// ctx.LastSubWorkflowChild for the parent to save.
func trackGroupPosition(ctx *model.ExecutionContext) (*groupPosition, func()) {
	pos := &groupPosition{}
	outerFlush := ctx.FlushState
	ctx.FlushState = func() {
		inner := ctx.LastSubWorkflowChild
		ctx.LastSubWorkflowChild = newIterationBodyEntry(ctx, pos.member, pos.completed, inner)
		if outerFlush != nil {
			outerFlush()
		}
		ctx.LastSubWorkflowChild = inner
	}
	return pos, func() {
		ctx.FlushState = outerFlush
		ctx.LastSubWorkflowChild = newIterationBodyEntry(ctx, pos.member, pos.completed, ctx.LastSubWorkflowChild)
	}
}

// resumeGroupAt consumes a saved group position and returns the member to
// start at, or allDone when every member had completed. A group with an
// active repair frame restarts from its first member, as repair expects.
func resumeGroupAt(ctx *model.ExecutionContext, steps []model.Step) (startID string, allDone bool) {
	saved := ctx.ResumeChildState
	if saved == nil || !slices.ContainsFunc(steps, func(s model.Step) bool { return s.ID == saved.StepID }) {
		return "", false
	}
	ctx.ResumeChildState = nil
	if ctx.RepairFrame != nil {
		return "", false
	}
	resolved, err := model.ResolveResumeStep(steps, saved.StepID, saved.Completed, nil)
	if err != nil {
		return "", false
	}
	ctx.RestorePreviousStep(saved.PreviousStep)
	if resolved.AllDone {
		return "", true
	}
	if resolved.StepID == saved.StepID {
		// The member itself resumes: hand it its own nested position. A loop
		// reads its iteration from the entry itself.
		if saved.Iteration != nil {
			ctx.ResumeChildState = saved
		} else {
			ctx.ResumeChildState = saved.Child
		}
	}
	return resolved.StepID, false
}

func runClassified(ctx *model.ExecutionContext, run func() (StepOutcome, error)) (StepOutcome, error) {
	ctx.StepFailure = model.StepFailure{}
	outcome, err := run()
	if outcome == OutcomeFailed || outcome == OutcomeExhausted || err != nil {
		if ctx.StepFailure.Kind == "" {
			ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		}
	} else {
		ctx.StepFailure = model.StepFailure{}
	}
	return outcome, err
}

func RunClassified(ctx *model.ExecutionContext, run func() (StepOutcome, error)) (StepOutcome, error) {
	return runClassified(ctx, run)
}

func dispatchStep(step *model.Step, ctx *model.ExecutionContext, runner ProcessRunner, glob GlobExpander, log Logger) (StepOutcome, error) {
	if step.Loop != nil && len(step.Steps) > 0 {
		result, err := ExecuteLoopStep(step, ctx, runner, glob, log, LoopExecuteOptions{})
		if err != nil {
			return OutcomeFailed, err
		}
		return mapLoopOutcome(step, result.Outcome), nil
	}

	if step.Workflow != "" {
		return ExecuteSubWorkflowStep(step, ctx, runner, glob, log)
	}

	if len(step.Steps) > 0 {
		return executeGroupStep(step, step.Steps, ctx, runner, glob, log)
	}

	if step.Builtin != "" {
		if ctx.PrepareStepHook != nil {
			ctx.PrepareStepHook(false)
		}
		return ExecuteBuiltinStep(step, ctx, log)
	}

	if step.Command != "" {
		if ctx.PrepareStepHook != nil {
			ctx.PrepareStepHook(step.Mode == model.ModeInteractive)
		}
		return ExecuteCheckStep(step, ctx, runner, log)
	}

	if step.Script != "" {
		if ctx.PrepareStepHook != nil {
			ctx.PrepareStepHook(false)
		}
		return ExecuteCheckStep(step, ctx, runner, log)
	}

	if step.Mode == model.ModeUI {
		if ctx.PrepareStepHook != nil {
			ctx.PrepareStepHook(false)
		}
		return ExecuteUIStep(step, ctx, log)
	}

	if step.Agent != "" || step.Prompt != "" {
		if ctx.PrepareStepHook != nil {
			invocationContext := ResolveAgentInvocationContext(step, ctx)
			ctx.PrepareStepHook(!invocationContext.IsHeadless())
		}
		return ExecuteAgentStep(step, ctx, runner, log)
	}

	return OutcomeFailed, nil
}

// MapLoopOutcomeForRunner maps loop outcomes for the runner's step dispatch.
func MapLoopOutcomeForRunner(step *model.Step, outcome StepOutcome) StepOutcome {
	return mapLoopOutcome(step, outcome)
}

func mapLoopOutcome(step *model.Step, outcome StepOutcome) StepOutcome {
	if outcome == OutcomeSuccess {
		return OutcomeSuccess
	}
	if outcome == OutcomeExhausted && !hasBreakCondition(step.Steps) {
		return OutcomeSuccess
	}
	if outcome == OutcomeAborted {
		return OutcomeAborted
	}
	return OutcomeFailed
}

func hasBreakCondition(steps []model.Step) bool {
	for i := range steps {
		if steps[i].BreakIf != "" || hasBreakCondition(steps[i].Steps) {
			return true
		}
	}
	return false
}

//nolint:funlen // The group sequencer keeps its flow-control branches together.
func executeGroupStep(
	step *model.Step,
	steps []model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	glob GlobExpander,
	log Logger,
) (StepOutcome, error) {
	prefix := audit.BuildPrefix(nestingToAudit(ctx), step.ID)
	startTime := time.Now()
	emitStepStart(ctx, prefix, startTime, nil)
	originalNestingPath := ctx.NestingPath
	childNestingPath := make([]model.NestingSegment, len(originalNestingPath)+1)
	copy(childNestingPath, originalNestingPath)
	childNestingPath[len(originalNestingPath)] = model.NestingSegment{StepID: step.ID}
	ctx.NestingPath = childNestingPath
	defer func() { ctx.NestingPath = originalNestingPath }()
	// Groups share the parent context (no child ExecutionContext is created),
	// so a check inside the group must not see an agent that ran after the
	// group in a sibling scope, and a check after the group must not see an
	// agent that only ran inside it.
	originalLastAgentExecution := ctx.LastAgentExecution
	defer func() { ctx.LastAgentExecution = originalLastAgentExecution }()
	startID, allDone := resumeGroupAt(ctx, steps)
	if allDone {
		ctx.NestingPath = originalNestingPath
		emitStepEnd(ctx, prefix, startTime, string(OutcomeSuccess), nil, step)
		return OutcomeSuccess, nil
	}
	pos, restoreFlush := trackGroupPosition(ctx)
	defer restoreFlush()
	basePath := childNestingPath
	if err := PrimeReplayResume(ctx, basePath); err != nil {
		ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		ctx.NestingPath = originalNestingPath
		emitStepEnd(ctx, prefix, startTime, string(OutcomeFailed), map[string]any{"error": err.Error()}, step)
		return OutcomeFailed, err
	}
	reached := startID == ""
	for i := 0; i < len(steps); i++ {
		if !reached {
			if steps[i].ID != startID {
				continue
			}
			reached = true
		}
		if ctx.Halt.StopReached() {
			// The --until leaf has completed (change E3): this member does not
			// start, and its skip_if is not evaluated. Resume starts it.
			pos.at(&steps[i], false)
			ctx.NestingPath = originalNestingPath
			emitStepEnd(ctx, prefix, startTime, string(OutcomeAborted), nil, step)
			return OutcomeAborted, nil
		}
		// Members honour skip_if exactly as loop bodies and sub-workflow steps do.
		skip, skipErr := ShouldSkipStep(steps[i].SkipIf, ctx, steps[i].ID)
		if skipErr != nil {
			ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
			RecordPreStartFailure(ctx, &steps[i], audit.BuildPrefix(nestingToAudit(ctx), steps[i].ID), skipErr)
			err := fmt.Errorf("step %q skip_if evaluation failed: %w", steps[i].ID, skipErr)
			ctx.NestingPath = originalNestingPath
			emitStepEnd(ctx, prefix, startTime, string(OutcomeFailed), map[string]any{"error": err.Error()}, step)
			return OutcomeFailed, err
		}
		if skip {
			emitSkippedChildStep(ctx, &steps[i])
			recordPreviousStep(ctx, &steps[i], OutcomeSkipped)
			markSkippedLeaf(ctx, &steps[i])
			pos.at(&steps[i], true)
			flushState(ctx)
			continue
		}
		pos.at(&steps[i], false)
		// The member's own nested position, if it has one, is written here.
		ctx.LastSubWorkflowChild = nil
		outcome, err := DispatchStep(&steps[i], ctx, runner, glob, log)
		if err != nil {
			if ctx.StepFailure.Kind == "" {
				ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
			}
			ctx.NestingPath = originalNestingPath
			emitStepEnd(ctx, prefix, startTime, string(OutcomeFailed), map[string]any{"error": err.Error()}, step)
			return OutcomeFailed, err
		}

		rw, absorbed := AfterStepDispatch(ctx, steps, i, basePath, outcome)
		if rw.Stopped {
			ctx.NestingPath = originalNestingPath
			emitStepEnd(ctx, prefix, startTime, string(OutcomeFailed), nil, step)
			return OutcomeFailed, nil
		}
		if rw.Rewound {
			i = rw.NextIndex - 1
			continue
		}
		if absorbed {
			ctx.StepFailure = model.StepFailure{}
			continue
		}

		if outcome == OutcomeAborted {
			ctx.NestingPath = originalNestingPath
			emitStepEnd(ctx, prefix, startTime, string(OutcomeAborted), nil, step)
			return OutcomeAborted, nil
		}
		ClearToleratedFailure(ctx, &steps[i], outcome)
		recordPreviousStep(ctx, &steps[i], outcome)
		if isBlockingOutcome(ctx, &steps[i], outcome) {
			ctx.NestingPath = originalNestingPath
			emitStepEnd(ctx, prefix, startTime, string(OutcomeFailed), nil, step)
			return OutcomeFailed, nil
		}
		pos.at(&steps[i], true)
		flushState(ctx)
		ctx.StepFailure = model.StepFailure{}
	}
	ctx.NestingPath = originalNestingPath
	emitStepEnd(ctx, prefix, startTime, string(OutcomeSuccess), nil, step)
	return OutcomeSuccess, nil
}
