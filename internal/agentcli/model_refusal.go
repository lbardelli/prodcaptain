package agentcli

import (
	"bufio"
	"encoding/json"
	"strings"
)

// ModelRefusalClassifier is an optional interface adapters implement when a
// CLI can report that a failed headless turn refused the model it was given
// (#93). It is consulted only for a launched turn that exited non-zero and
// that no QuotaClassifier found to be quota. It returns the CLI's own words,
// and false for any other failure, which stays an infrastructure failure.
type ModelRefusalClassifier interface {
	ClassifyModelRefusal(exitCode int, stdout, stderr string) (evidence string, refused bool)
}

// codexModelRefusals are the texts of a Codex turn.failed message that
// refuses its model, matched in lower case with any apostrophe, such as
// "The 'gpt-5.6-terra' model is not supported when using Codex with a
// ChatGPT account."
var codexModelRefusals = []string{"model is not supported", "model_not_found", "model does not exist", "model was not found"}

// ClassifyModelRefusal finds a refused model in a failed codex exec turn:
// exit 1, and a last turn.failed event whose message says the model is not
// supported, or doesn't exist. An agent's own messages are not turn.failed
// events, and never count.
func (a *CodexAdapter) ClassifyModelRefusal(exitCode int, stdout, _ string) (string, bool) {
	if exitCode != 1 {
		return "", false
	}
	message, ok := codexTurnFailedMessage(stdout)
	if !ok {
		return "", false
	}
	text := strings.ToLower(codexApostrophes.Replace(message))
	for _, phrase := range codexModelRefusals {
		if strings.Contains(text, phrase) {
			return "codex: " + boundEvidence(firstNonEmptyLine(message)), true
		}
	}
	return "", false
}

// claudeUnrecognizedModel is the tag Claude Code prints on stderr for a model
// it doesn't know.
const claudeUnrecognizedModel = "[claude-code:unrecognized_model]"

// claudeModelIssue is the start of the error result Claude Code gives for a
// model that doesn't exist or the account can't use: "There's an issue with
// the selected model (…). It may not exist or you may not have access to it."
const claudeModelIssue = "issue with the selected model"

// ClassifyModelRefusal finds a refused model in a failed headless Claude
// turn: a non-zero exit with Claude Code's unrecognized-model tag on stderr,
// or an error result, which ends the turn on an API error, that says there's
// an issue with the selected model.
func (a *ClaudeAdapter) ClassifyModelRefusal(exitCode int, stdout, stderr string) (string, bool) {
	if exitCode == 0 {
		return "", false
	}
	if text, ok := claudeErrorResult(stdout); ok && strings.Contains(strings.ToLower(codexApostrophes.Replace(text)), claudeModelIssue) {
		return "claude: " + boundEvidence(firstNonEmptyLine(text)), true
	}
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, claudeUnrecognizedModel) {
			return "claude: " + boundEvidence(line), true
		}
	}
	return "", false
}

// claudeErrorResult is the text of the stream's last result event when it is
// an error, as Claude Code ends a turn that an API error stopped.
func claudeErrorResult(stdout string) (string, bool) {
	text, found := "", false
	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 0, 64*1024), len(stdout)+1)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Type    string `json:"type"`
			IsError bool   `json:"is_error"`
			Result  string `json:"result"`
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Type != "result" {
			continue
		}
		text, found = event.Result, event.IsError
	}
	return text, found
}
