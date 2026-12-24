package agentcli

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ClaudeResult is what a headless Claude stream reports about how its turn
// ended (E6): the last result event's fields, and every rate_limit_event.
// Stage 3 classifies quota from it.
type ClaudeResult struct {
	// Found is true when the stream has a result event.
	Found          bool
	Subtype        string
	IsError        bool
	TerminalReason string
	// APIErrorStatus is the HTTP status of the API error that ended the
	// turn, or nil.
	APIErrorStatus *int
	APIError       string
	SessionID      string
	// StructuredOutput is the answer to --json-schema, or nil.
	StructuredOutput json.RawMessage
	RateLimits       []ClaudeRateLimit
	// StopReason is tool_deferred when a PreToolUse hook deferred a call,
	// which Deferred then is: the turn ended, and resuming the session runs
	// the call again (ADR-019).
	StopReason string
	Deferred   *ClaudeDeferred
}

// ClaudeDeferred is a result's deferred_tool_use: the call a hook deferred.
type ClaudeDeferred struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// ClaudeRateLimit is one rate_limit_event's rate_limit_info.
type ClaudeRateLimit struct {
	// Status is allowed, allowed_warning or rejected.
	Status string `json:"status"`
	// ResetsAt is in Unix seconds, or 0 when absent.
	ResetsAt      int64  `json:"resetsAt"`
	RateLimitType string `json:"rateLimitType"`
}

// ParseClaudeResult reads a stream-json stream's result and rate-limit
// events. Lines that are not JSON are skipped, as the stream filters do; a
// result event whose fields don't decode is found, with no fields. The
// stream is already in memory, and lines are read with no length limit, so
// no oversized line, such as a large tool output, can hide the events after
// it.
func ParseClaudeResult(stdout string) (ClaudeResult, error) {
	var r ClaudeResult
	for _, text := range strings.Split(stdout, "\n") {
		line := []byte(strings.TrimSuffix(text, "\r"))
		// The event's type is read on its own, so an event whose other
		// fields don't decode still counts: a result event is found even
		// when its fields can't be read.
		var kind struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &kind) != nil {
			continue
		}
		var event struct {
			Type             string           `json:"type"`
			Subtype          string           `json:"subtype"`
			IsError          bool             `json:"is_error"`
			TerminalReason   string           `json:"terminal_reason"`
			APIErrorStatus   json.RawMessage  `json:"api_error_status"`
			APIError         json.RawMessage  `json:"api_error"`
			SessionID        string           `json:"session_id"`
			StructuredOutput json.RawMessage  `json:"structured_output"`
			RateLimitInfo    *ClaudeRateLimit `json:"rate_limit_info"`
			StopReason       string           `json:"stop_reason"`
			Deferred         *ClaudeDeferred  `json:"deferred_tool_use"`
		}
		if json.Unmarshal(line, &event) != nil {
			if kind.Type == "result" {
				r = ClaudeResult{Found: true, RateLimits: r.RateLimits}
			}
			continue
		}
		switch event.Type {
		case "rate_limit_event":
			if event.RateLimitInfo != nil {
				r.RateLimits = append(r.RateLimits, *event.RateLimitInfo)
			}
		case "result":
			rateLimits := r.RateLimits
			r = ClaudeResult{
				Found: true, Subtype: event.Subtype, IsError: event.IsError, TerminalReason: event.TerminalReason,
				APIErrorStatus: jsonInt(event.APIErrorStatus), APIError: jsonText(event.APIError),
				SessionID: event.SessionID, RateLimits: rateLimits,
				StopReason: event.StopReason, Deferred: event.Deferred,
			}
			if len(event.StructuredOutput) > 0 && string(event.StructuredOutput) != "null" {
				r.StructuredOutput = event.StructuredOutput
			}
		}
	}
	return r, nil
}

// Failed reports whether the turn ended in an error.
func (r ClaudeResult) Failed() bool {
	return r.IsError || (r.Subtype != "" && r.Subtype != "success")
}

// Describe names how the turn ended, for a step's failure message.
func (r ClaudeResult) Describe() string {
	if !r.Found {
		return "claude: the stream has no result event"
	}
	parts := []string{"claude: the turn ended with " + nonEmpty(r.Subtype, "no subtype")}
	if r.TerminalReason != "" {
		parts = append(parts, "terminal_reason "+r.TerminalReason)
	}
	if r.APIErrorStatus != nil {
		parts = append(parts, fmt.Sprintf("api_error_status %d", *r.APIErrorStatus))
	}
	if r.APIError != "" {
		parts = append(parts, "api_error "+r.APIError)
	}
	for _, limit := range r.RateLimits {
		if limit.Status == "rejected" {
			parts = append(parts, fmt.Sprintf("rate limit %s rejected until %d", nonEmpty(limit.RateLimitType, "(unnamed)"), limit.ResetsAt))
		}
	}
	return strings.Join(parts, ", ")
}

// FilterHeadlessResult fails a turn the result event reports as an error even
// when Claude exited 0, and says how a failed turn ended when Claude left
// stderr empty.
func (a *ClaudeAdapter) FilterHeadlessResult(exitCode int, stdout, stderr string) (filteredExitCode int, filteredStderr string) {
	result, err := ParseClaudeResult(stdout)
	if err != nil || !result.Found {
		return exitCode, stderr
	}
	if exitCode == 0 && !result.Failed() {
		return 0, stderr
	}
	if exitCode == 0 {
		exitCode = 1
	}
	if strings.TrimSpace(stderr) == "" {
		stderr = result.Describe() + "\n"
	}
	return exitCode, stderr
}

// jsonInt is a number field's value, or nil when it is absent, null or not
// a number.
func jsonInt(raw json.RawMessage) *int {
	var n *int
	if json.Unmarshal(raw, &n) != nil {
		return nil
	}
	return n
}

// jsonText is a string field's value, or the JSON of any other value.
func jsonText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
