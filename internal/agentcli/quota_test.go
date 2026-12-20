package agentcli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/agentcli/codexprobe"
)

// The quota fixtures below follow the shapes the architecture's Quota table
// cites for the pinned CLIs. Fixtures recorded from a real limit come with
// ADR-008's feasibility spike.

// claudeRejected is a rejected rate limit, and the error result Claude ends
// the turn with.
const claudeRejected = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":1797620000,"rateLimitType":"five_hour"}}
{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797627600,"rateLimitType":"seven_day"}}
{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","result":"limit"}
`

// claudeResult is a failed turn's result with the given API error.
func claudeResult(status, apiError string) string {
	return `{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","api_error_status":` + status + `,"api_error":"` + apiError + `","result":"failed"}` + "\n"
}

// codexFailed is a codex exec stream whose turn failed with message.
func codexFailed(message string) string {
	return `{"type":"thread.started","thread_id":"t-1"}
{"type":"turn.started"}
{"type":"turn.failed","error":{"message":"` + message + `"}}
`
}

// stubCodexProbe makes ConfirmQuota's probe answer result and err, and
// records what it ran.
func stubCodexProbe(t *testing.T, result codexprobe.Result, err error) *[]string {
	t.Helper()
	var ran []string
	saved := codexProbe
	codexProbe = func(_ context.Context, _ codexprobe.Run, executable string, args []string) (codexprobe.Result, error) {
		ran = append([]string{executable}, args...)
		return result, err
	}
	t.Cleanup(func() { codexProbe = saved })
	return &ran
}

// P18: only a structured signal may switch accounts. For Claude that is a
// rejected rate_limit_event or a 429 usage_limit_reached result; for Codex, a
// text match that the account confirms through app-server.
func TestQuotaStructuredSwitchable(t *testing.T) {
	claude := &ClaudeAdapter{}
	// R4-1: a line longer than the stream scanner reads, such as a large
	// tool output, doesn't hide the structured signal after it.
	oversized := `{"type":"user","message":{"content":[{"type":"tool_result","content":"` + strings.Repeat("x", streamScanBufferMax) + `"}]}}` + "\n"
	for _, tt := range []struct {
		name, stdout string
		resetsAt     int64
		evidence     string
	}{
		{"a rejected rate limit", claudeRejected, 1797627600, "rate limit seven_day rejected"},
		{"a 429 usage_limit_reached result", claudeResult("429", "usage_limit_reached"), 0, "api_error_status 429, api_error usage_limit_reached"},
		{"a rejected rate limit after an oversized line", oversized + claudeRejected, 1797627600, "rate limit seven_day rejected"},
		{"a 429 result after an oversized line", oversized + claudeResult("429", "usage_limit_reached"), 0, "api_error_status 429, api_error usage_limit_reached"},
		{"the latest reset of several rejected limits",
			`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797627600,"rateLimitType":"seven_day"}}` + "\n" +
				`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797600000,"rateLimitType":"five_hour"}}` + "\n" +
				claudeResult("429", "usage_limit_reached"), 1797627600, "rate limit seven_day rejected"},
	} {
		t.Run("claude: "+tt.name, func(t *testing.T) {
			q, ok := claude.ClassifyQuota(1, tt.stdout, "")
			if !ok || !q.Structured || q.ResetsAt != tt.resetsAt || !strings.Contains(q.Evidence, tt.evidence) {
				t.Fatalf("ClassifyQuota = %+v, %t; want structured, resets at %d, evidence %q", q, ok, tt.resetsAt, tt.evidence)
			}
		})
	}

	t.Run("codex: a text match the account confirms", func(t *testing.T) {
		codex := &CodexAdapter{}
		ran := stubCodexProbe(t, codexprobe.Result{Confirmed: true, ResetsAt: 1797627600, Detail: "ordinaryUsageAllowed is false"}, nil)
		q, ok := codex.ClassifyQuota(1, codexFailed("stream disconnected before completion: You've hit your usage limit. Try again later."), "")
		if !ok || q.Structured {
			t.Fatalf("ClassifyQuota = %+v, %t; want a text-only quota for the probe to confirm", q, ok)
		}
		q = codex.ConfirmQuota(context.Background(), nil, "/cli/codex", q)
		if !q.Structured || q.ResetsAt != 1797627600 || !strings.Contains(q.Evidence, "confirmed: ordinaryUsageAllowed is false") {
			t.Fatalf("ConfirmQuota = %+v; want structured with the account's reset", q)
		}
		want := append([]string{"/cli/codex"}, CodexNoUpdateArgs...)
		if !slices.Equal(*ran, want) {
			t.Fatalf("the probe ran %q, want %q: the turn's CLI, without updates", *ran, want)
		}
	})
}

// A text-only match stops the run with quota and never switches: Claude's
// "hit your … limit" text with no result, and a Codex text match the probe
// can't confirm.
func TestQuotaTextOnlyStops(t *testing.T) {
	claude := &ClaudeAdapter{}
	for _, tt := range []struct{ name, stdout, stderr string }{
		{"on stderr", "", "You've hit your limit · resets 3pm (Europe/Rome)\n"},
		{"on stdout outside the stream", `{"type":"system","subtype":"init","session_id":"s"}` + "\nYou've hit your weekly limit\n", ""},
	} {
		t.Run("claude: "+tt.name, func(t *testing.T) {
			q, ok := claude.ClassifyQuota(1, tt.stdout, tt.stderr)
			if !ok || q.Structured || q.ResetsAt != 0 || !strings.Contains(q.Evidence, "hit your") {
				t.Fatalf("ClassifyQuota = %+v, %t; want a text-only quota", q, ok)
			}
		})
	}

	codex := &CodexAdapter{}
	for _, message := range []string{
		"You’ve hit your usage limit. Upgrade to Pro or try again later.",
		"stream disconnected before completion: YOU HAVE HIT YOUR USAGE LIMIT",
		"You are out of credits.",
		"Your workspace reached its spend cap.",
	} {
		if q, ok := codex.ClassifyQuota(1, codexFailed(message), ""); !ok || q.Structured {
			t.Errorf("codex %q: ClassifyQuota = %+v, %t; want a text-only quota", message, q, ok)
		}
	}

	// R3-1: a line longer than the stream scanner reads, such as a large tool
	// output, does not hide the turn.failed after it.
	t.Run("codex: after an oversized line", func(t *testing.T) {
		ran := stubCodexProbe(t, codexprobe.Result{Detail: "ordinaryUsageAllowed is null"}, nil)
		big := `{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"` + strings.Repeat("x", streamScanBufferMax) + `"}}` + "\n"
		q, ok := codex.ClassifyQuota(1, big+codexFailed("You've hit your usage limit."), "")
		if !ok || q.Structured {
			t.Fatalf("ClassifyQuota = %+v, %t; want a text-only quota", q, ok)
		}
		if codex.ConfirmQuota(context.Background(), nil, "codex", q); len(*ran) == 0 {
			t.Fatal("the probe was not asked")
		}
	})

	for _, tt := range []struct {
		name   string
		result codexprobe.Result
		err    error
		reason string
	}{
		{"ordinaryUsageAllowed null", codexprobe.Result{Detail: "ordinaryUsageAllowed is null"}, nil, "not confirmed: ordinaryUsageAllowed is null"},
		{"ordinary usage still allowed", codexprobe.Result{Detail: "ordinaryUsageAllowed is true"}, nil, "not confirmed: ordinaryUsageAllowed is true"},
		{"the probe fails", codexprobe.Result{}, errors.New("codex app-server: account/rateLimits/read: error -32600: usageUnavailable"), "not confirmed: codex app-server"},
	} {
		t.Run("codex: "+tt.name, func(t *testing.T) {
			stubCodexProbe(t, tt.result, tt.err)
			q, ok := codex.ClassifyQuota(1, codexFailed("You've hit your usage limit."), "")
			if !ok {
				t.Fatal("no quota found")
			}
			q = codex.ConfirmQuota(context.Background(), nil, "codex", q)
			if q.Structured || q.ResetsAt != 0 || !strings.Contains(q.Evidence, tt.reason) {
				t.Fatalf("ConfirmQuota = %+v; want text-only, with %q", q, tt.reason)
			}
		})
	}
}

// P18: overload, server errors, authentication failures, temporary
// throttling and retry exhaustion are never quota, so they never switch
// accounts.
func TestNeverQuota(t *testing.T) {
	claude := &ClaudeAdapter{}
	// A line longer than the stream scanner reads must not hide the result
	// event after it.
	unreadable := `{"type":"assistant","text":"` + strings.Repeat("x", streamScanBufferMax) + `"}` + "\n" + claudeResult("500", "server_error")
	for _, tt := range []struct {
		name, stdout, stderr string
		exit                 int
	}{
		{"an oversized line, then a result", unreadable, "You've hit your limit\n", 1},
		{"a result event whose fields don't decode", `{"type":"result","is_error":"true"}` + "\n", "You've hit your limit\n", 1},
		{"overloaded", claudeResult("529", "overloaded_error"), "", 1},
		{"a server error", claudeResult("500", "server_error"), "", 1},
		{"an authentication failure", claudeResult("401", "authentication_failed"), "", 1},
		{"temporary throttling", claudeResult("429", "rate_limit_error"), "Request rate limited, not your usage limit\n", 1},
		{"a warning rate limit", `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":1797627600}}` + "\n" + claudeResult("529", "overloaded_error"), "", 1},
		{"limit text after a result", claudeResult("500", "server_error"), "You've hit your limit\n", 1},
		{"limit text in the agent's own message", `{"type":"assistant","message":{"content":[{"type":"text","text":"You've hit your limit"}]}}` + "\n", "", 1},
		{"limit text with another exit", "", "You've hit your limit\n", 143},
		{"no output", "", "", 1},
	} {
		if q, ok := claude.ClassifyQuota(tt.exit, tt.stdout, tt.stderr); ok {
			t.Errorf("claude %s: ClassifyQuota = %+v, want no quota", tt.name, q)
		}
	}

	codex := &CodexAdapter{}
	stubCodexProbe(t, codexprobe.Result{Confirmed: true}, nil) // never reached
	for _, tt := range []struct {
		name, stdout string
		exit         int
	}{
		{"exceeded retry limit", codexFailed("exceeded retry limit, last status: 429 Too Many Requests, hit your usage limit"), 1},
		{"at capacity", codexFailed("The model is at capacity. Please try again later."), 1},
		{"high demand", codexFailed("We're currently experiencing high demand, which may cause temporary errors."), 1},
		{"401", codexFailed("unexpected status 401 Unauthorized: token refresh failed"), 1},
		{"not logged in", codexFailed("Not logged in"), 1},
		{"a non-final error line", `{"type":"error","message":"Reconnecting... 1/5 (you've hit your usage limit)"}` + "\n" + codexFailed("stream disconnected"), 1},
		{"limit text in an agent message", `{"type":"item.completed","item":{"type":"agent_message","text":"you've hit your usage limit"}}` + "\n", 1},
		{"limit text with another exit", codexFailed("You've hit your usage limit."), 2},
	} {
		if q, ok := codex.ClassifyQuota(tt.exit, tt.stdout, ""); ok {
			t.Errorf("codex %s: ClassifyQuota = %+v, want no quota", tt.name, q)
		}
	}
}

// The adapters implement the engine's optional quota interfaces.
var (
	_ QuotaClassifier = (*ClaudeAdapter)(nil)
	_ QuotaClassifier = (*CodexAdapter)(nil)
	_ QuotaConfirmer  = (*CodexAdapter)(nil)
)
