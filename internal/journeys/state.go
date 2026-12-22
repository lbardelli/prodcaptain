package journeys

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/form"
)

// The answers the form always offers beside the designer's suggestions: Done
// ends the questions (J9.5), Don't know leaves the slot as an open question
// (J9.4), and Confirm accepts a conversion (J9.1).
const (
	OptionDone     = "Done"
	OptionDontKnow = "Don't know"
	OptionConfirm  = "Confirm"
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
}

// Was is what an applied answer changed, as Back restores it: with a
// conversion, whether it was confirmed and the operator's notes.
type Was struct {
	Draft     Draft    `json:"draft"`
	Resolved  []string `json:"resolved"`
	Confirmed bool     `json:"confirmed"`
	Notes     []string `json:"notes"`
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

// Next is the slot of the next question.
func (s *State) Next() Slot {
	if s.Converting() {
		return Slot{Kind: KindConvert}
	}
	return s.Draft.Next(s.Resolved)
}

// is reports whether text is the reserved answer option, as the operator
// may type it: any case, with a typographic apostrophe or a final stop.
func is(text, option string) bool {
	norm := func(t string) string {
		t = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(t, "’", "'")))
		return strings.TrimSuffix(t, ".")
	}
	return norm(text) == norm(option)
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
	s.History = append(s.History, Entry{N: a.N, Slot: slot.Key(), Action: a.Action, Text: a.Text})
	switch a.Action {
	case form.ActionBack:
		if n := len(s.Undo); n > 0 {
			was := s.Undo[n-1]
			s.Undo = s.Undo[:n-1]
			s.Draft = s.Draft.Restore(was.Draft)
			s.Resolved = was.Resolved
			if s.Conversion != nil {
				s.Conversion.Confirmed = was.Confirmed
				s.Conversion.Notes = append([]string{}, was.Notes...)
			}
		}
		return nil
	case form.ActionSkip:
		// A skipped slot stays empty, and becomes an open question at
		// Done. A conversion is never skipped: it is asked again.
		if slot.Kind != KindConvert && slot.Kind != KindMore {
			s.remember()
			s.Resolved = append(s.Resolved, slot.Key())
		}
		return nil
	case form.ActionAnswer:
	default:
		return fmt.Errorf("answer %d: unknown action %q", a.N, a.Action)
	}
	switch {
	case is(a.Text, OptionDone):
		s.Done = true
	case slot.Kind == KindConvert:
		if is(a.Text, OptionConfirm) && s.Conversion.Proposed != nil {
			s.remember()
			s.Draft = s.Draft.Restore(*s.Conversion.Proposed)
			s.Conversion.Confirmed = true
		} else {
			// Anything else is the operator's correction, for the next
			// proposal; Back takes it back (J9.2).
			s.remember()
			s.Conversion.Notes = append(s.Conversion.Notes, a.Text)
		}
	case is(a.Text, OptionDontKnow):
		if slot.Kind != KindMore {
			s.remember()
			s.Resolved = append(s.Resolved, slot.Key())
			s.Draft.Open(slot)
		}
	default:
		s.remember()
		if err := s.Draft.Fill(slot, a.Text); err != nil {
			s.Undo = s.Undo[:len(s.Undo)-1]
			return err
		}
	}
	return nil
}

// remember saves the state before an answer changes it, for Back.
func (s *State) remember() {
	was := Was{Draft: s.Draft.clone(), Resolved: slices.Clone(s.Resolved)}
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
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(runDir, Dir), 0o700); err != nil {
		return err
	}
	return stateio.WriteFileDurable(filepath.Join(runDir, Dir, StateFile), append(data, '\n'))
}
