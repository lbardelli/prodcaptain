package app

import (
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/runs"
)

// Each recorded run shows the display status and the main action of the
// design's status table (J5.1): a main action that is a command is one the
// run allows, a running run has none, and every run control the run doesn't
// allow says when it becomes available.
func TestNextStepByStatus(t *testing.T) {
	t.Parallel()
	want := map[string][2]string{ // status: display status, main action
		"approval":         {displayWaiting, mainReview},
		"form":             {displayWaiting, mainQuestion},
		"terminal":         {displayWaiting, runs.ActionResume},
		"blocked":          {displayWaiting, runs.ActionResume},
		"quota":            {displayWaiting, runs.ActionResume},
		"running":          {displayRunning, ""},
		"interrupted":      {displayStopped, runs.ActionResume},
		"stopped":          {displayStopped, runs.ActionResume},
		"stopped-terminal": {displayStopped, runs.ActionResume},
		"failed":           {displayFailed, runs.ActionRerun},
		"failed-terminal":  {displayFailed, runs.ActionRerun},
		"completed":        {displayCompleted, mainOutput},
		"abandoned":        {displayAbandoned, runs.ActionRerun},
	}
	for _, state := range runStates {
		var v graphView
		readFixture(t, "status-"+state, &struct{ Result *graphView }{&v})
		w := want[state]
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
		if main != "" && !slices.Contains([]string{mainReview, mainQuestion, mainOutput, mainPR}, main) && !slices.Contains(allowed, main) {
			t.Errorf("%s: the main action %s is not allowed (%v)", state, main, allowed)
		}
		for _, id := range runControls {
			_, why := v.Unavailable[id]
			if why == slices.Contains(allowed, id) {
				t.Errorf("%s: %s allowed %v, unavailable reason %v; want exactly one", state, id, slices.Contains(allowed, id), why)
			}
		}
	}
}

// A completed run whose summary names a pull request opens it; one left with
// things to do says how many.
func TestNextStepCompletedWithPR(t *testing.T) {
	t.Parallel()
	info := runs.Info{Status: runs.Completed, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
	s := &review.Summary{PR: &review.PR{Number: 8, URL: "https://github.com/example/sample/pull/8"}}
	s.Handoff = &review.HandoffOutput{OperatorActions: []string{"merge it", "tell the team"}}
	n := nextStepOf(info, runFacts{summary: s})
	if n.Main == nil || n.Main.ID != mainPR || n.Main.URL != s.PR.URL || n.Line != "2 things are left for you to do." {
		t.Errorf("next step %+v; want Open pull request with its URL, and 2 things to do", n)
	}
	if got := stateLine(info, runFacts{summary: s}); got != "Pull request opened" {
		t.Errorf("state line %q", got)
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

// The Ready to start list starts with the project, then each prerequisite
// in plain words; while one fails, the start button and the list's mark name
// its fix.
func TestReadiness(t *testing.T) {
	t.Parallel()
	w := homeWorkflow{Workflow: runs.Workflow{Name: "develop-issue"}, Ready: false, Checks: []doctor.Result{
		{ID: "platform", Status: doctor.StatusOK},
		{ID: "tool.gh", Status: doctor.StatusProblem, Problems: []doctor.Problem{{Message: "no gh", Fix: "install gh"}}},
	}}
	describeWorkflow(&w, nil)
	var labels []string
	for _, r := range w.Readiness {
		labels = append(labels, r.Label+":"+r.Status+":"+r.Fix)
	}
	if want := []string{"Project profile found:ok:", "This Mac can run ProdCaptain:ok:", "GitHub is connected:problem:install gh"}; !slices.Equal(labels, want) {
		t.Errorf("readiness %v, want %v", labels, want)
	}
	if w.Title != "Develop an issue" || w.Start != "Connect GitHub first" || w.NotReady != "Needs GitHub" {
		t.Errorf("title %q, start %q, mark %q", w.Title, w.Start, w.NotReady)
	}
	noProject := homeWorkflow{Workflow: runs.Workflow{Name: "x"}}
	describeWorkflow(&noProject, &doctor.Problem{Message: "no profile", Fix: "prodcaptain profile import <oldfactory-profile.json>"})
	if noProject.Start != "Open the project first" || noProject.Readiness[0].Fix != "prodcaptain profile import <oldfactory-profile.json>" || noProject.Title != "x" {
		t.Errorf("without a project: %+v", noProject)
	}
	ready := homeWorkflow{Workflow: runs.Workflow{Name: "run-skill"}, Ready: true}
	if describeWorkflow(&ready, nil); ready.Start != "Start" || ready.NotReady != "" {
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
		if w.Title == "" || w.Start == "" || len(w.Readiness) == 0 || w.Readiness[0].ID != "project" {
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
