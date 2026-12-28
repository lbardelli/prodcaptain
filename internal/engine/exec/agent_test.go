package exec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
)

type recordingAuditLogger struct {
	events []audit.Event
}

type agentErrorRunner struct {
	mockRunner
	err error
}

type synchronizedAgentRunner struct {
	mu      sync.Mutex
	calls   [][]string
	release chan struct{}
	once    sync.Once
}

func newSynchronizedAgentRunner() *synchronizedAgentRunner {
	return &synchronizedAgentRunner{release: make(chan struct{})}
}

func (r *synchronizedAgentRunner) RunShell(string, bool, string) (ProcessResult, error) {
	return ProcessResult{ExitCode: 0}, nil
}

func (r *synchronizedAgentRunner) RunScript(string, []byte, bool, string) (ProcessResult, error) {
	return ProcessResult{ExitCode: 0}, nil
}

func (r *synchronizedAgentRunner) RunAgent(options *AgentProcessOptions) (ProcessResult, error) {
	options.NotifyStarted()
	r.mu.Lock()
	r.calls = append(r.calls, append([]string(nil), options.Args...))
	ready := len(r.calls) == 2
	r.mu.Unlock()
	if ready {
		r.once.Do(func() { close(r.release) })
	}
	<-r.release
	return ProcessResult{ExitCode: 0}, nil
}

func (r *agentErrorRunner) RunAgent(options *AgentProcessOptions) (ProcessResult, error) {
	r.calls = append(r.calls, options.Args)
	return ProcessResult{}, r.err
}

func (l *recordingAuditLogger) Emit(event audit.Event) {
	l.events = append(l.events, event)
}

func findAuditEvent(events []audit.Event, typ audit.EventType) *audit.Event {
	for i := range events {
		if events[i].Type == typ {
			return &events[i]
		}
	}
	return nil
}

func TestResolveStepProfileCrosscheckInteractiveOverrideKeepsResolvedBackend(t *testing.T) {
	ctx := makeCtx()
	ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{
		"crosscheck": {DefaultMode: "autonomous", CLI: "claude", Model: "opus", Effort: "high"},
	}}
	step := &model.Step{
		ID: "crosscheck", Agent: "crosscheck", Session: model.SessionNew,
		Mode: model.ModeInteractive,
	}

	resolved, err := resolveStepProfile(step, ctx)
	if err != nil {
		t.Fatalf("resolveStepProfile() error = %v", err)
	}
	if resolved.DefaultMode != "interactive" || resolved.CLI != "claude" || resolved.Model != "opus" || resolved.Effort != "high" {
		t.Fatalf("resolveStepProfile() = %+v, want interactive override with Crosscheck backend", resolved)
	}
}

func TestExecutionIdentityPreservesCrosscheckRole(t *testing.T) {
	ctx := makeCtx()
	ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{
		"crosscheck": {DefaultMode: "autonomous", CLI: "claude", Model: "opus", Effort: "high"},
	}}
	step := &model.Step{ID: "review", Agent: "crosscheck", Session: model.SessionNew, Prompt: "review"}

	got := executionIdentity(ctx, step, "step", 0, true, "claude", "session")
	if got.Role != "crosscheck" || got.Tool != "prodcaptain" {
		t.Fatalf("execution role/tool = %+v", got)
	}
}

func TestResolveStepProfile_RunAgentOverrideBeatsStepAndProfile(t *testing.T) {
	ctx := makeCtx()
	ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{
		"lead": {DefaultMode: "interactive", CLI: "claude", Model: "profile-model"},
	}}
	ctx.AgentOverride = &model.AgentOverride{CLI: "codex", Model: "command-model"}
	step := &model.Step{ID: "plan", Agent: "lead", Session: model.SessionNew, CLI: "claude", Model: "step-model"}

	resolved, err := resolveStepProfile(step, ctx)
	if err != nil {
		t.Fatalf("resolveStepProfile() error = %v", err)
	}
	if resolved.CLI != "codex" || resolved.Model != "command-model" {
		t.Fatalf("resolveStepProfile() = %+v, want command overrides", resolved)
	}
}

func TestResolveStepProfile_RunAgentOverrideAppliesWithoutProfileStore(t *testing.T) {
	ctx := makeCtx()
	ctx.ProfileStore = nil
	ctx.AgentOverride = &model.AgentOverride{CLI: "codex", Model: "gpt-5.2"}
	step := &model.Step{ID: "plan", Session: model.SessionNew, CLI: "claude", Model: "step-model"}

	resolved, err := resolveStepProfile(step, ctx)
	if err != nil {
		t.Fatalf("resolveStepProfile() error = %v", err)
	}
	if resolved.CLI != "codex" || resolved.Model != "gpt-5.2" {
		t.Fatalf("resolveStepProfile() = %+v, want command overrides", resolved)
	}
}

// INT-001: exercise the runner-to-adapter boundary for fresh and resumed sessions.
func TestExecuteAgentStepClaudeYoloInteractive(t *testing.T) {
	for _, session := range []model.SessionStrategy{model.SessionNew, model.SessionResume} {
		t.Run(string(session), func(t *testing.T) {
			var launches [][]string
			oldRunner, oldTTY := interactiveRunnerFn, isStdinTerminal
			interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
				launches = append(launches, args)
				return interactive.DirectResult{Completed: true}, nil
			}
			isStdinTerminal = func() bool { return true }
			t.Cleanup(func() { interactiveRunnerFn, isStdinTerminal = oldRunner, oldTTY })
			ctx := makeCtx()
			ctx.AutonomousBackend = "interactive-claude"
			ctx.AutonomousPermissionMode = "yolo"
			if session == model.SessionResume {
				ctx.SessionIDs["prev"] = "session-abc"
				ctx.LastSessionStepID = "prev"
			}
			runner := &mockRunner{}
			step := model.Step{ID: "s", CLI: "claude", Mode: model.ModeAutonomous, Session: session, Prompt: "implement feature"}
			outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
			if err != nil || outcome != OutcomeSuccess {
				t.Fatalf("outcome=%q err=%v", outcome, err)
			}
			if len(runner.calls) != 0 || len(launches) != 1 {
				t.Fatalf("headless calls=%d, interactive calls=%d", len(runner.calls), len(launches))
			}
			args := launches[0]
			if mode, _ := argValue(args, "--permission-mode"); mode != "auto" {
				t.Fatalf("expected auto, got %v", args)
			}
			if containsArg(args, "bypassPermissions") {
				t.Fatalf("unexpected bypassPermissions: %v", args)
			}
			if tool, _ := argValue(args, "--disallowedTools"); tool != "AskUserQuestion" {
				t.Fatalf("clarification questions must remain blocked: %v", args)
			}
			systemPrompt, hasSystemPrompt := argValue(args, "--append-system-prompt")
			if session == model.SessionNew {
				if !hasSystemPrompt || !strings.HasPrefix(systemPrompt, autonomyPreamble) {
					t.Fatalf("expected autonomy preamble in system prompt: %v", args)
				}
				return
			}
			if id, _ := argValue(args, "--resume"); id != "session-abc" {
				t.Fatalf("expected resumed session: %v", args)
			}
			if hasSystemPrompt {
				t.Fatalf("resume must not append system prompt: %v", args)
			}
			prompt := args[len(args)-1]
			if !strings.Contains(prompt, step.Prompt) || strings.Contains(prompt, autonomyPreamble) {
				t.Fatalf("unexpected resume prompt: %q", prompt)
			}
			assertControlCompletionInstruction(t, prompt)
		})
	}
}

// INT-002: both plain and capture-forced headless launches retain bypass permissions.
func TestExecuteAgentStepClaudeYoloHeadless(t *testing.T) {
	for _, tc := range []struct{ name, backend, capture string }{
		{"capture forced headless", "interactive-claude", "out"},
		{"plain headless", "headless", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			interactiveCalls := 0
			oldRunner, oldTTY := interactiveRunnerFn, isStdinTerminal
			interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
				interactiveCalls++
				return interactive.DirectResult{Completed: true}, nil
			}
			isStdinTerminal = func() bool { return true }
			t.Cleanup(func() { interactiveRunnerFn, isStdinTerminal = oldRunner, oldTTY })
			ctx := makeCtx()
			ctx.AutonomousBackend = tc.backend
			ctx.AutonomousPermissionMode = "yolo"
			runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("captured-value")}}}
			step := model.Step{ID: "s", CLI: "claude", Mode: model.ModeAutonomous, Session: model.SessionNew, Prompt: "implement feature", Capture: tc.capture}
			outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
			if err != nil || outcome != OutcomeSuccess {
				t.Fatalf("outcome=%q err=%v", outcome, err)
			}
			if interactiveCalls != 0 || len(runner.calls) != 1 {
				t.Fatalf("interactive calls=%d headless calls=%d", interactiveCalls, len(runner.calls))
			}
			args := runner.calls[0]
			if mode, _ := argValue(args, "--permission-mode"); mode != "bypassPermissions" || !containsArg(args, "-p") {
				t.Fatalf("expected headless bypassPermissions: %v", args)
			}
			if tc.capture != "" && ctx.CapturedVariables[tc.capture].Str != "captured-value" {
				t.Fatalf("unexpected captured output: %v", ctx.CapturedVariables)
			}
		})
	}
}

func TestExecuteAgentStep(t *testing.T) {
	t.Run("adapter without extraction keeps unsupported usage unavailable", func(t *testing.T) {
		got, err := extractAgentUsage(&spawnEnvAdapter{}, "fake", agentcli.ContextAutonomousHeadless, `{"type":"result"}`+"\n", agentcli.UsageContext{})
		if err != nil {
			t.Fatalf("extractAgentUsage() error = %v", err)
		}
		want := agentcli.UsageExtraction{Usage: model.UsageRecord{
			Context: &model.ContextMeasurement{Status: model.ContextUnavailable, Reason: model.UnavailableContextUnsupported, Source: "prodcaptain"},
			Status:  model.UsageUnavailable, Reason: model.UnavailableUnsupportedAdapter,
			CLI: "fake", Source: "prodcaptain",
		}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("extraction mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("headless adapter usage and cost are attached to terminal event", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}
		raw := claudeUsageOutput("done", 0.42)

		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: raw}}}, &mockLogger{})
		if err != nil || outcome != OutcomeSuccess {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want success", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		wantUsage := model.UsageRecord{
			Context: &model.ContextMeasurement{Status: model.ContextUnavailable, Reason: model.UnavailableContextUnclassifiedUpdate, Source: "claude:stream-json"},
			Status:  model.UsageCollected, CLI: "claude", Provider: "anthropic", Model: "claude-sonnet-4-6",
			Identity: model.InvocationIdentity{
				RequestedCLI: "claude", EffectiveCLI: "claude", EffectiveProvider: "anthropic", EffectiveModel: "claude-sonnet-4-6",
				ProviderSource: model.IdentitySourceAdapter,
				ModelSource:    model.IdentitySourceTelemetry,
			},
			Tokens: model.TokenCounts{
				model.TokenInput: 10, model.TokenCachedInput: 20,
				model.TokenCacheWrite: 3, model.TokenOutput: 4,
			},
			TokenTotals:          &model.TokenTotals{Input: 33, Output: 4, Total: 37},
			RawCumulativeCostUSD: float64Pointer(0.42),
			Source:               "claude:result-event", Completeness: model.CompletenessComplete,
		}
		if diff := cmp.Diff(wantUsage, end.Data["usage"]); diff != "" {
			t.Fatalf("usage mismatch (-want +got):\n%s", diff)
		}
		// The metrics collector attributes Claude's session-cumulative cost.
		if cost, ok := end.Data["estimated_api_cost_usd"].(*float64); !ok || cost != nil {
			t.Fatalf("cost = %#v, want unattributed nil", end.Data["estimated_api_cost_usd"])
		}
	})

	t.Run("publishes LastAgentExecution on completion", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "open-draft-pr", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}

		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeUsageOutput("opened the PR", 0.1)}}}, &mockLogger{})
		if err != nil || outcome != OutcomeSuccess {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want success", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		identity := end.Data["identity"].(model.ExecutionIdentity)

		if ctx.LastAgentExecution == nil {
			t.Fatal("expected LastAgentExecution to be published")
		}
		if ctx.LastAgentExecution.Ref.Prefix != "[open-draft-pr]" {
			t.Fatalf("ref prefix = %q, want [open-draft-pr]", ctx.LastAgentExecution.Ref.Prefix)
		}
		if ctx.LastAgentExecution.Ref.Attempt != identity.Attempt {
			t.Fatalf("ref attempt = %d, want to match identity.attempt %d", ctx.LastAgentExecution.Ref.Attempt, identity.Attempt)
		}
		if ctx.LastAgentExecution.Response != "opened the PR" {
			t.Fatalf("response = %q, want %q", ctx.LastAgentExecution.Response, "opened the PR")
		}
	})

	t.Run("usage parse failure does not change successful outcome", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}

		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: "not-json\n"}}}, &mockLogger{})
		if err != nil || outcome != OutcomeSuccess {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want success", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		usage := end.Data["usage"].(model.UsageRecord)
		if usage.Status != model.UsageUnavailable || usage.Reason != model.UnavailableParseFailure || usage.CLI != "claude" {
			t.Fatalf("usage = %#v, want parse-failure", usage)
		}
		if end.Data["estimated_api_cost_usd"] != (*float64)(nil) {
			t.Fatalf("cost = %#v, want nil", end.Data["estimated_api_cost_usd"])
		}
		usageError, ok := end.Data["usage_error"].(string)
		if !ok || !strings.Contains(usageError, "claude: parse stream-json") {
			t.Fatalf("usage_error = %#v, want adapter parse context", end.Data["usage_error"])
		}
	})

	t.Run("failed step retains extracted usage and cost", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}

		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: claudeUsageOutput("failed", 0.25)}}}, &mockLogger{})
		if err != nil || outcome != OutcomeFailed {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want failed outcome without execution error", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		usage := end.Data["usage"].(model.UsageRecord)
		if usage.Status != model.UsageCollected || usage.Tokens[model.TokenInput] != 10 {
			t.Fatalf("usage = %#v, want collected failed-step usage", usage)
		}
		if cost := usage.RawCumulativeCostUSD; cost == nil || *cost != 0.25 {
			t.Fatalf("raw cumulative cost = %#v, want 0.25", cost)
		}
	})

	t.Run("headless terminal event reports missing usage event", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}

		_, err := ExecuteAgentStep(&step, ctx, &mockRunner{results: []ProcessResult{{ExitCode: 0}}}, &mockLogger{})
		if err != nil {
			t.Fatal(err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		identity, ok := end.Data["identity"].(model.ExecutionIdentity)
		if !ok || !identity.AgentInvoked || identity.StepType != "agent" || identity.CLI != "claude" || identity.SessionID == "" {
			t.Fatalf("identity = %#v", end.Data["identity"])
		}
		usage, ok := end.Data["usage"].(model.UsageRecord)
		if !ok || usage.Status != model.UsageUnavailable || usage.Reason != model.UnavailableNoUsageEvent {
			t.Fatalf("usage = %#v", end.Data["usage"])
		}
		if value, exists := end.Data["estimated_api_cost_usd"]; !exists || value != (*float64)(nil) {
			t.Fatalf("cost = %#v, exists=%v", value, exists)
		}
	})

	t.Run("terminal identity records resolved named-session reuse", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		ctx.NamedSessionDecls["fixer"] = "planner"
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}, {ExitCode: 0}}}

		first := model.Step{ID: "first", Mode: model.ModeAutonomous, Prompt: "start", Session: "fixer"}
		second := model.Step{ID: "second", Mode: model.ModeAutonomous, Prompt: "continue", Session: "fixer"}
		if outcome, err := ExecuteAgentStep(&first, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeSuccess {
			t.Fatalf("first ExecuteAgentStep() = (%q, %v), want success", outcome, err)
		}
		if outcome, err := ExecuteAgentStep(&second, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeSuccess {
			t.Fatalf("second ExecuteAgentStep() = (%q, %v), want success", outcome, err)
		}

		var identities []model.ExecutionIdentity
		for _, event := range auditLog.events {
			if event.Type != audit.EventStepEnd {
				continue
			}
			if identity, ok := event.Data["identity"].(model.ExecutionIdentity); ok {
				identities = append(identities, identity)
			}
		}
		if len(identities) != 2 || identities[0].SessionResumed || !identities[1].SessionResumed {
			t.Fatalf("session resume identities = %+v, want fresh then resumed", identities)
		}
	})

	t.Run("headless spawn failure is not counted as an agent invocation", func(t *testing.T) {
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}

		outcome, err := ExecuteAgentStep(&step, ctx, &agentErrorRunner{err: errors.New("executable not found")}, &mockLogger{})
		if err == nil || outcome != OutcomeFailed {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want failed spawn error", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		identity, ok := end.Data["identity"].(model.ExecutionIdentity)
		if !ok || identity.AgentInvoked {
			t.Fatalf("identity = %#v, want agent_invoked=false", end.Data["identity"])
		}
	})

	t.Run("interactive spawn failure is not counted as an agent invocation", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{}, errors.New("executable not found")
		}
		defer func() { interactiveRunnerFn = oldFn }()

		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}

		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{}, &mockLogger{})
		if err == nil || outcome != OutcomeFailed {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want failed spawn error", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		identity, ok := end.Data["identity"].(model.ExecutionIdentity)
		if !ok || identity.AgentInvoked {
			t.Fatalf("identity = %#v, want agent_invoked=false", end.Data["identity"])
		}
	})

	t.Run("interactive post-spawn failure records diagnostic evidence", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Started: true, ExitCode: 1}, errors.New("reclaim terminal foreground: inappropriate ioctl")
		}
		defer func() { interactiveRunnerFn = oldFn }()

		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "review", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}

		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{}, &mockLogger{})
		if err == nil || outcome != OutcomeFailed {
			t.Fatalf("ExecuteAgentStep() = (%q, %v), want failed post-spawn error", outcome, err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		if got := end.Data["error"]; got != err.Error() {
			t.Fatalf("error = %#v, want %q", got, err)
		}
		if got := end.Data["exit_code"]; got != 1 {
			t.Fatalf("exit_code = %#v, want 1", got)
		}
		identity, ok := end.Data["identity"].(model.ExecutionIdentity)
		if !ok || !identity.AgentInvoked {
			t.Fatalf("identity = %#v, want agent_invoked=true", end.Data["identity"])
		}
	})

	// E13: an interactive step's Claude session is collected from its
	// transcript and status line; this one wrote no transcript.
	t.Run("interactive step collects its claude usage", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		_, err := ExecuteAgentStep(&step, ctx, &mockRunner{}, &mockLogger{})
		if err != nil {
			t.Fatal(err)
		}
		end := findAuditEvent(auditLog.events, audit.EventStepEnd)
		usage := end.Data["usage"].(model.UsageRecord)
		if usage.Status != model.UsageUnavailable || usage.Reason != model.UnavailableTranscriptMissing || usage.Source != "claude:session-transcript" {
			t.Fatalf("usage = %+v", usage)
		}
	})

	// ADR-009: the driver, which has no terminal, parks the run at an
	// interactive step as terminal, with resume --attach as the next action,
	// and starts no agent.
	t.Run("parks an interactive step when the run parks them", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			t.Fatal("the parked step started its agent")
			return interactive.DirectResult{}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()
		ctx := makeCtx()
		ctx.ParkInteractive = true
		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "interview", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil || outcome != OutcomeAborted {
			t.Fatalf("outcome = %q, %v; want aborted", outcome, err)
		}
		park := ctx.Halt.Park()
		if park == nil || park.Kind != model.ParkTerminal || park.Step != "s" || !strings.HasSuffix(park.Next, " --attach") {
			t.Fatalf("park = %+v; want terminal at s, with resume --attach next", park)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("the parked step ran %d processes", len(runner.calls))
		}
	})

	t.Run("returns success for exit code 0", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success, got %q", outcome)
		}
	})

	t.Run("returns failed for non-zero exit code", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 1}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do something", Session: model.SessionNew}
		outcome, _ := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed, got %q", outcome)
		}
	})

	t.Run("returns failed for empty prompt", func(t *testing.T) {
		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "", Session: model.SessionNew}
		outcome, _ := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed, got %q", outcome)
		}
	})

	t.Run("builds correct claude args for autonomous mode", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(runner.calls) == 0 {
			t.Fatal("expected command to be called")
		}
		args := runner.calls[0]
		if args[0] != "claude" {
			t.Fatal("expected 'claude' as first arg")
		}
		// Should have -p flag for headless
		if !containsArg(args, "-p") {
			t.Fatal("expected -p flag for autonomous mode")
		}
		// Last arg should contain the prompt (with autonomy preamble prepended)
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "implement feature") {
			t.Fatalf("expected prompt in last arg, got %q", lastArg)
		}
	})

	t.Run("fresh claude step uses --session-id with generated UUID", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew}
		ctx := makeCtx()
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		args := runner.calls[0]
		if !containsArg(args, "--session-id") {
			t.Fatalf("expected --session-id for fresh claude step, got %v", args)
		}
		// Should store session ID in context
		if ctx.SessionIDs["s"] == "" {
			t.Fatal("expected session ID to be stored for fresh claude step")
		}
	})

	t.Run("persists session ID before CLI invocation so kill mid-step is resumable", func(t *testing.T) {
		// Regression for the bug where a workflow runner killed mid-agent-step
		// lost the session ID because it was only written after the CLI exited.
		// The session ID must be flushed to state BEFORE the CLI process runs.
		var (
			sessionIDAtSpawn string
			flushed          bool
		)
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew}
		ctx := makeCtx()
		ctx.FlushState = func() {
			flushed = true
			sessionIDAtSpawn = ctx.SessionIDs[step.ID]
		}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if !flushed {
			t.Fatal("expected FlushState to be called before the CLI runs")
		}
		if sessionIDAtSpawn == "" {
			t.Fatal("expected session ID to be populated at flush time")
		}
		if sessionIDAtSpawn != ctx.SessionIDs["s"] {
			t.Fatalf("expected pre-spawn session ID %q to equal final %q", sessionIDAtSpawn, ctx.SessionIDs["s"])
		}
	})

	t.Run("session:new step reuses persisted session ID on workflow resume", func(t *testing.T) {
		// Regression: when a session:new step aborts mid-flight, its session ID
		// is persisted in state. On --resume, the step is re-entered, but
		// because step.Session == SessionNew the runner used to generate a
		// fresh UUID — orphaning the original session and overwriting the
		// persisted ID. Resume must reuse the existing ID instead.
		const persistedID = "persisted-session-xyz"
		withFakeClaudeSession(t, persistedID)

		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.WorkflowResumed = true
		ctx.SessionIDs["plan"] = persistedID
		ctx.LastSessionStepID = "plan"
		ctx.SessionProfiles["plan"] = "planner"
		step := model.Step{ID: "plan", Mode: model.ModeAutonomous, Prompt: "keep planning", Session: model.SessionNew}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})

		if ctx.SessionIDs["plan"] != persistedID {
			t.Fatalf("expected persisted session ID to be preserved, got %q (was %q)", ctx.SessionIDs["plan"], persistedID)
		}

		args := runner.calls[0]
		foundResume := false
		for i, a := range args {
			if a == "--resume" && i+1 < len(args) && args[i+1] == persistedID {
				foundResume = true
			}
		}
		if !foundResume {
			t.Fatalf("expected --resume %s to reuse persisted session, got %v", persistedID, args)
		}
		for _, a := range args {
			if a == "--session-id" {
				t.Fatalf("did not expect --session-id (would create a fresh session), got %v", args)
			}
		}
	})

	// J5.3: a resume never reattaches the incomplete step to a session its
	// interrupted attempt started, whatever the strategy. A step that continued
	// an earlier step's session continues it again, and completed steps keep
	// their session records.
	const earlier = "earlier-session"
	for _, tc := range []struct {
		name          string
		session       model.SessionStrategy
		shared        bool // an earlier, completed step's session is the one the step continues
		attemptOnDisk bool // the attempt's transcript was written before the interruption
	}{
		{name: "new: the attempt's session was written", session: model.SessionNew, attemptOnDisk: true},
		{name: "new: the attempt's session was never written", session: model.SessionNew},
		{name: "resume: the attempt started a session", session: model.SessionResume, attemptOnDisk: true},
		{name: "resume: the attempt continued an earlier step's session", session: model.SessionResume, shared: true},
		{name: "named: the attempt started the session", session: "reviewer", attemptOnDisk: true},
		{name: "named: the attempt continued an earlier step's session", session: "reviewer", shared: true},
	} {
		t.Run("on resume, "+tc.name, func(t *testing.T) {
			projects := withFakeClaudeHome(t)
			plant := func(id string) {
				if err := os.WriteFile(filepath.Join(projects, id+".jsonl"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			plant(earlier)
			ctx := makeCtx()
			ctx.SessionIDs["earlier"] = earlier
			if tc.shared {
				ctx.LastSessionStepID = "earlier"
				if model.IsNamedSession(tc.session) {
					ctx.NamedSessions[string(tc.session)] = earlier
				}
			}
			step := model.Step{ID: "review", Mode: model.ModeAutonomous, Prompt: "review", Session: tc.session}

			// The interrupted attempt: it never completes.
			attempt := &mockRunner{results: []ProcessResult{{ExitCode: 1}}}
			ExecuteAgentStep(&step, ctx, attempt, &mockLogger{})
			attemptID, ok := argValue(attempt.calls[0], "--session-id")
			if tc.shared {
				attemptID, ok = argValue(attempt.calls[0], "--resume")
			}
			if !ok {
				t.Fatalf("attempt args = %v, want a session", attempt.calls[0])
			}
			assertAttemptRecorded(t, ctx, &step, attemptID, !tc.shared)
			if tc.attemptOnDisk {
				plant(attemptID)
			}

			ctx.WorkflowResumed, ctx.NewSessionOnResume = true, true
			resumed := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
			ExecuteAgentStep(&step, ctx, resumed, &mockLogger{})

			args := resumed.calls[0]
			got, _ := argValue(args, "--session-id")
			if tc.shared {
				if got, _ = argValue(args, "--resume"); got != earlier {
					t.Fatalf("resumed args = %v, want --resume %s, the earlier step's session", args, earlier)
				}
			} else if containsArg(args, "--resume") || containsArg(args, attemptID) || got == "" {
				t.Fatalf("resumed args = %v, want --session-id with a new session, not the attempt's %s", args, attemptID)
			}
			if ctx.SessionIDs["earlier"] != earlier || ctx.SessionIDs["review"] != got {
				t.Fatalf("sessions = %v, want earlier kept and review on %s", ctx.SessionIDs, got)
			}
			if model.IsNamedSession(tc.session) && ctx.NamedSessions["reviewer"] != got {
				t.Fatalf("named sessions = %v, want reviewer on %s", ctx.NamedSessions, got)
			}
			if len(ctx.StartedSessions) != 0 {
				t.Fatalf("started sessions = %v, want none once the step completed", ctx.StartedSessions)
			}
		})
	}

	// J5.3 for Codex: a fresh Codex session's ID is known only after the
	// process exits, so the started session is recorded at discovery, from
	// the thread.started event, rather than at spawn.
	for _, tc := range []struct {
		name    string
		session model.SessionStrategy
		shared  bool // an earlier, completed step's session is the one the step continues
	}{
		{name: "resume: the attempt started a session", session: model.SessionResume},
		{name: "resume: the attempt continued an earlier step's session", session: model.SessionResume, shared: true},
		{name: "named: the attempt started the session", session: "reviewer"},
		{name: "named: the attempt continued an earlier step's session", session: "reviewer", shared: true},
	} {
		t.Run("on resume with codex, "+tc.name, func(t *testing.T) {
			const attemptThread, newThread = "codex-attempt-thread", "codex-new-thread"
			threadStarted := func(id string) string {
				return `{"type":"thread.started","thread_id":"` + id + `"}` + "\n"
			}
			ctx := makeCtx()
			ctx.SessionIDs["earlier"] = earlier
			attemptOut := threadStarted(attemptThread)
			if tc.shared {
				ctx.LastSessionStepID = "earlier"
				if model.IsNamedSession(tc.session) {
					ctx.NamedSessions[string(tc.session)] = earlier
				}
				attemptOut = threadStarted(earlier)
			}
			step := model.Step{ID: "review", Mode: model.ModeAutonomous, Prompt: "review", Session: tc.session, CLI: "codex"}

			// The interrupted attempt: it never completes.
			attempt := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: attemptOut}}}
			ExecuteAgentStep(&step, ctx, attempt, &mockLogger{})
			if len(attempt.calls) != 1 || tc.shared != containsArg(attempt.calls[0], "resume") {
				t.Fatalf("attempt calls = %v, want one launch that resumes %s: %v", attempt.calls, earlier, tc.shared)
			}
			if tc.shared {
				assertAttemptRecorded(t, ctx, &step, earlier, false)
			} else {
				assertAttemptRecorded(t, ctx, &step, attemptThread, true)
			}

			ctx.WorkflowResumed, ctx.NewSessionOnResume = true, true
			resumedOut := threadStarted(newThread)
			if tc.shared {
				resumedOut = threadStarted(earlier)
			}
			resumed := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: resumedOut}}}
			ExecuteAgentStep(&step, ctx, resumed, &mockLogger{})

			args, want := resumed.calls[0], newThread
			if tc.shared {
				want = earlier
				if !containsArg(args, "resume") || !containsArg(args, earlier) {
					t.Fatalf("resumed args = %v, want resume of %s, the earlier step's session", args, earlier)
				}
			} else if containsArg(args, "resume") || containsArg(args, attemptThread) {
				t.Fatalf("resumed args = %v, want a new session, not the attempt's %s", args, attemptThread)
			}
			if ctx.SessionIDs["earlier"] != earlier || ctx.SessionIDs["review"] != want {
				t.Fatalf("sessions = %v, want earlier kept and review on %s", ctx.SessionIDs, want)
			}
			if model.IsNamedSession(tc.session) && ctx.NamedSessions["reviewer"] != want {
				t.Fatalf("named sessions = %v, want reviewer on %s", ctx.NamedSessions, want)
			}
			if len(ctx.StartedSessions) != 0 {
				t.Fatalf("started sessions = %v, want none once the step completed", ctx.StartedSessions)
			}
		})
	}

	// J5.3: a step never gives a session one CLI made to another CLI, whatever
	// its strategy: its role now on Codex, it starts a new session there. The
	// records of the steps that made the session stay. A session whose CLI is
	// not recorded is not continued by a role whose provider the pins changed.
	// One the same CLI made is continued.
	for _, tc := range []struct {
		name    string
		session model.SessionStrategy
		made    string // the CLI recorded as the session's maker; "" for none
		changed bool   // the pins changed the provider of the session's role
		resumed bool
	}{
		{name: "resume", session: model.SessionResume, made: "claude"},
		{name: "inherit", session: model.SessionInherit, made: "claude"},
		{name: "named", session: "reviewer", made: "claude"},
		{name: "resume, maker not recorded, provider changed", session: model.SessionResume, changed: true},
		{name: "resume, made by codex", session: model.SessionResume, made: "codex", changed: true, resumed: true},
		{name: "resume, maker not recorded, provider kept", session: model.SessionResume, resumed: true},
	} {
		t.Run("a codex step and an earlier session: "+tc.name, func(t *testing.T) {
			const newThread = "codex-new-thread"
			parent := makeCtx()
			parent.SessionIDs["earlier"] = earlier
			parent.SessionProfiles["earlier"] = "implementer"
			parent.LastSessionStepID = "earlier"
			if tc.made != "" {
				parent.SessionCLIs[earlier] = tc.made
			}
			if tc.changed {
				parent.ProviderChanged = map[string]bool{"implementer": true}
			}
			if model.IsNamedSession(tc.session) {
				parent.NamedSessions[string(tc.session)] = earlier
			}
			ctx := parent
			if tc.session == model.SessionInherit {
				ctx = model.NewSubWorkflowContext(parent, &model.SubWorkflowContextOptions{StepID: "sub", WorkflowFile: "sub.yaml"})
			}
			step := model.Step{ID: "repair", Mode: model.ModeAutonomous, Prompt: "repair", Session: tc.session, CLI: "codex"}
			out := `{"type":"thread.started","thread_id":"` + newThread + `"}` + "\n"
			if tc.resumed {
				out = `{"type":"thread.started","thread_id":"` + earlier + `"}` + "\n"
			}
			runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: out}}}
			if outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeSuccess {
				t.Fatalf("ExecuteAgentStep() = (%q, %v), want success", outcome, err)
			}
			args := runner.calls[0]
			if continued := containsArg(args, "resume") || containsArg(args, earlier); continued != tc.resumed {
				t.Fatalf("codex args = %v; want the session %s continued: %v", args, earlier, tc.resumed)
			}
			if parent.SessionIDs["earlier"] != earlier || parent.SessionProfiles["earlier"] != "implementer" {
				t.Errorf("the earlier step's records = %v, %v; want them kept", parent.SessionIDs, parent.SessionProfiles)
			}
			if !tc.resumed && parent.SessionCLIs[newThread] != "codex" {
				t.Errorf("session CLIs = %v; want the new session recorded as codex's", parent.SessionCLIs)
			}
			if tc.made != "" && parent.SessionCLIs[earlier] != tc.made {
				t.Errorf("session CLIs = %v; want %s still %s's", parent.SessionCLIs, earlier, tc.made)
			}
		})
	}

	// A tolerated failure counts as completed, as the runner counts it. A loop
	// iteration's step path is the same in every iteration, so a resume of the
	// next iteration continues the session the tolerated iteration left.
	for _, strategy := range []model.SessionStrategy{model.SessionResume, "reviewer"} {
		t.Run("on resume, the next iteration continues a tolerated failure's session: "+string(strategy), func(t *testing.T) {
			projects := withFakeClaudeHome(t)
			ctx := makeCtx()
			step := model.Step{ID: "review", Mode: model.ModeAutonomous, Prompt: "review", Session: strategy, ContinueOnFailure: true}

			// The earlier iteration: it starts the session and fails, tolerated.
			first := &mockRunner{results: []ProcessResult{{ExitCode: 1}}}
			if outcome, err := ExecuteAgentStep(&step, ctx, first, &mockLogger{}); err != nil || outcome != OutcomeFailed {
				t.Fatalf("first iteration = %q, %v, want a tolerated failure", outcome, err)
			}
			started, ok := argValue(first.calls[0], "--session-id")
			if !ok {
				t.Fatalf("first iteration args = %v, want a new session", first.calls[0])
			}
			if err := os.WriteFile(filepath.Join(projects, started+".jsonl"), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			ctx.WorkflowResumed, ctx.NewSessionOnResume = true, true
			next := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
			ExecuteAgentStep(&step, ctx, next, &mockLogger{})
			if got, _ := argValue(next.calls[0], "--resume"); got != started {
				t.Fatalf("next iteration args = %v, want --resume %s, the tolerated iteration's session", next.calls[0], started)
			}
		})
	}

	t.Run("session:new step re-establishes persisted ID when transcript missing", func(t *testing.T) {
		// Edge case: if the prior run crashed after persisting the session ID
		// but before Claude wrote its transcript, --resume would fail because
		// no session exists on disk. The runner must pass the persisted ID
		// via --session-id so the CLI recreates the session with the same
		// deterministic UUID rather than generating a new one.
		withFakeClaudeHome(t) // home exists, but no transcript file
		const persistedID = "persisted-never-established"

		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.WorkflowResumed = true
		ctx.SessionIDs["plan"] = persistedID
		ctx.LastSessionStepID = "plan"
		step := model.Step{ID: "plan", Mode: model.ModeAutonomous, Prompt: "start", Session: model.SessionNew}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})

		if ctx.SessionIDs["plan"] != persistedID {
			t.Fatalf("expected persisted session ID to be preserved, got %q (was %q)", ctx.SessionIDs["plan"], persistedID)
		}

		args := runner.calls[0]
		foundSessionID := false
		for i, a := range args {
			if a == "--session-id" && i+1 < len(args) && args[i+1] == persistedID {
				foundSessionID = true
			}
			if a == "--resume" {
				t.Fatalf("did not expect --resume for a never-established session, got %v", args)
			}
		}
		if !foundSessionID {
			t.Fatalf("expected --session-id %s to re-establish with persisted ID, got %v", persistedID, args)
		}
	})

	t.Run("named session re-establishes persisted ID when transcript missing on same step", func(t *testing.T) {
		withFakeClaudeHome(t) // home exists, but no transcript file
		const persistedID = "persisted-named-never-established"
		const sessionName = "validator-setup-session"

		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.WorkflowResumed = true
		ctx.NamedSessions[sessionName] = persistedID
		ctx.NamedSessionDecls[sessionName] = "planner"
		ctx.SessionIDs["setup"] = persistedID
		ctx.LastSessionStepID = "setup"
		step := model.Step{ID: "setup", Mode: model.ModeAutonomous, Prompt: "start", Session: model.SessionStrategy(sessionName)}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})

		if ctx.NamedSessions[sessionName] != persistedID {
			t.Fatalf("expected named session ID to be preserved, got %q (was %q)", ctx.NamedSessions[sessionName], persistedID)
		}

		args := runner.calls[0]
		foundSessionID := false
		for i, a := range args {
			if a == "--session-id" && i+1 < len(args) && args[i+1] == persistedID {
				foundSessionID = true
			}
			if a == "--resume" {
				t.Fatalf("did not expect --resume for a never-established named session, got %v", args)
			}
		}
		if !foundSessionID {
			t.Fatalf("expected --session-id %s to re-establish named session with persisted ID, got %v", persistedID, args)
		}
	})

	t.Run("persists resumed session ID before CLI invocation", func(t *testing.T) {
		// When resuming, the session ID is known at spawn (carried in from
		// prior state); it must be re-flushed so mid-step kills preserve it.
		var flushedID string
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s2", Mode: model.ModeAutonomous, Prompt: "continue", Session: model.SessionResume}
		ctx := makeCtx()
		ctx.SessionIDs["prev"] = "session-abc"
		ctx.LastSessionStepID = "prev"
		ctx.FlushState = func() {
			flushedID = ctx.SessionIDs[step.ID]
		}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if flushedID != "session-abc" {
			t.Fatalf("expected pre-spawn flush to record resumed session ID, got %q", flushedID)
		}
	})

	t.Run("autonomous resume uses --resume flag", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.SessionIDs["prev"] = "session-abc"
		ctx.LastSessionStepID = "prev"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "continue", Session: model.SessionResume}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		args := runner.calls[0]
		// Autonomous resume uses --resume because --session-id is rejected by
		// Claude CLI when the UUID already exists on disk.
		foundResume := false
		for i, a := range args {
			if a == "--resume" && i+1 < len(args) && args[i+1] == "session-abc" {
				foundResume = true
			}
		}
		if !foundResume {
			t.Fatalf("expected --resume session-abc, got %v", args)
		}
		for _, a := range args {
			if a == "--session-id" {
				t.Fatalf("expected no --session-id for autonomous resume, got %v", args)
			}
		}
	})

	t.Run("resume step propagates session profile from originating step", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.SessionIDs["proposal"] = "session-abc"
		ctx.SessionProfiles["proposal"] = "planner"
		ctx.LastSessionStepID = "proposal"
		step := model.Step{ID: "specs", Mode: model.ModeAutonomous, Prompt: "write specs", Session: model.SessionResume}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		// After the resume step runs and discovers a session, it should
		// propagate the profile so that a subsequent workflow resume can
		// resolve the profile for "specs".
		if ctx.SessionProfiles["specs"] != "planner" {
			t.Fatalf("expected profile 'planner' propagated to 'specs', got %q", ctx.SessionProfiles["specs"])
		}
		if ctx.LastSessionStepID != "specs" {
			t.Fatalf("expected LastSessionStepID to be 'specs', got %q", ctx.LastSessionStepID)
		}
	})

	t.Run("step_start audit model uses resolved profile default", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		ctx.ProfileStore = &config.Config{
			ActiveAgents: map[string]*config.Agent{
				"implementor": {
					DefaultMode: "autonomous",
					CLI:         "claude",
					Model:       "sonnet",
				},
			},
		}
		step := model.Step{ID: "implement", Agent: "implementor", Prompt: "do it", Session: model.SessionNew}

		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})

		event := findAuditEvent(auditLog.events, audit.EventStepStart)
		if event == nil {
			t.Fatal("expected step_start audit event")
		}
		if got := event.Data["model"]; got != "sonnet" {
			t.Fatalf("step_start model = %#v, want %q", got, "sonnet")
		}
	})

	t.Run("step_start audit model for resumed session uses originating profile", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		ctx.ProfileStore = &config.Config{
			ActiveAgents: map[string]*config.Agent{
				"lead": {
					DefaultMode: "autonomous",
					CLI:         "claude",
					Model:       "opus",
				},
			},
		}
		ctx.SessionIDs["proposal"] = "session-abc"
		ctx.SessionProfiles["proposal"] = "lead"
		ctx.LastSessionStepID = "proposal"
		step := model.Step{ID: "specs", Prompt: "continue", Session: model.SessionResume}

		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})

		event := findAuditEvent(auditLog.events, audit.EventStepStart)
		if event == nil {
			t.Fatal("expected step_start audit event")
		}
		if got := event.Data["model"]; got != "opus" {
			t.Fatalf("step_start model = %#v, want %q", got, "opus")
		}
	})

	t.Run("a pinned role ignores the step's cli and model", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		auditLog := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLog
		ctx.ProfileStore = &config.Config{
			ActiveAgents: map[string]*config.Agent{
				"implementor": {
					DefaultMode: "autonomous",
					CLI:         "claude",
					Model:       "sonnet",
				},
			},
		}
		step := model.Step{
			ID:      "implement",
			Agent:   "implementor",
			CLI:     "codex",
			Model:   "gpt-5.2",
			Prompt:  "do it",
			Session: model.SessionNew,
		}

		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})

		event := findAuditEvent(auditLog.events, audit.EventStepStart)
		if event == nil {
			t.Fatal("expected step_start audit event")
		}
		if got := event.Data["model"]; got != "sonnet" {
			t.Errorf("step_start model = %#v, want the pinned sonnet", got)
		}
		if got, _ := argValue(runner.calls[0], "--model"); runner.calls[0][0] != "claude" || got != "sonnet" {
			t.Errorf("launched %v, want the pinned claude with sonnet", runner.calls[0])
		}
	})

	t.Run("adds --model flag for model override", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew, Model: "opus"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		foundModel := false
		for i, a := range args {
			if a == "--model" && i+1 < len(args) && args[i+1] == "opus" {
				foundModel = true
			}
		}
		if !foundModel {
			t.Fatalf("expected --model opus, got %v", args)
		}
	})

	t.Run("interpolates prompt with params", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := model.NewRootContext(&model.RootContextOptions{
			Params:       map[string]string{"task": "build"},
			WorkflowFile: "test.yaml",
		})
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "Do {{task}}", Session: model.SessionNew}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		args := runner.calls[0]
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "Do build") {
			t.Fatalf("expected interpolated prompt, got %q", lastArg)
		}
	})

	t.Run("handles undefined variable gracefully", func(t *testing.T) {
		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "{{missing}}", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed, got %q", outcome)
		}
	})

	t.Run("defaults to claude adapter", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(runner.calls) == 0 {
			t.Fatal("expected command to be called")
		}
		if runner.calls[0][0] != "claude" {
			t.Fatalf("expected 'claude' as agent command, got %q", runner.calls[0][0])
		}
	})

	t.Run("uses codex adapter when cli is codex", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(runner.calls) == 0 {
			t.Fatal("expected command to be called")
		}
		if runner.calls[0][0] != "codex" {
			t.Fatalf("expected 'codex' as agent command, got %q", runner.calls[0][0])
		}
	})

	t.Run("no -p flag for interactive mode", func(t *testing.T) {
		var interactiveCalls [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(interactiveCalls) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		if containsArg(interactiveCalls[0], "-p") {
			t.Fatal("did not expect -p flag for interactive mode")
		}
	})

	t.Run("codex headless uses exec subcommand", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		if !containsArg(args, "exec") {
			t.Fatalf("expected 'exec' subcommand for codex headless, got %v", args)
		}
	})

	t.Run("codex interactive uses --no-alt-screen", func(t *testing.T) {
		var interactiveCalls [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(interactiveCalls) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		if !containsArg(interactiveCalls[0], "--no-alt-screen") {
			t.Fatalf("expected --no-alt-screen for codex interactive, got %v", interactiveCalls[0])
		}
	})

	t.Run("codex model uses -m flag", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew, CLI: "codex", Model: "o3"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		foundModel := false
		for i, a := range args {
			if a == "-m" && i+1 < len(args) && args[i+1] == "o3" {
				foundModel = true
			}
		}
		if !foundModel {
			t.Fatalf("expected -m o3 in codex args, got %v", args)
		}
	})

	t.Run("interactive continue trigger returns success", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Completed: true, ExitCode: 0}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success, got %q", outcome)
		}
	})

	t.Run("completed interactive turn survives terminal cleanup error", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Started: true, Completed: true, ExitCode: 0}, errors.New("terminate process group: operation not permitted")
		}
		defer func() { interactiveRunnerFn = oldFn }()

		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		log := &mockLogger{}
		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{}, log)
		if err != nil || outcome != OutcomeSuccess || ctx.Crashes.ObservedUnder(nil) {
			t.Fatalf("outcome=%q err=%v crashes=%+v", outcome, err, ctx.Crashes.Records())
		}
		if got := strings.Join(log.lines, "\n"); !strings.Contains(got, "interactive turn completed but cleanup failed: terminate process group: operation not permitted") {
			t.Fatalf("missing cleanup warning in log: %q", got)
		}
	})

	t.Run("completed interactive turn logs terminal resume error", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Started: true, Completed: true, ExitCode: 0}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		ctx := makeCtx()
		ctx.ResumeHook = func() error { return errors.New("restore terminal: inappropriate ioctl") }
		log := &mockLogger{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, &mockRunner{}, log)
		if err != nil || outcome != OutcomeSuccess || ctx.Crashes.ObservedUnder(nil) {
			t.Fatalf("outcome=%q err=%v crashes=%+v", outcome, err, ctx.Crashes.Records())
		}
		if got := strings.Join(log.lines, "\n"); !strings.Contains(got, "interactive turn completed but cleanup failed: restore terminal: inappropriate ioctl") {
			t.Fatalf("missing resume warning in log: %q", got)
		}
	})

	t.Run("interactive exit without trigger returns aborted", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Completed: false, ExitCode: 0}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		log := &mockLogger{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, log)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeAborted {
			t.Fatalf("expected aborted, got %q", outcome)
		}
		foundResume := false
		for _, line := range log.lines {
			if strings.Contains(line, "prodcaptain resume") {
				foundResume = true
			}
		}
		if !foundResume {
			t.Fatal("expected resume message in log output")
		}
	})

	t.Run("captures stdout on autonomous step with capture", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("review-output")}}}
		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "review", Session: model.SessionNew, Capture: "review_result"}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success, got %q", outcome)
		}
		if ctx.CapturedVariables["review_result"].Str != "review-output" {
			t.Fatalf("expected captured output, got %q", ctx.CapturedVariables["review_result"].Str)
		}
	})

	t.Run("capture forces headless even when autonomous backend is interactive", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("captured-dir")}}}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "find it", Session: model.SessionNew, Capture: "result_dir"}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success, got %q", outcome)
		}
		if ctx.CapturedVariables["result_dir"].Str != "captured-dir" {
			t.Fatalf("expected captured output, got %q", ctx.CapturedVariables["result_dir"].Str)
		}
	})

	t.Run("strips trailing newlines from captured agent output", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("path/to/tasks/*.md\n")}}}
		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "find tasks", Session: model.SessionNew, Capture: "tasks_glob"}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success, got %q", outcome)
		}
		if ctx.CapturedVariables["tasks_glob"].Str != "path/to/tasks/*.md" {
			t.Fatalf("expected trailing newline stripped, got %q", ctx.CapturedVariables["tasks_glob"].Str)
		}
	})

	t.Run("preserves multiple trailing newlines except final one", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("value\n\n")}}}
		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "get output", Session: model.SessionNew, Capture: "result"}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if ctx.CapturedVariables["result"].Str != "value\n" {
			t.Fatalf("expected one trailing newline preserved, got %q", ctx.CapturedVariables["result"].Str)
		}
	})

	t.Run("preserves leading whitespace in captured agent output", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("  indented output\n")}}}
		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "get output", Session: model.SessionNew, Capture: "result"}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if ctx.CapturedVariables["result"].Str != "  indented output" {
			t.Fatalf("expected leading whitespace preserved, got %q", ctx.CapturedVariables["result"].Str)
		}
	})

	t.Run("captures stdout on failed autonomous step with capture", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: claudeResultOutput("review-failures")}}}
		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "review", Session: model.SessionNew, Capture: "review_result"}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed, got %q", outcome)
		}
		if ctx.CapturedVariables["review_result"].Str != "review-failures" {
			t.Fatalf("expected captured output on failure, got %q", ctx.CapturedVariables["review_result"].Str)
		}
	})

	t.Run("codex headless rollout recording error after completed turn succeeds", func(t *testing.T) {
		stdout := `{"type":"thread.started","thread_id":"019dc6a3-68a4-7751-8c3a-43c3c84a24ba"}` + "\n" +
			`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"codex headless smoke ok."}}` + "\n" +
			`{"type":"turn.completed","usage":{"input_tokens":2521}}` + "\n"
		stderr := "2026-04-25T21:54:58.585861Z ERROR codex_core::session: failed to record rollout items: thread 019dc6a3-68a4-7751-8c3a-43c3c84a24ba not found"
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: stdout, Stderr: stderr}}}
		auditLogger := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLogger
		cfg := &config.Config{ActiveAgents: map[string]*config.Agent{
			"codex-test": {CLI: "codex", DefaultMode: "autonomous"},
		}}
		ctx.ProfileStore = cfg
		step := model.Step{ID: "codex-headless", Agent: "codex-test", Prompt: "reply", Session: model.SessionNew, Capture: "result"}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success, got %q", outcome)
		}
		if ctx.CapturedVariables["result"].Str != "codex headless smoke ok." {
			t.Fatalf("expected filtered codex output captured, got %q", ctx.CapturedVariables["result"].Str)
		}
		end := findAuditEvent(auditLogger.events, audit.EventStepEnd)
		if end == nil {
			t.Fatal("expected step_end audit event")
		}
		if got, _ := end.Data["stdout"].(string); got != "codex headless smoke ok." {
			t.Fatalf("expected filtered stdout in audit, got %q", got)
		}
		if _, ok := end.Data["stderr"]; ok {
			t.Fatalf("expected rollout stderr to be filtered from audit, got %v", end.Data["stderr"])
		}
	})

	t.Run("codex headless turn failure surfaces JSON error and hides diagnostics", func(t *testing.T) {
		stdout := `{"type":"thread.started","thread_id":"019dc6bc-d6c4-7a13-bd75-6aab9fd8b457"}` + "\n" +
			`{"type":"turn.started"}` + "\n" +
			`{"type":"error","message":"You've hit your usage limit."}` + "\n" +
			`{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}` + "\n"
		stderr := "Reading additional input from stdin...\n2026-04-25T22:22:40.578939Z ERROR codex_core::session: failed to record rollout items: thread 019dc6bc-d6c4-7a13-bd75-6aab9fd8b457 not found"
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: stdout, Stderr: stderr}}}
		auditLogger := &recordingAuditLogger{}
		ctx := makeCtx()
		ctx.AuditLogger = auditLogger
		cfg := &config.Config{ActiveAgents: map[string]*config.Agent{
			"codex-test": {CLI: "codex", DefaultMode: "autonomous"},
		}}
		ctx.ProfileStore = cfg
		step := model.Step{ID: "codex-headless", Agent: "codex-test", Prompt: "reply", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed, got %q", outcome)
		}
		end := findAuditEvent(auditLogger.events, audit.EventStepEnd)
		if end == nil {
			t.Fatal("expected step_end audit event")
		}
		if got, _ := end.Data["stdout"].(string); got != "You've hit your usage limit." {
			t.Fatalf("expected filtered codex error in audit stdout, got %q", got)
		}
		if _, ok := end.Data["stderr"]; ok {
			t.Fatalf("expected ignored stderr diagnostics to be filtered from audit, got %v", end.Data["stderr"])
		}
	})

	t.Run("does not capture on autonomous step without capture field", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: "some-output"}}}
		ctx := makeCtx()
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if _, ok := ctx.CapturedVariables["output"]; ok {
			t.Fatal("expected no captured variable when capture field is empty")
		}
	})

	t.Run("headless fails when AskUserQuestion error detected in stderr", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stderr: "Tool error: AskUserQuestion error: not supported in autonomous mode"}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "finalize", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed for AskUserQuestion in headless, got %q", outcome)
		}
	})

	t.Run("headless fails on case-variant AskUserQuestion error in stderr", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stderr: "Error: askuserquestion not available"}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "finalize", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed for case-insensitive AskUserQuestion detection, got %q", outcome)
		}
	})

	t.Run("headless succeeds when output mentions AskUserQuestion without error", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: "I considered using AskUserQuestion but proceeded instead"}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success when AskUserQuestion mentioned without error, got %q", outcome)
		}
	})

	t.Run("headless succeeds when stdout mentions AskUserQuestion — only stderr is checked", func(t *testing.T) {
		stdout := "uses `--no-ask-user` when `AskUserQuestion` is disallowed\n`CopilotAdapter.InteractiveModeError()`: rejects interactive mode"
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: stdout}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success when AskUserQuestion only appears in stdout, got %q", outcome)
		}
	})

	t.Run("headless succeeds when natural language mentions AskUserQuestion and error on same line", func(t *testing.T) {
		stdout := "I attempted to call AskUserQuestion, but the request encountered an error during validation, so I proceeded autonomously."
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: stdout}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("expected success when natural language mentions both AskUserQuestion and error, got %q", outcome)
		}
	})

	t.Run("headless fails when AskUserQuestion tool is disallowed", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stderr: "tool AskUserQuestion is not allowed"}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "finalize", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeFailed {
			t.Fatalf("expected failed when AskUserQuestion is disallowed, got %q", outcome)
		}
	})

	t.Run("interactive does not call RunAgent on ProcessRunner", func(t *testing.T) {
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(runner.calls) != 0 {
			t.Fatalf("expected no RunAgent calls for interactive step, got %d", len(runner.calls))
		}
	})

	t.Run("interactive surfaces committed-turn durability failure", func(t *testing.T) {
		durabilityErr := errors.New("native session store did not commit the turn")
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			return interactive.DirectResult{DurabilityFailed: true, DurabilityError: durabilityErr}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, makeCtx(), &mockRunner{}, &mockLogger{})
		if outcome != OutcomeFailed {
			t.Fatalf("outcome = %q, want failed", outcome)
		}
		if !errors.Is(err, durabilityErr) {
			t.Fatalf("error = %v, want durability error", err)
		}
	})

	t.Run("interactive claude routes prompt to system prompt", func(t *testing.T) {
		var interactiveCalls [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review code", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(interactiveCalls) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		args := interactiveCalls[0]
		if !containsArg(args, "--append-system-prompt") {
			t.Fatal("expected --append-system-prompt for interactive claude step")
		}
		lastArg := args[len(args)-1]
		if lastArg != "Let's start the s step" {
			t.Fatalf("expected 'Let's start the s step' as positional arg, got %q", lastArg)
		}
	})

	// Intake opens a conversation the user drives, so the visible first message
	// is a bare greeting rather than a generated step announcement. The step's
	// instructions still reach the agent through the system prompt.

	t.Run("interactive claude resume includes current completion instruction in positional prompt", func(t *testing.T) {
		var interactiveCalls [][]string
		var directOpts []directRunOptions
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, opts directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			directOpts = append(directOpts, opts)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		ctx := makeCtx()
		ctx.SessionIDs["prev"] = "session-abc"
		ctx.LastSessionStepID = "prev"
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review code", Session: model.SessionResume}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if len(interactiveCalls) == 0 || len(directOpts) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		args := interactiveCalls[0]
		if containsArg(args, "--append-system-prompt") {
			t.Fatal("unexpected --append-system-prompt for interactive claude resume step")
		}
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "review code") {
			t.Fatalf("expected current step instructions in positional arg, got %q", lastArg)
		}
		assertControlCompletionInstruction(t, lastArg)
	})

	t.Run("autonomous interactive claude resume includes current completion instruction in positional prompt", func(t *testing.T) {
		var interactiveCalls [][]string
		var directOpts []directRunOptions
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, opts directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			directOpts = append(directOpts, opts)
			return interactive.DirectResult{Completed: true}, nil
		}
		oldTTY := isStdinTerminal
		isStdinTerminal = func() bool { return true }
		defer func() {
			interactiveRunnerFn = oldFn
			isStdinTerminal = oldTTY
		}()

		runner := &mockRunner{}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive-claude"
		ctx.SessionIDs["prev"] = "session-abc"
		ctx.LastSessionStepID = "prev"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "review code", Session: model.SessionResume}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if len(interactiveCalls) == 0 || len(directOpts) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		args := interactiveCalls[0]
		if containsArg(args, "--append-system-prompt") {
			t.Fatal("unexpected --append-system-prompt for autonomous interactive claude resume step")
		}
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "review code") {
			t.Fatalf("expected current step instructions in positional arg, got %q", lastArg)
		}
		assertControlCompletionInstruction(t, lastArg)
	})

	t.Run("interactive codex without enrichment passes prompt positionally", func(t *testing.T) {
		var interactiveCalls [][]string
		var directOpts []directRunOptions
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, opts directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			directOpts = append(directOpts, opts)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review code", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(interactiveCalls) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		args := interactiveCalls[0]
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "review code") {
			t.Fatalf("expected prompt in positional arg for codex without enrichment, got %q", lastArg)
		}
		if len(directOpts) == 0 {
			t.Fatal("expected direct-run options to be captured")
		}
		assertControlCompletionInstruction(t, lastArg)
	})

	t.Run("autonomous mode passes prompt as positional arg without wrapping", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "implement feature") {
			t.Fatalf("expected prompt in autonomous positional arg, got %q", lastArg)
		}
		if containsArg(args, "--append-system-prompt") {
			t.Fatalf("did not expect --append-system-prompt for autonomous mode, got %v", args)
		}
	})

	t.Run("autonomous codex passes prompt without XML wrapping", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		lastArg := args[len(args)-1]
		if !strings.Contains(lastArg, "implement feature") {
			t.Fatalf("expected prompt in autonomous codex positional arg, got %q", lastArg)
		}
		if strings.Contains(lastArg, "<system>") {
			t.Fatalf("did not expect XML wrapping for autonomous mode, got %q", lastArg)
		}
	})

	t.Run("interactive step prompt includes completion instruction", func(t *testing.T) {
		var capturedArgs [][]string
		var capturedOpts []directRunOptions
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, opts directRunOptions) (interactive.DirectResult, error) {
			capturedArgs = append(capturedArgs, args)
			capturedOpts = append(capturedOpts, opts)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "do the task", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(capturedArgs) == 0 {
			t.Fatal("expected direct interactive runner to be called")
		}
		if len(capturedOpts) == 0 {
			t.Fatal("expected direct-run options to be captured")
		}
		// For Claude interactive, the completion instruction goes into --append-system-prompt.
		args := capturedArgs[0]
		for i, a := range args {
			if a != "--append-system-prompt" || i+1 >= len(args) {
				continue
			}
			sysPrompt := args[i+1]
			assertControlCompletionInstruction(t, sysPrompt)
			if !strings.Contains(sysPrompt, "you or the user") {
				t.Fatalf("expected 'you or the user' wording in completion instruction, got %q", sysPrompt)
			}
			return
		}
		t.Fatalf("expected --append-system-prompt with completion instruction, got %v", args)
	})

	t.Run("autonomous prompt includes autonomy preamble", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do the task", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		lastArg := runner.calls[0][len(runner.calls[0])-1]
		if !strings.Contains(lastArg, "running autonomously") {
			t.Fatalf("expected autonomy preamble in prompt, got %q", lastArg)
		}
	})

	t.Run("autonomous resume prompt omits autonomy preamble", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.SessionIDs["prev"] = "session-abc"
		ctx.LastSessionStepID = "prev"
		step := model.Step{
			ID:      "s",
			Mode:    model.ModeAutonomous,
			CLI:     "codex",
			Prompt:  "what value did I just send you?",
			Session: model.SessionResume,
		}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		lastArg := runner.calls[0][len(runner.calls[0])-1]
		if strings.Contains(lastArg, "running autonomously") {
			t.Fatalf("did not expect autonomy preamble on resumed prompt, got %q", lastArg)
		}
		if lastArg != step.Prompt {
			t.Fatalf("expected resumed prompt %q, got %q", step.Prompt, lastArg)
		}
	})

	t.Run("interactive prompt does not include autonomy preamble", func(t *testing.T) {
		var interactiveCalls [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review code", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := interactiveCalls[0]
		for _, a := range args {
			if strings.Contains(a, "running autonomously") {
				t.Fatalf("did not expect autonomy preamble in interactive prompt, got %q", a)
			}
		}
	})

	t.Run("autonomous claude includes --disallowedTools AskUserQuestion", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		foundDisallowed := false
		for i, a := range args {
			if a == "--disallowedTools" && i+1 < len(args) && args[i+1] == "AskUserQuestion" {
				foundDisallowed = true
			}
		}
		if !foundDisallowed {
			t.Fatalf("expected --disallowedTools AskUserQuestion for autonomous claude, got %v", args)
		}
	})

	t.Run("autonomous resume includes --disallowedTools", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.SessionIDs["prev"] = "session-abc"
		ctx.LastSessionStepID = "prev"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "continue", Session: model.SessionResume}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		args := runner.calls[0]
		foundDisallowed := false
		for i, a := range args {
			if a == "--disallowedTools" && i+1 < len(args) && args[i+1] == "AskUserQuestion" {
				foundDisallowed = true
			}
		}
		if !foundDisallowed {
			t.Fatalf("expected --disallowedTools AskUserQuestion on autonomous resume, got %v", args)
		}
	})

	t.Run("interactive claude does not include --disallowedTools", func(t *testing.T) {
		var interactiveCalls [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		for _, a := range interactiveCalls[0] {
			if a == "--disallowedTools" {
				t.Fatalf("did not expect --disallowedTools for interactive mode, got %v", interactiveCalls[0])
			}
		}
	})

	t.Run("autonomous codex uses workspace write sandbox", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do it", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := runner.calls[0]
		foundSandbox := false
		for _, a := range args {
			if a == "--dangerously-bypass-approvals-and-sandbox" {
				t.Fatalf("did not expect sandbox bypass for autonomous codex, got %v", args)
			}
			if a == "--sandbox" {
				foundSandbox = true
			}
		}
		if !foundSandbox || !containsArg(args, "workspace-write") {
			t.Fatalf("expected workspace write sandbox for autonomous codex, got %v", args)
		}
	})

	t.Run("interactive codex does not include permission bypass flags", func(t *testing.T) {
		var interactiveCalls [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review", Session: model.SessionNew, CLI: "codex"}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		for i, a := range interactiveCalls[0] {
			if a == "-a" && i+1 < len(interactiveCalls[0]) && interactiveCalls[0][i+1] == "never" {
				t.Fatalf("did not expect -a never for interactive codex, got %v", interactiveCalls[0])
			}
			if a == "--dangerously-bypass-approvals-and-sandbox" {
				t.Fatalf("did not expect sandbox bypass for interactive codex, got %v", interactiveCalls[0])
			}
		}
	})

	t.Run("autonomous step prompt does not include completion instruction", func(t *testing.T) {
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "do the task", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		if len(runner.calls) == 0 {
			t.Fatal("expected command to be called")
		}
		lastArg := runner.calls[0][len(runner.calls[0])-1]
		if strings.Contains(lastArg, "signal-continuation") || strings.Contains(lastArg, "PRODCAPTAIN_") {
			t.Fatalf("expected no completion instruction in autonomous prompt, got %q", lastArg)
		}
	})

	t.Run("autonomous backend interactive uses interactive invocation when TTY is available", func(t *testing.T) {
		var interactiveCalls [][]string
		var directOpts []directRunOptions
		oldRunner := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, opts directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			directOpts = append(directOpts, opts)
			return interactive.DirectResult{Completed: true}, nil
		}
		oldTTY := isStdinTerminal
		isStdinTerminal = func() bool { return true }
		defer func() {
			interactiveRunnerFn = oldRunner
			isStdinTerminal = oldTTY
		}()

		runner := &mockRunner{}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("outcome = %q, want success", outcome)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no headless RunAgent calls, got %d", len(runner.calls))
		}
		if len(interactiveCalls) != 1 || len(directOpts) != 1 {
			t.Fatalf("expected one interactive direct interactive call, got calls=%d opts=%d", len(interactiveCalls), len(directOpts))
		}
		for _, arg := range interactiveCalls[0] {
			if strings.Contains(arg, "autonomously") {
				assertControlCompletionInstruction(t, arg)
				return
			}
		}
		t.Fatalf("expected autonomy instructions in interactive invocation args, got %v", interactiveCalls[0])
	})

	t.Run("capture forces headless when autonomous backend prefers interactive", func(t *testing.T) {
		var interactiveCalls int
		oldRunner := interactiveRunnerFn
		interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls++
			return interactive.DirectResult{Completed: true}, nil
		}
		oldTTY := isStdinTerminal
		isStdinTerminal = func() bool { return true }
		defer func() {
			interactiveRunnerFn = oldRunner
			isStdinTerminal = oldTTY
		}()

		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeResultOutput("captured-value")}}}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew, Capture: "out"}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("outcome = %q, want success", outcome)
		}
		if interactiveCalls != 0 {
			t.Fatalf("expected no interactive invocation when capture forces headless, got %d", interactiveCalls)
		}
		if ctx.CapturedVariables["out"].Str != "captured-value" {
			t.Fatalf("expected captured output, got %q", ctx.CapturedVariables["out"].Str)
		}
	})

	t.Run("autonomous backend interactive falls back to headless without TTY", func(t *testing.T) {
		oldTTY := isStdinTerminal
		isStdinTerminal = func() bool { return false }
		defer func() { isStdinTerminal = oldTTY }()

		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		log := &mockLogger{}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive"
		step := model.Step{ID: "s", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, log)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("outcome = %q, want success", outcome)
		}
		if len(runner.calls) != 1 {
			t.Fatalf("expected one headless RunAgent call, got %d", len(runner.calls))
		}
		if !containsArg(runner.calls[0], "-p") {
			t.Fatalf("expected fallback to autonomous claude args, got %v", runner.calls[0])
		}
		if !strings.Contains(strings.Join(log.lines, "\n"), "falling back to headless") {
			t.Fatalf("expected fallback warning, got log lines %v", log.lines)
		}
	})

	t.Run("interactive claude backend stays headless for non-claude adapter", func(t *testing.T) {
		oldTTY := isStdinTerminal
		isStdinTerminal = func() bool { return true }
		defer func() { isStdinTerminal = oldTTY }()

		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive-claude"
		step := model.Step{ID: "s", CLI: "codex", Mode: model.ModeAutonomous, Prompt: "implement feature", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if outcome != OutcomeSuccess {
			t.Fatalf("outcome = %q, want success", outcome)
		}
		if len(runner.calls) != 1 {
			t.Fatalf("expected autonomous codex RunAgent call, got %d", len(runner.calls))
		}
		if !containsArg(runner.calls[0], "exec") {
			t.Fatalf("expected codex exec headless args, got %v", runner.calls[0])
		}
	})

	t.Run("interactive mode ignores autonomous backend", func(t *testing.T) {
		var interactiveCalls [][]string
		oldRunner := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			interactiveCalls = append(interactiveCalls, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		oldTTY := isStdinTerminal
		isStdinTerminal = func() bool { return true }
		defer func() {
			interactiveRunnerFn = oldRunner
			isStdinTerminal = oldTTY
		}()

		runner := &mockRunner{}
		ctx := makeCtx()
		ctx.AutonomousBackend = "interactive"
		step := model.Step{ID: "s", Mode: model.ModeInteractive, Prompt: "review code", Session: model.SessionNew}
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		for _, arg := range interactiveCalls[0] {
			if strings.Contains(arg, "autonomously") {
				t.Fatalf("did not expect autonomy instructions for plain interactive step, got %q", arg)
			}
		}
	})

	t.Run("interactive step includes step prefix with step ID", func(t *testing.T) {
		var capturedArgs [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			capturedArgs = append(capturedArgs, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "my-step", Mode: model.ModeInteractive, Prompt: "do the task", Session: model.SessionNew}
		ExecuteAgentStep(&step, makeCtx(), runner, &mockLogger{})
		args := capturedArgs[0]
		for i, a := range args {
			if a == "--append-system-prompt" && i+1 < len(args) {
				sysPrompt := args[i+1]
				if !strings.Contains(sysPrompt, "my-step") {
					t.Fatalf("expected step ID in prefix, got %q", sysPrompt)
				}
				if !strings.Contains(sysPrompt, "announce that you are starting") {
					t.Fatalf("expected announcement instruction in prefix, got %q", sysPrompt)
				}
				return
			}
		}
		t.Fatalf("expected --append-system-prompt, got %v", args)
	})

	t.Run("fresh interactive step includes workflow name and description", func(t *testing.T) {
		var capturedArgs [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			capturedArgs = append(capturedArgs, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "specs", Mode: model.ModeInteractive, Prompt: "write specs", Session: model.SessionNew}
		ctx := makeCtx()
		ctx.WorkflowName = "plan-change"
		ctx.WorkflowDescription = "Plan a change"
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		args := capturedArgs[0]
		for i, a := range args {
			if a == "--append-system-prompt" && i+1 < len(args) {
				sysPrompt := args[i+1]
				if !strings.Contains(sysPrompt, "plan-change") {
					t.Fatalf("expected workflow name in prefix, got %q", sysPrompt)
				}
				if !strings.Contains(sysPrompt, "Plan a change") {
					t.Fatalf("expected workflow description in prefix, got %q", sysPrompt)
				}
				return
			}
		}
		t.Fatalf("expected --append-system-prompt, got %v", args)
	})

	t.Run("session resume step does not include workflow description", func(t *testing.T) {
		var capturedArgs [][]string
		oldFn := interactiveRunnerFn
		interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
			capturedArgs = append(capturedArgs, args)
			return interactive.DirectResult{Completed: true}, nil
		}
		defer func() { interactiveRunnerFn = oldFn }()

		runner := &mockRunner{}
		step := model.Step{ID: "specs", Mode: model.ModeInteractive, Prompt: "write specs", Session: model.SessionResume}
		ctx := makeCtx()
		ctx.WorkflowName = "plan-change"
		ctx.WorkflowDescription = "Plan a change"
		ctx.SessionIDs["specs"] = "existing-session"
		ctx.LastSessionStepID = "specs"
		ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		args := capturedArgs[0]
		if containsArg(args, "--append-system-prompt") {
			t.Fatalf("unexpected --append-system-prompt on resume: %v", args)
		}
		prompt := args[len(args)-1]
		if strings.Contains(prompt, "Plan a change") {
			t.Fatalf("expected no workflow description in resumed step prefix, got %q", prompt)
		}
		if !strings.Contains(prompt, "specs") || !strings.Contains(prompt, "write specs") {
			t.Fatalf("expected step ID and instructions in resumed prompt, got %q", prompt)
		}
	})
}

func claudeUsageOutput(result string, cost float64) string {
	return `{"type":"system","subtype":"init","model":"claude-sonnet-4-6"}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"` + result + `"}]}}` + "\n" +
		fmt.Sprintf(`{"type":"result","result":%q,"total_cost_usd":%g,"usage":{"input_tokens":10,"cache_read_input_tokens":20,"cache_creation_input_tokens":3,"output_tokens":4}}`, result, cost) + "\n"
}

func claudeResultOutput(result string) string {
	return fmt.Sprintf(`{"type":"result","result":%q}`, result) + "\n"
}

// withFakeClaudeHome redirects $HOME to a test-scoped temp dir and returns
// the encoded Claude projects directory for the current working directory.
// The caller can then plant transcript files under the returned path to
// simulate the presence or absence of a Claude session on disk.
func withFakeClaudeHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	replacer := strings.NewReplacer("/", "-", ".", "-", "_", "-")
	encoded := replacer.Replace(abs)
	projects := filepath.Join(tmp, ".claude", "projects", encoded)
	if err := os.MkdirAll(projects, 0o755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}
	return projects
}

// withFakeClaudeSession sets up a fake Claude home and plants an empty
// transcript for sessionID so that ClaudeAdapter.SessionExists reports true.
func withFakeClaudeSession(t *testing.T, sessionID string) {
	t.Helper()
	projects := withFakeClaudeHome(t)
	transcript := filepath.Join(projects, sessionID+".jsonl")
	if err := os.WriteFile(transcript, nil, 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
}

// assertAttemptRecorded checks what an interrupted attempt left before a
// resume reads it: the step's session, and whether the attempt started it.
// Without it, a J5.3 resume test passes even when the attempt's session was
// never recorded, since there is then nothing to reattach to.
func assertAttemptRecorded(t *testing.T, ctx *model.ExecutionContext, step *model.Step, id string, started bool) {
	t.Helper()
	if ctx.SessionIDs[step.ID] != id {
		t.Fatalf("after the attempt, sessions = %v, want %s on %s", ctx.SessionIDs, step.ID, id)
	}
	if model.IsNamedSession(step.Session) && ctx.NamedSessions[string(step.Session)] != id {
		t.Fatalf("after the attempt, named sessions = %v, want %s on %s", ctx.NamedSessions, step.Session, id)
	}
	want := ""
	if started {
		want = id
	}
	if got := ctx.StartedSessions[stepPathString(ctx, step)]; got != want {
		t.Fatalf("after the attempt, started sessions = %v, want %q for %s", ctx.StartedSessions, want, step.ID)
	}
}

func argValue(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func containsArg(args []string, target string) bool {
	for _, a := range args {
		if a == target {
			return true
		}
	}
	return false
}

func TestCompletionInstructionQuotesExecutablePath(t *testing.T) {
	prompt := completionInstruction("/Applications/ProdCaptain Tools/bin/prodcaptain")
	want := "`'/Applications/ProdCaptain Tools/bin/prodcaptain' step complete`"
	if !strings.Contains(prompt, want) {
		t.Fatalf("completion instruction = %q, want rendered command %q", prompt, want)
	}
}

func TestCompletionInstructionRejectsInvalidExecutable(t *testing.T) {
	for _, executable := range []string{"", "relative/prodcaptain"} {
		if got := completionInstruction(executable); got != "" {
			t.Fatalf("completionInstruction(%q) = %q, want empty", executable, got)
		}
	}
}

func TestCompletionExecutableUsesConfiguredProdCaptain(t *testing.T) {
	override := writeExecutableFixture(t)
	t.Setenv("PRODCAPTAIN_EXECUTABLE", override)

	got, err := completionExecutableForContext(agentcli.ContextInteractive)
	if err != nil {
		t.Fatalf("completionExecutableForContext() error = %v", err)
	}
	if got != override {
		t.Fatalf("completionExecutableForContext() = %q, want %q", got, override)
	}
}

func TestBuildStepInvocationFailsWhenInteractiveCompletionExecutableCannotBeResolved(t *testing.T) {
	original := osExecutableFn
	osExecutableFn = func() (string, error) { return "", errors.New("executable unavailable") }
	t.Cleanup(func() { osExecutableFn = original })
	t.Setenv("PRODCAPTAIN_EXECUTABLE", "")

	step := &model.Step{ID: "implement"}
	ctx := &model.ExecutionContext{}
	profile := &config.ResolvedAgent{}
	adapter := &spawnEnvAdapter{}

	_, _, _, err := buildStepInvocation(step, ctx, profile, adapter, "prompt", "", false, agentcli.ContextInteractive)
	if err == nil || !strings.Contains(err.Error(), "resolve completion executable") || !strings.Contains(err.Error(), "executable unavailable") {
		t.Fatalf("buildStepInvocation error = %v, want completion executable resolution failure", err)
	}
}

func TestBuildStepInvocationHeadlessDoesNotRequireCompletionExecutable(t *testing.T) {
	original := osExecutableFn
	osExecutableFn = func() (string, error) { return "", errors.New("executable unavailable") }
	t.Cleanup(func() { osExecutableFn = original })
	t.Setenv("PRODCAPTAIN_EXECUTABLE", "")

	step := &model.Step{ID: "implement"}
	adapter := &spawnEnvAdapter{}
	_, _, _, err := buildStepInvocation(step, &model.ExecutionContext{}, &config.ResolvedAgent{}, adapter, "prompt", "", false, agentcli.ContextAutonomousHeadless)
	if err != nil {
		t.Fatalf("buildStepInvocation() error = %v", err)
	}
	if adapter.input.CompletionCommand != nil {
		t.Fatalf("headless completion command = %+v, want nil", adapter.input.CompletionCommand)
	}
	if strings.Contains(adapter.input.Prompt, "step complete") {
		t.Fatalf("headless prompt unexpectedly contains completion instruction: %q", adapter.input.Prompt)
	}
}

// A headless edit step with the check tool grants its agent `prodcaptain check
// <id>`, one without it doesn't, and each grants `prodcaptain handoff validate`,
// which checks its handoff (#175), and `prodcaptain plan check`, which checks a
// plan it writes (#260); a read-only step grants none of them.
func TestBuildStepInvocationGrantsTheCheckCommand(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "prodcaptain")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRODCAPTAIN_EXECUTABLE", executable)
	for _, tools := range []model.RunnerTools{{model.RunnerToolCheck}, nil} {
		step := &model.Step{ID: "implement", Tools: tools}
		args, _, _, err := buildStepInvocation(step, &model.ExecutionContext{}, &config.ResolvedAgent{}, &agentcli.ClaudeAdapter{}, "prompt", "", false, agentcli.ContextAutonomousHeadless)
		if err != nil {
			t.Fatal(err)
		}
		var granted []string
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--allowedTools" {
				granted = append(granted, args[i+1])
			}
		}
		want := []string{"Bash(" + executable + " handoff validate:*)", "Bash(" + executable + " plan check:*)"}
		if tools != nil {
			want = append([]string{"Bash(" + executable + " check:*)"}, want...)
		}
		if !slices.Equal(granted, want) {
			t.Errorf("tools %v: granted %q; want %q", tools, granted, want)
		}
	}
	readOnly := &model.Step{ID: "review", ReadOnly: &model.ReadOnly{}}
	adapter := &spawnEnvAdapter{}
	if _, _, _, err := buildStepInvocation(readOnly, &model.ExecutionContext{}, &config.ResolvedAgent{}, adapter, "prompt", "", false, agentcli.ContextAutonomousHeadless); err != nil {
		t.Fatal(err)
	}
	for _, c := range adapter.input.RunnerCommands {
		if c.Kind == agentcli.RunnerCommandHandoffValidate || c.Kind == agentcli.RunnerCommandPlanCheck {
			t.Errorf("a read-only step is granted %v", c.Args())
		}
	}
}

func TestBuildAdapterInputClaudeResumedStepDeliversCurrentInstructions(t *testing.T) {
	for _, tc := range []struct {
		name            string
		session         model.SessionStrategy
		workflowResumed bool
	}{
		{name: "session reuse", session: model.SessionResume},
		{name: "workflow resume", session: model.SessionResume, workflowResumed: true},
		{name: "named shared session", session: "lead-agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := &model.Step{ID: "step2", Session: tc.session}
			ctx := &model.ExecutionContext{WorkflowResumed: tc.workflowResumed}
			input := buildAdapterInput(step, ctx, &config.ResolvedAgent{}, &agentcli.ClaudeAdapter{},
				"STEP2-SENTINEL", "session-abc", true, agentcli.ContextInteractive, "/bin/prodcaptain")
			if input.SystemPrompt != "" {
				t.Fatalf("SystemPrompt = %q, want empty on resume", input.SystemPrompt)
			}
			if !strings.Contains(input.Prompt, "STEP2-SENTINEL") || !strings.Contains(input.Prompt, "step complete") {
				t.Fatalf("resumed user prompt lacks current instructions or completion command: %q", input.Prompt)
			}
		})
	}
}

func TestBuildStepInvocationClaudeResumeUsesUserPrompt(t *testing.T) {
	step := &model.Step{ID: "step2", Session: model.SessionResume}
	args, _, _, err := buildStepInvocation(step, &model.ExecutionContext{}, &config.ResolvedAgent{},
		&agentcli.ClaudeAdapter{}, "STEP2-SENTINEL", "session-abc", true, agentcli.ContextInteractive)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := argValue(args, "--resume"); !ok || got != "session-abc" {
		t.Fatalf("resume args = %v, want --resume session-abc", args)
	}
	if containsArg(args, "--append-system-prompt") {
		t.Fatalf("resumed Claude args contain --append-system-prompt: %v", args)
	}
	if prompt := args[len(args)-1]; !strings.Contains(prompt, "STEP2-SENTINEL") || !strings.Contains(prompt, "step complete") {
		t.Fatalf("resumed positional prompt = %q, want step instructions and completion command", prompt)
	}
}

func TestExecuteAgentStepDoesNotStartWhenCompletionExecutableCannotBeResolved(t *testing.T) {
	original := osExecutableFn
	osExecutableFn = func() (string, error) { return "", errors.New("executable unavailable") }
	t.Cleanup(func() { osExecutableFn = original })
	t.Setenv("PRODCAPTAIN_EXECUTABLE", "")

	runner := &mockRunner{}
	auditLog := &recordingAuditLogger{}
	ctx := makeCtx()
	ctx.AuditLogger = auditLog
	step := &model.Step{ID: "implement", CLI: "claude", Mode: model.ModeInteractive, Prompt: "do it", Session: model.SessionNew}

	outcome, err := ExecuteAgentStep(step, ctx, runner, &mockLogger{})
	if err != nil {
		t.Fatalf("ExecuteAgentStep() error = %v", err)
	}
	if outcome != OutcomeFailed {
		t.Fatalf("ExecuteAgentStep() outcome = %v, want failed", outcome)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("runner calls = %d, want 0", len(runner.calls))
	}
	if event := findAuditEvent(auditLog.events, audit.EventStepStart); event != nil {
		t.Fatalf("unexpected step_start event: %+v", event)
	}
}

type spawnEnvAdapter struct {
	env     []string
	err     error
	workdir string
	runID   string
	input   *agentcli.BuildArgsInput
}

func (a *spawnEnvAdapter) BuildArgs(input *agentcli.BuildArgsInput) []string {
	cloned := *input
	a.input = &cloned
	return []string{"fake"}
}
func (a *spawnEnvAdapter) DiscoverSessionID(*agentcli.DiscoverOptions) string { return "" }
func (a *spawnEnvAdapter) SupportsSystemPrompt() bool                         { return false }
func (a *spawnEnvAdapter) ProbeModel(string, string) (agentcli.ProbeStrength, error) {
	return agentcli.BinaryOnly, nil
}
func (a *spawnEnvAdapter) SpawnEnv(input *agentcli.BuildArgsInput) ([]string, error) {
	a.workdir = input.Workdir
	a.runID = input.RunID
	return a.env, a.err
}

func TestBuildStepInvocationCollectsSpawnEnv(t *testing.T) {
	step := &model.Step{ID: "implement", Workdir: "/repo/project"}
	ctx := &model.ExecutionContext{SessionDir: filepath.Join(t.TempDir(), "run-123")}
	profile := &config.ResolvedAgent{}

	adapter := &spawnEnvAdapter{env: []string{"CURSOR_CONFIG_DIR=/private/dir"}}
	_, spawnEnv, _, err := buildStepInvocation(step, ctx, profile, adapter, "prompt", "", false, agentcli.ContextInteractive)
	if err != nil {
		t.Fatalf("buildStepInvocation: %v", err)
	}
	if diff := cmp.Diff(adapter.env, spawnEnv); diff != "" {
		t.Fatalf("spawn env mismatch (-want +got):\n%s", diff)
	}
	if adapter.workdir != "/repo/project" {
		t.Fatalf("adapter received workdir %q, want step workdir for project-level config discovery", adapter.workdir)
	}
	if adapter.runID != "run-123" {
		t.Fatalf("adapter received run ID %q, want run-scoped process-local configuration", adapter.runID)
	}
	if adapter.input.CompletionCommand == nil {
		t.Fatal("interactive invocation completion command = nil")
	}
	if command := adapter.input.CompletionCommand.ShellCommand(); !strings.Contains(adapter.input.Prompt, command) {
		t.Fatalf("interactive prompt %q does not contain completion command %q", adapter.input.Prompt, command)
	}

	failing := &spawnEnvAdapter{err: errors.New("prepare config: boom")}
	if _, _, _, err := buildStepInvocation(step, ctx, profile, failing, "prompt", "", false, agentcli.ContextInteractive); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("buildStepInvocation error = %v, want spawn env failure", err)
	}
}

func TestProdCaptainExecutableIgnoresInvalidOverride(t *testing.T) {
	fallback, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	nonExecutable := filepath.Join(dir, "not-executable")
	if err := os.WriteFile(nonExecutable, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"missing path":        filepath.Join(dir, "does-not-exist"),
		"directory":           dir,
		"non-executable file": nonExecutable,
	}
	for name, override := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PRODCAPTAIN_EXECUTABLE", override)
			got, err := prodcaptainExecutable()
			if err != nil {
				t.Fatalf("prodcaptainExecutable() error = %v", err)
			}
			if got != fallback {
				t.Fatalf("prodcaptainExecutable() = %q, want fallback %q", got, fallback)
			}
		})
	}
}

func TestProdCaptainExecutableUsesValidOverride(t *testing.T) {
	override := writeExecutableFixture(t)
	t.Setenv("PRODCAPTAIN_EXECUTABLE", override)

	got, err := prodcaptainExecutable()
	if err != nil {
		t.Fatalf("prodcaptainExecutable() error = %v", err)
	}
	if got != override {
		t.Fatalf("prodcaptainExecutable() = %q, want %q", got, override)
	}
}

// writeExecutableFixture creates a real executable file at a path containing a
// space, mirroring installs under directories like "ProdCaptain".
func writeExecutableFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ProdCaptain", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "prodcaptain")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil { // #nosec G306 -- the fixture must be executable
		t.Fatal(err)
	}
	return path
}

func assertControlCompletionInstruction(t *testing.T, prompt string) {
	t.Helper()
	for _, phrase := range []string{"step complete", "absolute path", "control channel", "You MUST run", "Do not merely", "separate shell words"} {
		if !strings.Contains(prompt, phrase) {
			t.Fatalf("expected control-channel completion guidance %q in prompt, got %q", phrase, prompt)
		}
	}
	for _, disallowed := range []string{"signal-continuation", "printf"} {
		if strings.Contains(prompt, disallowed) {
			t.Fatalf("completion instruction should use the control client, got %q", prompt)
		}
	}
}

func TestBuildAgentPromptAutomaticallyPrependsIntakeHandoffToFirstAgent(t *testing.T) {
	t.Parallel()

	step := &model.Step{ID: "plan", Prompt: "Plan the change."}
	ctx := &model.ExecutionContext{
		Params:                map[string]string{},
		CapturedVariables:     map[string]model.CapturedValue{},
		IntakeHandoffContents: "Goal: update the harness.\nConstraint: keep the change small.",
	}

	prompt, err := buildAgentPrompt(step, ctx, true)
	if err != nil {
		t.Fatalf("buildAgentPrompt() error = %v", err)
	}
	for _, want := range []string{
		"Context from the intake conversation",
		"Goal: update the harness.",
		"Constraint: keep the change small.",
		"Plan the change.",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt = %q, want %q", prompt, want)
		}
	}
}

func TestBuildAgentPromptDoesNotRepeatDeliveredIntakeHandoff(t *testing.T) {
	t.Parallel()

	step := &model.Step{ID: "review", Prompt: "Review the change."}
	ctx := &model.ExecutionContext{
		Params:                map[string]string{},
		CapturedVariables:     map[string]model.CapturedValue{},
		IntakeHandoffContents: "Goal: update the harness.",
	}

	prompt, err := buildAgentPrompt(step, ctx, false)
	if err != nil {
		t.Fatalf("buildAgentPrompt() error = %v", err)
	}
	if strings.Contains(prompt, ctx.IntakeHandoffContents) {
		t.Fatalf("later prompt repeated intake handoff: %q", prompt)
	}
}

func TestExecuteAgentStepCoordinatesIntakeHandoffAcrossConcurrentContexts(t *testing.T) {
	t.Parallel()
	root := makeCtx()
	root.IntakeHandoffContents = "Goal: update the harness."
	root.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{
		"lead": {DefaultMode: "autonomous", CLI: "claude", Model: "sonnet"},
	}}
	first := model.NewSubWorkflowContext(root, &model.SubWorkflowContextOptions{StepID: "first"})
	second := model.NewSubWorkflowContext(root, &model.SubWorkflowContextOptions{StepID: "second"})
	// Isolate unrelated one-shot parent bookkeeping while retaining the shared
	// run-scoped intake tracker that this test exercises. StartedSessions is
	// isolated too: contexts share it by reference, the engine runs one step
	// at a time, and only this test runs two at once, so two agent steps
	// writing it together would be a test-made race (concurrent map writes).
	first.ParentContext = nil
	second.ParentContext = nil
	first.StartedSessions = map[string]string{}
	second.StartedSessions = map[string]string{}
	runner := newSynchronizedAgentRunner()
	steps := []model.Step{
		{ID: "first", Agent: "lead", Session: model.SessionNew, Mode: model.ModeAutonomous, Prompt: "First task."},
		{ID: "second", Agent: "lead", Session: model.SessionNew, Mode: model.ModeAutonomous, Prompt: "Second task."},
	}
	contexts := []*model.ExecutionContext{first, second}
	var workers sync.WaitGroup
	for i := range steps {
		workers.Add(1)
		go func() {
			defer workers.Done()
			outcome, err := ExecuteAgentStep(&steps[i], contexts[i], runner, &mockLogger{})
			if err != nil || outcome != OutcomeSuccess {
				t.Errorf("ExecuteAgentStep() = (%q, %v), want success", outcome, err)
			}
		}()
	}
	workers.Wait()

	runner.mu.Lock()
	defer runner.mu.Unlock()
	count := 0
	for _, args := range runner.calls {
		count += strings.Count(strings.Join(args, "\n"), root.IntakeHandoffContents)
	}
	if count != 1 {
		t.Fatalf("intake handoff delivery count = %d, want 1; calls: %#v", count, runner.calls)
	}
}

func TestStepBackendResolutionMatrix(t *testing.T) {
	old := isStdinTerminal
	defer func() { isStdinTerminal = old }()
	type resolutionCase struct {
		mode                   model.StepMode
		backend, setting, name string
		tty, capture           bool
	}
	var cases []resolutionCase
	for _, mode := range []model.StepMode{model.ModeAutonomous, model.ModeInteractive, ""} {
		for _, backend := range []string{"", "headless", "interactive", "interactive-claude"} {
			for _, setting := range []string{"", "headless", "interactive", "interactive-claude"} {
				for _, name := range []string{"claude", "codex"} {
					for _, tty := range []bool{false, true} {
						for _, capture := range []bool{false, true} {
							cases = append(cases, resolutionCase{mode, backend, setting, name, tty, capture})
						}
					}
				}
			}
		}
	}
	for _, tc := range cases {
		mode, backend, setting, name, tty, capture := tc.mode, tc.backend, tc.setting, tc.name, tc.tty, tc.capture
		t.Run(fmt.Sprintf("%s/%s/%s/%s/tty=%t/capture=%t", mode, backend, setting, name, tty, capture), func(t *testing.T) {
			isStdinTerminal = func() bool { return tty }
			ctx := makeCtx()
			ctx.AutonomousBackend = setting
			step := &model.Step{AutonomousBackend: backend}
			if capture {
				step.Capture = "out"
			}
			effective := backend
			if effective == "" {
				effective = setting
			}
			wantsInteractive := effective == "interactive" || effective == "interactive-claude" && name == "claude"
			want := agentcli.ContextAutonomousHeadless
			reason := ""
			if mode != model.ModeAutonomous {
				switch {
				case backend != "":
					reason = "requires autonomous mode"
				default:
					want = agentcli.ContextInteractive
				}
			} else if wantsInteractive {
				if backend != "" {
					switch {
					case capture:
						reason = "capture"
					case !tty:
						reason = "TTY"
					default:
						want = agentcli.ContextAutonomousInteractive
					}
				} else if !capture && tty {
					want = agentcli.ContextAutonomousInteractive
				}
			}
			log := &mockLogger{}
			got, err := resolveInvocationContext(step, mode, ctx, name, log)
			if reason != "" {
				if err == nil || !strings.Contains(err.Error(), reason) {
					t.Fatalf("error=%v, want %s", err, reason)
				}
			} else if err != nil || got != want {
				t.Fatalf("context=%v error=%v, want %v", got, err, want)
			}
			warning := mode == model.ModeAutonomous && backend == "" && wantsInteractive && !capture && !tty
			if strings.Contains(strings.Join(log.lines, ""), "falling back") != warning {
				t.Fatalf("unexpected warning: %v", log.lines)
			}
		})
	}
}

func TestStepBackendFailureBeforeLaunch(t *testing.T) {
	oldTTY, oldRunner := isStdinTerminal, interactiveRunnerFn
	defer func() { isStdinTerminal = oldTTY; interactiveRunnerFn = oldRunner }()
	interactiveRunnerFn = func([]string, directRunOptions) (interactive.DirectResult, error) {
		t.Fatal("interactive process started")
		return interactive.DirectResult{}, nil
	}
	for _, backend := range []string{"interactive", "interactive-claude", "headless"} {
		for _, reason := range []string{"TTY", "capture", "requires autonomous mode"} {
			if backend == "headless" && reason != "requires autonomous mode" {
				continue
			}
			t.Run(backend+"/"+reason, func(t *testing.T) {
				ctx := makeCtx()
				step := &model.Step{ID: "required", Prompt: "work", Mode: model.ModeAutonomous, AutonomousBackend: backend}
				isStdinTerminal = func() bool { return reason != "TTY" }
				switch reason {
				case "capture":
					step.Capture = "out"
				case "requires autonomous mode":
					step.Mode = ""
					step.Session = model.SessionNew
					step.Agent = "worker"
					ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{"worker": {DefaultMode: "interactive", CLI: "claude"}}}
				}
				auditLog := &recordingAuditLogger{}
				ctx.AuditLogger = auditLog
				runner := &mockRunner{}
				log := &mockLogger{}
				outcome, err := ExecuteAgentStep(step, ctx, runner, log)
				if err != nil || outcome != OutcomeFailed || len(runner.calls) != 0 {
					t.Fatalf("outcome=%v err=%v calls=%v", outcome, err, runner.calls)
				}
				for _, text := range []string{"required", reason} {
					if !strings.Contains(strings.Join(log.lines, ""), text) {
						t.Fatalf("missing %s: %v", text, log.lines)
					}
				}
				if start := findAuditEvent(auditLog.events, audit.EventStepStart); start != nil {
					if _, ok := start.Data["prompt"]; ok {
						t.Fatal("emitted agent start")
					}
				}
				end := findAuditEvent(auditLog.events, audit.EventStepEnd)
				if end == nil {
					t.Fatal("missing failure event")
				}
				usage, ok := end.Data["usage"].(model.UsageRecord)
				if !ok || usage.Reason != model.UnavailableNotInvoked {
					t.Fatalf("usage=%v", end.Data["usage"])
				}
			})
		}
	}
}

func TestExecuteAgentStepBackendOverride(t *testing.T) {
	oldTTY, oldRunner := isStdinTerminal, interactiveRunnerFn
	defer func() { isStdinTerminal = oldTTY; interactiveRunnerFn = oldRunner }()
	isStdinTerminal = func() bool { return true }
	var calls [][]string
	interactiveRunnerFn = func(args []string, _ directRunOptions) (interactive.DirectResult, error) {
		calls = append(calls, args)
		return interactive.DirectResult{Completed: true}, nil
	}
	ctx := makeCtx()
	ctx.AutonomousBackend = "headless"
	step := &model.Step{ID: "override", Prompt: "work", Mode: model.ModeAutonomous, AutonomousBackend: "interactive", Session: model.SessionNew}
	runner := &mockRunner{}
	outcome, err := ExecuteAgentStep(step, ctx, runner, &mockLogger{})
	if err != nil || outcome != OutcomeSuccess || len(runner.calls) != 0 || len(calls) != 1 {
		t.Fatalf("outcome=%v err=%v headless=%v interactive=%v", outcome, err, runner.calls, calls)
	}
	args := calls[0]
	if containsArg(args, "-p") || !containsArg(args, "acceptEdits") || !containsArg(args, "AskUserQuestion") {
		t.Fatalf("wrong interactive autonomy args: %v", args)
	}
	prompt := ""
	for i, arg := range args {
		if arg == "--append-system-prompt" && i+1 < len(args) {
			prompt = args[i+1]
		}
	}
	if !strings.Contains(prompt, autonomyPreamble) {
		t.Fatalf("missing autonomy preamble: %s", prompt)
	}
	assertControlCompletionInstruction(t, prompt)
	if ctx.AutonomousBackend != "headless" {
		t.Fatal("modified user backend")
	}
}

// J5.3: the role resume --role recorded is taken by the step at its path
// only, once, and each agent step reports the role it started as, and the
// CLI and model it started on, once its agent has started: a step the resume reaches first, at another path, runs
// as its own, and so does the named step when it runs again.
func TestResumeRoleOnlyAtItsPath(t *testing.T) {
	t.Parallel()
	ctx := makeCtx()
	ctx.WorkflowResumed = true // as a resume starts
	var started []string
	ctx.ResumeRole, ctx.ResumeRolePath = "reviewer", "draft"
	ctx.AgentStarted = func(path string, run model.AgentRun) {
		started = append(started, path+" as "+run.Role+" on "+run.CLI+" "+run.Model)
	}
	out := `{"type":"result","subtype":"success","result":"done"}` + "\n"
	for _, id := range []string{"other", "draft", "draft"} {
		step := model.Step{ID: id, Mode: model.ModeAutonomous, Prompt: "p", Session: model.SessionNew, Agent: "drafter", CLI: "claude", Model: "claude-sonnet-5-5"}
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: out}}}
		if outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeSuccess {
			t.Fatalf("ExecuteAgentStep(%s) = (%q, %v), want success", id, outcome, err)
		}
		if id == "other" && ctx.ResumeRole != "reviewer" {
			t.Fatalf("after %s: role %q; want the role still pending for draft", id, ctx.ResumeRole)
		}
	}
	on := " on claude claude-sonnet-5-5"
	want := []string{"other as drafter" + on, "draft as reviewer" + on, "draft as drafter" + on}
	if !slices.Equal(started, want) || ctx.ResumeRole != "" || ctx.StepRole != "" {
		t.Errorf("started %q, role %q, step role %q; want %q, the role taken once, by the first draft", started, ctx.ResumeRole, ctx.StepRole, want)
	}
}

// E3 and ADR-009 (#94): attach runs an interactive agent leaf inside a group
// through a nested --until exactly once. The group starts no other member and
// saves the next one as pending; resuming the group from that saved entry
// runs only that member, never the leaf again.
func TestStopAfterInteractiveAgentLeafInGroup(t *testing.T) {
	oldRunner, oldTTY := interactiveRunnerFn, isStdinTerminal
	t.Cleanup(func() { interactiveRunnerFn, isStdinTerminal = oldRunner, oldTTY })
	var launches int
	interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
		launches++
		return interactive.DirectResult{Completed: true}, nil
	}
	isStdinTerminal = func() bool { return true }
	group := model.Step{ID: "g", Steps: []model.Step{
		{ID: "prep", Command: "echo prep"},
		{ID: "ask", Mode: model.ModeInteractive, Prompt: "plan", Session: model.SessionNew},
		{ID: "sibling", Command: "echo sibling"},
	}}

	ctx := makeCtx()
	ctx.Halt = model.NewHaltState([]string{"g", "ask"})
	runner := &mockRunner{}
	outcome, err := DispatchStep(&group, ctx, runner, &mockGlob{}, &mockLogger{})
	if err != nil || outcome != OutcomeAborted {
		t.Fatalf("DispatchStep() = (%q, %v), want aborted after the leaf", outcome, err)
	}
	if launches != 1 || len(runner.calls) != 1 || !strings.Contains(runner.calls[0][2], "echo prep") {
		t.Fatalf("interactive launches = %d, calls = %v; want the leaf g/ask once after g/prep, and not the sibling", launches, runner.calls)
	}
	saved := ctx.LastSubWorkflowChild
	if saved == nil || saved.StepID != "sibling" || saved.Completed {
		t.Fatalf("saved group position = %+v, want sibling pending", saved)
	}

	// A normal resume hands the group its saved entry.
	resumed := makeCtx()
	resumed.ResumeChildState = saved
	resumedRunner := &mockRunner{}
	outcome, err = DispatchStep(&group, resumed, resumedRunner, &mockGlob{}, &mockLogger{})
	if err != nil || outcome != OutcomeSuccess {
		t.Fatalf("resumed DispatchStep() = (%q, %v), want success", outcome, err)
	}
	if launches != 1 || len(resumedRunner.calls) != 1 || !strings.Contains(resumedRunner.calls[0][2], "echo sibling") {
		t.Fatalf("resume ran %v with %d interactive launches; want only g/sibling, and the leaf not again", resumedRunner.calls, launches)
	}
}
