package exec

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
)

// boxCtx is the context of a detached driver whose run asks in the box, in
// the run folder dir.
func boxCtx(dir string) *model.ExecutionContext {
	ctx := makeCtx()
	ctx.SessionDir = dir
	ctx.ParkInteractive, ctx.AskInBox = true, true
	return ctx
}

// claudeTurn is a headless Claude stream whose turn ends with result: a
// question deferred by the hook, or, with no questions, a final answer.
func claudeTurn(t *testing.T, session string, toolUseID string, questions []ask.Question, result string) string {
	t.Helper()
	event := map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": session, "result": result}
	if questions != nil {
		event["stop_reason"] = "tool_deferred"
		event["deferred_tool_use"] = map[string]any{"id": toolUseID, "name": "AskUserQuestion", "input": map[string]any{"questions": questions}}
	} else {
		event["stop_reason"] = "end_turn"
	}
	line, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return `{"type":"system","subtype":"init","session_id":"` + session + `"}` + "\n" + string(line) + "\n"
}

// reply records the operator's reply to the step's pause, as
// `prodcaptain answer` does.
func reply(t *testing.T, dir, step string, r ask.Reply) ask.Record {
	t.Helper()
	rec, err := ask.Load(dir, step)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Check(rec.Pause, &r); err != nil {
		t.Fatalf("the reply %+v does not fit the pause: %v", r, err)
	}
	rec.Pause.Reply = &r
	if err := ask.Save(dir, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// prompt is the prompt of a Claude invocation: what follows --, or "" when
// it sends none.
func promptOf(args []string) string {
	if i := slices.Index(args, "--"); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// ADR-019: in a run that asks in the box, the driver runs an interactive
// step headless. Its question parks the run with the questions; the answers
// continue the same session, which the question tool's hook gives them to;
// the agent's turn without a question proposes to finish; a change continues
// the session with what to change; and accepting completes the step with no
// agent.
func TestInteractiveStepAsksInTheBox(t *testing.T) {
	dir := t.TempDir()
	step := model.Step{ID: "assess", Mode: model.ModeInteractive, Prompt: "Assess the project.", Session: model.SessionNew}
	questions := []ask.Question{{Question: "Who uses it?", Header: "Users", Options: []ask.Option{{Label: "Operators", Description: "People who run it"}, {Label: "Reviewers"}}}}

	// Turn 1: the agent asks.
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-1", "toolu_1", questions, "")}}}
	ctx := boxCtx(dir)
	outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
	if err != nil || outcome != OutcomeAborted {
		t.Fatalf("turn 1: %q, %v; want aborted at the question", outcome, err)
	}
	park := ctx.Halt.Park()
	if park == nil || park.Kind != model.ParkForm || park.Step != "assess" || !strings.Contains(park.Reason, "Who uses it?") || !strings.Contains(park.Next, "--attach") {
		t.Fatalf("turn 1 park = %+v; want a form park at assess, with the question", park)
	}
	if v, ok := park.Data.(ask.View); !ok || v.Kind != ask.Kind || v.N != 1 || len(v.Questions) != 1 {
		t.Fatalf("turn 1 park data = %#v; want the step's view", park.Data)
	}
	args := runner.calls[0]
	settings := args[slices.Index(args, "--settings")+1]
	for _, want := range []string{"-p", "--permission-prompt-tool", "mcp__prodcaptain__permission", "--mcp-config", "--permission-mode"} {
		if !slices.Contains(args, want) {
			t.Errorf("turn 1 args lack %q: %q", want, args)
		}
	}
	if !strings.Contains(settings, `"PreToolUse"`) || !strings.Contains(settings, `"matcher":"AskUserQuestion"`) || !strings.Contains(settings, "ask-hook pre") {
		t.Errorf("turn 1 settings = %s; want the question tool's PreToolUse hook", settings)
	}
	if i := slices.Index(args, "--disallowedTools"); i >= 0 && args[i+1] == "AskUserQuestion" {
		t.Errorf("turn 1 takes the question tool away: %q", args)
	}
	prompt := promptOf(args)
	if !strings.HasPrefix(prompt, ask.Preamble("claude")) || !strings.Contains(prompt, "Assess the project.") || strings.Contains(prompt, autonomyPreamble) {
		t.Errorf("turn 1 prompt = %q; want the box's preamble and the step's prompt, not the autonomous one", prompt)
	}
	rec, err := ask.Load(dir, "assess")
	if err != nil || rec.Session != "sess-1" || rec.Pause == nil || rec.Pause.ToolUseID != "toolu_1" {
		t.Fatalf("turn 1 record = %+v, %v", rec, err)
	}

	// A resume before the operator answers parks there again, with no agent.
	ctx = boxCtx(dir)
	runner = &mockRunner{}
	if outcome, _ := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); outcome != OutcomeAborted || len(runner.calls) != 0 || ctx.Halt.Park() == nil {
		t.Fatalf("an unanswered question: %q, %d agents; want the run parked again, no agent", outcome, len(runner.calls))
	}

	// Turn 2: the answer continues the session, with no prompt: the hook
	// gives the call its answer. The agent then proposes to finish.
	reply(t, dir, "assess", ask.Reply{Action: ask.ActionAnswer, Answers: map[string]string{"Who uses it?": "Operators"}})
	runner = &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-1", "", nil, "I wrote the assessment.")}}}
	ctx = boxCtx(dir)
	if outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeAborted {
		t.Fatalf("turn 2: %q, %v; want aborted at the proposal to finish", outcome, err)
	}
	args = runner.calls[0]
	if i := slices.Index(args, "--resume"); i < 0 || args[i+1] != "sess-1" || promptOf(args) != "" {
		t.Errorf("turn 2 args = %q; want --resume sess-1 and no prompt", args)
	}
	rec, _ = ask.Load(dir, "assess")
	if len(rec.Answered) != 1 || rec.Answered[0].Answer != "Operators" || rec.Pause == nil || !rec.Pause.Finish() || rec.Pause.Summary != "I wrote the assessment." || rec.Pause.N != 2 {
		t.Fatalf("turn 2 record = %+v; want the answer kept and a proposal to finish", rec)
	}
	if !strings.Contains(ctx.Halt.Park().Reason, "proposes to finish") {
		t.Errorf("turn 2 park = %+v", ctx.Halt.Park())
	}

	// Turn 3: a change continues the session with what to change.
	reply(t, dir, "assess", ask.Reply{Action: ask.ActionChange, Text: "Name the risks."})
	runner = &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-1", "", nil, "I added the risks.")}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted {
		t.Fatalf("turn 3: %q; want aborted at a new proposal", outcome)
	}
	args = runner.calls[0]
	if i := slices.Index(args, "--resume"); i < 0 || args[i+1] != "sess-1" || !strings.Contains(promptOf(args), "asks for this change:\nName the risks.") {
		t.Errorf("turn 3 args = %q; want the session continued with the change", args)
	}

	// Accept completes the step, with no agent, and a later run of the step
	// starts over.
	reply(t, dir, "assess", ask.Reply{Action: ask.ActionAccept})
	runner = &mockRunner{}
	ctx = boxCtx(dir)
	if outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeSuccess || len(runner.calls) != 0 || ctx.Halt.Park() != nil {
		t.Fatalf("accept: %q, %v, %d agents; want success with no agent", outcome, err, len(runner.calls))
	}
	if rec, _ := ask.Load(dir, "assess"); !rec.Done {
		t.Errorf("the accepted step's record is not done: %+v", rec)
	}
	runner = &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-2", "toolu_9", questions, "")}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted || slices.Contains(runner.calls[0], "--resume") {
		t.Errorf("the step run again: %q, %q; want a new session", outcome, runner.calls[0])
	}
}

// A turn that fails keeps no session: the step goes on in a new one, which
// is told the answers so far, so no answered question is asked again (J5.3).
func TestBoxTurnThatFailsStartsANewSessionWithTheAnswers(t *testing.T) {
	dir := t.TempDir()
	step := model.Step{ID: "plan", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
	rec := ask.Record{Step: "plan", Session: "sess-1", CLI: "claude", Answered: []ask.Answered{}}
	if err := rec.Ask([]ask.Question{{Question: "Which order?", Options: []ask.Option{{Label: "A first"}}}}, "toolu_1"); err != nil {
		t.Fatal(err)
	}
	rec.Pause.Reply = &ask.Reply{Action: ask.ActionAnswer, Answers: map[string]string{"Which order?": "A first"}}
	if err := ask.Save(dir, &rec); err != nil {
		t.Fatal(err)
	}
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stderr: "boom"}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeFailed {
		t.Fatalf("a failed turn: %q; want failed", outcome)
	}
	got, _ := ask.Load(dir, "plan")
	if got.Session != "" || got.Pause != nil || len(got.Answered) != 1 {
		t.Fatalf("after a failed turn the record is %+v; want no session or pause, the answer kept", got)
	}
	runner = &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-2", "", nil, "Planned.")}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted {
		t.Fatalf("the next turn: %q", outcome)
	}
	args := runner.calls[0]
	if slices.Contains(args, "--resume") || !strings.Contains(promptOf(args), "Which order?\n  Answer: A first") {
		t.Errorf("the next turn = %q; want a new session told the answer so far", args)
	}
}

// pendingReply is a step's record, its session sess-1 on cli, whose pause
// has a reply that no session took yet, with a new answer to an earlier
// question: an answer to its question, or, at its proposal to finish, a
// change or an accept. Each is a record Record.Check lets through.
func pendingReply(t *testing.T, dir, cli string, action string) {
	t.Helper()
	rec := ask.Record{Step: "plan", Session: "sess-1", CLI: cli,
		Answered: []ask.Answered{{Question: "Who uses it?", Answer: "Operators", Via: ask.ViaBox}}}
	reply := &ask.Reply{Action: action}
	switch action {
	case ask.ActionAnswer:
		if err := rec.Ask([]ask.Question{{Question: "Which order?", Options: []ask.Option{{Label: "A first"}}}}, "toolu_1"); err != nil {
			t.Fatal(err)
		}
		reply.Answers = map[string]string{"Which order?": "A first"}
	default:
		rec.Propose("I planned it.")
		if action == ask.ActionChange {
			reply.Text = "Name the risks."
		}
	}
	if action != ask.ActionAccept {
		reply.Revised = map[string]string{"Who uses it?": "Auditors"}
	}
	if err := rec.Check(rec.Pause, reply); err != nil {
		t.Fatalf("the fixture's reply %+v: %v", reply, err)
	}
	rec.Pause.Reply = reply
	if err := ask.Save(dir, &rec); err != nil {
		t.Fatal(err)
	}
}

// R2-2: a change the operator asked for survives a turn that got it and
// failed: the next box session, or a terminal that takes the step over, is
// told it; and a turn that ends well with it lets it go.
func TestChangeOutlivesAFailedTurn(t *testing.T) {
	dir := t.TempDir()
	step := model.Step{ID: "plan", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
	pendingReply(t, dir, "claude", ask.ActionChange)
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 1, Stderr: "boom"}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeFailed {
		t.Fatalf("the change turn: %q; want failed", outcome)
	}
	if !strings.Contains(promptOf(runner.calls[0]), "Name the risks.") {
		t.Fatalf("the change turn's prompt = %q; want the change", promptOf(runner.calls[0]))
	}
	ctx := boxCtx(dir)
	ctx.AskInBox = false
	carried, _, err := terminalQuestions(ctx, &step, "codex")
	if err != nil || !strings.Contains(carried, "Name the risks.") {
		t.Fatalf("a terminal after the failed turn is told %q (%v); want the change", carried, err)
	}
	runner = &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-2", "", nil, "Planned, with the risks.")}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted {
		t.Fatalf("the next box turn: %q; want it parked at its proposal", outcome)
	}
	if prompt := promptOf(runner.calls[0]); slices.Contains(runner.calls[0], "--resume") || !strings.Contains(prompt, "Name the risks.") {
		t.Errorf("the next box turn = %q; want a new session told the change", runner.calls[0])
	}
	if rec, _ := ask.Load(dir, "plan"); rec.Change != "" {
		t.Errorf("after a turn that ended well with the change, the record keeps it: %q", rec.Change)
	}
}

// R5-1: a step whose ID is activity keeps its record through the end of a
// turn that asks: what its agent was doing is recorded apart, and clearing
// that record at the turn's end doesn't take the step's with it.
func TestStepNamedActivityKeepsItsRecord(t *testing.T) {
	dir := t.TempDir()
	step := model.Step{ID: "activity", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
	questions := []ask.Question{{Question: "Who uses it?", Options: []ask.Option{{Label: "Operators"}}}}
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-1", "toolu_1", questions, "")}}}
	if outcome, err := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); err != nil || outcome != OutcomeAborted {
		t.Fatalf("the turn: %q, %v; want aborted at the question", outcome, err)
	}
	rec, err := ask.Load(dir, "activity")
	if err != nil || rec.Pause == nil || rec.Session != "sess-1" {
		t.Errorf("the step's record after its turn = %+v (%v); want its question and session", rec, err)
	}
}

// R4-1: a turn whose session can't be found, here a new Codex session whose
// CLI reports no thread, leaves no session or pause, like any turn that
// fails: the next turn starts the step over, so the failed turn's handoff
// is not kept, and is still told the change the operator asked for.
func TestTurnWithNoSessionStartsTheStepOver(t *testing.T) {
	dir := t.TempDir()
	// The reply was made on Claude; the step now runs on Codex, so the turn
	// starts a new session that only the CLI can name.
	pendingReply(t, dir, "claude", ask.ActionChange)
	step := model.Step{ID: "plan", CLI: "codex", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
	stream := `{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"Planned."}}` + "\n" +
		`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}` + "\n"
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: stream}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeFailed {
		t.Fatalf("a turn with no session: %q; want failed", outcome)
	}
	rec, err := ask.Load(dir, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Pause != nil || rec.Session != "" || rec.Change != "Name the risks." {
		t.Errorf("after a turn with no session the record = %+v; want no pause or session, and the change kept", rec)
	}
	turn, _, handled := beginBox(boxCtx(dir), &step, "", time.Now(), &mockLogger{})
	if handled || turn.goesOn() {
		t.Errorf("the next turn: handled %v, goes on %v; want a turn that starts the step over", handled, !handled && turn.goesOn())
	}
	if !handled {
		if prompt := turn.prompt("Plan it.", "codex"); !strings.Contains(prompt, "Name the risks.") {
			t.Errorf("the next turn's prompt = %q; want the change", prompt)
		}
	}
}

// R2-3: a step the operator accepted in the box completes with no agent
// however it is taken up next: by a driver that asks in a terminal, or by
// an attach.
func TestAcceptedStepCompletesOnEveryPath(t *testing.T) {
	old := interactiveRunnerFn
	interactiveRunnerFn = func(_ []string, _ directRunOptions) (interactive.DirectResult, error) {
		t.Fatal("an accepted step started its agent in a terminal")
		return interactive.DirectResult{}, nil
	}
	defer func() { interactiveRunnerFn = old }()
	for _, c := range []struct {
		name string
		park bool
	}{{"a driver that asks in a terminal", true}, {"an attach", false}} {
		dir := t.TempDir()
		pendingReply(t, dir, "claude", ask.ActionAccept)
		ctx := boxCtx(dir)
		ctx.ParkInteractive, ctx.AskInBox = c.park, false
		runner := &mockRunner{}
		step := model.Step{ID: "plan", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
		outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{})
		if err != nil || outcome != OutcomeSuccess || len(runner.calls) != 0 || ctx.Halt.Park() != nil {
			t.Errorf("%s: %q, %v, %d agents, park %+v; want success with no agent", c.name, outcome, err, len(runner.calls), ctx.Halt.Park())
		}
		if rec, _ := ask.Load(dir, "plan"); !rec.Done {
			t.Errorf("%s: the accepted step's record is not done", c.name)
		}
	}
}

// R1-1: a reply turn that can't continue the paused session, here because
// the step now runs on another CLI, starts a new one told the reply's answer
// and the earlier answer it changed, so neither is asked again or stale.
func TestBoxTurnOnAnotherCLICarriesTheReply(t *testing.T) {
	dir := t.TempDir()
	step := model.Step{ID: "plan", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
	pendingReply(t, dir, "codex", ask.ActionAnswer)
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-2", "", nil, "Planned.")}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted {
		t.Fatalf("the reply turn: %q; want it parked at its proposal", outcome)
	}
	prompt := promptOf(runner.calls[0])
	if slices.Contains(runner.calls[0], "--resume") || !strings.Contains(prompt, "Which order?\n  Answer: A first") ||
		!strings.Contains(prompt, "Who uses it?\n  Answer: Auditors") || strings.Contains(prompt, "Answer: Operators") {
		t.Errorf("the new session's prompt = %q; want the reply's answer and the changed earlier answer, not the stale one", prompt)
	}
}

// R1-1: a terminal that takes over a step whose box reply no session took
// is told that reply: its answers and changed answers, and a change it asks
// for; and the record keeps them.
func TestTerminalTakesTheBoxReply(t *testing.T) {
	for _, action := range []string{ask.ActionAnswer, ask.ActionChange} {
		dir := t.TempDir()
		ctx := boxCtx(dir)
		ctx.AskInBox = false
		step := model.Step{ID: "plan", Mode: model.ModeInteractive, Prompt: "Plan it.", Session: model.SessionNew}
		pendingReply(t, dir, "claude", action)
		carried, _, err := terminalQuestions(ctx, &step, "codex")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(carried, "Who uses it?\n  Answer: Auditors") || strings.Contains(carried, "Answer: Operators") {
			t.Errorf("%s: the terminal is told %q; want the changed earlier answer, not the stale one", action, carried)
		}
		if action == ask.ActionAnswer && !strings.Contains(carried, "Which order?\n  Answer: A first") {
			t.Errorf("answer: the terminal is told %q; want the reply's answer", carried)
		}
		if action == ask.ActionChange && !strings.Contains(carried, "Name the risks.") {
			t.Errorf("change: the terminal is told %q; want the change asked for", carried)
		}
		rec, _ := ask.Load(dir, "plan")
		if rec.Pause != nil || rec.Session != "" || rec.Answered[0].Answer != "Auditors" {
			t.Errorf("%s: the record after the terminal took it = %+v; want the changed answer kept, no pause or session", action, rec)
		}
		if action != ask.ActionChange {
			continue
		}
		// R2-2: the terminal's session didn't complete the step. The next
		// terminal, and the next box session, are still told the change.
		if carried, _, err := terminalQuestions(ctx, &step, "codex"); err != nil || !strings.Contains(carried, "Name the risks.") {
			t.Errorf("change: a second terminal is told %q (%v); want the change still", carried, err)
		}
		runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: claudeTurn(t, "sess-2", "", nil, "Planned, with the risks.")}}}
		if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted || !strings.Contains(promptOf(runner.calls[0]), "Name the risks.") {
			t.Errorf("change: the box turn after a terminal that didn't complete the step: %q, prompt %q; want it told the change", outcome, promptOf(runner.calls[0]))
		}
		// A step a terminal completes lets a kept change go with its record.
		rec, _ = ask.Load(dir, "plan")
		rec.Pause, rec.Session, rec.Change = nil, "", "Name the risks."
		rec.Answered = nil
		if err := ask.Save(dir, &rec); err != nil {
			t.Fatal(err)
		}
		if err := finishTerminalQuestions(ctx, &step); err != nil {
			t.Fatal(err)
		}
		if rec, _ = ask.Load(dir, "plan"); !rec.Done {
			t.Errorf("change: a step completed in a terminal with only a kept change leaves its record open: %+v", rec)
		}
	}
}

// Codex has no question tool or hooks: its turn ends with its questions in a
// block, and the answers continue its session as its next prompt.
func TestCodexStepAsksInTheBoxWithABlock(t *testing.T) {
	dir := t.TempDir()
	step := model.Step{ID: "contracts", CLI: "codex", Mode: model.ModeInteractive, Prompt: "Draft the contracts.", Session: model.SessionNew}
	thread := "0199a213-81c0-7800-8aa1-bbab2a035a53"
	message := "I read the brief.\n" + ask.BlockStart + `{"questions": [{"question": "Keep J2?", "options": [{"label": "Yes"}, {"label": "No"}]}]}` + ask.BlockEnd
	stream := `{"type":"thread.started","thread_id":"` + thread + `"}` + "\n" +
		`{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":` + jsonString(t, message) + `}}` + "\n" +
		`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}` + "\n"
	runner := &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: stream}}}
	ctx := boxCtx(dir)
	if outcome, err := ExecuteAgentStep(&step, ctx, runner, &mockLogger{}); err != nil || outcome != OutcomeAborted {
		t.Fatalf("codex turn 1: %q, %v", outcome, err)
	}
	args := runner.calls[0]
	if args[0] != "codex" || !slices.Contains(args, "exec") || !strings.Contains(promptOf(args), ask.BlockStart) {
		t.Fatalf("codex turn 1 args = %q; want a headless turn told to end with a block", args)
	}
	rec, _ := ask.Load(dir, "contracts")
	if rec.Session != thread || rec.Pause == nil || rec.Pause.Questions[0].Question != "Keep J2?" {
		t.Fatalf("codex turn 1 record = %+v", rec)
	}
	reply(t, dir, "contracts", ask.Reply{Action: ask.ActionAnswer, Answers: map[string]string{"Keep J2?": "Yes"}})
	runner = &mockRunner{results: []ProcessResult{{ExitCode: 0, Stdout: `{"type":"thread.started","thread_id":"` + thread + `"}` + "\n" +
		`{"type":"item.completed","item":{"id":"i2","type":"agent_message","text":"Done."}}` + "\n" + `{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}` + "\n"}}}
	if outcome, _ := ExecuteAgentStep(&step, boxCtx(dir), runner, &mockLogger{}); outcome != OutcomeAborted {
		t.Fatalf("codex turn 2: %q", outcome)
	}
	args = runner.calls[0]
	if !slices.Contains(args, "resume") || !slices.Contains(args, thread) || !strings.Contains(args[len(args)-1], "Keep J2?\n  Answer: Yes") {
		t.Errorf("codex turn 2 args = %q; want the session resumed with the answers as its prompt", args)
	}
	if rec, _ := ask.Load(dir, "contracts"); rec.Pause == nil || !rec.Pause.Finish() || rec.Pause.Summary != "Done." {
		t.Errorf("codex turn 2 record = %+v; want a proposal to finish", rec)
	}
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
