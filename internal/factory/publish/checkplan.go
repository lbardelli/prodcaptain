package publish

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A check plan (#329; J2, J7) says how a feature's testing criterion is
// verified: the check that runs it, a check of the profile or a new one, and
// the test the delivery writes for it, with its runner, setup and data. The
// feature brief holds it as check_plan, and each entry has one line, Line,
// which the direct path's issue carries as an acceptance criterion, and which
// a design path's plan copies into its Check plan section, and its items into
// their acceptance criteria, word for word. publish.validate refuses drafts
// that drop one, and the published issue's Required checks line makes its
// delivery run each planned check. A planned check is never shown as
// passing: the line says it passes only when a delivery's run of it passes.

// CheckPlan is one entry of a feature brief's check_plan.
type CheckPlan struct {
	ID        string    `json:"id"`
	Criterion string    `json:"criterion"`
	Check     string    `json:"check"`
	TestPlan  *TestPlan `json:"test_plan"`
	// Outstanding are the prerequisites and access the check needs that
	// nobody has provided yet, each an outstanding requirement.
	Outstanding []string `json:"outstanding"`
}

// TestPlan is the test a delivery writes for a criterion: what runs it and
// where, the setup it needs, and its data, by where the data comes from.
type TestPlan struct {
	Runner     string  `json:"runner"`
	Setup      string  `json:"setup"`
	Data       string  `json:"data"`
	DataSource string  `json:"data_source"`
	Access     *string `json:"access"`
	Technology *string `json:"technology"`
}

// The data sources of a test plan, as schemas/feature-brief.json names them.
const (
	DataNone     = "none"
	DataFixture  = "fixture"
	DataMirror   = "mirror"
	DataExternal = "external"
)

// PlannedStatus ends every check plan line: a planned check has not run.
const PlannedStatus = "Status: planned, not run; it passes only when a delivery's run of the check passes."

// checkPlanLine is a check plan line, its T-number and check, a check ID as
// the brief's rules allow it: the line as Line writes it starts so.
var checkPlanLine = regexp.MustCompile("^\\*\\*(T[1-9][0-9]*) \\(check plan\\)\\.\\*\\* Check: `([A-Za-z0-9][A-Za-z0-9._-]*)`")

// checkPlanHeading heads a plan's Check plan section.
var checkPlanHeading = regexp.MustCompile(`(?i)^#{2,6}\s+check plan:?\s*$`)

// dataWords are how a line names each data source.
var dataWords = map[string]string{
	DataNone:     "none needed",
	DataFixture:  "a seeded fixture",
	DataMirror:   "an approved mirror",
	DataExternal: "real external data",
}

// Line is the entry as one line, which every copy of it carries word for word.
func (c CheckPlan) Line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s (check plan).** Check: `%s`. Criterion: %s", c.ID, oneLine(c.Check), end(c.Criterion))
	if t := c.TestPlan; t == nil {
		b.WriteString(" No new test: the check covers the criterion as it is.")
	} else {
		fmt.Fprintf(&b, " Runner: %s Setup: %s Data, %s: %s", end(t.Runner), end(t.Setup), dataWord(t.DataSource), end(t.Data))
		if t.Access != nil && strings.TrimSpace(*t.Access) != "" {
			fmt.Fprintf(&b, " Access: %s", end(*t.Access))
		}
		if t.Technology != nil && strings.TrimSpace(*t.Technology) != "" {
			fmt.Fprintf(&b, " Technology outside the technology set: %s", end(*t.Technology))
		}
	}
	if len(c.Outstanding) == 0 {
		b.WriteString(" Outstanding requirements: none.")
	} else {
		parts := make([]string, len(c.Outstanding))
		for i, o := range c.Outstanding {
			parts[i] = strings.TrimRight(oneLine(o), ".;")
		}
		fmt.Fprintf(&b, " Outstanding requirements: %s.", strings.Join(parts, "; "))
	}
	b.WriteString(" " + PlannedStatus)
	return b.String()
}

func dataWord(source string) string {
	if w, ok := dataWords[source]; ok {
		return w
	}
	return oneLine(source)
}

// oneLine is s with its runs of white space, line breaks included, made one
// space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// end is s on one line, ending a sentence.
func end(s string) string {
	s = strings.TrimRight(oneLine(s), " ")
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "!") {
		return s
	}
	return s + "."
}

// BriefCheckPlan is the check_plan of the feature brief data: none for a
// brief without one, as one an earlier snapshot's drafter wrote.
func BriefCheckPlan(data []byte) ([]CheckPlan, error) {
	var b struct {
		CheckPlan []CheckPlan `json:"check_plan"`
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, err
	}
	return b.CheckPlan, nil
}

// planned is a check plan line found in a plan or a draft: its T-number,
// check and text.
type planned struct{ id, check, text string }

// parseCheckPlan reads text as a check plan line, without its list marker.
func parseCheckPlan(text string) (planned, bool) {
	text = listText(text)
	m := checkPlanLine.FindStringSubmatch(text)
	if m == nil {
		return planned{}, false
	}
	return planned{id: m[1], check: m[2], text: text}, true
}

// PlanCheckPlan are the check plan lines of the plan's sections headed
// "Check plan", outside code fences, by T-number, and the problems of a
// T-number listed twice.
func PlanCheckPlan(plan string) (map[string]string, []string) {
	lines := strings.Split(plan, "\n")
	fenced, _ := FencedLines(lines)
	found := map[string]string{}
	var problems []string
	in := false
	for i, line := range lines {
		switch {
		case fenced[i]:
		case checkPlanHeading.MatchString(strings.TrimSpace(line)):
			in = true
		case anyHeading.MatchString(line):
			in = false
		case in:
			if p, ok := parseCheckPlan(line); ok {
				if _, dup := found[p.id]; dup {
					problems = append(problems, fmt.Sprintf("line %d: %s is listed twice in the Check plan", i+1, p.id))
					continue
				}
				found[p.id] = p.text
			}
		}
	}
	return found, problems
}

// CheckPlanFix is the next action for the BriefCheckPlanProblems of the plan
// at path, for the brief at brief.
func CheckPlanFix(path, brief string) string {
	return "copy each check plan line of the feature brief " + brief + " (its rendering lists them) word for word, as a list item, into a ## Check plan section of " + path
}

// BriefCheckPlanProblems are the check plan entries of the feature brief
// data that the plan doesn't carry word for word in its Check plan section,
// and the T-numbers that section lists twice: the plan carries the brief's
// check plan to the issues (#329). A brief without a check plan needs none.
func BriefCheckPlanProblems(plan string, data []byte) ([]string, error) {
	entries, err := BriefCheckPlan(data)
	if err != nil {
		return nil, err
	}
	have, problems := PlanCheckPlan(plan)
	for _, e := range entries {
		want := listText(e.Line())
		switch got, ok := have[e.ID]; {
		case !ok:
			problems = append(problems, fmt.Sprintf("the Check plan section lacks %s of the brief: %q", e.ID, want))
		case got != want:
			problems = append(problems, fmt.Sprintf("the Check plan section's %s differs from the brief's, which is %q", e.ID, want))
		}
	}
	return problems, nil
}

// carriedProblems are the check plan lines of want, by T-number, that no item
// carries word for word in its acceptance criteria, and each item's check
// plan line that is not one of them, for want read from the source from.
func carriedProblems(items []draftItem, want map[string]string, from string) []string {
	var problems []string
	carried := map[string]bool{}
	for _, it := range items {
		for _, a := range it.Acceptance {
			p, ok := parseCheckPlan(a)
			if !ok {
				continue
			}
			switch line, known := want[p.id]; {
			case !known:
				problems = append(problems, fmt.Sprintf("%s: its check plan line names %s, which %s doesn't list", it.ItemID, p.id, from))
			case line != p.text:
				problems = append(problems, fmt.Sprintf("%s: its %s check plan line differs from %s's: copy it word for word: %q", it.ItemID, p.id, from, line))
			default:
				carried[p.id] = true
			}
		}
	}
	ids := make([]string, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if !carried[id] {
			problems = append(problems, fmt.Sprintf("no item carries %s's check plan %s: copy it word for word into the acceptance criteria of the item that delivers its criterion: %q", from, id, want[id]))
		}
	}
	return problems
}

// plannedChecks are the checks the item's check plan lines name, in order,
// each once: its issue requires them, so its delivery runs them.
func plannedChecks(it draftItem) []string {
	var ids []string
	for _, a := range it.Acceptance {
		if p, ok := parseCheckPlan(a); ok && !slices.Contains(ids, p.check) {
			ids = append(ids, p.check)
		}
	}
	return ids
}
