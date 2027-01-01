package deliver

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
)

const (
	reportMarker = "<!-- factory:run-1:report -->"
	reportList   = "api --include --paginate repos/o/r/issues/7/comments"
	reportPost   = "api --include --method POST repos/o/r/issues/7/comments"
	reportClose  = "issue close 7 --repo o/r"
	reportState  = "issue view 7 --repo o/r --json state"
)

// closeout puts the fixture on the issue's branch with no change, every check
// passed, as the run of a closeout item.
func (f fixture) closeout(t *testing.T, item string) {
	t.Helper()
	f.ok(t, BranchName, f.branchInput(), "created")
	f.certify(t)
	writeFile(t, filepath.Join(f.runDir, fetch.IssueMetaFile),
		`{"v": 1, "number": 7, "sha256": "x", "factory_item": "`+item+`", "sources": []}`)
}

// #71: a docs or tests closeout whose agent reports done with no change ends
// deliver.commit with no commit: the report goes on the issue, with the run's
// marker, and the issue is closed. An implementation issue, or a closeout whose
// handoff leaves a criterion unconfirmed, still refuses.
func TestCloseoutWithNoChangeClosesTheIssue(t *testing.T) {
	t.Parallel()
	// An implementation issue has no such outcome.
	impl := setup(t)
	impl.closeout(t, "abc1234/feature-thing")
	impl.refused(t, CommitName, impl.commitInput(), "nothing to commit")

	f := setup(t)
	f.closeout(t, "abc1234/closeout-m1-tests")
	head := git(t, f.worktree, "rev-parse", "HEAD")
	f.gh.On(t, reportList, answer(`[{"id": 1, "html_url": "u1", "body": "see `+reportMarker+`"}]`))
	f.gh.On(t, reportPost, answer(`{"id": 5, "html_url": "u5"}`))
	f.gh.On(t, reportState, ghtest.Reply{Stdout: `{"state": "OPEN"}`})
	got := f.ok(t, CommitName, f.commitInput(), NoChange)
	if got["sha"] != head {
		t.Errorf("sha %s; want HEAD %s, as nothing is committed", got["sha"], head)
	}
	if posts, closes := f.count(t, reportPost), f.count(t, reportClose); posts != 1 || closes != 1 {
		t.Fatalf("the report was posted %d times and the issue closed %d times; want once each", posts, closes)
	}
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), reportPost) {
			var sent map[string]string
			if err := json.Unmarshal([]byte(c.Stdin), &sent); err != nil || !strings.HasPrefix(sent["body"], reportMarker+"\n") || !strings.Contains(sent["body"], "Added a thing.") {
				t.Errorf("posted %v (%v); want the run's marker, then the handoff's summary", sent, err)
			}
		}
	}
	if l := f.ledger(t); l.Closed == nil || *l.Closed != (Closed{Issue: 7, Report: Comment{Marker: reportMarker, ID: 5, URL: "u5"}}) || l.PR != nil {
		t.Errorf("ledger %+v; want issue 7 closed with report 5, and no pull request", l)
	}

}

// closeoutHandoff is a done handoff with the open points given as JSON lists.
func closeoutHandoff(unfixed, notConfirmed string) string {
	return `{"status": "done", "reason": null, "summary": "s", "addressed_ids": [], "db_changes": [], "operator_actions": [], "assumptions": [], "follow_ups": [],
  "guide_disposition": {"status": "not_needed", "detail": "d"}, "production_evidence": [], "release_checks_due": [],
  "unfixed_problems": ` + unfixed + `, "criteria_not_confirmed": ` + notConfirmed + `}`
}

// #84: a closeout with no change and only unfixed problems lists them in its
// report and closes the issue.
func TestCloseoutUnfixedProblemsAreListedAndTheIssueCloses(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.closeout(t, "abc1234/closeout-m1-docs")
	writeFile(t, filepath.Join(f.runDir, handoff.File), closeoutHandoff(`["go-test exited 1 in the agent's step"]`, `[]`))
	f.gh.On(t, reportList, answer(`[]`))
	f.gh.On(t, reportPost, answer(`{"id": 5, "html_url": "u5"}`))
	f.gh.On(t, reportState, ghtest.Reply{Stdout: `{"state": "OPEN"}`})
	f.ok(t, CommitName, f.commitInput(), NoChange)
	if closes := f.count(t, reportClose); closes != 1 {
		t.Errorf("the issue was closed %d times; want once", closes)
	}
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), reportPost) && !strings.Contains(c.Stdin, "go-test exited 1 in the agent's step") {
			t.Errorf("posted %q; want the unfixed problem listed", c.Stdin)
		}
	}
}

// #84: a closeout with no change and a criterion not confirmed ends
// successfully once the checks pass: the report lists the criterion, the issue
// stays open, and the criterion is recorded with no pull request.
func TestCloseoutWithACriterionNotConfirmedLeavesTheIssueOpen(t *testing.T) {
	t.Parallel()
	f := setup(t)
	home := filepath.Dir(filepath.Dir(filepath.Dir(f.runDir)))
	f.closeout(t, "abc1234/closeout-m1-docs")
	writeFile(t, filepath.Join(f.runDir, handoff.File), closeoutHandoff(`["an unfixed point"]`, `["needs a device"]`))
	f.gh.On(t, reportList, answer(`[]`))
	f.gh.On(t, reportPost, answer(`{"id": 5, "html_url": "u5"}`))
	f.ok(t, CommitName, f.commitInput(), NoChange)
	if closes := f.count(t, reportClose); closes != 0 {
		t.Errorf("the issue was closed %d times; want none, as a criterion waits", closes)
	}
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), reportPost) && (!strings.Contains(c.Stdin, "needs a device") || !strings.Contains(c.Stdin, "an unfixed point")) {
			t.Errorf("posted %q; want both open points listed", c.Stdin)
		}
	}
	if l := f.ledger(t); l.Closed == nil || !l.Closed.Waiting || l.PR != nil {
		t.Errorf("ledger %+v; want the closeout recorded as waiting, with no pull request", l)
	}
	r, ok, err := criteria.Read(home, "demo", 7)
	if err != nil || !ok || r.PR != 0 || r.Run != "run-1" || len(r.Open()) != 1 || r.Open()[0].Criterion != "needs a device" {
		t.Errorf("the record = %+v (%v, %v); want criterion 1 open, of run-1, with no pull request", r, ok, err)
	}
}

// An issue closed by hand before the commit still gets the report, and is not
// closed again.
func TestCloseoutReportsOnAClosedIssue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.closeout(t, "abc1234/closeout-m1-docs")
	f.gh.On(t, reportList, answer(`[]`))
	f.gh.On(t, reportPost, answer(`{"id": 5, "html_url": "u5"}`))
	f.gh.On(t, reportState, ghtest.Reply{Stdout: `{"state": "CLOSED"}`})
	f.ok(t, CommitName, f.commitInput(), NoChange)
	if posts, closes := f.count(t, reportPost), f.count(t, "issue close"); posts != 1 || closes != 0 {
		t.Errorf("the report was posted %d times and the issue closed %d times; want the report once, and no close", posts, closes)
	}
}

// Killed right after the report is posted, before the issue is closed, the
// step finds the report by its marker on resume: it posts no second one, and
// closes the issue. Once the ledger records the report, it doesn't even list
// the comments.
func TestCloseoutResumeAfterTheReport(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.closeout(t, "abc1234/closeout-m1-tests")
	f.gh.Once(t, reportList, answer(`[]`))
	f.gh.On(t, reportList, answer(`[{"id": 5, "html_url": "u5", "body": "`+reportMarker+`\nRun run-1 found no change."}]`))
	f.gh.On(t, reportPost, answer(`{"id": 5, "html_url": "u5"}`))
	f.gh.On(t, reportState, ghtest.Reply{Stdout: `{"state": "OPEN"}`})
	f.crash(t, CommitName, f.commitInput())
	if n := f.count(t, reportClose); n != 0 {
		t.Fatalf("the issue was closed %d times before the kill; want the kill right after the report", n)
	}

	f.ok(t, CommitName, f.commitInput(), NoChange)
	if posts, closes := f.count(t, reportPost), f.count(t, reportClose); posts != 1 || closes != 1 {
		t.Errorf("the report was posted %d times and the issue closed %d times; want once each", posts, closes)
	}
	lists := f.count(t, reportList)
	f.ok(t, CommitName, f.commitInput(), NoChange)
	if posts, again := f.count(t, reportPost), f.count(t, reportList); posts != 1 || again != lists {
		t.Errorf("a second resume posted %d reports and listed the comments %d more times; want one report, and no list", posts, again-lists)
	}
}
