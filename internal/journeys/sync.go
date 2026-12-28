package journeys

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// personaLine is a persona as Markdown writes it: its ID and name, then its
// description, when it has one.
var personaLine = regexp.MustCompile(`^- \*\*(P[1-9][0-9]*) (.+?)\*\*(?: — (.+))?$`)

// noneRecorded is the item Markdown writes for an empty list of a journey.
const noneRecorded = "None recorded."

// Synced is journeys.json for doc, a journeys document a design run changed
// (#248), when prev is the journeys.json the document was written from. Doc
// is read back in the layout Markdown writes, each ID kept: its personas, and
// for each journey its persona, trigger and success, its step table, its
// decisions and what can go wrong, then the open questions. Each ID prev held
// that doc no longer holds is retired, as are those prev retired and those
// the document's retired IDs line lists, so none is given again (J9.5); each
// counter stays past every number given. The Mermaid flowcharts and the
// retired IDs line are drawn from the draft, so rendered, the draft's
// Markdown, is doc with them drawn again. Any other line Markdown wouldn't
// write the same, an ID used twice, or a retired ID used again, is an error
// that names it: journeys.json can't follow such a document.
func Synced(prev Draft, doc string) (Draft, string, error) {
	d := New()
	d.NextPersona, d.NextJourney = max(prev.NextPersona, 1), max(prev.NextJourney, 1)
	section, part, fence := "", "", false
	value := func(text string) *string {
		if text == "—" {
			return nil
		}
		return &text
	}
	for _, line := range strings.Split(doc, "\n") {
		switch {
		case fence:
			fence = line != "```"
			continue
		case line == "```mermaid":
			fence = true
			continue
		case strings.HasPrefix(line, "## "):
			section, part = line, ""
			if m := docHeading.FindStringSubmatch(line); m != nil {
				section = "journey"
				d.Journeys = append(d.Journeys, Journey{ID: m[1], Title: m[2], Steps: []Step{}, Decisions: []string{}, Failures: []string{}, NextStep: 1})
			}
			continue
		}
		item, isItem := strings.CutPrefix(line, "- ")
		switch section {
		case "## Personas":
			if m := personaLine.FindStringSubmatch(line); m != nil {
				p := Persona{ID: m[1], Name: m[2]}
				if m[3] != "" {
					p.Description = &m[3]
				}
				d.Personas = append(d.Personas, p)
			}
		case "## Open questions":
			if isItem {
				d.OpenQuestions = append(d.OpenQuestions, OpenQuestion{Text: item})
			}
		case "journey":
			j := &d.Journeys[len(d.Journeys)-1]
			switch {
			case line == "**Decisions:**":
				part = KindDecisions
			case line == "**What can go wrong:**":
				part = KindFailures
			case part != "" && isItem && item != noneRecorded:
				if part == KindDecisions {
					j.Decisions = append(j.Decisions, item)
				} else {
					j.Failures = append(j.Failures, item)
				}
			case part != "":
			case strings.HasPrefix(line, "- **Persona:** "):
				if id := value(strings.TrimPrefix(line, "- **Persona:** ")); id != nil {
					who, _, _ := strings.Cut(*id, " ")
					j.Persona = &who
				}
			case strings.HasPrefix(line, "- **Trigger:** "):
				j.Trigger = value(strings.TrimPrefix(line, "- **Trigger:** "))
			case strings.HasPrefix(line, "- **Success:** "):
				j.Success = value(strings.TrimPrefix(line, "- **Success:** "))
			case docRow.MatchString(line):
				if row := cells(line); len(row) == 2 {
					j.Steps = append(j.Steps, Step{ID: row[0], Text: row[1]})
				}
			}
		}
	}
	d.keepSlots(prev)
	d.countPast(prev)
	retired := slices.Clone(prev.Retired)
	retired = append(retired, RetiredIn(doc)...)
	kept := d.IDs()
	for _, id := range prev.IDs() {
		if !slices.Contains(kept, id) {
			retired = append(retired, id)
		}
	}
	d.retire(retired)
	if err := d.Check(); err != nil {
		return Draft{}, "", err
	}
	rendered := d.Markdown()
	if err := firstDifference(doc, rendered); err != nil {
		return Draft{}, "", err
	}
	return d, rendered, nil
}

// keepSlots gives each open question the slot it had in prev, by its text,
// so the builder still knows which slot it asks about.
func (d *Draft) keepSlots(prev Draft) {
	used := make([]bool, len(prev.OpenQuestions))
	for i := range d.OpenQuestions {
		for k, q := range prev.OpenQuestions {
			if !used[k] && q.Text == d.OpenQuestions[i].Text {
				d.OpenQuestions[i].Slot, used[k] = q.Slot, true
				break
			}
		}
	}
}

// countPast moves each counter past every number the draft uses, and keeps
// each at least where prev had it.
func (d *Draft) countPast(prev Draft) {
	for _, p := range d.Personas {
		d.NextPersona = max(d.NextPersona, number(p.ID)+1)
	}
	for i := range d.Journeys {
		j := &d.Journeys[i]
		d.NextJourney = max(d.NextJourney, number(j.ID)+1)
		if was := prev.journey(j.ID); was != nil {
			j.NextStep = max(j.NextStep, was.NextStep)
		}
		for _, s := range j.Steps {
			if m := stepRe.FindStringSubmatch(s.ID); m != nil {
				n, _ := strconv.Atoi(m[1])
				j.NextStep = max(j.NextStep, n+1)
			}
		}
	}
}

// firstDifference names the first line of doc that rendered doesn't hold at
// the same place, leaving out what Markdown draws from the draft: the
// Mermaid flowcharts and the header's retired IDs line. Nil when there is
// none.
func firstDifference(doc, rendered string) error {
	a, b := written(doc), written(rendered)
	for i := range a {
		switch {
		case i >= len(b):
			return fmt.Errorf("line %d, %q, is not in the layout the journey builder writes, which ends before it", a[i].n, a[i].text)
		case a[i].text != b[i].text:
			return fmt.Errorf("line %d, %q, is not in the layout the journey builder writes, which has %q there", a[i].n, a[i].text, b[i].text)
		}
	}
	if len(b) > len(a) {
		return fmt.Errorf("the document ends where the layout the journey builder writes goes on with %q", b[len(a)].text)
	}
	return nil
}

type numbered struct {
	text string
	n    int
}

// written are the lines of a document without its Mermaid flowcharts, each
// with the blank line before it, and its header's retired IDs line, each
// with its line number. A new journey written without a flowchart is then
// the same as one with it.
func written(doc string) []numbered {
	var out []numbered
	fence, header := false, true
	for i, line := range strings.Split(doc, "\n") {
		switch {
		case fence:
			fence = line != "```"
			continue
		case line == "```mermaid":
			if n := len(out); n > 0 && out[n-1].text == "" {
				out = out[:n-1]
			}
			fence = true
			continue
		case strings.HasPrefix(line, "## "):
			header = false
		case header && strings.HasPrefix(line, retiredLine):
			continue
		}
		out = append(out, numbered{line, i + 1})
	}
	return out
}
