package ask

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// BlockStart and BlockEnd enclose the questions an agent without a question
// tool ends its turn with, as JSON {"questions": [...]}: Codex's (ADR-019).
const (
	BlockStart = "<prodcaptain-questions>"
	BlockEnd   = "</prodcaptain-questions>"
)

// Preamble is what a step that asks in the box is told first: how its
// questions reach the operator, and how it ends. cli is the agent's CLI:
// Claude asks with its question tool; any other ends its turn with the
// questions in a block.
func Preamble(cli string) string {
	var b strings.Builder
	b.WriteString("You work with the operator through ProdCaptain's question box, not a terminal. ")
	if cli == "claude" {
		fmt.Fprintf(&b, "Ask the operator with the AskUserQuestion tool, up to %d related questions in one call, each with its options and a short description of each. ", MaxQuestions)
	} else {
		fmt.Fprintf(&b, "When you need the operator, end your turn with a message whose last part is %s, then a JSON object {\"questions\": [{\"question\": \"…\", \"header\": \"…\", \"options\": [{\"label\": \"…\", \"description\": \"…\"}], \"multiSelect\": false}]}, then %s. Ask at most %d related questions at once, each with its options. Your next turn starts with the operator's answers. ", BlockStart, BlockEnd, MaxQuestions)
	}
	b.WriteString("The operator can always give their own answer instead of an option. " +
		"Put everything the operator needs to answer in the question itself: a table or a proposed text in Markdown is fine. " +
		"Never ask the operator to approve a permission: a command your permissions don't allow is refused, so go on without it, or ask the operator to run it themselves. " +
		"When the step's work is done, end your turn with a short summary of what you did and what you leave for later, and no question: " +
		"the operator then accepts it, which ends the step, or asks for a change, which you get as your next message.\n\n")
	return b.String()
}

// Carried is what a step that starts a new session is told of the answers
// the operator gave so far in the step, in another session or a terminal:
// it doesn't ask them again. Empty when there are none.
func Carried(r *Record) string {
	if len(r.Answered) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nThe operator already answered these questions in this step, in an earlier session. Don't ask them again; use these answers:\n")
	for _, a := range latest(r.Answered) {
		fmt.Fprintf(&b, "- %s\n  Answer: %s\n", a.Question, a.Answer)
	}
	return b.String()
}

// AnswersText is the reply to a pause as a message to the agent: for a
// CLI without a question tool, the answers; for a change, what to change.
// The reply's revisions come first.
func AnswersText(p *Pause) string {
	var parts []string
	if rev := Revisions(p.Reply); rev != "" {
		parts = append(parts, rev)
	}
	switch p.Reply.Action {
	case ActionAnswer:
		var b strings.Builder
		b.WriteString("The operator's answers:\n")
		for _, q := range p.Questions {
			fmt.Fprintf(&b, "- %s\n  Answer: %s\n", q.Question, strings.TrimSpace(p.Reply.Answers[q.Question]))
		}
		parts = append(parts, strings.TrimRight(b.String(), "\n"))
	case ActionChange:
		parts = append(parts, ChangeText(p.Reply.Text))
	}
	return strings.Join(parts, "\n\n")
}

// ChangeText is a change the operator asked for, as a message to the agent.
func ChangeText(text string) string {
	return "The operator doesn't accept the step as it is, and asks for this change:\n" + strings.TrimSpace(text) +
		"\n\nMake the change. When the work is done, end your turn with a short summary again."
}

var blockRE = regexp.MustCompile(`(?s)` + regexp.QuoteMeta(BlockStart) + `\s*(.*?)\s*` + regexp.QuoteMeta(BlockEnd))

// ParseBlock reads the questions an agent ended its turn with, in the last
// block of response. ok is false when there is none: the agent proposes to
// finish. A block that doesn't hold questions is an error.
func ParseBlock(response string) (questions []Question, ok bool, err error) {
	all := blockRE.FindAllStringSubmatch(response, -1)
	if len(all) == 0 {
		return nil, false, nil
	}
	body := strings.TrimSpace(all[len(all)-1][1])
	// A fenced JSON block inside the markers is read too.
	body = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(body, "```json"), "```"), "```"))
	questions, err = DecodeQuestions([]byte(body))
	if err != nil {
		return nil, true, fmt.Errorf("the agent's %s block: %w", BlockStart, err)
	}
	return questions, true, nil
}

// DecodeQuestions reads a question tool's input, {"questions": [...]}, and
// checks it.
func DecodeQuestions(input []byte) ([]Question, error) {
	var in struct {
		Questions []Question `json:"questions"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	for i := range in.Questions {
		in.Questions[i].Question = strings.TrimSpace(in.Questions[i].Question)
		if in.Questions[i].Options == nil {
			in.Questions[i].Options = []Option{}
		}
	}
	if err := CheckQuestions(in.Questions); err != nil {
		return nil, err
	}
	return in.Questions, nil
}

// View is the form park data of a step waiting in the box: the step, its
// pause, the questions or the summary, and the answers so far, which the
// operator may go back to and change.
type View struct {
	Kind      string     `json:"kind"`
	Step      string     `json:"step"`
	N         int        `json:"n"`
	Questions []Question `json:"questions,omitempty"`
	Summary   string     `json:"summary,omitempty"`
	Answered  []Answered `json:"answered"`
}

// ViewOf is the view of the record's pause.
func ViewOf(r *Record) View {
	v := View{Kind: Kind, Step: r.Step, Answered: latest(r.Answered)}
	if p := r.Pause; p != nil {
		v.N, v.Questions, v.Summary = p.N, p.Questions, p.Summary
	}
	return v
}

// latest are the answers so far, each question once, with its latest answer,
// in the order they were first asked.
func latest(all []Answered) []Answered {
	index := map[string]int{}
	out := []Answered{}
	for _, a := range all {
		if i, ok := index[a.Question]; ok {
			out[i] = a
			continue
		}
		index[a.Question] = len(out)
		out = append(out, a)
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
