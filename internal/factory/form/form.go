// Package form asks the operator a question: form.ask parks the run until
// `prodcaptain answer` records the answer (architecture, Human input). A form question is
// input, not approval: it is never a gate.
package form

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	stepask "prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// AskName is the built-in this package registers.
const AskName = "form.ask"

// AnswersDir is the run folder's folder of answers, answers/<n>.json.
const AnswersDir = "answers"

// The actions an answer takes: the form's Answer, Back, Skip and Remove.
// Remove's text is the ID of one of the question's removable items.
const (
	ActionAnswer = "answer"
	ActionBack   = "back"
	ActionSkip   = "skip"
	ActionRemove = "remove"
)

// maxAnswer is the longest answer text, in characters.
const maxAnswer = 10000

// ErrNotWaiting refuses an answer to a run that doesn't wait at a question.
var ErrNotWaiting = errors.New("the run is not waiting at a question")

var registerOnce sync.Once

// Register adds form.ask to the step registry. It is safe to call more than
// once.
func Register() {
	registerOnce.Do(func() { steps.Register(AskName, ask) })
}

// Question is what form.ask parks with, as the form park's data: the
// question's number in the run, its text, the suggestions the operator may
// pick, and the questions still open. With Multiple, the question takes a
// list, one entry per line, and the operator may pick several options; each
// of Single is still a whole answer on its own. Removable are the items an
// answer with the remove action may take out, by ID.
type Question struct {
	N             int      `json:"n"`
	Question      string   `json:"question"`
	Options       []string `json:"options"`
	OpenQuestions []string `json:"open_questions"`
	Multiple      bool     `json:"multiple,omitempty"`
	Single        []string `json:"single,omitempty"`
	Removable     []Item   `json:"removable,omitempty"`
}

// Item is one thing an answer may remove: its ID, and how it reads.
type Item struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Answer is answers/<n>.json: the operator's answer to question n. Text is
// the answer given, empty for back and skip.
type Answer struct {
	N          int    `json:"n"`
	Question   string `json:"question"`
	Action     string `json:"action"`
	Text       string `json:"text"`
	AnsweredAt string `json:"answered_at"`
}

// File is the answer file of question n in the run folder runDir.
func File(runDir string, n int) string {
	return filepath.Join(runDir, AnswersDir, strconv.Itoa(n)+".json")
}

// ask is form.ask. Its inputs: n, the question's number in the run (from 1);
// question, its text; options, open_questions and single (optional), JSON
// arrays of strings; multiple (optional), true when the question takes a
// list; removable (optional), a JSON array of {id, label}. Once
// answers/<n>.json answers this question, it passes, with the captures
// action (answer, back, skip or remove) and text. Otherwise it parks the run
// as form{question, options[], open_questions[], multiple, single[],
// removable[]}.
func ask(_ context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" {
		return steps.Result{}, errors.New("form.ask needs a run")
	}
	q, err := question(in.With)
	if err != nil {
		return steps.Result{}, err
	}
	if a, err := readAnswer(in.RunDir, q.N); err == nil && a.Question == q.Question {
		captures := map[string]string{"n": strconv.Itoa(q.N), "action": a.Action, "text": a.Text}
		return steps.Result{Outcome: steps.OK(), Output: a, Captures: captures}, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return steps.Result{}, err
	}
	next := "answer it with `prodcaptain answer " + in.RunID() + " -- <answer>`"
	if q.Multiple {
		next += ", one entry per line of its text"
	}
	if len(q.Removable) > 0 {
		next += `, or take an item out with {"action": "remove", "text": "<ID>"}`
	}
	o := steps.Blocked("question "+strconv.Itoa(q.N)+" waits for an answer: "+q.Question, next)
	o.ParkKind = steps.ParkForm
	return steps.Result{Outcome: o, Output: q}, nil
}

// question reads form.ask's with: values.
func question(with map[string]string) (Question, error) {
	n, err := strconv.Atoi(with["n"])
	if err != nil || n < 1 {
		return Question{}, fmt.Errorf("with.n must be the question's number, from 1, not %q", with["n"])
	}
	q := Question{N: n, Question: strings.TrimSpace(with["question"]), Options: []string{}, OpenQuestions: []string{}}
	if q.Question == "" {
		return Question{}, errors.New("with.question is required")
	}
	for name, list := range map[string]*[]string{"options": &q.Options, "open_questions": &q.OpenQuestions, "single": &q.Single} {
		if text := strings.TrimSpace(with[name]); text != "" {
			if err := json.Unmarshal([]byte(text), list); err != nil || *list == nil {
				return Question{}, fmt.Errorf("with.%s must be a JSON array of strings: %v", name, err)
			}
		}
	}
	switch m := strings.TrimSpace(with["multiple"]); m {
	case "", "false":
	case "true":
		q.Multiple = true
	default:
		return Question{}, fmt.Errorf("with.multiple must be true or false, not %q", m)
	}
	if text := strings.TrimSpace(with["removable"]); text != "" {
		if err := json.Unmarshal([]byte(text), &q.Removable); err != nil || q.Removable == nil {
			return Question{}, fmt.Errorf("with.removable must be a JSON array of {id, label}: %v", err)
		}
		for _, it := range q.Removable {
			if strings.TrimSpace(it.ID) == "" {
				return Question{}, errors.New("with.removable: each item needs its ID")
			}
		}
	}
	return q, nil
}

func readAnswer(runDir string, n int) (Answer, error) {
	var a Answer
	data, err := os.ReadFile(File(runDir, n)) // #nosec G304 -- the run's own folder
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return a, fmt.Errorf("%s: %w", File(runDir, n), err)
	}
	if a.N != n || validate(a.Action, a.Text) != nil {
		return a, fmt.Errorf("%s is not an answer to question %d", File(runDir, n), n)
	}
	return a, nil
}

// Reply is what `prodcaptain answer` is given: the form's action, and for an
// answer its text: the option picked or the operator's own words, one entry
// per line for a list; for a remove, the ID of the item to take out.
//
// A reply to an interactive step's question in the box (ADR-019) is
// ask.Reply's: an answer gives Answers, one per question by its text, and
// may give Revised, new answers to the step's earlier questions; at its
// proposal to finish, accept takes no text and change says what to change.
type Reply struct {
	Action  string            `json:"action"`
	Text    string            `json:"text,omitempty"`
	Answers map[string]string `json:"answers,omitempty"`
	Revised map[string]string `json:"revised,omitempty"`
}

func validate(action, text string) error {
	switch action {
	case ActionAnswer:
		switch {
		case strings.TrimSpace(text) == "":
			return errors.New("an answer needs its text")
		case !utf8.ValidString(text) || utf8.RuneCountInString(text) > maxAnswer:
			return fmt.Errorf("an answer is at most %d characters of UTF-8", maxAnswer)
		}
	case ActionRemove:
		if strings.TrimSpace(text) == "" {
			return errors.New("remove needs the ID of the item to take out")
		}
	case ActionBack, ActionSkip:
		if text != "" {
			return fmt.Errorf("%s takes no text", action)
		}
	default:
		return fmt.Errorf("the action must be answer, back, skip or remove, not %q", action)
	}
	return nil
}

// Record writes the operator's reply, given as the JSON of a Reply, to the
// question the run in runDir waits at: answers/<n>.json. It writes under the
// run lock, only while the run still waits at that question as it was read
// (runs.Record), so a second reply to it is refused. It returns the run at the
// state the reply left; starting the driver from it (runs.ResumeAt) is the
// caller's.
func Record(runDir string, reply []byte) (Answer, string, runs.Info, error) {
	var r Reply
	dec := json.NewDecoder(strings.NewReader(string(reply)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Answer{}, "", runs.Info{}, fmt.Errorf(`the answer must be a JSON object {"action": "answer"|"back"|"skip"|"remove", "text": …}, or for an interactive step {"action": "answer", "answers": {…}} or {"action": "accept"|"change", "text": …}: %w`, err)
	}
	// Nothing but white space may follow the object.
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return Answer{}, "", runs.Info{}, errors.New("the answer must be one JSON object, with nothing after it")
	}
	info, err := runs.Status(runDir)
	if err != nil {
		return Answer{}, "", info, err
	}
	if info.Status == string(model.ParkForm) && runs.StepQuestion(info.Park) {
		return recordStep(info, &r)
	}
	if r.Answers != nil || r.Revised != nil {
		return Answer{}, "", info, errors.New("answers and revised answer an interactive step's question; this question takes text")
	}
	if err := validate(r.Action, r.Text); err != nil {
		return Answer{}, "", runs.Info{}, err
	}
	q, ok := waiting(info)
	if !ok {
		return Answer{}, "", info, fmt.Errorf("%w: run %s is %s", ErrNotWaiting, info.ID, info.Status)
	}
	if r.Action == ActionRemove {
		r.Text = strings.TrimSpace(r.Text)
		if err := removable(q, r.Text); err != nil {
			return Answer{}, "", info, err
		}
	}
	a := Answer{N: q.N, Question: q.Question, Action: r.Action, Text: r.Text, AnsweredAt: time.Now().UTC().Format(time.RFC3339)}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return Answer{}, "", info, err
	}
	path := File(runDir, q.N)
	info, err = runs.Record(info, func() error {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return stateio.WriteFileDurable(path, append(data, '\n'))
	})
	if err != nil {
		return Answer{}, "", info, err
	}
	return a, path, info, nil
}

// removable refuses a remove of an item the question doesn't offer to take
// out.
func removable(q Question, id string) error {
	var ids []string
	for _, it := range q.Removable {
		if it.ID == id {
			return nil
		}
		ids = append(ids, it.ID)
	}
	if len(ids) == 0 {
		return fmt.Errorf("question %d has nothing to remove", q.N)
	}
	return fmt.Errorf("question %d can't remove %q: it can remove %s", q.N, id, strings.Join(ids, ", "))
}

// waiting is the question a run parked at a form waits on.
func waiting(info runs.Info) (Question, bool) {
	if info.Status != string(model.ParkForm) || info.Park == nil || info.Park.Kind != model.ParkForm {
		return Question{}, false
	}
	data, err := json.Marshal(info.Park.Data)
	if err != nil {
		return Question{}, false
	}
	var q Question
	if json.Unmarshal(data, &q) != nil || q.N < 1 || q.Question == "" {
		return Question{}, false
	}
	return q, true
}

// recordStep records the operator's reply to the pause of the interactive
// step the run waits at in the box (ADR-019), in the step's record, under
// the run lock and only while the run still waits at that pause as it was
// read: a second reply to it is refused.
func recordStep(info runs.Info, r *Reply) (Answer, string, runs.Info, error) {
	step := info.Park.Step
	rec, err := stepask.Load(info.Dir, step)
	if err != nil {
		return Answer{}, "", info, err
	}
	p := rec.Pause
	data, _ := info.Park.Data.(map[string]any)
	n, _ := data["n"].(float64)
	if p == nil || p.Reply != nil || rec.Done || int(n) != p.N {
		return Answer{}, "", info, fmt.Errorf("%w: step %s of run %s has no question waiting for a reply", ErrNotWaiting, step, info.ID)
	}
	reply := stepask.Reply{Action: r.Action, Answers: r.Answers, Text: strings.TrimSpace(r.Text), Revised: r.Revised, At: time.Now().UTC().Format(time.RFC3339)}
	if err := rec.Check(p, &reply); err != nil {
		return Answer{}, "", info, err
	}
	p.Reply = &reply
	path := stepask.Path(info.Dir, step)
	info, err = runs.Record(info, func() error { return stepask.Save(info.Dir, &rec) })
	if err != nil {
		return Answer{}, "", info, err
	}
	question := "proposal to finish"
	if !p.Finish() {
		question = p.Questions[0].Question
	}
	return Answer{N: p.N, Question: question, Action: reply.Action, Text: reply.Text, AnsweredAt: reply.At}, path, info, nil
}
