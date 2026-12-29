package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// A run parked on secret-scan findings (J3.11, #322): status --graph gives
// the red panel's review, each finding by place with Positive threat, False
// positive and Open file, and Rescan and resume as the main action. Each
// finding is decided on its own; a false positive gives its entry to merge
// into the base branch and stays pending, and no decision changes the
// worktree, so a resume's guard.scope passes under a profile whose
// allowed_paths leave out the allow list; a line that changed opens only in
// the scanned tree. Neither a decision nor anything printed holds a value, an
// agent step can't decide, and a run not parked on findings has none to
// decide.
//
// Not parallel: the run's folder is found through the process's
// PRODCAPTAIN_HOME, as in the other tests of a parked run.
func TestSecretScanReview(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	planted := "hunter2" + "hunter2"
	writeFiles(t, w.repo, map[string]string{"a.yaml": "password: " + planted + "\n", "b.yaml": "x: 1\npassword: " + planted + "\n"})
	scan, err := secretscan.Worktree(t.Context(), w.repo)
	if err != nil || len(scan.Hits) != 2 {
		t.Fatalf("the scan: %+v, %v; want a.yaml:1 and b.yaml:2", scan, err)
	}
	var dir string
	id := w.parked(t, "develop-issue", func(id string) *model.Park {
		var err error
		if dir, err = runs.Find(w.vars["PRODCAPTAIN_HOME"], id); err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, map[string]string{"delivery.json": `{"branch": "feat/x", "base": "main"}`})
		review, err := secretscan.Record(dir, "t1", scan.Hits)
		if err != nil {
			t.Fatal(err)
		}
		var data any
		raw, _ := json.Marshal(review.Park())
		_ = json.Unmarshal(raw, &data)
		return &model.Park{Kind: model.ParkBlocked, Step: "checks/run-checks", Reason: secretscan.Findings + ": the secret scan found 2 on the tree t1: a.yaml:1, b.yaml:2",
			Next: "review each finding", Data: data}
	})
	graph := func() graphView {
		t.Helper()
		var g graphView
		if d := w.call(t, "status", id, "--graph"); d.Error != nil || json.Unmarshal(d.Result, &g) != nil {
			t.Fatalf("status --graph: %+v", d.Error)
		}
		if g.SecretReview == nil || len(g.SecretReview.Findings) != 2 {
			t.Fatalf("status --graph: review %+v; want both findings", g.SecretReview)
		}
		return g
	}
	states := func(g graphView) []string {
		var out []string
		for _, f := range g.SecretReview.Findings {
			out = append(out, f.Place+" "+f.State+" "+f.Open)
		}
		return out
	}

	g := graph()
	if want := []string{"a.yaml:1 undecided file", "b.yaml:2 undecided file"}; !slices.Equal(states(g), want) {
		t.Errorf("findings %q; want %q", states(g), want)
	}
	a := g.SecretReview.Findings[0]
	if a.File != filepath.Join(w.repo, "a.yaml") || len(a.Actions) != 2 ||
		!slices.Equal(a.Actions[0].Argv, []string{"secret-scan", "review", id, "threat", "--", "a.yaml:1"}) ||
		!slices.Equal(a.Actions[1].Argv, []string{"secret-scan", "review", id, "false-positive", "--", "a.yaml:1"}) {
		t.Errorf("a.yaml:1 = %+v; want it opened in the worktree, decided by its two commands", a)
	}
	if m := g.NextStep.Main; m == nil || m.ID != "resume" || m.Label != "Rescan and resume" || g.NextStep.Tone != toneProblem ||
		!strings.Contains(g.NextStep.Headline, "2 possible secrets") || !strings.Contains(g.NextStep.Line, "2 findings are not reviewed") {
		t.Errorf("next step %+v (main %+v); want Rescan and resume, with 2 findings not reviewed", g.NextStep, g.NextStep.Main)
	}

	before := w.gitState(t)
	d := w.call(t, "secret-scan", "review", id, "a.yaml:1", "threat")
	var res secretReviewResult
	if d.Error != nil || json.Unmarshal(d.Result, &res) != nil || res.Finding.State != secretscan.StateRemediate || !strings.Contains(res.Next, "`prodcaptain resume "+id+"`") {
		t.Fatalf("review a.yaml:1 threat: %+v, %s; want it to remediate, then resume", d.Error, d.Result)
	}
	// As the extension's command table sends it: the place after --.
	d = w.call(t, "secret-scan", "review", id, "false-positive", "--", "b.yaml:2")
	if d.Error != nil || json.Unmarshal(d.Result, &res) != nil || res.Finding.State != secretscan.StatePending ||
		!strings.HasSuffix(res.Entry, " b.yaml") || !strings.Contains(res.Next, "origin/main") || !strings.Contains(res.Next, "never the run's") {
		t.Fatalf("review b.yaml:2 false-positive: %+v, %s; want its entry to merge through its own pull request, pending until origin/main holds it", d.Error, d.Result)
	}
	// Neither decision changes the worktree: the run's guard.scope and its
	// commit see only the run's own changes.
	if after := w.gitState(t); after != before {
		t.Errorf("git status after the decisions:\n%s\nwant it unchanged:\n%s", after, before)
	}
	if _, err := os.Lstat(filepath.Join(w.repo, secretscan.AllowFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worktree has %s (%v); want none: the entry goes to the base branch through its own pull request", secretscan.AllowFile, err)
	}
	g = graph()
	if want := []string{"a.yaml:1 remediate file", "b.yaml:2 pending file"}; !slices.Equal(states(g), want) || strings.Contains(g.NextStep.Line, "not reviewed") {
		t.Errorf("after both decisions: %q, line %q; want %q", states(g), g.NextStep.Line, want)
	}

	// The line changed since the scan: only the scanned tree holds it.
	writeFiles(t, w.repo, map[string]string{"b.yaml": "x: 1\npassword: $FROM_ENV\n"})
	if b := graph().SecretReview.Findings[1]; b.Open != "tree" || b.File != "" || !strings.Contains(b.OpenNote, "git show t1:b.yaml") {
		t.Errorf("b.yaml:2 changed: %+v; want it opened in the scanned tree only", b)
	}

	for name, args := range map[string][]string{
		"no such finding": {"secret-scan", "review", id, "c.yaml:1", "threat"},
		"no decision":     {"secret-scan", "review", id, "a.yaml:1", "maybe"},
		"no run":          {"secret-scan", "review", "nope", "a.yaml:1", "threat"},
	} {
		if d := w.call(t, args...); d.Error == nil {
			t.Errorf("%s: %s; want it refused", name, d.Result)
		}
	}
	agent := approveWorld{repo: w.repo, vars: map[string]string{"PRODCAPTAIN_EXECUTABLE": "/x"}}
	for k, v := range w.vars {
		agent.vars[k] = v
	}
	if d := agent.call(t, "secret-scan", "review", id, "a.yaml:1", "false-positive"); d.Error == nil || d.Error.Kind != KindSecretAllowRefused {
		t.Errorf("an agent step: %+v; want it refused", d.Error)
	}
	other := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "checks.required: no check", Data: map[string]any{"add_check": true}}
	})
	if d := w.call(t, "secret-scan", "review", other, "a.yaml:1", "threat"); d.Error == nil || !strings.Contains(d.Error.Message, "no secret-scan findings") {
		t.Errorf("a run blocked on something else: %+v; want it refused", d.Error)
	}

	var status runView
	if d := w.call(t, "status", id); d.Error != nil || json.Unmarshal(d.Result, &status) != nil || status.SecretReview == nil {
		t.Errorf("status: %+v; want the review", d.Error)
	}
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), planted) {
			t.Errorf("%s holds the planted value", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// The operator merges the entry into origin/main through its own pull
	// request, and the run resumes under a profile whose allowed_paths leave
	// out the allow list: guard.scope sees only the run's own changes.
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, "", "clone", "-q", strings.TrimSpace(gittest.Git(t, w.repo, "remote", "get-url", "origin")), clone)
	writeFiles(t, clone, map[string]string{secretscan.AllowFile: res.Entry + "\n"})
	gittest.Git(t, clone, "add", "-A")
	gittest.Git(t, clone, "commit", "-q", "-m", "accept a false positive")
	gittest.Git(t, clone, "push", "-q", "origin", "HEAD:main")
	gittest.Git(t, w.repo, "fetch", "-q", "origin")
	var source map[string]any
	if raw, err := os.ReadFile(filepath.Join(w.vars["HOME"], "demo.json")); err != nil || json.Unmarshal(raw, &source) != nil {
		t.Fatalf("the profile's source: %v", err)
	}
	source["allowed_paths"] = []string{"*.yaml"}
	scoped, _ := json.Marshal(source)
	writeFiles(t, w.vars["HOME"], map[string]string{"scoped.json": string(scoped)})
	if err := os.Remove(filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects", "demo.json")); err != nil {
		t.Fatal(err)
	}
	if d := w.call(t, "profile", "import", filepath.Join(w.vars["HOME"], "scoped.json")); d.Error != nil {
		t.Fatalf("profile import with allowed_paths: %+v", d.Error)
	}
	guard.Register()
	scope, ok := steps.Lookup(guard.ScopeName)
	if !ok {
		t.Fatalf("%s is not registered", guard.ScopeName)
	}
	sr, err := scope(t.Context(), steps.Input{StepID: "scope", WorkingDir: w.repo, ProjectRoot: w.repo, RunDir: dir})
	if err != nil || sr.Outcome.Status != steps.StatusOK {
		t.Errorf("guard.scope on resume: %+v, %v; want it to pass, with no change the review made", sr, err)
	}
}
