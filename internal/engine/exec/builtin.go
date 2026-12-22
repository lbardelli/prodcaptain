package exec

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/textfmt"
	"prodcaptain/internal/steps"
)

// ExecuteBuiltinStep runs a builtin: step (change E1). It interpolates the
// with: values, calls the registered built-in and maps its outcome:
//
//   - ok succeeds, and the flat captures are stored under the step's capture;
//   - failed fails the step with the built-in's reason and next action, and
//     still stores the captures;
//   - blocked parks the run (change E2): the step ends aborted, stays
//     incomplete so resume re-runs it, and records a typed park. A blocked
//     outcome stores no capture, so no condition can read a blocker.
//
// Whatever the outcome, the built-in's typed result is written first, to
// output.json in the step's folder of the run folder (ADR-004).
// scopePath is the path of the step id in ctx's scope, from the top of the
// workflow: the IDs of the containers it runs in, without the repair attempts
// that replay steps in their own scope.
func scopePath(ctx *model.ExecutionContext, id string) string {
	var path []string
	for _, seg := range ctx.NestingPath {
		if seg.RepairAttempt == nil {
			path = append(path, seg.StepID)
		}
	}
	return strings.Join(append(path, id), "/")
}

func ExecuteBuiltinStep(step *model.Step, ctx *model.ExecutionContext, log Logger) (StepOutcome, error) {
	prefix := audit.BuildPrefix(nestingToAudit(ctx), step.ID)
	startTime := time.Now()
	emitStepStart(ctx, prefix, startTime, map[string]any{"builtin": step.Builtin})

	fail := func(err error) (StepOutcome, error) {
		return endStepOnError(ctx, step, prefix, startTime, err, map[string]any{"builtin": step.Builtin})
	}

	fn, ok := steps.Lookup(step.Builtin)
	if !ok {
		return fail(fmt.Errorf("unknown builtin %q", step.Builtin))
	}
	with := make(map[string]string, len(step.With))
	for key, value := range step.With {
		resolved, err := textfmt.InterpolateTyped(value, ctx.Params, ctx.CapturedVariables, ctx.BuiltinVarsForStep(step.ID))
		if err != nil {
			return fail(fmt.Errorf("with.%s: %w", key, err))
		}
		with[key] = resolved
	}

	result, err := fn(ctx.Context(), steps.Input{
		StepID: step.ID, Path: scopePath(ctx, step.ID), With: with, WorkingDir: ctx.WorkingDir, ProjectRoot: ctx.ProjectRoot, RunDir: ctx.SessionDir,
	})
	if err != nil {
		if ctx.Interrupted() {
			err = errors.Join(ErrRunInterrupted, err)
		}
		return fail(fmt.Errorf("builtin %s: %w", step.Builtin, err))
	}

	if ctx.SessionDir != "" {
		if err := audit.WriteStepOutput(ctx.SessionDir, prefix, result.Output); err != nil {
			return fail(fmt.Errorf("builtin %s: write its result: %w", step.Builtin, err))
		}
	}

	o := result.Outcome
	data := map[string]any{"builtin": step.Builtin, "status": string(o.Status)}
	if o.Reason != "" {
		data["reason"] = o.Reason
	}
	if o.Next != "" {
		data["next"] = o.Next
	}

	switch o.Status {
	case steps.StatusOK:
		storeBuiltinCaptures(step, ctx, result.Captures)
		ctx.LastFailure = nil
		emitStepEnd(ctx, prefix, startTime, string(OutcomeSuccess), data, step)
		return OutcomeSuccess, nil
	case steps.StatusFailed:
		storeBuiltinCaptures(step, ctx, result.Captures)
		log.Printf("  builtin %s failed: %s\n", step.Builtin, o.Reason)
		if o.Next != "" {
			log.Printf("  next: %s\n", o.Next)
		}
		ctx.LastFailure = &model.FailureRecord{StepID: step.ID, Prefix: prefix, Stderr: describeOutcome(o), Next: o.Next}
		emitStepEnd(ctx, prefix, startTime, string(OutcomeFailed), data, step)
		return OutcomeFailed, nil
	case steps.StatusBlocked:
		kind, err := parkKind(o.ParkKind)
		if err != nil {
			return fail(fmt.Errorf("builtin %s: %w", step.Builtin, err))
		}
		ctx.Halt.SetPark(model.Park{
			Kind: kind, Step: stepPathString(ctx, step), Reason: o.Reason, Next: o.Next, Data: result.Output,
		})
		log.Printf("  builtin %s parked the run (%s): %s\n", step.Builtin, kind, o.Reason)
		data["park"] = string(kind)
		emitStepEnd(ctx, prefix, startTime, string(OutcomeAborted), data, step)
		return OutcomeAborted, nil
	default:
		return fail(fmt.Errorf("builtin %s returned unknown status %q", step.Builtin, o.Status))
	}
}

// storeBuiltinCaptures stores a built-in's flat captures as a map capture, so
// a condition reads them as {{capture.field}}.
func storeBuiltinCaptures(step *model.Step, ctx *model.ExecutionContext, captures map[string]string) {
	if step.Capture == "" {
		return
	}
	if captures == nil {
		captures = map[string]string{}
	}
	value := model.NewCapturedMap(captures)
	ctx.CapturedVariables[step.Capture] = value
	recordPullRequestCapture(ctx, step.ID, step.Capture, value)
}

// parkKind maps a blocked outcome's park kind: blocked by default, or the
// approval and form parks of gate and form steps.
func parkKind(kind string) (model.ParkKind, error) {
	switch kind {
	case "", steps.ParkBlocked:
		return model.ParkBlocked, nil
	case steps.ParkApproval:
		return model.ParkApproval, nil
	case steps.ParkForm:
		return model.ParkForm, nil
	default:
		return "", fmt.Errorf("unknown park kind %q", kind)
	}
}

func describeOutcome(o steps.Outcome) string {
	if o.Next == "" {
		return o.Reason
	}
	return o.Reason + "\nnext: " + o.Next
}

// stepPathString is the slash-separated path of step IDs from the workflow
// root to step, as --until names a nested step.
func stepPathString(ctx *model.ExecutionContext, step *model.Step) string {
	return strings.Join(StepIDPath(ctx, step), "/")
}

// StepIDPath is the path of step IDs from the workflow root to step. Loop
// iterations and sub-workflow names are not part of it.
func StepIDPath(ctx *model.ExecutionContext, step *model.Step) []string {
	ids := make([]string, 0, len(ctx.NestingPath)+1)
	for _, segment := range ctx.NestingPath {
		if segment.StepID != "" && segment.RepairAttempt == nil {
			ids = append(ids, segment.StepID)
		}
	}
	return append(ids, step.ID)
}
