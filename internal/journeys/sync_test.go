package journeys

import (
	"slices"
	"strings"
	"testing"
)

// synced is a draft as the journey builder writes it: a persona, J1 with
// three steps, a decision and a failure, J2 with one step, J1.4 retired, and
// an open question about J2's trigger.
func synced() Draft {
	trigger, success, persona := "A release is due", "Users see v1", "P1"
	d := New()
	desc := "runs the factory"
	d.Personas = []Persona{{ID: "P1", Name: "Operator", Description: &desc}}
	d.Journeys = []Journey{
		{ID: "J1", Title: "Ship", Persona: &persona, Trigger: &trigger, Success: &success,
			Steps:     []Step{{"J1.1", "Build"}, {"J1.2", "Tag"}, {"J1.3", "Publish"}},
			Decisions: []string{"Release now or wait?"}, Failures: []string{"CI is red"}, NextStep: 5},
		{ID: "J2", Title: "Roll back", Persona: &persona, Steps: []Step{{"J2.1", "Revert"}}, Decisions: []string{}, Failures: []string{}, NextStep: 2},
	}
	d.NextPersona, d.NextJourney, d.Retired = 2, 3, []string{"J1.4"}
	d.OpenQuestions = []OpenQuestion{{Slot: "trigger:J2", Text: "J2 (Roll back): what starts it?"}}
	return d
}

// #248: a journeys document a design run changed in the builder's layout
// reads back into journeys.json, every ID kept and each removed one retired,
// with its flowcharts and retired IDs line drawn again, so the document is
// exactly the draft's rendering. A document already in step reads back as
// itself.
func TestSyncedFollowsTheDocument(t *testing.T) {
	t.Parallel()
	prev := synced()
	text := prev.Markdown()
	if d, rendered, err := Synced(prev, text); err != nil || rendered != text || string(d.JSON()) != string(prev.JSON()) {
		t.Fatalf("a document in step: %v; want the draft unchanged and the same document", err)
	}

	// A step's text changes, J1.2 goes, a step and a journey are added, a
	// decision is added and J2's open question is answered. The flowcharts
	// are left as they were.
	doc := strings.Replace(text, "| J1.1 | Build |", "| J1.1 | Build the binaries |", 1)
	doc = strings.Replace(doc, "| J1.2 | Tag |\n", "", 1)
	doc = strings.Replace(doc, "| J1.3 | Publish |\n", "| J1.3 | Publish |\n| J1.5 | Announce |\n", 1)
	doc = strings.Replace(doc, "- Release now or wait?\n", "- Release now or wait?\n- Which channel?\n", 1)
	doc = strings.Replace(doc, "- **Trigger:** —", "- **Trigger:** A release breaks", 1)
	doc = strings.Replace(doc, "- J2 (Roll back): what starts it?\n", "None.\n", 1)
	doc = strings.Replace(doc, "\n## Open questions", "\n## J3 — Audit\n\n- **Persona:** P1 Operator\n- **Trigger:** —\n- **Success:** —\n\n| ID | Step |\n| --- | --- |\n| J3.1 | Read the log |\n\n**Decisions:**\n\n- None recorded.\n\n**What can go wrong:**\n\n- None recorded.\n\n## Open questions", 1)

	d, rendered, err := Synced(prev, doc)
	if err != nil {
		t.Fatalf("Synced: %v", err)
	}
	if rendered != d.Markdown() {
		t.Error("the document returned is not the draft's rendering")
	}
	j1 := d.journey("J1")
	if j1 == nil || !slices.Equal(keys2(j1.Steps), []string{"J1.1", "J1.3", "J1.5"}) || j1.Steps[0].Text != "Build the binaries" || j1.NextStep != 6 ||
		!slices.Equal(j1.Decisions, []string{"Release now or wait?", "Which channel?"}) || !slices.Equal(j1.Failures, []string{"CI is red"}) {
		t.Errorf("J1 = %+v; want its steps J1.1 (changed), J1.3 and J1.5, next step 6, and the new decision", j1)
	}
	if j2 := d.journey("J2"); j2 == nil || j2.Trigger == nil || *j2.Trigger != "A release breaks" || j2.Persona == nil || *j2.Persona != "P1" {
		t.Errorf("J2 = %+v; want its new trigger and its persona", j2)
	}
	if j3 := d.journey("J3"); j3 == nil || d.NextJourney != 4 || j3.NextStep != 2 || j3.Trigger != nil {
		t.Errorf("J3 = %+v, next journey %d; want the new journey, with no trigger, and the counters past it", j3, d.NextJourney)
	}
	if !slices.Equal(d.Retired, []string{"J1.4", "J1.2"}) || len(d.OpenQuestions) != 0 || len(d.Personas) != 1 || *d.Personas[0].Description != "runs the factory" {
		t.Errorf("retired %v, open questions %v, personas %+v; want J1.2 retired too, no open question and P1 kept", d.Retired, d.OpenQuestions, d.Personas)
	}
	for _, part := range []string{"- **Retired IDs:** J1.4, J1.2.", `J1_1["J1.1 Build the binaries"]`, `J1_5["J1.5 Announce"]`, "J3_1"} {
		if !strings.Contains(rendered, part) {
			t.Errorf("the document drawn again lacks %q:\n%s", part, rendered)
		}
	}
	if strings.Contains(rendered, `"J1.2 Tag"`) {
		t.Errorf("the flowchart still draws the removed step J1.2:\n%s", rendered)
	}
	// Read back again, the document drawn again gives the same draft.
	if again, same, err := Synced(prev, rendered); err != nil || same != rendered || string(again.JSON()) != string(d.JSON()) {
		t.Errorf("again: %v; want the same draft and document", err)
	}
	// The open question that stays keeps its slot.
	kept := strings.Replace(doc, "## Open questions\n\nNone.\n", "## Open questions\n\n- J2 (Roll back): what starts it?\n", 1)
	if d, _, err := Synced(prev, kept); err != nil || len(d.OpenQuestions) != 1 || d.OpenQuestions[0].Slot != "trigger:J2" {
		t.Errorf("an open question kept: %+v, %v; want its slot trigger:J2", d.OpenQuestions, err)
	}
}

// A change outside the builder's layout, or one that gives an ID again,
// can't be read back: the error names the line, or the ID.
func TestSyncedRefusesWhatTheLayoutCannotHold(t *testing.T) {
	t.Parallel()
	prev := synced()
	text := prev.Markdown()
	for _, tc := range []struct{ name, doc, says string }{
		{"a paragraph", strings.Replace(text, "**Decisions:**", "The release waits for CI.\n\n**Decisions:**", 1), `"The release waits for CI.", is not in the layout`},
		{"a column", strings.Replace(text, "| J1.1 | Build |", "| J1.1 | Build | It builds | must |", 1), `"| J1.1 | Build | It builds | must |", is not in the layout`},
		{"no header", strings.Replace(text, Generated+"\n", "", 1), "is not in the layout"},
		{"a retired ID", strings.Replace(text, "| J1.3 | Publish |", "| J1.3 | Publish |\n| J1.4 | Again |", 1), "the ID J1.4 is retired"},
		{"an ID twice", strings.Replace(text, "| J1.3 | Publish |", "| J1.3 | Publish |\n| J1.3 | Again |", 1), "the ID J1.3 is used twice"},
		{"cut short", text[:strings.Index(text, "\n## Open questions")], "the document ends where the layout the journey builder writes goes on"},
	} {
		if _, _, err := Synced(prev, tc.doc); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v; want an error saying %q", tc.name, err, tc.says)
		}
	}
}
