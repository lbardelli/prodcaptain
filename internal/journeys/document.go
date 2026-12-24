package journeys

import (
	"bufio"
	"bytes"
	"regexp"
	"strings"
)

// Document is a journeys document as the Journeys screen reads it (J9.6):
// each `## J<n> — <title>` section, with the steps of its table and the
// journey's graph. Problem says why the document was read only in part; the
// journeys before it are kept.
type Document struct {
	Journeys []DocJourney
	Problem  string
	// Structured is true when journeys.json renders to exactly the
	// document: the graphs then have the journeys' triggers, decisions,
	// failures and success.
	Structured bool
	// OpenQuestions are the items of its "## Open questions" section, but
	// those that say what no journey covers, which are NotCovered, without
	// their CoveragePrefix (#192).
	OpenQuestions []string
	NotCovered    []string
}

// DocJourney is one journey of the document.
type DocJourney struct {
	ID    string
	Title string
	Steps []DocStep
	Graph Graph
}

// DocStep is one row of a journey's step table: its ID, its text, and the
// success condition, edge states and priority, where the table has those
// columns.
type DocStep struct {
	ID         string
	Text       string
	Success    string
	EdgeStates string
	Priority   string
}

var (
	docHeading = regexp.MustCompile(`^## (J\d+[a-z]?) — (.+)$`)
	docRow     = regexp.MustCompile(`^\| *(J\d+[a-z]?\.\d+) *\|`)
	docHeader  = regexp.MustCompile(`^\| *ID *\|`)
)

// maxLine is the longest line the document is read up to.
const maxLine = 1024 * 1024

// ReadDocument reads a journeys document. draft, when not nil, is the
// journeys.json beside it: when it renders to exactly data, each journey's
// graph is its structured one. Otherwise, as for a hand-written document or
// one edited since, a journey's graph is its steps in order, with nothing
// inferred from the prose: no trigger, decision, failure or success.
func ReadDocument(data []byte, draft *Draft) Document {
	d := Document{Journeys: []DocJourney{}, OpenQuestions: []string{}, NotCovered: []string{}}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	in := false       // inside a journey's section
	open := false     // inside the open questions
	var cols []string // the column names of the journey's table, lower-case
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "## ") {
			// Any other section ends the journey before it.
			m := docHeading.FindStringSubmatch(line)
			open = strings.EqualFold(strings.TrimSpace(line), "## Open questions")
			if in = m != nil; in {
				d.Journeys = append(d.Journeys, DocJourney{ID: m[1], Title: strings.TrimSpace(m[2]), Steps: []DocStep{}})
				cols = nil
			}
			continue
		}
		if open {
			if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok && strings.TrimSpace(item) != "" {
				if rest, ok := strings.CutPrefix(item, CoveragePrefix); ok {
					d.NotCovered = append(d.NotCovered, strings.TrimSpace(rest))
				} else {
					d.OpenQuestions = append(d.OpenQuestions, strings.TrimSpace(item))
				}
			}
			continue
		}
		if !in {
			continue
		}
		if docHeader.MatchString(line) {
			cols = cells(line)
			for i := range cols {
				cols[i] = strings.ToLower(cols[i])
			}
			continue
		}
		if !docRow.MatchString(line) {
			continue
		}
		cur := &d.Journeys[len(d.Journeys)-1]
		cur.Steps = append(cur.Steps, stepOf(cells(line), cols))
	}
	if err := sc.Err(); err != nil {
		d.Problem = err.Error()
	}
	d.Structured = draft != nil && d.Problem == "" && draft.Markdown() == string(data)
	for i := range d.Journeys {
		j := &d.Journeys[i]
		j.Graph = stepGraph(*j)
		if !d.Structured {
			continue
		}
		for _, dj := range draft.Journeys {
			if dj.ID == j.ID {
				j.Graph = dj.Graph()
			}
		}
	}
	return d
}

// cells are a table row's cells, trimmed; a pipe escaped as \| stays in its
// cell, as a pipe.
func cells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = strings.TrimSuffix(line, "|")
	}
	var out []string
	var b strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			b.WriteByte('|')
			i++
		case line[i] == '|':
			out = append(out, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteByte(line[i])
		}
	}
	return append(out, strings.TrimSpace(b.String()))
}

// stepOf is a step from its row's cells, by the table's column names: Step,
// Success condition, Trust and edge states (or Edge states) and Priority.
// Without a header, the second cell is the step and, with more than two, the
// last is its priority. A dash is no value.
func stepOf(row, cols []string) DocStep {
	s := DocStep{ID: row[0]}
	value := func(i int) string {
		if i >= len(row) {
			return ""
		}
		if v := row[i]; v != "—" && v != "-" {
			return v
		}
		return ""
	}
	if cols == nil {
		s.Text = value(1)
		if len(row) > 2 {
			s.Priority = value(len(row) - 1)
		}
		return s
	}
	for i, c := range cols {
		switch {
		case c == "step":
			s.Text = value(i)
		case strings.HasPrefix(c, "success"):
			s.Success = value(i)
		case strings.Contains(c, "edge"):
			s.EdgeStates = value(i)
		case c == "priority":
			s.Priority = value(i)
		}
	}
	return s
}

// stepGraph is a journey's steps in order, each leading to the next.
func stepGraph(j DocJourney) Graph {
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	last := ""
	for _, s := range j.Steps {
		id := strings.ReplaceAll(s.ID, ".", "_")
		g.Nodes = append(g.Nodes, Node{ID: id, Kind: NodeStep, Label: s.ID + " " + s.Text, Journey: j.ID, Step: s.ID})
		if last != "" {
			g.Edges = append(g.Edges, Edge{From: last, To: id})
		}
		last = id
	}
	return g
}
