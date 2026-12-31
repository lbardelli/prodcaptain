package milestone

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// pushTo pushes to branch on origin one commit, from its tip there, else
// from main, that writes text to file, and is that commit. The worktree
// stays on main.
func (f *fixture) pushTo(t *testing.T, branch, file, text, subject string) string {
	t.Helper()
	start := "main"
	if sha := f.originBranch(t, branch); sha != "" {
		gittest.Git(t, f.worktree, "fetch", "-q", "origin", "refs/heads/"+branch)
		start = sha
	}
	gittest.Git(t, f.worktree, "switch", "-q", "-c", "scratch", start)
	write(t, filepath.Join(f.worktree, file), text)
	gittest.Git(t, f.worktree, "add", file)
	gittest.Git(t, f.worktree, "commit", "-q", "-m", subject)
	at := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/"+branch)
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	gittest.Git(t, f.worktree, "branch", "-q", "-D", "scratch")
	return at
}

// endedMilestoneRun is the milestone run m-0, completed, which delivered
// to rcStage6: #3 merged into it, #4 set aside, #5 merged with a criterion
// not confirmed, #8 waiting for approval, and #7 waiting. Its branch holds
// the merges of #3 and #5, which main lacks; it returns #3's.
func (f *fixture) endedMilestoneRun(t *testing.T) (dir, c3 string) {
	t.Helper()
	c3 = f.pushTo(t, rcStage6, "cache.go", "package cache\n", "feat: implement #3 - cache the reads (closes #3)")
	c5 := f.pushTo(t, rcStage6, "mac.go", "package mac\n", "feat: implement #5 - run on a Mac")
	dir = filepath.Join(filepath.Dir(f.dir), "m-0")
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
			{Issue: 3, Title: "Issue 3", State: StateMerged, PR: &PR{Number: 40, URL: "https://github.com/o/r/pull/40"}, Merge: &Merge{Head: head, Commit: c3, By: "runner"}},
			{Issue: 4, Title: "Issue 4", State: StateSetAside, Reason: "its run failed", Next: "fix it"},
			{Issue: 5, Title: "Issue 5", State: StateMerged, PR: &PR{Number: 41, URL: "https://github.com/o/r/pull/41"}, Merge: &Merge{Head: head, Commit: c5, By: "runner"}},
			{Issue: 8, Title: "Issue 8", State: StateWaitingApproval, PR: &PR{Number: 43, URL: "https://github.com/o/r/pull/43"}, Reason: "it changes docs/brief.md", Next: "Approve and merge"},
		},
		Waiting: []Waiting{{Issue: 7, Title: "Issue 7", Reason: "blocked by #9"}}}
	if err := stateio.WriteJSONDurable(filepath.Join(dir, LedgerFile), led); err != nil {
		t.Fatal(err)
	}
	if _, err := criteria.Save(f.home, "demo", "o/r", 5, 41, "child-5", []string{"Runs on a real Mac"}); err != nil {
		t.Fatal(err)
	}
	return dir, c3
}

// callIn runs the built-in name with with in the run folder dir, of a run
// of promote-milestone it makes when there is none.
func (f *fixture) callIn(t *testing.T, dir, name string, with map[string]string) (steps.Result, error) {
	t.Helper()
	if _, err := runs.ReadRun(dir); err != nil {
		writeRun(t, dir, runs.Run{ID: filepath.Base(dir), Workflow: PromoteWorkflow, Project: "demo", Worktree: f.worktree})
		if err := profile.WritePins(dir, profile.Pins{}); err != nil {
			t.Fatal(err)
		}
	}
	return f.runner.builtins()[name](context.Background(), steps.Input{StepID: name, With: with, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: dir})
}

// prEdits are the stub's writes of pull request #77's description, each as
// what it wrote.
func (f *fixture) prEdits(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range f.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "pr edit 77 ") {
			out = append(out, c.Stdin)
		}
	}
	return out
}

// TestPromote (J3b.11, ADR-028): Promote RC to main opens one pull request
// from the release-candidate branch to main, with the overview and the
// changes it promotes, naming no issue with a closing keyword, and parks the
// run until the operator merges it; a resume, or a second promote run,
// reuses it, and the second one becomes the run to resume. When the branch
// moves, the description is written again with the new commit; when main
// conflicts with it, the run names the conflict. Once it is merged, the run
// records the head it merged, closes each issue whose merge that head holds
// with a comment, except one with a criterion not confirmed, and names the
// issues it left out, one merged into the branch after that head and one
// with no merge commit included. A resume closes nothing twice.
func TestPromote(t *testing.T) {
	f := newFixture(t, "", nil)
	msDir, c3 := f.endedMilestoneRun(t)
	with := map[string]string{"run": "m-0"}
	const view = "pr view 77 --repo o/r"
	open := ghtest.Reply{Stdout: `{"number": 77, "url": "https://github.com/o/r/pull/77", "state": "OPEN", "headRefName": "RC/stage-6", "baseRefName": "main"}`}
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
	f.gh.Once(t, view, open)
	if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("resumed promote = %+v, %v; want parked again", res.Outcome, err)
	}
	if edits := f.prEdits(t); len(edits) != 0 {
		t.Errorf("gh pr edit ran %d times; want the description left as it is", len(edits))
	}

	// A second promote run, as after the first was abandoned, reuses it too,
	// and is the run its next action resumes from now on.
	m2 := filepath.Join(filepath.Dir(f.dir), "m-2")
	f.gh.Once(t, view, open)
	if res, err := f.callIn(t, m2, PromoteName, with); err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Next, "prodcaptain resume m-2") {
		t.Fatalf("promote in a second run = %+v, %v; want parked, resumed as m-2", res.Outcome, err)
	}
	if led, _ := ReadLedger(msDir); led.Promotion == nil || led.Promotion.Run != "m-2" || led.Promotion.PR == nil || led.Promotion.PR.Number != 77 {
		t.Errorf("the milestone run's promotion = %+v; want #77, taken over by m-2", led.Promotion)
	}
	if n := len(slices.DeleteFunc(f.ghCalls(t), func(c string) bool { return !strings.HasPrefix(c, "pr create") })); n != 1 {
		t.Errorf("gh pr create ran %d times, want once", n)
	}

	// The release-candidate branch moves: Approve and merge merged #8 into
	// it. The resume writes the description again, with the new commit.
	c8 := f.pushTo(t, rcStage6, "brief.md", "brief\n", "feat: implement #8 - write the brief")
	writeRun(t, filepath.Join(filepath.Dir(f.dir), "a-8"), runs.Run{ID: "a-8", Workflow: contract.ApproveWorkflow, Project: "demo", Params: map[string]string{"pr": "43"}})
	write(t, filepath.Join(filepath.Dir(f.dir), "a-8", contract.MergedFile), fmt.Sprintf(`{"pr": 43, "head": %q, "commit": %q, "at": "2026-12-29T09:00:00Z"}`, head, c8))
	f.gh.Once(t, view, open)
	if res, err := f.callIn(t, m2, PromoteName, with); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("promote once the branch moved = %+v, %v; want parked again", res.Outcome, err)
	}
	edits := f.prEdits(t)
	if len(edits) != 1 || !strings.Contains(edits[0], "write the brief") || !strings.Contains(edits[0], "At `"+short(c8)+"`") {
		t.Fatalf("gh pr edit wrote %q; want one description, with %s and its commit", edits, short(c8))
	}

	// main moves with a change that conflicts with the branch: the resume
	// names the conflict, in its reason, the ledger and the description.
	f.pushTo(t, "main", "cache.go", "package other\n", "feat: another cache")
	f.gh.Once(t, view, open)
	res, err = f.callIn(t, m2, PromoteName, with)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, rcStage6+" conflicts with main") ||
		!strings.Contains(res.Outcome.Next, "resolve the conflict on "+rcStage6) {
		t.Fatalf("promote once main conflicts = %+v, %v; want parked, naming the conflict", res.Outcome, err)
	}
	if led, _ := ReadLedger(msDir); led.Promotion == nil || !strings.Contains(led.Promotion.Conflict, rcStage6+" conflicts with main") {
		t.Errorf("the milestone run's promotion = %+v; want the conflict recorded", led.Promotion)
	}
	if edits := f.prEdits(t); len(edits) != 2 || !strings.Contains(edits[1], "**Conflict:** "+rcStage6+" conflicts with main") {
		t.Errorf("gh pr edit wrote %q; want a second description, naming the conflict", edits)
	}

	// The operator merges it at the branch's head, which GitHub keeps as the
	// pull request's head.
	merged := f.originBranch(t, rcStage6)
	gittest.Git(t, f.worktree, "push", "-q", "origin", merged+":refs/pull/77/head")
	mergedAt := f.mergeToMain(t, merged)
	f.gh.On(t, view, ghtest.Reply{Stdout: fmt.Sprintf(`{"number": 77, "url": "https://github.com/o/r/pull/77", "state": "MERGED", "headRefName": "RC/stage-6", "baseRefName": "main", "headRefOid": %q, "mergeCommit": {"oid": %q}}`, merged, mergedAt)})
	if res, err := f.callIn(t, m2, PromoteName, with); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
		t.Fatalf("promote after the merge = %+v %v, %v; want merged", res.Outcome, res.Captures, err)
	}

	// Then #6 is merged into the branch, after the head the promotion
	// merged; #9's pull request records no merge commit.
	c6 := f.pushTo(t, rcStage6, "late.go", "package late\n", "feat: implement #6 - late")
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed&base=RC%2Fstage-6", ok(fmt.Sprintf(`[
		{"number": 40, "merged_at": "2026-12-29T10:00:00Z", "merge_commit_sha": %q, "head": {"ref": "feat/issue-3-cache", "repo": {"full_name": "o/r"}}},
		{"number": 42, "merged_at": "2026-12-29T12:00:00Z", "merge_commit_sha": %q, "head": {"ref": "feat/issue-6-late", "repo": {"full_name": "o/r"}}},
		{"number": 44, "merged_at": "2026-12-29T12:00:00Z", "merge_commit_sha": null, "head": {"ref": "feat/issue-9-none", "repo": {"full_name": "o/r"}}}]`, c3, c6)))
	for _, n := range []string{"3", "6", "8", "9"} {
		f.gh.On(t, "api --include repos/o/r/issues/"+n, ok(`{"state": "open"}`))
	}
	for range 2 { // the second is a resume: it closes nothing again
		res, err := f.callIn(t, m2, PromotedName, with)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["closed"] != "#3, #8" || res.Captures["left_open"] != "#5" || res.Captures["left_out"] != "#4, #6, #7, #9" {
			t.Fatalf("promoted = %+v %v, %v; want #3 and #8 closed, #5 left open, #4, #6, #7 and #9 left out", res.Outcome, res.Captures, err)
		}
	}
	var closes []string
	for _, c := range f.ghCalls(t) {
		if strings.HasPrefix(c, "issue close") {
			closes = append(closes, c)
		}
	}
	if len(closes) != 2 || !strings.HasPrefix(closes[0], "issue close 3 --repo o/r --comment Promoted to main in pull request #77") ||
		!strings.HasPrefix(closes[1], "issue close 8 --repo o/r --comment Promoted to main in pull request #77") {
		t.Errorf("issue closes = %q, want #3 and #8, once each, with a comment", closes)
	}
	led, _ = ReadLedger(msDir)
	p := led.Promotion
	if p == nil || p.State != PromotionMerged || p.Commit != mergedAt || p.MergedHead != merged || !slices.Equal(p.Closed, []int{3, 8}) || len(p.Open) != 1 || len(p.Out) != 4 {
		t.Fatalf("the milestone run's promotion = %+v, want merged at %s from %s, with #3 and #8 closed, #5 open and four left out", p, mergedAt, merged)
	}
	why := map[int]string{}
	for _, w := range p.Out {
		why[w.Issue] = w.Reason
	}
	if w := why[6]; !strings.Contains(w, "pull request #42 was merged into "+rcStage6+" at "+short(c6)) || !strings.Contains(w, "its change is not on main") {
		t.Errorf("#6 is left out because %q; want merged after the promoted head", w)
	}
	if w := why[9]; !strings.Contains(w, "pull request #44 records no merge commit") {
		t.Errorf("#9 is left out because %q; want no merge commit to tell", w)
	}
	info, err := runs.Status(msDir)
	if err != nil {
		t.Fatal(err)
	}
	if why := Promotable(info, led); !strings.Contains(why, "promoted to main already") {
		t.Errorf("Promotable = %q, want refused once promoted", why)
	}
	// A run that merged nothing offers no promotion (#69).
	empty := Ledger{RC: led.RC}
	if why := Promotable(info, empty); !strings.Contains(why, "delivered nothing") {
		t.Errorf("Promotable with no merged issue = %q, want refused: nothing to promote", why)
	}
}

// onMain runs git commands on a detached checkout of origin's main, pushes
// the result as main, and returns its commit. The worktree stays on main.
func (f *fixture) onMain(t *testing.T, commands ...[]string) string {
	t.Helper()
	gittest.Git(t, f.worktree, "fetch", "-q", "origin", "main")
	gittest.Git(t, f.worktree, "switch", "-q", "--detach", "FETCH_HEAD")
	for _, c := range commands {
		gittest.Git(t, f.worktree, c...)
	}
	at := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/heads/main")
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	return at
}

// mergeToMain merges head into origin's main as GitHub does, keeping head's
// side of a conflict, and is the merge commit.
func (f *fixture) mergeToMain(t *testing.T, head string) string {
	t.Helper()
	return f.onMain(t, []string{"merge", "-q", "--no-ff", "-X", "theirs", "-m", "Merge pull request #77", head})
}

// promotionOpened is a fixture whose promote run opened pull request #77 for
// the milestone run in msDir, and the head it showed.
func promotionOpened(t *testing.T) (f *fixture, msDir, head string, with map[string]string) {
	t.Helper()
	f = newFixture(t, "", nil)
	msDir, c3 := f.endedMilestoneRun(t)
	with = map[string]string{"run": "m-0"}
	f.gh.On(t, "pr list --repo o/r --head "+rcStage6, ghtest.Reply{Stdout: "[]"})
	f.gh.On(t, "pr create", ghtest.Reply{Stdout: "https://github.com/o/r/pull/77\n"})
	if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("promote = %+v, %v; want parked", res.Outcome, err)
	}
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed&base=RC%2Fstage-6", ok(fmt.Sprintf(
		`[{"number": 40, "merged_at": "2026-12-29T10:00:00Z", "merge_commit_sha": %q, "head": {"ref": "feat/issue-3-cache", "repo": {"full_name": "o/r"}}}]`, c3)))
	for _, n := range []string{"3", "5"} {
		f.gh.On(t, "api --include repos/o/r/issues/"+n, ok(`{"state": "open"}`))
	}
	return f, msDir, f.originBranch(t, rcStage6), with
}

// shows makes gh show pull request #77, once, in state, from source into
// base, at head, with its merge commit.
func (f *fixture) shows(t *testing.T, state, source, base, head, commit string) {
	t.Helper()
	f.gh.Once(t, "pr view 77 --repo o/r", ghtest.Reply{Stdout: fmt.Sprintf(
		`{"number": 77, "url": "https://github.com/o/r/pull/77", "state": %q, "headRefName": %q, "baseRefName": %q, "headRefOid": %q, "mergeCommit": {"oid": %q}}`, state, source, base, head, commit)})
}

// TestPromotionVerified (J3b.11): a merged pull request is the promotion only
// when it merged the release-candidate branch into main, and main holds its
// merge commit: otherwise nothing is recorded merged, and no issue closes.
func TestPromotionVerified(t *testing.T) {
	for _, c := range []struct {
		name, state, source, base, why string
		dropped                        bool
	}{
		{"retargeted while open", "OPEN", rcStage6, "other", "it targets other", false},
		{"merged into another branch", "MERGED", rcStage6, "other", "it targets other", true},
		{"merged from another branch", "MERGED", "feat/x", "main", "it comes from feat/x", true},
		{"its commit is not on main", "MERGED", rcStage6, "main", "doesn't hold its merge commit", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, msDir, head, with := promotionOpened(t)
			f.shows(t, c.state, c.source, c.base, head, head) // main doesn't hold the branch's head
			res, err := f.call(t, context.Background(), PromoteName, with)
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, c.why) {
				t.Fatalf("promote = %+v, %v; want failed: %s", res.Outcome, err, c.why)
			}
			led, err := ReadLedger(msDir)
			if err != nil || led.Promotion.State == PromotionMerged || (led.Promotion.PR == nil) != c.dropped {
				t.Errorf("promotion = %+v, %v; want not merged, its pull request dropped: %v", led.Promotion, err, c.dropped)
			}
			if _, err := f.call(t, context.Background(), PromotedName, with); err == nil {
				t.Error("milestone.promoted ran; want it refused")
			}
			if slices.ContainsFunc(f.ghCalls(t), func(call string) bool { return strings.HasPrefix(call, "issue close") }) {
				t.Error("an issue was closed")
			}
			if c.dropped { // a resume opens another
				if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusBlocked {
					t.Errorf("resume = %+v, %v; want a new pull request", res.Outcome, err)
				}
			}
		})
	}
}

// TestPromotionOfOtherRevisions (J3b.11, #324): a merge of the revisions the
// run showed is recorded at once, whatever the merge method; when either
// branch had moved, the run parks once, naming the commits, and the resume
// after it records the promotion.
func TestPromotionOfOtherRevisions(t *testing.T) {
	for _, c := range []struct{ name, method, move string }{
		{"merge", "merge", ""}, {"squash", "squash", ""}, {"rebase", "rebase", ""},
		{"the branch moved", "merge", rcStage6}, {"main moved", "merge", "main"},
		{"main moved, squash", "squash", "main"}, {"main moved, rebase", "rebase", "main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, msDir, head, with := promotionOpened(t)
			if c.move != "" {
				f.pushTo(t, c.move, "late.txt", "late\n", "feat: a late change")
				head = f.originBranch(t, rcStage6)
			}
			gittest.Git(t, f.worktree, "push", "-q", "origin", head+":refs/pull/77/head")
			var commit string
			switch c.method {
			case "merge":
				commit = f.mergeToMain(t, head)
			case "squash":
				commit = f.onMain(t, []string{"merge", "-q", "--squash", head}, []string{"commit", "-q", "-m", "squashed"})
			case "rebase": // GitHub rewrites the commits, with itself as committer
				commit = f.onMain(t, []string{"-c", "user.name=GitHub", "cherry-pick", "main.." + head})
			}
			if c.move != "" {
				f.shows(t, "MERGED", rcStage6, "main", head, commit)
				res, err := f.call(t, context.Background(), PromoteName, with)
				if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, c.move+" gained ") || !strings.HasSuffix(res.Outcome.Reason, "feat: a late change") {
					t.Fatalf("promote = %+v, %v; want parked, naming what %s gained", res.Outcome, err, c.move)
				}
				if led, _ := ReadLedger(msDir); led.Promotion.State != PromotionOpen || led.Promotion.Moved != commit {
					t.Errorf("promotion = %+v; want it open until the operator checked it", led.Promotion)
				}
			}
			f.shows(t, "MERGED", rcStage6, "main", head, commit)
			if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
				t.Fatalf("promote = %+v, %v; want merged", res.Outcome, err)
			}
		})
	}
}

// TestPromotionKeepsNotMetOpen (J3.10, J3b.11): a promoted issue closes only
// when all its criteria are confirmed: one not met keeps it open, and the
// ledger then tells that its pull request was promoted.
func TestPromotionKeepsNotMetOpen(t *testing.T) {
	for outcome, closed := range map[string]string{criteria.NotMet: "#3", criteria.Confirmed: "#3, #5"} {
		t.Run(outcome, func(t *testing.T) {
			f, _, head, with := promotionOpened(t)
			promoted := func(pr int) bool {
				t.Helper()
				all, err := runs.List(f.home)
				if err != nil {
					t.Fatal(err)
				}
				return PromotedPR(all, "demo", rcStage6, 5, pr)
			}
			if _, err := criteria.SetOutcome(f.home, "demo", 5, "child-5", 1, outcome, ""); err != nil {
				t.Fatal(err)
			}
			if promoted(41) {
				t.Error("#5 is promoted before the merge")
			}
			gittest.Git(t, f.worktree, "push", "-q", "origin", head+":refs/pull/77/head")
			f.shows(t, "MERGED", rcStage6, "main", head, f.mergeToMain(t, head))
			if res, err := f.call(t, context.Background(), PromoteName, with); err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("promote = %+v, %v", res.Outcome, err)
			}
			res, err := f.call(t, context.Background(), PromotedName, with)
			if err != nil || res.Captures["closed"] != closed {
				t.Fatalf("promoted = %v, %v; want %s closed", res.Captures, err, closed)
			}
			if got, want := promoted(41), outcome == criteria.NotMet; got != want {
				t.Errorf("PromotedPR(#5) = %v, want %v", got, want)
			}
			if promoted(50) {
				t.Error("a later pull request of #5 counts as promoted")
			}
		})
	}
}
