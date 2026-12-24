package journeys

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/form"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// fixture is a run of the journey builder's built-ins, with no agent: the
// test writes each designer answer and each operator answer itself. Its
// worktree is a git checkout, and its profile's user_journey document is
// docs/journeys.md.
type fixture struct {
	worktree, home, runDir string
	fns                    map[string]steps.Func
}

func setup(t *testing.T, budgets map[string]int) *fixture {
	t.Helper()
	worktree, _ := gittest.Clone(t)
	home := t.TempDir()
	f := &fixture{worktree: worktree, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1")}
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}], "plans_dir": "docs/plans"}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "t", "command": "true", "required": true, "timeout_s": 60}]}`)
	for _, name := range []string{"journeys.json", "handoff.json"} {
		data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(f.runDir, stateio.SnapshotDir, "schemas", name), string(data))
	}
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "journey-builder", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	pins, _ := json.Marshal(profile.Pins{Budgets: budgets})
	writeFile(t, filepath.Join(f.runDir, profile.PinsFile), string(pins))
	// The run holds the worktree's claim, as its claim step, or in setup
	// mode the setup run, takes it.
	gitDir, err := claim.GitDir(worktree)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, "run-1"); err != nil {
		t.Fatal(err)
	}
	f.fns = Builder{Getenv: func(name string) string {
		if name == "PRODCAPTAIN_HOME" {
			return home
		}
		return ""
	}}.builtins()
	return f
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) step(t *testing.T, name string, with ...string) steps.Result {
	t.Helper()
	in := steps.Input{StepID: name, RunDir: f.runDir, ProjectRoot: f.worktree, WorkingDir: f.worktree, With: map[string]string{}}
	for i := 0; i < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	res, err := f.fns[name](context.Background(), in)
	if err != nil {
		t.Fatalf("%s %v: %v", name, with, err)
	}
	return res
}

// turn starts turn n (from 0): it must ask a question, and its captures are
// returned.
func (f *fixture) turn(t *testing.T, n int) map[string]string {
	t.Helper()
	res := f.step(t, TurnInputName, "turn", strconv.Itoa(n))
	if res.Outcome.Status != steps.StatusOK || res.Captures["done"] != "false" {
		t.Fatalf("turn %d: %+v; want a question", n, res)
	}
	return res.Captures
}

// designer writes the designer's answer to turn n, as the engine saves it.
func (f *fixture) designer(t *testing.T, n int, answer string) {
	t.Helper()
	writeFile(t, filepath.Join(f.runDir, prompt.AnswersDir, "journeys-"+strconv.Itoa(n)+".json"), answer)
}

// render renders turn n's answer, at attempt.
func (f *fixture) render(t *testing.T, n, attempt int) steps.Result {
	t.Helper()
	return f.step(t, RenderName, "turn", strconv.Itoa(n), "attempt", strconv.Itoa(attempt), "answer", "journeys-"+strconv.Itoa(n)+".json")
}

// reply writes the operator's answer to question n, as `prodcaptain answer`
// does once form.ask parked with the question rendered.
func (f *fixture) reply(t *testing.T, rendered steps.Result, action, text string) {
	t.Helper()
	n, _ := strconv.Atoi(rendered.Captures["n"])
	data, _ := json.Marshal(form.Answer{N: n, Question: rendered.Captures["question"], Action: action, Text: text})
	writeFile(t, form.File(f.runDir, n), string(data))
}

func options(t *testing.T, rendered steps.Result) []string {
	t.Helper()
	var list []string
	if err := json.Unmarshal([]byte(rendered.Captures["options"]), &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func (f *fixture) state(t *testing.T) State {
	t.Helper()
	s, ok, err := ReadState(f.runDir)
	if err != nil || !ok {
		t.Fatalf("state: %v, %v", ok, err)
	}
	return s
}

const ask = `{"question": "Who uses it?", "suggestions": [], "draft": null, "uncovered": []}`

// J9.4: a suggestion enters the document only when the operator picks it.
// The designer phrases and suggests; it can't put anything in the draft, and
// a suggestion that is a reserved option is dropped, as picking it would
// act as that option.
func TestSuggestionCountsOnlyWhenPicked(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	in := f.turn(t, 0)
	if in["slot"] != "personas" || in["n"] != "1" {
		t.Fatalf("the first question is %v; want question 1, about the personas", in)
	}
	var input Input
	data, err := os.ReadFile(filepath.Join(f.worktree, in["input"]))
	if err != nil || json.Unmarshal(data, &input) != nil || input.SlotKey != "personas" || !slices.Equal(input.ReservedOptions, []string{OptionDontKnow, OptionDone}) {
		t.Fatalf("the designer's input %s = %s (%v)", in["input"], data, err)
	}

	// A draft outside a conversion is invalid: the designer can't fill it.
	f.designer(t, 0, `{"question": "Who uses it?", "suggestions": [], "draft": {"personas": [{"id": "P1", "name": "Admin", "description": null}], "journeys": [], "open_questions": []}, "uncovered": []}`)
	if res := f.render(t, 0, 0); res.Captures["ok"] != "false" {
		t.Fatalf("a turn that fills the draft is accepted: %+v", res)
	}
	f.designer(t, 0, `{"question": "Who uses the product?", "suggestions": ["Admin: manages accounts", "done", "Operator"], "draft": null, "uncovered": []}`)
	rendered := f.render(t, 0, 1)
	if got := options(t, rendered); !slices.Equal(got, []string{"Admin: manages accounts", "Operator", OptionDontKnow, OptionDone}) {
		t.Errorf("options = %v; want the suggestions but the reserved one, then Don't know and Done", got)
	}
	if rendered.Captures["question"] != "Who uses the product?" {
		t.Errorf("question = %q; want the designer's", rendered.Captures["question"])
	}
	f.reply(t, rendered, form.ActionAnswer, "Maintainer: keeps it running")
	f.turn(t, 1)
	if got := f.state(t).Draft.Personas; len(got) != 1 || got[0].Name != "Maintainer" {
		t.Fatalf("personas = %+v; want only the operator's answer, none of the suggestions", got)
	}

	// Picked, a suggestion is the answer.
	f.designer(t, 1, `{"question": "What does Maintainer want?", "suggestions": ["Keep the build green", "Ship releases"], "draft": null, "uncovered": []}`)
	rendered = f.render(t, 1, 0)
	f.reply(t, rendered, form.ActionAnswer, "Ship releases")
	f.turn(t, 2)
	if got := f.state(t).Draft.Journeys; len(got) != 1 || got[0].Title != "Ship releases" {
		t.Errorf("journeys = %+v; want only the picked suggestion", got)
	}
	// J9.3: the next question's render shows the answers in the graph.
	f.designer(t, 2, ask)
	f.render(t, 2, 0)
	var graph Graph
	data, err = os.ReadFile(filepath.Join(f.runDir, Dir, "graph.json"))
	if err == nil {
		err = json.Unmarshal(data, &graph)
	}
	labels := map[string]string{}
	for _, n := range graph.Nodes {
		labels[n.ID] = n.Label
	}
	if err != nil || labels["P1"] != "P1 Maintainer: keeps it running" || labels["J1"] != "J1 Ship releases" || !slices.Contains(graph.Edges, Edge{From: "P1", To: "J1"}) {
		t.Errorf("graph.json = %s (%v); want the persona and the picked goal, linked", data, err)
	}
}

// R5-1 (J9.2): Back after a correction to a conversion takes the
// correction back: the designer's next proposal is made without it.
func TestBackUndoesConversionCorrection(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.md"), "# Journeys\n\n## J1 — Install\nBuild it.\n")
	proposal := `{"question": "Is this right?", "suggestions": [], "draft": {"personas": [], "journeys": [{"id": "J1", "title": "Install",
  "persona": null, "trigger": null, "steps": [{"id": "J1.1", "text": "Build it"}], "decisions": [], "failures": [], "success": null}], "open_questions": []}, "uncovered": []}`
	f.turn(t, 0)
	f.designer(t, 0, proposal)
	f.reply(t, f.render(t, 0, 0), form.ActionAnswer, "Call J1 Setup")
	f.turn(t, 1)
	f.designer(t, 1, proposal)
	f.reply(t, f.render(t, 1, 0), form.ActionBack, "")
	in := f.turn(t, 2)
	if s := f.state(t); !s.Converting() || len(s.Conversion.Notes) != 0 {
		t.Fatalf("after Back, converting %v with notes %v; want the conversion asked again, with no note", s.Converting(), s.Conversion.Notes)
	}
	var input Input
	data, _ := os.ReadFile(filepath.Join(f.worktree, in["input"]))
	if err := json.Unmarshal(data, &input); err != nil || input.Conversion == nil || len(input.Conversion.Notes) != 0 {
		t.Errorf("the designer's input after Back: %s; want the document with no note", data)
	}
}

// J9.1: a hand-written document, with no journeys.json beside it, is
// converted once: the designer proposes a draft, the operator corrects it or
// confirms it, and the confirmed draft keeps the document's IDs, with the
// next ones past them. Done writes the document and journeys.json, and the
// next run starts from journeys.json, converting nothing; a hand edit since
// stops it.
func TestConvertHandWritten(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	hand := "# Journeys\n\n## J1 — Install\nBuild it, then install it.\n\n## J1b — Onboard\nPick the project.\n"
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.md"), hand)

	in := f.turn(t, 0)
	if in["slot"] != "convert" {
		t.Fatalf("the first question is about %s; want the conversion", in["slot"])
	}
	var input Input
	data, _ := os.ReadFile(filepath.Join(f.worktree, in["input"]))
	if err := json.Unmarshal(data, &input); err != nil || input.Conversion == nil || input.Conversion.Text != hand || input.Conversion.Path != "docs/journeys.md" {
		t.Fatalf("the designer's input lacks the document: %s", data)
	}

	// A conversion's answer needs a draft: retried once, then the run fails.
	f.designer(t, 0, ask)
	if res := f.render(t, 0, 0); res.Outcome.Status != steps.StatusOK || res.Captures["ok"] != "false" {
		t.Fatalf("first invalid attempt: %+v; want a retry", res)
	}
	if res := f.render(t, 0, 1); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "invalid twice") {
		t.Fatalf("second invalid attempt: %+v; want the run failed", res)
	}

	proposal := func(title string) string {
		return `{"question": "Is this right?", "suggestions": [], "draft": {"personas": [{"id": "P1", "name": "Operator", "description": null}],
  "journeys": [{"id": "J1", "title": "` + title + `", "persona": "P1", "trigger": null, "steps": [{"id": "J1.1", "text": "Build it"}, {"id": "J1.2", "text": "Install it"}], "decisions": [], "failures": [], "success": null},
    {"id": "J1b", "title": "Onboard", "persona": null, "trigger": null, "steps": [{"id": "J1b.1", "text": "Pick the project"}], "decisions": [], "failures": [], "success": null}],
  "open_questions": ["Who onboards?"]}, "uncovered": []}`
	}
	f.designer(t, 0, proposal("Install ProdCaptain"))
	rendered := f.render(t, 0, 1)
	if got := options(t, rendered); !slices.Equal(got, []string{OptionConfirm}) || !strings.Contains(rendered.Captures["question"], "preview.md") {
		t.Fatalf("the conversion's question %q and options %v; want Confirm, and where the proposal is", rendered.Captures["question"], got)
	}
	if preview, _ := os.ReadFile(filepath.Join(f.runDir, Dir, "preview.md")); !strings.Contains(string(preview), "## J1b — Onboard") {
		t.Errorf("preview.md lacks the proposal:\n%s", preview)
	}
	// A correction is asked again, with the operator's note for the designer.
	f.reply(t, rendered, form.ActionAnswer, "Call J1 Install")
	if in := f.turn(t, 1); in["slot"] != "convert" {
		t.Fatalf("after a correction, the question is about %s; want the conversion again", in["slot"])
	}
	if s := f.state(t); !slices.Equal(s.Conversion.Notes, []string{"Call J1 Install"}) || len(s.Draft.Journeys) != 0 {
		t.Fatalf("conversion %+v, draft %+v; want the note kept and nothing in the draft yet", s.Conversion, s.Draft)
	}
	f.designer(t, 1, proposal("Install"))
	rendered = f.render(t, 1, 0)
	f.reply(t, rendered, form.ActionAnswer, "confirm")
	in = f.turn(t, 2)
	s := f.state(t)
	if s.Converting() || in["slot"] != "trigger:J1" {
		t.Fatalf("after Confirm, converting %v and the question is about %s; want J1's trigger", s.Converting(), in["slot"])
	}
	if got := s.Draft.IDs(); !slices.Equal(got, []string{"P1", "J1", "J1.1", "J1.2", "J1b", "J1b.1"}) || s.Draft.NextJourney != 2 || s.Draft.NextPersona != 2 {
		t.Errorf("IDs %v, next journey %d and persona %d; want the document's IDs, then J2 and P2", got, s.Draft.NextJourney, s.Draft.NextPersona)
	}

	f.designer(t, 2, ask)
	rendered = f.render(t, 2, 0)
	f.reply(t, rendered, form.ActionAnswer, OptionDone)
	f.finish(t, 3)
	written := f.step(t, WriteName, "setup", "true")
	if written.Outcome.Status != steps.StatusOK || written.Captures["path"] != "docs/journeys.md" || written.Captures["json"] != "docs/journeys.json" {
		t.Fatalf("write: %+v", written)
	}
	doc, _ := os.ReadFile(filepath.Join(f.worktree, "docs", "journeys.md"))
	if !strings.Contains(string(doc), "## J1b — Onboard") || !strings.Contains(string(doc), "- Who onboards?") {
		t.Errorf("the written document lacks the converted journeys:\n%s", doc)
	}

	// The next run starts from journeys.json: no conversion.
	next := f.rerun(t, "run-2")
	if in := next.turn(t, 0); in["slot"] != "trigger:J1" {
		t.Errorf("the next run's first question is about %s; want J1's trigger, from journeys.json", in["slot"])
	}
	// A hand edit since stops the next run before it asks anything.
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.md"), string(doc)+"\nA note.\n")
	again := f.rerun(t, "run-3")
	if res := again.step(t, TurnInputName, "turn", "0"); res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "edited by hand") {
		t.Errorf("after a hand edit: %+v; want the run blocked, naming the edit", res)
	}
}

// rerun is a new run, id, of the builder on the same worktree and profile.
func (f *fixture) rerun(t *testing.T, id string) *fixture {
	t.Helper()
	next := *f
	next.runDir = filepath.Join(filepath.Dir(f.runDir), id)
	for _, name := range []string{runs.RunFile, profile.PinsFile} {
		data, err := os.ReadFile(filepath.Join(f.runDir, name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(next.runDir, name), string(data))
	}
	if err := os.CopyFS(filepath.Join(next.runDir, stateio.SnapshotDir), os.DirFS(filepath.Join(f.runDir, stateio.SnapshotDir))); err != nil {
		t.Fatal(err)
	}
	return &next
}

// J9.5 and setup mode: Done writes the document and journeys.json. Outside
// setup it also writes the run's handoff, the docs pull request's body, and
// names the docs branch and the files it carries; in setup mode it writes no
// handoff, as the setup's own steps deliver the document.
func TestWriteHandoffOutsideSetup(t *testing.T) {
	t.Parallel()
	for _, setupMode := range []string{"true", "false"} {
		f := setup(t, nil)
		f.turn(t, 0)
		f.designer(t, 0, ask)
		rendered := f.render(t, 0, 0)
		f.reply(t, rendered, form.ActionAnswer, OptionDone)
		f.finish(t, 1)
		written := f.step(t, WriteName, "setup", setupMode)
		_, err := os.Stat(filepath.Join(f.runDir, handoff.File))
		if setupMode == "true" {
			if err == nil {
				t.Error("setup mode wrote a handoff")
			}
			continue
		}
		h, err := handoff.Read(f.runDir)
		if err != nil || h.Status != "done" || !strings.Contains(h.Summary, "docs/journeys.md") || h.GuideDisposition == nil {
			t.Errorf("handoff = %+v (%v); want a done handoff naming the document", h, err)
		}
		data, _ := os.ReadFile(filepath.Join(f.runDir, handoff.File))
		if err := schema.Validate(prodcaptain.Content, "handoff", data); err != nil {
			t.Errorf("the handoff is invalid: %v", err)
		}
		if written.Captures["branch"] != "docs/journeys-run-1" || written.Captures["carry"] != "docs/journeys.md,docs/journeys.json,docs/plans/journeys.contracts.json" {
			t.Errorf("captures = %v", written.Captures)
		}
		if doc, _ := os.ReadFile(filepath.Join(f.worktree, "docs", "journeys.md")); !strings.Contains(string(doc), "- Who uses the product?") {
			t.Errorf("the empty personas slot is not an open question:\n%s", doc)
		}
	}
}

// J9.2: a designer turn that moved HEAD or git status fails the run, on any
// attempt: the turn is read-only, and its retry must not cover a write.
func TestDesignerTurnMustNotWrite(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	f.turn(t, 0)
	f.designer(t, 0, ask)
	writeFile(t, filepath.Join(f.worktree, "planted.txt"), "x\n")
	if res := f.render(t, 0, 0); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "changed the worktree") {
		t.Errorf("a turn that left a file: %+v; want the run failed", res)
	}
}

// #182, ADR-018 (R3-1): in a project that takes its contracts from another
// one, the builder writes nothing here: its first turn fails, naming that
// project and how to build the journeys there, never a context.docs edit,
// which the profile schema refuses beside the link.
func TestBuilderRefusedInALinkedProject(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	design := t.TempDir()
	w, _ := json.Marshal(f.worktree)
	writeFile(t, filepath.Join(f.home, "projects", "design.json"), `{"version": 1, "id": "design", "worktree": "`+design+`", "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [], "contracts_project": "design", "plans_dir": "docs/plans"}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "t", "command": "true", "required": true, "timeout_s": 60}]}`)
	res := f.step(t, TurnInputName, "turn", "0")
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "contracts of design") ||
		!strings.Contains(res.Outcome.Next, "in "+design+", start `prodcaptain run journey-builder`") || !strings.Contains(res.Outcome.Next, "prodcaptain abandon run-1") ||
		strings.Contains(res.Outcome.Next, "context.docs") {
		t.Errorf("the first turn in a linked project: %+v; want it failed, building the journeys in design, never a context.docs edit", res.Outcome)
	}
	if _, err := os.Stat(filepath.Join(f.worktree, "docs", "journeys.md")); err == nil {
		t.Error("the refused turn wrote a journeys document here")
	}
	// R4-3: a link that can't be followed names the key to correct, never a
	// project that doesn't exist.
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [], "contracts_project": "nowhere", "plans_dir": "docs/plans"}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "t", "command": "true", "required": true, "timeout_s": 60}]}`)
	res = f.step(t, TurnInputName, "turn", "0")
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "correct context.contracts_project in "+filepath.Join(f.home, "projects", "demo.json")) ||
		strings.Contains(res.Outcome.Next, "build them in nowhere") {
		t.Errorf("the first turn with a link to nowhere: %+v; want the profile key to correct", res.Outcome)
	}
}

// P17: the turns stop at the pinned budget: the turn that finds it spent
// fails the run with the slots still empty and a next action.
func TestTurnBudgetEndsTheRun(t *testing.T) {
	t.Parallel()
	f := setup(t, map[string]int{"journey_turns": 1})
	f.turn(t, 0)
	f.designer(t, 0, ask)
	f.reply(t, f.render(t, 0, 0), form.ActionAnswer, "Operator")
	res := f.step(t, TurnInputName, "turn", "1")
	if res.Outcome.Status != steps.StatusFailed || !strings.HasPrefix(res.Outcome.Reason, TurnBudgetExhausted) ||
		!strings.Contains(res.Outcome.Reason, "unresolved: goals:P1") || !strings.Contains(res.Outcome.Next, "budgets.journey_turns") {
		t.Errorf("turn 1 of 1: %+v; want journey_turn_budget_exhausted with the empty slots and a next action", res)
	}
	// The answer given is kept, for the record, and the graph shows it,
	// although no render follows it (R2-1, J9.3).
	if got := f.state(t).Draft.Personas; len(got) != 1 {
		t.Errorf("personas = %+v; want the answer kept", got)
	}
	if graph := string(mustRead(t, filepath.Join(f.runDir, Dir, "graph.json"))); !strings.Contains(graph, `"label":"P1 Operator"`) {
		t.Errorf("graph.json = %s; want the last answer, P1 Operator", graph)
	}
}

// finish asks the review at turn n, which Done asked for, and answers it
// with Done: the loop then ends.
func (f *fixture) finish(t *testing.T, n int) {
	t.Helper()
	if in := f.turn(t, n); in["slot"] != KindReview {
		t.Fatalf("after Done, the question is about %s; want the review", in["slot"])
	}
	f.designer(t, n, ask)
	f.reply(t, f.render(t, n, 0), form.ActionAnswer, OptionDone)
	if res := f.step(t, TurnInputName, "turn", strconv.Itoa(n+1)); res.Captures["done"] != "true" {
		t.Fatalf("Done at the review: %+v; want the loop to end", res)
	}
}

// asked runs turns from turn 0 with the designer asking each time, replying
// each answer in turn; it returns the next turn's index.
func (f *fixture) asked(t *testing.T, answers ...string) int {
	t.Helper()
	for n, answer := range answers {
		f.turn(t, n)
		f.designer(t, n, ask)
		f.reply(t, f.render(t, n, 0), form.ActionAnswer, answer)
	}
	return len(answers)
}

// R1-1 (J9.5): Done writes neither the document nor journeys.json over an
// edit made while the run waited: the run parks, nothing is written and the
// edit is kept. Undoing the edit, as the next action says, then resuming,
// writes them. A write that a stop interrupted goes on when resumed.
func TestDoneKeepsEditsMadeSinceStart(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	n := f.asked(t, "Operator", OptionDone, OptionDone)
	f.step(t, TurnInputName, "turn", strconv.Itoa(n))
	doc := filepath.Join(f.worktree, "docs", "journeys.md")
	writeFile(t, doc, "# My own journeys\n")
	res := f.step(t, WriteName, "setup", "false")
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "docs/journeys.md changed since the journey builder started") ||
		!strings.Contains(res.Outcome.Next, "remove docs/journeys.md if the run found none") ||
		!strings.Contains(res.Outcome.Next, "to keep the edit, commit it, then end the run") {
		t.Fatalf("write after an edit: %+v; want blocked, naming the edited file", res)
	}
	if got := string(mustRead(t, doc)); got != "# My own journeys\n" {
		t.Errorf("the edit was overwritten: %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.worktree, "docs", "journeys.json")); err == nil {
		t.Error("journeys.json was written although the run parked")
	}
	// The next action: the run found no document, so remove it, then resume.
	if err := os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	if res := f.step(t, WriteName, "setup", "false"); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("write once the edit is undone: %+v", res)
	}
	// Written already, as by a write a stop interrupted: a resume goes on.
	if res := f.step(t, WriteName, "setup", "false"); res.Outcome.Status != steps.StatusOK {
		t.Errorf("write again over its own output: %+v", res)
	}

	// An edit to journeys.json, which the run started from, also parks it.
	next := f.rerun(t, "run-2")
	if err := claimFor(f.worktree, "run-2"); err != nil {
		t.Fatal(err)
	}
	m := next.asked(t, OptionDone, OptionDone)
	next.step(t, TurnInputName, "turn", strconv.Itoa(m))
	jsonPath := filepath.Join(f.worktree, "docs", "journeys.json")
	writeFile(t, jsonPath, string(mustRead(t, jsonPath))+" ")
	if res := next.step(t, WriteName, "setup", "false"); res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "docs/journeys.json changed") {
		t.Errorf("write after journeys.json was edited: %+v; want blocked", res)
	}
}

// claimFor moves the worktree's claim to the run runID.
func claimFor(worktree, runID string) error {
	gitDir, err := claim.GitDir(worktree)
	if err != nil {
		return err
	}
	if owner, err := claim.Holder(gitDir); err == nil {
		if _, err := claim.Release(gitDir, owner.RunID); err != nil {
			return err
		}
	}
	return claim.Take(gitDir, runID)
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// R1-2: journeys.write writes only while its run holds the worktree's claim,
// in setup mode too: with no claim, or another run's, the run parks and
// nothing is written.
func TestWriteNeedsTheClaim(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, holder, setup, next string }{
		{"setup mode with no claim", "", "true", "without setup=true"},
		{"another run's claim", "other-run", "false", "prodcaptain rerun run-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, nil)
			n := f.asked(t, "Operator", OptionDone, OptionDone)
			f.step(t, TurnInputName, "turn", strconv.Itoa(n))
			gitDir, err := claim.GitDir(f.worktree)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := claim.Release(gitDir, "run-1"); err != nil {
				t.Fatal(err)
			}
			if tc.holder != "" {
				if err := claim.Take(gitDir, tc.holder); err != nil {
					t.Fatal(err)
				}
			}
			res := f.step(t, WriteName, "setup", tc.setup)
			if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "not this run") || !strings.Contains(res.Outcome.Next, tc.next) {
				t.Errorf("write: %+v; want blocked, with %q in the next action", res, tc.next)
			}
			if _, err := os.Stat(filepath.Join(f.worktree, "docs", "journeys.md")); err == nil {
				t.Error("the document was written without the claim")
			}
		})
	}
}

// R1-3 (J9.5): an ID retired by Back after a confirmed conversion is never
// given again: a new proposal that gives it is the designer's fault, tried
// once more, and a draft that holds one is never written.
func TestConversionKeepsRetiredIDs(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.md"), "# Journeys\n\n## J1 — Install\n")
	proposal := `{"question": "Right?", "suggestions": [], "draft": {"personas": [], "journeys": [{"id": "J1", "title": "Install", "persona": null, "trigger": null,
  "steps": [], "decisions": [], "failures": [], "success": null}], "open_questions": []}, "uncovered": []}`
	f.turn(t, 0)
	f.designer(t, 0, proposal)
	f.reply(t, f.render(t, 0, 0), form.ActionAnswer, OptionConfirm)
	f.turn(t, 1)
	f.designer(t, 1, ask)
	f.reply(t, f.render(t, 1, 0), form.ActionBack, "")
	if in := f.turn(t, 2); in["slot"] != "convert" || !slices.Contains(f.state(t).Draft.Retired, "J1") {
		t.Fatalf("after Back: slot %s, retired %v; want the conversion asked again, J1 retired", in["slot"], f.state(t).Draft.Retired)
	}
	f.designer(t, 2, proposal)
	if res := f.render(t, 2, 0); res.Captures["ok"] != "false" {
		t.Errorf("a proposal giving the retired J1: %+v; want a retry", res)
	}
	if res := f.render(t, 2, 1); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "the ID J1 is retired") {
		t.Errorf("the retry giving J1 again: %+v; want the run failed, naming J1", res)
	}

	// A draft holding a retired ID, however it got there, is never written.
	s := f.state(t)
	s.Draft.Journeys = []Journey{{ID: "J1", Title: "Install", Steps: []Step{}, Decisions: []string{}, Failures: []string{}, NextStep: 1}}
	s.Conversion.Confirmed, s.Done = true, true
	if err := WriteState(f.runDir, s); err != nil {
		t.Fatal(err)
	}
	if res := f.step(t, WriteName, "setup", "true"); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "J1 is retired") {
		t.Errorf("write of a draft holding retired J1: %+v; want it refused", res)
	}
}

// R3-1 (J9.5): the documented recovery for a hand-edited document, removing
// journeys.json so the builder converts the document again, gives no ID the
// document lists as retired: the conversion keeps them retired, with the
// counters past them, so the next goal is J3, not the retired J2, and the
// next step of J1 is J1.4, not the retired J1.3.
func TestReconversionKeepsRetiredIDs(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	persona := "P1"
	written := New()
	written.Personas = []Persona{{ID: "P1", Name: "Operator"}}
	written.Journeys = []Journey{{ID: "J1", Title: "Install", Persona: &persona, Steps: []Step{{"J1.1", "Build"}, {"J1.2", "Install"}},
		Decisions: []string{}, Failures: []string{}, NextStep: 4}}
	written.NextPersona, written.NextJourney, written.Retired = 2, 3, []string{"J2", "J1.3"}
	if err := written.Check(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.worktree, "docs", "journeys.md"), written.Markdown()) // journeys.json removed

	if in := f.turn(t, 0); in["slot"] != "convert" {
		t.Fatalf("the first question is about %s; want the conversion", in["slot"])
	}
	if got := f.state(t).Draft.Retired; !slices.Contains(got, "J2") || !slices.Contains(got, "J1.3") {
		t.Fatalf("retired = %v; want the document's J2 and J1.3, for the designer's input", got)
	}
	f.designer(t, 0, `{"question": "Right?", "suggestions": [], "draft": {"personas": [{"id": "P1", "name": "Operator", "description": null}],
  "journeys": [{"id": "J1", "title": "Install", "persona": "P1", "trigger": null, "steps": [{"id": "J1.1", "text": "Build"}, {"id": "J1.2", "text": "Install"}],
    "decisions": [], "failures": [], "success": null}], "open_questions": []}, "uncovered": []}`)
	f.reply(t, f.render(t, 0, 0), form.ActionAnswer, OptionConfirm)
	f.turn(t, 1)
	d := f.state(t).Draft
	if err := d.Fill(Slot{Kind: KindGoals, Persona: "P1"}, "Upgrade"); err != nil {
		t.Fatal(err)
	}
	if err := d.Fill(Slot{Kind: KindSteps, Journey: "J1"}, "Verify"); err != nil {
		t.Fatal(err)
	}
	if got := d.IDs(); !slices.Contains(got, "J3") || !slices.Contains(got, "J1.4") || slices.Contains(got, "J2") || slices.Contains(got, "J1.3") {
		t.Errorf("IDs after a goal and a step = %v; want J3 and J1.4, never the retired J2 or J1.3", got)
	}
	if err := d.Check(); err != nil {
		t.Errorf("the draft after re-conversion: %v", err)
	}
	// The re-converted draft would give J2 again had a proposal used it.
	f2 := setup(t, nil)
	writeFile(t, filepath.Join(f2.worktree, "docs", "journeys.md"), written.Markdown())
	f2.turn(t, 0)
	f2.designer(t, 0, `{"question": "Right?", "suggestions": [], "draft": {"personas": [], "journeys": [{"id": "J2", "title": "Upgrade", "persona": null,
  "trigger": null, "steps": [], "decisions": [], "failures": [], "success": null}], "open_questions": []}, "uncovered": []}`)
	if res := f2.render(t, 0, 0); res.Captures["ok"] != "false" {
		t.Errorf("a proposal giving the document's retired J2: %+v; want a retry", res)
	}
}

// R3-2 (J9.3): an answer saved by the next turn shows in graph.json even
// when the designer's next turn is invalid twice and fails the run.
func TestGraphShowsAnswerWhenNextTurnFails(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	f.asked(t, "Operator: runs the factory")
	f.turn(t, 1)
	f.designer(t, 1, `not json`)
	f.render(t, 1, 0)
	if res := f.render(t, 1, 1); res.Outcome.Status != steps.StatusFailed {
		t.Fatalf("the second invalid turn: %+v; want the run failed", res)
	}
	if graph := string(mustRead(t, filepath.Join(f.runDir, Dir, "graph.json"))); !strings.Contains(graph, `"label":"P1 Operator: runs the factory"`) {
		t.Errorf("graph.json = %s; want the saved answer, P1 Operator", graph)
	}
}

// #192: the form knows a list question, so the operator picks several
// suggestions; each reserved option stays a whole answer; and the draft's
// items can be removed. A suggestion that is a "no" is dropped, as picking
// it would act as No, that's all. The review shows what the designer found
// no journey covers, and Done there writes it among the open questions.
func TestFormListsAndReview(t *testing.T) {
	t.Parallel()
	f := setup(t, nil)
	f.turn(t, 0)
	f.designer(t, 0, `{"question": "Who uses it?", "suggestions": ["Owner: lends things", "Nobody", "Borrower"], "draft": null, "uncovered": []}`)
	rendered := f.render(t, 0, 0)
	if c := rendered.Captures; c["multiple"] != "true" || c["single"] != `["Don't know","Done"]` || c["removable"] != "[]" {
		t.Errorf("captures %v; want a list, with Don't know and Done whole answers, and nothing to remove", c)
	}
	if got := options(t, rendered); !slices.Equal(got, []string{"Owner: lends things", "Borrower", OptionDontKnow, OptionDone}) {
		t.Errorf("options %v; want the suggestions but Nobody", got)
	}
	f.reply(t, rendered, form.ActionAnswer, "Owner: lends things\nBorrower")
	f.turn(t, 1)
	f.designer(t, 1, ask)
	rendered = f.render(t, 1, 0)
	var items []form.Item
	if err := json.Unmarshal([]byte(rendered.Captures["removable"]), &items); err != nil || len(items) != 2 || items[0].ID != "P1" || items[1].Label != "P2 Borrower" {
		t.Errorf("removable %s (%v); want P1 and P2", rendered.Captures["removable"], err)
	}
	f.reply(t, rendered, form.ActionAnswer, "Lend an item")
	in := f.turn(t, 2) // goals:P2
	f.designer(t, 2, ask)
	f.reply(t, f.render(t, 2, 0), form.ActionAnswer, OptionDone)

	in = f.turn(t, 3)
	if in["slot"] != KindReview {
		t.Fatalf("after Done, the question is about %s; want the review", in["slot"])
	}
	var input Input
	if err := json.Unmarshal(mustRead(t, filepath.Join(f.worktree, in["input"])), &input); err != nil || len(input.Documents) != 1 || input.Documents[0].Role != "user_journey" {
		t.Errorf("the review's input names documents %+v (%v); want the profile's", input.Documents, err)
	}
	f.designer(t, 3, `{"question": "Anything missing?", "suggestions": ["P1: Take an item back"], "draft": null, "uncovered": ["lending history"]}`)
	rendered = f.render(t, 3, 0)
	q := rendered.Captures["question"]
	for _, part := range []string{"Anything missing?", "- P1 Owner: J1 Lend an item", "P2 Borrower has no journey", "No journey covers: lending history."} {
		if !strings.Contains(q, part) {
			t.Errorf("the review question lacks %q:\n%s", part, q)
		}
	}
	if got := options(t, rendered); !slices.Equal(got, []string{"P1: Take an item back", OptionDone}) {
		t.Errorf("review options %v", got)
	}
	f.reply(t, rendered, form.ActionAnswer, OptionDone)
	if res := f.step(t, TurnInputName, "turn", "4"); res.Captures["done"] != "true" {
		t.Fatalf("Done at the review: %+v", res)
	}
	f.step(t, WriteName, "setup", "true")
	doc := string(mustRead(t, filepath.Join(f.worktree, "docs", "journeys.md")))
	if !strings.Contains(doc, "- No journey covers: lending history\n") || strings.Count(doc, "lending history") != 1 || !strings.Contains(doc, "- What does Borrower want to achieve") {
		t.Errorf("the document's open questions lack what no journey covers, or Borrower's goals:\n%s", doc)
	}
}
