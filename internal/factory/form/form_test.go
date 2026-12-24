package form

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

func newRun(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "journey-builder", Project: "demo", Worktree: t.TempDir()})
	if err := os.WriteFile(filepath.Join(dir, runs.RunFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func askIn(dir string, with map[string]string) (steps.Result, error) {
	return ask(context.Background(), steps.Input{StepID: "ask", RunDir: dir, With: with})
}

// park records a form.ask park as the driver does, with its data as the
// run's state gives it back: the run is at the step.
func park(t *testing.T, dir string, res steps.Result) {
	t.Helper()
	var data any
	text, _ := json.Marshal(res.Output)
	if err := json.Unmarshal(text, &data); err != nil {
		t.Fatal(err)
	}
	p := &model.Park{Kind: model.ParkForm, Step: "ask", Reason: res.Outcome.Reason, Next: res.Outcome.Next, Data: data}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status, l.Park = model.StatusParked, p }); err != nil {
		t.Fatal(err)
	}
	state, err := stateio.ReadState(filepath.Join(dir, runs.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	state.CurrentStep = model.CurrentStep{StepID: p.Step}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
}

// form.ask parks as form{question, options[], open_questions[]} until
// prodcaptain answer writes answers/<n>.json; then it passes with the answer.
// A form is input, not approval: the run at it allows answer, never approve.
func TestFormAsksUntilAnswered(t *testing.T) {
	t.Parallel()
	dir := newRun(t)
	with := map[string]string{"n": "3", "question": "Who uses it?", "options": `["operators", "reviewers"]`, "open_questions": `["billing?"]`}
	res, err := askIn(dir, with)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := res.Output.(Question)
	if res.Outcome.Status != steps.StatusBlocked || res.Outcome.ParkKind != steps.ParkForm || q.N != 3 || q.Question != "Who uses it?" ||
		!slices.Equal(q.Options, []string{"operators", "reviewers"}) || !slices.Equal(q.OpenQuestions, []string{"billing?"}) {
		t.Fatalf("form.ask: %+v, %+v; want a form park with the question", res.Outcome, res.Output)
	}
	if _, _, _, err := Record(dir, []byte(`{"action": "answer", "text": "operators"}`)); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("an answer before the run parked: %v; want ErrNotWaiting", err)
	}
	park(t, dir, res)
	info, err := runs.Status(dir)
	if want := []string{runs.ActionAnswer, runs.ActionResume, runs.ActionStop, runs.ActionAbandon}; err != nil || !slices.Equal(info.Actions, want) {
		t.Errorf("a run at a question allows %v (%v), want %v", info.Actions, err, want)
	}
	for _, bad := range []string{
		`{"action": "approve"}`, `{"action": "answer"}`, `{"action": "skip", "text": "x"}`,
		`{"action": "answer", "text": "x", "extra": 1}`, `{"action": "back"} {}`, `not json`,
		// Nothing may follow the one object.
		`{"action": "skip"}]`, `{"action": "skip"}}`, `{"action": "skip"} {"action": "back"}`, `{"action": "skip"} trailing`,
		// An interactive step's answers don't answer form.ask (ADR-019).
		`{"action": "answer", "text": "x", "answers": {"Who uses it?": "x"}}`, `{"action": "answer", "text": "x", "revised": {"a": "b"}}`,
	} {
		if _, _, _, err := Record(dir, []byte(bad)); err == nil {
			t.Errorf("the answer %s was recorded; want it refused", bad)
		}
	}
	if _, err := os.Stat(File(dir, 3)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused answer wrote %s (%v)", File(dir, 3), err)
	}
	a, path, _, err := Record(dir, []byte(`{"action": "answer", "text": "operators"}`))
	if err != nil || path != File(dir, 3) || a.N != 3 || a.Question != "Who uses it?" || a.Action != ActionAnswer || a.Text != "operators" {
		t.Fatalf("answer: %+v at %s, %v; want answers/3.json", a, path, err)
	}
	res, err = askIn(dir, with)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["action"] != ActionAnswer || res.Captures["text"] != "operators" || res.Captures["n"] != "3" {
		t.Fatalf("form.ask once answered: %+v, %v; want it passed with the answer", res, err)
	}
	// Another question under the same number is not answered by it.
	with["question"] = "What do they need?"
	if res, err := askIn(dir, with); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Errorf("another question with n 3: %+v, %v; want it parked", res.Outcome, err)
	}
}

// Back and Skip are answers too, with no text.
func TestFormBackAndSkip(t *testing.T) {
	t.Parallel()
	for _, action := range []string{ActionBack, ActionSkip} {
		dir := newRun(t)
		with := map[string]string{"n": "1", "question": "Goals?"}
		res, err := askIn(dir, with)
		if err != nil {
			t.Fatal(err)
		}
		park(t, dir, res)
		if _, _, _, err := Record(dir, []byte(`{"action": "`+action+`"}`)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if res, err := askIn(dir, with); err != nil || res.Captures["action"] != action || res.Captures["text"] != "" {
			t.Errorf("form.ask after %s: %+v, %v", action, res, err)
		}
	}
}

// form.ask's inputs are checked before it parks.
func TestFormAskInputs(t *testing.T) {
	t.Parallel()
	dir := newRun(t)
	for _, with := range []map[string]string{
		{"n": "0", "question": "q"},
		{"n": "x", "question": "q"},
		{"n": "1"},
		{"n": "1", "question": "q", "options": "a,b"},
		{"n": "1", "question": "q", "open_questions": "null"},
	} {
		if _, err := askIn(dir, with); err == nil {
			t.Errorf("form.ask with %v: no error", with)
		}
	}
}

// #192: a list question parks with multiple and its whole-answer options,
// and remove takes only an item the question lists, by its ID.
func TestFormRemove(t *testing.T) {
	t.Parallel()
	dir := newRun(t)
	with := map[string]string{"n": "1", "question": "Goals?", "options": `["Lend","Don't know"]`, "multiple": "true", "single": `["Don't know"]`,
		"removable": `[{"id": "P1", "label": "P1 Owner"}]`}
	res, err := askIn(dir, with)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := res.Output.(Question)
	if !q.Multiple || !slices.Equal(q.Single, []string{"Don't know"}) || len(q.Removable) != 1 || q.Removable[0].ID != "P1" {
		t.Fatalf("parked with %+v", res.Output)
	}
	park(t, dir, res)
	for _, reply := range []string{`{"action": "remove", "text": "P2"}`, `{"action": "remove"}`} {
		if _, _, _, err := Record(dir, []byte(reply)); err == nil {
			t.Errorf("%s: recorded; want it refused", reply)
		}
	}
	if _, _, _, err := Record(dir, []byte(`{"action": "remove", "text": " P1 "}`)); err != nil {
		t.Fatal(err)
	}
	if res, err := askIn(dir, with); err != nil || res.Captures["action"] != ActionRemove || res.Captures["text"] != "P1" {
		t.Errorf("form.ask after remove: %+v, %v", res, err)
	}
	for _, bad := range []map[string]string{{"n": "1", "question": "q", "multiple": "yes"}, {"n": "1", "question": "q", "removable": `[{"label": "x"}]`}} {
		if _, err := askIn(dir, bad); err == nil {
			t.Errorf("form.ask with %v: no error", bad)
		}
	}
}
