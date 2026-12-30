package journeys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/form"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	TurnInputName = "journeys.turn_input"
	RenderName    = "journeys.render"
	WriteName     = "journeys.write"
)

// TurnBudgetExhausted starts the reason of a run whose journey-turn budget is
// spent before Done.
const TurnBudgetExhausted = "journey_turn_budget_exhausted"

// JSONFile is the name of the draft written beside the journeys document.
const JSONFile = "journeys.json"

// JSONBeside is the path of journeys.json beside the journeys document at
// the worktree path doc.
func JSONBeside(doc string) string { return path.Join(path.Dir(doc), JSONFile) }

// Slug is the journeys' name in the contract manifest,
// <plans_dir>/journeys.contracts.json.
const Slug = "journeys"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Builder{Getenv: os.Getenv}).builtins() {
			steps.Register(name, fn)
		}
	})
}

// Builder runs the journeys built-ins. Getenv finds ProdCaptain's home, the
// process's environment when Register registers them.
type Builder struct {
	Getenv func(string) string
}

func (bl Builder) builtins() map[string]steps.Func {
	// Each outcome has the step's captures, empty when it stops the run:
	// the loops' break_if reads them whatever the outcome.
	wrap := func(op func(*builder) (steps.Result, error), empty map[string]string) steps.Func {
		return func(ctx context.Context, in steps.Input) (steps.Result, error) {
			b, err := open(ctx, in, bl.Getenv)
			if err != nil {
				return steps.Result{}, err
			}
			res, err := op(b)
			if err == nil && res.Captures == nil {
				res.Captures = empty
			}
			return res, err
		}
	}
	return map[string]steps.Func{
		TurnInputName: wrap(turnInput, map[string]string{"done": "false", "n": "", "slot": "", "input": ""}),
		RenderName: wrap(render, map[string]string{"ok": "false", "n": "", "question": "", "options": "[]", "open_questions": "[]",
			"multiple": "false", "single": "[]", "removable": "[]"}),
		WriteName: wrap(write, nil),
	}
}

// builder is one run of a journeys built-in.
type builder struct {
	in      steps.Input
	ctx     context.Context
	home    string
	profile *profile.Profile
	project profile.Project
	pins    profile.Pins
}

func open(ctx context.Context, in steps.Input, getenv func(string) string) (*builder, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("a journeys step needs a run and its worktree")
	}
	rec, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(getenv)
	if err != nil {
		return nil, err
	}
	p, err := profile.Load(home, rec.Project)
	if err != nil {
		return nil, err
	}
	pr, err := p.Project()
	if err != nil {
		return nil, err
	}
	pins, err := profile.ReadPins(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run's pins: %w", err)
	}
	return &builder{in: in, ctx: ctx, home: home, profile: p, project: pr, pins: pins}, nil
}

// doc is the profile's user_journey document, and journeys.json beside it.
// A project that takes its contracts from another one has none of its own:
// its journeys are built in that project (#182, ADR-018).
func (b *builder) doc() (doc, draft string, o *steps.Outcome) {
	if b.project.ContractsProject != "" {
		h, err := profile.Contracts(b.home, b.profile, b.project)
		if err != nil {
			f := steps.Failed(err.Error(), "correct context.contracts_project in "+b.profile.Path+"; then end this run with `prodcaptain abandon "+b.in.RunID()+"`")
			return "", "", &f
		}
		f := steps.Failed("the journeys of "+b.profile.ID+" are contracts of "+h.ID()+", which only a run of that project changes",
			"build them in "+h.ID()+": in "+h.Worktree()+", start `prodcaptain run journey-builder`; then end this run with `prodcaptain abandon "+b.in.RunID()+"`")
		return "", "", &f
	}
	d, ok := b.project.Doc("user_journey")
	if !ok {
		f := steps.Failed("the profile has no user_journey document, which the journey builder writes",
			"add {\"role\": \"user_journey\", \"path\": \"docs/journeys.md\"} to the profile's context.docs, then "+b.in.AbandonThenRerun())
		return "", "", &f
	}
	return d.Path, JSONBeside(d.Path), nil
}

func (b *builder) abs(p string) string { return filepath.Join(b.in.ProjectRoot, filepath.FromSlash(p)) }

// turnInput is journeys.turn_input, the first step of each turn; with.turn is
// the loop's index, from 0. The first turn starts the state: from
// journeys.json beside the document, from a hand-written document to convert
// (J9.1), or empty. Each later turn applies the answer to the last question.
// Done ends the loop; a budget spent before it fails the run with the empty
// slots and the next action (P17). Otherwise it picks the next slot in the
// fixed order (J9.2) and writes the designer's input, the full state, in the
// agents' run folder. Captures: done, n (the next question's number), slot
// and input (the designer's input file).
func turnInput(b *builder) (steps.Result, error) {
	ctx, in := b.ctx, b.in
	turn, err := strconv.Atoi(in.With["turn"])
	if err != nil || turn < 0 {
		return steps.Result{}, fmt.Errorf("with.turn must be the loop's index, from 0, not %q", in.With["turn"])
	}
	s, ok, err := ReadState(in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !ok {
		var o *steps.Outcome
		if s, o, err = b.start(); err != nil || o != nil {
			return outcome(o), err
		}
	}
	if turn > 0 {
		a, err := readAnswer(in.RunDir, turn)
		if err != nil {
			return steps.Result{}, err
		}
		if err := s.Apply(a); err != nil {
			return steps.Result{}, err
		}
	}
	if s.Done {
		if err := saveTurn(in.RunDir, s); err != nil {
			return steps.Result{}, err
		}
		captures := map[string]string{"done": "true", "n": strconv.Itoa(s.Asked), "slot": "", "input": ""}
		return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
	}
	budget, o := b.budget()
	if o != nil {
		return steps.Result{Outcome: *o}, nil
	}
	if turn >= budget {
		if err := saveTurn(in.RunDir, s); err != nil {
			return steps.Result{}, err
		}
		var unresolved []string
		for _, slot := range s.Draft.Empty() {
			unresolved = append(unresolved, slot.Key())
		}
		reason := fmt.Sprintf("%s: %d of %d journey turns were asked with no Done; unresolved: %s", TurnBudgetExhausted, turn, budget, orNone(unresolved))
		next := "the answers are in " + filepath.Join(in.RunDir, Dir, StateFile) + "; raise budgets.journey_turns (at most " +
			strconv.Itoa(schema.Budgets["journey_turns"].Ceiling) + ") or answer Done sooner, then " + in.AbandonThenRerun()
		return steps.Result{Outcome: steps.Failed(reason, next), Output: map[string]any{"unresolved": nonNil(unresolved), "budget": budget}}, nil
	}
	slot := s.Next()
	s.Slot, s.Asked = slot, turn+1
	if o, err := prompt.CheckWorkDir(ctx, in.ProjectRoot, in.RunID(), Dir); err != nil || o != nil {
		return outcome(o), err
	}
	input, err := b.writeInput(s)
	if err != nil {
		return steps.Result{}, err
	}
	if s.Worktree, err = worktree(ctx, in.ProjectRoot); err != nil {
		return steps.Result{}, err
	}
	if err := saveTurn(in.RunDir, s); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"done": "false", "n": strconv.Itoa(s.Asked), "slot": slot.Key(), "input": input}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// saveTurn saves the state with the answer it applied, and the graph of
// the draft the operator now sees, so the graph shows every saved answer
// whatever the designer's next turn does (J9.3).
func saveTurn(runDir string, s State) error {
	if err := WriteState(runDir, s); err != nil {
		return err
	}
	shown := s.Shown()
	return stateio.WriteFileDurable(filepath.Join(runDir, Dir, GraphFile), mustJSON(shown.Graph()))
}

// start is the first turn's state. A journeys.json beside the document is
// the draft, once the document is shown to be its rendering: a document
// edited by hand since would lose the edits, so the run stops for them. A
// document with no journeys.json is hand-written, and converted once.
func (b *builder) start() (State, *steps.Outcome, error) {
	doc, draftPath, o := b.doc()
	if o != nil {
		return State{}, o, nil
	}
	s := State{Draft: New(), Found: map[string]string{}}
	text, docErr := os.ReadFile(b.abs(doc)) // #nosec G304 -- a worktree file
	if docErr != nil && !errors.Is(docErr, fs.ErrNotExist) {
		return s, nil, docErr
	}
	data, err := os.ReadFile(b.abs(draftPath)) // #nosec G304 -- a worktree file
	found := func(data []byte, err error) string {
		if err != nil {
			return "" // absent: an error other than that is returned below
		}
		return sum(data)
	}
	s.Found[doc], s.Found[draftPath] = found(text, docErr), found(data, err)
	switch {
	case err == nil:
		if s.Draft, err = Read(data); err != nil {
			f := steps.Failed(draftPath+" is not a journeys draft: "+err.Error(),
				"restore it from git, or remove it to convert "+doc+" again, then "+b.in.AbandonThenRerun())
			return s, &f, nil
		}
		if docErr == nil && string(text) != s.Draft.Markdown() {
			f := steps.Blocked(doc+" was edited by hand since the journey builder wrote "+draftPath+", so writing it again would lose the edits",
				"undo the edits with `git checkout -- "+doc+"`, or remove "+draftPath+" to have the journey builder convert "+doc+" once more, then `prodcaptain resume "+b.in.RunID()+"`")
			return s, &f, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return s, nil, err
	case docErr == nil:
		s.Conversion = &Conversion{Path: doc, SHA256: s.Found[doc], Notes: []string{}}
		// A document the builder wrote lists its retired IDs: the designer
		// gets them, and the conversion gives none of them again (J9.5).
		// Converted moves the counters past them, once it knows which
		// journeys the document keeps.
		s.Draft.Retired = RetiredIn(string(text))
	}
	return s, nil, nil
}

// holdsClaim parks the run when it doesn't hold the worktree's claim: only
// one run that changes files holds a worktree at a time. A run on demand
// takes it in its claim step; in setup mode, the setup run that runs the
// builder holds it, under the same run ID.
func (b *builder) holdsClaim() (*steps.Outcome, error) {
	gitDir, err := claim.GitDir(b.in.ProjectRoot)
	if err != nil {
		return nil, err
	}
	owner, err := claim.Holder(gitDir)
	switch {
	case err == nil && owner.RunID == b.in.RunID():
		return nil, nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	holder := "no run holds the worktree's claim"
	if err == nil {
		holder = "the run " + owner.RunID + " holds the worktree's claim"
	}
	next := b.in.AbandonThenRerun()
	if b.in.With["setup"] == "true" {
		next = "setup=true is for the project setup run, which holds the claim; end this run with `prodcaptain abandon " + b.in.RunID() +
			"`, then run `prodcaptain run journey-builder` without setup=true"
	}
	o := steps.Blocked(holder+", not this run, so the journeys are not written", next)
	return &o, nil
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// edited is the first of files, by path with the content Done writes, whose
// content changed since the run found it, and isn't already that content: an
// edit made while the run waited, which writing would lose. A file this
// write wrote before a stop is the content it writes, so a resume goes on.
func (b *builder) edited(s State, files map[string][]byte) (string, error) {
	paths := slices.Sorted(maps.Keys(files))
	for _, file := range paths {
		data, err := os.ReadFile(b.abs(file)) // #nosec G304 -- a worktree file
		now := ""
		switch {
		case err == nil:
			now = sum(data)
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		}
		if found, ok := s.Found[file]; !ok || (now != found && now != sum(files[file])) {
			return file, nil
		}
	}
	return "", nil
}

// budget is the run's pinned journey-turn budget.
func (b *builder) budget() (int, *steps.Outcome) {
	limits := schema.Budgets["journey_turns"]
	n, ok := b.pins.Effective().Budgets["journey_turns"]
	if !ok {
		return limits.Default, nil
	}
	if n < 1 || n > limits.Ceiling {
		o := steps.Failed(fmt.Sprintf("the journey-turn budget must be from 1 to %d, not %d", limits.Ceiling, n),
			"set budgets.journey_turns from 1 to "+strconv.Itoa(limits.Ceiling)+", then "+b.in.AbandonThenRerun())
		return 0, &o
	}
	return n, nil
}

// Input is the designer's input for one turn: the full state, as each turn
// is a new session (architecture, Human input). Documents are the profile's contract
// documents, which a review reads with the research and the code for what
// no journey covers; Research is the research documents a setup run wrote
// outside them (with.research). Pending is the answer the unclear question
// asks about.
type Input struct {
	N               int            `json:"n"`
	Slot            Slot           `json:"slot"`
	SlotKey         string         `json:"slot_key"`
	Question        string         `json:"question"`
	ReservedOptions []string       `json:"reserved_options"`
	Draft           Draft          `json:"draft"`
	OpenQuestions   []OpenQuestion `json:"open_questions"`
	History         []Entry        `json:"history"`
	Conversion      *InputDocument `json:"conversion"`
	Documents       []profile.Doc  `json:"documents"`
	Research        []string       `json:"research"`
	Pending         *Pending       `json:"pending"`
}

// InputDocument is the hand-written document to convert, with the operator's
// notes on the proposals so far.
type InputDocument struct {
	Path  string   `json:"path"`
	Text  string   `json:"text"`
	Notes []string `json:"notes"`
}

// writeInput writes the designer's input for the state's next question, and
// returns its path in the worktree.
func (b *builder) writeInput(s State) (string, error) {
	in := Input{N: s.Asked, Slot: s.Slot, SlotKey: s.Slot.Key(), Question: s.Question(),
		ReservedOptions: reserved(s.Slot), Draft: s.Draft, OpenQuestions: s.Draft.OpenQuestions, History: s.History,
		Documents: b.project.Docs, Research: []string{}, Pending: s.Pending}
	for _, p := range strings.Split(b.in.With["research"], ",") {
		if p = strings.TrimSpace(p); p != "" {
			in.Research = append(in.Research, p)
		}
	}
	if in.History == nil {
		in.History = []Entry{}
	}
	if in.Documents == nil {
		in.Documents = []profile.Doc{}
	}
	if s.Slot.Kind == KindConvert {
		text, err := os.ReadFile(b.abs(s.Conversion.Path)) // #nosec G304 -- a worktree file
		if err != nil {
			return "", err
		}
		in.Conversion = &InputDocument{Path: s.Conversion.Path, Text: string(text), Notes: s.Conversion.Notes}
	}
	data, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return "", err
	}
	rel := filepath.Join(filepath.Dir(handoff.Rel(b.in.RunID())), Dir, "turn-"+strconv.Itoa(s.Asked)+".json")
	if err := stateio.WriteFileDurable(filepath.Join(b.in.ProjectRoot, rel), append(data, '\n')); err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

// reserved are the options Go adds to a slot's question, each a whole
// answer on its own.
func reserved(s Slot) []string {
	switch s.Kind {
	case KindConvert:
		return []string{OptionConfirm}
	case KindMore:
		return []string{OptionNoMore, OptionDone}
	case KindReview:
		return []string{OptionDone}
	case KindUnclear:
		return []string{OptionAdd, OptionDontAdd}
	}
	return []string{OptionDontKnow, OptionDone}
}

// acts reports whether a suggestion would act as a reserved option, or as a
// "no", when picked.
func acts(text string) bool {
	for _, o := range []string{OptionDone, OptionDontKnow, OptionConfirm, OptionNoMore, OptionAdd, OptionDontAdd} {
		if is(text, o) {
			return true
		}
	}
	return isNo(text)
}

func readAnswer(runDir string, n int) (form.Answer, error) {
	var a form.Answer
	data, err := os.ReadFile(form.File(runDir, n)) // #nosec G304 -- the run's own folder
	if err != nil {
		return a, fmt.Errorf("the answer to question %d: %w", n, err)
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return a, fmt.Errorf("%s: %w", form.File(runDir, n), err)
	}
	if a.N != n {
		return a, fmt.Errorf("%s answers question %d, not %d", form.File(runDir, n), a.N, n)
	}
	return a, nil
}

// worktree is the worktree's HEAD and git status, as the engine reads them
// around a read-only step.
func worktree(ctx context.Context, dir string) (Worktree, error) {
	w, err := agentcli.CaptureWorktreeState(ctx, dir)
	return Worktree{Head: w.Head, Status: w.Status}, err
}

// Turn is the designer's answer, per schemas/journeys.json. Uncovered, at
// the review, is what the brief, the research or the code describes and no
// journey covers.
type Turn struct {
	Question    string     `json:"question"`
	Suggestions []string   `json:"suggestions"`
	Draft       *TurnDraft `json:"draft"`
	Uncovered   []string   `json:"uncovered"`
}

// TurnDraft is a conversion's draft, as the designer gives it.
type TurnDraft struct {
	Personas      []Persona `json:"personas"`
	Journeys      []Journey `json:"journeys"`
	OpenQuestions []string  `json:"open_questions"`
}

// render is journeys.render, after the designer's turn; with.turn is the
// turn's index, with.attempt the designer's attempt (0, then 1) and
// with.answer the answer's file name in the run's answers folder. The turn
// must have left the worktree's HEAD and git status as they were. A missing
// or invalid answer on the first attempt lets the designer try once more in
// a new session; on the second it fails the run (J9.2). A valid answer gives
// the question: the designer's wording, its suggestions and Go's reserved
// options, and the open questions. The draft's document and graph are
// written to the run folder's journeys/preview.md and graph.json (J9.3); a
// conversion's is its proposed draft. Captures: ok, n, question, options and
// open_questions (JSON arrays).
func render(b *builder) (steps.Result, error) {
	ctx, in := b.ctx, b.in
	turn, err := strconv.Atoi(in.With["turn"])
	if err != nil || turn < 0 {
		return steps.Result{}, fmt.Errorf("with.turn must be the loop's index, from 0, not %q", in.With["turn"])
	}
	attempt, err := strconv.Atoi(in.With["attempt"])
	if err != nil || attempt < 0 {
		return steps.Result{}, fmt.Errorf("with.attempt must be the designer's attempt, from 0, not %q", in.With["attempt"])
	}
	name := in.With["answer"]
	if name == "" || name != filepath.Base(name) || !filepath.IsLocal(name) {
		return steps.Result{}, fmt.Errorf("with.answer %q must be a file name in the run's %s folder", name, prompt.AnswersDir)
	}
	s, ok, err := ReadState(in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !ok || s.Asked != turn+1 {
		return steps.Result{}, fmt.Errorf("the journey builder's state has no question %d: run %s first", turn+1, TurnInputName)
	}
	now, err := worktree(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	if now != s.Worktree {
		return steps.Result{Outcome: steps.Failed("the designer's turn changed the worktree: HEAD or git status moved since the turn started",
			"look at `git status` and `git log -1` in the worktree, undo what the designer changed, then "+in.AbandonThenRerun())}, nil
	}
	t, proposed, fault := b.readTurn(filepath.Join(in.RunDir, prompt.AnswersDir, name), s)
	if fault != "" {
		if attempt == 0 {
			out := map[string]string{"ok": "false", "reason": fault}
			return steps.Result{Outcome: steps.OK(), Output: out, Captures: map[string]string{"ok": "false", "n": "", "question": "", "options": "[]", "open_questions": "[]"}}, nil
		}
		return steps.Result{Outcome: steps.Failed("the designer's turn for question "+strconv.Itoa(s.Asked)+" was invalid twice, each in a new session: "+fault,
			"see the designer's output in the run folder, then "+in.AbandonThenRerun())}, nil
	}
	preview := s.Shown()
	q := form.Question{N: s.Asked, Question: strings.TrimSpace(t.Question), Options: []string{}, OpenQuestions: []string{},
		Multiple: s.Slot.IsList(), Single: reserved(s.Slot), Removable: []form.Item{}}
	if proposed != nil {
		s.Conversion.Proposed, preview = proposed, *proposed
		q.Question += "\n\nThe proposed journeys are in " + filepath.Join(in.RunDir, Dir, "preview.md") + ". Pick Confirm to keep them, or answer with what to change."
	} else {
		q.Removable = s.Draft.Items()
	}
	if s.Slot.Kind == KindReview {
		s.Uncovered = slices.Clone(t.Uncovered)
	}
	if told := s.Told(); told != "" {
		q.Question += "\n\n" + told
	}
	// A suggestion that is a reserved option, or a "no", would act as one
	// when picked.
	for _, o := range t.Suggestions {
		o = strings.TrimSpace(o)
		if !acts(o) && !slices.Contains(q.Options, o) {
			q.Options = append(q.Options, o)
		}
	}
	q.Options = append(q.Options, reserved(s.Slot)...)
	for _, open := range preview.OpenQuestions {
		q.OpenQuestions = append(q.OpenQuestions, open.Text)
	}
	graph := preview.Graph()
	for file, data := range map[string][]byte{"preview.md": []byte(preview.Markdown()), GraphFile: mustJSON(graph)} {
		if err := stateio.WriteFileDurable(filepath.Join(in.RunDir, Dir, file), data); err != nil {
			return steps.Result{}, err
		}
	}
	if err := WriteState(in.RunDir, s); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"ok": "true", "n": strconv.Itoa(q.N), "question": q.Question,
		"options": string(mustJSON(q.Options)), "open_questions": string(mustJSON(q.OpenQuestions)),
		"multiple": strconv.FormatBool(q.Multiple), "single": string(mustJSON(q.Single)), "removable": string(mustJSON(q.Removable))}
	out := map[string]any{"ok": true, "n": q.N, "slot": s.Slot.Key(), "question": q.Question, "options": q.Options,
		"open_questions": q.OpenQuestions, "multiple": q.Multiple, "single": q.Single, "removable": q.Removable, "graph": graph}
	return steps.Result{Outcome: steps.OK(), Output: out, Captures: captures}, nil
}

// readTurn reads the designer's answer at file: valid by the run's journeys
// schema, with a draft exactly when it converts a document, and that draft
// one whose IDs Go accepts. fault says what is wrong, or is empty.
func (b *builder) readTurn(file string, s State) (t Turn, proposed *Draft, fault string) {
	data, err := os.ReadFile(file) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil, "the designer gave no valid answer"
	}
	if err != nil {
		return t, nil, err.Error()
	}
	schemas, err := handoff.Content(b.in.RunDir)
	if err != nil {
		return t, nil, err.Error()
	}
	if err := schema.Validate(schemas, "journeys", data); err != nil {
		return t, nil, "the answer does not meet the journeys schema: " + err.Error()
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return t, nil, err.Error()
	}
	converting := s.Slot.Kind == KindConvert
	switch {
	case converting && t.Draft == nil:
		return t, nil, "a conversion's answer needs the converted draft"
	case !converting && t.Draft != nil:
		return t, nil, "only a conversion's answer has a draft: the designer phrases the question, and Go fills the draft from the answers"
	case !converting:
		return t, nil, ""
	}
	// The IDs retired so far, by the document or by Back after an earlier
	// proposal was confirmed, are never given again (J9.5): Converted refuses
	// a draft that gives one, and the designer's input lists them.
	d, err := Converted(t.Draft.Personas, t.Draft.Journeys, t.Draft.OpenQuestions, s.Draft.Retired)
	if err != nil {
		return t, nil, "the converted draft: " + err.Error()
	}
	return t, &d, ""
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// write is journeys.write, at Done (J9.5): each slot still empty becomes an
// open question (J9.4), and the journeys document goes to the profile's
// user_journey path, with journeys.json beside it. Outside setup
// (with.setup not true) it also writes the run's handoff, the docs pull
// request's body. Captures: path, json, base_git_sha (HEAD, which the docs
// change starts from), branch (the docs branch of the run), carry (the
// files the docs branch takes: the document, journeys.json and the contract
// manifest), journeys and open_questions (their counts).
func write(b *builder) (steps.Result, error) {
	ctx, in := b.ctx, b.in
	s, ok, err := ReadState(in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !ok || !s.Done {
		return steps.Result{}, fmt.Errorf("the journey builder has not reached Done: run %s until it does", TurnInputName)
	}
	doc, draftPath, o := b.doc()
	if o != nil {
		return steps.Result{Outcome: *o}, nil
	}
	if s.Converting() {
		return steps.Result{Outcome: steps.Failed("Done came before the conversion of "+s.Conversion.Path+" was confirmed, so nothing is written",
			"start the journey builder again and pick Confirm once the conversion is right: "+in.AbandonThenRerun())}, nil
	}
	d := s.Draft.clone()
	d.Close()
	if err := d.Check(); err != nil {
		return steps.Result{Outcome: steps.Failed("the journeys draft is invalid, so nothing is written: "+err.Error(),
			"see "+filepath.Join(in.RunDir, Dir, StateFile)+", then "+in.AbandonThenRerun())}, nil
	}
	if o, err := b.holdsClaim(); err != nil || o != nil {
		return outcome(o), err
	}
	files := map[string][]byte{doc: []byte(d.Markdown()), draftPath: d.JSON()}
	if file, err := b.edited(s, files); err != nil || file != "" {
		if err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.Blocked(file+" changed since the journey builder started, so writing the journeys would lose that edit; nothing is written",
			"undo the edit with `git checkout -- "+file+"` (or remove "+file+" if the run found none), then `prodcaptain resume "+in.RunID()+
				"`; to keep the edit, commit it, then end the run with `prodcaptain abandon "+in.RunID()+"` and run the journey builder again, which starts from it")}, nil
	}
	for file, data := range files {
		if err := os.MkdirAll(filepath.Dir(b.abs(file)), 0o755); err != nil { // #nosec G301 -- a folder of the project
			return steps.Result{}, err
		}
		if err := stateio.WriteFileDurable(b.abs(file), data); err != nil {
			return steps.Result{}, err
		}
	}
	head, err := gitHead(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	count := 0
	for _, j := range d.Journeys {
		count += len(j.Steps)
	}
	summary := fmt.Sprintf("The journey builder wrote %s and %s: %d personas, %d journeys, %d steps and %d open questions.",
		doc, draftPath, len(d.Personas), len(d.Journeys), count, len(d.OpenQuestions))
	if in.With["setup"] != "true" {
		if err := writeHandoff(in.RunDir, summary); err != nil {
			return steps.Result{}, err
		}
	}
	manifest := b.project.PlansDir + Slug + ".contracts.json"
	captures := map[string]string{"path": doc, "json": draftPath, "base_git_sha": head, "branch": "docs/journeys-" + in.RunID(),
		"carry": strings.Join([]string{doc, draftPath, manifest}, ","), "journeys": strconv.Itoa(len(d.Journeys)),
		"open_questions": strconv.Itoa(len(d.OpenQuestions)), "summary": summary}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// writeHandoff writes the run's handoff, which deliver.pr makes the docs
// pull request's body from: what was written, and the user guide unchanged,
// as the journeys document is a contract document, approved at the gate.
func writeHandoff(runDir, summary string) error {
	h := handoff.Handoff{Status: "done", Summary: summary, AddressedIDs: []string{}, DBChanges: []string{},
		OperatorActions: []string{"read the journeys document in the pull request, then merge it"},
		Assumptions:     []handoff.Assumption{}, FollowUps: []string{},
		GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded,
			Detail: "the journeys document is a contract document, approved at the contracts gate; the user guide is unchanged"},
		ProductionEvidence: []handoff.Evidence{}, ReleaseChecksDue: []handoff.ReleaseCheck{}, UnfixedProblems: []string{}, CriteriaNotConfirmed: []string{}}
	schemas, err := handoff.Content(runDir)
	if err != nil {
		return err
	}
	data, err := handoff.Marshal(schemas, h)
	if err != nil {
		return err
	}
	if err := schema.Validate(schemas, "handoff", data); err != nil {
		return fmt.Errorf("the docs pull request's handoff: %w", err)
	}
	return stateio.WriteFileDurable(filepath.Join(runDir, handoff.File), append(data, '\n'))
}

func gitHead(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func outcome(o *steps.Outcome) steps.Result {
	if o == nil {
		return steps.Result{}
	}
	return steps.Result{Outcome: *o}
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
