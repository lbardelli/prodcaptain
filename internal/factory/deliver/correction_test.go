package deliver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
)

func ptr(s string) *string { return &s }

// #344: a fix round replaces or removes one exact line of any section of the
// block but the criteria not confirmed; a line changed by hand, missing or
// matching more than once is left alone, with the reason; bytes outside the
// block are kept; and the same correction again, with the earlier round's
// handoff that wrote the line still listing it, never restores it.
func TestDescribedCorrectsOneExactLine(t *testing.T) {
	t.Parallel()
	const old = "PE-1: `go-test` asserts the old thing"
	stale := "- " + old
	good := "- PE-1: `go-test` asserts the new thing"
	crit := "Seen on Android (finding F-2: a screenshot)"
	around := "Notes\r\n\r\n"
	base, _ := described(around+body(7, delivered87())+"\nEnd\n", blockEdit{issue: 7, evidence: []string{old}, criteria: []string{crit}})
	with := func(c handoff.Correction) (blockEdit, *[]string) {
		skipped := new([]string)
		return blockEdit{issue: 7, skipped: skipped, corrections: []handoff.Correction{c}, evidence: []string{old}, criteria: []string{crit}}, skipped
	}

	// Replace: only that line changes; the text outside is byte for byte.
	edit, skipped := with(handoff.Correction{FindingID: "F-1", Section: "Production evidence", Line: stale, Replacement: &good})
	got, changed := described(base, edit)
	if !changed || strings.Contains(got, "old thing") || !strings.Contains(got, "## Production evidence\n"+good+"\n") ||
		!strings.HasPrefix(got, around+bodyStart) || !strings.HasSuffix(got, base[strings.LastIndex(base, bodyEnd):]) || !strings.HasSuffix(got, "\nEnd\n") || len(*skipped) != 0 {
		t.Fatalf("described = %q (skipped %v); want only the stale line replaced", got, *skipped)
	}
	if again, changed := described(got, edit); changed || again != got {
		t.Errorf("the same correction again changed the description to %q", again)
	}

	// Remove: the emptied section says None.
	edit, skipped = with(handoff.Correction{FindingID: "F-1", Section: "production evidence", Line: stale})
	removed, _ := described(base, edit)
	if !strings.Contains(removed, "## Production evidence\nNone.\n") || strings.Contains(removed, "old thing") {
		t.Errorf("removal gave %q; want the line gone and None.", removed)
	}
	// The same removal again is already applied: no change, no skip.
	if again, changed := described(removed, edit); changed || again != removed || len(*skipped) != 0 {
		t.Errorf("removal again: changed = %v, skipped = %v, description = %q; want no change and no skip", changed, *skipped, again)
	}

	// Left alone, with the reason.
	twice := strings.Replace(base, "## Production evidence\n"+stale+"\n", "## Production evidence\n"+stale+"\n"+stale+"\n", 1)
	handmade := strings.Replace(base, "asserts the old thing", "asserts it, edited by hand", 1)
	replace := handoff.Correction{FindingID: "F-1", Section: "Production evidence", Line: stale, Replacement: &good}
	for name, c := range map[string]struct {
		text string
		fix  handoff.Correction
		why  string
	}{
		"protected":  {base, handoff.Correction{FindingID: "F-1", Section: "Criteria not confirmed", Line: "- " + crit}, "protected"},
		"by hand":    {handmade, replace, "missing"},
		"twice":      {twice, replace, "2 times"},
		"no section": {base, handoff.Correction{FindingID: "F-1", Section: "Nope", Line: stale}, "no such section"},
		"multi-line": {base, handoff.Correction{FindingID: "F-1", Section: "Production evidence", Line: stale, Replacement: ptr("a\nb")}, "one non-blank line"},
	} {
		skipped := new([]string)
		got, _ := described(c.text, blockEdit{issue: 7, skipped: skipped, corrections: []handoff.Correction{c.fix}})
		if got != c.text || len(*skipped) != 1 || !strings.Contains((*skipped)[0], c.why) {
			t.Errorf("%s: description = %q, skipped = %v; want it left alone, with reason %q", name, got, *skipped, c.why)
		}
	}
}

// #344, the #339 case: an accepted finding about a stale Production evidence
// line goes from the round's correction to the description GitHub holds and
// the verifier reads, with no new commit and no operator; the readiness sync,
// which collects the first handoff's evidence again, doesn't restore it; and
// a correction for a finding that wasn't accepted is reported and not made.
func TestCorrectionSurvivesReadinessSync(t *testing.T) {
	t.Parallel()
	f := setup(t)
	const old = "PE-1: `go-test` asserts the old thing"
	first := delivered87()
	first.ProductionEvidence = []handoff.Evidence{{Requirement: "PE-1", Verification: "go-test", Result: "asserts the old thing"}}
	line := "- " + first.ProductionEvidence[0].Line()
	good := "- PE-1: `go-test` asserts the new thing"
	corrections := []handoff.Correction{
		{FindingID: "F-1", Section: "Production evidence", Line: line, Replacement: &good},
		{FindingID: "F-9", Section: "Production evidence", Line: "- other", Replacement: &good},
	}
	fix := handoff.Handoff{Status: "done", Summary: "corrected the evidence", GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded, Detail: "none"},
		Review: &handoff.Review{Corrections: corrections}}
	for n, h := range map[int]handoff.Handoff{1: first, 2: fix} {
		data, _ := json.Marshal(h)
		writeFile(t, filepath.Join(f.runDir, handoff.RoundRecord(n)), string(data))
	}
	writeFile(t, filepath.Join(f.runDir, ReviewCycleFile), `{"accepted": ["F-1"]}`)

	current, _ := described(body(7, delivered87()), blockEdit{issue: 7, evidence: []string{first.ProductionEvidence[0].Line()}})
	if !strings.Contains(current, line) {
		t.Fatalf("the opening description = %q; want the stale line %q", current, line)
	}
	want, _ := described(current, blockEdit{issue: 7, corrections: corrections[:1]})
	for _, b := range []string{current, want, want} {
		out, _ := json.Marshal(map[string]string{"body": b, "state": "OPEN"})
		f.gh.Once(t, "pr view 3 --repo o/r --json body,state", ghtest.Reply{Stdout: string(out)})
	}
	f.ok(t, DescriptionName, f.input("remediation-description", "pr", "3", "issue", "7", "cycle", "2"), "written")
	if got, _ := os.ReadFile(filepath.Join(f.runDir, fetch.PRBodyFile)); string(got) != want || !strings.Contains(string(got), good) || strings.Contains(string(got), "old thing") {
		t.Fatalf("pr-body.md = %q; want the corrected description as GitHub has it", got)
	}
	if skipped, _ := os.ReadFile(filepath.Join(f.runDir, SkippedFile)); !strings.Contains(string(skipped), "F-9") {
		t.Errorf("%s = %q; want the unaccepted finding F-9 reported", SkippedFile, skipped)
	}
	f.ok(t, DescriptionName, f.input("readiness-sync", "pr", "3", "issue", "7"), "unchanged")
	// A later sync with nothing to skip removes the stale reason.
	fix.Review.Corrections = corrections[:1]
	data, _ := json.Marshal(fix)
	writeFile(t, filepath.Join(f.runDir, handoff.RoundRecord(2)), string(data))
	out, _ := json.Marshal(map[string]string{"body": want, "state": "OPEN"})
	f.gh.Once(t, "pr view 3 --repo o/r --json body,state", ghtest.Reply{Stdout: string(out)})
	f.ok(t, DescriptionName, f.input("readiness-sync", "pr", "3", "issue", "7"), "unchanged")
	if _, err := os.Stat(filepath.Join(f.runDir, SkippedFile)); !os.IsNotExist(err) {
		t.Errorf("%s after a sync with nothing skipped: err = %v; want it removed", SkippedFile, err)
	}
	if n := f.count(t, "pr edit"); n != 1 {
		t.Errorf("gh pr edit ran %d times; want once: the readiness sync restores nothing", n)
	}
}
