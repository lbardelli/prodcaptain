package app

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/profile"
)

// buttonOf is the review's button id, failing the test when it has none.
func buttonOf(t *testing.T, r setupReview, id string) setupButton {
	t.Helper()
	i := slices.IndexFunc(r.Buttons, func(b setupButton) bool { return b.ID == id })
	if i < 0 {
		t.Fatalf("buttons %+v; want %s", r.Buttons, id)
	}
	return r.Buttons[i]
}

// J1.7, #350: the review the setup view draws carries its buttons, each
// running its `prodcaptain setup` command, and each outstanding requirement's
// answer buttons with the deliveries waiting for it. A Python project waits
// for downloads, for one delivery; a mobile project's simulator is missing
// for two deliveries. While a run is in progress, Fix and the answers that
// fix say when they will be available; Diagnose, on a copy, is not held.
func TestSetupReviewGivesTheViewItsButtonsAndAnswers(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	// A requirement recorded with no deliveries key gives an empty list.
	writeSetupFile(t, w, `{"version": 1, "requirements": [{"text": "Install Node.js.", "check": "npm-test"}]}`)
	if r := setupResult(t, w.call(t, "setup", "--review")); len(r.Missing) != 1 || r.Missing[0].Deliveries == nil {
		t.Errorf("missing = %+v; want its deliveries as an empty list", r.Missing)
	}
	// A run that waits for hosted CI, after its checks, is continued by the
	// project's fix once hosted_ci is allowed (J1.8): its answer has no --for,
	// which only a run blocked on setup takes.
	writeSetupFile(t, w, `{"version": 1, "requirements": [{"text": "running the failed jobs again uses GitHub-hosted CI, and the project's permissions don't allow hosted_ci; allow it with `+
		"`prodcaptain setup --allow=hosted_ci`"+`.", "check": "hosted-ci", "permission": "hosted_ci", "deliveries": [{"run": "run-6", "since": "2026-12-01T00:00:00Z"}]}]}`)
	if r := setupResult(t, w.call(t, "setup", "--review")); len(r.Missing) != 1 || len(r.Missing[0].Answers) != 2 ||
		r.Missing[0].Answers[0].ID != "allow_hosted_ci" || !slices.Equal(r.Missing[0].Answers[0].Argv, []string{"setup", "--allow=hosted_ci", "--fix"}) ||
		r.Missing[0].Answers[0].Params != nil || r.Missing[0].Answers[1].Params != nil {
		t.Errorf("hosted CI answers = %+v; want Allow hosted_ci, then the project's fix, with no --for", r.Missing)
	}
	writeSetupFile(t, w, `{"version": 1, "requirements": [
  {"text": "pip can't download the project's packages; allow downloads with `+"`prodcaptain setup --allow=downloads`"+`.", "check": "pytest",
   "deliveries": [{"run": "run-7", "issue": "12", "since": "2026-12-01T00:00:00Z"}]},
  {"text": "The iOS simulator is not available; install Xcode and run its first launch.", "check": "ios-ui",
   "deliveries": [{"run": "run-8", "since": "2026-12-02T00:00:00Z"}, {"run": "run-9", "since": "2026-12-03T00:00:00Z"}]}]}`)

	r := setupResult(t, w.call(t, "setup", "--review"))
	if r.Working != nil || r.RunInProgress != "" || len(r.Buttons) != 2 {
		t.Fatalf("review = working %+v, run %q, buttons %+v; want nothing at work and Diagnose and Fix only", r.Working, r.RunInProgress, r.Buttons)
	}
	for id, argv := range map[string][]string{"diagnose": {"setup", "--diagnose"}, "fix": {"setup", "--fix"}} {
		if b := buttonOf(t, r, id); !b.Available || b.When != "" || !slices.Equal(b.Argv, argv) {
			t.Errorf("%s = %+v; want it available, running %v", id, b, argv)
		}
	}
	if len(r.Missing) != 2 {
		t.Fatalf("missing = %+v; want both requirements", r.Missing)
	}
	py, ios := r.Missing[0], r.Missing[1]
	if len(py.Answers) != 2 || py.Answers[0].ID != "allow_downloads" || py.Answers[0].Label != "Allow downloads" ||
		!slices.Equal(py.Answers[0].Argv, []string{"setup", "--allow=downloads", "--fix"}) || py.Answers[0].Params["for"] != "run-7" ||
		py.Answers[1].ID != "check_again" || py.Answers[1].Params["for"] != "run-7" {
		t.Errorf("downloads answers = %+v; want Allow downloads then the fix of run-7's files, and Check again", py.Answers)
	}
	if len(ios.Answers) != 1 || ios.Answers[0].ID != "check_again" || !slices.Equal(ios.Answers[0].Argv, []string{"setup", "--fix"}) || ios.Answers[0].Params != nil || !ios.Answers[0].Available {
		t.Errorf("simulator answers = %+v; want only the project's fix, which continues both deliveries", ios.Answers)
	}
	if len(ios.Deliveries) != 2 || ios.Text == "" || ios.Check != "ios-ui" {
		t.Errorf("simulator requirement = %+v; want its question, its check and both waiting deliveries", ios)
	}

	// Once downloads are allowed, the question only asks to check again.
	if d := w.call(t, "setup", "--allow=downloads"); d.Error != nil {
		t.Fatal(d.Error)
	}
	if r = setupResult(t, w.call(t, "setup", "--review")); len(r.Missing[0].Answers) != 1 || r.Missing[0].Answers[0].ID != "check_again" {
		t.Errorf("downloads answers once allowed = %+v; want Check again only", r.Missing[0].Answers)
	}

	// A run in progress holds Fix and the answers, never Diagnose.
	gitDir, err := claim.GitDir(w.repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, "run-5", claim.Self()); err != nil {
		t.Fatal(err)
	}
	r = setupResult(t, w.call(t, "setup", "--review"))
	fix := buttonOf(t, r, "fix")
	if r.RunInProgress != "run-5" || fix.Available || !strings.Contains(fix.When, "run run-5 finishes") || !buttonOf(t, r, "diagnose").Available {
		t.Errorf("during run-5: run %q, fix %+v, diagnose %+v; want Fix saying it waits for run-5, Diagnose available", r.RunInProgress, fix, buttonOf(t, r, "diagnose"))
	}
	if a := r.Missing[1].Answers[0]; a.Available || a.When != fix.When {
		t.Errorf("answer during run-5 = %+v; want it held as Fix is", a)
	}
	if _, err := claim.Release(gitDir, "run-5"); err != nil {
		t.Fatal(err)
	}
	if r = setupResult(t, w.call(t, "setup", "--review")); !buttonOf(t, r, "fix").Available {
		t.Errorf("after run-5: fix %+v; want it available again", buttonOf(t, r, "fix"))
	}
}

// J1.7, #350: while a diagnosis works, the review shows which check it is
// on, holds Diagnose and Fix, saying when they will be available, and offers
// Stop; `setup --stop` interrupts it, and the buttons come back. With
// nothing at work, Stop stops nothing and says so. A record left by a
// process that has ended is no work in progress.
func TestSetupStopStopsTheWorkAtHand(t *testing.T) {
	old := stopWait
	stopWait.poll, stopWait.timeout = 10*time.Millisecond, 5*time.Second
	t.Cleanup(func() { stopWait = old })
	w := newApproveWorld(t, profile.LifecycleActive)
	home := w.vars["PRODCAPTAIN_HOME"]

	if r := setupResult(t, w.call(t, "setup", "--stop")); !strings.Contains(r.Changed, "nothing to stop") || r.Working != nil {
		t.Errorf("stop with nothing at work = %+v; want it said, and nothing at work", r)
	}
	// A fresh project's review gives every list as a list, never null: the
	// setup view reads each one.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(w.call(t, "setup", "--review").Result, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"permissions", "worked_out", "repairs", "missing", "proposals", "buttons"} {
		if !strings.HasPrefix(string(raw[key]), "[") {
			t.Errorf("%s = %s; want a list", key, raw[key])
		}
	}

	// A diagnosis at work, in a process of its own.
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	started, err := interactive.ReadProcessIdentity(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	path := checks.WorkPath(home, "demo")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := stateio.WriteJSONAtomic(path, checks.Work{Form: checks.FormDiagnose, Check: "go-test", N: 2, Of: 3,
		Since: time.Now().UTC(), PID: child.Process.Pid, Started: started}); err != nil {
		t.Fatal(err)
	}

	r := setupResult(t, w.call(t, "setup", "--review"))
	if r.Working == nil || r.Working.Form != checks.FormDiagnose || r.Working.Check != "go-test" || r.Working.N != 2 || r.Working.Of != 3 {
		t.Fatalf("working = %+v; want the diagnosis on go-test, 2 of 3", r.Working)
	}
	for _, id := range []string{"diagnose", "fix"} {
		if b := buttonOf(t, r, id); b.Available || !strings.Contains(b.When, "diagnosis at work ends") {
			t.Errorf("%s while a diagnosis works = %+v; want it held, saying when", id, b)
		}
	}
	if b := buttonOf(t, r, "stop"); !b.Available || !slices.Equal(b.Argv, []string{"setup", "--stop"}) {
		t.Errorf("stop = %+v; want it offered, running setup --stop", b)
	}

	r = setupResult(t, w.call(t, "setup", "--stop"))
	if !strings.Contains(r.Changed, "diagnosis was stopped") || r.Working != nil || !buttonOf(t, r, "diagnose").Available || slices.ContainsFunc(r.Buttons, func(b setupButton) bool { return b.ID == "stop" }) {
		t.Errorf("after stop = changed %q, working %+v, buttons %+v; want it stopped, the buttons back and no Stop", r.Changed, r.Working, r.Buttons)
	}
	select {
	case err := <-ended:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
			t.Errorf("the diagnosis process ended with %v; want it interrupted", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the diagnosis process was not stopped")
	}
	// Its record is left, as after a crash: its process ended, so nothing
	// is at work, and Stop signals nobody.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the record is gone (%v); this test needs it left behind", err)
	}
	if r = setupResult(t, w.call(t, "setup", "--stop")); !strings.Contains(r.Changed, "nothing to stop") {
		t.Errorf("stop after the process ended = %q; want nothing to stop", r.Changed)
	}
}

// J1.7, J5.7, #350: answering Allow downloads allows them and fixes in the
// same command, so the deliveries waiting for that answer continue; every
// other pairing of forms is refused and changes nothing.
func TestSetupAllowThenFix(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	r := setupResult(t, w.call(t, "setup", "--allow=downloads", "--fix"))
	if !r.Permissions[0].Allowed || r.Fix == nil || r.Changed != "downloads allowed" || r.Working != nil {
		t.Errorf("allow then fix = permissions %+v, fix %+v, changed %q, working %+v; want downloads allowed, the fix made, and nothing left at work", r.Permissions, r.Fix, r.Changed, r.Working)
	}
	if d := setupResult(t, w.call(t, "setup", "--deny=downloads")); d.Permissions[0].Allowed {
		t.Fatal("deny didn't take")
	}
	for _, args := range [][]string{
		{"setup", "--deny=downloads", "--fix"},
		{"setup", "--stop", "--fix"},
		{"setup", "--review", "--fix"},
		{"setup", "--stop", "--for=run-1"},
		{"setup", "--undo=temp-folder", "--fix"},
	} {
		if d := w.call(t, args...); d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Errorf("%v = %+v; want invalid input", args, d.Error)
		}
	}
	if d := setupResult(t, w.call(t, "setup", "--review")); d.Permissions[0].Allowed {
		t.Error("a refused form changed the permission")
	}
}
