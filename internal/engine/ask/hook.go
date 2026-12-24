package ask

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"prodcaptain/internal/agentcli"
)

// HookInput is what Claude gives a question tool hook on its standard input:
// the call, and for PostToolUse its response.
type HookInput struct {
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input"`
	ToolUseID    string          `json:"tool_use_id"`
	ToolResponse json.RawMessage `json:"tool_response"`
}

// hookOutput is a PreToolUse hook's decision.
type hookOutput struct {
	HookSpecificOutput hookDecision `json:"hookSpecificOutput"`
}

type hookDecision struct {
	HookEventName            string         `json:"hookEventName"`
	PermissionDecision       string         `json:"permissionDecision"`
	PermissionDecisionReason string         `json:"permissionDecisionReason,omitempty"`
	UpdatedInput             map[string]any `json:"updatedInput,omitempty"`
	AdditionalContext        string         `json:"additionalContext,omitempty"`
}

// Pre is the question tool's PreToolUse hook (ADR-019), on the step's
// record r. A call the operator answered in the box, the pause's own, is
// allowed with their answers, and any revision is added for the agent.
// Every other call is deferred: in `claude -p` its turn ends with the
// questions, which the run then parks with; an interactive terminal ignores
// the defer and asks them itself. It writes the decision to out.
func Pre(r *Record, in io.Reader, out io.Writer) error {
	var h HookInput
	if err := json.NewDecoder(in).Decode(&h); err != nil {
		return writeDecision(out, defer_("ProdCaptain could not read the hook input: "+err.Error()))
	}
	p := r.Pause
	if h.ToolName != agentcli.AskTool || p == nil || p.Reply == nil || p.Reply.Action != ActionAnswer || !samePause(p, &h) {
		return writeDecision(out, defer_("ProdCaptain asks the operator in the box"))
	}
	input := map[string]any{}
	if err := json.Unmarshal(h.ToolInput, &input); err != nil || input == nil {
		return writeDecision(out, defer_("ProdCaptain could not read the question's input"))
	}
	answers := map[string]string{}
	for _, q := range p.Questions {
		answers[q.Question] = strings.TrimSpace(p.Reply.Answers[q.Question])
	}
	input["answers"] = answers
	return writeDecision(out, hookDecision{
		HookEventName: "PreToolUse", PermissionDecision: "allow",
		PermissionDecisionReason: "the operator answered in the box",
		UpdatedInput:             input, AdditionalContext: Revisions(p.Reply),
	})
}

// samePause reports whether the call is the one the pause asked: the same
// call, when both name it, else the same questions.
func samePause(p *Pause, h *HookInput) bool {
	if p.ToolUseID != "" && h.ToolUseID != "" {
		return p.ToolUseID == h.ToolUseID
	}
	questions, err := DecodeQuestions(h.ToolInput)
	if err != nil || len(questions) != len(p.Questions) {
		return false
	}
	for i := range questions {
		if questions[i].Question != p.Questions[i].Question {
			return false
		}
	}
	return true
}

func defer_(reason string) hookDecision {
	return hookDecision{HookEventName: "PreToolUse", PermissionDecision: "defer", PermissionDecisionReason: reason}
}

func writeDecision(out io.Writer, d hookDecision) error {
	return json.NewEncoder(out).Encode(hookOutput{HookSpecificOutput: d})
}

// Post is the question tool's PostToolUse hook in a terminal: it adds the
// answers the operator gave there to the record's answers so far, so a step
// that goes on in the box doesn't ask them again. It reports whether it
// added any. An answer it can't find is not recorded.
func Post(r *Record, in io.Reader) (bool, error) {
	var h HookInput
	if err := json.NewDecoder(in).Decode(&h); err != nil {
		return false, fmt.Errorf("read the hook input: %w", err)
	}
	if h.ToolName != agentcli.AskTool {
		return false, nil
	}
	var call struct {
		Questions []Question      `json:"questions"`
		Answers   json.RawMessage `json:"answers"`
	}
	if err := json.Unmarshal(h.ToolInput, &call); err != nil {
		return false, fmt.Errorf("read the question's input: %w", err)
	}
	answers := answerMap(call.Answers)
	if len(answers) == 0 {
		var resp struct {
			Answers json.RawMessage `json:"answers"`
		}
		if json.Unmarshal(h.ToolResponse, &resp) == nil {
			answers = answerMap(resp.Answers)
		}
	}
	added := false
	for _, q := range call.Questions {
		a := strings.TrimSpace(answers[strings.TrimSpace(q.Question)])
		if a == "" {
			continue
		}
		if old := r.answer(strings.TrimSpace(q.Question)); old != nil && old.Answer == a {
			continue
		}
		r.Answered = append(r.Answered, Answered{Question: strings.TrimSpace(q.Question), Answer: a, Via: ViaTerminal, At: Now()})
		added = true
	}
	return added, nil
}

// answerMap reads answers given as an object of question text to answer.
func answerMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return out
	}
	for q, a := range obj {
		switch v := a.(type) {
		case string:
			out[strings.TrimSpace(q)] = v
		case []any:
			var parts []string
			for _, p := range v {
				if s, ok := p.(string); ok {
					parts = append(parts, s)
				}
			}
			out[strings.TrimSpace(q)] = strings.Join(parts, ", ")
		}
	}
	return out
}
