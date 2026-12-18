package review

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/schema"
)

// Comment is the readiness comment, which comment.post posts on the PR (J3.9,
// OldFactory #127). It names the head the operator approves by merging, and shows:
//
//   - the check results recorded for the head's tree;
//   - every finding with its decision, a forced one with what it cites;
//   - the delivery evidence (OldFactory #126) of the run's handoff and of each
//     delivered remediation: the user guide's disposition, the production
//     evidence and the release checks still due;
//   - the run's assumptions and follow-ups, each with its origin;
//   - the review's independence, and why it is reduced.
//
// It is made from s, the readiness record, the bound findings f and the
// selection c, and the run folder's records.
func Comment(runDir string, s Summary, f *Findings, c *Cycle, tree string) string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	section := func(title string, items []string, none string) {
		p("")
		p("### %s", title)
		if len(items) == 0 {
			p("%s", none)
		}
		for _, x := range items {
			p("- %s", x)
		}
	}

	head := "unknown"
	if s.HeadSHA != nil {
		head = *s.HeadSHA
	}
	p("## Ready to merge")
	p("")
	if s.PR != nil {
		p("Pull request #%d is ready at `%s`: merge it on GitHub.", s.PR.Number, head)
	} else {
		p("Ready at `%s`.", head)
	}

	var results []string
	for _, ref := range s.CheckRefs {
		var res checks.Result
		if readJSON(filepath.Join(runDir, ref), &res) && res.ID != "" {
			results = append(results, fmt.Sprintf("`%s`: %s", res.ID, res.Status))
		}
	}
	section("Checks on the head tree `"+tree+"`", results, "None recorded.")

	why := blocking(f)
	var findings []string
	for _, x := range f.Findings {
		if x.ID == nil {
			continue
		}
		at := x.Path
		if x.Line != nil {
			at = fmt.Sprintf("%s:%d", x.Path, *x.Line)
		}
		decision := "rejected"
		switch {
		case slices.Contains(c.Forced, *x.ID):
			decision = "accepted although the challenge rejected it, as it cites " + why[*x.ID] + "; resolved"
		case slices.Contains(c.Accepted, *x.ID):
			decision = "accepted; resolved"
		}
		findings = append(findings, fmt.Sprintf("%s (%s, `%s`): %s: %s", *x.ID, x.Severity, at, oneLine(x.Problem), decision))
	}
	section("Findings", findings, "None.")

	var guide, evidence, due []string
	sources := delivered(runDir)
	for _, src := range sources {
		guide = append(guide, src.origin+": "+src.h.GuideDisposition.Line())
		for _, e := range src.h.ProductionEvidence {
			evidence = append(evidence, src.origin+": "+e.Line())
		}
		for _, r := range src.h.ReleaseChecksDue {
			due = append(due, src.origin+": "+r.Line())
		}
	}
	section("User guide", guide, "Not recorded: the run has no handoff.")
	section("Production evidence", evidence, "None recorded.")
	section("Release checks due", due, "None.")

	var assumptions, followUps []string
	for _, a := range s.Assumptions {
		assumptions = append(assumptions, a.Origin+": "+handoff.Assumption{Text: a.Text, Source: a.Source}.Line())
	}
	for _, x := range s.FollowUps {
		followUps = append(followUps, x.Origin+": "+oneLine(x.Text))
	}
	section("Assumptions", assumptions, "None.")
	section("Follow-ups", followUps, "None.")

	p("")
	p("### Independence")
	var ind selection.Independence
	switch {
	case !readJSON(filepath.Join(runDir, selection.IndependenceFile), &ind) || ind.Status == "":
		p("Not recorded.")
	case ind.Status == selection.Reduced:
		p("**Reduced**: %s (%s; %s).", oneLine(ind.Reason), side(ind.Reviewer), side(ind.Challenger))
	default:
		p("%s: %s (%s; %s).", ind.Status, oneLine(ind.Reason), side(ind.Reviewer), side(ind.Challenger))
	}
	return b.String()
}

// source is a handoff whose delivery evidence the comment shows, with its
// origin, as the summary names it.
type source struct {
	origin string
	h      handoff.Handoff
}

// delivered are the run's handoff and each delivered remediation's, as
// addReviewNotes counts them: a remediation with no record delivered nothing.
func delivered(runDir string) []source {
	var out []source
	if h, err := handoff.Read(runDir); err == nil {
		out = append(out, source{HandoffOrigin, h})
	}
	for n := 1; n <= schema.Budgets["remediation"].Ceiling; n++ {
		if _, err := os.Stat(filepath.Join(runDir, RemediationFile(n))); err != nil {
			continue
		}
		var h handoff.Handoff
		if readJSON(filepath.Join(runDir, RemediationHandoffFile(n)), &h) {
			out = append(out, source{fmt.Sprintf(RemediationOrigin, n), h})
		}
	}
	return out
}

func side(s selection.Side) string {
	text := s.Role + " " + s.CLI
	if s.Model != nil {
		text += " " + *s.Model
	}
	return text + ", family " + s.Family
}

// oneLine is text on one line, so it can't end a Markdown list item early.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
