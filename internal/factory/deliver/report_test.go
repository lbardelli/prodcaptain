package deliver

import (
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
)

// #71: a docs or tests closeout whose agent reports done with no change ends
// deliver.commit with no commit: the report goes on the issue and the issue is
// closed. An implementation issue, or a closeout whose handoff leaves a
// criterion unconfirmed, still refuses, and a closed issue is not closed again.
func TestCloseoutWithNoChangeClosesTheIssue(t *testing.T) {
	t.Parallel()
	meta := func(f fixture, item string) {
		writeFile(t, filepath.Join(f.runDir, fetch.IssueMetaFile),
			`{"v": 1, "number": 7, "sha256": "x", "factory_item": "`+item+`", "sources": []}`)
	}

	// An implementation issue has no such outcome.
	impl := setup(t)
	impl.ok(t, BranchName, impl.branchInput(), "created")
	impl.certify(t)
	meta(impl, "abc1234/feature-thing")
	impl.refused(t, CommitName, impl.commitInput(), "nothing to commit")

	f := setup(t)
	f.ok(t, BranchName, f.branchInput(), "created")
	f.certify(t)
	meta(f, "abc1234/closeout-m1-tests")
	head := git(t, f.worktree, "rev-parse", "HEAD")
	f.gh.On(t, "issue view 7 --repo o/r --json state", ghtest.Reply{Stdout: `{"state": "OPEN"}`})
	f.gh.On(t, "issue close 7 --repo o/r --comment", ghtest.Reply{})
	got := f.ok(t, CommitName, f.commitInput(), NoChange)
	if got["sha"] != head {
		t.Errorf("sha %s; want HEAD %s, as nothing is committed", got["sha"], head)
	}
	if n := f.count(t, "issue close 7 --repo o/r --comment"); n != 1 {
		t.Fatalf("gh issue close ran %d times; want once", n)
	}
	for _, c := range f.gh.Calls(t) {
		if line := strings.Join(c.Args, " "); strings.Contains(line, "issue close") && !strings.Contains(line, "Added a thing.") {
			t.Errorf("close call %q; want the handoff's summary as the comment", c.Args)
		}
	}

	closed := setup(t)
	closed.ok(t, BranchName, closed.branchInput(), "created")
	closed.certify(t)
	meta(closed, "abc1234/closeout-m1-docs")
	closed.gh.On(t, "issue view 7 --repo o/r --json state", ghtest.Reply{Stdout: `{"state": "CLOSED"}`})
	closed.ok(t, CommitName, closed.commitInput(), NoChange)
	if n := closed.count(t, "issue close"); n != 0 {
		t.Errorf("gh issue close ran %d times on a closed issue; want never", n)
	}

	open := setup(t)
	open.ok(t, BranchName, open.branchInput(), "created")
	open.certify(t)
	meta(open, "abc1234/closeout-m1-docs")
	writeFile(t, filepath.Join(open.runDir, handoff.File),
		`{"status": "done", "reason": null, "summary": "s", "addressed_ids": [], "db_changes": [], "operator_actions": [], "assumptions": [], "follow_ups": [],
  "guide_disposition": {"status": "not_needed", "detail": "d"}, "production_evidence": [], "release_checks_due": [],
  "unfixed_problems": [], "criteria_not_confirmed": ["needs a device"]}`)
	open.refused(t, CommitName, open.commitInput(), "nothing to commit")
}
