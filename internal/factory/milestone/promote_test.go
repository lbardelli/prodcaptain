package milestone

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// endedMilestoneRun is the milestone run m-0, completed, which delivered
// to rcStage6: #3 merged into it, #4 set aside, #5 merged with a criterion
// not confirmed, and #7 waiting. Its branch holds one commit main lacks.
func (f *fixture) endedMilestoneRun(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(f.dir), "m-0")
	r := runs.Run{ID: "m-0", Workflow: Workflow, Project: "demo", Worktree: f.worktree}
	writeRun(t, dir, r)
	state := model.RunState{RunID: r.ID, WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{StepID: "release"}}, Completed: true}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted }); err != nil {
		t.Fatal(err)
	}
	led := Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6, Title: "Stage 6"},
		RC: &RC{Branch: rcStage6, Base: "main", Compare: CompareURL("o/r", "main", rcStage6), Described: true},
		Items: []Item{
			{Issue: 3, Title: "Issue 3", State: StateMerged, PR: &PR{Number: 40, URL: "https://github.com/o/r/pull/40"}},
			{Issue: 4, Title: "Issue 4", State: StateSetAside, Reason: "its run failed", Next: "fix it"},
			{Issue: 5, Title: "Issue 5", State: StateMerged, PR: &PR{Number: 41, URL: "https://github.com/o/r/pull/41"}},
		},
		Waiting: []Waiting{{Issue: 7, Title: "Issue 7", Reason: "blocked by #9"}}}
	if err := stateio.WriteJSONDurable(filepath.Join(dir, LedgerFile), led); err != nil {
		t.Fatal(err)
	}
	if _, err := criteria.Save(f.home, "demo", "o/r", 5, 41, "child-5", []string{"Runs on a real Mac"}); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, f.worktree, "switch", "-q", "-c", "rc")
	write(t, filepath.Join(f.worktree, "cache.go"), "package cache\n")
	gittest.Git(t, f.worktree, "add", "cache.go")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "feat: implement #3 - cache the reads (closes #3)")
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+rcStage6)
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	gittest.Git(t, f.worktree, "branch", "-q", "-D", "rc")
	return dir
}

// TestPromote (J3b.11, ADR-028): Promote RC to main opens one pull request
// from the release-candidate branch to main, with the overview and the
// changes it promotes, naming no issue with a closing keyword, and parks the
// run until the operator merges it; a resume reuses it. Once it is merged,
// the run records it, closes each promoted issue with a comment, except one
// with a criterion not confirmed, and names the issues it left out. A
// resume closes nothing twice.
func TestPromote(t *testing.T) {
	f := newFixture(t, "", nil)
	msDir := f.endedMilestoneRun(t)
	with := map[string]string{"run": "m-0"}
	const view = "pr view 77 --repo o/r"
	f.gh.Once(t, "pr list --repo o/r --head "+rcStage6, ghtest.Reply{Stdout: "[]"})
	f.gh.On(t, "pr create", ghtest.Reply{Stdout: "https://github.com/o/r/pull/77\n"})
	res, err := f.call(t, context.Background(), PromoteName, with)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "pull request #77 promotes "+rcStage6+" to main") ||
		!strings.Contains(res.Outcome.Next, "merge it on GitHub") {
		t.Fatalf("promote = %+v, %v; want parked until the operator merges #77", res.Outcome, err)
	}
	var create *ghtest.Call
	for _, c := range f.gh.Calls(t) {
		if len(c.Args) > 1 && c.Args[0] == "pr" && c.Args[1] == "create" {
			create = &c
		}
	}
	if create == nil || strings.Join(create.Args, " ") != "pr create --repo o/r --base main --head "+rcStage6+" --title Promote "+rcStage6+" to main --body-file -" {
		t.Fatalf("pr create = %+v, want one from %s to main", create, rcStage6)
	}
	for _, want := range []string{"https://github.com/o/r/compare/main..." + rcStage6, "#3 Issue 3: merged into the release-candidate branch, pull request #40",
		"#4 Issue 4: set aside. Why: its run failed. Next: fix it", "#7 Issue 7: blocked by #9", "cache the reads (closes issue 3)", "cache.go"} {
		if !strings.Contains(create.Stdin, want) {
			t.Errorf("the promotion's description lacks %q:\n%s", want, create.Stdin)
		}
	}
	if closing.MatchString(create.Stdin) {
		t.Errorf("the promotion's description has a closing keyword, which would close an issue on merge:\n%s", create.Stdin)
	}
	led, err := ReadLedger(msDir)
	if err != nil || led.Promotion == nil || led.Promotion.PR == nil || led.Promotion.PR.Number != 77 || led.Promotion.State != PromotionOpen || led.Promotion.Run != "m-1" {
		t.Fatalf("the milestone run's promotion = %+v, %v; want #77, open, by m-1", led.Promotion, err)
	}

	// A resume while it is open reuses it, and changes nothing when neither
	// branch moved.
	f.gh.Once(t, view, ghtest.Reply{Stdout: `{"number": 77, "url": "https://github.com/o/r/pull/77", "state": "OPEN", "baseRefName": "main"}`})
	if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("resumed promote = %+v, %v; want parked again", res.Outcome, err)
	}
	for _, c := range f.ghCalls(t) {
		if strings.HasPrefix(c, "pr edit") {
			t.Errorf("gh %s; want the description left as it is", c)
		}
	}
	if n := len(slices.DeleteFunc(f.ghCalls(t), func(c string) bool { return !strings.HasPrefix(c, "pr create") })); n != 1 {
		t.Errorf("gh pr create ran %d times, want once", n)
	}

	// The operator merges it.
	f.gh.On(t, view, ghtest.Reply{Stdout: `{"number": 77, "url": "https://github.com/o/r/pull/77", "state": "MERGED", "baseRefName": "main", "mergeCommit": {"oid": "dddd"}}`})
	if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
		t.Fatalf("promote after the merge = %+v %v, %v; want merged", res.Outcome, res.Captures, err)
	}
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed&base=RC%2Fstage-6", ok(`[{"number": 40, "merged_at": "2026-12-29T10:00:00Z", "head": {"ref": "feat/issue-3-cache", "repo": {"full_name": "o/r"}}}]`))
	f.gh.On(t, "api --include repos/o/r/issues/3", ok(`{"state": "open"}`))
	for range 2 { // the second is a resume: it closes nothing again
		res, err := f.call(t, context.Background(), PromotedName, with)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["closed"] != "#3" || res.Captures["left_open"] != "#5" || res.Captures["left_out"] != "#4, #7" {
			t.Fatalf("promoted = %+v %v, %v; want #3 closed, #5 left open, #4 and #7 left out", res.Outcome, res.Captures, err)
		}
	}
	var closes []string
	for _, c := range f.ghCalls(t) {
		if strings.HasPrefix(c, "issue close") {
			closes = append(closes, c)
		}
	}
	if len(closes) != 1 || !strings.HasPrefix(closes[0], "issue close 3 --repo o/r --comment Promoted to main in pull request #77") {
		t.Errorf("issue closes = %q, want #3 alone, once, with a comment", closes)
	}
	led, _ = ReadLedger(msDir)
	if p := led.Promotion; p == nil || p.State != PromotionMerged || p.Commit != "dddd" || !slices.Equal(p.Closed, []int{3}) || len(p.Open) != 1 || len(p.Out) != 2 {
		t.Errorf("the milestone run's promotion = %+v, want merged at dddd, with #3 closed, #5 open and two left out", p)
	}
	info, err := runs.Status(msDir)
	if err != nil {
		t.Fatal(err)
	}
	if why := Promotable(info, led); !strings.Contains(why, "promoted to main already") {
		t.Errorf("Promotable = %q, want refused once promoted", why)
	}
}
