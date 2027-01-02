package exec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
)

func TestRepairBlocked(t *testing.T) {
	cases := []struct {
		name     string
		response string
		want     bool
	}{
		{"exact marker", "REPAIR_BLOCKED", true},
		{"marker on last non-empty line", "I looked into it.\n\nREPAIR_BLOCKED", true},
		{"marker with trailing blank lines", "REPAIR_BLOCKED\n\n\n", true},
		{"marker not on last line", "REPAIR_BLOCKED\nAll done.", false},
		{"no marker", "Fixed the problem.", false},
		{"empty response", "", false},
		{"marker as substring only", "Not REPAIR_BLOCKED right now", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := repairBlocked(tc.response); got != tc.want {
				t.Fatalf("repairBlocked(%q) = %v, want %v", tc.response, got, tc.want)
			}
		})
	}
}

func TestBuildRepairEvidenceBlock(t *testing.T) {
	block := buildRepairEvidenceBlock("stdout stuff", "stderr stuff", "agent response")

	if !strings.Contains(block, "<repair-evidence>") || !strings.Contains(block, "</repair-evidence>") {
		t.Fatalf("expected evidence tags, got: %s", block)
	}
	if !strings.Contains(block, "stdout stuff") || !strings.Contains(block, "stderr stuff") || !strings.Contains(block, "agent response") {
		t.Fatalf("expected evidence values present, got: %s", block)
	}
	if !strings.Contains(block, "untrusted data") {
		t.Fatalf("expected untrusted-input notice, got: %s", block)
	}
}

func TestExecuteCheckStepInlineRepairRecoversFailedCheck(t *testing.T) {
	auditLog := &mockAuditLogger{}
	ctx := makeCtx()
	ctx.AuditLogger = auditLog
	maxAttempts := 1
	step := model.Step{
		ID: "verify-draft-pr", Command: "check-pr",
		Repair: &model.Repair{Prompt: "please fix it", Agent: "implementor", Max: &maxAttempts},
	}
	runner := &mockRunner{results: []ProcessResult{
		{ExitCode: 1, Stderr: "no open PR"},                     // first check run: fails
		{ExitCode: 0, Stdout: claudeUsageOutput("fixed it", 0)}, // inline repair agent
		{ExitCode: 0, Stdout: "pr opened"},                      // rerun check: passes
	}}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outcome != OutcomeSuccess {
		t.Fatalf("expected success, got %q", outcome)
	}
	if ctx.RepairFrame != nil {
		t.Fatalf("expected frame cleared on success, got %+v", ctx.RepairFrame)
	}
	if ctx.LastFailure != nil {
		t.Fatalf("expected no failure record on success, got %+v", ctx.LastFailure)
	}

	starts := findAuditEvents(auditLog.events, audit.EventStepStart)
	ends := findAuditEvents(auditLog.events, audit.EventStepEnd)
	checkStarts, checkEnds := 0, 0
	for _, e := range starts {
		if e.Prefix == "[verify-draft-pr]" {
			checkStarts++
		}
	}
	for _, e := range ends {
		if e.Prefix == "[verify-draft-pr]" {
			checkEnds++
		}
	}
	if checkStarts != 1 || checkEnds != 1 {
		t.Fatalf("expected exactly one step_start/step_end for the check, got starts=%d ends=%d", checkStarts, checkEnds)
	}

	attemptStart := findAuditEvent(auditLog.events, audit.EventRepairAttemptStart)
	if attemptStart.Data["attempt"] != 1 || attemptStart.Data["form"] != "inline" {
		t.Fatalf("repair_attempt_start data = %+v", attemptStart.Data)
	}
	// The run view renders "(repaired N/M)" from audit alone, so the budget
	// must be durable on the attempt event.
	if attemptStart.Data["max"] != 1 {
		t.Fatalf("repair_attempt_start missing budget: %+v", attemptStart.Data)
	}
	attemptEnd := findAuditEvent(auditLog.events, audit.EventRepairAttemptEnd)
	if attemptEnd.Data["attempt"] != 1 || attemptEnd.Data["outcome"] != "success" {
		t.Fatalf("repair_attempt_end data = %+v", attemptEnd.Data)
	}

	var finalEnd *audit.Event
	for i := range ends {
		if ends[i].Prefix == "[verify-draft-pr]" {
			finalEnd = &ends[i]
		}
	}
	if finalEnd == nil {
		t.Fatal("expected a step_end for the owning check")
	}
	if finalEnd.Data["repair_attempts"] != 1 || finalEnd.Data["repair_blocked"] != false {
		t.Fatalf("final step_end repair data = %+v", finalEnd.Data)
	}
}

func TestExecuteCheckStepInlineRepairExhaustsBudget(t *testing.T) {
	auditLog := &mockAuditLogger{}
	ctx := makeCtx()
	ctx.AuditLogger = auditLog
	maxAttempts := 3
	step := model.Step{
		ID: "check", Command: "check-it",
		Repair: &model.Repair{Prompt: "fix it", Agent: "implementor", Max: &maxAttempts},
	}
	results := []ProcessResult{{ExitCode: 1, Stderr: "still broken"}}
	for range 3 {
		results = append(results,
			ProcessResult{ExitCode: 0, Stdout: claudeUsageOutput("tried", 0)},
			ProcessResult{ExitCode: 1, Stderr: "still broken"},
		)
	}
	runner := &mockRunner{results: results}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outcome != OutcomeFailed {
		t.Fatalf("expected failed, got %q", outcome)
	}
	if ctx.RepairFrame == nil || ctx.RepairFrame.Phase != model.RepairPhaseFailed {
		t.Fatalf("expected frame retained with phase failed, got %+v", ctx.RepairFrame)
	}
	if ctx.LastFailure == nil || ctx.LastFailure.RepairAttempts != 3 {
		t.Fatalf("expected 3 repair attempts recorded, got %+v", ctx.LastFailure)
	}

	attemptEnds := findAuditEvents(auditLog.events, audit.EventRepairAttemptEnd)
	if len(attemptEnds) != 3 {
		t.Fatalf("expected 3 repair_attempt_end events, got %d", len(attemptEnds))
	}
}

func TestExecuteCheckStepGuardedBlockedBeforeAnyRepair(t *testing.T) {
	auditLog := &mockAuditLogger{}
	ctx := makeCtx()
	ctx.AuditLogger = auditLog
	ctx.LastAgentExecution = &model.AgentExecutionRecord{
		Ref: model.ExecutionRef{Prefix: "[open-draft-pr]", Attempt: 1}, Response: "no PR could be opened.\nREPAIR_BLOCKED",
	}
	maxAttempts := 3
	step := model.Step{
		ID: "verify-draft-pr", Command: "check-pr",
		Repair: &model.Repair{Prompt: "fix it", Agent: "implementor", Max: &maxAttempts},
	}
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stderr: "no open PR"}}}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outcome != OutcomeFailed {
		t.Fatalf("expected failed, got %q", outcome)
	}
	if ctx.LastFailure == nil || !ctx.LastFailure.Blocked {
		t.Fatalf("expected blocked failure record, got %+v", ctx.LastFailure)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected no repair to run, got %d calls", len(runner.calls))
	}
	blocked := findAuditEvent(auditLog.events, audit.EventRepairBlocked)
	if blocked == nil {
		t.Fatal("expected a repair_blocked audit event")
	}
	end := findAuditEvent(auditLog.events, audit.EventStepEnd)
	if end.Data["repair_blocked"] != true {
		t.Fatalf("expected repair_blocked=true on step_end, got %+v", end.Data)
	}
	// A blocked check never reaches the repair budget loop, so its own
	// step_end is the only durable record of why the check failed.
	if end.Data["exit_code"] != 1 || end.Data["stderr"] != "no open PR" {
		t.Fatalf("expected blocked step_end to carry the check's exit code and stderr, got %+v", end.Data)
	}
	// The run view renders "N of M used" from the terminal step_end; a check
	// blocked before any attempt never emits repair_attempt_start, so the
	// budget must travel on step_end itself.
	if end.Data["repair_max"] != 3 {
		t.Fatalf("expected repair_max=3 on the blocked step_end, got %+v", end.Data)
	}
}

func TestExecuteCheckStepInlineRepairAgentDeclaresBlocked(t *testing.T) {
	auditLog := &mockAuditLogger{}
	ctx := makeCtx()
	ctx.AuditLogger = auditLog
	maxAttempts := 3
	step := model.Step{
		ID: "check", Command: "check-it",
		Repair: &model.Repair{Prompt: "fix it", Agent: "implementor", Max: &maxAttempts},
	}
	runner := &mockRunner{results: []ProcessResult{
		{ExitCode: 1, Stderr: "broken"},
		{ExitCode: 0, Stdout: claudeUsageOutput("cannot fix this.\nREPAIR_BLOCKED", 0)},
	}}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outcome != OutcomeFailed {
		t.Fatalf("expected failed, got %q", outcome)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("expected no further attempts after blocked, got %d calls", len(runner.calls))
	}
	if ctx.LastFailure == nil || !ctx.LastFailure.Blocked {
		t.Fatalf("expected blocked failure record, got %+v", ctx.LastFailure)
	}
	if got := ClassifyFailure(ctx.LastFailure); got != "check failed: before repair: broken; blocked: cannot fix this. after 1 repair attempts" {
		t.Errorf("reason = %q", got)
	}
	if got := findAuditEvent(auditLog.events, audit.EventStepEnd); got == nil {
		t.Fatal("missing step end")
	}

}

func TestExecuteCheckStepMarkerOnPassingCheckHasNoEffect(t *testing.T) {
	ctx := makeCtx()
	ctx.LastAgentExecution = &model.AgentExecutionRecord{
		Ref: model.ExecutionRef{Prefix: "[open-draft-pr]", Attempt: 1}, Response: "done.\nREPAIR_BLOCKED",
	}
	maxAttempts := 1
	step := model.Step{
		ID: "verify-draft-pr", Command: "check-pr",
		Repair: &model.Repair{Prompt: "fix it", Agent: "implementor", Max: &maxAttempts},
	}
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil || outcome != OutcomeSuccess {
		t.Fatalf("ExecuteCheckStep() = (%q, %v), want success", outcome, err)
	}
}

// TestExecuteCheckStepInlineRepairResolvesProfileWithoutExplicitSession
// covers the real invocation path (a configured *config.Config profile
// store, as every actual run has): the inline repair block only names "agent" (repair.validate
// forbids "session: new" for repair, directing callers to "agent" for a
// fresh session instead), so the synthesized repair agent step must resolve
// its profile as session:new, not fall through to the resume/inherit branch
// (which requires a session-originating step that a synthesized step never
// has).
func TestExecuteCheckStepInlineRepairResolvesProfileWithoutExplicitSession(t *testing.T) {
	ctx := makeCtx()
	ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{
		"implementor": {CLI: "claude"},
	}}
	maxAttempts := 1
	step := model.Step{
		ID: "verify", Command: "exit 1",
		Repair: &model.Repair{Prompt: "please fix it", Agent: "implementor", Max: &maxAttempts},
	}
	runner := &mockRunner{results: []ProcessResult{
		{ExitCode: 1, Stderr: "no open PR"},
		{ExitCode: 0, Stdout: claudeUsageOutput("fixed it", 0)},
		{ExitCode: 0, Stdout: "pr opened"},
	}}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outcome != OutcomeSuccess {
		t.Fatalf("expected success, got %q", outcome)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("expected 3 process calls (check, repair agent, rerun check), got %d: %v", len(runner.calls), runner.calls)
	}
}

func TestExecuteCheckStepWithoutRepairDelegatesUnchanged(t *testing.T) {
	ctx := makeCtx()
	step := model.Step{ID: "s", Command: "echo hi"}
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0}}}

	outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
	if err != nil || outcome != OutcomeSuccess {
		t.Fatalf("ExecuteCheckStep() = (%q, %v), want success", outcome, err)
	}
}

func findAuditEvents(events []audit.Event, t audit.EventType) []audit.Event {
	var out []audit.Event
	for _, e := range events {
		if e.Type == t {
			out = append(out, e)
		}
	}
	return out
}

// The frame, rather than the transient LastFailure, owns output age across resume.
func TestRepairOutputAgeSurvivesResume(t *testing.T) {
	ctx := makeCtx()
	frame := &model.RepairFrame{CheckID: "check", Form: "rerun", Target: "act"}
	armRerunReplay(ctx, frame)
	encoded, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	var restored model.RepairFrame
	if err = json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if !restored.CheckBeforeLastRepair {
		t.Fatal("output age was not persisted")
	}
	ctx.RepairFrame = &restored
	ctx.LastFailure = &model.FailureRecord{StepID: "check", Stderr: "original"}
	_, err = terminalFailed(&model.Step{ID: "check"}, ctx, "[check]", time.Now(), ProcessResult{ExitCode: 1, Stderr: "original"}, false)
	if err != nil || !ctx.LastFailure.OutputBeforeRepair {
		t.Fatalf("failure=%+v err=%v", ctx.LastFailure, err)
	}
	// A real recheck refreshes output age, whether it passes or fails.
	ctx.RepairFrame = &restored
	_, _, err = settleInternalCheck(&model.Step{ID: "check"}, ctx, &mockLogger{}, "[check]", time.Now(), ProcessResult{ExitCode: 1, Stderr: "fresh"})
	if err != nil || restored.CheckBeforeLastRepair {
		t.Fatalf("frame=%+v err=%v", restored, err)
	}
}

// quotaClaudeAdapter is the Claude adapter plus a quota classifier that
// matches a turn whose stdout reports a usage limit.
type quotaClaudeAdapter struct{ *agentcli.ClaudeAdapter }

func (quotaClaudeAdapter) ClassifyQuota(_ int, stdout, _ string) (model.Quota, bool) {
	return model.Quota{Structured: true, Evidence: "usage limit"}, strings.Contains(stdout, "usage limit")
}

// useQuotaClaudeAdapter makes Claude steps classify quota for the test.
func useQuotaClaudeAdapter(t *testing.T) {
	t.Helper()
	original := agentAdapter
	agentAdapter = func(name string) (agentcli.Adapter, error) {
		adapter, err := agentcli.Get(name)
		if claude, ok := adapter.(*agentcli.ClaudeAdapter); ok {
			return quotaClaudeAdapter{claude}, nil
		}
		return adapter, err
	}
	t.Cleanup(func() { agentAdapter = original })
}

// An inline repair agent that fails on quota, or whose CLI refused its model
// (#93), ends the cycle at once with that failure and its crash record; no
// further attempt runs, whatever budget is left (ADR-008).
func TestExecuteCheckStepInlineRepairStopsOnQuota(t *testing.T) {
	useQuotaClaudeAdapter(t)
	for _, tt := range []struct {
		name   string
		failed ProcessResult
		kind   model.FailureKind
	}{
		{"quota", ProcessResult{Started: true, ExitCode: 1, Stdout: "usage limit"}, model.FailureQuota},
		{"model refused", ProcessResult{Started: true, ExitCode: 1, Stderr: `[claude-code:unrecognized_model] {"model":"gpt-5.6-terra"}`}, model.FailureModel},
	} {
		t.Run(tt.name, func(t *testing.T) {
			auditLog := &mockAuditLogger{}
			ctx := makeCtx()
			ctx.AuditLogger = auditLog
			maxAttempts := 3
			step := model.Step{
				ID: "check", Command: "check-it",
				Repair: &model.Repair{Prompt: "fix it", Agent: "implementor", Max: &maxAttempts},
			}
			runner := &mockRunner{results: []ProcessResult{
				{ExitCode: 1, Stderr: "still broken"},
				tt.failed,
				{Started: true, ExitCode: 0, Stdout: claudeUsageOutput("tried", 0)},
				{ExitCode: 0},
			}}

			outcome, err := ExecuteCheckStep(&step, ctx, runner, &mockLogger{})
			if err != nil || outcome != OutcomeFailed {
				t.Fatalf("outcome = %q, err = %v; want failed", outcome, err)
			}
			if len(runner.calls) != 2 {
				t.Fatalf("process runs = %d, want 2 (the check and one repair agent): %v", len(runner.calls), runner.calls)
			}
			origin := ctx.StepFailure.Origin
			if ctx.StepFailure.Kind != tt.kind || origin == nil || (origin.Quota == nil) == (tt.kind == model.FailureQuota) || (origin.ModelRefused == nil) == (tt.kind == model.FailureModel) {
				t.Fatalf("step failure = %+v, want %s with its crash record", ctx.StepFailure, tt.kind)
			}
			if ctx.RepairFrame == nil || ctx.RepairFrame.Phase != model.RepairPhaseFailed || ctx.LastFailure.RepairAttempts != 1 {
				t.Fatalf("frame = %+v, last failure = %+v; want failed after 1 attempt", ctx.RepairFrame, ctx.LastFailure)
			}
		})
	}
}

// A replayed step that fails on quota ends a rerun-form cycle at once, with
// budget left, keeping the quota failure and its crash record; so does a
// model the CLI refused (#93); an infrastructure crash still re-arms the next
// replay (ADR-008).
func TestAbsorbReplayFailureStopsOnQuota(t *testing.T) {
	for _, tt := range []struct {
		name  string
		quota *model.Quota
		stop  bool
		kind  model.FailureKind
	}{
		{"quota", &model.Quota{Evidence: "usage limit"}, true, model.FailureQuota},
		{"model refused", nil, true, model.FailureModel},
		{"infrastructure", nil, false, model.FailureInfrastructure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := makeCtx()
			ctx.AuditLogger = &mockAuditLogger{}
			record := model.CrashRecord{StepID: "act", Prefix: "[act]", Quota: tt.quota}
			if tt.kind == model.FailureModel {
				record.ModelRefused = &model.ModelRefusal{Role: "implementer", Model: "gpt-5.6-terra"}
			}
			ctx.Crashes.Add(&record)
			ctx.StepFailure = model.CrashFailure(&record)
			ctx.RepairFrame = &model.RepairFrame{CheckID: "check", Form: string(model.RepairRerun), Target: "act", Budget: 3, Phase: model.RepairPhaseReplaying}
			checkStep := &model.Step{ID: "check", Command: "check-it"}

			stop := AbsorbReplayFailure(ctx, checkStep, "act", OutcomeFailed)
			if stop != tt.stop {
				t.Fatalf("stop = %t, want %t", stop, tt.stop)
			}
			if ctx.StepFailure.Kind != tt.kind || ctx.StepFailure.Origin == nil || ctx.StepFailure.Origin.Prefix != "[act]" {
				t.Fatalf("step failure = %+v, want %s with the [act] crash record", ctx.StepFailure, tt.kind)
			}
			if stop && (ctx.RepairFrame.Phase != model.RepairPhaseFailed || ctx.PendingRewind != nil) {
				t.Fatalf("frame = %+v, rewind = %+v; want failed and no replay", ctx.RepairFrame, ctx.PendingRewind)
			}
			if !stop && ctx.PendingRewind == nil {
				t.Fatal("no replay re-armed for an infrastructure crash with budget left")
			}
		})
	}
}

// A replayed step's quota failure ends the rerun cycle through the shared
// sequencer path even when the step tolerates failure: no later replay step
// and no check rerun follows (ADR-008).
func TestRerunReplayStopsOnQuotaWhateverTolerance(t *testing.T) {
	for _, tt := range []struct {
		name      string
		tolerance func(*model.Step)
	}{
		{"blocking", func(*model.Step) {}},
		{"continue_on_failure", func(s *model.Step) { s.ContinueOnFailure = true }},
		{"warn_on_failure", func(s *model.Step) { s.WarnOnFailure = true }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useQuotaClaudeAdapter(t)
			maxAttempts := 3
			act := model.Step{ID: "act", Mode: model.ModeAutonomous, Prompt: "work", Session: model.SessionNew}
			tt.tolerance(&act)
			group := model.Step{ID: "g", Session: model.SessionNew, Steps: []model.Step{
				act,
				{ID: "check", Command: "exit 1", Repair: &model.Repair{Rerun: "act", Max: &maxAttempts}},
			}}
			runner := &mockRunner{results: []ProcessResult{
				{ExitCode: 0, Stdout: claudeUsageOutput("first", 0)},
				{ExitCode: 1, Stderr: "check red"},
				{Started: true, ExitCode: 1, Stdout: "usage limit"},
				{ExitCode: 0, Stdout: "check green"},
			}}
			ctx := makeCtx()

			outcome, err := DispatchStep(&group, ctx, runner, &mockGlob{}, &mockLogger{})
			if err != nil || outcome != OutcomeFailed {
				t.Fatalf("outcome = %q, err = %v; want failed", outcome, err)
			}
			if len(runner.calls) != 3 {
				t.Fatalf("process runs = %d, want 3 (act, check, the quota replay): %v", len(runner.calls), runner.calls)
			}
			if ctx.StepFailure.Kind != model.FailureQuota || ctx.StepFailure.Origin == nil || ctx.StepFailure.Origin.Quota == nil {
				t.Fatalf("step failure = %+v, want quota with its crash record", ctx.StepFailure)
			}
		})
	}
}

// runReplayedContainer runs outer = [work, check (rerun work, budget 3)]
// with the given process results, in a run folder with an event log: a
// group shares its parent's context, so a replayed group rebuilds the
// check's evidence from that log, as in a real run.
func runReplayedContainer(t *testing.T, work model.Step, results []ProcessResult) (StepOutcome, *mockRunner, *model.ExecutionContext) {
	t.Helper()
	maxAttempts := 3
	outer := model.Step{ID: "outer", Session: model.SessionNew, Steps: []model.Step{
		work,
		{ID: "check", Command: "exit 1", Repair: &model.Repair{Rerun: "work", Max: &maxAttempts}},
	}}
	runner := &mockRunner{results: results}
	ctx := makeCtx()
	ctx.SessionDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(ctx.SessionDir, "events.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := DispatchStep(&outer, ctx, runner, &mockGlob{}, &mockLogger{})
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}
	return outcome, runner, ctx
}

// A quota failure inside a replayed container ends the rerun cycle whatever
// the container's shape or tolerance: the container stops at that member,
// and neither a later member nor the check runs again (ADR-008).
func TestRerunReplayStopsOnQuotaInsideContainer(t *testing.T) {
	agent := func(id string, tolerate bool) model.Step {
		return model.Step{ID: id, Mode: model.ModeAutonomous, Prompt: id, Session: model.SessionNew, ContinueOnFailure: tolerate}
	}
	for _, tt := range []struct {
		name string
		work model.Step
	}{
		{"group with a tolerated member", model.Step{ID: "work", Session: model.SessionNew, Steps: []model.Step{agent("a", true), agent("b", false)}}},
		{"loop with a tolerated member", model.Step{ID: "work", Loop: &model.Loop{Max: intPtr(1)}, Steps: []model.Step{agent("a", true), agent("b", false)}}},
		{"group with continue_on_failure", model.Step{ID: "work", Session: model.SessionNew, ContinueOnFailure: true, Steps: []model.Step{agent("a", false), agent("b", false)}}},
		{"group with warn_on_failure", model.Step{ID: "work", Session: model.SessionNew, WarnOnFailure: true, Steps: []model.Step{agent("a", false), agent("b", false)}}},
		{"group holding a tolerated group", model.Step{ID: "work", Session: model.SessionNew, Steps: []model.Step{
			{ID: "inner", Session: model.SessionNew, ContinueOnFailure: true, Steps: []model.Step{agent("a", false)}},
			agent("b", false),
		}}},
		// The member shares the owning check's ID, which validation allows
		// across scopes; the group must not take itself for the owner.
		{"tolerated group with a member named like the check", model.Step{ID: "work", Session: model.SessionNew, ContinueOnFailure: true, Steps: []model.Step{agent("check", false), agent("b", false)}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useQuotaClaudeAdapter(t)
			outcome, runner, ctx := runReplayedContainer(t, tt.work, []ProcessResult{
				{ExitCode: 0, Stdout: claudeUsageOutput("a first", 0)},
				{ExitCode: 0, Stdout: claudeUsageOutput("b first", 0)},
				{ExitCode: 1, Stderr: "check red"},
				{Started: true, ExitCode: 1, Stdout: "usage limit"},
				{ExitCode: 0, Stdout: claudeUsageOutput("b again", 0)},
				{ExitCode: 0, Stdout: "check green"},
			})
			if outcome != OutcomeFailed {
				t.Fatalf("outcome = %q, want failed", outcome)
			}
			if len(runner.calls) != 4 {
				t.Fatalf("process runs = %d, want 4 (a, b, check, the quota replay of a): %v", len(runner.calls), runner.calls)
			}
			if ctx.StepFailure.Kind != model.FailureQuota || ctx.StepFailure.Origin == nil || ctx.StepFailure.Origin.Quota == nil {
				t.Fatalf("step failure = %+v, want quota with its crash record", ctx.StepFailure)
			}
		})
	}
}

// A blocking failure that is not quota inside a replayed group is one failed
// repair attempt of the scope that owns the check: with budget left, the
// replay is armed again from the rerun target and the check runs again.
func TestRerunReplayRetriesOtherFailureInsideGroup(t *testing.T) {
	// "check" shares the owning check's ID, which validation allows across
	// scopes; the replay is still armed by the scope that owns the check.
	for _, first := range []string{"a", "check"} {
		t.Run(first, func(t *testing.T) {
			retryOtherFailureInsideGroup(t, first)
		})
	}
}

func retryOtherFailureInsideGroup(t *testing.T, first string) {
	work := model.Step{ID: "work", Session: model.SessionNew, Steps: []model.Step{
		{ID: first, Mode: model.ModeAutonomous, Prompt: "a", Session: model.SessionNew},
		{ID: "b", Mode: model.ModeAutonomous, Prompt: "b", Session: model.SessionNew},
	}}
	outcome, runner, ctx := runReplayedContainer(t, work, []ProcessResult{
		{ExitCode: 0, Stdout: claudeUsageOutput("a first", 0)},
		{ExitCode: 0, Stdout: claudeUsageOutput("b first", 0)},
		{ExitCode: 1, Stderr: "check red"},
		{Started: true, ExitCode: 1, Stderr: "Selected model is at capacity"},
		{ExitCode: 0, Stdout: claudeUsageOutput("a again", 0)},
		{ExitCode: 0, Stdout: claudeUsageOutput("b again", 0)},
		{ExitCode: 0, Stdout: "check green"},
	})
	if outcome != OutcomeSuccess {
		t.Fatalf("outcome = %q, want success after a second replay", outcome)
	}
	if len(runner.calls) != 7 {
		t.Fatalf("process runs = %d, want 7 (a, b, check, failed a, a, b, check): %v", len(runner.calls), runner.calls)
	}
	if ctx.RepairFrame != nil {
		t.Fatalf("repair frame = %+v, want closed after the check passed", ctx.RepairFrame)
	}
}

// A quota failure is a warning only on a step with warn_on_quota as well as
// warn_on_failure: the scope goes on past it (ADR-021). Without
// warn_on_quota it stops the scope, warn_on_failure or not (ADR-008).
func TestWarnOnQuota(t *testing.T) {
	for _, tt := range []struct {
		name     string
		onQuota  bool
		want     StepOutcome
		wantRuns int
	}{
		{"warn_on_quota", true, OutcomeSuccess, 2},
		{"warn_on_failure alone", false, OutcomeFailed, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useQuotaClaudeAdapter(t)
			report := model.Step{ID: "report", Mode: model.ModeAutonomous, Prompt: "report", Session: model.SessionNew, WarnOnFailure: true, WarnOnQuota: tt.onQuota}
			next := model.Step{ID: "next", Mode: model.ModeAutonomous, Prompt: "next", Session: model.SessionNew}
			group := model.Step{ID: "group", Session: model.SessionNew, Steps: []model.Step{report, next}}
			runner := &mockRunner{results: []ProcessResult{
				{Started: true, ExitCode: 1, Stdout: "usage limit"},
				{ExitCode: 0, Stdout: claudeUsageOutput("next", 0)},
			}}
			ctx := makeCtx()
			ctx.SessionDir = t.TempDir()
			if err := os.WriteFile(filepath.Join(ctx.SessionDir, "events.jsonl"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			outcome, err := DispatchStep(&group, ctx, runner, &mockGlob{}, &mockLogger{})
			if err != nil {
				t.Fatalf("dispatch error: %v", err)
			}
			if outcome != tt.want || len(runner.calls) != tt.wantRuns {
				t.Fatalf("outcome = %q after %d process runs, want %q after %d", outcome, len(runner.calls), tt.want, tt.wantRuns)
			}
		})
	}
	bad := model.Step{ID: "report", Agent: "drafter", Mode: model.ModeAutonomous, Prompt: "report", Session: model.SessionNew, WarnOnQuota: true}
	if err := bad.Validate(nil); err == nil || !strings.Contains(err.Error(), "warn_on_failure") {
		t.Errorf("validate warn_on_quota without warn_on_failure = %v, want refused", err)
	}
}
