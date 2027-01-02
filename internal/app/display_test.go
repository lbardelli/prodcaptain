package app

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/runs"
)

// Each recorded run shows the display status and the main action of the
// design's status table (J5.1): a main action that is a command is one the
// run allows, a running run has none, and every run control the run doesn't
// allow says when it becomes available.
func TestNextStepByStatus(t *testing.T) {
	t.Parallel()
	want := map[string][2]string{ // status: display status, main action
		"approval":          {displayWaiting, mainReview},
		"form":              {displayWaiting, mainQuestion},
		"terminal":          {displayWaiting, runs.ActionResume},
		"blocked":           {displayWaiting, runs.ActionResume},
		"blocked-approvals": {displayWaiting, mainApprove},
		"quota":             {displayWaiting, runs.ActionResume},
		"running":           {displayRunning, ""},
		"interrupted":       {displayStopped, runs.ActionResume},
		"stopped":           {displayStopped, runs.ActionResume},
		"stopped-terminal":  {displayStopped, runs.ActionResume},
		"failed":            {displayFailed, runs.ActionRerun},
		"failed-terminal":   {displayFailed, runs.ActionRerun},
		// A completed run with nothing to show offers no Open output (#190).
		"completed": {displayCompleted, ""},
		"abandoned": {displayAbandoned, runs.ActionRerun},
		// ADR-019: an interactive step's question in the box, and its
		// proposal to finish, are answered there.
		"step-question": {displayWaiting, mainQuestion},
		"step-finish":   {displayWaiting, mainQuestion},
	}
	want["published"] = [2]string{displayCompleted, mainOutput}
	for _, state := range append(slices.Clone(runStates), "published") {
		var v graphView
		readFixture(t, "status-"+state, &struct{ Result *graphView }{&v})
		w := want[state]
		if (v.NextStep.Main != nil && v.NextStep.Main.ID == mainOutput) && !v.HasOutput {
			t.Errorf("%s: offers Open output, with no output", state)
		}
		main := ""
		if v.NextStep.Main != nil {
			main = v.NextStep.Main.ID
		}
		if v.DisplayStatus != w[0] || main != w[1] {
			t.Errorf("%s: display %s, main %q; want %s and %q", state, v.DisplayStatus, main, w[0], w[1])
		}
		if v.NextStep.Headline == "" || v.NextStep.Line == "" {
			t.Errorf("%s: the next step %+v says nothing", state, v.NextStep)
		}
		allowed := slices.Collect(func(yield func(string) bool) {
			for _, a := range v.Allowed {
				if !yield(a.ID) {
					return
				}
			}
		})
		if main != "" && !slices.Contains([]string{mainReview, mainQuestion, mainOutput, mainPR, mainApprove}, main) && !slices.Contains(allowed, main) {
			t.Errorf("%s: the main action %s is not allowed (%v)", state, main, allowed)
		}
		for _, id := range runControls {
			_, why := v.Unavailable[id]
			if why == slices.Contains(allowed, id) {
				t.Errorf("%s: %s allowed %v, unavailable reason %v; want exactly one", state, id, slices.Contains(allowed, id), why)
			}
		}
		// Every step's Re-run from here is offered or says why not, and a
		// read-only step is never told it isn't one.
		for _, n := range v.Graph.Nodes {
			offered := slices.ContainsFunc(n.Actions, func(a action) bool { return a.ID == actionResumeFrom })
			why := n.Unavailable[actionResumeFrom]
			if offered == (why != "") {
				t.Errorf("%s: step %s offers re-run %v with reason %q; want exactly one", state, n.ID, offered, why)
			}
			if slices.Contains(n.Badges, badgeReadOnly) && strings.Contains(why, "read-only") {
				t.Errorf("%s: read-only step %s says %q", state, n.ID, why)
			}
		}
	}
}

// A read-only step the run can't go back to says why: one a running run
// hasn't reached gets the engine's own refusal, as it would once the run
// stopped, and an ended run never goes back. A reached one in a running run
// is TestRerunFromOnceStopped's.
func TestRerunFromReason(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"running":   "The run can't be rewound to that node: the run has not reached review.",
		"completed": "An ended run can't go back to a step. Re-run it instead.",
		"abandoned": "An ended run can't go back to a step. Re-run it instead.",
	}
	for state, reason := range want {
		var v graphView
		readFixture(t, "status-"+state, &struct{ Result *graphView }{&v})
		found := false
		for _, n := range v.Graph.Nodes {
			// A reached one in a running run, such as develop-issue's
			// criteria check before the implementation (#68), is
			// TestRerunFromOnceStopped's.
			if slices.Contains(n.Badges, badgeReadOnly) && (state != "running" || n.State == nodePending) {
				found = true
				if got := n.Unavailable[actionResumeFrom]; got != reason {
					t.Errorf("%s: read-only step %s says %q, want %q", state, n.ID, got, reason)
				}
			}
		}
		if !found {
			t.Errorf("%s: no read-only step", state)
		}
	}
}

// A quota-parked run's state line says when its account resets, whether
// the park's data is the run's own or read back from its state.
func TestQuotaStateLine(t *testing.T) {
	t.Parallel()
	at := "2026-03-04T05:06:00Z"
	local := time.Date(2026, 3, 4, 5, 6, 0, 0, time.UTC).Local().Format("2006-01-02 15:04 MST")
	for _, data := range []any{runs.QuotaPark{ResetsAt: at, Structured: true}, map[string]any{"resets_at": at, "structured": true}} {
		info := runs.Info{Status: string(model.ParkQuota), Park: &model.Park{Kind: model.ParkQuota, Data: data}}
		if got, want := stateLine(info, runFacts{stepLabel: "Implement"}), "Out of quota at Implement until "+local; got != want {
			t.Errorf("data %T: state %q, want %q", data, got, want)
		}
	}
	info := runs.Info{Status: string(model.ParkQuota), Park: &model.Park{Kind: model.ParkQuota, Data: runs.QuotaPark{}}}
	if got := stateLine(info, runFacts{stepLabel: "Implement"}); got != "Out of quota at Implement" {
		t.Errorf("no reset time: state %q", got)
	}
}

// A completed run whose summary names a pull request views it; one left with
// things to do says how many. ProdCaptain doesn't know whether the pull request
// is still open, so nothing says it is; a merge it knows of says merged
// (#203).
func TestNextStepCompletedWithPR(t *testing.T) {
	t.Parallel()
	info := runs.Info{Status: runs.Completed, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
	s := &review.Summary{PR: &review.PR{Number: 8, URL: "https://github.com/example/sample/pull/8"}}
	s.Handoff = &review.HandoffOutput{OperatorActions: []string{"merge it", "tell the team"}}
	for _, c := range []struct {
		merged      bool
		head, state string
	}{
		{false, "Done. It opened pull request #8", "Opened pull request #8"},
		{true, "Done. The pull request is merged", "Pull request merged"},
	} {
		f := runFacts{summary: s, merged: c.merged}
		n := nextStepOf(info, f)
		if n.Main == nil || n.Main.ID != mainPR || n.Main.Label != "View pull request" || n.Main.URL != s.PR.URL || n.Headline != c.head || n.Line != "2 things are left for you to do." {
			t.Errorf("merged %v: next step %+v; want %q, View pull request with its URL, and 2 things to do", c.merged, n, c.head)
		}
		if got := stateLine(info, f); got != c.state {
			t.Errorf("merged %v: state line %q, want %q", c.merged, got, c.state)
		}
		if strings.Contains(strings.ToLower(n.Headline+" "+n.Line+" "+stateLine(info, f)), "is open") {
			t.Errorf("merged %v: %q says the pull request is open", c.merged, n.Headline)
		}
	}
}

// J1b.8: a completed onboarding hands off: its main action opens Start a run
// on the chosen issue's Develop issue, prefilled, and the line says more
// next actions are in the output, each with the command that starts it. Only
// a completed onboard-project run has next actions.
func TestNextStepHandsOff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	n := onboarding.Next{V: 1, Actions: []onboarding.Action{
		{ID: "handoff", Label: "Develop issue #9", Workflow: onboarding.DevelopIssue, Values: map[string]string{"issue": "9"}, Why: "The issue you chose."},
		{ID: "doc-triage", Label: "Doc triage", Workflow: onboarding.DocTriage, Why: "1 stale document."},
		{ID: "contract-change-1", Label: "Feature intake", Workflow: onboarding.FeatureIntake, Values: map[string]string{"goal": "Approve Bob's set"}, Why: "A change."},
	}}
	data, _ := json.Marshal(n)
	if err := os.MkdirAll(filepath.Join(dir, onboarding.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, onboarding.Dir, onboarding.NextFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	info := runs.Info{Status: runs.Completed, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
	info.Workflow, info.Dir = onboardProject, dir
	next := runNext(info)
	step := nextStepOf(info, runFacts{next: next})
	if m := step.Main; m == nil || m.ID != mainStart || m.Workflow != onboarding.DevelopIssue || m.Values["issue"] != "9" || m.Label != "Develop issue #9" {
		t.Errorf("main action %+v; want Start a run on develop-issue, prefilled with issue 9", step.Main)
	}
	if step.Headline != "Done. Next: Develop issue #9" || step.Line != "The issue you chose. 2 more next actions are in the output." {
		t.Errorf("next step %q / %q", step.Headline, step.Line)
	}
	var commands []string
	for _, a := range next {
		commands = append(commands, a.command())
	}
	if want := []string{"prodcaptain run develop-issue issue=9", "prodcaptain run doc-triage", `prodcaptain run feature-intake 'goal=Approve Bob'\''s set'`}; !slices.Equal(commands, want) {
		t.Errorf("commands %q; want %q", commands, want)
	}
	if next[1].Values == nil {
		t.Error("an action with no values has nil values; want an empty map, as the view model's JSON object")
	}
	for _, other := range []runs.Info{{Status: runs.Failed}, {Status: runs.Completed}} {
		other.Workflow, other.Dir = onboardProject, dir
		if other.Status == runs.Completed {
			other.Workflow = "develop-issue"
		}
		if got := runNext(other); got != nil {
			t.Errorf("%s %s has next actions %v; want none", other.Status, other.Workflow, got)
		}
	}
}

// #66: a completed run whose first next action is Save the contracts tells the
// operator, when it published issues, to save the documents before delivering
// them; without a publication or without issues, the sentence is absent.
func TestNextStepSaysSaveBeforeDelivering(t *testing.T) {
	t.Parallel()
	const sentence = "Save the documents the run left uncommitted before delivering them."
	info := runs.Info{Status: runs.Completed, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
	save := []nextAction{{ID: onboarding.SaveID, Label: "Save the contracts", Workflow: onboarding.SaveWorkflow, Why: "Feature intake wrote 1 file."}}
	published := &publish.Result{Created: 1, Reused: 1, Issues: []publish.ResultIssue{{ItemID: "a"}, {ItemID: "b"}}}
	for _, tt := range []struct {
		name string
		pub  *publish.Result
		want string
	}{
		{"issues published", published, "2 issues are published. " + sentence + " Feature intake wrote 1 file."},
		{"no publication", nil, "Feature intake wrote 1 file."},
		{"no issues", &publish.Result{Drafted: true}, "Feature intake wrote 1 file."},
	} {
		step := nextStepOf(info, runFacts{next: save, publication: tt.pub})
		if step.Line != tt.want {
			t.Errorf("%s: line %q; want %q", tt.name, step.Line, tt.want)
		}
	}
}

// A main action that is a command the run doesn't allow is not offered.
func TestNextStepNeedsTheAction(t *testing.T) {
	t.Parallel()
	info := runs.Info{Status: runs.Failed, Actions: []string{runs.ActionResume}}
	if n := nextStepOf(info, runFacts{}); n.Main != nil {
		t.Errorf("a failed run that can't re-run offers %+v", n.Main)
	}
	parked := runs.Info{Status: string(model.ParkApproval), Park: &model.Park{Kind: model.ParkApproval}, Actions: []string{runs.ActionStop}}
	if n := nextStepOf(parked, runFacts{}); n.Main != nil {
		t.Errorf("a gate that can't be approved offers %+v", n.Main)
	}
}

// #93: a run that failed because its CLI refused a role's model shows its
// recorded resume on another model; any other failure doesn't.
func TestNextStepShowsTheModelResume(t *testing.T) {
	t.Parallel()
	resume := "prodcaptain resume r1 --role reviewer --model <model>"
	refused := runs.Info{Run: runs.Run{ID: "r1"}, Status: runs.Failed, Reason: "the CLI refused gpt-5.6-terra, the model of the role reviewer",
		Next: resume, ModelRefused: &model.ModelRefusal{Role: "reviewer", Model: "gpt-5.6-terra"}, Actions: []string{runs.ActionResume, runs.ActionRerun}}
	if n := nextStepOf(refused, runFacts{}); !strings.HasSuffix(n.Line, " To go on with another model of your choice: `"+resume+"`.") {
		t.Errorf("a refused model: line %q; want it to end with %q", n.Line, resume)
	}
	other := refused
	other.ModelRefused, other.Next = nil, "fix the checks"
	if n := nextStepOf(other, runFacts{}); strings.Contains(n.Line, "another model") {
		t.Errorf("another failure: line %q; want no model resume", n.Line)
	}
}

// A run its worktree blocks has Recover the worktree as its main action, its
// argv `recover <run>`; a stale registration on its branch, removing it, with
// --remove-stale; a milestone run that failed because its worktree can't be
// cleaned, Recover too (J5.10, #319).
func TestNextStepRecoversTheWorktree(t *testing.T) {
	t.Parallel()
	blocked := func(data any) runs.Info {
		park := &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "worktree.clean: the worktree has 1 changed or untracked paths: a.txt (untracked)", Data: data}
		info := runs.Info{Run: runs.Run{ID: "r1"}, Status: string(model.ParkBlocked), Park: park, Actions: []string{runs.ActionResume, runs.ActionStop, runs.ActionAbandon}}
		if b, ok := runs.BlockerOf(info); ok {
			if b.Stale {
				info.Actions = append([]string{runs.ActionRemoveStale}, info.Actions...)
			} else {
				info.Actions = append([]string{runs.ActionRecover}, info.Actions...)
			}
		}
		return info
	}
	failed := runs.Info{Run: runs.Run{ID: "r1"}, Status: runs.Failed, Reason: "after #3, the worktree can't be cleaned: boom",
		Next: "Recover the worktree (`prodcaptain recover r1`), which saves its changes", Actions: []string{runs.ActionRecover, runs.ActionResume, runs.ActionRerun, runs.ActionAbandon}}
	type recoverCase struct {
		info           runs.Info
		main           string
		argv           []string
		headline, name string
	}
	for _, tt := range []recoverCase{
		{blocked(map[string]any{"recover": true}), runs.ActionRecover, []string{"recover", "r1"}, "its worktree isn't clean", "a worktree that isn't clean"},

		{blocked(runs.Blocker{Recover: true, Branch: "feat/x", Checkout: "/w/other"}), runs.ActionRecover, []string{"recover", "r1"}, "another checkout is on its branch", "a live checkout on the branch"},

		{blocked(runs.Blocker{Recover: true, Branch: "feat/x", Checkout: "/w/gone", Stale: true}), runs.ActionRemoveStale, []string{"recover", "r1", "--remove-stale"}, "a stale registration holds its branch", "a stale registration on the branch"},

		{failed, runs.ActionRecover, []string{"recover", "r1"}, "its worktree blocks it", "a milestone run's worktree that can't be cleaned"},
	} {
		name := tt.name
		t.Run(name, func(t *testing.T) {
			n := nextStepOf(tt.info, runFacts{})
			if n.Main == nil || n.Main.ID != tt.main || !strings.Contains(n.Headline, tt.headline) {
				t.Fatalf("next step %+v; want %s as the main action, and a headline with %q", n, tt.main, tt.headline)
			}
			var argv []string
			for _, a := range runActions(tt.info) {
				if a.ID == tt.main {
					argv = a.Argv
				}
			}
			if !slices.Equal(argv, tt.argv) || !isCommand(argv) {
				t.Errorf("the action's argv %q; want %q, a CLI command", argv, tt.argv)
			}
		})
	}
	// A blocked run of any other cause keeps Resume.
	other := runs.Info{Run: runs.Run{ID: "r1"}, Status: string(model.ParkBlocked), Park: &model.Park{Kind: model.ParkBlocked, Reason: "boom"},
		Actions: []string{runs.ActionResume}}
	if n := nextStepOf(other, runFacts{}); n.Main == nil || n.Main.ID != runs.ActionResume {
		t.Errorf("another blocked run's main action %+v; want Resume", n.Main)
	}
}

// The Ready to start list starts with the project, then each prerequisite
// in plain words; while one fails, the start button and the list's mark name
// its fix.
func TestReadiness(t *testing.T) {
	t.Parallel()
	w := homeWorkflow{Workflow: runs.Workflow{Name: "develop-issue"}, Ready: false, Checks: []doctor.Result{
		{ID: "platform", Status: doctor.StatusOK},
		{ID: "tool.gh", Status: doctor.StatusProblem, Problems: []doctor.Problem{{Message: "no gh", Fix: "install gh"}}},
		// A check with two problems shows both fixes.
		{ID: "profiles", Status: doctor.StatusProblem, Problems: []doctor.Problem{{Message: "a", Fix: "fix a"}, {Message: "b", Fix: "fix b"}}},
	}}
	describeWorkflow(&w, nil, nil)
	labels := func(w homeWorkflow) []string {
		var out []string
		for _, r := range w.Readiness {
			var fixes []string
			for _, p := range r.Problems {
				fixes = append(fixes, p.Fix)
			}
			out = append(out, r.Label+":"+r.Status+":"+strings.Join(fixes, "|"))
		}
		return out
	}
	want := []string{"Project profile found:ok:", "This Mac can run ProdCaptain:ok:", "gh is installed:problem:install gh", "Project profiles are valid:problem:fix a|fix b"}
	if got := labels(w); !slices.Equal(got, want) {
		t.Errorf("readiness %v, want %v", got, want)
	}
	if w.Title != "Develop an issue" || w.Start != "Install gh first" || w.NotReady != "Needs gh" {
		t.Errorf("title %q, start %q, mark %q", w.Title, w.Start, w.NotReady)
	}
	noProject := homeWorkflow{Workflow: runs.Workflow{Name: "x"}}
	describeWorkflow(&noProject, &doctor.Problem{Message: "no profile", Fix: "prodcaptain profile import <earlier-profile.json>"}, nil)
	if noProject.Start != "Open the project first" || noProject.Readiness[0].Problems[0].Fix != "prodcaptain profile import <earlier-profile.json>" || noProject.Title != "x" {
		t.Errorf("without a project: %+v", noProject)
	}
	// The sign-in checks, when read, come last, under the names of what they
	// check; a failed one shows its fix, and leaves starting as it was.
	ready := homeWorkflow{Workflow: runs.Workflow{Name: "run-skill"}, Ready: true}
	signIns := []doctor.Result{
		{ID: doctor.GHAuthCheck, Status: doctor.StatusOK},
		{ID: doctor.SignInCheck, Status: doctor.StatusProblem, Problems: []doctor.Problem{{Message: "claude 1: signed out", Fix: "prodcaptain account login claude 1", Action: []string{"account", "login", "claude", "1"}}}},
	}
	describeWorkflow(&ready, nil, signIns)
	if got, want := labels(ready), []string{"Project profile found:ok:", "GitHub is connected:ok:", "Your agent accounts are signed in:problem:prodcaptain account login claude 1"}; !slices.Equal(got, want) {
		t.Errorf("readiness %v, want %v", got, want)
	}
	if ready.Start != "Start" || ready.NotReady != "" {
		t.Errorf("a ready workflow: start %q, mark %q", ready.Start, ready.NotReady)
	}
}

// The recorded gate lists each document with its kind and change, and the
// base text the diff editor opens against; Home counts the waiting runs and
// says what each workflow is in plain words.
func TestGateAndHomeFixtures(t *testing.T) {
	t.Parallel()
	var v graphView
	readFixture(t, "status-approval", &struct{ Result *graphView }{&v})
	if v.Gate == nil || v.Gate.Approve == nil {
		t.Fatalf("gate %+v; want one with its approve action", v.Gate)
	}
	var got []string
	for _, d := range v.Gate.Documents {
		base := "no base"
		if d.Base != nil {
			base = strings.TrimSpace(*d.Base)
		}
		got = append(got, strings.Join([]string{d.Path, d.Kind, d.Change, d.Open, base}, " "))
	}
	want := []string{
		"docs/architecture.md contract changed diff v1",
		"docs/journeys.md reference unchanged file no base",
		"docs/adr/ADR-001-new.md contract new diff ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("gate documents %q, want %q", got, want)
	}
	var home homeView
	readFixture(t, "home", &struct{ Result *homeView }{&home})
	if home.Waiting != len(home.Runs.Waiting) || home.Waiting == 0 {
		t.Errorf("home waits on %d, and lists %d waiting", home.Waiting, len(home.Runs.Waiting))
	}
	for _, w := range home.Workflows {
		// A setup workflow makes the profile, so its list has no project item.
		if w.Title == "" || w.Start == "" || len(w.Readiness) == 0 || (w.Readiness[0].ID == "project") == w.Setup {
			t.Errorf("workflow %s: title %q, start %q, readiness %+v", w.Name, w.Title, w.Start, w.Readiness)
		}
	}
}

// A journeys document changed since its approval shows the drift banner,
// naming the open issues that cite it.
func TestJourneyDrift(t *testing.T) {
	t.Parallel()
	j := homeJourneys{Approval: &journeyApproval{State: approvalChanged}, List: []journey{
		{ID: "J1", CitedBy: []citation{{Kind: "issue", Number: 62, State: "open"}, {Kind: "pr", Number: 8, State: "open"}}},
		{ID: "J2", CitedBy: []citation{{Kind: "issue", Number: 58, State: "open"}, {Kind: "issue", Number: 3, State: "closed"}}},
	}}
	d := driftOf(j)
	if d == nil || d.Line != "Cited by issues #58 and #62." || !slices.Equal(d.CitedBy, []int{58, 62}) {
		t.Errorf("drift %+v", d)
	}
	j.Approval.State = approvalApproved
	if driftOf(j) != nil {
		t.Error("an approved document shows the drift banner")
	}
}

// A changed document whose text before the run git can't give opens as a
// file, saying why, never as a diff against an empty text that would show it
// as new: here the manifest names a base commit the checkout doesn't have.
func TestGateWithoutItsBase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	manifest := `{"base_git_sha": "` + strings.Repeat("1", 40) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "m.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	park := &model.Park{Kind: model.ParkApproval, Data: map[string]any{
		"manifest": "m.json",
		"docs":     []any{map[string]any{"path": "docs/architecture.md", "changed": true}},
	}}
	g := gateViewOf(runs.Info{Worktree: dir, Park: park}, nil, nil)
	d := g.Documents[0]
	if d.Open != "file" || d.Base != nil || d.Note != noBase || d.Change != docChanged || g.BaseGitSHA != "" {
		t.Errorf("document %+v, base %q; want a changed one that opens as a file with the reason", d, g.BaseGitSHA)
	}
}

// R3-1, R3-2 (J3b.7): the gate of Approve and merge shows each document as
// the merge would leave it, against the base branch, never the worktree's
// file, which is the milestone run's: here it holds another text, and lacks
// a document the pull request adds. A document whose text can't be read
// opens nothing. The view names the pull request, the commits added since
// the head readiness approved, and the documents it deletes.
func TestGateOfAPullRequest(t *testing.T) {
	t.Parallel()
	worktree, _ := gittest.Clone(t)
	write := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(worktree, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(worktree, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/journeys.md", "# User journeys\n\n## Open questions\n\n- On the base branch?\n")
	gittest.Git(t, worktree, "add", "docs")
	gittest.Git(t, worktree, "commit", "-q", "-m", "base")
	base := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "HEAD"))
	merged := "# User journeys\n\n## Open questions\n\n- In the merge?\n"
	write("docs/journeys.md", merged)
	write("docs/adr/ADR-9.md", "# ADR-9\n")
	gittest.Git(t, worktree, "add", "docs")
	gittest.Git(t, worktree, "commit", "-q", "-m", "the pull request")
	tree := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "HEAD^{tree}"))
	// The worktree is the milestone run's: back on the base branch, with an
	// edit of its own.
	gittest.Git(t, worktree, "checkout", "-q", "--detach", base)
	write("docs/journeys.md", "the worktree's own text\n")

	dir := t.TempDir()
	rev := `{"pr": 7, "url": "https://github.com/o/r/pull/7", "repo": "o/r", "base": "main", "base_sha": "` + base + `", "head": "` + strings.Repeat("b", 40) + `", "tree": "` + tree + `", "docs": ["docs/journeys.md", "docs/adr/ADR-9.md"], "deleted": ["docs/old.md"]}`
	if err := os.WriteFile(filepath.Join(dir, contract.PRFile), []byte(rev), 0o600); err != nil {
		t.Fatal(err)
	}
	park := &model.Park{Kind: model.ParkApproval, Data: map[string]any{
		"manifest": "m.json", "since": "approved", "git_sha": strings.Repeat("b", 40),
		"docs": []any{
			map[string]any{"role": "user_journey", "path": "docs/journeys.md", "changed": true},
			map[string]any{"role": "adr", "path": "docs/adr/ADR-9.md", "changed": true},
			map[string]any{"role": "architecture", "path": "docs/gone.md", "changed": true},
		},
		"pr": map[string]any{"number": 7, "url": "https://github.com/o/r/pull/7", "head": strings.Repeat("b", 40), "ready_head": strings.Repeat("a", 40),
			"since": []any{"bbbbbbb Edit the journeys again"}, "deleted": []any{"docs/old.md"}},
	}}
	info := runs.Info{Dir: dir, Worktree: worktree, Project: "p", Park: park}
	g := gateViewOf(info, nil, nil)
	if len(g.Documents) != 3 {
		t.Fatalf("documents = %+v, want 3", g.Documents)
	}
	// No milestone run records the pull request: its explanation can't be
	// established, and the documents show as before (#321).
	if g.Explanation != nil || g.ExplanationLine != "" {
		t.Errorf("explanation = %+v, line %q; want none", g.Explanation, g.ExplanationLine)
	}
	j, adr, gone := g.Documents[0], g.Documents[1], g.Documents[2]
	if j.Open != "diff" || j.Change != docChanged || j.File != "" || j.Text == nil || *j.Text != merged || j.Base == nil || !strings.Contains(*j.Base, "On the base branch?") {
		t.Errorf("journeys = %+v; want a diff of the base branch's text against the merge's, with no worktree file", j)
	}
	if !slices.Equal(j.OpenQuestions, []string{"In the merge?"}) {
		t.Errorf("open questions = %q, want the merge's", j.OpenQuestions)
	}
	if adr.Open != "diff" || adr.Change != docNew || adr.Text == nil || *adr.Text != "# ADR-9\n" || adr.Base == nil || *adr.Base != "" {
		t.Errorf("ADR-9 = %+v; want a new document, opened from the merge", adr)
	}
	if gone.Open != "none" || gone.File != "" || gone.Text != nil || gone.Note != noMerge {
		t.Errorf("a document the merge lacks = %+v; want it to open nothing, saying why", gone)
	}
	if g.PR == nil || g.PR.Number != 7 || g.PR.ReadyHead != strings.Repeat("a", 40) || !slices.Equal(g.PR.Since, []string{"bbbbbbb Edit the journeys again"}) || !slices.Equal(g.PR.Deleted, []string{"docs/old.md"}) {
		t.Errorf("pr = %+v; want #7 with the commits since its ready head and the deleted document", g.PR)
	}
	if strings.Contains(g.Line, "since you last approved") || g.BaseGitSHA != base {
		t.Errorf("line %q, base %q; want the merge's line, against %s", g.Line, g.BaseGitSHA, base)
	}

	// #321: the milestone run that delivered #7, for issue 42, has its round's
	// explanation, of two issues on one journey: the gate shows issue 42's
	// part above the documents, which stay as they were.
	mdir, odir := t.TempDir(), t.TempDir()
	writeJSON := func(dir, name string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(mdir, milestone.LedgerFile, milestone.Ledger{V: 1, Items: []milestone.Item{
		{Issue: 41, State: milestone.StateMerged, PR: &milestone.PR{Number: 6}},
		{Issue: 42, State: milestone.StateWaitingApproval, PR: &milestone.PR{Number: 7}},
	}})
	ours := contract.Explained{Issue: 42, Title: "Restart the VM", URL: "https://github.com/o/r/issues/42", Journey: "J5 — See and steer runs",
		Step: "J5.11 — Restart a project's VM", Change: contract.ChangeAdded, Today: "No step.", TodaySource: contract.SourceContract,
		After: "Restart the VM on the run.", Why: "A way back from a stopped VM."}
	writeJSON(mdir, milestone.RoundFile, milestone.Round{V: 1, Needed: true, Explanation: []contract.Explained{
		{Issue: 41, Journey: "J5 — See and steer runs", Step: "J5.7", Change: contract.ChangeChanged, Today: "a", TodaySource: contract.SourceVerified, After: "b", Why: "c"},
		ours,
	}})
	// Another project's milestone run, listed first, also records a pull
	// request #7, for its own issue 43 with its own explanation: the gate
	// must not show it.
	writeJSON(odir, milestone.LedgerFile, milestone.Ledger{V: 1, Items: []milestone.Item{
		{Issue: 43, State: milestone.StateWaitingApproval, PR: &milestone.PR{Number: 7}},
	}})
	writeJSON(odir, milestone.RoundFile, milestone.Round{V: 1, Needed: true, Explanation: []contract.Explained{
		{Issue: 43, Title: "Another project's issue", Journey: "J1 — Another journey", Step: "J1.2 — Another step", Change: contract.ChangeChanged,
			Today: "theirs today", TodaySource: contract.SourceVerified, After: "theirs after", Why: "theirs"},
	}})
	all := []runs.Info{
		{ID: "m-other", Workflow: milestone.Workflow, Project: "another", Dir: odir},
		{ID: "m-1", Workflow: milestone.Workflow, Project: "p", Dir: mdir},
	}
	g = gateViewOf(info, nil, all)
	if len(g.Explanation) != 1 || g.Explanation[0] != ours || g.ExplanationLine != fmt.Sprintf(explainedPRLine, 42) {
		t.Errorf("explanation = %+v, line %q; want issue 42's part of the round's, introduced as the round's", g.Explanation, g.ExplanationLine)
	}
	if len(g.Documents) != 3 || g.PR == nil || g.PR.Number != 7 {
		t.Errorf("documents %+v, pr %+v; want them as without the explanation", g.Documents, g.PR)
	}
}

// #321: the gate shows, above the diffs, the explanation the run kept for the
// manifest at the sha256 it approves; one kept for another revision, as
// before a redraft, or none, as in a run that saved none, shows nothing, and
// the documents as before.
func TestGateExplanationOfItsRevision(t *testing.T) {
	t.Parallel()
	dir, worktree := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	sum := strings.Repeat("a", 64)
	park := &model.Park{Kind: model.ParkApproval, Data: map[string]any{
		"manifest": "m.json", "manifest_sha256": sum,
		"docs": []any{map[string]any{"role": "user_journey", "path": "docs/journeys.md", "changed": true}},
	}}
	info := runs.Info{Dir: dir, Worktree: worktree, Park: park}
	if g := gateViewOf(info, nil, nil); g.Explanation != nil || g.ExplanationLine != "" || len(g.Documents) != 1 {
		t.Fatalf("a run that kept none: explanation %+v, line %q, documents %+v; want none, and the document", g.Explanation, g.ExplanationLine, g.Documents)
	}
	entry := contract.Explained{Issue: 289, Title: "See which runs need the operator", Journey: "J5 — See and steer runs", Step: "J5.7 — See which runs need the operator",
		Change: contract.ChangeChanged, Today: "Waiting for you lists runs that need the operator to act.", TodaySource: contract.SourceVerified,
		After: "A completed run with unconfirmed criteria also appears there.", Why: "The operator finds the checks that still need a decision."}
	keep := func(manifest string) {
		t.Helper()
		data, err := json.Marshal(map[string]any{"manifest_sha256": manifest, "explanation": []contract.Explained{entry}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, contract.ExplanationFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keep(strings.Repeat("b", 64))
	if g := gateViewOf(info, nil, nil); g.Explanation != nil {
		t.Errorf("an explanation of another revision = %+v; want none", g.Explanation)
	}
	keep(sum)
	g := gateViewOf(info, nil, nil)
	if len(g.Explanation) != 1 || g.Explanation[0] != entry || g.ExplanationLine != explainedLine || len(g.Documents) != 1 {
		t.Errorf("explanation %+v, line %q, documents %+v; want the revision's explanation above the document", g.Explanation, g.ExplanationLine, g.Documents)
	}
}

// #192: at the contracts gate, the journeys document has its open questions
// and what no journey covers beside it, as the document says them; another
// document has neither.
func TestGateShowsJourneysOpenQuestions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	doc := "# User journeys\n\n## J1 — Lend\n\n## Open questions\n\n- Who returns the item?\n- " + journeys.CoveragePrefix + "listing the loans\n"
	for path, text := range map[string]string{"docs/journeys.md": doc, "docs/architecture.md": "## Open questions\n\n- Not a journey's\n"} {
		if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	park := &model.Park{Kind: model.ParkApproval, Data: map[string]any{"docs": []any{
		map[string]any{"role": "user_journey", "path": "docs/journeys.md", "changed": true},
		map[string]any{"role": "architecture", "path": "docs/architecture.md", "changed": true},
	}}}
	for _, since := range []string{"", "approved"} {
		park.Data.(map[string]any)["since"] = since
		g := gateViewOf(runs.Info{Worktree: dir, Park: park}, nil, nil)
		j, a := g.Documents[0], g.Documents[1]
		if !slices.Equal(j.OpenQuestions, []string{"Who returns the item?"}) || !slices.Equal(j.NotCovered, []string{"listing the loans"}) {
			t.Errorf("since %q: the journeys document has open questions %v and not covered %v", since, j.OpenQuestions, j.NotCovered)
		}
		if a.OpenQuestions != nil || a.NotCovered != nil {
			t.Errorf("since %q: the architecture has %v and %v; want neither", since, a.OpenQuestions, a.NotCovered)
		}
	}
}

// runs --json lists each run with the display status, the sentence and the
// next step Home's rows give it: the one shared function decides them.
func TestRunsListLikeHome(t *testing.T) {
	t.Parallel()
	var list []listedRun
	readFixture(t, "runs", &struct{ Result *[]listedRun }{&list})
	var home homeView
	readFixture(t, "home", &struct{ Result *homeView }{&home})
	rows := map[string]runRow{}
	for _, g := range home.Sidebar.Groups {
		for _, r := range g.Runs {
			rows[r.RunID] = r
		}
	}
	matched := 0
	for _, r := range list {
		if r.DisplayStatus == "" || r.NextStep.Headline == "" || r.Title == "" {
			t.Errorf("%s: display %q, next step %+v, title %q", r.ID, r.DisplayStatus, r.NextStep, r.Title)
		}
		if row, ok := rows[r.ID]; ok {
			matched++
			if row.DisplayStatus != r.DisplayStatus || row.State != r.State || row.NextStep.Headline != r.NextStep.Headline || row.NextStep.Line != r.NextStep.Line {
				t.Errorf("%s: runs gives %q %q %+v, Home %q %q %+v", r.ID, r.DisplayStatus, r.State, r.NextStep, row.DisplayStatus, row.State, row.NextStep)
			}
		}
	}
	if matched == 0 {
		t.Error("no run of runs.json is on Home's sidebar")
	}
	// Each recorded run's next step reads the same in its row as on its own
	// screen: the step's label and its place among the steps.
	compared := 0
	for _, state := range runStates {
		var v graphView
		readFixture(t, "status-"+state, &struct{ Result *graphView }{&v})
		row, ok := rows["run-"+state]
		if !ok {
			continue
		}
		compared++
		if row.NextStep.Headline != v.NextStep.Headline || row.NextStep.Line != v.NextStep.Line {
			t.Errorf("%s: Home's row says %q / %q, its screen %q / %q", state, row.NextStep.Headline, row.NextStep.Line, v.NextStep.Headline, v.NextStep.Line)
		}
	}
	if compared < len(runStates)/2 {
		t.Errorf("compared %d of %d recorded runs with their rows", compared, len(runStates))
	}
}

// The readiness read adds the sign-in checks to every workflow's list, last;
// the plain Home read, which every watch line asks for, doesn't run them.
func TestReadinessRead(t *testing.T) {
	t.Parallel()
	ids := func(name string) [][]string {
		var home homeView
		readFixture(t, name, &struct{ Result *homeView }{&home})
		var out [][]string
		for _, w := range home.Workflows {
			var l []string
			for _, r := range w.Readiness {
				l = append(l, r.ID)
			}
			out = append(out, l)
		}
		return out
	}
	for i, l := range ids("home-readiness") {
		if n := len(l); n < 2 || l[n-2] != doctor.GHAuthCheck || l[n-1] != doctor.SignInCheck {
			t.Errorf("home-readiness workflow %d: readiness %v; want the sign-in checks last", i, l)
		}
	}
	for i, l := range ids("home") {
		if slices.Contains(l, doctor.GHAuthCheck) || slices.Contains(l, doctor.SignInCheck) {
			t.Errorf("home workflow %d: readiness %v runs a sign-in check", i, l)
		}
	}
}

// #191: a completed setup run's first next action, saving its contracts, is
// its main action: Save starts save-contracts, and a pull request is a link;
// a Save that would be refused, with a file changed since the run, starts
// nothing and opens the output with its reason (R1-3).
func TestNextStepSavesTheContracts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		first onboarding.Action
		want  string
	}{
		{"uncommitted", onboarding.Action{ID: onboarding.SaveID, Label: "Save the contracts", Workflow: onboarding.SaveWorkflow, Values: map[string]string{"run": "run-1"}}, mainSave},
		{"changed", onboarding.Action{ID: onboarding.SaveID, Label: "Save the contracts", Values: map[string]string{}}, mainOutput},
		{"saved", onboarding.Action{ID: onboarding.SaveID, Label: "Merge the contracts' pull request", URL: "https://github.com/o/r/pull/12"}, mainPR},
	} {
		dir := t.TempDir()
		data, _ := json.Marshal(onboarding.Next{V: 1, Actions: []onboarding.Action{c.first, {ID: "handoff", Label: "Develop issue #9", Workflow: onboarding.DevelopIssue, Values: map[string]string{"issue": "9"}}}})
		if err := os.MkdirAll(filepath.Join(dir, onboarding.Dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, onboarding.Dir, onboarding.NextFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
		info := runs.Info{Status: runs.Completed, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
		info.Workflow, info.Dir = onboardProject, dir
		m := nextStepOf(info, runFacts{next: runNext(info)}).Main
		got := "none"
		if m != nil {
			got = m.ID + " " + strings.Join(m.Argv, " ") + " " + m.URL
		}
		want := map[string]string{
			mainSave:   mainSave + " run save-contracts ",
			mainOutput: mainOutput + "  ",
			mainPR:     mainPR + "  https://github.com/o/r/pull/12",
		}[c.want]
		if got != want {
			t.Errorf("%s: main action %q; want %q", c.name, got, want)
		}
	}
}

// A failed run whose recorded next action reviews its open pull request again
// never leads to Re-run, which would repeat the whole delivery (J3.8, #326):
// it is ended first, as it holds the worktree, and then leads to review-pr on
// that pull request. Home and the sidebar don't end it, as only the run's
// screen asks to confirm. Any other failed run still leads to Re-run.
func TestNextStepReviewsThePRAgain(t *testing.T) {
	t.Parallel()
	const next = "end this run with `prodcaptain abandon r1`, then `prodcaptain run review-pr pr=12`: its review gives each one its outcome"
	for _, tt := range []struct {
		name, next, ledger string
		want               int
	}{
		{"the review again", next, `{"commits": [], "comments": [], "pr": {"number": 12, "url": "u"}}`, 12},
		{"a failed check", "fix its cause, then run it again with `prodcaptain rerun r1`", `{"commits": [], "comments": [], "pr": {"number": 12, "url": "u"}}`, 0},
		{"another pull request", next, `{"commits": [], "comments": [], "pr": {"number": 1, "url": "u"}}`, 0},
		{"no pull request", next, `{"commits": [], "comments": []}`, 0},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, deliver.LedgerFile), []byte(tt.ledger), 0o600); err != nil {
			t.Fatal(err)
		}
		info := runs.Info{Run: runs.Run{ID: "r1"}, Dir: dir, Status: runs.Failed, Reason: "not ready", Next: tt.next, Actions: []string{runs.ActionResume, runs.ActionRerun, runs.ActionAbandon}}
		f := runFacts{stepLabel: "Readiness", reviewPR: reviewAgainPR(info)}
		if f.reviewPR != tt.want {
			t.Errorf("%s: reviews PR %d again; want %d", tt.name, f.reviewPR, tt.want)
			continue
		}
		row := rowOf(info, f)
		if tt.want == 0 {
			if m := row.NextStep.Main; m == nil || m.ID != runs.ActionRerun || row.Inline != runs.ActionRerun {
				t.Errorf("%s: main %+v, inline %q; want Re-run", tt.name, m, row.Inline)
			}
			continue
		}
		if m := row.NextStep.Main; m == nil || m.ID != runs.ActionAbandon || row.Inline != "" || !strings.Contains(row.NextStep.Line, "pull request #12") {
			t.Errorf("%s: next step %+v, inline %q; want End this run, naming #12, on the run's screen alone", tt.name, row.NextStep, row.Inline)
		}
		info.Status, info.Actions = runs.Abandoned, []string{runs.ActionRerun, runs.ActionDelete}
		f.reviewPR = reviewAgainPR(info)
		if m := nextStepOf(info, f).Main; m == nil || m.ID != mainStart || m.Workflow != "review-pr" || m.Values["pr"] != "12" {
			t.Errorf("%s: once abandoned, main %+v; want review-pr of #12", tt.name, m)
		}
	}
}
