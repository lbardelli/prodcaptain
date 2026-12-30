package journeys

import (
	"encoding/json"
	"strings"
	"testing"
)

// handWritten is a hand-written journeys document, as this repository's
// docs/journeys.md is: prose around step tables, with a decision and a
// failure in words, and no journeys.json.
const handWritten = `# Demo — User journeys

## How to read this document

| J0.1 | Not a journey's step | — | — | must |

## J1 — Configure a project

- **Trigger:** a new checkout. If it has no profile, decide whether to import one.
- What can go wrong: the profile is invalid.

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J1.1 | Create the profile | It exists | Refused when one exists \| or is invalid | must |
| J1.2 | Check the setup | It passes | — | should |
| J1.3 | Import the earlier profile | Imported | Only when an earlier profile names the checkout | must |

## J2 — No steps yet

Nothing here.

## Open questions

| J3.1 | Not a step either | — | — | must |
`

// A hand-written document draws each journey's steps in order, and nothing
// else: no trigger, decision, failure or success is inferred from its prose.
// Each step keeps its text, success condition, edge states and priority, by
// the table's column names; a dash is no value, and an escaped pipe stays in
// its cell.
func TestReadHandWrittenDocument(t *testing.T) {
	t.Parallel()
	d := ReadDocument([]byte(handWritten), nil)
	if d.Problem != "" || d.Structured {
		t.Fatalf("problem %q, structured %v; want a whole, hand-written read", d.Problem, d.Structured)
	}
	if len(d.Journeys) != 2 || d.Journeys[0].ID != "J1" || d.Journeys[1].ID != "J2" {
		t.Fatalf("journeys %+v; want J1 and J2 only", d.Journeys)
	}
	j := d.Journeys[0]
	want := []DocStep{
		{ID: "J1.1", Text: "Create the profile", Success: "It exists", EdgeStates: "Refused when one exists | or is invalid", Priority: "must"},
		{ID: "J1.2", Text: "Check the setup", Success: "It passes", Priority: "should"},
		{ID: "J1.3", Text: "Import the earlier profile", Success: "Imported", EdgeStates: "Only when an earlier profile names the checkout", Priority: "must"},
	}
	if got, exp := asJSON(t, j.Steps), asJSON(t, want); got != exp {
		t.Errorf("J1 steps %s; want %s", got, exp)
	}
	graph := Graph{
		Nodes: []Node{
			{ID: "J1_1", Kind: NodeStep, Label: "J1.1 Create the profile", Journey: "J1", Step: "J1.1"},
			{ID: "J1_2", Kind: NodeStep, Label: "J1.2 Check the setup", Journey: "J1", Step: "J1.2"},
			{ID: "J1_3", Kind: NodeStep, Label: "J1.3 Import the earlier profile", Journey: "J1", Step: "J1.3"},
		},
		Edges: []Edge{{From: "J1_1", To: "J1_2"}, {From: "J1_2", To: "J1_3"}},
	}
	if got, exp := asJSON(t, j.Graph), asJSON(t, graph); got != exp {
		t.Errorf("J1 graph %s; want its steps in order, and nothing else: %s", got, exp)
	}
	if empty := d.Journeys[1]; len(empty.Steps) != 0 || len(empty.Graph.Nodes) != 0 || empty.Graph.Edges == nil {
		t.Errorf("J2 %+v; want no steps and an empty graph", empty)
	}
}

// A table with no header row reads its second cell as the step and, with
// more cells, its last as the priority.
func TestReadDocumentWithoutHeader(t *testing.T) {
	t.Parallel()
	d := ReadDocument([]byte("## J1 — One\n\n| J1.1 | Do it | done | must |\n| J1.2 | Then this |\n"), nil)
	want := []DocStep{{ID: "J1.1", Text: "Do it", Priority: "must"}, {ID: "J1.2", Text: "Then this"}}
	if len(d.Journeys) != 1 || asJSON(t, d.Journeys[0].Steps) != asJSON(t, want) {
		t.Errorf("journeys %+v; want J1 with %+v", d.Journeys, want)
	}
}

// When journeys.json renders to exactly the document, each journey draws
// its structured graph: its trigger, steps, decisions, failures and success.
// Once the document is edited by hand, it draws only its steps again.
func TestReadStructuredDocument(t *testing.T) {
	t.Parallel()
	trigger, success, persona := "A release is due", "Users see v1", "P1"
	d := New()
	d.Personas = []Persona{{ID: "P1", Name: "Operator"}}
	d.Journeys = []Journey{{ID: "J1", Title: "Ship", Persona: &persona, Trigger: &trigger, Success: &success,
		Steps:     []Step{{"J1.1", "Build"}, {"J1.2", "Tag"}},
		Decisions: []string{"Release now or wait?"}, Failures: []string{"CI is red"}, NextStep: 3}}
	d.NextPersona, d.NextJourney = 2, 2
	text := d.Markdown()

	doc := ReadDocument([]byte(text), &d)
	if !doc.Structured || len(doc.Journeys) != 1 {
		t.Fatalf("structured %v, journeys %+v; want J1, structured", doc.Structured, doc.Journeys)
	}
	j := doc.Journeys[0]
	if got, exp := asJSON(t, j.Graph), asJSON(t, d.Journeys[0].Graph()); got != exp {
		t.Errorf("J1 graph %s; want the draft's %s", got, exp)
	}
	kinds := map[string]int{}
	for _, n := range j.Graph.Nodes {
		kinds[n.Kind]++
	}
	if kinds[NodeTrigger] != 1 || kinds[NodeStep] != 2 || kinds[NodeDecision] != 1 || kinds[NodeFailure] != 1 || kinds[NodeSuccess] != 1 {
		t.Errorf("J1 node kinds %v; want a trigger, two steps, a decision, a failure and a success", kinds)
	}
	if got := asJSON(t, j.Steps); got != asJSON(t, []DocStep{{ID: "J1.1", Text: "Build"}, {ID: "J1.2", Text: "Tag"}}) {
		t.Errorf("J1 steps %s; want both, with their text", got)
	}

	edited := ReadDocument([]byte(strings.Replace(text, "| J1.2 | Tag |", "| J1.2 | Tag it |", 1)), &d)
	if edited.Structured {
		t.Fatal("an edited document reads as journeys.json's rendering")
	}
	for _, n := range edited.Journeys[0].Graph.Nodes {
		if n.Kind != NodeStep {
			t.Errorf("node %+v in an edited document's graph; want its steps only", n)
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
