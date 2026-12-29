package review

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/schema"
)

// Comment is the readiness comment, which comment.post posts on the PR (J3.9,
// OldFactory #127). It names the head the operator approves by merging, and shows:
//
//   - the state of each of the profile's checks and of the secret scan on the
//     head's tree, as certification finds it, so a record made under another
//     profile shows as stale;
//   - every finding with its decision, a forced one with what it cites;
//   - the delivery evidence (OldFactory #126) of the run's handoff and of each
//     delivered remediation: the user guide's disposition, the production
//     evidence and the release checks still due. A run with no handoff of its
//     own, as when it reviews a PR it did not deliver (J4.3), also shows the
//     user guide and production evidence sections of the PR body fetch.pr
//     recorded, as the author states them, before its remediations'. When
//     the body has deliver.pr's marked block, only the block is read;
//   - the run's assumptions and follow-ups, each with its origin;
//   - the review's independence, and why it is reduced.
//
// It is made from s, the readiness record, the bound findings f, the
// selection c, the checks Certify found on tree, and the run folder's records.
func Comment(runDir string, s Summary, f *Findings, c *Cycle, tree string, found []checks.Finding) string {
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
	for _, x := range found {
		results = append(results, x.Line())
	}
	section("Checks on the head tree `"+tree+"`", results, "None.")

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
		case moved(c, *x.ID):
			// The fix step and the verifier agree that no step of the run
			// can produce its evidence (#326).
			decision = "accepted; left as a criterion not confirmed"
		case slices.Contains(c.Accepted, *x.ID):
			decision = "accepted; resolved"
		}
		findings = append(findings, fmt.Sprintf("%s (%s, `%s`): %s: %s", *x.ID, x.Severity, at, oneLine(x.Problem), decision))
	}
	section("Findings", findings, "None.")

	var guide, evidence, due []string
	sources := delivered(runDir)
	ownHandoff := len(sources) > 0 && sources[0].origin == HandoffOrigin
	if data, err := os.ReadFile(filepath.Join(runDir, fetch.PRBodyFile)); !ownHandoff && err == nil {
		text := string(data)
		// The block deliver.pr writes holds the delivered evidence; anything
		// around it, such as an earlier description, is not read.
		if i, end, ok := deliver.HandoffBlock(text); ok {
			text = text[i:end]
		}
		stated := "not stated"
		if lines, _ := prSection(text, "User guide"); len(lines) > 0 {
			stated = oneLine(strings.Join(lines, " "))
		}
		guide = append(guide, PRBodyOrigin+": "+stated)
		lines, ok := prSection(text, "Production evidence")
		if !ok {
			evidence = append(evidence, PRBodyOrigin+": not stated")
		}
		for _, l := range lines {
			if item, ok := strings.CutPrefix(l, "- "); ok {
				evidence = append(evidence, PRBodyOrigin+": "+oneLine(item))
			}
		}
	}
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

// PRBodyOrigin is the origin of the delivery evidence the comment takes from
// the PR body, when the run has no handoff.
const PRBodyOrigin = "PR body"

// prSection is the non-blank lines of text's "## <title>" section, up to the
// next heading, as deliver.pr writes the body, and whether text has one. An
// HTML comment line, such as deliver.pr's markers, is no content.
func prSection(text, title string) ([]string, bool) {
	var lines []string
	in, found := false, false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "#"):
			in = strings.EqualFold(l, "## "+title)
			found = found || in
		case in && l != "" && !strings.HasPrefix(l, "<!--"):
			lines = append(lines, l)
		}
	}
	return lines, found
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
