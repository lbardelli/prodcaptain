package ask

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func twoQuestions() []Question {
	return []Question{
		{Question: "Who uses it?", Header: "Users", Options: []Option{{Label: "Operators", Description: "People who run it"}, {Label: "Reviewers"}}},
		{Question: "Which parts?", Options: []Option{{Label: "API"}, {Label: "UI"}}, MultiSelect: true},
	}
}

// A record keeps the step's pauses and answers across loads, and a step that
// has none starts with an empty one.
func TestRecordRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r, err := Load(dir, "brief/intake")
	if err != nil || r.Step != "brief/intake" || len(r.Answered) != 0 || r.Pause != nil {
		t.Fatalf("Load of a step with no record = %+v, %v; want an empty record", r, err)
	}
	if err := r.Ask(twoQuestions(), "toolu_1"); err != nil {
		t.Fatal(err)
	}
	r.Session = "s1"
	if err := Save(dir, &r); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, "brief/intake")
	if err != nil {
		t.Fatal(err)
	}
	if got.Session != "s1" || got.Pause == nil || got.Pause.N != 1 || got.Pause.ToolUseID != "toolu_1" || len(got.Pause.Questions) != 2 {
		t.Fatalf("the saved record read back as %+v", got)
	}
	if !strings.HasSuffix(Path(dir, "brief/intake"), "/questions/brief~intake.json") {
		t.Errorf("Path = %s, want the step's IDs joined by ~ under questions/", Path(dir, "brief/intake"))
	}
	if _, err := Load(dir, "other"); err != nil {
		t.Errorf("another step's record: %v", err)
	}
}

// A pause asks one to four questions, each with its own text.
func TestCheckQuestions(t *testing.T) {
	t.Parallel()
	five := make([]Question, 5)
	for i := range five {
		five[i] = Question{Question: string(rune('a' + i))}
	}
	for name, qs := range map[string][]Question{
		"none":      nil,
		"too many":  five,
		"no text":   {{Question: "  "}},
		"same text": {{Question: "Why?"}, {Question: "Why?"}},
	} {
		if err := CheckQuestions(qs); err == nil {
			t.Errorf("%s: CheckQuestions accepted %v", name, qs)
		}
	}
	if err := CheckQuestions(twoQuestions()); err != nil {
		t.Errorf("two questions: %v", err)
	}
}

// A reply must fit its pause: every question answered, no answer to a
// question not asked, accept and change only at a proposal to finish, and a
// revision only of an earlier answer.
func TestCheckReply(t *testing.T) {
	t.Parallel()
	r := Record{Step: "s", Answered: []Answered{{Question: "Earlier?", Answer: "yes", Via: ViaBox}}}
	if err := r.Ask(twoQuestions(), ""); err != nil {
		t.Fatal(err)
	}
	asking := r.Pause
	finish := &Pause{N: 2, Summary: "done"}
	both := map[string]string{"Who uses it?": "Operators", "Which parts?": "API, UI"}
	cases := []struct {
		name  string
		pause *Pause
		reply Reply
		ok    bool
	}{
		{"all answered", asking, Reply{Action: ActionAnswer, Answers: both}, true},
		{"one missing", asking, Reply{Action: ActionAnswer, Answers: map[string]string{"Who uses it?": "Operators"}}, false},
		{"blank answer", asking, Reply{Action: ActionAnswer, Answers: map[string]string{"Who uses it?": " ", "Which parts?": "UI"}}, false},
		{"not asked", asking, Reply{Action: ActionAnswer, Answers: map[string]string{"Who uses it?": "a", "Which parts?": "b", "Else?": "c"}}, false},
		{"accept at a question", asking, Reply{Action: ActionAccept}, false},
		{"answer at a finish", finish, Reply{Action: ActionAnswer, Answers: both}, false},
		{"accept", finish, Reply{Action: ActionAccept}, true},
		{"accept with text", finish, Reply{Action: ActionAccept, Text: "ok"}, false},
		{"accept with a revision", finish, Reply{Action: ActionAccept, Revised: map[string]string{"Earlier?": "no"}}, false},
		{"change", finish, Reply{Action: ActionChange, Text: "shorter"}, true},
		{"change with no text", finish, Reply{Action: ActionChange}, false},
		{"revision", asking, Reply{Action: ActionAnswer, Answers: both, Revised: map[string]string{"Earlier?": "no"}}, true},
		{"revision of nothing", asking, Reply{Action: ActionAnswer, Answers: both, Revised: map[string]string{"Never?": "no"}}, false},
		{"unknown action", asking, Reply{Action: "skip"}, false},
	}
	for _, c := range cases {
		err := r.Check(c.pause, &c.reply)
		if (err == nil) != c.ok {
			t.Errorf("%s: Check = %v, want ok %v", c.name, err, c.ok)
		}
	}
}

// Settling a reply adds its answers to the answers so far once, replaces a
// revised earlier answer, and a new session is told only the latest answer
// to each question.
func TestSettleAndCarried(t *testing.T) {
	t.Parallel()
	r := Record{Step: "s", Answered: []Answered{{Question: "Earlier?", Answer: "yes", Via: ViaTerminal}}}
	if err := r.Ask(twoQuestions(), ""); err != nil {
		t.Fatal(err)
	}
	r.Pause.Reply = &Reply{Action: ActionAnswer, Answers: map[string]string{"Who uses it?": "Operators", "Which parts?": "API"}, Revised: map[string]string{"Earlier?": "no"}}
	r.Settle()
	r.Settle() // a turn that runs again settles nothing twice
	if len(r.Answered) != 3 {
		t.Fatalf("answers so far = %+v, want the earlier one and the two new", r.Answered)
	}
	if a := r.Answered[0]; a.Answer != "no" || !a.Revised {
		t.Errorf("the revised answer = %+v, want no, revised", a)
	}
	carried := Carried(&r)
	for _, want := range []string{"Earlier?\n  Answer: no", "Who uses it?\n  Answer: Operators", "Which parts?\n  Answer: API", "Don't ask them again"} {
		if !strings.Contains(carried, want) {
			t.Errorf("Carried lacks %q:\n%s", want, carried)
		}
	}
	if strings.Contains(carried, "Answer: yes") {
		t.Errorf("Carried gives the answer the operator changed:\n%s", carried)
	}
	if Carried(&Record{}) != "" {
		t.Error("Carried of a step with no answers is not empty")
	}
}

// The reply goes to an agent without a question tool as text: the
// revisions, then the answers or the change.
func TestAnswersText(t *testing.T) {
	t.Parallel()
	p := &Pause{Questions: twoQuestions(), Reply: &Reply{Action: ActionAnswer, Answers: map[string]string{"Who uses it?": "Operators", "Which parts?": "API, UI"}, Revised: map[string]string{"Earlier?": "no"}}}
	text := AnswersText(p)
	rev, ans := strings.Index(text, "New answer: no"), strings.Index(text, "Which parts?\n  Answer: API, UI")
	if rev < 0 || ans < 0 || rev > ans {
		t.Errorf("AnswersText = %q, want the revision, then each answer", text)
	}
	change := AnswersText(&Pause{Summary: "s", Reply: &Reply{Action: ActionChange, Text: "Shorter, please"}})
	if !strings.Contains(change, "asks for this change:\nShorter, please") {
		t.Errorf("AnswersText of a change = %q", change)
	}
}

// An agent without a question tool ends its turn with its questions in a
// block: the last block counts, a turn with none proposes to finish, and a
// block that holds no questions is an error.
func TestParseBlock(t *testing.T) {
	t.Parallel()
	qs, ok, err := ParseBlock("I read the code.\n" + BlockStart + "\n```json\n{\"questions\": [{\"question\": \"Who?\", \"options\": [{\"label\": \"Me\"}]}]}\n```\n" + BlockEnd)
	if err != nil || !ok || len(qs) != 1 || qs[0].Question != "Who?" || qs[0].Options[0].Label != "Me" {
		t.Fatalf("ParseBlock = %+v, %v, %v", qs, ok, err)
	}
	if _, ok, err := ParseBlock("All done: the brief is written."); ok || err != nil {
		t.Errorf("a turn with no block: ok %v, err %v; want a proposal to finish", ok, err)
	}
	if _, ok, err := ParseBlock(BlockStart + "{\"questions\": []}" + BlockEnd); !ok || err == nil {
		t.Errorf("an empty block: ok %v, err %v; want an error", ok, err)
	}
	qs, _, err = ParseBlock(BlockStart + `{"questions":[{"question":"Old?"}]}` + BlockEnd + "\n" + BlockStart + `{"questions":[{"question":"New?"}]}` + BlockEnd)
	if err != nil || len(qs) != 1 || qs[0].Question != "New?" {
		t.Errorf("two blocks: %+v, %v; want the last", qs, err)
	}
}

func hookInput(t *testing.T, toolUseID string, questions []Question) *bytes.Reader {
	t.Helper()
	input, _ := json.Marshal(map[string]any{"questions": questions})
	data, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion", "tool_use_id": toolUseID, "tool_input": json.RawMessage(input)})
	return bytes.NewReader(data)
}

func decision(t *testing.T, out *bytes.Buffer) hookDecision {
	t.Helper()
	var o hookOutput
	if err := json.Unmarshal(out.Bytes(), &o); err != nil {
		t.Fatalf("the hook wrote %q: %v", out.String(), err)
	}
	if o.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Errorf("hookEventName = %q", o.HookSpecificOutput.HookEventName)
	}
	return o.HookSpecificOutput
}

// The PreToolUse hook defers every question until the operator answered the
// pause, then allows the deferred call, and only it, with their answers and
// any revision.
func TestPreHook(t *testing.T) {
	t.Parallel()
	r := Record{Step: "s", Answered: []Answered{{Question: "Earlier?", Answer: "yes"}}}
	if err := r.Ask(twoQuestions(), "toolu_1"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Pre(&r, hookInput(t, "toolu_1", twoQuestions()), &out); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, &out); d.PermissionDecision != "defer" {
		t.Fatalf("an unanswered pause: decision %q, want defer", d.PermissionDecision)
	}
	r.Pause.Reply = &Reply{Action: ActionAnswer, Answers: map[string]string{"Who uses it?": "Operators", "Which parts?": "API, UI"}, Revised: map[string]string{"Earlier?": "no"}}
	out.Reset()
	if err := Pre(&r, hookInput(t, "toolu_1", twoQuestions()), &out); err != nil {
		t.Fatal(err)
	}
	d := decision(t, &out)
	answers, _ := d.UpdatedInput["answers"].(map[string]any)
	if d.PermissionDecision != "allow" || answers["Who uses it?"] != "Operators" || answers["Which parts?"] != "API, UI" {
		t.Fatalf("the answered call: %+v, want allow with the answers", d)
	}
	if qs, _ := d.UpdatedInput["questions"].([]any); len(qs) != 2 {
		t.Errorf("updatedInput lost the questions: %+v", d.UpdatedInput)
	}
	if !strings.Contains(d.AdditionalContext, "New answer: no") {
		t.Errorf("additionalContext = %q, want the revision", d.AdditionalContext)
	}
	// Another call, even with the same questions, is the agent asking again.
	out.Reset()
	if err := Pre(&r, hookInput(t, "toolu_2", twoQuestions()), &out); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, &out); d.PermissionDecision != "defer" {
		t.Errorf("a new call: decision %q, want defer", d.PermissionDecision)
	}
	// Without call IDs, the same questions are the pause's.
	r.Pause.ToolUseID = ""
	out.Reset()
	if err := Pre(&r, hookInput(t, "", twoQuestions()), &out); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, &out); d.PermissionDecision != "allow" {
		t.Errorf("the same questions with no call IDs: decision %q, want allow", d.PermissionDecision)
	}
	out.Reset()
	if err := Pre(&r, strings.NewReader("not json"), &out); err != nil {
		t.Fatal(err)
	}
	if d := decision(t, &out); d.PermissionDecision != "defer" {
		t.Errorf("unreadable input: decision %q, want defer", d.PermissionDecision)
	}
}

// The PostToolUse hook in a terminal records the answers given there, from
// the call's input or its response, once.
func TestPostHook(t *testing.T) {
	t.Parallel()
	r := Record{Step: "s", Answered: []Answered{}}
	input, _ := json.Marshal(map[string]any{"questions": twoQuestions(), "answers": map[string]any{"Who uses it?": "Operators"}})
	data, _ := json.Marshal(map[string]any{"tool_name": "AskUserQuestion", "tool_input": json.RawMessage(input),
		"tool_response": map[string]any{"answers": map[string]any{"Which parts?": []any{"API", "UI"}}}})
	added, err := Post(&r, bytes.NewReader(data))
	if err != nil || !added || len(r.Answered) != 1 || r.Answered[0].Answer != "Operators" || r.Answered[0].Via != ViaTerminal {
		t.Fatalf("Post from the input = %v, %v, %+v", added, err, r.Answered)
	}
	noInput, _ := json.Marshal(map[string]any{"questions": twoQuestions()})
	data, _ = json.Marshal(map[string]any{"tool_name": "AskUserQuestion", "tool_input": json.RawMessage(noInput),
		"tool_response": map[string]any{"answers": map[string]any{"Which parts?": []any{"API", "UI"}}}})
	if added, err := Post(&r, bytes.NewReader(data)); err != nil || !added || r.Answered[1].Answer != "API, UI" {
		t.Fatalf("Post from the response = %v, %v, %+v", added, err, r.Answered)
	}
	if added, _ := Post(&r, bytes.NewReader(data)); added {
		t.Error("the same answer was recorded twice")
	}
	other, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{}})
	if added, err := Post(&r, bytes.NewReader(other)); added || err != nil {
		t.Errorf("another tool: %v, %v", added, err)
	}
}

// The box's view of a pause carries the step, its questions or summary, and
// each earlier question once, with its latest answer.
func TestViewOf(t *testing.T) {
	t.Parallel()
	r := Record{Step: "plan", Answered: []Answered{{Question: "A?", Answer: "1"}, {Question: "B?", Answer: "2"}, {Question: "A?", Answer: "3"}}}
	r.Propose("  I wrote the plan.  ")
	v := ViewOf(&r)
	if v.Kind != Kind || v.Step != "plan" || v.N != 1 || v.Summary != "I wrote the plan." || len(v.Questions) != 0 {
		t.Errorf("ViewOf = %+v", v)
	}
	if len(v.Answered) != 2 || v.Answered[0].Answer != "3" || v.Answered[1].Question != "B?" {
		t.Errorf("the answers so far = %+v, want A? with its latest answer, then B?", v.Answered)
	}
}

// What the agent is doing is recorded while it works and removed after.
func TestActivity(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, ok := ReadActivity(dir); ok {
		t.Fatal("an activity with none recorded")
	}
	if err := SetActivity(dir, "assess", "Reading the project"); err != nil {
		t.Fatal(err)
	}
	if a, ok := ReadActivity(dir); !ok || a.Step != "assess" || a.Doing != "Reading the project" {
		t.Errorf("ReadActivity = %+v, %v", a, ok)
	}
	if err := SetActivity(dir, "assess", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadActivity(dir); ok {
		t.Error("the activity is still there once cleared")
	}
}
