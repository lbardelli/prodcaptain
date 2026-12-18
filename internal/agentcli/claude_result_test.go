package agentcli

import (
	"slices"
	"strings"
	"testing"
)

// TestClaudeResult guards E6: the Claude adapter reads how a headless turn
// ended (is_error, subtype, terminal_reason, api_error_status,
// rate_limit_event), returns the structured answer, and fails a turn the
// result reports as an error.
func TestClaudeResult(t *testing.T) {
	adapter := &ClaudeAdapter{}

	t.Run("a structured turn recorded on the pinned Claude", func(t *testing.T) {
		stdout := readVersionFixture(t, "claude", PinnedClaudeVersion, "readonly-structured.jsonl")
		r, err := ParseClaudeResult(stdout)
		if err != nil {
			t.Fatal(err)
		}
		if !r.Found || r.Failed() || r.Subtype != "success" || r.TerminalReason != "completed" || r.APIErrorStatus != nil ||
			string(r.StructuredOutput) != `{"first_word":"hello"}` {
			t.Fatalf("parsed %+v", r)
		}
		if len(r.RateLimits) != 1 || r.RateLimits[0] != (ClaudeRateLimit{Status: "allowed", ResetsAt: 1797627600, RateLimitType: "five_hour"}) {
			t.Fatalf("rate limits %+v", r.RateLimits)
		}
		if got := adapter.FilterOutput(stdout); got != `{"first_word":"hello"}` {
			t.Fatalf("FilterOutput = %q, want the structured answer", got)
		}
		if code, stderr := adapter.FilterHeadlessResult(0, stdout, ""); code != 0 || stderr != "" {
			t.Fatalf("a successful turn became exit %d, %q", code, stderr)
		}
	})

	t.Run("the structured answer wins over the result text", func(t *testing.T) {
		stdout := `{"type":"result","subtype":"success","is_error":false,"result":"prose","structured_output":{"done":true}}` + "\n"
		if got := adapter.FilterOutput(stdout); got != `{"done":true}` {
			t.Fatalf("FilterOutput = %q, want the structured answer", got)
		}
		if r, err := ParseClaudeResult(stdout); err != nil || string(r.StructuredOutput) != `{"done":true}` {
			t.Fatalf("ParseClaudeResult = %+v, %v; want the structured answer", r, err)
		}
		if got := adapter.FilterOutput(strings.Replace(stdout, `,"structured_output":{"done":true}`, "", 1)); got != "prose" {
			t.Fatalf("without structured_output FilterOutput = %q, want the result text", got)
		}
	})

	limit := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797627600,"rateLimitType":"seven_day"}}` + "\n"
	quota := limit + `{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}` + "\n"
	cases := []struct {
		name, stdout, stderr string
		exit, wantExit       int
		wantStderr           string
	}{
		{"an error result after exit 0 fails the turn",
			`{"type":"result","subtype":"error_max_structured_output_retries","is_error":true,"terminal_reason":"completed","result":""}` + "\n",
			"", 0, 1, "claude: the turn ended with error_max_structured_output_retries, terminal_reason completed\n"},
		{"a quota result says what ended it", quota, "", 1, 1,
			"claude: the turn ended with error_during_execution, terminal_reason api_error, api_error_status 429, api_error usage_limit_reached, rate limit seven_day rejected until 1797627600\n"},
		{"the CLI's own stderr is kept", quota, "boom\n", 1, 1, "boom\n"},
		{"a stream with no result is left alone", `{"type":"system","subtype":"init"}` + "\n", "", 1, 1, ""},
		{"is_error alone fails a success subtype", `{"type":"result","subtype":"success","is_error":true}` + "\n", "", 0, 1,
			"claude: the turn ended with success\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stderr := adapter.FilterHeadlessResult(tc.exit, tc.stdout, tc.stderr)
			if code != tc.wantExit || stderr != tc.wantStderr {
				t.Fatalf("got exit %d, stderr %q; want exit %d, stderr %q", code, stderr, tc.wantExit, tc.wantStderr)
			}
		})
	}

	t.Run("quota fields are read for Stage 3", func(t *testing.T) {
		r, err := ParseClaudeResult(quota)
		if err != nil {
			t.Fatal(err)
		}
		if r.APIErrorStatus == nil || *r.APIErrorStatus != 429 || r.APIError != "usage_limit_reached" ||
			len(r.RateLimits) != 1 || r.RateLimits[0].Status != "rejected" {
			t.Fatalf("parsed %+v", r)
		}
	})

	t.Run("a headless step with an output schema passes it to Claude", func(t *testing.T) {
		args, err := adapter.BuildArgsWithError(&BuildArgsInput{Prompt: "p", Context: ContextAutonomousHeadless, OutputSchema: readOnlySchema(t)})
		if err != nil {
			t.Fatal(err)
		}
		if got := flagValue(t, args, "--json-schema"); !strings.HasPrefix(got, `{"type":"object"`) {
			t.Fatalf("--json-schema %q", got)
		}
		interactive, err := adapter.BuildArgsWithError(&BuildArgsInput{Prompt: "p", OutputSchema: readOnlySchema(t)})
		if err != nil || slices.Contains(interactive, "--json-schema") {
			t.Fatalf("an interactive session got %v (%v)", interactive, err)
		}
	})

	t.Run("codex refuses an output schema outside a read-only role", func(t *testing.T) {
		if args, err := (&CodexAdapter{}).BuildArgsWithError(&BuildArgsInput{Prompt: "p", Context: ContextAutonomousHeadless, OutputSchema: readOnlySchema(t)}); err == nil {
			t.Fatalf("want a refusal, got %v", args)
		}
	})
}
