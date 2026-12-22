package journeys

import (
	"fmt"
	"strings"
)

// Generated is the line a written journeys document starts its body with:
// the document is journeys.json's rendering, and a hand edit is found when
// the next run renders it again.
const Generated = "<!-- Written by ProdCaptain's journey builder from journeys.json beside it. Change it with the journey builder: an edit here stops its next run until the edit moves to journeys.json. -->"

// Markdown is the journeys document: the personas, a section per journey with
// its steps and a Mermaid flowchart, then the open questions.
func (d *Draft) Markdown() string {
	var b strings.Builder
	b.WriteString("# User journeys\n\n" + Generated + "\n\n")
	b.WriteString("- **IDs.** A journey is `J<n>` and a step `J<n>.<m>`. An ID is never reused, even after its journey or step is removed.\n")
	if len(d.Retired) > 0 {
		b.WriteString("- **Retired IDs:** " + strings.Join(d.Retired, ", ") + ".\n")
	}
	b.WriteString("\n## Personas\n\n")
	if len(d.Personas) == 0 {
		b.WriteString("None yet.\n")
	}
	for _, p := range d.Personas {
		fmt.Fprintf(&b, "- **%s %s**", p.ID, inline(p.Name))
		if p.Description != nil {
			b.WriteString(" — " + inline(*p.Description))
		}
		b.WriteString("\n")
	}
	for _, j := range d.Journeys {
		fmt.Fprintf(&b, "\n## %s — %s\n\n", j.ID, inline(j.Title))
		persona := "—"
		if j.Persona != nil {
			persona = *j.Persona + " " + inline(d.personaName(*j.Persona))
		}
		fmt.Fprintf(&b, "- **Persona:** %s\n- **Trigger:** %s\n- **Success:** %s\n", persona, orDash(j.Trigger), orDash(j.Success))
		b.WriteString("\n| ID | Step |\n| --- | --- |\n")
		for _, s := range j.Steps {
			fmt.Fprintf(&b, "| %s | %s |\n", s.ID, cell(s.Text))
		}
		if len(j.Steps) == 0 {
			b.WriteString("| — | No steps yet. |\n")
		}
		for _, part := range []struct {
			title string
			items []string
		}{{"Decisions", j.Decisions}, {"What can go wrong", j.Failures}} {
			fmt.Fprintf(&b, "\n**%s:**\n\n", part.title)
			for _, item := range part.items {
				b.WriteString("- " + inline(item) + "\n")
			}
			if len(part.items) == 0 {
				b.WriteString("- None recorded.\n")
			}
		}
		b.WriteString("\n```mermaid\n" + j.Mermaid() + "```\n")
	}
	b.WriteString("\n## Open questions\n\n")
	for _, q := range d.OpenQuestions {
		b.WriteString("- " + inline(q.Text) + "\n")
	}
	if len(d.OpenQuestions) == 0 {
		b.WriteString("None.\n")
	}
	return b.String()
}

func orDash(s *string) string {
	if s == nil {
		return "—"
	}
	return inline(*s)
}

// inline is text on one line.
func inline(text string) string { return strings.Join(strings.Fields(text), " ") }

// cell is text in a Markdown table cell.
func cell(text string) string { return strings.ReplaceAll(inline(text), "|", `\|`) }

// Mermaid is the journey's flowchart: from its trigger, through its steps in
// order, to its success; each decision and each failure branches off the
// last step.
func (j Journey) Mermaid() string {
	g := j.Graph()
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	for _, n := range g.Nodes {
		open, end := `["`, `"]`
		if n.Kind == NodeTrigger || n.Kind == NodeSuccess {
			open, end = `(["`, `"])`
		} else if n.Kind == NodeFailure {
			open, end = `{{"`, `"}}`
		} else if n.Kind == NodeDecision {
			open, end = `{"`, `"}`
		}
		fmt.Fprintf(&b, "  %s%s%s%s\n", n.ID, open, label(n.Label), end)
	}
	for _, e := range g.Edges {
		fmt.Fprintf(&b, "  %s --> %s\n", e.From, e.To)
	}
	return b.String()
}

// label is text in a quoted Mermaid label: each character Mermaid reads in
// one is written as its entity, so no text can end the label.
func label(text string) string {
	return strings.NewReplacer(`"`, "#quot;", "<", "#lt;", ">", "#gt;", "`", "#96;", "#", "#35;").Replace(inline(text))
}

// The kinds of a graph node.
const (
	NodePersona  = "persona"
	NodeJourney  = "journey"
	NodeTrigger  = "trigger"
	NodeStep     = "step"
	NodeDecision = "decision"
	NodeFailure  = "failure"
	NodeSuccess  = "success"
)

// Graph is the graph view model of the draft or of one journey (J9.3).
type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

// Node is one node of the graph: a Mermaid-safe ID, what it is and its
// text. Journey is the journey it belongs to, Step the step's ID and Persona
// the persona's.
type Node struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Journey string `json:"journey"`
	Step    string `json:"step,omitempty"`
	Persona string `json:"persona,omitempty"`
}

// Edge leads from one node to the next.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Graph is the journey's graph: its trigger, steps and success in order, and
// a decision node for each decision and a failure node for each thing that
// can go wrong.
func (j Journey) Graph() Graph {
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	base := strings.ReplaceAll(j.ID, ".", "_")
	trigger := "Start"
	if j.Trigger != nil {
		trigger = *j.Trigger
	}
	g.Nodes = append(g.Nodes, Node{ID: base + "_start", Kind: NodeTrigger, Label: trigger, Journey: j.ID})
	last := base + "_start"
	for _, s := range j.Steps {
		id := strings.ReplaceAll(s.ID, ".", "_")
		g.Nodes = append(g.Nodes, Node{ID: id, Kind: NodeStep, Label: s.ID + " " + s.Text, Journey: j.ID, Step: s.ID})
		g.Edges = append(g.Edges, Edge{From: last, To: id})
		last = id
	}
	for i, text := range j.Decisions {
		id := fmt.Sprintf("%s_dec%d", base, i+1)
		g.Nodes = append(g.Nodes, Node{ID: id, Kind: NodeDecision, Label: text, Journey: j.ID})
		g.Edges = append(g.Edges, Edge{From: last, To: id})
	}
	for i, f := range j.Failures {
		id := fmt.Sprintf("%s_fail%d", base, i+1)
		g.Nodes = append(g.Nodes, Node{ID: id, Kind: NodeFailure, Label: f, Journey: j.ID})
		g.Edges = append(g.Edges, Edge{From: last, To: id})
	}
	success := "Done"
	if j.Success != nil {
		success = *j.Success
	}
	g.Nodes = append(g.Nodes, Node{ID: base + "_end", Kind: NodeSuccess, Label: success, Journey: j.ID})
	g.Edges = append(g.Edges, Edge{From: last, To: base + "_end"})
	return g
}

// Graph is the draft's graph: a node for each persona, with its name and
// description, leading to a node for each of its journeys, with the
// journey's ID and title (its goal), which leads to the journey's own graph.
// Every answer that fills the draft shows in it (J9.3).
func (d *Draft) Graph() Graph {
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	for _, p := range d.Personas {
		text := p.ID + " " + p.Name
		if p.Description != nil {
			text += ": " + *p.Description
		}
		g.Nodes = append(g.Nodes, Node{ID: p.ID, Kind: NodePersona, Label: text, Persona: p.ID})
	}
	for _, j := range d.Journeys {
		id := strings.ReplaceAll(j.ID, ".", "_")
		node := Node{ID: id, Kind: NodeJourney, Label: j.ID + " " + j.Title, Journey: j.ID}
		if j.Persona != nil {
			node.Persona = *j.Persona
			g.Edges = append(g.Edges, Edge{From: *j.Persona, To: id})
		}
		g.Nodes = append(g.Nodes, node)
		g.Edges = append(g.Edges, Edge{From: id, To: id + "_start"})
		one := j.Graph()
		g.Nodes, g.Edges = append(g.Nodes, one.Nodes...), append(g.Edges, one.Edges...)
	}
	return g
}
