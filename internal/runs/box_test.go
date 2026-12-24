package runs_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/app"
	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/runs"
)

// ADR-019, end to end: an interactive step that asks in the extension's box,
// with the stub Claude, real git, the shipped run-skill workflow and the
// question tool's real hook.

// boxWork is the stub Claude's work in a run that asks in the box. Its first
// headless turn writes the handoff and ends deferred at a question; each
// later turn ends with a summary, and the second gives the deferred call to
// the PreToolUse hook its settings name, as Claude does on resume, keeping the
// hook's decision in $stub/decision. Every headless turn's arguments are
// kept in $stub/turn-<n>. In a terminal, the agent writes the handoff; with
// $stub/answer-in-terminal, it answers its question there through the
// PostToolUse hook and leaves without completing the step.
const boxWork = `question='{"questions":[{"question":"Who uses it?","header":"Users","options":[{"label":"Operators","description":"People who run it"},{"label":"Reviewers"}]}]}'
if printf '%s\n' "$args" | grep -qx -- -p; then
  n=$(( $(cat "$stub/turns" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$stub/turns"
  printf '%s\n' "$args" > "$stub/turn-$n"
  if [ "$n" -eq 1 ]; then
    echo '` + "HANDOFF" + `' > "$handoff"
    echo '{"type":"result","subtype":"success","stop_reason":"tool_deferred","session_id":"sess-1","deferred_tool_use":{"id":"toolu_1","name":"AskUserQuestion","input":'"$question"'}}'
    exit 0
  fi
  if [ "$n" -eq 2 ]; then
    hook=$(printf '%s\n' "$args" | sed -n 's/.*"command":"\([^"]*ask-hook pre[^"]*\)".*/\1/p')
    printf '%s' '{"tool_name":"AskUserQuestion","tool_use_id":"toolu_1","tool_input":'"$question"'}' | eval "$hook" > "$stub/decision"
  fi
  echo '{"type":"result","subtype":"success","stop_reason":"end_turn","session_id":"sess-1","result":"I wrote the brief."}'
  exit 0
fi
echo '` + "HANDOFF" + `' > "$handoff"
if [ -e "$stub/answer-in-terminal" ]; then
  hook=$(printf '%s\n' "$args" | sed -n 's/.*"command":"\([^"]*ask-hook post[^"]*\)".*/\1/p')
  printf '%s' '{"tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Who uses it?","options":[]}],"answers":{"Who uses it?":"Reviewers"}}}' | eval "$hook"
  exit 0
fi
`

// boxProject is an interactive project whose commands run as the extension
// runs them: its runs ask in the box.
func boxProject(t *testing.T) *project {
	t.Helper()
	p := interactiveProject(t, "")
	write(t, filepath.Join(p.stub, "work.sh"), strings.ReplaceAll(boxWork, "HANDOFF", handoffJSON("done", "Wrote the brief.")), 0o600)
	p.env = append(p.env, app.AskEnv+"="+app.AskInBox)
	return p
}

func (p *project) turn(t *testing.T, n int) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.stub, "turn-"+string(rune('0'+n))))
	if err != nil {
		t.Fatalf("turn %d: %v", n, err)
	}
	return string(data)
}

// The step asks; a stop and a resume at the question park it there again
// with no agent; the answer continues the same session, through the hook; a
// change, with a new answer to the earlier question, continues it again; and
// accepting completes the step and the run. No terminal is ever asked for.
func TestStepAsksInTheBox(t *testing.T) {
	t.Parallel()
	p := boxProject(t)
	r := p.start(t, "run-skill", "skill=project-intake", "class=interactive", "--wait")
	want(t, r, "form", "interactive/implement", "asks: Who uses it?")
	if runs.Asking(r.Dir) != runs.InBox || !runs.StepQuestion(r.Park) {
		t.Fatalf("the run asks in the %s, parked at %+v; want the box, at the step's question", runs.Asking(r.Dir), r.Park)
	}
	first := p.turn(t, 1)
	for _, w := range []string{"-p\n", "--permission-prompt-tool\nmcp__prodcaptain__permission\n", "ask-hook pre", "ProdCaptain's question box"} {
		if !strings.Contains(first, w) {
			t.Errorf("the first turn lacks %q:\n%s", w, first)
		}
	}
	if n := len(p.interactiveLaunches(t, "claude")); n != 0 {
		t.Fatalf("claude ran %d times in a terminal; want none", n)
	}

	// R1-2: a resume at the command line that is refused, here as an
	// invalid change, leaves the run asking in the box.
	cli := *p
	cli.env = slices.DeleteFunc(slices.Clone(p.env), func(v string) bool { return strings.HasPrefix(v, app.AskEnv+"=") })
	if e := cli.prodcaptain(t, "resume", r.ID, "--fix-handoff"); e.Error == nil {
		t.Fatal("resume --fix-handoff of a run at a question was allowed")
	}
	if runs.Asking(r.Dir) != runs.InBox {
		t.Fatalf("a refused resume left the run asking in the %s; want the box", runs.Asking(r.Dir))
	}

	// A stop and a resume at the question: it is asked again, with no agent.
	p.ok(t, "stop", r.ID)
	if again := p.ok(t, "resume", r.ID, "--wait").Result.Info; again.Status != "form" || !strings.Contains(again.Park.Reason, "Who uses it?") {
		t.Fatalf("resume at the question: %s, %+v; want the question again", again.Status, again.Park)
	}
	if n := len(p.agentLaunches(t, "claude")); n != 1 {
		t.Fatalf("claude ran %d times; want once: a resume at a question starts no agent", n)
	}

	// The answer, in the operator's own words, continues the session.
	p.ok(t, "answer", r.ID, "--wait", `{"action": "answer", "answers": {"Who uses it?": "Operators and auditors"}}`)
	now := settled(t, r)
	want(t, now, "form", "interactive/implement", "proposes to finish")
	if second := p.turn(t, 2); !strings.Contains(second, "--resume\nsess-1\n") || strings.Contains(second, "\n--\n") {
		t.Errorf("the second turn doesn't continue sess-1 with no prompt:\n%s", second)
	}
	decision, err := os.ReadFile(filepath.Join(p.stub, "decision"))
	if err != nil || !strings.Contains(string(decision), `"permissionDecision":"allow"`) || !strings.Contains(string(decision), `"Who uses it?":"Operators and auditors"`) {
		t.Fatalf("the hook decided %s (%v); want allow with the answer", decision, err)
	}

	// Go back: a change, with a new answer to the earlier question.
	p.ok(t, "answer", r.ID, "--wait", `{"action": "change", "text": "Name the risks.", "revised": {"Who uses it?": "Reviewers"}}`)
	want(t, settled(t, r), "form", "interactive/implement", "proposes to finish")
	third := p.turn(t, 3)
	if !strings.Contains(third, "--resume\nsess-1\n") || !strings.Contains(third, "New answer: Reviewers") || !strings.Contains(third, "Name the risks.") {
		t.Errorf("the third turn doesn't continue sess-1 with the new answer and the change:\n%s", third)
	}
	if e := p.prodcaptain(t, "answer", r.ID, `{"action": "accept", "revised": {"Who uses it?": "Operators"}}`); e.Error == nil {
		t.Error("accept with a new answer, which the agent would never get, was recorded")
	}

	p.ok(t, "answer", r.ID, "--wait", `{"action": "accept"}`)
	want(t, settled(t, r), runs.Completed, "", "")
	if n := len(p.agentLaunches(t, "claude")); n != 3 {
		t.Errorf("claude ran %d times; want three turns: accepting starts no agent", n)
	}
	if rec, err := ask.Load(r.Dir, "interactive/implement"); err != nil || !rec.Done || rec.Answered[0].Answer != "Reviewers" {
		t.Errorf("the step's record = %+v, %v; want it done, with the changed answer", rec, err)
	}
}

// A step waiting in the box goes on in a terminal with resume --attach, told
// the question still open; an answer given there is kept, and when the step
// doesn't finish there, the box goes on in a new session told that answer,
// so it is not asked again. A run started at the command line goes on in the
// box the other way.
func TestStepMovesBetweenTheBoxAndATerminal(t *testing.T) {
	t.Parallel()
	p := boxProject(t)
	r := p.start(t, "run-skill", "skill=project-intake", "class=interactive", "--wait")
	want(t, r, "form", "interactive/implement", "asks: Who uses it?")

	write(t, filepath.Join(p.stub, "answer-in-terminal"), "", 0o600)
	a := p.attach(t, r.ID)
	if err := os.Remove(filepath.Join(p.stub, "answer-in-terminal")); err != nil {
		t.Fatal(err)
	}
	if a.err == nil || !strings.Contains(a.output, "did not complete") {
		t.Fatalf("an attach whose step didn't complete = %v; printed:\n%s", a.err, a.output)
	}
	terminal := p.interactiveLaunches(t, "claude")
	if len(terminal) != 1 || !strings.Contains(terminal[0], "ask them here:\n- Who uses it?") || !strings.Contains(terminal[0], "ask-hook post") {
		t.Fatalf("the terminal session = %q; want it told the open question, with the hook that records answers", terminal)
	}
	if runs.Asking(r.Dir) != runs.InTerminal {
		t.Errorf("after an attach the run asks in the %s; want a terminal", runs.Asking(r.Dir))
	}
	rec, err := ask.Load(r.Dir, "interactive/implement")
	if err != nil || len(rec.Answered) != 1 || rec.Answered[0].Answer != "Reviewers" || rec.Answered[0].Via != ask.ViaTerminal || rec.Session != "" || rec.Pause != nil {
		t.Fatalf("the record after the terminal = %+v, %v; want the answer given there, and no session or pause", rec, err)
	}

	// The extension resumes it: the box goes on in a new session, told the
	// answer.
	if e := p.ok(t, "resume", r.ID, "--wait"); e.Result.Info.Status != "form" {
		t.Fatalf("resume in the box: %+v", e.Result.Info)
	}
	if turn := p.turn(t, 2); strings.Contains(turn, "--resume\n") || !strings.Contains(turn, "Who uses it?\n  Answer: Reviewers") {
		t.Errorf("the box's new session isn't told the terminal's answer:\n%s", turn)
	}

	// A run started at the command line waits for a terminal; the extension
	// continues it in the box.
	cli := interactiveProject(t, "")
	write(t, filepath.Join(cli.stub, "work.sh"), strings.ReplaceAll(boxWork, "HANDOFF", handoffJSON("done", "Wrote the brief.")), 0o600)
	started := cli.start(t, "run-skill", "skill=project-intake", "class=interactive", "--wait")
	want(t, started, "terminal", "interactive/implement", "runs in a terminal")
	cli.env = append(cli.env, app.AskEnv+"="+app.AskInBox)
	if e := cli.ok(t, "resume", started.ID, "--wait"); e.Result.Info.Status != "form" || !strings.Contains(e.Result.Info.Park.Reason, "Who uses it?") {
		t.Fatalf("the extension's resume of a run waiting for a terminal: %+v; want its question in the box", e.Result.Info)
	}
}
