package milestone

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// stage6 is milestone 6 as GitHub's REST API answers it, with description.
func stage6(description string) ghtest.Reply {
	return ok(`{"number": 6, "title": "Stage 6", "html_url": "https://github.com/o/r/milestone/6", "state": "open", "description": ` + jsonString(description) + `}`)
}

func jsonString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// originBranch is the commit branch is at on the fixture's origin, "" when
// origin has none.
func (f *fixture) originBranch(t *testing.T, branch string) string {
	t.Helper()
	out := strings.TrimSpace(gittest.Git(t, f.worktree, "ls-remote", "origin", "refs/heads/"+branch))
	sha, _, _ := strings.Cut(out, "\t")
	return sha
}

// patches are the stub's writes of the milestone's description.
func (f *fixture) patches(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range f.ghCalls(t) {
		if strings.HasPrefix(c, "api --include -X PATCH repos/o/r/milestones/6") {
			out = append(out, c)
		}
	}
	return out
}

// TestReleaseCandidateBranch (J3b.9, ADR-028): before its round, the run
// creates RC/<slug> on origin from main, and records it in its ledger, its
// run folder's target, which each child gets, and the milestone's
// description; a resume reuses it, and writes nothing again. A later run of
// the milestone, renamed since, reuses the branch the description records.
// A name held by a branch the milestone didn't record gives
// RC/<slug>-<number>; with both taken, the run stops before its round,
// naming both, and changes neither.
func TestReleaseCandidateBranch(t *testing.T) {
	t.Run("created, then reused on resume", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		f.reported(t, page(openIssue(3, "x")), ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"})
		main := f.originBranch(t, "main")
		f.roundStep(t)
		led := f.ledger(t)
		want := RC{Branch: rcStage6, Base: "main", Compare: "https://github.com/o/r/compare/main..." + rcStage6, Described: true}
		if led.RC == nil || *led.RC != want {
			t.Fatalf("ledger RC = %+v, want %+v", led.RC, want)
		}
		if at := f.originBranch(t, rcStage6); at != main {
			t.Errorf("origin's %s is at %q, want main's %s", rcStage6, at, main)
		}
		if target, err := runs.TargetBranch(f.dir, "main"); err != nil || target != rcStage6 {
			t.Errorf("the run's target = %q, %v; want %s, so the round's pull request targets it", target, err, rcStage6)
		}
		patches := f.patches(t)
		if len(patches) != 1 || !strings.HasSuffix(patches[0], "-f description="+RCMarker(rcStage6)+"\n") {
			t.Errorf("description writes = %q, want one that records %s", patches, rcStage6)
		}
		// A resume of the step, and of its branch choice, writes nothing again.
		if err := os.Remove(filepath.Join(f.dir, RoundFile)); err != nil {
			t.Fatal(err)
		}
		f.roundStep(t)
		if n := len(f.patches(t)); n != 1 {
			t.Errorf("a resume wrote the description again: %d writes", n)
		}
		if got := f.ledger(t).RC; got == nil || got.Branch != rcStage6 {
			t.Errorf("ledger RC after resume = %+v, want %s reused", got, rcStage6)
		}
	})

	t.Run("a renamed milestone reuses the branch its description records", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		// Recorded by an earlier run, when the milestone was named Stage Six;
		// the branch is gone from origin since, so it is made again.
		f.gh.On(t, "api --include repos/o/r/milestones/6", stage6("Ship it.\n\n"+RCMarker("RC/stage-six")+"\n"))
		f.reported(t, page(openIssue(3, "x")), ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"})
		f.roundStep(t)
		if led := f.ledger(t); led.RC == nil || led.RC.Branch != "RC/stage-six" {
			t.Fatalf("ledger RC = %+v, want RC/stage-six, which the description records", led.RC)
		}
		if f.originBranch(t, "RC/stage-six") == "" || f.originBranch(t, rcStage6) != "" {
			t.Errorf("origin has RC/stage-six %q and %s %q; want only the recorded one", f.originBranch(t, "RC/stage-six"), rcStage6, f.originBranch(t, rcStage6))
		}
		if p := f.patches(t); len(p) != 0 {
			t.Errorf("description writes = %q, want none: it records the branch already", p)
		}
	})

	t.Run("a name held by another branch", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rcStage6)
		f.reported(t, page(openIssue(3, "x")), ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"})
		f.roundStep(t)
		if led := f.ledger(t); led.RC == nil || led.RC.Branch != rcStage6+"-6" {
			t.Fatalf("ledger RC = %+v, want %s-6", led.RC, rcStage6)
		}
	})

	t.Run("both names held", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		gittest.Git(t, f.worktree, "commit", "-q", "--allow-empty", "-m", "someone else's")
		other := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
		gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rcStage6, "HEAD:refs/heads/"+rcStage6+"-6")
		gittest.Git(t, f.worktree, "reset", "-q", "--hard", "HEAD~1")
		f.reported(t, page(openIssue(3, "x")), ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"})
		res, err := f.call(t, context.Background(), RoundName, nil)
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, rcStage6+" and "+rcStage6+"-6") ||
			!strings.Contains(res.Outcome.Next, "rename or remove one of the two branches") || !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") {
			t.Fatalf("round = %+v, %v; want refused before the round, naming both branches", res.Outcome, err)
		}
		if _, ok, _ := ReadRound(f.dir); ok {
			t.Error("the round was recorded, want none before the branch is chosen")
		}
		for _, b := range []string{rcStage6, rcStage6 + "-6"} {
			if at := f.originBranch(t, b); at != other {
				t.Errorf("origin's %s is at %q, want it left at %s", b, at, other)
			}
		}
		if led := f.ledger(t); led.RC != nil || len(f.patches(t)) != 0 {
			t.Errorf("ledger RC = %+v, description writes %q; want nothing recorded", led.RC, f.patches(t))
		}
		// The next action: one of them removed, the resume goes on.
		gittest.Git(t, f.worktree, "push", "-q", "origin", "--delete", rcStage6)
		if res := f.roundStep(t); res.Captures["needed"] != "true" {
			t.Errorf("round after the fix = %v, want the round", res.Captures)
		}
		if led := f.ledger(t); led.RC == nil || led.RC.Branch != rcStage6 {
			t.Errorf("ledger RC = %+v, want %s once it is free", led.RC, rcStage6)
		}
	})
}

// TestMergedIntoRCIsDelivered (J3b.1, J3b.2, J3b.9): an issue whose pull
// request an earlier run of the milestone merged into its release-candidate
// branch is delivered: it is not in the round, and not picked again, and an
// issue it blocks is eligible, though it stays open until promotion.
func TestMergedIntoRCIsDelivered(t *testing.T) {
	f := newFixture(t, roundDocs, nil)
	merged := `[{"number": 40, "html_url": "https://github.com/o/r/pull/40", "merged_at": "2026-12-29T10:00:00Z", "head": {"ref": "feat/issue-3-cache", "repo": {"full_name": "o/r"}}},
		{"number": 41, "html_url": "https://github.com/o/r/pull/41", "merged_at": null, "head": {"ref": "feat/issue-5-closed", "repo": {"full_name": "o/r"}}},
		{"number": 42, "html_url": "https://github.com/o/r/pull/42", "merged_at": "2026-12-29T10:00:00Z", "head": {"ref": "feat/issue-6-fork", "repo": {"full_name": "x/r"}}}]`
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed&base=RC%2Fstage-6&per_page=100", ok(merged))
	issues := page(openIssue(3, "Cache the reads."), openIssue(4, "## Dependencies\n\n- Blocked by #3\n"), openIssue(5, "x"), openIssue(6, "y"))
	f.reported(t, issues,
		ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"},
		ReportIssue{Issue: 4, Title: "Issue 4", Result: "ready", Why: "clear"},
		ReportIssue{Issue: 5, Title: "Issue 5", Result: "ready", Why: "clear"},
		ReportIssue{Issue: 6, Title: "Issue 6", Result: "ready", Why: "clear"})
	if res := f.roundStep(t); res.Captures["issues"] != "#4, #5, #6" {
		t.Errorf("round issues = %q, want #4, #5 and #6: #3 is merged into %s, and a closed or a fork's pull request counts for nothing", res.Captures["issues"], rcStage6)
	}
	// The round is approved with no change, so milestone.next picks.
	r := f.readRound(t)
	r.Approved, r.Listed, r.Unchanged = true, true, true
	f.setRound(t, r)
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "4" {
		t.Fatalf("next = %+v %v, %v; want #4, which #3 no longer blocks", res.Outcome, res.Captures, err)
	}
	reasons := waitReasons(f.ledger(t))
	if !slices.ContainsFunc(reasons, func(s string) bool {
		return strings.HasPrefix(s, "#3: delivered: its pull request #40 is merged into "+rcStage6+", and it closes once "+rcStage6+" is promoted to main")
	}) {
		t.Errorf("waiting = %q, want #3 delivered into %s", reasons, rcStage6)
	}
}

// TestRecordedRCRefused (J3b.9): the milestone's description can't name the
// base branch, a branch without RC/, or an invalid name as the
// release-candidate branch: the run is refused before its round, and records
// no target.
func TestRecordedRCRefused(t *testing.T) {
	for _, branch := range []string{"main", "develop", "RC/a..b"} {
		t.Run(branch, func(t *testing.T) {
			f := newFixture(t, roundDocs, nil)
			f.gh.On(t, "api --include repos/o/r/milestones/6", stage6(RCMarker(branch)))
			f.reported(t, page(openIssue(3, "x")), ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"})
			res, err := f.call(t, context.Background(), RoundName, nil)
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, `"`+branch+`" can't be milestone 6's release-candidate branch`) {
				t.Fatalf("round = %+v, %v; want %s refused", res.Outcome, err, branch)
			}
			if target, err := runs.ReadTarget(f.dir); err != nil || target != nil || f.ledger(t).RC != nil {
				t.Errorf("target = %+v, %v, ledger RC = %+v; want none recorded", target, err, f.ledger(t).RC)
			}
		})
	}
}

// TestRCCreationRace (J3b.9): the branch is created only while origin doesn't
// have it. A name someone else takes after the run chose it is left to them,
// and the run takes the next one; a creation that a stop kept the run from
// recording is reused.
func TestRCCreationRace(t *testing.T) {
	t.Run("taken between the choice and the push", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		theirs := f.pushTo(t, rcStage6, "theirs.txt", "theirs\n", "someone else's")
		m, err := f.runner.open(steps.Input{StepID: RoundName, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.dir})
		if err != nil {
			t.Fatal(err)
		}
		created, err := m.createBranch(context.Background(), rcStage6, f.originBranch(t, "main"))
		if err != nil || created {
			t.Errorf("createBranch = %v, %v; want false, as the branch is taken", created, err)
		}
		if at := f.originBranch(t, rcStage6); at != theirs {
			t.Errorf("%s is at %s, want it left at %s", rcStage6, at, theirs)
		}
	})
	for name, taken := range map[string]bool{"taken across a stop": true, "created before a stop": false} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, roundDocs, nil)
			f.reported(t, page(openIssue(3, "x")), ReportIssue{Issue: 3, Title: "Issue 3", Result: "ready", Why: "clear"})
			led := f.ledger(t)
			led.RC = &RC{Branch: rcStage6, Base: "main", Pending: f.originBranch(t, "main")}
			f.setLedger(t, led)
			want, at := rcStage6, led.RC.Pending
			if taken {
				want, at = rcStage6+"-6", f.pushTo(t, rcStage6, "theirs.txt", "theirs\n", "someone else's")
			} else {
				gittest.Git(t, f.worktree, "push", "-q", "origin", "main:refs/heads/"+rcStage6)
			}
			f.roundStep(t)
			if rc := f.ledger(t).RC; rc == nil || rc.Branch != want || rc.Pending != "" {
				t.Errorf("ledger RC = %+v, want %s, created", rc, want)
			}
			if got := f.originBranch(t, rcStage6); got != at {
				t.Errorf("%s is at %s, want it left at %s", rcStage6, got, at)
			}
		})
	}
}

// TestNoChildWithoutRC (J3b.9): an issue that became eligible only after a
// round with nothing to deliver, which staged no release-candidate branch,
// waits for a new run; and no child run is created without one.
func TestNoChildWithoutRC(t *testing.T) {
	f := newFixture(t, "", nil)
	f.setLedger(t, Ledger{V: 1, Repo: "o/r"})
	f.setRound(t, Round{V: 1, Why: "the milestone has no open issue"})
	f.milestone(t, page(openIssue(3, "x")))
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["done"] != "true" {
		t.Fatalf("next = %+v %v, %v; want no issue picked", res.Outcome, res.Captures, err)
	}
	if got := waitReasons(f.ledger(t)); len(got) != 1 || !strings.Contains(got[0], "#3: eligible only since this run's round") {
		t.Errorf("waiting = %q, want #3 left for a new run", got)
	}
	if dir, err := (Runs{}).Start(f.dir, 3); err == nil || dir != "" || !strings.Contains(err.Error(), "records no release-candidate branch") {
		t.Errorf("Start = %q, %v; want no child run", dir, err)
	}
}

// TestNotMetInRCIsDeliveredAgain (J3.10, J3b.9): an issue merged into the
// release-candidate branch with a criterion not met is delivered again; the
// later pull request then counts.
func TestNotMetInRCIsDeliveredAgain(t *testing.T) {
	f := newFixture(t, "", nil)
	if _, err := criteria.Save(f.home, "demo", "o/r", 3, 40, "child-3", []string{"Runs on a real Mac"}); err != nil {
		t.Fatal(err)
	}
	if _, err := criteria.SetOutcome(f.home, "demo", 3, "child-3", 1, criteria.NotMet, ""); err != nil {
		t.Fatal(err)
	}
	pr := func(n int) string {
		return fmt.Sprintf(`{"number": %d, "merged_at": "2026-12-29T10:00:00Z", "head": {"ref": "feat/issue-3-cache", "repo": {"full_name": "o/r"}}}`, n)
	}
	const list = "api --include --paginate repos/o/r/pulls?state=closed&base=RC%2Fstage-6"
	f.gh.Once(t, list, ok("["+pr(40)+"]"))
	if work, err := f.earlier(t); err != nil || len(work.inRC) != 0 {
		t.Errorf("in the branch = %+v, %v; want #3 to be delivered again", work.inRC, err)
	}
	f.gh.Once(t, list, ok("["+pr(40)+","+pr(50)+"]"))
	if work, err := f.earlier(t); err != nil || work.inRC[3].Number != 50 {
		t.Errorf("in the branch = %+v, %v; want #3's later pull request #50", work.inRC, err)
	}
}
