package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/profile"
)

// J1.7, #356: a command a run proposed for a check is shown in the review
// with the command it would put there, and only `--confirm` changes the
// check: its other values stay.
func TestSetupConfirmsAProposedCommand(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	home := w.vars["PRODCAPTAIN_HOME"]
	if d := w.call(t, "profile", "add-check", "build", "--command=make build > /tmp/out", "--timeout=90"); d.Error != nil {
		t.Fatalf("add-check: %+v", d.Error)
	}
	if err := os.MkdirAll(filepath.Join(home, "setup"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Join(home, "setup"), map[string]string{"demo.json": `{"version": 1, "requirements": [],
  "proposals": [{"check": "build", "text": "Write under $TMPDIR.", "from": "make build > /tmp/out", "command": "make build > $TMPDIR/out"}]}`})

	r := setupResult(t, w.call(t, "setup", "--review"))
	if len(r.Proposals) != 1 || r.Proposals[0].Command != "make build > $TMPDIR/out" {
		t.Fatalf("review proposals = %+v; want the proposed command shown", r.Proposals)
	}
	p, _ := profile.Load(home, "demo")
	if list, _ := p.Checks(); list[0].Command != "make build > /tmp/out" {
		t.Fatalf("the review changed the check: %+v", list)
	}

	r = setupResult(t, w.call(t, "setup", "--confirm=build"))
	if !strings.Contains(r.Changed, "make build > $TMPDIR/out") || len(r.Proposals) != 0 {
		t.Errorf("after --confirm: changed %q, proposals %+v; want the change said and the proposal gone", r.Changed, r.Proposals)
	}
	p, _ = profile.Load(home, "demo")
	list, _ := p.Checks()
	if len(list) != 1 || list[0].Command != "make build > $TMPDIR/out" || list[0].TimeoutS != 90 || !list[0].Required {
		t.Errorf("check after the confirmation = %+v; want the new command, the other values kept", list)
	}
}

// J1.7, #356: --fix runs only the fix and answers with the review; while a
// run is in progress in the project it waits, then refuses with the run's ID
// when the run doesn't finish; it never runs when a run is.
func TestSetupFixWaitsForARunInProgress(t *testing.T) {
	old := fixWait
	fixWait.poll, fixWait.timeout = 5*time.Millisecond, 30*time.Millisecond
	t.Cleanup(func() { fixWait = old })
	w := newApproveWorld(t, profile.LifecycleActive)

	r := setupResult(t, w.call(t, "setup", "--fix"))
	if r.Fix == nil || len(r.Fix.Questions) != 0 || len(r.Fix.Fixed) != 0 || r.Diagnosis == nil {
		t.Errorf("fix with no check = %+v; want a fix report with nothing fixed or asked, and the diagnosis it ended with", r)
	}

	gitDir, err := claim.GitDir(w.repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, "run-9", claim.Self()); err != nil {
		t.Fatal(err)
	}
	d := w.call(t, "setup", "--fix")
	if d.Error == nil || d.Error.Kind != KindRunActive || !strings.Contains(d.Error.Message, "run-9") {
		t.Errorf("fix during a run = %+v; want run_active naming run-9", d.Error)
	}
	// --review and --diagnose are not held by it.
	if d := w.call(t, "setup", "--review"); d.Error != nil {
		t.Errorf("review during a run = %+v; want it to work", d.Error)
	}
	if _, err := claim.Release(gitDir, "run-9"); err != nil {
		t.Fatal(err)
	}
	if d := w.call(t, "setup", "--fix"); d.Error != nil {
		t.Errorf("fix after the run finished = %+v", d.Error)
	}
}
