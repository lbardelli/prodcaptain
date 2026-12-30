package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/profile"
)

// setupResult decodes a setup command's result.
func setupResult(t *testing.T, d approveDoc) setupReview {
	t.Helper()
	var r setupReview
	if d.Error != nil || json.Unmarshal(d.Result, &r) != nil {
		t.Fatalf("setup: %+v, result %s", d.Error, d.Result)
	}
	return r
}

// J1.7, #349: the review shows in plain words what the operator allowed, what
// ProdCaptain repaired and in which run, and what is missing with the
// deliveries waiting for it; the operator changes a permission or undoes a
// repair, and each form answers with one JSON document.
func TestSetupReviewShowsAndChangesWhatTheOperatorAllowed(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	home := w.vars["PRODCAPTAIN_HOME"]
	if err := os.MkdirAll(filepath.Join(home, "setup"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Join(home, "setup"), map[string]string{"demo.json": `{"version": 1,
  "requirements": [{"text": "Install Xcode.", "check": "ios", "deliveries": [{"run": "run-7", "issue": "#12", "since": "2026-12-01T00:00:00Z"}]}],
  "repairs": {"temp-folder": {"versions": "node 20", "run": "run-3", "at": "2026-12-02T10:00:00Z"}}}`})

	r := setupResult(t, w.call(t, "setup", "--review"))
	if r.Project != "demo" || len(r.Permissions) != 1 || r.Permissions[0].Allowed || r.Permissions[0].ID != "downloads" {
		t.Fatalf("review = %+v; want the downloads permission, not allowed", r)
	}
	if len(r.Repairs) != 1 || r.Repairs[0].ID != "temp-folder" || r.Repairs[0].Run != "run-3" || r.Repairs[0].Text == "" {
		t.Errorf("repairs = %+v; want temp-folder made in run-3, in words", r.Repairs)
	}
	if len(r.Missing) != 1 || r.Missing[0].Text != "Install Xcode." || len(r.Missing[0].Deliveries) != 1 || r.Missing[0].Deliveries[0].Run != "run-7" {
		t.Errorf("missing = %+v; want the requirement with its waiting delivery", r.Missing)
	}
	if r.Diagnosis != nil {
		t.Errorf("diagnosis = %+v; the review runs no check and none was made", r.Diagnosis)
	}
	// With no flag, the review is the default.
	if d := setupResult(t, w.call(t, "setup")); d.Project != "demo" {
		t.Errorf("setup with no flag = %+v; want the review", d)
	}

	// A permission is changed, and the profile keeps its other keys.
	if r = setupResult(t, w.call(t, "setup", "--allow=downloads")); !r.Permissions[0].Allowed || r.Changed == "" {
		t.Errorf("after --allow: %+v; want downloads allowed", r)
	}
	p, err := profile.Load(w.vars["PRODCAPTAIN_HOME"], "demo")
	if err != nil {
		t.Fatal(err)
	}
	if perm, err := p.Permissions(); err != nil || !perm.Downloads || !strings.Contains(string(p.Doc), `"github"`) {
		t.Errorf("profile = %v, %v; want downloads allowed and the other keys kept", string(p.Doc), err)
	}
	if r = setupResult(t, w.call(t, "setup", "--deny=downloads")); r.Permissions[0].Allowed {
		t.Errorf("after --deny: %+v; want downloads not allowed", r)
	}

	// A repair is undone; one the project doesn't have is refused.
	if r = setupResult(t, w.call(t, "setup", "--undo=temp-folder")); len(r.Repairs) != 0 {
		t.Errorf("after --undo: %+v; want no repair left", r.Repairs)
	}
	if d := w.call(t, "setup", "--undo=temp-folder"); d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("undoing a repair twice = %+v; want invalid input", d.Error)
	}
	if r = setupResult(t, w.call(t, "setup", "--review")); len(r.Missing) != 1 {
		t.Errorf("review after the changes: %+v; the requirement stays until it is met", r.Missing)
	}
}

// Setup's forms refuse what they can't do, and change nothing.
func TestSetupRefusals(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	for _, args := range [][]string{
		{"setup", "--fix", "--diagnose"},
		{"setup", "--allow=downloads", "--for=run-1"},
		{"setup", "--allow=accounts"},
		{"setup", "--review", "--diagnose"},
		{"setup", "--review", "--for=run-1"},
		{"setup", "--optional"},
		{"setup", "--bogus"},
		{"setup", "--confirm=nothing"},
	} {
		if d := w.call(t, args...); d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Errorf("%v = %+v; want invalid input", args, d.Error)
		}
	}
}

// J1.7, #349: diagnose compares the project's tests with its checks, and shows
// what no check covers; the check is saved in the profile, with its settings,
// only when the operator confirms it.
func TestSetupDiagnoseProposesAndConfirmsACheck(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	writeFiles(t, w.repo, map[string]string{"package.json": `{"name": "demo", "scripts": {"test": "node --test"}}`})

	d := setupResult(t, w.call(t, "setup", "--diagnose"))
	if d.Diagnosis == nil || len(d.Diagnosis.Uncovered) != 1 || d.Diagnosis.Uncovered[0].ID != "npm-test" || d.Diagnosis.Uncovered[0].Command != "npm test" {
		t.Fatalf("diagnosis = %+v; want npm test uncovered, the profile having no check", d.Diagnosis)
	}
	// The review then shows the last known result, and runs nothing.
	if r := setupResult(t, w.call(t, "setup", "--review")); r.Diagnosis == nil || len(r.Diagnosis.Uncovered) != 1 {
		t.Errorf("review after diagnose = %+v; want the last diagnosis", r.Diagnosis)
	}
	p, err := profile.Load(w.vars["PRODCAPTAIN_HOME"], "demo")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := p.Checks()
	if len(before) != 0 {
		t.Fatalf("checks before the confirmation = %+v; diagnose adds none", before)
	}

	setupResult(t, w.call(t, "setup", "--confirm=npm-test"))
	if p, err = profile.Load(w.vars["PRODCAPTAIN_HOME"], "demo"); err != nil {
		t.Fatal(err)
	}
	after, _ := p.Checks()
	if len(after) != 1 || after[0].ID != "npm-test" || !after[0].Required || after[0].Runner != "npm" || after[0].Command != "npm test" {
		t.Errorf("checks after the confirmation = %+v; want npm-test, required, with its runner", after)
	}
	if r := setupResult(t, w.call(t, "setup", "--review")); r.Diagnosis == nil || len(r.Diagnosis.Uncovered) != 0 {
		t.Errorf("review after the confirmation = %+v; the confirmed check must no longer be listed", r.Diagnosis)
	}
	if d := w.call(t, "setup", "--confirm=nothing"); d.Error == nil {
		t.Error("confirming a check the diagnosis didn't offer was accepted")
	}
}
