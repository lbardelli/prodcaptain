package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
)

func TestInvokeAgentCrashClassification(t *testing.T) {
	for _, tt := range []struct {
		name    string
		result  ProcessResult
		err     error
		crashed bool
	}{
		{"exit one", ProcessResult{Started: true, ExitCode: 1}, nil, true},
		{"signal", ProcessResult{Started: true, ExitCode: -1}, nil, true},
		{"launch", ProcessResult{}, errors.New("launch failed"), true},
		{"cancel", ProcessResult{Started: true}, context.Canceled, false},
		{"normal", ProcessResult{Started: true}, nil, false},
		{"disallowed question", ProcessResult{Started: true, Stderr: "AskUserQuestion not allowed"}, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &invocationRecordingRunner{options: make(chan AgentProcessOptions, 1), result: tt.result, err: tt.err}
			got, _ := InvokeAgent(&AgentInvocation{Context: context.Background(), Adapter: &invocationTestAdapter{}, Args: []string{"agent"}, CLI: "test", InvocationContext: agentcli.ContextAutonomousHeadless}, runner, &mockLogger{})
			if got.Crashed != tt.crashed {
				t.Fatalf("Crashed = %t, want %t", got.Crashed, tt.crashed)
			}
		})
	}
}

func TestBoundStderr(t *testing.T) {
	for _, n := range []int{4096, 4097, 10000} {
		original := strings.Repeat("é", n/2) + strings.Repeat("x", n%2)
		got := boundStderr(original)
		if len(got) > 4096 || !utf8.ValidString(got) {
			t.Fatalf("size=%d valid=%t", len(got), utf8.ValidString(got))
		}
		if len(original) <= 4096 && got != original {
			t.Fatal("unneeded truncation")
		}
		if len(original) > 4096 && (!strings.Contains(got, stderrMarker) || !strings.HasPrefix(original, strings.Split(got, stderrMarker)[0]) || !strings.HasSuffix(original, strings.Split(got, stderrMarker)[1])) {
			t.Fatal("lost head or tail")
		}
	}
}

func TestBoundStderrReplacesInvalidUTF8(t *testing.T) {
	if got := boundStderr("ok\xffdone"); got != "ok\uFFFDdone" {
		t.Fatalf("got %q", got)
	}
}

func TestBoundStderrExactHeadTail(t *testing.T) {
	original := strings.Repeat("a", 5000) + strings.Repeat("z", 5000)
	remaining := 4096 - len(stderrMarker)
	head := remaining / 2
	tail := remaining - head
	want := original[:head] + stderrMarker + original[len(original)-tail:]
	if got := boundStderr(original); got != want || len(got) != 4096 {
		t.Fatalf("excerpt length=%d", len(got))
	}
}

func TestClassifyCrash(t *testing.T) {
	code := 1
	record := &model.CrashRecord{StepID: "repair", Path: []model.NestingSegment{{StepID: "check"}, {StepID: "repair"}}, Stderr: "\ncapacity\nmore", ExitCode: &code}
	if got := ClassifyCrash(record, 1); got != "check repair failed (infrastructure): capacity after 1 repair attempts" {
		t.Fatal(got)
	}
}

func TestClassifyCrashEvidenceFallbacks(t *testing.T) {
	code := -1
	for _, tt := range []struct {
		name   string
		record model.CrashRecord
		want   string
	}{
		{"error", model.CrashRecord{StepID: "agent", Error: "\nprocess failed\nmore", Stderr: "provider message"}, "agent failed (infrastructure): process failed"},
		{"stderr", model.CrashRecord{StepID: "agent", Stderr: "\nprovider message\n"}, "agent failed (infrastructure): provider message"},
		{"exit", model.CrashRecord{StepID: "agent", ExitCode: &code}, "agent failed (infrastructure): exit code -1"},
		{"none", model.CrashRecord{StepID: "agent"}, "agent failed (infrastructure): agent session did not finish"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyCrash(&tt.record, 0); got != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
}

func TestInteractiveAgentCrashClassification(t *testing.T) {
	original := interactiveRunnerFn
	defer func() { interactiveRunnerFn = original }()
	for _, tt := range []struct {
		name        string
		direct      interactive.DirectResult
		runErr      error
		suspendErr  error
		wantCrash   bool
		wantOutcome StepOutcome
	}{
		{"suspend", interactive.DirectResult{}, nil, errors.New("suspend failed"), true, OutcomeFailed},
		{"direct error", interactive.DirectResult{Started: true}, errors.New("direct failed"), nil, true, OutcomeFailed},
		{"durability", interactive.DirectResult{Started: true, DurabilityFailed: true, DurabilityError: errors.New("durability failed")}, nil, nil, true, OutcomeFailed},
		{"complete", interactive.DirectResult{Started: true, Completed: true}, nil, nil, false, OutcomeSuccess},
		{"aborted", interactive.DirectResult{Started: true}, nil, nil, false, OutcomeAborted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			interactiveRunnerFn = func([]string, directRunOptions) (interactive.DirectResult, error) { return tt.direct, tt.runErr }
			var suspend func() error
			if tt.suspendErr != nil {
				suspend = func() error { return tt.suspendErr }
			}
			outcome, _, _, crashed, _ := runAgentProcess(&invocationRecordingRunner{options: make(chan AgentProcessOptions, 1)}, &invocationTestAdapter{}, &AgentProcessOptions{Context: context.Background()}, agentcli.ContextInteractive, &mockLogger{}, suspend, nil, nil)
			if outcome != tt.wantOutcome || crashed != tt.wantCrash {
				t.Fatalf("outcome=%q crashed=%t", outcome, crashed)
			}
		})
	}
}

func TestClassifyCrashBoundsReason(t *testing.T) {
	long := strings.Repeat("é", maxCrashReasonRunes+50)
	got := ClassifyCrash(&model.CrashRecord{StepID: "agent", Stderr: long}, 2)
	message := strings.TrimSuffix(strings.TrimPrefix(got, "agent failed (infrastructure): "), " after 2 repair attempts")
	if utf8.RuneCountInString(message) != maxCrashReasonRunes || !strings.HasSuffix(message, "…") || !utf8.ValidString(got) {
		t.Fatalf("message runes=%d: %q", utf8.RuneCountInString(message), got)
	}
	short := ClassifyCrash(&model.CrashRecord{StepID: "agent", Stderr: strings.Repeat("x", maxCrashReasonRunes)}, 0)
	if strings.HasSuffix(short, "…") {
		t.Fatalf("unneeded truncation: %q", short)
	}
}

func TestRecordAgentCrashAgentSessionID(t *testing.T) {
	for _, tt := range []struct {
		name       string
		invocation *AgentInvocationResult
		want       string
	}{
		{"discovered", &AgentInvocationResult{SessionID: "resumed", DiscoveredSessionID: "discovered"}, "discovered"},
		{"resumed", &AgentInvocationResult{SessionID: "resumed"}, "resumed"},
		{"none", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &model.ExecutionContext{ExecutionSessionID: "runner-exec", Crashes: model.NewCrashLedger()}
			recordAgentCrash(ctx, &model.Step{ID: "agent"}, "[agent]", 1, tt.invocation, nil)
			origin := ctx.StepFailure.Origin
			if origin.AgentSessionID != tt.want || origin.ExecutionSessionID != "runner-exec" {
				t.Fatalf("agent=%q execution=%q", origin.AgentSessionID, origin.ExecutionSessionID)
			}
		})
	}
}

// quotaTestAdapter classifies a turn whose stdout reports a usage limit.
type quotaTestAdapter struct{ invocationTestAdapter }

func (*quotaTestAdapter) ClassifyQuota(exitCode int, stdout, _ string) (model.Quota, bool) {
	if !strings.Contains(stdout, "usage limit") {
		return model.Quota{}, false
	}
	return model.Quota{Structured: true, ResetsAt: 1766300000, Evidence: fmt.Sprintf("usage limit, exit %d", exitCode)}, true
}

// A crashed headless turn the adapter classifies as quota fails the step with
// the quota kind and keeps the classification on its crash record; any other
// turn, and any adapter without a classifier, stays as before (E4).
func TestInvokeAgentQuotaClassification(t *testing.T) {
	for _, tt := range []struct {
		name    string
		adapter agentcli.Adapter
		result  ProcessResult
		kind    model.FailureKind // empty: the step did not crash
	}{
		{"quota", &quotaTestAdapter{}, ProcessResult{Started: true, ExitCode: 1, Stdout: "usage limit"}, model.FailureQuota},
		{"other crash", &quotaTestAdapter{}, ProcessResult{Started: true, ExitCode: 1, Stdout: "overloaded"}, model.FailureInfrastructure},
		{"success mentioning the limit", &quotaTestAdapter{}, ProcessResult{Started: true, Stdout: "usage limit"}, ""},
		{"no classifier", &invocationTestAdapter{}, ProcessResult{Started: true, ExitCode: 1, Stdout: "usage limit"}, model.FailureInfrastructure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &invocationRecordingRunner{options: make(chan AgentProcessOptions, 1), result: tt.result}
			got, _ := InvokeAgent(&AgentInvocation{Context: context.Background(), Adapter: tt.adapter, Args: []string{"agent"}, CLI: "test", InvocationContext: agentcli.ContextAutonomousHeadless}, runner, &mockLogger{})
			if got.Crashed != (tt.kind != "") {
				t.Fatalf("Crashed = %t, want %t", got.Crashed, tt.kind != "")
			}
			if (got.Quota != nil) != (tt.kind == model.FailureQuota) {
				t.Fatalf("Quota = %+v, want set %t", got.Quota, tt.kind == model.FailureQuota)
			}
			if !got.Crashed {
				return
			}
			ctx := &model.ExecutionContext{ExecutionSessionID: "exec", Crashes: model.NewCrashLedger()}
			recordAgentCrash(ctx, &model.Step{ID: "agent"}, "[agent]", 1, &got, nil)
			if ctx.StepFailure.Kind != tt.kind {
				t.Fatalf("failure kind = %q, want %q", ctx.StepFailure.Kind, tt.kind)
			}
			reason := ClassifyCrash(ctx.StepFailure.Origin, 0)
			if want := "agent failed (" + string(tt.kind) + ")"; !strings.HasPrefix(reason, want) {
				t.Fatalf("reason = %q, want prefix %q", reason, want)
			}
			if tt.kind == model.FailureQuota && (ctx.StepFailure.Origin.Quota == nil || ctx.StepFailure.Origin.Quota.ResetsAt != 1766300000 || !strings.Contains(reason, "usage limit, exit 1")) {
				t.Fatalf("origin quota = %+v, reason %q", ctx.StepFailure.Origin.Quota, reason)
			}
		})
	}
}

// textQuotaAdapter finds a text-only quota, or a structured one when stdout
// says so, and confirms a text-only one as the account it asks says.
type textQuotaAdapter struct {
	invocationTestAdapter
	confirm   bool
	confirmed []string // the executable and environment each ConfirmQuota got
}

func (*textQuotaAdapter) ClassifyQuota(_ int, stdout, _ string) (model.Quota, bool) {
	return model.Quota{Structured: strings.Contains(stdout, "structured"), Evidence: "text"}, true
}

func (a *textQuotaAdapter) ConfirmQuota(_ context.Context, executable string, env []string, q model.Quota) model.Quota {
	a.confirmed = append(append(a.confirmed, executable), env...)
	if a.confirm {
		q.Structured, q.ResetsAt = true, 1766300000
	}
	return q
}

// A text-only quota is confirmed by the adapter, which asks the account of
// the turn: the CLI the turn ran, under the turn's environment. A structured
// quota needs no confirmation.
func TestInvokeAgentQuotaConfirmation(t *testing.T) {
	t.Setenv("CODEX_HOME", "/driver/home") // the driver's own, which the child doesn't get
	for _, tt := range []struct {
		name, stdout    string
		confirm         bool
		structured, ran bool
	}{
		{"confirmed", "limit", true, true, true},
		{"not confirmed", "limit", false, false, true},
		{"structured already", "structured", false, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			adapter := &textQuotaAdapter{confirm: tt.confirm}
			runner := &invocationRecordingRunner{options: make(chan AgentProcessOptions, 1), result: ProcessResult{Started: true, ExitCode: 1, Stdout: tt.stdout}}
			got, _ := InvokeAgent(&AgentInvocation{
				Context: context.Background(), Adapter: adapter, Args: []string{"/cli/codex", "exec"}, CLI: "codex",
				Env: []string{"CODEX_HOME=/accounts/codex/2"}, DropEnv: []string{"CODEX_HOME"},
				InvocationContext: agentcli.ContextAutonomousHeadless,
			}, runner, &mockLogger{})
			if got.Quota == nil || got.Quota.Structured != tt.structured {
				t.Fatalf("Quota = %+v, want structured %t", got.Quota, tt.structured)
			}
			if !tt.ran {
				if adapter.confirmed != nil {
					t.Fatalf("a structured quota was confirmed again: %q", adapter.confirmed)
				}
				return
			}
			if len(adapter.confirmed) == 0 || adapter.confirmed[0] != "/cli/codex" ||
				!slices.Contains(adapter.confirmed, "CODEX_HOME=/accounts/codex/2") || slices.Contains(adapter.confirmed, "CODEX_HOME=/driver/home") {
				t.Fatalf("ConfirmQuota got %q; want the turn's CLI under the child's CODEX_HOME", adapter.confirmed)
			}
		})
	}
}

// A step re-entering a persisted session looks for it in the sign-in folder
// of the child, which the launch check's dropped variables decide (E5): a
// CLAUDE_CONFIG_DIR the driver has but the child doesn't is not searched.
func TestResolveAdapterAndSessionUsesChildSignInFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	workdir := t.TempDir()
	const id = "4d3c2b1a-0000-4000-8000-000000000001"
	encoded := strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(workdir)
	transcript := filepath.Join(home, ".claude", "projects", encoded, id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name       string
		launchDrop []string
		resume     bool
	}{
		{"variable dropped", []string{"CLAUDE_CONFIG_DIR"}, true},
		{"variable inherited", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			step := &model.Step{ID: "agent", Session: model.SessionNew, Workdir: workdir}
			ctx := &model.ExecutionContext{SessionIDs: map[string]string{"agent": id}, SessionCLIs: map[string]string{id: "claude"}}
			_, _, sessionID, isResume, err := resolveAdapterAndSession(step, ctx, &config.ResolvedAgent{CLI: "claude"}, tt.launchDrop)
			if err != nil {
				t.Fatal(err)
			}
			if sessionID != id || isResume != tt.resume {
				t.Fatalf("session %q resume %t, want %q resume %t", sessionID, isResume, id, tt.resume)
			}
		})
	}
}
