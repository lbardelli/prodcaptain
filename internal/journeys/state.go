package journeys

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/form"
)

// The answers the form always offers beside the designer's suggestions: Done
// asks for the review, and at the review ends the questions (J9.5); Don't
// know leaves the slot as an open question (J9.4); Confirm accepts a
// conversion (J9.1); No, that's all says there is no one else; and Add it
// and Don't add it answer whether an answer that reads like a "no" goes in
// the draft (#192).
const (
	OptionDone     = "Done"
	OptionDontKnow = "Don't know"
	OptionConfirm  = "Confirm"
	OptionNoMore   = "No, that's all"
	OptionAdd      = "Add it"
	OptionDontAdd  = "Don't add it"
)

// Dir is the journey builder's folder in the run folder, and in the agents'
// run folder in the worktree.
const Dir = "journeys"

// StateFile is the builder's state in the run folder.
const StateFile = "state.json"

// GraphFile is the journey graph of the draft as shown, in Dir of the run
// folder: rewritten after each answer, and read by the run's status.
const GraphFile = "graph.json"

// State is the journey builder's state across its turns, in the run folder:
// the draft, the slots resolved with no answer this run, the slot of the
// last question asked and the last answer applied, what Back returns to, and
// a conversion of a hand-written document.
type State struct {
	Draft    Draft    `json:"draft"`
	Resolved []string `json:"resolved"`
	// Slot is the slot question Asked asks, Applied the last question whose
	// answer is in the draft.
	Slot    Slot  `json:"slot"`
	Asked   int   `json:"asked"`
	Applied int   `json:"applied"`
	Done    bool  `json:"done"`
	Undo    []Was `json:"undo"`
	// History is every answer applied, for the designer's full state.
	History    []Entry     `json:"history"`
	Conversion *Conversion `json:"conversion"`
	// Worktree is HEAD and git status as the designer's turn starts, which
	// the turn must leave as they are.
	Worktree Worktree `json:"worktree"`
	// Found is the sha256 of the document and of journeys.json as the run
	// found them, by path, "" for one that was absent: Done writes neither
	// over an edit made since.
	Found map[string]string `json:"found"`
	// Reviewing is true once Done, or No, that's all, asked to finish: the
	// review question comes next, and Done there ends the questions. Uncovered
	// is what the designer's last review found that no journey covers (#192).
	Reviewing bool     `json:"reviewing"`
	Uncovered []string `json:"uncovered"`
	// Pending is an answer that reads like a "no", which the unclear
	// question asks about before it goes in the draft.
	Pending *Pending `json:"pending"`
	// Notice says why the last answer changed nothing, for the next
	// question.
	Notice string `json:"notice"`
}

// Pending is an answer held until the operator says whether to add it: the
// slot it answers, and its text.
type Pending struct {
	Slot Slot   `json:"slot"`
	Text string `json:"text"`
}

// Was is what an applied answer changed, as Back restores it: with a
// conversion, whether it was confirmed and the operator's notes; whether
// the review was asked; and the answer held for the unclear question.
type Was struct {
	Draft     Draft    `json:"draft"`
	Resolved  []string `json:"resolved"`
	Confirmed bool     `json:"confirmed"`
	Notes     []string `json:"notes"`
	Reviewing bool     `json:"reviewing"`
	Pending   *Pending `json:"pending"`
}

// Entry is one answer the builder applied.
type Entry struct {
	N      int    `json:"n"`
	Slot   string `json:"slot"`
	Action string `json:"action"`
	Text   string `json:"text"`
}

// Conversion is a hand-written journeys document being converted (J9.1): its
// path and sha256, the operator's notes on the drafts proposed so far, the
// proposed draft, and whether the operator confirmed it.
type Conversion struct {
	Path      string   `json:"path"`
	SHA256    string   `json:"sha256"`
	Notes     []string `json:"notes"`
	Proposed  *Draft   `json:"proposed"`
	Confirmed bool     `json:"confirmed"`
}

// Worktree is a worktree's HEAD and the sha256 of its git status.
type Worktree struct {
	Head   string `json:"head"`
	Status string `json:"status"`
}

// Converting reports whether the builder still waits for a conversion to be
// confirmed.
func (s *State) Converting() bool { return s.Conversion != nil && !s.Conversion.Confirmed }

// Shown is the draft the operator now sees: the proposed conversion while
// one waits to be confirmed, otherwise the draft.
func (s *State) Shown() Draft {
	if s.Converting() && s.Conversion.Proposed != nil {
		return *s.Conversion.Proposed
	}
	return s.Draft
}

// Next is the slot of the next question: the conversion until it is
// confirmed, an answer held for the unclear question, the review once it is
// asked for, and otherwise the draft's next slot.
func (s *State) Next() Slot {
	switch {
	case s.Converting():
		return Slot{Kind: KindConvert}
	case s.Pending != nil:
		return Slot{Kind: KindUnclear}
	case s.Reviewing:
		return Slot{Kind: KindReview}
	}
	return s.Draft.Next(s.Resolved)
}

// Question is Go's own wording of the question asked last, with the answer
// held for the unclear question.
func (s *State) Question() string {
	q := s.Draft.Question(s.Slot)
	if s.Slot.Kind == KindUnclear && s.Pending != nil {
		q = fmt.Sprintf("The answer %q reads like a \"no\". Add it as written, to %s? Pick Add it, Don't add it, or answer again.",
			inline(s.Pending.Text), s.Pending.Slot.Key())
	}
	return q
}

// Told is what Go adds to the designer's question: why the last answer
// changed nothing, and at the review each persona with its journeys and
// what to fix before finishing (#192).
func (s *State) Told() string {
	var parts []string
	if s.Notice != "" {
		parts = append(parts, "Your last answer changed nothing: "+s.Notice)
	}
	if s.Slot.Kind != KindReview {
		return strings.Join(parts, "\n\n")
	}
	var b strings.Builder
	b.WriteString("Personas and their journeys:")
	if len(s.Draft.Personas) == 0 {
		b.WriteString("\n- none yet")
	}
	for _, p := range s.Draft.Personas {
		var titles []string
		for _, j := range s.Draft.Journeys {
			if j.Persona != nil && *j.Persona == p.ID {
				titles = append(titles, j.ID+" "+inline(j.Title))
			}
		}
		fmt.Fprintf(&b, "\n- %s %s: %s", p.ID, inline(p.Name), orNone(titles))
	}
	var fix []string
	for _, p := range s.Draft.Unused() {
		fix = append(fix, fmt.Sprintf("%s %s has no journey: add one as %s: goal, or remove %s.", p.ID, inline(p.Name), p.ID, p.ID))
	}
	for _, u := range s.Uncovered {
		fix = append(fix, CoveragePrefix+inline(u)+".")
	}
	if len(fix) == 0 {
		b.WriteString("\n\nNothing found missing.")
	} else {
		b.WriteString("\n\nTo fix, or to finish anyway with each left as an open question:\n- " + strings.Join(fix, "\n- "))
	}
	return strings.Join(append(parts, b.String()), "\n\n")
}

// is reports whether text is the reserved answer option, as the operator
// may type it: any case, repeated spaces, a typographic apostrophe, and
// any full stops or exclamation marks at the end.
func is(text, option string) bool { return norm(text) == norm(option) }

func norm(t string) string {
	t = strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(t, "’", "'")), " "))
	return strings.TrimRight(t, ".!")
}

// noAnswers are the answers that say there is no one, or nothing, else:
// as No, that's all, in any case (#192).
var noAnswers = []string{"no", "nope", "none", "nobody", "no one", "no-one", "nothing", "no more", "no others",
	"nobody else", "no one else", "nothing else", "none else", "that's all", "that is all", "no that's all", "no, that's all", "n/a"}

// isNo reports whether the answer says there is no one, or nothing, else.
func isNo(text string) bool { return slices.Contains(noAnswers, norm(text)) }

// noWords start an answer that may mean "no" but says more, as "No one
// else, just me": the operator is asked before it goes in the draft.
var noWords = []string{"no", "nope", "none", "nobody", "nothing", "not"}

// readsNo reports whether an answer's line starts with a word of noWords,
// or is a "no" on its own.
func readsNo(line string) bool {
	first, _, _ := strings.Cut(norm(line), " ")
	return isNo(line) || slices.Contains(noWords, strings.TrimRight(first, ",;:!.?"))
}

// Apply puts answer a, to the question asked last, in the state. An answer
// already applied changes nothing, so a step that runs again after a stop
// applies it once.
func (s *State) Apply(a form.Answer) error {
	if a.N <= s.Applied {
		return nil
	}
	if a.N != s.Asked {
		return fmt.Errorf("answer %d is not to question %d, the one asked", a.N, s.Asked)
	}
	slot := s.Slot
	s.Applied = a.N
	s.Notice = ""
	s.History = append(s.History, Entry{N: a.N, Slot: slot.Key(), Action: a.Action, Text: a.Text})
	switch a.Action {
	case form.ActionBack:
		if n := len(s.Undo); n > 0 {
			was := s.Undo[n-1]
			s.Undo = s.Undo[:n-1]
			s.Draft = s.Draft.Restore(was.Draft)
			s.Resolved = was.Resolved
			s.Reviewing, s.Pending = was.Reviewing, was.Pending
			if s.Conversion != nil {
				s.Conversion.Confirmed = was.Confirmed
				s.Conversion.Notes = append([]string{}, was.Notes...)
			}
		}
		return nil
	case form.ActionSkip:
		// A skipped slot stays empty, and becomes an open question at
		// Done. A conversion is never skipped: it is asked again, and so
		// is More. Skip at the review goes back to the questions, and at
		// the unclear question adds nothing.
		switch slot.Kind {
		case KindConvert, KindMore:
		case KindReview:
			s.remember()
			s.Reviewing = false
		case KindUnclear:
			s.remember()
			s.Pending = nil
		default:
			s.remember()
			s.Resolved = append(s.Resolved, slot.Key())
		}
		return nil
	case form.ActionRemove:
		// The operator takes an item out of the draft (#192); the same
		// slot, or the one it empties, is asked next. At the review the
		// review is asked again, and a slot it empties is left open at
		// Done.
		if s.Converting() {
			s.Notice = "nothing can be removed before the conversion is confirmed."
			return nil
		}
		s.remember()
		if err := s.Draft.Remove(strings.TrimSpace(a.Text)); err != nil {
			s.Undo = s.Undo[:len(s.Undo)-1]
			s.Notice = err.Error() + "."
		}
		return nil
	case form.ActionAnswer:
	default:
		return fmt.Errorf("answer %d: unknown action %q", a.N, a.Action)
	}
	s.remember()
	changed, err := s.answer(slot, a.Text)
	if err != nil || !changed {
		s.Undo = s.Undo[:len(s.Undo)-1]
	}
	return err
}

// answer applies an answer's text to slot. changed is false when it
// changes nothing Back should undo.
func (s *State) answer(slot Slot, text string) (changed bool, err error) {
	switch slot.Kind {
	case KindConvert:
		switch {
		case is(text, OptionDone):
			s.Done = true
			return false, nil
		case is(text, OptionConfirm) && s.Conversion.Proposed != nil:
			s.Draft = s.Draft.Restore(*s.Conversion.Proposed)
			s.Conversion.Confirmed = true
		default:
			// Anything else is the operator's correction, for the next
			// proposal; Back takes it back (J9.2).
			s.Conversion.Notes = append(s.Conversion.Notes, text)
		}
		return true, nil
	case KindUnclear:
		p := s.Pending
		if p == nil {
			return false, nil
		}
		s.Pending = nil
		switch {
		case is(text, OptionAdd) && p.Slot.Kind == KindReview:
			_, err := s.review(p.Text)
			return true, err
		case is(text, OptionAdd):
			return true, s.Draft.Fill(p.Slot, p.Text)
		case is(text, OptionDontAdd), isNo(text):
			return true, nil
		case is(text, OptionDone):
			s.Reviewing = true
			return true, nil
		}
		// Anything else answers the held answer's question again.
		_, err := s.answer(p.Slot, text)
		return true, err
	case KindReview:
		// Don't know finishes as Done does: what no journey covers stays
		// open (J9.4).
		if is(text, OptionDone) || is(text, OptionDontKnow) || isNo(text) {
			s.Done, s.Reviewing = true, false
			s.Draft.Cover(s.Uncovered)
			return false, nil
		}
		if slices.ContainsFunc(lines(text), readsNo) {
			// "No thanks" may be a "no": asked before it is a goal, as
			// with one persona a line that names none is its goal.
			s.Pending = &Pending{Slot: slot, Text: text}
			return true, nil
		}
		return s.review(text)
	}
	persona := slot.Kind == KindPersonas || slot.Kind == KindMore
	switch {
	case is(text, OptionDone), slot.Kind == KindMore && isNo(text):
		// Before the questions end, the review shows the draft and
		// what no journey covers (#192).
		s.Reviewing = true
	case slot.Kind == KindMore && is(text, OptionDontKnow):
		return false, nil
	case is(text, OptionDontKnow), slot.Kind == KindPersonas && isNo(text):
		s.Resolved = append(s.Resolved, slot.Key())
		s.Draft.Open(slot)
	case persona && slices.ContainsFunc(lines(text), readsNo):
		// "No one else, just me" may be a "no": asked before it is a
		// persona.
		s.Pending = &Pending{Slot: slot, Text: text}
	default:
		return true, s.Draft.Fill(slot, text)
	}
	return true, nil
}

// review adds the review's answer: each line a new goal of a persona, as
// "<persona>: <goal>"; the questions about the new journeys follow. An answer
// with a line that names no persona adds nothing, and says why.
func (s *State) review(text string) (bool, error) {
	goals := map[string][]string{}
	var order, unknown []string
	for _, line := range lines(text) {
		id, goal := s.Draft.goalOf(line)
		switch {
		case id == "":
			unknown = append(unknown, strconv.Quote(line))
		case !slices.Contains(order, id):
			order = append(order, id)
			fallthrough
		default:
			goals[id] = append(goals[id], goal)
		}
	}
	if len(unknown) > 0 || len(order) == 0 {
		s.Notice = "no journey was added, as " + strings.Join(unknown, ", ") + " names no persona: write each as persona: goal, such as P1: goal."
		return false, nil
	}
	for _, id := range order {
		if err := s.Draft.Fill(Slot{Kind: KindGoals, Persona: id}, strings.Join(goals[id], "\n")); err != nil {
			return true, err
		}
	}
	s.Reviewing = false
	return true, nil
}

// remember saves the state before an answer changes it, for Back.
func (s *State) remember() {
	was := Was{Draft: s.Draft.clone(), Resolved: slices.Clone(s.Resolved), Reviewing: s.Reviewing}
	if s.Pending != nil {
		p := *s.Pending
		was.Pending = &p
	}
	if s.Conversion != nil {
		was.Confirmed = s.Conversion.Confirmed
		was.Notes = slices.Clone(s.Conversion.Notes)
	}
	s.Undo = append(s.Undo, was)
}

// ReadState reads the builder's state in the run folder; ok is false when
// it has none yet.
func ReadState(runDir string) (s State, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, Dir, StateFile)) // #nosec G304 -- the run's own folder
	if os.IsNotExist(err) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, false, fmt.Errorf("%s: %w", filepath.Join(runDir, Dir, StateFile), err)
	}
	return s, true, nil
}

// WriteState writes the builder's state in the run folder.
func WriteState(runDir string, s State) error {
	if s.Resolved == nil {
		s.Resolved = []string{}
	}
	if s.Undo == nil {
		s.Undo = []Was{}
	}
	if s.History == nil {
		s.History = []Entry{}
	}
	if s.Uncovered == nil {
		s.Uncovered = []string{}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(runDir, Dir), 0o700); err != nil {
		return err
	}
	return stateio.WriteFileDurable(filepath.Join(runDir, Dir, StateFile), append(data, '\n'))
}
