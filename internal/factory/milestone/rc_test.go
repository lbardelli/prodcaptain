package milestone

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
