package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/runs"
)

// runsWithStatus is `prodcaptain runs --status <value> --json` in the world:
// the statuses of the runs it lists, or the error.
func runsWithStatus(t *testing.T, w *viewWorld, value string) ([]string, doc) {
	t.Helper()
	d := decode(t, w.call(t, w.repo, "runs", "--status", value))
	if d.Error != nil {
		return nil, d
	}
	var list []runs.Info
	if err := json.Unmarshal(d.Result, &list); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, i := range list {
		statuses = append(statuses, i.Status)
	}
	return statuses, d
}

// runs --status keeps the runs that show one of the statuses given, parked
// ones by their park's kind; no --status lists every run. A status no run
// shows is refused, naming the ones there are.
func TestRunsStatusFilter(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	got, _ := runsWithStatus(t, w, "abandoned,completed")
	slices.Sort(got)
	if want := []string{"abandoned", "completed"}; !slices.Equal(got, want) {
		t.Errorf("runs --status abandoned,completed lists %v, want %v", got, want)
	}
	got, _ = runsWithStatus(t, w, "form")
	// The develop-issue run at a question, the journey builder's, and the
	// two at an interactive step's question in the box (ADR-019).
	if want := []string{"form", "form", "form", "form"}; !slices.Equal(got, want) {
		t.Errorf("runs --status form lists %v, want %v: the four runs at a question", got, want)
	}
	d := decode(t, w.call(t, w.repo, "runs"))
	var all []runs.Info
	if err := json.Unmarshal(d.Result, &all); err != nil || len(all) != len(runStates)+1 {
		t.Errorf("runs lists %d runs (%v), want all %d", len(all), err, len(runStates)+1)
	}
	for _, bad := range []string{"parked", "abandoned,nope", ""} {
		args := []string{"runs", "--status", bad}
		d := decode(t, w.call(t, w.repo, args...))
		if bad == "" {
			// --status needs a value.
			if d.Error == nil || d.Error.Kind != KindInvalidInput {
				t.Errorf("runs --status with no value = %+v, want invalid_input", d.Error)
			}
			continue
		}
		if d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, "abandoned") {
			t.Errorf("runs --status %q = %+v, want invalid_input naming the statuses", bad, d.Error)
		}
	}
}

// delete removes only an abandoned or completed run's folder. Any other run
// is refused as active, with abandon (or, while it runs, stop) as the next
// action, and keeps its folder; so does every other run.
func TestDeleteOnlyClosedRuns(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	home := filepath.Join(w.vars["HOME"], ".prodcaptain")
	dirs := map[string]string{}
	for _, state := range runStates {
		dir, err := runs.Find(home, w.ids[state])
		if err != nil {
			t.Fatal(err)
		}
		dirs[state] = dir
	}
	for _, state := range runStates {
		id := w.ids[state]
		d := decode(t, w.call(t, w.repo, "delete", id))
		switch state {
		case "completed", "abandoned":
			var got deletedRun
			if err := json.Unmarshal(d.Result, &got); d.Error != nil || err != nil || !got.Deleted || got.RunID != id || got.Status != state {
				t.Errorf("delete of the %s run = %s, %+v (%v)", state, d.Result, d.Error, err)
			}
		default:
			next := "prodcaptain abandon " + id
			if state == "running" {
				next = "prodcaptain stop " + id
			}
			if d.Error == nil || d.Error.Kind != KindRunActive || d.Error.Next != next {
				t.Errorf("delete of the %s run = %+v, want run_active and %q", state, d.Error, next)
			}
		}
	}
	for state, dir := range dirs {
		_, err := os.Stat(filepath.Join(dir, runs.RunFile))
		if closed := state == "completed" || state == "abandoned"; closed != os.IsNotExist(err) {
			t.Errorf("the %s run's folder: %v; want it removed only for a closed run", state, err)
		}
	}
	if d := decode(t, w.call(t, w.repo, "delete", "../"+w.ids["running"])); d.Error == nil || d.Error.Kind != KindRunNotFound {
		t.Errorf("delete of a path = %+v, want run_not_found", d.Error)
	}
	if d := decode(t, w.call(t, w.repo, "delete")); d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("delete with no run = %+v, want invalid_input", d.Error)
	}
}

// The sidebar groups the project's runs by display status, each group with
// its count, newest first within it, and leaves out a group with no run.
// Each run keeps its actions, and shows at most one worded action of them.
// Home lists the runs waiting and in progress, and counts the waiting ones
// for the status bar (J5.7).
func TestSidebarGroupsRuns(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	var v homeView
	if err := json.Unmarshal(decode(t, w.call(t, w.repo, "home")).Result, &v); err != nil {
		t.Fatal(err)
	}
	groups := map[string][]string{}
	var labels []string
	for _, g := range v.Sidebar.Groups {
		labels = append(labels, fmt.Sprintf("%s (%d)", g.Label, g.Count))
		if g.Count != len(g.Runs) {
			t.Errorf("group %s counts %d of its %d runs", g.ID, g.Count, len(g.Runs))
		}
		for _, r := range g.Runs {
			if len(r.Actions) == 0 || r.State == "" || r.Title == "" {
				t.Errorf("group %s holds %+v, want a run with its actions, state and title", g.ID, r)
			}
			if r.Inline != "" && !slices.ContainsFunc(r.Actions, func(a action) bool { return a.ID == r.Inline }) {
				t.Errorf("run %s shows %s, which it doesn't allow", r.RunID, r.Inline)
			}
			groups[g.ID] = append(groups[g.ID], r.Status)
		}
	}
	want := []string{"Waiting for you (9)", "Running (1)", "Stopped or failed (5)", "Completed (1)", "Abandoned (1)"}
	if !slices.Equal(labels, want) {
		t.Errorf("groups %v, want %v", labels, want)
	}
	for id, statuses := range map[string][]string{
		"waiting":   {"approval", "blocked", "blocked", "form", "form", "form", "form", "quota", "terminal"},
		"running":   {"running"},
		"stopped":   {"failed", "failed", "interrupted", "stopped", "stopped"},
		"completed": {"completed"},
		"abandoned": {"abandoned"},
	} {
		got := slices.Sorted(slices.Values(groups[id]))
		if !slices.Equal(got, statuses) {
			t.Errorf("%s holds %v, want %v", id, got, statuses)
		}
	}
	// The inline action: Stop on a running run, the main action on a stopped
	// or failed one, none on the others.
	for _, g := range v.Sidebar.Groups {
		for _, r := range g.Runs {
			want := ""
			switch g.ID {
			case "running":
				want = "stop"
			case "stopped":
				want = r.NextStep.Main.ID
			}
			if r.Inline != want {
				t.Errorf("%s run %s shows %q inline, want %q", r.Status, r.RunID, r.Inline, want)
			}
		}
	}
	if v.Waiting != 9 || len(v.Runs.Waiting) != 9 || len(v.Runs.InProgress) != 6 {
		t.Errorf("waiting %d, Home lists %d waiting and %d in progress; want 9, 9 and 6", v.Waiting, len(v.Runs.Waiting), len(v.Runs.InProgress))
	}
	// No run in a group: the group is left out.
	if got := sidebar([]runRow{rowOf(runs.Info{Status: runs.Running, Run: runs.Run{ID: "r", Workflow: "w"}, Actions: []string{runs.ActionStop}}, runFacts{})}); len(got.Groups) != 1 || got.Groups[0].ID != "running" {
		t.Errorf("one running run gives %+v, want only its group", got.Groups)
	}
}
