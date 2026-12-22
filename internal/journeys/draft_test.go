package journeys

import (
	"slices"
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
