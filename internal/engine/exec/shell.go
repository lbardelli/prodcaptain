package exec

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/flowctl"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/textfmt"
)

// interactiveShellRunnerFn runs an interactive shell step with direct terminal
// inheritance. It is replaced in focused executor tests.
var interactiveShellRunnerFn = interactive.RunTerminal

// ShouldSkipStep evaluates a step's skip_if condition through the E12
// comparator. "previous_success" is true when the previous step in scope
// succeeded; a capture expression compares the capture's current value. An
// empty skip_if returns (false, nil).
func ShouldSkipStep(skipIf string, ctx *model.ExecutionContext, stepID string) (bool, error) {
	if skipIf == "" {
		return false, nil
	}
	var lastOutcome *string
	if ctx.PreviousStep != nil {
		lastOutcome = &ctx.PreviousStep.Outcome
	}
	skip, err := flowctl.ShouldSkip(skipIf, lastOutcome, conditionResolver(ctx, stepID))
	if err != nil {
		return false, fmt.Errorf("skip_if: %w", err)
	}
	return skip, nil
}

// conditionResolver resolves a condition's capture reference. The reference
// comes from the parsed, static expression; its value is returned as data and
// never parsed again.
func conditionResolver(ctx *model.ExecutionContext, stepID string) flowctl.Resolver {
	return func(ref string) (string, error) {
		return textfmt.InterpolateTyped("{{"+ref+"}}", ctx.Params, ctx.CapturedVariables, ctx.BuiltinVarsForStep(stepID))
	}
}

const maxAuditValueLen = 4096

// truncateForAudit truncates a string to maxAuditValueLen to prevent large
// blobs from inflating audit logs.
func truncateForAudit(s string) string {
	if len(s) <= maxAuditValueLen {
		return s
	}
	// Walk back to a valid UTF-8 rune boundary to avoid splitting
	// multi-byte sequences.
	cut := maxAuditValueLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...[truncated]"
}

func nestingToAudit(ctx *model.ExecutionContext) []audit.NestingInfo {
	return nestingSegmentsToAuditInfo(ctx.NestingPath)
}

func nestingSegmentsToAuditInfo(path []model.NestingSegment) []audit.NestingInfo {
	result := make([]audit.NestingInfo, len(path))
	for i, seg := range path {
		result[i] = audit.NestingInfo{
			StepID:          seg.StepID,
			Iteration:       seg.Iteration,
			SubWorkflowName: seg.SubWorkflowName,
			RepairAttempt:   seg.RepairAttempt,
		}
	}
	return result
}

func contextSnapshot(ctx *model.ExecutionContext) map[string]any {
	params := make(map[string]any)
	for k, v := range ctx.Params {
		params[k] = v
	}
	captured := make(map[string]any)
	for k, v := range ctx.CapturedVariables {
		captured[k] = v.AuditValue()
	}
	return map[string]any{
		"params":            params,
		"capturedVariables": captured,
	}
}

func emitAudit(ctx *model.ExecutionContext, event audit.Event) {
	if ctx.AuditLogger != nil {
		ctx.AuditLogger.Emit(event)
	}
}

func emitShellInterpolationFailure(ctx *model.ExecutionContext, step *model.Step, err error) {
	prefix := audit.BuildPrefix(nestingToAudit(ctx), step.ID)
	RecordPreStartFailure(ctx, step, prefix, err)
	startTime := time.Now()
	emitStepStart(ctx, prefix, startTime, map[string]any{"command": step.Command})
	emitStepEnd(ctx, prefix, startTime, "failed", map[string]any{"error": err.Error()}, step)
}

func runShellProcess(step *model.Step, ctx *model.ExecutionContext, runner ProcessRunner, command string) (ProcessResult, bool, error) {
	isInteractive := step.Mode == model.ModeInteractive
	useCapture := step.Capture != "" && !isInteractive

	if !isInteractive {
		result, err := runner.RunShell(command, useCapture, step.Workdir)
		return result, useCapture, err
	}

	executable, err := prodcaptainExecutable()
	if err != nil {
		return ProcessResult{}, false, fmt.Errorf("resolve watchdog executable: %w", err)
	}
	terminalResult, err := interactiveShellRunnerFn(context.Background(), &interactive.TerminalOptions{
		Args: []string{"sh", "-c", command}, Workdir: step.Workdir,
		Before: ctx.SuspendHook, After: ctx.ResumeHook, Foreground: true,
		WatchdogExecutable: executable, Logger: ctx.AuditLogger,
		Prefix: audit.BuildPrefix(nestingToAudit(ctx), step.ID),
		Persist: func(metadata *interactive.ProcessMetadata) {
			setInteractiveAttempt(ctx, metadata)
			if ctx.FlushState != nil {
				ctx.FlushState()
			}
		},
	})
	if err != nil {
		return ProcessResult{}, false, err
	}
	return ProcessResult{ExitCode: terminalResult.ExitCode}, false, nil
}

func captureShellOutput(step *model.Step, ctx *model.ExecutionContext, result ProcessResult) {
	if step.Capture == "" {
		return
	}
	captured := result.Stdout
	if step.CaptureStderr && result.ExitCode != 0 && result.Stderr != "" {
		captured = captured + "\n\nSTDERR:\n" + result.Stderr
	}
	value := model.NewCapturedString(captured)
	ctx.CapturedVariables[step.Capture] = value
	recordPullRequestCapture(ctx, step.ID, step.Capture, value)
}

// shellCheckRun is the outcome of the audit-free shell primitive: the
// process result plus everything an audited wrapper needs to emit its own
// step_start/step_end without re-running the command.
type shellCheckRun struct {
	Result     ProcessResult
	Command    string // interpolated command
	UseCapture bool
	RunErr     error
}

// shellCheckPrep is the result of interpolating a shell check's command,
// before the process is spawned.
// Splitting this from execution lets an audited caller set the runner's
// prefix and emit step_start before the process starts, so a hung or
// streaming process is never unattributed and always leaves a step_start
// audit event.
type shellCheckPrep struct {
	Command string // interpolated command
	Err     error
}

// prepareShellCheck interpolates step's command. It runs nothing and emits no
// audit events.
func prepareShellCheck(step *model.Step, ctx *model.ExecutionContext) shellCheckPrep {
	command, err := textfmt.InterpolateShellSafeTyped(step.Command, ctx.Params, ctx.CapturedVariables, ctx.BuiltinVarsForStep(step.ID))
	if err != nil {
		return shellCheckPrep{Err: err}
	}
	return shellCheckPrep{Command: command}
}

// runPreparedShellCheck executes a shell check from an already-prepared
// command, emitting no audit events, adding no warning origin, and writing
// no capture. Callers own audit emission and ctx.CapturedVariables.
func runPreparedShellCheck(step *model.Step, ctx *model.ExecutionContext, runner ProcessRunner, prep shellCheckPrep) shellCheckRun {
	result, useCapture, runErr := runShellProcess(step, ctx, runner, prep.Command)
	return shellCheckRun{Result: result, Command: prep.Command, UseCapture: useCapture, RunErr: runErr}
}

// runShellCheck prepares and executes step's shell command in one call, for
// callers that do not need to set the runner's prefix or emit step_start
// before the process starts.
func runShellCheck(step *model.Step, ctx *model.ExecutionContext, runner ProcessRunner) shellCheckRun {
	prep := prepareShellCheck(step, ctx)
	if prep.Err != nil {
		return shellCheckRun{Command: prep.Command, RunErr: prep.Err}
	}
	return runPreparedShellCheck(step, ctx, runner, prep)
}

// ExecuteShellStep runs a shell command step.
func ExecuteShellStep(
	step *model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	log Logger,
) (StepOutcome, error) {
	if step.Command == "" {
		return OutcomeFailed, nil
	}

	prep := prepareShellCheck(step, ctx)
	if prep.Err != nil {
		emitShellInterpolationFailure(ctx, step, prep.Err)
		return OutcomeFailed, prep.Err
	}

	log.Printf("  command: %s\n", prep.Command)

	prefix := audit.BuildPrefix(nestingToAudit(ctx), step.ID)
	startTime := time.Now()
	setRunnerPrefix(runner, prefix)
	emitStepStart(ctx, prefix, startTime, map[string]any{"command": truncateForAudit(prep.Command)})

	run := runPreparedShellCheck(step, ctx, runner, prep)
	if run.RunErr != nil {
		RecordPreStartFailure(ctx, step, prefix, run.RunErr)
		emitStepEnd(ctx, prefix, startTime, "failed", map[string]any{"error": run.RunErr.Error()}, step)
		return OutcomeFailed, run.RunErr
	}

	if run.UseCapture {
		captureShellOutput(step, ctx, run.Result)
	}

	outcome := OutcomeSuccess
	if run.Result.ExitCode != 0 {
		outcome = OutcomeFailed
	}

	endData := checkEndData(step, run.Result)
	addGuardedLinkage(endData, outcome, ctx)
	failureErr := recordCheckFailure(ctx, step, outcome, prefix, checkAttempt(ctx, step), run.Result.ExitCode, run.Result.Stdout, run.Result.Stderr, log)

	emitStepEnd(ctx, prefix, startTime, string(outcome), endData, step)

	return outcome, failureErr
}
