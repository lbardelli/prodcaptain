package exec

import (
	"testing"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/model"
)

func contextValue(v int64) *int64 { return &v }
func TestContextExtractionFallbacks(t *testing.T) {
	for _, ctx := range []agentcli.InvocationContext{agentcli.ContextAutonomousHeadless, agentcli.ContextAutonomousInteractive, agentcli.ContextInteractive} {
		got, err := extractAgentUsage(&spawnEnvAdapter{}, "fake", ctx, "", agentcli.UsageContext{})
		if err != nil {
			t.Fatal(err)
		}
		reason := model.UnavailableContextUnsupported
		if ctx == agentcli.ContextInteractive {
			reason = got.Usage.Reason
		}
		if got.Usage.Context == nil || got.Usage.Context.Status != model.ContextUnavailable || got.Usage.Context.Reason != reason {
			t.Fatalf("context %+v", got.Usage.Context)
		}
	}
	got, err := extractAgentUsage(&agentcli.ClaudeAdapter{}, "claude", agentcli.ContextAutonomousHeadless, "broken", agentcli.UsageContext{})
	if err == nil || got.Usage.Context == nil || got.Usage.Context.Reason != model.UnavailableParseFailure {
		t.Fatalf("parse fallback: %+v %v", got, err)
	}
}

func TestDefaultAgentUsageHasNoContextBeforeLaunch(t *testing.T) {
	for _, headless := range []bool{true, false} {
		u := defaultAgentUsage("claude", headless)
		if u.Context != nil {
			t.Fatalf("pre-launch usage has context: %+v", u.Context)
		}
	}
}
