package journeys

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/factory/form"
)

// asker asks the state's questions and answers them, as the builder's turns
// do: each answer goes to the question asked last.
type asker struct {
	t *testing.T
	s State
}

func newAsker(t *testing.T) *asker {
	a := &asker{t: t, s: State{Draft: New()}}
	a.ask()
	return a
}

// ask asks the next question.
func (a *asker) ask() Slot {
	a.s.Slot, a.s.Asked = a.s.Next(), a.s.Asked+1
	return a.s.Slot
}

// reply answers the question asked last, and asks the next one.
func (a *asker) reply(action, text string) Slot {
	a.t.Helper()
	if err := a.s.Apply(form.Answer{N: a.s.Asked, Action: action, Text: text}); err != nil {
		a.t.Fatalf("answer %d (%s %q): %v", a.s.Asked, action, text, err)
	}
	return a.ask()
}

func (a *asker) answer(text string) Slot { return a.reply(form.ActionAnswer, text) }

func keys(slots ...Slot) []string {
	var out []string
	for _, s := range slots {
		out = append(out, s.Key())
	}
	return out
}

// J9.2: the order is fixed, and Go's: personas first, then each persona's
// goals, then a journey for each goal, field by field (what starts it, the
// steps, the decisions, what can go wrong, what success looks like), then
// whether there is more. A skipped slot isn't asked again.
func TestQuestionOrderPersonasGoalsJourneys(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	var asked []Slot
	asked = append(asked, a.s.Slot)
	asked = append(asked, a.answer("- Operator: runs the factory\n* Reviewer"))
	asked = append(asked, a.answer("Ship a release\n2. Triage an issue"))
	asked = append(asked, a.reply(form.ActionSkip, ""))
	for _, text := range []string{"A tag is due", "Build\nTag\nPublish", "Which version?", "The build fails", "The release is public",
		"An issue arrives", "Read it", "Close it?", "It is a duplicate", "It has a label"} {
		asked = append(asked, a.answer(text))
	}
	asked = append(asked, a.reply(form.ActionSkip, ""))
	want := []string{"personas", "goals:P1", "goals:P2",
		"trigger:J1", "steps:J1", "decisions:J1", "failures:J1", "success:J1",
		"trigger:J2", "steps:J2", "decisions:J2", "failures:J2", "success:J2", "more", "more"}
	if got := keys(asked...); !slices.Equal(got, want) {
		t.Errorf("questions asked:\n%v\nwant\n%v", got, want)
	}

	d := a.s.Draft
	if len(d.Personas) != 2 || d.Personas[0].Name != "Operator" || *d.Personas[0].Description != "runs the factory" || d.Personas[1].Description != nil {
		t.Errorf("personas = %+v, want Operator (runs the factory) and Reviewer, without the list markers", d.Personas)
	}
	j := d.Journeys[0]
	if j.Title != "Ship a release" || *j.Persona != "P1" || *j.Trigger != "A tag is due" || *j.Success != "The release is public" ||
		!slices.Equal(j.Decisions, []string{"Which version?"}) || !slices.Equal(j.Failures, []string{"The build fails"}) {
		t.Errorf("J1 = %+v", j)
	}
	if got := []Step{{"J1.1", "Build"}, {"J1.2", "Tag"}, {"J1.3", "Publish"}}; !slices.Equal(j.Steps, got) {
		t.Errorf("J1's steps = %v, want %v", j.Steps, got)
	}
	if d.Journeys[1].Title != "Triage an issue" {
		t.Errorf("J2 = %q, want the second goal without its number", d.Journeys[1].Title)
	}

	// A persona added at the end has its goals asked next.
	if got := a.answer("Maintainer: keeps it running"); got.Key() != "goals:P3" {
		t.Errorf("after a new persona, the next question is %s; want its goals", got.Key())
	}
}

// J9.5: an ID once given is never given again. Back takes an answer out of
// the draft, and its IDs stay retired: a later answer gets new ones, and a
// journeys.json that reuses a retired ID is refused.
func TestStableIDsNeverReused(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.answer("Operator")
	a.answer("Ship\nTriage")
	if got := a.reply(form.ActionBack, ""); got.Key() != "goals:P1" {
		t.Fatalf("Back asks %s again; want goals:P1", got.Key())
	}
	if n := len(a.s.Draft.Journeys); n != 0 {
		t.Fatalf("Back left %d journeys; want none", n)
	}
	a.answer("Release")
	a.answer("Start")
	a.answer("Build\nTag")
	a.reply(form.ActionBack, "")
	a.answer("Compile\nSign\nShip")

	d := a.s.Draft
	if len(d.Journeys) != 1 || d.Journeys[0].ID != "J3" {
		t.Fatalf("journeys = %+v; want one, J3, as J1 and J2 were taken back", d.Journeys)
	}
	if got := keys2(d.Journeys[0].Steps); !slices.Equal(got, []string{"J3.3", "J3.4", "J3.5"}) {
		t.Errorf("steps = %v; want J3.3 to J3.5, after J3.1 and J3.2 were taken back", got)
	}
	if !slices.Equal(d.Retired, []string{"J1", "J2", "J3.1", "J3.2"}) {
		t.Errorf("retired = %v; want J1, J2, J3.1 and J3.2", d.Retired)
	}

	// Back past the persona keeps its ID retired too.
	b := newAsker(t)
	b.answer("Operator")
	b.reply(form.ActionBack, "")
	b.answer("Reviewer")
	if got := b.s.Draft.Personas; len(got) != 1 || got[0].ID != "P2" {
		t.Errorf("personas = %+v; want Reviewer as P2", got)
	}

	// journeys.json keeps the counters and the retired IDs, and is refused
	// when an ID in it is retired or past its counter.
	back, err := Read(d.JSON())
	if err != nil {
		t.Fatalf("journeys.json does not read back: %v", err)
	}
	if back.NextJourney != 4 || back.Journeys[0].NextStep != 6 {
		t.Errorf("read back with next_journey %d and next_step %d; want 4 and 6", back.NextJourney, back.Journeys[0].NextStep)
	}
	// Each case is valid but for what it names, and is refused for that:
	// a refusal by another check would pass with this one gone (R5-2, R6-1).
	for name, c := range map[string]struct {
		edit func(*Draft)
		want string
	}{
		"a retired ID": {func(d *Draft) { d.Journeys[0].ID, d.Journeys[0].Steps, d.Retired = "J1", nil, []string{"J1", "J2"} },
			"the ID J1 is retired"},
		"a step past its counter":    {func(d *Draft) { d.Journeys[0].NextStep = 4 }, "step J3.4: next_step 4 must be past it"},
		"a journey past its counter": {func(d *Draft) { d.NextJourney = 3 }, "journey J3: next_journey 3 must be past it"},
		"an ID twice":                {func(d *Draft) { d.Journeys = append(d.Journeys, d.Journeys[0]) }, "the ID J3 is used twice"},
		// R1-7: a counter must be past the retired IDs too, which no active
		// ID bounds, and at least 1.
		"a journey counter at a retired journey": {func(d *Draft) {
			d.Journeys, d.Retired, d.NextJourney = []Journey{}, append(d.Retired, "J3"), 3
		}, "next_journey 3 must be past the retired journey J3"},
		"a step counter at a retired step": {func(d *Draft) { d.Journeys[0].Steps, d.Journeys[0].NextStep = []Step{}, 2 },
			"journey J3: next_step 2 must be past its retired step J3.2"},
		"a persona counter at a retired persona": {func(d *Draft) { d.Retired = append(d.Retired, "P2"); d.NextPersona = 2 },
			"next_persona 2 must be past the retired persona P2"},
		"a persona counter of 0": {func(d *Draft) { d.Personas, d.Journeys[0].Persona, d.NextPersona = []Persona{}, nil, 0 },
			"next_persona 0 and next_journey 4 must be at least 1"},
		"a journey counter of 0": {func(d *Draft) { d.Journeys, d.Retired, d.NextJourney = []Journey{}, []string{}, 0 },
			"next_persona 2 and next_journey 0 must be at least 1"},
		"a step counter of 0": {func(d *Draft) {
			d.Retired, d.Journeys[0].Steps, d.Journeys[0].NextStep = []string{"J1", "J2"}, []Step{}, 0
		}, "journey J3: next_step 0 must be at least 1"},
		"a retired ID of no kind": {func(d *Draft) { d.Retired = append(d.Retired, "X1") }, `the retired ID "X1" is no persona, journey or step ID`},
		// R1-7: a retired step of a journey the draft no longer holds needs
		// that journey retired, or the journey's ID, and the step's, could
		// be given again.
		"a retired step of a journey not retired": {func(d *Draft) { d.Journeys, d.Retired = []Journey{}, append(d.Retired, "J3", "J9.1") },
			"the retired step J9.1 needs its journey J9 retired too"},
		// R2-3: a persona reference names a persona, not a journey or step.
		"a journey as a persona": {func(d *Draft) { id := "J3"; d.Journeys[0].Persona = &id }, "journey J3: no persona J3"},
		"a step as a persona":    {func(d *Draft) { id := "J3.3"; d.Journeys[0].Persona = &id }, "journey J3: no persona J3.3"},
	} {
		bad := d.clone()
		c.edit(&bad)
		if _, err := Read(bad.JSON()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("journeys.json with %s: %v; want refused with %q", name, err, c.want)
		}
	}
}

// The same journey removed with its steps, both retired, is a valid draft.
func TestRetiredJourneyWithItsSteps(t *testing.T) {
	t.Parallel()
	d := New()
	d.Retired, d.NextJourney = []string{"J1", "J1.1", "J1.2"}, 2
	if err := d.Check(); err != nil {
		t.Errorf("a draft with J1 and its steps retired: %v", err)
	}
}

func keys2(list []Step) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.ID)
	}
	return out
}

// J9.4: "Don't know" makes the slot an open question at once, and moves on;
// a skipped slot, or one never asked, becomes one at Done. An answer to a
// slot later takes its open question away.
func TestUnknownBecomesOpenQuestion(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.answer("Operator\nReviewer")
	if got := a.answer("Don’t know."); got.Key() != "goals:P2" {
		t.Fatalf("after Don't know, the next question is %s; want goals:P2", got.Key())
	}
	if q := a.s.Draft.OpenQuestions; len(q) != 1 || q[0].Slot != "goals:P1" || !strings.Contains(q[0].Text, "Operator") {
		t.Errorf("open questions = %+v; want the one about Operator's goals", q)
	}
	a.answer("Review a PR")
	a.reply(form.ActionSkip, "") // J1's trigger
	a.answer("Read the diff")
	if got := a.answer(OptionDone); got.Kind != KindReview || a.s.Done {
		t.Fatalf("Done asks %s, done %v; want the review first", got.Key(), a.s.Done)
	}
	a.answer(OptionDone)
	if !a.s.Done {
		t.Fatal("Done did not end the questions")
	}

	d := a.s.Draft.clone()
	d.Close()
	var got []string
	for _, q := range d.OpenQuestions {
		got = append(got, q.Slot)
	}
	want := []string{"goals:P1", "trigger:J1", "decisions:J1", "failures:J1", "success:J1"}
	if !slices.Equal(got, want) {
		t.Errorf("open questions at Done are about %v; want %v", got, want)
	}
	doc := d.Markdown()
	if !strings.Contains(doc, "## Open questions\n\n- What does Operator want to achieve") || !strings.Contains(doc, "- J1 (Review a PR): what starts this journey?") {
		t.Errorf("the document lacks its open questions:\n%s", doc)
	}

	// Answered later, a slot drops its open question.
	if err := d.Fill(Slot{Kind: KindTrigger, Journey: "J1"}, "A review is requested"); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(d.OpenQuestions, func(q OpenQuestion) bool { return q.Slot == "trigger:J1" }) {
		t.Error("the answered trigger is still an open question")
	}

	// Back undoes a Don't know, and its open question.
	b := newAsker(t)
	b.answer(OptionDontKnow)
	b.reply(form.ActionBack, "")
	if len(b.s.Draft.OpenQuestions) != 0 || b.s.Slot.Key() != "personas" {
		t.Errorf("after Back, open questions %+v and the question %s; want none, and personas asked again", b.s.Draft.OpenQuestions, b.s.Slot.Key())
	}
}

// J9.3: each journey's flowchart goes from its trigger through its steps to
// its success, with a branch for each failure; text that Mermaid or a
// Markdown table would read as syntax is written as text.
func TestRenderMermaid(t *testing.T) {
	t.Parallel()
	trigger, success := `A "release" is <due>`, "Users see v1 #1"
	persona := "P1"
	d := New()
	d.Personas = []Persona{{ID: "P1", Name: "Operator"}}
	d.Journeys = []Journey{{ID: "J1", Title: "Ship", Persona: &persona, Trigger: &trigger, Success: &success,
		Steps:     []Step{{"J1.1", "Run `make` | tee"}, {"J1.2", "Tag"}},
		Decisions: []string{"Release now or wait?"}, Failures: []string{"CI is red"}, NextStep: 3}}
	d.NextPersona, d.NextJourney = 2, 2

	want := `flowchart TD
  J1_start(["A #quot;release#quot; is #lt;due#gt;"])
  J1_1["J1.1 Run #96;make#96; | tee"]
  J1_2["J1.2 Tag"]
  J1_dec1{"Release now or wait?"}
  J1_fail1{{"CI is red"}}
  J1_end(["Users see v1 #35;1"])
  J1_start --> J1_1
  J1_1 --> J1_2
  J1_2 --> J1_dec1
  J1_2 --> J1_fail1
  J1_2 --> J1_end
`
	if got := d.Journeys[0].Mermaid(); got != want {
		t.Errorf("flowchart:\n%s\nwant\n%s", got, want)
	}
	doc := d.Markdown()
	for _, part := range []string{
		"# User journeys\n\n" + Generated,
		"- **P1 Operator**\n",
		"## J1 — Ship\n\n- **Persona:** P1 Operator\n- **Trigger:** A \"release\" is <due>\n- **Success:** Users see v1 #1\n",
		"| J1.1 | Run `make` \\| tee |\n| J1.2 | Tag |\n",
		"**What can go wrong:**\n\n- CI is red\n",
		"**Decisions:**\n\n- Release now or wait?\n",
		"```mermaid\n" + want + "```\n",
		"## Open questions\n\nNone.\n",
	} {
		if !strings.Contains(doc, part) {
			t.Errorf("the document lacks %q:\n%s", part, doc)
		}
	}

	g := d.Graph()
	var kinds []string
	for _, n := range g.Nodes {
		kinds = append(kinds, n.Kind)
	}
	if want := []string{NodePersona, NodeJourney, NodeTrigger, NodeStep, NodeStep, NodeDecision, NodeFailure, NodeSuccess}; !slices.Equal(kinds, want) ||
		g.Nodes[1].Label != "J1 Ship" || g.Nodes[3].Step != "J1.1" || !slices.Contains(g.Edges, Edge{From: "P1", To: "J1"}) || !slices.Contains(g.Edges, Edge{From: "J1", To: "J1_start"}) {
		t.Errorf("graph = %+v; want the persona leading to its journey, then the journey's own graph", g)
	}
	// A journey with nothing yet still starts and ends.
	empty := Journey{ID: "J2b", Title: "Later"}
	if got := empty.Mermaid(); got != "flowchart TD\n  J2b_start([\"Start\"])\n  J2b_end([\"Done\"])\n  J2b_start --> J2b_end\n" {
		t.Errorf("an empty journey's flowchart:\n%s", got)
	}
}

// J9.3: every answer that fills the draft shows in the graph, whichever slot
// it answers: a persona's name and description, a goal's title, a journey's
// trigger, steps, decisions, failures and success, and a persona added at
// the end.
func TestGraphShowsEveryAnswer(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	shows := func(text string) {
		t.Helper()
		for _, n := range a.s.Draft.Graph().Nodes {
			if strings.Contains(n.Label, text) {
				return
			}
		}
		t.Errorf("the graph doesn't show %q after it was answered: %+v", text, a.s.Draft.Graph())
	}
	for _, step := range []struct{ kind, answer, shown string }{
		{KindPersonas, "Operator: runs the factory", "P1 Operator: runs the factory"},
		{KindGoals, "Ship a release", "J1 Ship a release"},
		{KindTrigger, "A tag is due", "A tag is due"},
		{KindSteps, "Build\nTag", "J1.2 Tag"},
		{KindDecisions, "Release now or wait?", "Release now or wait?"},
		{KindFailures, "CI is red", "CI is red"},
		{KindSuccess, "Users see the release", "Users see the release"},
		{KindMore, "Reviewer: checks the release", "P2 Reviewer: checks the release"},
	} {
		if a.s.Slot.Kind != step.kind {
			t.Fatalf("asked %s; want %s", a.s.Slot.Key(), step.kind)
		}
		a.answer(step.answer)
		shows(step.shown)
	}
}

// R2-4 (J9.4): a persona added at the last question fills the personas slot
// too, so the open question left by "Don't know" there goes.
func TestPersonaAddedLaterClosesItsQuestion(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	if got := a.answer(OptionDontKnow); got.Kind != KindMore {
		t.Fatalf("after Don't know to the personas, the question is %s; want more", got.Key())
	}
	a.answer("Operator: runs the factory")
	for _, q := range a.s.Draft.OpenQuestions {
		if q.Slot == "personas" {
			t.Errorf("open questions = %+v; want the personas question gone, as Operator was added", a.s.Draft.OpenQuestions)
		}
	}
	if len(a.s.Draft.Personas) != 1 {
		t.Errorf("personas = %+v; want Operator", a.s.Draft.Personas)
	}
}

// R3-1: the retired IDs a document lists are read back, text that is no ID
// left out, and a retired step of a journey that is gone retires it too.
func TestRetiredIn(t *testing.T) {
	t.Parallel()
	doc := "# User journeys\n\n" + retiredLine + "P2, J1b, J3.2, J4.1, see notes, J0.\n"
	if got := RetiredIn(doc); !slices.Equal(got, []string{"P2", "J1b", "J3.2", "J4.1"}) {
		t.Errorf("RetiredIn = %v; want P2, J1b, J3.2 and J4.1", got)
	}
	d := New()
	d.retire(RetiredIn(doc))
	if !slices.Contains(d.Retired, "J3") || !slices.Contains(d.Retired, "J4") || d.NextJourney != 5 || d.NextPersona != 3 {
		t.Errorf("retired %v, next journey %d and persona %d; want J3 and J4 retired with their steps, then J5 and P3", d.Retired, d.NextJourney, d.NextPersona)
	}
	if err := d.Check(); err != nil {
		t.Errorf("the draft with the document's retired IDs: %v", err)
	}
}

// R4-1 (J9.1): an answer that reads like the retired-IDs line, in a
// decision, a failure or an open question, is content: the conversion
// reads the list only from the document's header, so J1 stays active and
// the conversion is accepted, while the header's own line is still read.
func TestRetiredInReadsOnlyTheHeader(t *testing.T) {
	t.Parallel()
	lookalike := "**Retired IDs:** J1."
	persona := "P1"
	d := New()
	d.Personas = []Persona{{ID: "P1", Name: "Operator"}}
	d.Journeys = []Journey{{ID: "J1", Title: "Install", Persona: &persona, Steps: []Step{{"J1.1", "Build"}},
		Decisions: []string{lookalike}, Failures: []string{lookalike}, NextStep: 2}}
	d.OpenQuestions = []OpenQuestion{{Slot: "", Text: lookalike}}
	d.NextPersona, d.NextJourney = 2, 2
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	doc := d.Markdown()
	if got := RetiredIn(doc); len(got) != 0 {
		t.Fatalf("RetiredIn = %v; want none: the lookalike lines are answers, not the header's list", got)
	}
	if _, err := Converted(d.Personas, d.Journeys, []string{lookalike}, RetiredIn(doc)); err != nil {
		t.Errorf("converting the document with J1 active: %v; want it accepted", err)
	}
	d.Retired, d.NextJourney = []string{"J2"}, 3
	if got := RetiredIn(d.Markdown()); !slices.Equal(got, []string{"J2"}) {
		t.Errorf("RetiredIn with a header line = %v; want only J2", got)
	}
}

// #192: a list question takes several entries, one per line, as the form
// sends the suggestions the operator picks: three picked goals are three
// journeys, and the same holds for personas, steps, decisions and what can
// go wrong.
func TestSeveralEntriesPerList(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	if !a.s.Slot.IsList() {
		t.Fatal("the personas question is not a list")
	}
	a.answer("Owner: lends things\nBorrower: borrows them\nAuditor")
	a.answer("Lend an item\nTake an item back\nList the loans")
	a.reply(form.ActionSkip, "") // goals:P2
	a.reply(form.ActionSkip, "") // goals:P3
	for kind, list := range map[string]bool{KindPersonas: true, KindMore: true, KindGoals: true, KindSteps: true, KindDecisions: true,
		KindFailures: true, KindReview: true, KindTrigger: false, KindSuccess: false, KindConvert: false, KindUnclear: false} {
		if got := (Slot{Kind: kind}).IsList(); got != list {
			t.Errorf("a %s question takes a list: %v; want %v", kind, got, list)
		}
	}
	a.answer("A friend asks")
	a.answer("Pick the item\nName the borrower\nSave the loan")
	a.answer("Lend it?\nFor how long?\nTo whom?")
	a.answer("The item is out\nNo name\nThe disk is full")
	d := a.s.Draft
	if len(d.Personas) != 3 || len(d.Journeys) != 3 {
		t.Fatalf("personas %+v, journeys %+v; want three of each", d.Personas, d.Journeys)
	}
	j := d.Journeys[0]
	if len(j.Steps) != 3 || len(j.Decisions) != 3 || len(j.Failures) != 3 {
		t.Errorf("J1 = %+v; want three steps, decisions and failures", j)
	}
}

// #192 (J9.2): "anyone else?" answered no, in any case or words, or with
// No, that's all, adds no persona: the review comes next. The personas
// question answered no stays open, with no persona. An answer that may be a
// "no" but says more is asked about before it is a persona.
func TestNoAddsNoPersona(t *testing.T) {
	t.Parallel()
	for _, no := range []string{"NO", "no", "none", "Nobody.", OptionNoMore, "no, that’s all", "Nothing else"} {
		a := newAsker(t)
		a.answer("Owner")
		a.reply(form.ActionSkip, "")
		if a.s.Slot.Kind != KindMore {
			t.Fatalf("the question after the goals is %s; want more", a.s.Slot.Key())
		}
		if got := a.answer(no); got.Kind != KindReview || len(a.s.Draft.Personas) != 1 {
			t.Errorf("%q to anyone else: next %s, personas %+v; want the review and Owner alone", no, got.Key(), a.s.Draft.Personas)
		}
	}

	a := newAsker(t)
	if got := a.answer("None"); got.Kind != KindMore || len(a.s.Draft.Personas) != 0 ||
		!slices.ContainsFunc(a.s.Draft.OpenQuestions, func(q OpenQuestion) bool { return q.Slot == "personas" }) {
		t.Errorf("None to who uses it: next %s, personas %+v; want none, and the question left open", got.Key(), a.s.Draft.Personas)
	}

	// Unclear: asked first, then added, not added, or answered again.
	for _, tc := range []struct{ reply, want string }{{OptionDontAdd, ""}, {"no", ""}, {OptionAdd, "No one else, just me"}, {"Maintainer: keeps it running", "Maintainer"}} {
		a := newAsker(t)
		a.answer("Owner")
		a.reply(form.ActionSkip, "")
		if got := a.answer("No one else, just me"); got.Kind != KindUnclear || len(a.s.Draft.Personas) != 1 {
			t.Fatalf("an unclear answer: next %s, personas %+v; want it asked about first", got.Key(), a.s.Draft.Personas)
		}
		if q := a.s.Question(); !strings.Contains(q, `"No one else, just me"`) {
			t.Errorf("the unclear question %q doesn't quote the answer", q)
		}
		a.answer(tc.reply)
		names := []string{}
		for _, p := range a.s.Draft.Personas[1:] {
			names = append(names, p.Name)
		}
		if want := slices.DeleteFunc([]string{tc.want}, func(s string) bool { return s == "" }); !slices.Equal(names, want) {
			t.Errorf("%q to the unclear question: added %v; want %v", tc.reply, names, want)
		}
	}

	// Back from the unclear question asks anyone else again.
	b := newAsker(t)
	b.answer("Owner")
	b.reply(form.ActionSkip, "")
	if got := b.answer("No one else, just me"); got.Kind != KindUnclear || b.s.Pending == nil {
		t.Fatalf("an unclear answer: next %s, pending %+v; want the unclear question", got.Key(), b.s.Pending)
	}
	if got := b.reply(form.ActionBack, ""); got.Kind != KindMore || b.s.Pending != nil {
		t.Errorf("Back from the unclear question asks %s, pending %+v; want more again, nothing held", got.Key(), b.s.Pending)
	}
}

// #192: the answers of a test project's run that made a persona "NO" (onboarding
// run 20261224-113355-591682, question 15) make none now: NO goes to the
// review, and Done there finishes with the two personas.
func TestReplayOnboardingAnswers(t *testing.T) {
	t.Parallel()
	answers := []string{
		"Owner: lends their things to others and uses lendtrack on their own computer to remember what they lent, and to whom",
		"Add an item they own so they can keep track of it",
		"They are about to lend something that isn't in lendtrack yet",
		"Run `python3 -m lendtrack add \"<item name>\" --category <category>`, and lendtrack prints the new item's number",
		"Which name to give the item, so they recognise it later in the list",
		"They give an empty or blank name, and lendtrack refuses with \"an item needs a name\"",
		"lendtrack prints \"added <number>\", and the item shows in `python3 -m lendtrack list` with its name and category, marked \"at home\"",
		"Contributor: changes lendtrack's code and runs its tests locally with `python3 -m unittest discover -s tests`",
		"Check that the tests pass locally before and after changing the code",
		"They are about to change lendtrack's code and want to know the tests pass before they start",
		"Run `python3 -m unittest discover -s tests` from the repository's root, and see every test pass",
		"Whether a failing test after their change means their code is wrong or the test needs updating",
		"Their Python is older than 3.9, which lendtrack needs, so the tests fail or don't run",
		"`python3 -m unittest discover -s tests` ends with \"OK\", both before and after their change, with no test failing or erroring",
		"NO",
		"Done",
	}
	a := newAsker(t)
	var asked []string
	for _, text := range answers {
		asked = append(asked, a.s.Slot.Key())
		a.answer(text)
	}
	if asked[14] != "more" || asked[15] != "review" {
		t.Errorf("questions 15 and 16 are about %s and %s; want more, then the review", asked[14], asked[15])
	}
	if !a.s.Done {
		t.Fatal("Done at the review did not finish")
	}
	for _, p := range a.s.Draft.Personas {
		if strings.EqualFold(p.Name, "no") {
			t.Errorf("the replay made a persona %+v", p)
		}
	}
	if n := len(a.s.Draft.Personas); n != 2 {
		t.Errorf("%d personas; want Owner and Contributor", n)
	}
}

// #192 (J9.5): a persona added by mistake is removed in the box, with its
// journeys and their steps; its IDs are never given again, and Back brings
// it back. A step, a decision and the trigger can be removed too, and a
// slot left empty is asked again. An unknown ID changes nothing, and says so.
func TestRemoveFromTheDraft(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.answer("Owner")
	a.answer("Lend")
	a.answer("A friend asks")
	a.answer("Pick\nSave")
	a.answer("Lend it?\nFor how long?")
	a.reply(form.ActionSkip, "") // failures
	a.reply(form.ActionSkip, "") // success
	a.answer(OptionAdd)          // at more: a persona "Add it"
	if a.s.Draft.Personas[1].ID != "P2" || a.s.Slot.Key() != "goals:P2" {
		t.Fatalf("personas %+v, asked %s", a.s.Draft.Personas, a.s.Slot.Key())
	}
	a.answer("Borrow")
	ids := []string{}
	for _, it := range a.s.Draft.Items() {
		ids = append(ids, it.ID)
	}
	if want := []string{"P1", "P2", "J1", "J1.trigger", "J1.1", "J1.2", "J1.d1", "J1.d2", "J2"}; !slices.Equal(ids, want) {
		t.Errorf("removable %v; want %v", ids, want)
	}

	if got := a.reply(form.ActionRemove, "P2"); got.Kind == KindTrigger && got.Journey == "J2" {
		t.Errorf("after P2 is removed, its journey J2 is asked about")
	}
	d := a.s.Draft
	if len(d.Personas) != 1 || len(d.Journeys) != 1 || !slices.Contains(d.Retired, "P2") || !slices.Contains(d.Retired, "J2") {
		t.Fatalf("after removing P2: personas %+v, journeys %d, retired %v; want P2 and J2 gone and retired", d.Personas, len(d.Journeys), d.Retired)
	}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	// Back brings P2 and J2 back, unretired: the same items, not reused IDs.
	a.reply(form.ActionBack, "")
	if d := a.s.Draft; len(d.Personas) != 2 || slices.Contains(d.Retired, "P2") || d.Check() != nil {
		t.Fatalf("after Back: personas %+v, retired %v (%v); want P2 back", d.Personas, d.Retired, d.Check())
	}
	a.reply(form.ActionRemove, "P2")
	a.reply(form.ActionRemove, "J1.1")
	a.reply(form.ActionRemove, "J1.d1")
	if got := a.reply(form.ActionRemove, "J1.trigger"); got.Key() != "trigger:J1" {
		t.Errorf("after the trigger is removed, the question is %s; want it asked again", got.Key())
	}
	j := a.s.Draft.Journeys[0]
	if len(j.Steps) != 1 || j.Steps[0].ID != "J1.2" || !slices.Equal(j.Decisions, []string{"For how long?"}) || j.Trigger != nil {
		t.Errorf("J1 = %+v; want J1.2 and the second decision left, and no trigger", j)
	}
	a.answer("A neighbour asks")
	if got := a.reply(form.ActionRemove, "P9"); a.s.Notice == "" || got.Kind != KindMore {
		t.Errorf("removing P9: notice %q, next %s; want a notice and the same question", a.s.Notice, got.Key())
	}
	a.answer("Borrower")
	if id := a.s.Draft.Personas[1].ID; id != "P3" {
		t.Errorf("the persona after P2 was removed is %s; want P3, as P2 is never given again", id)
	}
}

// #192 (J9.5): Done asks the review first: it lists each persona with its
// journeys, a persona with no journey and what no journey covers. A goal
// named for a persona adds a journey, whose questions follow; a line that
// names no persona adds nothing, and says so. Done at the review finishes,
// with what no journey covers among the open questions.
func TestReviewBeforeFinishing(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.answer("Owner\nHelper")
	a.answer("Add an item")
	a.reply(form.ActionSkip, "") // goals:P2
	if got := a.answer(OptionDone); got.Kind != KindReview {
		t.Fatalf("Done asks %s; want the review", got.Key())
	}
	a.s.Uncovered = []string{"lending an item", "returning an item"}
	told := a.s.Told()
	for _, part := range []string{"- P1 Owner: J1 Add an item", "- P2 Helper: none", "P2 Helper has no journey", "No journey covers: lending an item.", "No journey covers: returning an item."} {
		if !strings.Contains(told, part) {
			t.Errorf("the review lacks %q:\n%s", part, told)
		}
	}
	if got := a.answer("Lend an item"); got.Kind != KindReview || !strings.Contains(a.s.Notice, `"Lend an item"`) || len(a.s.Draft.Journeys) != 1 {
		t.Errorf("a goal with no persona: next %s, notice %q; want nothing added, the review again, and why", got.Key(), a.s.Notice)
	}
	if !strings.Contains(a.s.Told(), "Your last answer changed nothing") {
		t.Errorf("the next question doesn't say why: %q", a.s.Told())
	}
	if got := a.answer("owner: Lend an item\nP2: Take it back"); got.Key() != "trigger:J1" && got.Key() != "trigger:J2" {
		t.Errorf("after adding goals at the review, the question is %s; want a journey's trigger", got.Key())
	}
	titles := []string{}
	for _, j := range a.s.Draft.Journeys {
		titles = append(titles, *j.Persona+" "+j.Title)
	}
	if want := []string{"P1 Add an item", "P1 Lend an item", "P2 Take it back"}; !slices.Equal(titles, want) {
		t.Errorf("journeys %v; want %v", titles, want)
	}
	a.answer(OptionDone)
	a.s.Uncovered = []string{"returning an item"}
	a.answer(OptionDone)
	if !a.s.Done {
		t.Fatal("Done at the review did not finish")
	}
	d := a.s.Draft.clone()
	d.Close()
	if doc := d.Markdown(); !strings.Contains(doc, "- "+CoveragePrefix+"returning an item\n") || strings.Contains(doc, "lending an item") {
		t.Errorf("the document's open questions lack what no journey covers, or keep an earlier review's:\n%s", doc)
	}
	read := ReadDocument([]byte(d.Markdown()), nil)
	if !slices.Equal(read.NotCovered, []string{"returning an item"}) || len(read.OpenQuestions) == 0 || slices.ContainsFunc(read.OpenQuestions, func(q string) bool { return strings.HasPrefix(q, CoveragePrefix) }) {
		t.Errorf("read back: open %v, not covered %v", read.OpenQuestions, read.NotCovered)
	}

	// With one persona, a line that names none is its goal: an answer that
	// may be a "no" is asked about first (J9.2).
	one := newAsker(t)
	one.answer("Owner")
	one.answer("Add an item")
	one.answer(OptionDone)
	if got := one.answer("No thanks"); got.Kind != KindUnclear || len(one.s.Draft.Journeys) != 1 {
		t.Fatalf("No thanks at the review: next %s, journeys %d; want it asked about, and no journey added", got.Key(), len(one.s.Draft.Journeys))
	}
	if got := one.answer(OptionDontAdd); got.Kind != KindReview || len(one.s.Draft.Journeys) != 1 {
		t.Errorf("Don't add it: next %s, journeys %d; want the review again, and no journey added", got.Key(), len(one.s.Draft.Journeys))
	}
	// A persona ID the draft doesn't hold, or a persona with no goal, is
	// never the one persona's goal.
	for _, line := range []string{"p2: Take it back", "P2:", "p1:", "Owner: "} {
		if got := one.answer(line); got.Kind != KindReview || len(one.s.Draft.Journeys) != 1 || !strings.Contains(one.s.Notice, strconv.Quote(strings.TrimSpace(line))) {
			t.Errorf("%q with only P1: next %s, journeys %d, notice %q; want the review again, nothing added, and why", line, got.Key(), len(one.s.Draft.Journeys), one.s.Notice)
		}
	}
	one.answer("No thanks")
	one.answer(OptionAdd)
	if j := one.s.Draft.Journeys; len(j) != 2 || j[1].Title != "No thanks" || one.s.Reviewing {
		t.Errorf("Add it: journeys %+v, reviewing %v; want journey No thanks added, and its questions next", j, one.s.Reviewing)
	}

	// Remove at the review asks the review again; the question it empties
	// is left open at Done. Skip at the review goes back to the questions,
	// and Skip at the unclear question adds nothing.
	rm := newAsker(t)
	rm.answer("Owner")
	rm.answer("Add an item")
	rm.answer("A friend asks")
	rm.answer(OptionDone)
	if got := rm.reply(form.ActionRemove, "J1.trigger"); got.Kind != KindReview || rm.s.Draft.Journeys[0].Trigger != nil {
		t.Errorf("Remove J1.trigger at the review: next %s, trigger %v; want the review again, and no trigger", got.Key(), rm.s.Draft.Journeys[0].Trigger)
	}
	if got := rm.reply(form.ActionSkip, ""); got.Kind == KindReview || got.Kind == KindUnclear || len(rm.s.Draft.Journeys) != 1 {
		t.Errorf("Skip at the review: next %s, journeys %d; want the questions again, and no journey added", got.Key(), len(rm.s.Draft.Journeys))
	}
	rm.answer(OptionDone)
	if got := rm.answer("No thanks"); got.Kind != KindUnclear {
		t.Fatalf("No thanks at the review: next %s; want the unclear question", got.Key())
	}
	if got := rm.reply(form.ActionSkip, ""); got.Kind != KindReview || rm.s.Pending != nil || len(rm.s.Draft.Journeys) != 1 {
		t.Errorf("Skip at the unclear question: next %s, pending %+v, journeys %d; want the review, nothing held or added", got.Key(), rm.s.Pending, len(rm.s.Draft.Journeys))
	}
	rm.answer(OptionDone)
	d2 := rm.s.Draft.clone()
	d2.Close()
	if !rm.s.Done || !slices.ContainsFunc(d2.OpenQuestions, func(q OpenQuestion) bool { return q.Slot == "trigger:J1" }) {
		t.Errorf("Done after removing J1.trigger: done %v, open %+v; want trigger:J1 open", rm.s.Done, d2.OpenQuestions)
	}

	// Don't know at the review adds no journey: it finishes as Done does,
	// what no journey covers left open (J9.4).
	dk := newAsker(t)
	dk.answer("Owner")
	dk.answer("Add an item")
	dk.answer(OptionDone)
	dk.s.Uncovered = []string{"lending an item"}
	dk.answer("don't know")
	if len(dk.s.Draft.Journeys) != 1 || !dk.s.Done || !slices.ContainsFunc(dk.s.Draft.OpenQuestions, func(q OpenQuestion) bool { return q.Text == CoveragePrefix+"lending an item" }) {
		t.Errorf("Don't know at the review: journeys %d, done %v, open %+v; want no journey added, finished, and lending an item open", len(dk.s.Draft.Journeys), dk.s.Done, dk.s.Draft.OpenQuestions)
	}
}
