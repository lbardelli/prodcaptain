package agentcli

import (
	"strings"
	"testing"
)

// The refusal fixtures are what the pinned CLIs printed for a model they
// don't offer (#93): Codex 0.177.4 signed in with a ChatGPT account, and
// Claude Code 2.1.332, each given gpt-5.6-terra.
const (
	codexModelRefused = `{"type":"thread.started","thread_id":"01a2d5f0-e1bb-7340-8781-457414eadda8"}
{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Model metadata for ` + "`gpt-5.6-terra`" + ` not found. Defaulting to fallback metadata; this can degrade performance and cause issues."}}
{"type":"turn.started"}
{"type":"error","message":"The 'gpt-5.6-terra' model is not supported when using Codex with a ChatGPT account."}
{"type":"turn.failed","error":{"message":"The 'gpt-5.6-terra' model is not supported when using Codex with a ChatGPT account."}}
`
	claudeModelRefused = `{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","result":"There's an issue with the selected model (gpt-5.6-terra). It may not exist or you may not have access to it. Run --model to pick a different model."}
`
	claudeModelRefusedTag = `[claude-code:unrecognized_model] {"model":"gpt-5.6-terra","query_source":"sdk"}
`
)

// A turn whose CLI refused its model is classified as such, in the CLI's own
// words; no other failure is, quota, capacity and an agent's own message
// quoting the words included.
func TestClassifyModelRefusal(t *testing.T) {
	codex, claude := &CodexAdapter{}, &ClaudeAdapter{}
	for _, tt := range []struct {
		name                 string
		adapter              ModelRefusalClassifier
		exit                 int
		stdout, stderr, want string // want: "" is no refusal
	}{
		{"codex refuses the model", codex, 1, codexModelRefused, "", "codex: The 'gpt-5.6-terra' model is not supported when using Codex with a ChatGPT account."},
		{"codex: model not found", codex, 1, codexFailed("model_not_found: The model `gpt-x` does not exist"), "", "codex: model_not_found: The model `gpt-x` does not exist"},
		{"claude: the error result and the tag", claude, 1, claudeModelRefused, claudeModelRefusedTag, "claude: There's an issue with the selected model (gpt-5.6-terra). It may not exist or you may not have access to it. Run --model to pick a different model."},
		{"claude: the tag alone", claude, 1, "", claudeModelRefusedTag, "claude: " + strings.TrimSpace(claudeModelRefusedTag)},

		{"codex quota", codex, 1, codexFailed("You've hit your usage limit."), "", ""},
		{"codex at capacity", codex, 1, codexFailed("The model is at capacity. Please try again later."), "", ""},
		{"codex: the metadata warning of a turn that worked", codex, 0, strings.Split(codexModelRefused, "{\"type\":\"turn.started\"}")[0], "", ""},
		{"codex: the words in an agent message", codex, 1, `{"type":"item.completed","item":{"type":"agent_message","text":"the model is not supported"}}` + "\n", "", ""},
		{"codex refusal with another exit", codex, 2, codexModelRefused, "", ""},
		{"claude quota", claude, 1, claudeResult("429", "usage_limit_reached"), "", ""},
		{"claude: the words in an agent message", claude, 1, `{"type":"assistant","message":{"content":[{"type":"text","text":"There's an issue with the selected model"}]}}` + "\n", "", ""},
		{"claude: a turn that worked", claude, 0, claudeModelRefused, claudeModelRefusedTag, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, refused := tt.adapter.ClassifyModelRefusal(tt.exit, tt.stdout, tt.stderr)
			if refused != (tt.want != "") || got != tt.want {
				t.Errorf("ClassifyModelRefusal = %q, %t; want %q, %t", got, refused, tt.want, tt.want != "")
			}
		})
	}
}

// The adapters implement the engine's optional model refusal interface.
var (
	_ ModelRefusalClassifier = (*ClaudeAdapter)(nil)
	_ ModelRefusalClassifier = (*CodexAdapter)(nil)
)
