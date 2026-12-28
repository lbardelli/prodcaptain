package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/profile"
)

// runDirOf is the folder of the run id.
func (w approveWorld) runDirOf(t *testing.T, id string) string {
	t.Helper()
	var info struct {
		Dir string `json:"dir"`
	}
	if d := w.call(t, "status", id); d.Error != nil || json.Unmarshal(d.Result, &info) != nil || info.Dir == "" {
		t.Fatalf("status %s: %+v", id, d.Error)
	}
	return info.Dir
}

// J1.4, #198: a run blocked because its profile requires no check has Add a
// check as its main action, in place of Resume, the same on its Run screen,
// on Home and in the sidebar, prefilled with the check the project's last
// setup run found. With documents to approve as well, the review leads and
// Add a check shows beside it. Once the profile requires a check, Resume
// goes on.
func TestBlockedRunOffersAddACheck(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	blocked := func(id string, data map[string]any, next string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "checks.required: no check is required in demo.json, and a missing check is never a pass",
			Next: next, Data: data}
	}
	id := w.parked(t, "develop-issue", func(id string) *model.Park {
		return blocked(id, map[string]any{"add_check": true}, "add one with `prodcaptain profile add-check <id> --command=<command> --for="+id+"`, which then continues this run")
	})
	s := w.stepOf(t, id)
	if m := s.Main; m == nil || m.ID != mainAddCheck || m.Label != "Add a check" || !slices.Equal(m.Argv, []string{"profile", "add-check"}) ||
		m.Params["for"] != id || m.Check != nil || s.Also != nil {
		t.Fatalf("blocked with no required check: %+v (main %+v); want Add a check for this run, with nothing to prefill", s, s.Main)
	}
	if !strings.Contains(s.Line, "the run then continues by itself") || strings.Contains(s.Line, "It still needs you") {
		t.Errorf("the line %q; want what Add a check does, and no other blocker", s.Line)
	}
	var home homeView
	if h := w.call(t, "home"); json.Unmarshal(h.Result, &home) != nil {
		t.Fatalf("home: %+v", h.Error)
	}
	i := slices.IndexFunc(home.Runs.Waiting, func(r runRow) bool { return r.RunID == id })
	if i < 0 || home.Runs.Waiting[i].NextStep.Main == nil || home.Runs.Waiting[i].NextStep.Main.ID != mainAddCheck ||
		home.Runs.Waiting[i].State != "Blocked: no check is required" {
		t.Errorf("Home's row of the blocked run: %+v; want Add a check, blocked for want of a required check", home.Runs.Waiting)
	}
	var row *runRow
	for _, g := range home.Sidebar.Groups {
		for k := range g.Runs {
			if g.Runs[k].RunID == id {
				row = &g.Runs[k]
			}
		}
	}
	if row == nil || row.NextStep.Main == nil || row.NextStep.Main.ID != mainAddCheck {
		t.Errorf("the sidebar's row of the blocked run: %+v; want Add a check", row)
	}

	// The project's last setup run found a check: the form starts with it,
	// required, as the reason to add one is a delivery's.
	setup := w.parked(t, "onboard-project", func(string) *model.Park { return nil })
	writeFiles(t, w.runDirOf(t, setup), map[string]string{checks.CandidatesFile: `{"v": 1, "candidates": [
  {"id": "lint", "command": "ruff check .", "timeout_s": 60, "required": false, "network": false, "source": "Makefile:3"},
  {"id": "unit", "command": "python3 -m unittest discover -s tests", "timeout_s": 120, "required": true, "network": false, "source": "README.md:12"}]}`})
	if m := w.mainOf(t, id); m == nil || m.Check == nil || m.Check.ID != "unit" || m.Check.Command != "python3 -m unittest discover -s tests" ||
		m.Check.TimeoutS != 120 || !m.Check.Required || m.Check.Source != "README.md:12" {
		t.Errorf("Add a check after a setup run: %+v; want the form prefilled with its first required check, unit", m)
	}
	// A newer setup run that asked and found none: nothing is prefilled, and
	// never the older run's check, which the operator may have refused
	// there. One newer still that never asked changes nothing (R1-6).
	empty := w.parked(t, "onboard-project", func(string) *model.Park { return nil })
	writeFiles(t, w.runDirOf(t, empty), map[string]string{checks.CandidatesFile: `{"v": 1, "candidates": []}`})
	for _, after := range []string{"a newer setup run that found none", "a newer one still that never asked"} {
		if after == "a newer one still that never asked" {
			w.parked(t, "onboard-project", func(string) *model.Park { return nil })
		}
		if m := w.mainOf(t, id); m == nil || m.ID != mainAddCheck || m.Check != nil {
			t.Errorf("Add a check after %s: %+v; want Add a check with nothing prefilled", after, m)
		}
	}
	// A newer setup run that found only optional checks: none is prefilled,
	// as the form would make it required (R2-3).
	optional := w.parked(t, "onboard-project", func(string) *model.Park { return nil })
	writeFiles(t, w.runDirOf(t, optional), map[string]string{checks.CandidatesFile: `{"v": 1, "candidates": [
  {"id": "lint", "command": "ruff check .", "timeout_s": 60, "required": false, "network": false, "source": "Makefile:3"}]}`})
	if m := w.mainOf(t, id); m == nil || m.ID != mainAddCheck || m.Check != nil {
		t.Errorf("Add a check after a setup run that found only optional checks: %+v; want nothing prefilled", m)
	}
	// Setup confirmed its required test as optional: Test, in any letter
	// case, is never prefilled, as adding it would be refused as taken; the
	// next required candidate is (R3-1).
	if d := w.call(t, "profile", "add-check", "test", "--command=make test", "--optional"); d.Error != nil {
		t.Fatalf("profile add-check test --optional: %+v", d.Error)
	}
	taken := w.parked(t, "onboard-project", func(string) *model.Park { return nil })
	writeFiles(t, w.runDirOf(t, taken), map[string]string{checks.CandidatesFile: `{"v": 1, "candidates": [
  {"id": "Test", "command": "make test", "timeout_s": 60, "required": true, "network": false, "source": "Makefile:3"}]}`})
	if m := w.mainOf(t, id); m == nil || m.ID != mainAddCheck || m.Check != nil {
		t.Errorf("Add a check when the profile holds the setup run's check: %+v; want nothing prefilled", m)
	}
	next := w.parked(t, "onboard-project", func(string) *model.Park { return nil })
	writeFiles(t, w.runDirOf(t, next), map[string]string{checks.CandidatesFile: `{"v": 1, "candidates": [
  {"id": "Test", "command": "make test", "timeout_s": 60, "required": true, "network": false, "source": "Makefile:3"},
  {"id": "e2e", "command": "make e2e", "timeout_s": 300, "required": true, "network": false, "source": "Makefile:5"}]}`})
	if m := w.mainOf(t, id); m == nil || m.Check == nil || m.Check.ID != "e2e" {
		t.Errorf("Add a check when the profile holds the first required check: %+v; want the next one, e2e", m)
	}

	// Blocked on documents as well: the review leads, Add a check beside it.
	both := w.parked(t, "develop-issue", func(id string) *model.Park {
		return blocked(id, map[string]any{"add_check": true, "approve": []any{"docs/architecture.md"}},
			"review and approve them with `prodcaptain run approve-contracts for="+id+"`, which then continues this run; add one with `prodcaptain profile add-check <id> --command=<command> --for="+id+"`, which then continues this run")
	})
	s = w.stepOf(t, both)
	if s.Main == nil || s.Main.ID != mainApprove || s.Also == nil || s.Also.ID != mainAddCheck || s.Also.Params["for"] != both ||
		!strings.Contains(s.Line, "it then still needs you to add one with `prodcaptain profile add-check") {
		t.Errorf("blocked on documents and checks: %+v (main %+v, also %+v); want the review, Add a check beside it, both in the line", s, s.Main, s.Also)
	}

	// A check added by hand, without --for: Resume, which reads it.
	if d := w.call(t, "profile", "add-check", "unit", "--command=python3 -m unittest discover -s tests", "--timeout=120"); d.Error != nil {
		t.Fatalf("profile add-check: %+v", d.Error)
	}
	if s := w.stepOf(t, id); s.Main == nil || s.Main.ID != "resume" || !strings.Contains(s.Line, "The profile requires a check now") {
		t.Errorf("after a check is added: %+v; want Resume", s)
	}
	if s := w.stepOf(t, both); s.Main == nil || s.Main.ID != mainApprove || s.Also != nil {
		t.Errorf("blocked on documents, with a check added: %+v; want the review alone", s)
	}
}

// #198: `prodcaptain profile add-check` adds one check to the open folder's
// profile, required unless --optional. The same check again changes nothing.
// An invalid check, an ID the profile holds with other values, or a run of
// another project is refused with its fix, and the profile file is unchanged.
// --for a run no longer blocked on its checks does nothing more, and says so.
func TestProfileAddCheck(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleActive)
	file := filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects", "demo.json")
	d := w.call(t, "profile", "add-check", "unit", "--command=go test ./... && echo 'ok'", "--timeout=900", "--optional=false", "--network=true")
	var added checkAdded
	if d.Error != nil || json.Unmarshal(d.Result, &added) != nil || !added.Added || added.Continued ||
		!reflect.DeepEqual(added.Check, profile.Check{ID: "unit", Command: "go test ./... && echo 'ok'", Required: true, TimeoutS: 900, Network: true}) {
		t.Fatalf("add-check: %+v %s; want unit added, required, with the network", d.Error, d.Result)
	}
	p, err := profile.Load(w.vars["PRODCAPTAIN_HOME"], "demo")
	if err != nil {
		t.Fatalf("the profile no longer loads: %v", err)
	}
	if ok, _ := p.HasRequiredCheck(); !ok {
		t.Error("the profile requires no check after add-check")
	}
	d = w.call(t, "profile", "add-check", "unit", "--command=go test ./... && echo 'ok'", "--timeout=900", "--network")
	if d.Error != nil || json.Unmarshal(d.Result, &added) != nil || added.Added || !strings.Contains(added.Line, "nothing changed") {
		t.Errorf("the same check again: %+v %s; want nothing changed", d.Error, d.Result)
	}
	d = w.call(t, "profile", "add-check", "lint", "demo", "--command", "ruff check .", "--optional")
	if d.Error != nil || json.Unmarshal(d.Result, &added) != nil || !added.Added || added.Check.Required || added.Check.TimeoutS != profile.DefaultTimeoutS {
		t.Errorf("an optional check, the profile named: %+v %s; want lint added, optional, with the default timeout", d.Error, d.Result)
	}

	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	other := w.parked(t, "develop-issue", func(string) *model.Park { return nil })
	writeFiles(t, w.vars["PRODCAPTAIN_HOME"], map[string]string{"projects/other.json": `{"version": 1, "id": "other", "worktree": "/tmp/other", "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/other", "base_branch": "main"}}`})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"unit", "--command=make test"}, "already has a check unit with other values"},
		{[]string{"secret-scan", "--command=make"}, "reserved"},
		{[]string{"e2e", "--command=  "}, "has no command"},
		{[]string{"e2e"}, "needs the check's command"},
		{[]string{"e2e", "--command=make e2e", "--timeout=0"}, "at least 1"},
		{[]string{"e2e", "--command=make e2e", "--timeout=ten"}, "whole number of seconds"},
		{[]string{"e2e", "--command=make e2e", "--for=nope"}, "nope"},
		{[]string{"e2e", "other", "--command=make e2e", "--for=" + other}, "is a run of demo, not of other"},
	} {
		d := w.call(t, append([]string{"profile", "add-check"}, c.args...)...)
		if d.Error == nil || !strings.Contains(d.Error.Message+" "+d.Error.Next, c.want) {
			t.Errorf("add-check %v: %+v; want refused with %q", c.args, d.Error, c.want)
		}
		if after, _ := os.ReadFile(file); !bytes.Equal(after, before) {
			t.Errorf("add-check %v changed the profile file", c.args)
		}
	}

	// A run that isn't blocked on its checks: the check is saved, and
	// nothing more is done.
	d = w.call(t, "profile", "add-check", "e2e", "--command=make e2e", "--for="+other)
	if d.Error != nil || json.Unmarshal(d.Result, &added) != nil || !added.Added || added.Continued || !strings.Contains(added.Line, "nothing more was needed") {
		t.Errorf("--for a completed run: %+v %s; want the check saved, and the run left as it is", d.Error, d.Result)
	}
}
