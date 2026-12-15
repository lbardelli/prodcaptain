package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
)

// endingRunner is a mockRunner whose shell and script processes end with err
// from call number from on.
type endingRunner struct {
	mockRunner
	from int
	err  error
}

func (r *endingRunner) end(result ProcessResult, err error) (ProcessResult, error) {
	if len(r.calls) >= r.from {
		return ProcessResult{Started: true, ExitCode: -1}, r.err
	}
	return result, err
}

func (r *endingRunner) RunShell(cmd string, capture bool, workdir string) (ProcessResult, error) {
	return r.end(r.mockRunner.RunShell(cmd, capture, workdir))
}

func (r *endingRunner) RunScript(path string, stdin []byte, capture bool, workdir string) (ProcessResult, error) {
	return r.end(r.mockRunner.RunScript(path, stdin, capture, workdir))
}

// A step the run's cancellation interrupts ends aborted, whatever its type,
// so nothing that reads the event log takes it for a failure. A step that
// times out did fail.
func TestInterruptedStepEndsAbortedNotFailed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	budget := 2
	repair := &model.Repair{Prompt: "fix it", Agent: "implementor", Max: &budget}
	fails, agent := ProcessResult{ExitCode: 1, Stderr: "broken"}, ProcessResult{Stdout: claudeUsageOutput("fixed", 0)}
	timeout := fmt.Errorf("sh timed out: %w", context.DeadlineExceeded)

	for _, tc := range []struct {
		name string
		step model.Step
		// before is what the processes before the interrupted one did.
		before []ProcessResult
		frame  *model.RepairFrame
	}{
		{name: "shell", step: model.Step{ID: "s", Command: "work"}},
		{name: "script", step: model.Step{ID: "s", Script: "check.sh"}},
		{name: "check with repair", step: model.Step{ID: "s", Command: "work", Repair: repair}},
		{name: "check after its repair", step: model.Step{ID: "s", Command: "work", Repair: repair}, before: []ProcessResult{fails, agent}},
		{
			name: "check after a replay", step: model.Step{ID: "s", Command: "work", Repair: &model.Repair{Rerun: "act", Max: &budget}},
			frame: &model.RepairFrame{CheckID: "s", Form: string(model.RepairRerun), Target: "act", Phase: model.RepairPhaseReplaying, Budget: budget},
		},
	} {
		for _, end := range []struct {
			err  error
			want StepOutcome
		}{{ErrRunInterrupted, OutcomeAborted}, {timeout, OutcomeFailed}} {
			t.Run(tc.name+"/"+string(end.want), func(t *testing.T) {
				recorder, ctx, step := &mockAuditLogger{}, makeCtx(), tc.step
				ctx.AuditLogger, ctx.WorkflowFile = recorder, filepath.Join(dir, "workflow.yaml")
				if tc.frame != nil {
					frame := *tc.frame
					ctx.RepairFrame = &frame
				}
				runner := &endingRunner{mockRunner: mockRunner{results: tc.before}, from: len(tc.before) + 1, err: end.err}

				outcome, err := DispatchStep(&step, ctx, runner, &mockGlob{}, &mockLogger{})

				if outcome != end.want || (err == nil) != (end.want == OutcomeAborted) {
					t.Errorf("DispatchStep() = (%q, %v), want %s", outcome, err, end.want)
				}
				checkStepEnds(t, recorder.events, end.want)
				if len(tc.before) == 0 && tc.frame == nil && (ctx.LastFailure != nil) != (end.want == OutcomeFailed) {
					t.Errorf("LastFailure = %+v after %s", ctx.LastFailure, end.want)
				}
			})
		}
	}

	t.Run("interactive shell", func(t *testing.T) {
		recorder, ctx := &mockAuditLogger{}, makeCtx()
		runCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctx.AuditLogger, ctx.RunContext = recorder, runCtx
		original := interactiveShellRunnerFn
		defer func() { interactiveShellRunnerFn = original }()
		interactiveShellRunnerFn = func(ctx context.Context, _ *interactive.TerminalOptions) (interactive.TerminalResult, error) {
			cancel()
			return interactive.TerminalResult{}, ctx.Err() // as RunTerminal does
		}
		step := model.Step{ID: "s", Command: "read answer", Mode: model.ModeInteractive}
		if outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{}); err != nil || outcome != OutcomeAborted {
			t.Errorf("DispatchStep() = (%q, %v), want aborted", outcome, err)
		}
		checkStepEnds(t, recorder.events, OutcomeAborted)
	})

	t.Run("interactive agent whose finished turn is not durable yet", func(t *testing.T) {
		recorder, ctx := &mockAuditLogger{}, makeCtx()
		runCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctx.AuditLogger, ctx.RunContext = recorder, runCtx
		original := interactiveRunnerFn
		defer func() { interactiveRunnerFn = original }()
		interactiveRunnerFn = func(_ []string, options directRunOptions) (interactive.DirectResult, error) {
			cancel()
			return interactive.DirectResult{Started: true, DurabilityFailed: true, DurabilityError: options.context.Err()}, nil
		}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "plan", Session: model.SessionNew}
		if outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{}); err != nil || outcome != OutcomeAborted {
			t.Errorf("DispatchStep() = (%q, %v), want aborted", outcome, err)
		}
		checkStepEnds(t, recorder.events, OutcomeAborted)
	})

	t.Run("built-in", func(t *testing.T) {
		recorder, ctx := &mockAuditLogger{}, makeCtx()
		runCtx, cancel := context.WithCancel(context.Background())
		cancel()
		ctx.AuditLogger, ctx.RunContext = recorder, runCtx
		step := builtinStep(map[string]string{"status": "error"})
		// Not DispatchStep, which starts no step once the run is canceled.
		if outcome, err := ExecuteBuiltinStep(&step, ctx, &mockLogger{}); !errors.Is(err, ErrRunInterrupted) || outcome != OutcomeAborted {
			t.Errorf("ExecuteBuiltinStep() = (%q, %v), want aborted", outcome, err)
		}
		checkStepEnds(t, recorder.events, OutcomeAborted)
		if ctx.LastFailure != nil {
			t.Errorf("LastFailure = %+v, want none", ctx.LastFailure)
		}
	})
}

// checkStepEnds checks that every step_end says want, except one of a repair
// agent that succeeded before.
func checkStepEnds(t *testing.T, events []audit.Event, want StepOutcome) {
	t.Helper()
	found := false
	for _, event := range findAuditEvents(events, audit.EventStepEnd) {
		switch got := event.Data["outcome"]; got {
		case string(want):
			found = true
		case string(OutcomeSuccess):
		default:
			t.Errorf("step_end %s says %v, want %s", event.Prefix, got, want)
		}
	}
	if !found {
		t.Errorf("no step_end says %s", want)
	}
}
