package exec

import (
	"fmt"
	"maps"
	"strconv"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/flowctl"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/textfmt"
)

// LoopExecuteOptions controls loop execution behavior.
type LoopExecuteOptions struct {
	ResumeFromIteration int
}

// ExecuteLoopStep executes a step with a loop configuration.
func ExecuteLoopStep(
	step *model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	glob GlobExpander,
	log Logger,
	opts LoopExecuteOptions,
) (LoopResult, error) {
	if step.Loop == nil || len(step.Steps) == 0 {
		return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, nil
	}

	loop := step.Loop

	// Every loop declares a literal max, its fixed ceiling (P17).
	if loop.Max == nil {
		err := fmt.Errorf("loop %q has no \"max\"", step.ID)
		RecordPreStartFailure(ctx, step, audit.BuildPrefix(nestingToAudit(ctx), step.ID), err)
		return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, err
	}
	ceiling := *loop.Max

	if loop.Over != "" && loop.As != "" {
		return executeForEachLoop(step, loop.Over, loop.As, loop.AsIndex, ceiling, step.Steps, ctx, runner, glob, log, opts, loop.RequireMatches)
	}

	maxIter := ceiling
	if loop.MaxParam != "" {
		budget, err := resolveMaxParam(loop.MaxParam, ctx)
		if err == nil && budget > ceiling {
			err = fmt.Errorf("loop max_param %q value %d is above the loop's max %d", loop.MaxParam, budget, ceiling)
		}
		if err != nil {
			RecordPreStartFailure(ctx, step, audit.BuildPrefix(nestingToAudit(ctx), step.ID), err)
			return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, err
		}
		maxIter = budget
	}
	return executeCountedLoop(step, maxIter, loop.AsIndex, step.Steps, ctx, runner, glob, log, opts)
}

// resolveMaxParam resolves a loop's "max_param" against the workflow's
// params, which are only known at execution time (unlike a literal "max",
// params can vary per sub-workflow invocation).
func resolveMaxParam(paramName string, ctx *model.ExecutionContext) (int, error) {
	value, ok := ctx.Params[paramName]
	if !ok {
		return 0, fmt.Errorf("loop max_param %q is not a known workflow parameter", paramName)
	}
	maxIter, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("loop max_param %q value %q is not an integer: %w", paramName, value, err)
	}
	if maxIter <= 0 {
		return 0, fmt.Errorf("loop max_param %q value %q must be a positive integer", paramName, value)
	}
	return maxIter, nil
}

func executeCountedLoop(
	step *model.Step,
	maxIter int,
	asIndex string,
	steps []model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	glob GlobExpander,
	log Logger,
	opts LoopExecuteOptions,
) (LoopResult, error) {
	stepID := step.ID
	prefix := audit.BuildPrefix(nestingToAudit(ctx), stepID)
	startTime := time.Now()

	resumeIter, resumeBody, _, resumed := consumeLoopResume(ctx, stepID)
	if resumed && resumeIter >= maxIter && hasBreakCondition(steps) {
		resumeIter = 0
		resumeBody = nil
		opts.ResumeFromIteration = 0
	}
	if resumeIter > opts.ResumeFromIteration {
		opts.ResumeFromIteration = resumeIter
	}

	emitStepStart(ctx, prefix, startTime, map[string]any{
		"loop_type": "counted",
		"max":       maxIter,
	})

	startIter := opts.ResumeFromIteration
	lastIter := startIter
	completed := 0
	if startIter >= maxIter {
		if resumed {
			flushAndKeepLoopIterationProgress(ctx, stepID, startIter, maxIter, false)
		}
		emitLoopEnd(ctx, prefix, startTime, step, completed, false, "exhausted")
		return LoopResult{Outcome: OutcomeExhausted, LastIteration: maxIter - 1}, nil
	}

	for i := startIter; i < maxIter; i++ {
		lastIter = i
		var loopVar map[string]string
		if asIndex != "" {
			loopVar = map[string]string{asIndex: strconv.Itoa(i)}
		}
		recordLoopIterationProgress(ctx, stepID, i, maxIter, loopVar, false)
		iterCtx := model.NewLoopIterationContext(ctx, model.LoopIterationOptions{
			StepID:    stepID,
			Iteration: i,
			LoopVar:   loopVar,
			Budget:    maxIter,
		})
		if i == resumeIter && resumeBody != nil {
			iterCtx.ResumeChildState = resumeBody
			resumeBody = nil
		}

		result, err := executeIterationWithAudit(steps, iterCtx, runner, glob, log)
		ctx.StepFailure = iterCtx.StepFailure
		if err != nil {
			emitLoopEnd(ctx, prefix, startTime, step, completed, false, "failed")
			return LoopResult{Outcome: OutcomeFailed, LastIteration: i}, err
		}
		completed++

		if result.aborted {
			emitLoopEnd(ctx, prefix, startTime, step, completed, false, "aborted")
			return LoopResult{Outcome: OutcomeAborted, LastIteration: i}, nil
		}
		if result.failed {
			mergeContinuingFailureCaptures(step, ctx, iterCtx)
			emitLoopEnd(ctx, prefix, startTime, step, completed, false, "failed")
			return LoopResult{Outcome: OutcomeFailed, LastIteration: i}, nil
		}
		mergeIterationCaptures(ctx, iterCtx)
		flushAndKeepLoopIterationProgress(ctx, stepID, i+1, maxIter, false)
		if result.breakTriggered {
			emitLoopEnd(ctx, prefix, startTime, step, completed, true, "success")
			return LoopResult{Outcome: OutcomeSuccess, LastIteration: i}, nil
		}
	}

	emitLoopEnd(ctx, prefix, startTime, step, completed, false, "exhausted")
	return LoopResult{Outcome: OutcomeExhausted, LastIteration: lastIter}, nil
}

func executeForEachLoop(
	step *model.Step,
	overPattern, asVar, asIndex string,
	ceiling int,
	steps []model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	globExp GlobExpander,
	log Logger,
	opts LoopExecuteOptions,
	requireMatches *bool,
) (LoopResult, error) {
	pattern, err := textfmt.InterpolateTyped(overPattern, ctx.Params, ctx.CapturedVariables, ctx.BuiltinVarsForStep(step.ID))
	if err != nil {
		RecordPreStartFailure(ctx, step, audit.BuildPrefix(nestingToAudit(ctx), step.ID), err)
		return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, err
	}

	matches, err := globExp.Expand(pattern)
	if err != nil {
		RecordPreStartFailure(ctx, step, audit.BuildPrefix(nestingToAudit(ctx), step.ID), err)
		return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, err
	}

	if len(matches) > ceiling {
		err := fmt.Errorf("for-each loop %q matched %d files, above its max %d", step.ID, len(matches), ceiling)
		RecordPreStartFailure(ctx, step, audit.BuildPrefix(nestingToAudit(ctx), step.ID), err)
		return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, err
	}

	prefix := audit.BuildPrefix(nestingToAudit(ctx), step.ID)
	startTime := time.Now()

	savedPosition := ctx.ResumeChildState
	resumeIter, resumeBody, recordedLoopVar, resumed := consumeLoopResume(ctx, step.ID)
	if resumed && ctx.Halt.ResolveResumedLoop(StepIDPath(ctx, step), forEachResumeReach(matches, resumeIter, resumeBody, recordedLoopVar, asVar, asIndex)) {
		// The nested --until leaf is passed under the current matches: start
		// nothing and keep the saved position, so a later resume continues it.
		ctx.LastSubWorkflowChild = savedPosition
		return LoopResult{Outcome: OutcomeAborted, LastIteration: -1}, nil
	}
	if resumeIter > opts.ResumeFromIteration {
		opts.ResumeFromIteration = resumeIter
	}

	emitStepStart(ctx, prefix, startTime, map[string]any{
		"loop_type":        "for-each",
		"glob_pattern":     pattern,
		"resolved_matches": matches,
	})

	if len(matches) == 0 {
		if requireMatches != nil && *requireMatches {
			log.Errorf("prodcaptain: for-each loop %q matched 0 files for pattern: %s\n", step.ID, pattern)
			emitLoopEnd(ctx, prefix, startTime, step, 0, false, "failed")
			return LoopResult{Outcome: OutcomeFailed, LastIteration: -1}, nil
		}
		emitLoopEnd(ctx, prefix, startTime, step, 0, false, "success")
		return LoopResult{Outcome: OutcomeSuccess, LastIteration: -1}, nil
	}

	startIter := opts.ResumeFromIteration
	completed := 0
	if startIter >= len(matches) {
		if resumed {
			flushAndKeepLoopIterationProgress(ctx, step.ID, startIter, len(matches), false)
		}
		emitLoopEnd(ctx, prefix, startTime, step, completed, false, "success")
		return LoopResult{Outcome: OutcomeSuccess, LastIteration: len(matches) - 1}, nil
	}

	for i := startIter; i < len(matches); i++ {
		loopVar := forEachLoopVar(matches, i, asVar, asIndex)
		recordLoopIterationProgress(ctx, step.ID, i, len(matches), loopVar, false)
		iterCtx := model.NewLoopIterationContext(ctx, model.LoopIterationOptions{
			StepID:    step.ID,
			Iteration: i,
			LoopVar:   loopVar,
			Budget:    len(matches),
		})
		if i == resumeIter && resumeBody != nil {
			attachForEachResume(iterCtx, resumeBody, recordedLoopVar, loopVar, step.ID, i, log)
			resumeBody = nil
		}

		result, err := executeIterationWithAudit(steps, iterCtx, runner, globExp, log)
		ctx.StepFailure = iterCtx.StepFailure
		if err != nil {
			emitLoopEnd(ctx, prefix, startTime, step, completed, false, "failed")
			return LoopResult{Outcome: OutcomeFailed, LastIteration: i}, err
		}
		completed++

		if result.aborted {
			emitLoopEnd(ctx, prefix, startTime, step, completed, false, "aborted")
			return LoopResult{Outcome: OutcomeAborted, LastIteration: i}, nil
		}
		if result.failed {
			mergeContinuingFailureCaptures(step, ctx, iterCtx)
			emitLoopEnd(ctx, prefix, startTime, step, completed, false, "failed")
			return LoopResult{Outcome: OutcomeFailed, LastIteration: i}, nil
		}
		mergeIterationCaptures(ctx, iterCtx)
		flushAndKeepLoopIterationProgress(ctx, step.ID, i+1, len(matches), false)
		if result.breakTriggered {
			emitLoopEnd(ctx, prefix, startTime, step, completed, true, "success")
			return LoopResult{Outcome: OutcomeSuccess, LastIteration: i}, nil
		}
	}

	emitLoopEnd(ctx, prefix, startTime, step, completed, false, "success")
	return LoopResult{Outcome: OutcomeSuccess, LastIteration: len(matches) - 1}, nil
}

func forEachLoopVar(matches []string, i int, asVar, asIndex string) map[string]string {
	loopVar := map[string]string{asVar: matches[i]}
	if asIndex != "" {
		loopVar[asIndex] = strconv.Itoa(i)
	}
	return loopVar
}

// forEachResumeReach says what the current matches leave of the iteration a
// resumed for-each loop saved: it is gone, it restarts because its file
// changed (as attachForEachResume decides), a later iteration follows it, or
// it simply continues as the loop's last.
func forEachResumeReach(matches []string, resumeIter int, resumeBody *model.NestedStepState, recordedLoopVar map[string]string, asVar, asIndex string) model.LoopReach {
	switch {
	case resumeIter >= len(matches):
		return model.LoopReachGone
	case resumeIter+1 < len(matches):
		return model.LoopReachMore
	case resumeBody != nil && len(recordedLoopVar) > 0 && !maps.Equal(recordedLoopVar, forEachLoopVar(matches, resumeIter, asVar, asIndex)):
		return model.LoopReachMore
	default:
		return model.LoopReachSame
	}
}

func attachForEachResume(iterCtx *model.ExecutionContext, resumeBody *model.NestedStepState, recordedLoopVar, loopVar map[string]string, stepID string, iteration int, log Logger) {
	if len(recordedLoopVar) == 0 || maps.Equal(recordedLoopVar, loopVar) {
		iterCtx.ResumeChildState = resumeBody
		return
	}
	log.Errorf("prodcaptain: for-each loop %q iteration %d changed from %v to %v; restarting iteration\n", stepID, iteration, recordedLoopVar, loopVar)
}

// recordLoopIterationProgress stores the loop step's current iteration index
// on ctx.LastSubWorkflowChild using the loop step's own ID. The merge branch
// in recordChildProgress (triggered when the stored StepID matches childStepID)
// and the top-level branch in writeStepState both recognise this and promote
// Iteration onto the correct entry in the state chain.
func recordLoopIterationProgress(ctx *model.ExecutionContext, loopStepID string, iteration, budget int, loopVar map[string]string, loopCompleted bool) {
	entry := newLoopStepMarker(ctx, loopStepID, iteration, &budget, loopVar, nil)
	entry.Completed = loopCompleted
	ctx.LastSubWorkflowChild = entry
}

func flushAndKeepLoopIterationProgress(ctx *model.ExecutionContext, loopStepID string, iteration, budget int, loopCompleted bool) {
	recordLoopIterationProgress(ctx, loopStepID, iteration, budget, nil, loopCompleted)
	flushLoopState(ctx)
	recordLoopIterationProgress(ctx, loopStepID, iteration, budget, nil, loopCompleted)
}

// newLoopStepMarker builds a NestedStepState whose StepID is the loop step,
// whose Iteration points to iteration and whose Budget is the loop's
// iteration count. Session-scope fields are copied
// from src (the loop-driving context). Child is attached as provided.
func newLoopStepMarker(src *model.ExecutionContext, loopStepID string, iteration int, budget *int, loopVar map[string]string, child *model.NestedStepState) *model.NestedStepState {
	iter := iteration
	return &model.NestedStepState{
		StepID:            loopStepID,
		SessionIDs:        copyMap(src.SessionIDs),
		SessionProfiles:   copyMap(src.SessionProfiles),
		CapturedVariables: copyMap(src.CapturedVariables),
		LastSessionStepID: src.LastSessionStepID,
		Iteration:         &iter,
		LoopVar:           maps.Clone(loopVar),
		Budget:            copyIntPtr(budget),
		Child:             child,
	}
}

// mergeIterationCaptures publishes a finished iteration's captures to the
// loop's scope. Failed iterations publish captures only if the loop itself
// continues on failure; otherwise they stay in the persisted body state for
// resume and are dropped when a changed item restarts the iteration.
func mergeIterationCaptures(parent, iterCtx *model.ExecutionContext) {
	for k, v := range iterCtx.CapturedVariables {
		parent.CapturedVariables[k] = v
	}
}

func mergeContinuingFailureCaptures(step *model.Step, parent, iterCtx *model.ExecutionContext) {
	if step.ContinueOnFailure {
		// The caller advances past this loop, so publish the failed
		// iteration's captures for downstream diagnostics and gates.
		mergeIterationCaptures(parent, iterCtx)
	}
}

// OwnLoopEntry reports whether deeper is step's own loop entry: the entry a
// loop step writes for itself, with its iteration, into the context it runs
// in. Only that entry merges into the entry recorded for step. Any other
// deeper entry is a level of its own, even when its step shares step's ID (a
// group, loop body or sub-workflow may hold a loop with its own ID): merging
// it would drop a level of the saved position, and resume and a nested
// --until would read the wrong step (J5.3, #94).
func OwnLoopEntry(step *model.Step, deeper *model.NestedStepState) bool {
	return step != nil && step.Loop != nil && deeper != nil && deeper.StepID == step.ID && deeper.Iteration != nil
}

// newIterationBodyEntry builds a NestedStepState for the body step currently
// executing inside a loop iteration, or for a group's current member. If
// deeperChild is the body step's own loop entry (OwnLoopEntry), its
// Iteration/Child are promoted; otherwise deeperChild is attached as Child.
func newIterationBodyEntry(iterCtx *model.ExecutionContext, body *model.Step, bodyCompleted bool, deeperChild *model.NestedStepState) *model.NestedStepState {
	if body == nil {
		return deeperChild
	}
	entry := &model.NestedStepState{
		StepID:            body.ID,
		SessionIDs:        copyMap(iterCtx.SessionIDs),
		SessionProfiles:   copyMap(iterCtx.SessionProfiles),
		CapturedVariables: copyMap(iterCtx.CapturedVariables),
		LastSessionStepID: iterCtx.LastSessionStepID,
		Completed:         bodyCompleted,
		LastAgent:         iterCtx.LastAgentRef(),
		PreviousStep:      iterCtx.PreviousStep,
		Repair:            iterCtx.RepairFrame,
	}
	if OwnLoopEntry(body, deeperChild) {
		entry.Iteration = deeperChild.Iteration
		entry.LoopVar = deeperChild.LoopVar
		entry.Budget = deeperChild.Budget
		entry.Child = deeperChild.Child
	} else {
		entry.Child = deeperChild
	}
	return entry
}

// flushLoopState propagates ctx.LastSubWorkflowChild up through the context
// chain via recordChildProgress at each level, then triggers a state.json write
// through the inherited FlushState callback. Walking up is necessary because
// mid-loop flushes happen inside a DispatchStep call, before the enclosing
// sub-workflow's post-step recordChildProgress refreshes the chain.
func flushLoopState(ctx *model.ExecutionContext) {
	cur := ctx
	for cur.ParentContext != nil {
		if cur.ParentContext.ParentContext == nil {
			// The runner writes the top-level step wrapper. Propagate only the
			// state beneath that step or the wrapper will be persisted twice.
			cur.ParentContext.LastSubWorkflowChild = cur.LastSubWorkflowChild
			cur.LastSubWorkflowChild = nil
			break
		}
		if len(cur.NestingPath) == 0 {
			break
		}
		seg := cur.NestingPath[len(cur.NestingPath)-1]
		if seg.StepID == "" {
			break
		}
		// The entry is for the container cur runs in, and the deeper entry is a
		// loop running inside it, never the container's own: no merge.
		recordChildProgress(cur, &model.Step{ID: seg.StepID}, false)
		cur = cur.ParentContext
	}
	if ctx.FlushState != nil {
		ctx.FlushState()
	}
}

// consumeLoopResume checks if the context carries resume state for this loop
// step and, if so, extracts the iteration index plus any deeper body-step
// resume chain, then clears the pointer.
func consumeLoopResume(ctx *model.ExecutionContext, loopStepID string) (iteration int, body *model.NestedStepState, loopVar map[string]string, resumed bool) {
	if ctx.ResumeChildState == nil || ctx.ResumeChildState.StepID != loopStepID || ctx.ResumeChildState.Iteration == nil {
		return 0, nil, nil, false
	}
	iteration = *ctx.ResumeChildState.Iteration
	body = ctx.ResumeChildState.Child
	loopVar = ctx.ResumeChildState.LoopVar
	ctx.ResumeChildState = nil
	return iteration, body, loopVar, true
}

func emitLoopEnd(ctx *model.ExecutionContext, prefix string, startTime time.Time, step *model.Step, completed int, breakTriggered bool, outcome string) {
	emitStepEnd(ctx, prefix, startTime, outcome, map[string]any{
		"iterations_completed": completed,
		"break_triggered":      breakTriggered,
	}, step)
}

type iterationResult struct {
	breakTriggered bool
	failed         bool
	aborted        bool
}

func executeIterationWithAudit(
	steps []model.Step,
	iterCtx *model.ExecutionContext,
	runner ProcessRunner,
	glob GlobExpander,
	log Logger,
) (iterationResult, error) {
	nestingPath := iterCtx.NestingPath
	lastSeg := nestingPath[len(nestingPath)-1]
	if lastSeg.Iteration == nil {
		return executeIterationBody(steps, iterCtx, runner, glob, log)
	}

	parentPath := nestingToAudit(iterCtx)
	prefix := audit.BuildPrefix(
		parentPath[:len(parentPath)-1],
		fmt.Sprintf("%s:%d", lastSeg.StepID, *lastSeg.Iteration),
	)

	iterStart := time.Now()
	iteration := *lastSeg.Iteration

	startData := map[string]any{
		"iteration": iteration,
		"context":   contextSnapshot(iterCtx),
	}
	if lastSeg.LoopVar != nil {
		loopVarCopy := make(map[string]any)
		for k, v := range lastSeg.LoopVar {
			loopVarCopy[k] = v
		}
		startData["loop_var"] = loopVarCopy
	}

	emitAudit(iterCtx, audit.Event{
		Timestamp: formatAuditTimestamp(iterStart),
		Prefix:    prefix,
		Type:      audit.EventIterationStart,
		Data:      startData,
	})

	result, err := executeIterationBody(steps, iterCtx, runner, glob, log)

	outcome := "success"
	if result.aborted {
		outcome = "aborted"
	} else if result.failed {
		outcome = "failed"
	}
	endData := map[string]any{"iteration": iteration, "outcome": outcome, "duration_ms": time.Since(iterStart).Milliseconds()}
	addStepFailureAuditData(iterCtx, nil, outcome, endData)
	endData["identity"] = executionIdentity(iterCtx.ParentContext, &model.Step{ID: lastSeg.StepID, Loop: &model.Loop{}, Steps: []model.Step{{ID: "iteration"}}}, "iteration", iteration, false, "", "")

	emitAudit(iterCtx, audit.Event{
		Timestamp: formatAuditTimestamp(time.Now()),
		Prefix:    prefix,
		Type:      audit.EventIterationEnd,
		Data:      endData,
	})

	return result, err
}

//nolint:gocognit // Resume, skip, replay, and blocking paths share the body sequencer.
func executeIterationBody(
	steps []model.Step,
	iterCtx *model.ExecutionContext,
	runner ProcessRunner,
	glob GlobExpander,
	log Logger,
) (iterationResult, error) {
	loopStepID, iteration := loopSegmentOf(iterCtx)

	resumeBody, resolvedStartID, err := resolveIterationResume(iterCtx, steps)
	if err != nil {
		iterCtx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		return iterationResult{failed: true}, err
	}
	if resumeBody != nil && resolvedStartID == "" {
		// All body steps completed on the previous run; nothing to run. Keep
		// the iteration's captures and sessions, so the loop publishes them.
		restorePersistedSessions(iterCtx, resumeBody)
		iterCtx.RestorePreviousStep(resumeBody.PreviousStep)
		return iterationResult{}, nil
	}
	reached := resolvedStartID == ""

	setBody, restoreFlush := installIterationFlush(iterCtx, loopStepID, iteration)
	defer restoreFlush()

	basePath := iterCtx.NestingPath

	for i := 0; i < len(steps); i++ {
		if !reached {
			if steps[i].ID != resolvedStartID {
				continue
			}
			reached = true
			if resumeBody != nil {
				if err := resumeIterationBodyAt(iterCtx, resumeBody, basePath); err != nil {
					iterCtx.StepFailure = model.StepFailure{Kind: model.FailureStep}
					persistIterationFailState(iterCtx, loopStepID, iteration, &steps[i], false)
					return iterationResult{failed: true}, err
				}
			}
		}

		body := &steps[i]
		bodyStepID := body.ID
		if iterCtx.Halt.StopReached() {
			// The --until leaf has completed (change E3): this step does not
			// start, and its skip_if is not evaluated. Resume starts it.
			setBody(body, false)
			persistIterationFailState(iterCtx, loopStepID, iteration, body, false)
			return iterationResult{aborted: true}, nil
		}
		skip, skipErr := ShouldSkipStep(steps[i].SkipIf, iterCtx, bodyStepID)
		if skipErr != nil {
			iterCtx.StepFailure = model.StepFailure{Kind: model.FailureStep}
			RecordPreStartFailure(iterCtx, &steps[i], audit.BuildPrefix(nestingToAudit(iterCtx), bodyStepID), skipErr)
			iterCtx.PropagateFailure()
			persistIterationFailState(iterCtx, loopStepID, iteration, body, false)
			return iterationResult{failed: true}, fmt.Errorf("step %q skip_if evaluation failed: %w", bodyStepID, skipErr)
		}
		if skip {
			setBody(body, true)
			emitSkippedChildStep(iterCtx, &steps[i])
			recordPreviousStep(iterCtx, &steps[i], OutcomeSkipped)
			markSkippedLeaf(iterCtx, &steps[i])
			if iterCtx.FlushState != nil {
				iterCtx.FlushState()
			}
			continue
		}

		setBody(body, false)
		// The body step's own nested position, if it has one, is written
		// here, as a group member's is: an earlier body step's, such as a
		// finished inner loop's, would otherwise be saved below this step,
		// and the run's position would name a step it is not at.
		iterCtx.LastSubWorkflowChild = nil

		outcome, dispatchErr := DispatchStep(&steps[i], iterCtx, runner, glob, log)
		if dispatchErr != nil {
			if iterCtx.StepFailure.Kind == "" {
				iterCtx.StepFailure = model.StepFailure{Kind: model.FailureStep}
			}
			persistIterationFailState(iterCtx, loopStepID, iteration, body, false)
			iterCtx.PropagateFailure()
			return iterationResult{failed: true}, dispatchErr
		}

		rw, absorbed := AfterStepDispatch(iterCtx, steps, i, basePath, outcome)
		if rw.Stopped {
			iterCtx.PropagateFailure()
			persistIterationFailState(iterCtx, loopStepID, iteration, body, false)
			return iterationResult{failed: true}, nil
		}
		if rw.Rewound {
			i = rw.NextIndex - 1
			continue
		}
		if absorbed {
			continue
		}

		if result, done := finishIterationBodyStep(iterCtx, loopStepID, iteration, body, outcome, setBody); done {
			return result, nil
		}
	}
	if len(steps) > 0 && iterCtx.Halt.StopReached() {
		// The --until leaf completed in this iteration (change E3): the loop
		// stops here, before it counts the iteration toward its max, so it
		// never reports exhaustion. Resume finds every body step done.
		persistIterationFailState(iterCtx, loopStepID, iteration, &steps[len(steps)-1], true)
		return iterationResult{aborted: true}, nil
	}
	return iterationResult{}, nil
}

// finishIterationBodyStep applies the ordinary per-step handling for one
// loop-body step's outcome once repair/rewind bookkeeping has already ruled
// out a replay-failure absorption. done is true when the caller should
// return result immediately.
func finishIterationBodyStep(
	iterCtx *model.ExecutionContext,
	loopStepID string,
	iteration *int,
	step *model.Step,
	outcome StepOutcome,
	setBody func(body *model.Step, completed bool),
) (result iterationResult, done bool) {
	// A tolerated failure resumes at the next step, so it counts as completed
	// and its repair frame (if any) is done.
	bodyCompleted := (outcome != OutcomeFailed && outcome != OutcomeAborted) || ClearToleratedFailure(iterCtx, step, outcome)
	if outcome != OutcomeAborted {
		recordPreviousStep(iterCtx, step, outcome)
	}
	setBody(step, bodyCompleted)
	if bodyCompleted {
		flushState(iterCtx)
	}

	if outcome == OutcomeAborted {
		persistIterationFailState(iterCtx, loopStepID, iteration, step, bodyCompleted)
		return iterationResult{aborted: true}, true
	}

	// A quota failure, or a read-only step's write, stops the loop before its
	// break condition is read, so no break_if can end the loop as a success
	// past it (ADR-008, P7).
	if quotaFailure(iterCtx, step, outcome) || modelRefusal(iterCtx, outcome) || permissionFailure(iterCtx, outcome) {
		iterCtx.PropagateFailure()
		persistIterationFailState(iterCtx, loopStepID, iteration, step, bodyCompleted)
		return iterationResult{failed: true}, true
	}

	brk, err := flowctl.EvaluateBreakIf(step.BreakIf, string(outcome), conditionResolver(iterCtx, step.ID))
	if err != nil {
		RecordPreStartFailure(iterCtx, step, audit.BuildPrefix(nestingToAudit(iterCtx), step.ID), fmt.Errorf("break_if: %w", err))
		iterCtx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		iterCtx.PropagateFailure()
		persistIterationFailState(iterCtx, loopStepID, iteration, step, bodyCompleted)
		return iterationResult{failed: true}, true
	}
	if brk {
		return iterationResult{breakTriggered: true}, true
	}

	if isBlockingOutcome(iterCtx, step, outcome) {
		iterCtx.PropagateFailure()
		persistIterationFailState(iterCtx, loopStepID, iteration, step, bodyCompleted)
		return iterationResult{failed: true}, true
	}
	if outcome == OutcomeFailed {
		iterCtx.StepFailure = model.StepFailure{}
	}
	return iterationResult{}, false
}

// resolveIterationResume extracts any resume state from iterCtx and resolves
// which body step to re-enter at. Returns a non-nil resumeBody when resume
// state was present (even if all body steps were completed, in which case
// resolvedStartID is ""). Returns an error if the persisted body step is
// no longer present in the loop definition.
func resolveIterationResume(iterCtx *model.ExecutionContext, steps []model.Step) (*model.NestedStepState, string, error) {
	if iterCtx.ResumeChildState == nil {
		return nil, "", nil
	}
	resumeBody := iterCtx.ResumeChildState
	iterCtx.ResumeChildState = nil

	if resumeBody.StepID == "" {
		return resumeBody, "", nil
	}
	resolved, err := model.ResolveResumeStep(steps, resumeBody.StepID, resumeBody.Completed, resumeBody.Repair)
	if err != nil {
		return resumeBody, "", fmt.Errorf("resume body step not found in loop: %w", err)
	}
	if resolved.AllDone {
		return resumeBody, "", nil
	}
	return resumeBody, resolved.StepID, nil
}

// installIterationFlush overrides iterCtx.FlushState so mid-body-step flushes
// (triggered from within nested sub-workflows / loops) capture
// iterCtx.LastSubWorkflowChild under an enclosing loop-step marker before the
// root flush runs. The override is non-destructive: it builds a fresh chain
// from a read-only snapshot of the context tree, temporarily installs it on
// the outermost ancestor for the flush, then restores prior state.
//
// Returns (setBody, restoreFlush). setBody(body, completed) advances the
// body-step position the next flush will capture. restoreFlush should be
// deferred to reinstate the prior FlushState.
//
// Without this override, the root state.json write would see no iteration
// context and collapse the child chain. A destructive walk-up would break
// the subsequent recordChildProgress calls in executeChildSteps.
func installIterationFlush(
	iterCtx *model.ExecutionContext,
	loopStepID string,
	iteration *int,
) (setBody func(body *model.Step, completed bool), restoreFlush func()) {
	outerFlush := iterCtx.FlushState
	var body *model.Step
	var bodyCompleted bool
	setBody = func(step *model.Step, completed bool) {
		body = step
		bodyCompleted = completed
	}
	iterCtx.FlushState = func() {
		root, chain := buildIterationFlushChain(iterCtx, loopStepID, iteration, body, bodyCompleted)
		if root == nil || chain == nil {
			// Defensive: reached only when an ancestor context has empty
			// NestingPath or empty StepID, which should be unreachable under
			// normal workflow execution. Emit an error event so a resume
			// landing at the wrong position is debuggable rather than silent.
			emitAudit(iterCtx, audit.Event{
				Timestamp: formatAuditTimestamp(time.Now()),
				Type:      audit.EventError,
				Data: map[string]any{
					"error":      "iteration flush chain construction failed",
					"loopStepId": loopStepID,
					"bodyStepId": stepIDOf(body),
				},
			})
			if outerFlush != nil {
				outerFlush()
			}
			return
		}
		saved := root.LastSubWorkflowChild
		root.LastSubWorkflowChild = chain
		if outerFlush != nil {
			outerFlush()
		}
		root.LastSubWorkflowChild = saved
	}
	restoreFlush = func() { iterCtx.FlushState = outerFlush }
	return setBody, restoreFlush
}

// persistIterationFailState permanently updates iterCtx.ParentContext.LastSubWorkflowChild
// to reflect the current body-step position at the moment the iteration is
// exiting abnormally (failure or abort). Without this, the runner's post-step
// writeStepState would see only the iteration-boundary marker (set by
// recordLoopIterationProgress) and lose the body-step information needed for
// mid-iteration resume. Relies on the existing recordChildProgress merge
// branch to propagate this through any enclosing sub-workflow levels.
func persistIterationFailState(iterCtx *model.ExecutionContext, loopStepID string, iteration *int, body *model.Step, bodyCompleted bool) {
	parent := iterCtx.ParentContext
	if parent == nil || loopStepID == "" || iteration == nil {
		return
	}

	deep := iterCtx.LastSubWorkflowChild
	iterCtx.LastSubWorkflowChild = nil
	bodyEntry := newIterationBodyEntry(iterCtx, body, bodyCompleted, deep)
	parent.LastSubWorkflowChild = newLoopStepMarker(parent, loopStepID, *iteration, iterationBudget(iterCtx), iterationLoopVar(iterCtx), bodyEntry)
}

// loopSegmentOf returns the loop step ID and iteration index from the
// innermost iteration segment of iterCtx. Returns zero values if the
// innermost segment is not a loop iteration.
func loopSegmentOf(iterCtx *model.ExecutionContext) (loopStepID string, iteration *int) {
	if len(iterCtx.NestingPath) == 0 {
		return "", nil
	}
	seg := iterCtx.NestingPath[len(iterCtx.NestingPath)-1]
	if seg.Iteration == nil {
		return "", nil
	}
	iter := *seg.Iteration
	return seg.StepID, &iter
}

func iterationLoopVar(iterCtx *model.ExecutionContext) map[string]string {
	if len(iterCtx.NestingPath) == 0 {
		return nil
	}
	return iterCtx.NestingPath[len(iterCtx.NestingPath)-1].LoopVar
}

func iterationBudget(iterCtx *model.ExecutionContext) *int {
	if len(iterCtx.NestingPath) == 0 {
		return nil
	}
	return iterCtx.NestingPath[len(iterCtx.NestingPath)-1].Budget
}

func stepIDOf(step *model.Step) string {
	if step == nil {
		return ""
	}
	return step.ID
}

func copyIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

// buildIterationFlushChain constructs, non-destructively, the full nested
// state chain for a mid-iteration flush. It snapshots iterCtx and its
// ancestors' NestingPath segments to produce a fresh *NestedStepState tree
// beneath the runner-owned top-level step. The returned root context's
// LastSubWorkflowChild should be temporarily replaced with the returned chain
// for the duration of the outer flush; runner.writeStepState adds the
// top-level step itself.
//
// Returns (nil, nil) if the chain cannot be walked all the way up to a root
// (no ParentContext) — e.g. because a context along the way has an empty
// NestingPath. Installing a partially-built chain at a non-root level
// would leave intermediate state inconsistent.
func buildIterationFlushChain(
	iterCtx *model.ExecutionContext,
	loopStepID string,
	iteration *int,
	body *model.Step,
	bodyCompleted bool,
) (root *model.ExecutionContext, chain *model.NestedStepState) {
	bodyEntry := newIterationBodyEntry(iterCtx, body, bodyCompleted, iterCtx.LastSubWorkflowChild)

	if loopStepID != "" && iteration != nil && iterCtx.ParentContext != nil {
		chain = newLoopStepMarker(iterCtx.ParentContext, loopStepID, *iteration, iterationBudget(iterCtx), iterationLoopVar(iterCtx), bodyEntry)
	} else {
		chain = bodyEntry
	}

	cur := iterCtx.ParentContext
	for cur != nil && cur.ParentContext != nil {
		parent := cur.ParentContext
		if parent.ParentContext == nil {
			// Do not include the runner-owned top-level step. writeStepState
			// wraps this chain with that step when it serializes state.json.
			cur = parent
			break
		}
		if len(cur.NestingPath) == 0 {
			return nil, nil
		}
		seg := cur.NestingPath[len(cur.NestingPath)-1]
		if seg.StepID == "" {
			return nil, nil
		}
		entry := &model.NestedStepState{
			StepID:            seg.StepID,
			SessionIDs:        copyMap(parent.SessionIDs),
			SessionProfiles:   copyMap(parent.SessionProfiles),
			CapturedVariables: copyMap(parent.CapturedVariables),
			LastSessionStepID: parent.LastSessionStepID,
			Child:             chain,
			LastAgent:         parent.LastAgentRef(),
			PreviousStep:      parent.PreviousStep,
		}
		if seg.Iteration != nil {
			iter := *seg.Iteration
			entry.Iteration = &iter
			entry.LoopVar = maps.Clone(seg.LoopVar)
			entry.Budget = copyIntPtr(seg.Budget)
		}
		chain = entry
		cur = parent
	}

	return cur, chain
}

// applyIterationBodyResume restores persisted iteration-scoped state
// (sessions, captured variables, deeper resume pointer) into iterCtx so
// the body step re-enters with the same context it had at flush time.
func applyIterationBodyResume(iterCtx *model.ExecutionContext, resumeBody *model.NestedStepState) {
	restorePersistedSessions(iterCtx, resumeBody)
	iterCtx.RestorePreviousStep(resumeBody.PreviousStep)
	if resumeBody.Iteration != nil {
		// The body step is a loop: it reads its iteration from its own entry,
		// as in a sub-workflow or a group.
		iterCtx.ResumeChildState = resumeBody
	} else if resumeBody.Child != nil {
		iterCtx.ResumeChildState = resumeBody.Child
	}
}

// resumeIterationBodyAt restores the body step's persisted state and, for an
// open replaying repair frame, extends the nesting path the same way a live
// rewind would, rebuilding the evidence a resumed replay target needs.
func resumeIterationBodyAt(iterCtx *model.ExecutionContext, resumeBody *model.NestedStepState, basePath []model.NestingSegment) error {
	applyIterationBodyResume(iterCtx, resumeBody)
	return PrimeReplayResume(iterCtx, basePath)
}
