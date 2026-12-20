package exec

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/engine/model"
)

// With no account left, the step fails as quota, and its park names the
// reset the switch named; none when it named none, even when the CLI gave a
// reset, as it does with one that has already passed.
func TestNoAccountLeftParkNamesSwitchReset(t *testing.T) {
	cliReset := time.Now().Add(-time.Minute).Unix()
	limit := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":%d,"rateLimitType":"five_hour"}}`+"\n"+
		`{"type":"result","subtype":"error_during_execution","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}`+"\n", cliReset)
	for _, tc := range []struct {
		name  string
		named int64
	}{
		{"the switch names a reset", time.Now().Add(2 * time.Hour).Unix()},
		{"the switch names none", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := makeCtx()
			ctx.AutonomousBackend = "headless"
			ctx.AgentLaunch = func(context.Context, string) (model.AgentLaunch, error) {
				return model.AgentLaunch{Switch: func(_ context.Context, q model.Quota) (model.AccountSwitch, error) {
					if q.ResetsAt != cliReset {
						t.Errorf("the switch got the reset %d; want the CLI's %d", q.ResetsAt, cliReset)
					}
					return model.AccountSwitch{From: 1, ResetsAt: tc.named, Reason: "no account left"}, nil
				}}, nil
			}
			runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: limit}}}
			step := model.Step{ID: "s", CLI: "claude", Mode: model.ModeAutonomous, Session: model.SessionNew, Prompt: "implement feature"}

			if outcome, _ := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); outcome == OutcomeSuccess || len(runner.calls) != 1 {
				t.Fatalf("outcome %q after %d launches; want one launch that fails", outcome, len(runner.calls))
			}
			f := ctx.StepFailure
			if f.Kind != model.FailureQuota || f.Origin == nil || f.Origin.Quota == nil || f.Origin.Quota.ResetsAt != tc.named {
				t.Fatalf("step failure %+v (origin %+v); want quota resetting at %d", f, f.Origin, tc.named)
			}
		})
	}
}

// ADR-008: a step that runs again on another account after a usage limit
// starts a new session, whatever its session setting. Here the step starts on
// account 2, which can't continue account 1's session, hits the limit, and
// the rotation lands on account 1, which owns the session its setting names:
// the step still starts a new session there.
func TestSwitchedStepStartsNewSession(t *testing.T) {
	const earlier = "4d3c2b1a-0000-4000-8000-000000000002"
	limit := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":%d,"rateLimitType":"five_hour"}}`+"\n"+
		`{"type":"result","subtype":"error_during_execution","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}`+"\n",
		time.Now().Add(time.Hour).Unix())
	for _, session := range []model.SessionStrategy{model.SessionInherit, model.SessionResume} {
		t.Run(string(session), func(t *testing.T) {
			ctx := makeCtx()
			ctx.AutonomousBackend = "headless"
			holder := ctx
			if session == model.SessionInherit {
				holder = makeCtx()
				holder.WorkflowFile = "parent.yaml"
				ctx.ParentContext = holder
			}
			holder.SessionIDs["prev"] = earlier
			holder.LastSessionStepID = "prev"
			ctx.SessionCLIs[earlier] = sessionOwner("claude", 1)
			account, switches := 2, 0
			ctx.AgentLaunch = func(context.Context, string) (model.AgentLaunch, error) {
				return model.AgentLaunch{Account: account, Switch: func(context.Context, model.Quota) (model.AccountSwitch, error) {
					switches++
					from := account
					account = 1
					return model.AccountSwitch{From: from, To: 1, Reason: "claude account 2 hit its usage limit"}, nil
				}}, nil
			}
			runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stdout: limit}, {ExitCode: 0, Stdout: claudeResultOutput("done")}}}
			step := model.Step{ID: "s", CLI: "claude", Mode: model.ModeAutonomous, Session: session, Prompt: "implement feature"}

			outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
			if err != nil || outcome != OutcomeSuccess || switches != 1 || len(runner.calls) != 2 {
				t.Fatalf("outcome %q (%v) after %d switches and %d launches; want success after one switch, on the second launch", outcome, err, switches, len(runner.calls))
			}
			first, _ := argValue(runner.calls[0], "--session-id")
			second := runner.calls[1]
			id, ok := argValue(second, "--session-id")
			if !ok || id == earlier || id == first || containsArg(second, "--resume") || strings.Contains(strings.Join(second, "\n"), earlier) {
				t.Fatalf("the launch on account 1 got %q; want a new session, not account 1's %s nor the first attempt's %s", second, earlier, first)
			}
		})
	}
}
