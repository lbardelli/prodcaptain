package agentcli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"prodcaptain/internal/engine/model"
)

// claudeLimitText is Claude Code's text-only quota message: "hit your …
// limit", on one line, as it prints it when it exits with no result event
// (architecture, Quota).
var claudeLimitText = regexp.MustCompile(`(?i)\bhit your\b[^\n]{0,60}?\blimit\b`)

// maxQuotaEvidence bounds the text a quota's evidence quotes.
const maxQuotaEvidence = 200

// ClassifyQuota finds quota in a failed headless Claude turn (ADR-008).
//
//   - Structured, which may switch accounts: a rate_limit_event whose status
//     is rejected, or a result with api_error_status 429 and api_error
//     usage_limit_reached. The reset time is the latest resetsAt among the
//     rejected rate limits.
//   - Text-only, which stops the run: exit 1 with no result event, and "hit
//     your … limit" on stdout or stderr.
//
// Anything else is no quota: overload, server errors, authentication
// failures and temporary throttling among them, and any stream it can't
// read in full.
func (a *ClaudeAdapter) ClassifyQuota(exitCode int, stdout, stderr string) (model.Quota, bool) {
	result, err := ParseClaudeResult(stdout)
	if err != nil {
		// A stream it can't read in full may hold a result event, so the
		// text-only rule's "no result" can't be shown.
		return model.Quota{}, false
	}
	if quota, ok := claudeStructuredQuota(&result); ok {
		return quota, true
	}
	if result.Found || exitCode != 1 {
		return model.Quota{}, false
	}
	for _, text := range []string{claudeRawText(stdout), stderr} {
		for _, line := range strings.Split(text, "\n") {
			if claudeLimitText.MatchString(line) {
				return model.Quota{Evidence: "claude: exit 1 with no result: " + boundEvidence(line)}, true
			}
		}
	}
	return model.Quota{}, false
}

// claudeStructuredQuota is the quota a stream's structured fields report.
func claudeStructuredQuota(r *ClaudeResult) (model.Quota, bool) {
	var quota model.Quota
	for _, limit := range r.RateLimits {
		if limit.Status != "rejected" {
			continue
		}
		if !quota.Structured {
			quota.Evidence = fmt.Sprintf("claude: rate limit %s rejected", nonEmpty(limit.RateLimitType, "(unnamed)"))
		}
		quota.Structured = true
		quota.ResetsAt = max(quota.ResetsAt, limit.ResetsAt)
	}
	if quota.Structured {
		return quota, true
	}
	if r.Found && r.APIErrorStatus != nil && *r.APIErrorStatus == 429 && r.APIError == "usage_limit_reached" {
		return model.Quota{Structured: true, Evidence: "claude: api_error_status 429, api_error usage_limit_reached"}, true
	}
	return model.Quota{}, false
}

// claudeRawText is the lines of stdout that are not JSON: what Claude printed
// outside its stream. An agent's own messages, which may quote any text, are
// JSON events, and never count.
func claudeRawText(stdout string) string {
	var kept []string
	for _, line := range strings.Split(stdout, "\n") {
		if !json.Valid([]byte(strings.TrimSpace(line))) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// boundEvidence is text trimmed and cut to maxQuotaEvidence runes.
func boundEvidence(text string) string {
	text = strings.TrimSpace(text)
	if runes := []rune(text); len(runes) > maxQuotaEvidence {
		return string(runes[:maxQuotaEvidence-1]) + "…"
	}
	return text
}
