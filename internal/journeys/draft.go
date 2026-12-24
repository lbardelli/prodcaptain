// Package journeys is the journey builder's model (J9): the journeys draft,
// its stable IDs, the fixed order of its questions, the journeys document
// with a Mermaid flowchart per journey, the graph view model, and the
// one-time conversion of a hand-written document. Go sets the order and fills
// the draft from the operator's answers; the designer only phrases each
// question and suggests answers, which enter the draft only when picked.
package journeys

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"prodcaptain/internal/factory/form"
)

// Version is the version of journeys.json this package writes.
const Version = 1

// Draft is journeys.json, the model of the journeys document. The counters
// are the next number of each kind of ID, and Retired holds every ID once
// assigned and since removed: an ID is never given again (J9.5).
type Draft struct {
	Version       int            `json:"version"`
	Personas      []Persona      `json:"personas"`
	Journeys      []Journey      `json:"journeys"`
	OpenQuestions []OpenQuestion `json:"open_questions"`
	NextPersona   int            `json:"next_persona"`
	NextJourney   int            `json:"next_journey"`
	Retired       []string       `json:"retired"`
}

// Persona is someone who uses the product, P<n>.
type Persona struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
}

// Journey is one goal of a persona, J<n>, and how it goes: what starts it,
// its steps J<n>.<m>, the decisions in it, what can go wrong and what success
// looks like. NextStep is the next step number.
type Journey struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Persona   *string  `json:"persona"`
	Trigger   *string  `json:"trigger"`
	Steps     []Step   `json:"steps"`
	Decisions []string `json:"decisions"`
	Failures  []string `json:"failures"`
	Success   *string  `json:"success"`
	NextStep  int      `json:"next_step"`
}

// Step is one step of a journey.
type Step struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// OpenQuestion is a question the document leaves open: the slot it is about,
// and the question. A slot answered "don't know", or still empty at Done,
// becomes one (J9.4).
type OpenQuestion struct {
	Slot string `json:"slot"`
	Text string `json:"text"`
}

// New is an empty draft.
func New() Draft {
	return Draft{Version: Version, Personas: []Persona{}, Journeys: []Journey{}, OpenQuestions: []OpenQuestion{},
		NextPersona: 1, NextJourney: 1, Retired: []string{}}
}

// The kinds of slot, in the fixed question order: personas first, then each
// persona's goals, then a journey for each goal, field by field (J9.2). More
// asks for anyone else once every slot is resolved; convert asks the
// operator to confirm the conversion of a hand-written document (J9.1).
// Review shows the draft, and what no journey covers, before Done ends the
// questions; unclear asks whether to add an answer that reads like a "no"
// (#192).
const (
	KindConvert   = "convert"
	KindPersonas  = "personas"
	KindGoals     = "goals"
	KindTrigger   = "trigger"
	KindSteps     = "steps"
	KindDecisions = "decisions"
	KindFailures  = "failures"
	KindSuccess   = "success"
	KindMore      = "more"
	KindReview    = "review"
	KindUnclear   = "unclear"
)

// journeyFields are a journey's slots, in the order they are asked.
var journeyFields = []string{KindTrigger, KindSteps, KindDecisions, KindFailures, KindSuccess}

// Slot is one place in the draft a question fills: the kind, and the
// persona or journey it belongs to.
type Slot struct {
	Kind    string `json:"kind"`
	Persona string `json:"persona,omitempty"`
	Journey string `json:"journey,omitempty"`
}

// Key names the slot, as in goals:P1 or steps:J2.
func (s Slot) Key() string {
	switch {
	case s.Journey != "":
		return s.Kind + ":" + s.Journey
	case s.Persona != "":
		return s.Kind + ":" + s.Persona
	}
	return s.Kind
}

// ParseSlot reads a slot's key.
func ParseSlot(key string) (Slot, error) {
	kind, id, _ := strings.Cut(key, ":")
	switch {
	case slices.Contains([]string{KindPersonas, KindMore, KindConvert, KindReview, KindUnclear}, kind) && id == "":
		return Slot{Kind: kind}, nil
	case kind == KindGoals && personaRe.MatchString(id):
		return Slot{Kind: kind, Persona: id}, nil
	case slices.Contains(journeyFields, kind) && journeyRe.MatchString(id):
		return Slot{Kind: kind, Journey: id}, nil
	}
	return Slot{}, fmt.Errorf("%q is not a slot of the journeys draft", key)
}

// IsList reports whether the slot takes one item per line of the answer, so
// the operator may pick several suggestions: personas, goals, steps,
// decisions, failures, and at the review the goals to add.
func (s Slot) IsList() bool {
	switch s.Kind {
	case KindTrigger, KindSuccess, KindConvert, KindUnclear:
		return false
	}
	return true
}

var (
	personaRe = regexp.MustCompile(`^P[1-9][0-9]*$`)
	journeyRe = regexp.MustCompile(`^J[1-9][0-9]*[a-z]?$`)
	numberRe  = regexp.MustCompile(`^[A-Z]([1-9][0-9]*)`)
	stepRe    = regexp.MustCompile(`\.([1-9][0-9]*)$`)
)

// Question is Go's own wording of the slot's question, which the designer
// phrases for the operator, and the text of its open question.
func (d *Draft) Question(s Slot) string {
	switch s.Kind {
	case KindConvert:
		return "Is the conversion of the hand-written journeys document right?"
	case KindPersonas:
		return "Who uses the product? One persona per line, as name: description."
	case KindMore:
		return "Does anyone else use the product? One persona per line, as name: description; or pick No, that's all."
	case KindReview:
		return "Before finishing: is a journey missing? Add each as persona: goal, one per line; remove what is wrong; or pick Done to finish anyway."
	case KindUnclear:
		return "The last answer reads like a \"no\". Add it as written?"
	case KindGoals:
		return "What does " + d.personaName(s.Persona) + " want to achieve with the product? One goal per line."
	}
	j := d.journey(s.Journey)
	title := s.Journey
	if j != nil {
		title = s.Journey + " (" + j.Title + ")"
	}
	switch s.Kind {
	case KindTrigger:
		return title + ": what starts this journey?"
	case KindSteps:
		return title + ": what are its steps, in order? One step per line."
	case KindDecisions:
		return title + ": what decisions are made along the way? One per line."
	case KindFailures:
		return title + ": what can go wrong? One per line."
	default:
		return title + ": what does success look like?"
	}
}

func (d *Draft) personaName(id string) string {
	for _, p := range d.Personas {
		if p.ID == id {
			return p.Name
		}
	}
	return id
}

func (d *Draft) journey(id string) *Journey {
	for i := range d.Journeys {
		if d.Journeys[i].ID == id {
			return &d.Journeys[i]
		}
	}
	return nil
}

// filled reports whether the slot holds an answer.
func (d *Draft) filled(s Slot) bool {
	switch s.Kind {
	case KindPersonas:
		return len(d.Personas) > 0
	case KindGoals:
		return slices.ContainsFunc(d.Journeys, func(j Journey) bool { return j.Persona != nil && *j.Persona == s.Persona })
	}
	j := d.journey(s.Journey)
	if j == nil {
		return false
	}
	switch s.Kind {
	case KindTrigger:
		return j.Trigger != nil
	case KindSteps:
		return len(j.Steps) > 0
	case KindDecisions:
		return len(j.Decisions) > 0
	case KindFailures:
		return len(j.Failures) > 0
	case KindSuccess:
		return j.Success != nil
	}
	return false
}

// Slots are the draft's slots in question order: the personas, each
// persona's goals, then each journey's fields.
func (d *Draft) Slots() []Slot {
	out := []Slot{{Kind: KindPersonas}}
	for _, p := range d.Personas {
		out = append(out, Slot{Kind: KindGoals, Persona: p.ID})
	}
	for _, j := range d.Journeys {
		for _, f := range journeyFields {
			out = append(out, Slot{Kind: f, Journey: j.ID})
		}
	}
	return out
}

// Next is the first slot, in question order, that is neither filled nor
// resolved: resolved are the slots the operator skipped or didn't know this
// run. When every slot is, it is More.
func (d *Draft) Next(resolved []string) Slot {
	for _, s := range d.Slots() {
		if !d.filled(s) && !slices.Contains(resolved, s.Key()) {
			return s
		}
	}
	return Slot{Kind: KindMore}
}

// Empty are the slots with no answer, each but those an open question
// already asks about.
func (d *Draft) Empty() []Slot {
	var out []Slot
	for _, s := range d.Slots() {
		if !d.filled(s) && !d.asks(s) {
			out = append(out, s)
		}
	}
	return out
}

func (d *Draft) asks(s Slot) bool {
	return slices.ContainsFunc(d.OpenQuestions, func(q OpenQuestion) bool { return q.Slot == s.Key() })
}

// Open adds the slot's open question, unless it has one.
func (d *Draft) Open(s Slot) {
	if !d.asks(s) {
		d.OpenQuestions = append(d.OpenQuestions, OpenQuestion{Slot: s.Key(), Text: d.Question(s)})
	}
}

// Close is Done (J9.4): each slot still empty becomes an open question.
func (d *Draft) Close() {
	for _, s := range d.Empty() {
		d.Open(s)
	}
}

// Fill puts the operator's answer text in the slot: one item per line for a
// list, the whole text for one value. A new persona, journey or step gets
// the next ID of its kind. An answer to a slot drops its open question.
func (d *Draft) Fill(s Slot, text string) error {
	items := lines(text)
	if len(items) == 0 {
		return fmt.Errorf("the answer to %s is empty", s.Key())
	}
	switch s.Kind {
	case KindPersonas, KindMore:
		for _, line := range items {
			name, desc := splitPersona(line)
			d.Personas = append(d.Personas, Persona{ID: "P" + strconv.Itoa(d.NextPersona), Name: name, Description: desc})
			d.NextPersona++
		}
	case KindGoals:
		if !slices.ContainsFunc(d.Personas, func(p Persona) bool { return p.ID == s.Persona }) {
			return fmt.Errorf("the draft has no persona %s", s.Persona)
		}
		for _, goal := range items {
			persona := s.Persona
			d.Journeys = append(d.Journeys, Journey{ID: "J" + strconv.Itoa(d.NextJourney), Title: goal, Persona: &persona,
				Steps: []Step{}, Decisions: []string{}, Failures: []string{}, NextStep: 1})
			d.NextJourney++
		}
	default:
		j := d.journey(s.Journey)
		if j == nil {
			return fmt.Errorf("the draft has no journey %s", s.Journey)
		}
		one := strings.Join(items, " ")
		switch s.Kind {
		case KindTrigger:
			j.Trigger = &one
		case KindSuccess:
			j.Success = &one
		case KindSteps:
			for _, text := range items {
				j.Steps = append(j.Steps, Step{ID: j.ID + "." + strconv.Itoa(j.NextStep), Text: text})
				j.NextStep++
			}
		case KindDecisions:
			j.Decisions = append(j.Decisions, items...)
		case KindFailures:
			j.Failures = append(j.Failures, items...)
		default:
			return fmt.Errorf("%s is not a slot an answer fills", s.Key())
		}
	}
	// Personas added at more fill the personas slot too, so its open
	// question goes as well.
	filled := []string{s.Key()}
	if s.Kind == KindMore {
		filled = append(filled, Slot{Kind: KindPersonas}.Key())
	}
	d.OpenQuestions = slices.DeleteFunc(d.OpenQuestions, func(q OpenQuestion) bool { return slices.Contains(filled, q.Slot) })
	return nil
}

// bullet is a list marker an answer's line may start with.
var bullet = regexp.MustCompile(`^(?:[-*•]|[0-9]+[.)])\s+`)

// lines are the answer's non-blank lines, each trimmed and without a list
// marker, and with its white space collapsed.
func lines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.Join(strings.Fields(bullet.ReplaceAllString(strings.TrimSpace(line), "")), " ")
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// splitPersona reads "name: description" or "name — description".
func splitPersona(line string) (string, *string) {
	for _, sep := range []string{": ", " — ", " – "} {
		if name, desc, ok := strings.Cut(line, sep); ok && strings.TrimSpace(name) != "" && strings.TrimSpace(desc) != "" {
			desc = strings.TrimSpace(desc)
			return strings.TrimSpace(name), &desc
		}
	}
	return line, nil
}

// Restore is the draft prev, an earlier state of d, as Back returns to it,
// or a confirmed conversion, with the IDs d has assigned kept assigned:
// every counter stays at d's when that is higher, the IDs either retired
// stay retired, and each ID in d but not in prev is retired, so a later
// answer can't take it (J9.5).
func (d *Draft) Restore(prev Draft) Draft {
	prev.NextPersona = max(prev.NextPersona, d.NextPersona)
	prev.NextJourney = max(prev.NextJourney, d.NextJourney)
	for i := range prev.Journeys {
		if j := d.journey(prev.Journeys[i].ID); j != nil {
			prev.Journeys[i].NextStep = max(prev.Journeys[i].NextStep, j.NextStep)
		}
	}
	kept := prev.IDs()
	// An ID that prev holds and d retired was removed since, and Back
	// brings it back: it is the same item, not an ID given again.
	retired := slices.DeleteFunc(slices.Clone(d.Retired), func(id string) bool { return slices.Contains(kept, id) })
	for _, id := range prev.Retired {
		if !slices.Contains(retired, id) {
			retired = append(retired, id)
		}
	}
	prev.Retired = retired
	for _, id := range d.IDs() {
		if !slices.Contains(kept, id) && !slices.Contains(prev.Retired, id) {
			prev.Retired = append(prev.Retired, id)
		}
	}
	return prev
}

// Remove takes the item id out of the draft (#192): a persona with its
// journeys, a journey with its steps, a step, or one of a journey's
// entries: its trigger (J<n>.trigger), its success (J<n>.success), a
// decision (J<n>.d<i>) or a failure (J<n>.f<i>), counted from 1. Each
// persona, journey and step ID it takes out is retired, never given again
// (J9.5), and the open questions about what it took out go too. A slot it
// empties is asked again; at the review, which is asked again instead, it
// becomes an open question at Done.
func (d *Draft) Remove(id string) error {
	var gone, slots []string
	dropJourney := func(j Journey) {
		gone = append(gone, j.ID)
		for _, st := range j.Steps {
			gone = append(gone, st.ID)
		}
		for _, f := range journeyFields {
			slots = append(slots, Slot{Kind: f, Journey: j.ID}.Key())
		}
	}
	switch {
	case personaRe.MatchString(id):
		i := slices.IndexFunc(d.Personas, func(p Persona) bool { return p.ID == id })
		if i < 0 {
			return fmt.Errorf("the draft has no persona %s", id)
		}
		d.Personas = slices.Delete(d.Personas, i, i+1)
		gone, slots = append(gone, id), append(slots, Slot{Kind: KindGoals, Persona: id}.Key())
		d.Journeys = slices.DeleteFunc(d.Journeys, func(j Journey) bool {
			if j.Persona != nil && *j.Persona == id {
				dropJourney(j)
				return true
			}
			return false
		})
	case journeyRe.MatchString(id):
		i := slices.IndexFunc(d.Journeys, func(j Journey) bool { return j.ID == id })
		if i < 0 {
			return fmt.Errorf("the draft has no journey %s", id)
		}
		dropJourney(d.Journeys[i])
		d.Journeys = slices.Delete(d.Journeys, i, i+1)
	default:
		base, part, _ := strings.Cut(id, ".")
		j := d.journey(base)
		if j == nil {
			return fmt.Errorf("the draft has no item %s", id)
		}
		entry := func(list *[]string, prefix string) bool {
			n, err := strconv.Atoi(strings.TrimPrefix(part, prefix))
			if !strings.HasPrefix(part, prefix) || err != nil || n < 1 || n > len(*list) || strconv.Itoa(n) != part[len(prefix):] {
				return false
			}
			*list = slices.Delete(*list, n-1, n)
			return true
		}
		switch {
		case part == "trigger" && j.Trigger != nil:
			j.Trigger = nil
		case part == "success" && j.Success != nil:
			j.Success = nil
		case entry(&j.Decisions, "d"), entry(&j.Failures, "f"):
		default:
			i := slices.IndexFunc(j.Steps, func(st Step) bool { return st.ID == id })
			if i < 0 {
				return fmt.Errorf("the draft has no item %s", id)
			}
			j.Steps = slices.Delete(j.Steps, i, i+1)
			gone = append(gone, id)
		}
	}
	d.retire(gone)
	d.OpenQuestions = slices.DeleteFunc(d.OpenQuestions, func(q OpenQuestion) bool { return slices.Contains(slots, q.Slot) })
	return nil
}

// maxLabel is the longest an item's label is, in characters.
const maxLabel = 80

// Items are what the operator may remove from the draft, by the IDs Remove
// takes, each with how it reads.
func (d *Draft) Items() []form.Item {
	items := []form.Item{}
	add := func(id, text string) {
		text = inline(text)
		if utf8.RuneCountInString(text) > maxLabel {
			text = string([]rune(text)[:maxLabel-1]) + "…"
		}
		items = append(items, form.Item{ID: id, Label: text})
	}
	for _, p := range d.Personas {
		add(p.ID, p.ID+" "+p.Name)
	}
	for _, j := range d.Journeys {
		add(j.ID, j.ID+" "+j.Title)
		if j.Trigger != nil {
			add(j.ID+".trigger", j.ID+" starts when: "+*j.Trigger)
		}
		for _, st := range j.Steps {
			add(st.ID, st.ID+" "+st.Text)
		}
		for i, text := range j.Decisions {
			add(j.ID+".d"+strconv.Itoa(i+1), j.ID+" decision: "+text)
		}
		for i, text := range j.Failures {
			add(j.ID+".f"+strconv.Itoa(i+1), j.ID+" can go wrong: "+text)
		}
		if j.Success != nil {
			add(j.ID+".success", j.ID+" success: "+*j.Success)
		}
	}
	return items
}

// CoveragePrefix starts each open question about what no journey covers,
// which the review found and the operator finished without (#192).
const CoveragePrefix = "No journey covers: "

// coverageSlot is the slot of the open questions about coverage.
const coverageSlot = "coverage"

// Cover makes each of uncovered an open question, in place of those an
// earlier review left.
func (d *Draft) Cover(uncovered []string) {
	d.OpenQuestions = slices.DeleteFunc(d.OpenQuestions, func(q OpenQuestion) bool { return q.Slot == coverageSlot })
	for _, u := range uncovered {
		if u = inline(u); u != "" {
			d.OpenQuestions = append(d.OpenQuestions, OpenQuestion{Slot: coverageSlot, Text: CoveragePrefix + u})
		}
	}
}

// Unused are the personas no journey belongs to.
func (d *Draft) Unused() []Persona {
	var out []Persona
	for _, p := range d.Personas {
		if !slices.ContainsFunc(d.Journeys, func(j Journey) bool { return j.Persona != nil && *j.Persona == p.ID }) {
			out = append(out, p)
		}
	}
	return out
}

// goalOf reads a review answer's line, "<persona>: <goal>", the persona by
// its ID or its name, in any case. With one persona, a line that names
// none is a goal of that persona, but a line that names a persona ID the
// draft doesn't hold, or names a persona and gives no goal, is never a
// goal. id is empty when the line names no persona of the draft, or no goal.
func (d *Draft) goalOf(line string) (id, goal string) {
	if who, rest, ok := strings.Cut(line, ":"); ok {
		who, rest = strings.TrimSpace(who), strings.TrimSpace(rest)
		for _, p := range d.Personas {
			if strings.EqualFold(who, p.ID) || strings.EqualFold(who, inline(p.Name)) {
				if rest == "" {
					return "", ""
				}
				return p.ID, rest
			}
		}
		if personaRe.MatchString(strings.ToUpper(who)) {
			return "", ""
		}
	}
	if len(d.Personas) == 1 {
		return d.Personas[0].ID, line
	}
	return "", ""
}

// IDs are every persona, journey and step ID the draft holds.
func (d *Draft) IDs() []string {
	var ids []string
	for _, p := range d.Personas {
		ids = append(ids, p.ID)
	}
	for _, j := range d.Journeys {
		ids = append(ids, j.ID)
		for _, s := range j.Steps {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// Check checks a draft read from journeys.json or converted: IDs well formed
// and distinct, none retired, each step under its journey, each persona
// known, and every counter at least 1 and past each number it has given,
// active or retired, so the next ID it gives is new (J9.5).
func (d *Draft) Check() error {
	if d.Version != Version {
		return fmt.Errorf("version %d, not %d", d.Version, Version)
	}
	if d.NextPersona < 1 || d.NextJourney < 1 {
		return fmt.Errorf("next_persona %d and next_journey %d must be at least 1", d.NextPersona, d.NextJourney)
	}
	for _, id := range d.Retired {
		if err := d.pastRetired(id); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	use := func(id string) error {
		if seen[id] {
			return fmt.Errorf("the ID %s is used twice", id)
		}
		if slices.Contains(d.Retired, id) {
			return fmt.Errorf("the ID %s is retired, and is never used again", id)
		}
		seen[id] = true
		return nil
	}
	for _, p := range d.Personas {
		if !personaRe.MatchString(p.ID) || strings.TrimSpace(p.Name) == "" {
			return fmt.Errorf("persona %q: a persona needs an ID P<n> and a name", p.ID)
		}
		if err := use(p.ID); err != nil {
			return err
		}
		if number(p.ID) >= d.NextPersona {
			return fmt.Errorf("persona %s: next_persona %d must be past it", p.ID, d.NextPersona)
		}
	}
	for _, j := range d.Journeys {
		if !journeyRe.MatchString(j.ID) || strings.TrimSpace(j.Title) == "" {
			return fmt.Errorf("journey %q: a journey needs an ID J<n> and a title", j.ID)
		}
		if err := use(j.ID); err != nil {
			return err
		}
		if number(j.ID) >= d.NextJourney {
			return fmt.Errorf("journey %s: next_journey %d must be past it", j.ID, d.NextJourney)
		}
		if j.Persona != nil && !slices.ContainsFunc(d.Personas, func(p Persona) bool { return p.ID == *j.Persona }) {
			return fmt.Errorf("journey %s: no persona %s", j.ID, *j.Persona)
		}
		if j.NextStep < 1 {
			return fmt.Errorf("journey %s: next_step %d must be at least 1", j.ID, j.NextStep)
		}
		for _, s := range j.Steps {
			m := stepRe.FindStringSubmatch(s.ID)
			if m == nil || s.ID != j.ID+m[0] || strings.TrimSpace(s.Text) == "" {
				return fmt.Errorf("step %q: a step of %s needs an ID %s.<m> and its text", s.ID, j.ID, j.ID)
			}
			if err := use(s.ID); err != nil {
				return err
			}
			if n, _ := strconv.Atoi(m[1]); n >= j.NextStep {
				return fmt.Errorf("step %s: next_step %d must be past it", s.ID, j.NextStep)
			}
		}
	}
	return nil
}

// pastRetired checks that the counter that gave the retired ID id is past
// it: next_persona for a persona, next_journey for a journey, and its
// journey's next_step for a step of a journey the draft still holds. A step
// of a removed journey needs that journey retired too, so its ID, and so the
// step's, is never given again.
func (d *Draft) pastRetired(id string) error {
	if base, step, ok := strings.Cut(id, "."); ok {
		m := stepRe.FindStringSubmatch("." + step)
		if !journeyRe.MatchString(base) || m == nil || m[0] != "."+step {
			return fmt.Errorf("the retired ID %q is no persona, journey or step ID", id)
		}
		n, _ := strconv.Atoi(m[1])
		j := d.journey(base)
		switch {
		case j == nil && !slices.Contains(d.Retired, base):
			return fmt.Errorf("the retired step %s needs its journey %s retired too, as the draft no longer holds it", id, base)
		case j != nil && n >= j.NextStep:
			return fmt.Errorf("journey %s: next_step %d must be past its retired step %s", base, j.NextStep, id)
		}
		return nil
	}
	switch {
	case personaRe.MatchString(id):
		if number(id) >= d.NextPersona {
			return fmt.Errorf("next_persona %d must be past the retired persona %s", d.NextPersona, id)
		}
	case journeyRe.MatchString(id):
		if number(id) >= d.NextJourney {
			return fmt.Errorf("next_journey %d must be past the retired journey %s", d.NextJourney, id)
		}
	default:
		return fmt.Errorf("the retired ID %q is no persona, journey or step ID", id)
	}
	return nil
}

// number is an ID's number, as 3 in J3, J3b or P3.
func number(id string) int {
	m := numberRe.FindStringSubmatch(id)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// retiredLine starts the document's line that lists the retired IDs.
const retiredLine = "- **Retired IDs:** "

// RetiredIn is the retired IDs a journeys document lists, as Markdown writes
// them: a document the builder wrote keeps them, so converting it again
// gives none of them (J9.5). Only the document's header, before its first
// "## " section, is read: Markdown writes the line there, and an answer in
// the sections below is content, never the list (J9.1). Text on that line
// that is no ID is left out.
func RetiredIn(doc string) []string {
	var ids []string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "## ") {
			break
		}
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), retiredLine)
		if !ok {
			continue
		}
		for _, id := range strings.Split(strings.TrimSuffix(rest, "."), ",") {
			id = strings.TrimSpace(id)
			base, step, isStep := strings.Cut(id, ".")
			valid := personaRe.MatchString(id) || journeyRe.MatchString(id) ||
				isStep && journeyRe.MatchString(base) && stepRe.FindString("."+step) == "."+step
			if valid && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// retire adds ids to the draft's retired IDs, with each counter moved past
// them. A retired step of a journey the draft doesn't hold retires that
// journey too: the step was given, so its journey was.
func (d *Draft) retire(ids []string) {
	ids = slices.Clone(ids)
	for i := 0; i < len(ids); i++ {
		id := ids[i]
		if slices.Contains(d.Retired, id) {
			continue
		}
		d.Retired = append(d.Retired, id)
		if base, step, ok := strings.Cut(id, "."); ok {
			n, _ := strconv.Atoi(step)
			if j := d.journey(base); j != nil {
				j.NextStep = max(j.NextStep, n+1)
			} else {
				ids = append(ids, base)
			}
			continue
		}
		if personaRe.MatchString(id) {
			d.NextPersona = max(d.NextPersona, number(id)+1)
		} else {
			d.NextJourney = max(d.NextJourney, number(id)+1)
		}
	}
}

// Converted is the draft of a converted hand-written document, as the
// designer gave it, with Go's counters: each past the highest number the
// document uses, active or among retired (the IDs the document lists as
// retired, and those retired before in this run), so the document's own IDs
// are kept and none is given again.
func Converted(personas []Persona, list []Journey, open, retired []string) (Draft, error) {
	d := New()
	d.Personas, d.Journeys = append(d.Personas, personas...), append(d.Journeys, list...)
	for _, p := range d.Personas {
		d.NextPersona = max(d.NextPersona, number(p.ID)+1)
	}
	for i := range d.Journeys {
		j := &d.Journeys[i]
		d.NextJourney = max(d.NextJourney, number(j.ID)+1)
		j.NextStep = 1
		for _, s := range j.Steps {
			if m := stepRe.FindStringSubmatch(s.ID); m != nil {
				n, _ := strconv.Atoi(m[1])
				j.NextStep = max(j.NextStep, n+1)
			}
		}
		for _, list := range []*[]string{&j.Decisions, &j.Failures} {
			if *list == nil {
				*list = []string{}
			}
		}
		if j.Steps == nil {
			j.Steps = []Step{}
		}
	}
	for _, text := range open {
		d.OpenQuestions = append(d.OpenQuestions, OpenQuestion{Slot: "", Text: text})
	}
	d.retire(retired)
	return d, d.Check()
}

// Read reads journeys.json.
func Read(data []byte) (Draft, error) {
	var d Draft
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, err
	}
	for _, list := range []*[]string{&d.Retired} {
		if *list == nil {
			*list = []string{}
		}
	}
	if d.Personas == nil {
		d.Personas = []Persona{}
	}
	if d.Journeys == nil {
		d.Journeys = []Journey{}
	}
	if d.OpenQuestions == nil {
		d.OpenQuestions = []OpenQuestion{}
	}
	return d, d.Check()
}

// JSON is journeys.json's text.
func (d *Draft) JSON() []byte {
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		panic(err) // a draft always encodes
	}
	return append(data, '\n')
}

// clone is a deep copy of the draft.
func (d *Draft) clone() Draft {
	var c Draft
	if err := json.Unmarshal(d.JSON(), &c); err != nil {
		panic(err)
	}
	return c
}
