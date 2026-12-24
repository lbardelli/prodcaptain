// Package ask keeps what an interactive agent step asked the operator, and
// what they answered, in the run folder (ADR-019): one record per step, read
// by the box in the extension, by `prodcaptain answer`, by the question tool's
// hooks and by a terminal that goes on with the step, so an answer given in
// one place is never asked again in another.
//
// A step that asks in the box runs headless. Each time its agent asks, its
// turn ends with the questions, the run parks, and the answers continue the
// same session. When the agent ends a turn without a question, it proposes to
// finish, with a summary: the operator accepts it, which completes the step,
// or asks for a change, which continues the session with it. An answer is
// input, never an approval.
package ask

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"prodcaptain/internal/engine/stateio"
)

// Dir is the run folder's folder of question records, one per step.
const Dir = "questions"

// Kind is the form park data's kind for a step's question, which tells it
// from form.ask's.
const Kind = "step"

// The replies to a pause: Answer gives the answers to its questions; at a
// proposal to finish, Accept completes the step and Change continues it with
// what the operator asks for.
const (
	ActionAnswer = "answer"
	ActionAccept = "accept"
	ActionChange = "change"
)

// Via says where a question was answered.
const (
	ViaBox      = "box"
	ViaTerminal = "terminal"
)

// MaxQuestions is the most questions one pause asks, as Claude's question
// tool takes them.
const MaxQuestions = 4

// maxText is the longest answer or change, in characters.
const maxText = 10000

// maxSummary is the longest summary a proposal to finish keeps, in
// characters.
const maxSummary = 20000

// Option is one answer a question suggests.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Question is one question of a pause, as Claude's question tool asks it.
// With MultiSelect, the operator may pick several options, and the answer
// joins their labels with commas.
type Question struct {
	Question    string   `json:"question"`
	Header      string   `json:"header,omitempty"`
	Options     []Option `json:"options"`
	MultiSelect bool     `json:"multiSelect,omitempty"`
}

// Answered is a question of the step the operator answered, and where.
// Revised is set when they changed the answer later.
type Answered struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Via      string `json:"via"`
	At       string `json:"at"`
	Revised  bool   `json:"revised,omitempty"`
}

// Reply is the operator's reply to a pause: its action; for an answer, the
// answer to each question, by its text; for a change, what to change.
// Revised are new answers to questions the step asked earlier, by their
// text: going back to an earlier question.
type Reply struct {
	Action  string            `json:"action"`
	Answers map[string]string `json:"answers,omitempty"`
	Text    string            `json:"text,omitempty"`
	Revised map[string]string `json:"revised,omitempty"`
	At      string            `json:"at,omitempty"`
}

// Pause is where the step waits: its questions, or, with none, its
// proposal to finish, with the agent's summary. N counts the step's pauses,
// from 1. ToolUseID is the deferred call that asked the questions, when the
// agent's CLI names it. Reply is the operator's, once given.
type Pause struct {
	N         int        `json:"n"`
	Questions []Question `json:"questions,omitempty"`
	ToolUseID string     `json:"tool_use_id,omitempty"`
	Summary   string     `json:"summary,omitempty"`
	Reply     *Reply     `json:"reply,omitempty"`
	// Settled is set once the reply's answers are in the answers so far.
	Settled bool `json:"settled,omitempty"`
}

// Finish reports whether the pause is a proposal to finish.
func (p *Pause) Finish() bool { return len(p.Questions) == 0 }

// Record is questions/<step>.json: the step's agent session in the box, on
// its CLI and account; the questions answered so far; the pause it waits at;
// and Done once the operator accepted it.
type Record struct {
	Step     string     `json:"step"`
	CLI      string     `json:"cli,omitempty"`
	Account  int        `json:"account,omitempty"`
	Session  string     `json:"session,omitempty"`
	Pauses   int        `json:"pauses"`
	Answered []Answered `json:"answered"`
	Pause    *Pause     `json:"pause,omitempty"`
	// Change is a change the operator asked for whose turn failed or was
	// stopped: the next session is told it, until a turn that got it ends
	// with a question or a proposal to finish.
	Change string `json:"change,omitempty"`
	Done   bool   `json:"done,omitempty"`
}

// Path is the record of the step at path, step IDs joined by "/", in the run
// folder runDir.
func Path(runDir, step string) string {
	return filepath.Join(runDir, Dir, strings.ReplaceAll(step, "/", "~")+".json")
}

// Load reads the record of the step at path, or a new one when the step has
// none.
func Load(runDir, step string) (Record, error) {
	data, err := os.ReadFile(Path(runDir, step)) // #nosec G304 -- the run's own folder
	if errors.Is(err, os.ErrNotExist) {
		return Record{Step: step, Answered: []Answered{}}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", Path(runDir, step), err)
	}
	if r.Step != step {
		return Record{}, fmt.Errorf("%s is the record of step %q, not %q", Path(runDir, step), r.Step, step)
	}
	if r.Answered == nil {
		r.Answered = []Answered{}
	}
	return r, nil
}

// Save writes the record durably.
func Save(runDir string, r *Record) error {
	path := Path(runDir, r.Step)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return stateio.WriteJSONDurable(path, r)
}

// Leave drops the step's session and pause, for a session that takes the
// step over or a turn that failed: a change the pause's reply asked for is
// kept in Change, so the next session is told it until a turn that got it
// ends with a question or a proposal to finish.
func (r *Record) Leave() {
	if p := r.Pause; p != nil && p.Reply != nil && p.Reply.Action == ActionChange {
		r.Change = strings.TrimSpace(p.Reply.Text)
	}
	r.Session, r.Pause = "", nil
}

// CloseAll marks every record in the run folder runDir that is not done as
// done, so each of those steps starts over, in a new session from its
// prompt, when the run reaches it again: for a resume that moves the run
// back, whose earlier steps run again (J5.4, J8.9).
func CloseAll(runDir string) error {
	entries, err := os.ReadDir(filepath.Join(runDir, Dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		step := strings.ReplaceAll(strings.TrimSuffix(name, ".json"), "~", "/")
		r, err := Load(runDir, step)
		if err != nil {
			return err
		}
		if r.Done {
			continue
		}
		r.Done = true
		if err := Save(runDir, &r); err != nil {
			return err
		}
	}
	return nil
}

// Now is the time a record notes, in UTC; a test replaces it.
var Now = func() string { return time.Now().UTC().Format(time.RFC3339) }

// Ask records the questions the agent asked as the step's next pause.
func (r *Record) Ask(questions []Question, toolUseID string) error {
	if err := CheckQuestions(questions); err != nil {
		return err
	}
	r.Pauses++
	r.Pause = &Pause{N: r.Pauses, Questions: questions, ToolUseID: toolUseID}
	return nil
}

// Propose records the agent's proposal to finish, with its summary, as the
// step's next pause.
func (r *Record) Propose(summary string) {
	summary = strings.TrimSpace(summary)
	if utf8.RuneCountInString(summary) > maxSummary {
		summary = string([]rune(summary)[:maxSummary]) + "\n\n[…]"
	}
	r.Pauses++
	r.Pause = &Pause{N: r.Pauses, Summary: summary}
}

// CheckQuestions refuses a pause that asks nothing or more than MaxQuestions,
// a question with no text, and two with the same text: an answer is given
// by the question's text.
func CheckQuestions(questions []Question) error {
	switch {
	case len(questions) == 0:
		return errors.New("the agent asked no question")
	case len(questions) > MaxQuestions:
		return fmt.Errorf("the agent asked %d questions at once; at most %d", len(questions), MaxQuestions)
	}
	seen := map[string]bool{}
	for _, q := range questions {
		text := strings.TrimSpace(q.Question)
		switch {
		case text == "":
			return errors.New("the agent asked a question with no text")
		case seen[text]:
			return fmt.Errorf("the agent asked %q twice", text)
		}
		seen[text] = true
	}
	return nil
}

// Check refuses a reply that doesn't fit the pause p: an answer at a proposal
// to finish, or one missing a question's answer; an accept or a change at a
// question; a change with no text; and any text too long. A revision must
// name a question the step answered earlier.
func (r *Record) Check(p *Pause, reply *Reply) error {
	long := func(s string) bool { return !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxText }
	switch reply.Action {
	case ActionAnswer:
		if p.Finish() {
			return errors.New("the step proposes to finish: accept it, or ask for a change")
		}
		for name := range reply.Answers {
			if !asks(p, name) {
				return fmt.Errorf("the step did not ask %q", name)
			}
		}
		for _, q := range p.Questions {
			a := strings.TrimSpace(reply.Answers[q.Question])
			switch {
			case a == "":
				return fmt.Errorf("answer %q", q.Question)
			case long(a):
				return fmt.Errorf("an answer is at most %d characters of UTF-8", maxText)
			}
		}
	case ActionAccept, ActionChange:
		if !p.Finish() {
			return fmt.Errorf("the step asks a question: answer it, not %s", reply.Action)
		}
		if len(reply.Answers) > 0 {
			return fmt.Errorf("%s takes no answers", reply.Action)
		}
		text := strings.TrimSpace(reply.Text)
		switch {
		case reply.Action == ActionChange && text == "":
			return errors.New("say what to change")
		case reply.Action == ActionAccept && text != "":
			return errors.New("accept takes no text")
		case reply.Action == ActionAccept && len(reply.Revised) > 0:
			return errors.New("accept ends the step, so the agent would never get the new answers: ask for a change instead")
		case long(text):
			return fmt.Errorf("a change is at most %d characters of UTF-8", maxText)
		}
	default:
		return fmt.Errorf("the action must be %s, %s or %s, not %q", ActionAnswer, ActionAccept, ActionChange, reply.Action)
	}
	for q, a := range reply.Revised {
		if r.answer(q) == nil {
			return fmt.Errorf("the step has no earlier answer to %q", q)
		}
		if strings.TrimSpace(a) == "" || long(a) {
			return fmt.Errorf("the new answer to %q must have text, at most %d characters", q, maxText)
		}
	}
	return nil
}

func asks(p *Pause, question string) bool {
	for _, q := range p.Questions {
		if q.Question == question {
			return true
		}
	}
	return false
}

// answer is the latest answer the step recorded to question, or nil.
func (r *Record) answer(question string) *Answered {
	for i := len(r.Answered) - 1; i >= 0; i-- {
		if r.Answered[i].Question == question {
			return &r.Answered[i]
		}
	}
	return nil
}

// Settle moves the pause's answers, and its revisions, into the answers so
// far, as given in the box. It leaves the pause, which the step's agent is
// given next.
func (r *Record) Settle() {
	if r.Pause == nil || r.Pause.Reply == nil || r.Pause.Settled {
		return
	}
	r.Pause.Settled = true
	reply := r.Pause.Reply
	for q, a := range reply.Revised {
		if old := r.answer(q); old != nil {
			old.Answer, old.Revised, old.At = strings.TrimSpace(a), true, reply.At
		}
	}
	for _, q := range r.Pause.Questions {
		if a, ok := reply.Answers[q.Question]; ok {
			r.Answered = append(r.Answered, Answered{Question: q.Question, Answer: strings.TrimSpace(a), Via: ViaBox, At: reply.At})
		}
	}
}

// Revisions says which earlier answers the reply changes, for the agent.
func Revisions(reply *Reply) string {
	if reply == nil || len(reply.Revised) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("The operator changed their answers to earlier questions of this step:\n")
	for _, q := range sortedKeys(reply.Revised) {
		fmt.Fprintf(&b, "- %s\n  New answer: %s\n", q, strings.TrimSpace(reply.Revised[q]))
	}
	b.WriteString("Take the new answers into account from here on.")
	return b.String()
}

// ActivityFile is the run folder's record of what the agent of the step
// that asks in the box is doing, while it works: {step, doing, at}. The Run
// screen shows it. It is not in Dir, where every file is one step's record.
const ActivityFile = "activity.json"

// ActivityPath is ActivityFile in the run folder runDir.
func ActivityPath(runDir string) string { return filepath.Join(runDir, ActivityFile) }

// Activity is ActivityFile's record.
type Activity struct {
	Step  string `json:"step"`
	Doing string `json:"doing"`
	At    string `json:"at"`
}

// SetActivity records what the step's agent is doing; an empty doing
// removes the record.
func SetActivity(runDir, step, doing string) error {
	path := ActivityPath(runDir)
	if doing == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return stateio.WriteJSONAtomic(path, Activity{Step: step, Doing: doing, At: Now()})
}

// ReadActivity is what the agent of the run in runDir that asks in the box
// is doing, or false when it records nothing.
func ReadActivity(runDir string) (Activity, bool) {
	data, err := os.ReadFile(ActivityPath(runDir)) // #nosec G304 -- the run's own folder
	if err != nil {
		return Activity{}, false
	}
	var a Activity
	if json.Unmarshal(data, &a) != nil || a.Doing == "" {
		return Activity{}, false
	}
	return a, true
}
