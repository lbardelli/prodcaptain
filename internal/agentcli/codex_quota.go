package agentcli

import (
	"context"
	"encoding/json"
	"strings"

	"prodcaptain/internal/agentcli/codexprobe"
	"prodcaptain/internal/engine/model"
)

// codexLimitPhrases are the texts of a Codex quota failure (architecture,
// Quota), matched anywhere in a turn.failed message, which may start with
// "stream disconnected…".
var codexLimitPhrases = []string{"hit your usage limit", "out of credits", "spend cap"}

// codexApostrophes are the apostrophes a Codex message may use, matched as
// the plain one.
var codexApostrophes = strings.NewReplacer("’", "'", "‘", "'", "ʼ", "'", "`", "'")

// codexProbe asks an account for its limits; a test stands in its own.
var codexProbe = codexprobe.Probe

// ClassifyQuota finds a text-only quota in a failed codex exec turn: exit 1,
// and a turn.failed event whose message says "hit your usage limit", "out of
// credits" or "spend cap", in any case and with any apostrophe. codex exec
// reports nothing structured, so the quota is never structured here;
// ConfirmQuota asks the account. "exceeded retry limit … 429", "at
// capacity", "high demand", sign-in failures and non-final error lines are
// never quota.
func (a *CodexAdapter) ClassifyQuota(exitCode int, stdout, _ string) (model.Quota, bool) {
	if exitCode != 1 {
		return model.Quota{}, false
	}
	message, ok := codexTurnFailedMessage(stdout)
	if !ok {
		return model.Quota{}, false
	}
	text := strings.ToLower(codexApostrophes.Replace(message))
	if strings.Contains(text, "exceeded retry limit") {
		return model.Quota{}, false
	}
	for _, phrase := range codexLimitPhrases {
		if strings.Contains(text, phrase) {
			return model.Quota{Evidence: "codex: turn.failed: " + boundEvidence(firstNonEmptyLine(message))}, true
		}
	}
	return model.Quota{}, false
}

// ConfirmQuota asks the failing account for its limits with codex app-server
// (ADR-008). A confirmed quota is structured, with the account's reset time;
// a probe that fails, or that confirms nothing, leaves the quota text-only,
// and its evidence says why.
func (a *CodexAdapter) ConfirmQuota(ctx context.Context, run SupervisedRun, executable string, quota model.Quota) model.Quota {
	result, err := codexProbe(ctx, codexprobe.Run(run), executable, CodexNoUpdateArgs)
	switch {
	case err != nil:
		quota.Evidence += "; not confirmed: " + boundEvidence(err.Error())
	case result.Confirmed:
		quota.Structured, quota.ResetsAt = true, result.ResetsAt
		quota.Evidence += "; confirmed: " + result.Detail
	default:
		quota.Evidence += "; not confirmed: " + result.Detail
	}
	return quota
}

// codexTurnFailedMessage is the message of the stream's last turn.failed
// event. The stream is already in memory, and lines are read with no length
// limit, so no oversized line before the failure, such as a large tool
// output, can hide it.
func codexTurnFailedMessage(stdout string) (string, bool) {
	message, found := "", false
	for _, line := range strings.Split(stdout, "\n") {
		var event struct {
			Type  string `json:"type"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(strings.TrimSuffix(line, "\r")), &event) != nil || event.Type != "turn.failed" || event.Error == nil {
			continue
		}
		message, found = event.Error.Message, true
	}
	return message, found
}

func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
