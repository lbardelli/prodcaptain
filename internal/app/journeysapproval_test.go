package app

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Each approval state of the journeys document says what it means in one
// sentence, with the main action Go chooses where there is one (J9.6, J9.7):
// Review and approve while it isn't approved at this revision; the gate of a
// run that already waits with it, and no second approval; nothing while
// approved, while its approval can't be read, or during setup.
func TestOfferJourneys(t *testing.T) {
	t.Parallel()
	gate := func(workflow string) *runs.Info {
		return &runs.Info{Run: runs.Run{ID: "r-1", Workflow: workflow}, Status: string(model.ParkApproval)}
	}
	review := &journeyMain{ID: journeyReview, Label: "Review and approve", Argv: []string{"run", approveJourneys}}
	for _, c := range []struct {
		name, state, lifecycle string
		gate                   *runs.Info
		says                   string
		main                   *journeyMain
	}{
		{"not approved", approvalNotApproved, profile.LifecycleActive, nil, "Not approved", review},
		{"changed", approvalChanged, profile.LifecycleActive, nil, "Changed since you approved it", review},
		{"approved", approvalApproved, profile.LifecycleActive, nil, "Nothing to do", nil},
		{"unknown", approvalUnknown, profile.LifecycleActive, nil, "couldn't tell whether this document is approved: no access. Fix that", nil},
		{"setup", approvalNotApproved, profile.LifecycleInception, nil, "the setup's contracts gate approves this document", nil},
		{"own review waiting", approvalNotApproved, profile.LifecycleActive, gate(approveJourneys), "Your review of this document waits for you",
			&journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: "r-1", Screen: "journeys"}},
		{"builder at its gate", approvalChanged, profile.LifecycleActive, gate(journeyFlow), "Run r-1 (Map user journeys) waits at its contracts gate",
			&journeyMain{ID: journeyOpenGate, Label: "Open its gate", RunID: "r-1", Screen: "journeys"}},
		{"setup at its gate", approvalNotApproved, profile.LifecycleInception, gate(projectInception), "Run r-1 (New project) waits at its contracts gate",
			&journeyMain{ID: journeyOpenGate, Label: "Open its gate", RunID: "r-1", Screen: "run"}},
	} {
		a := &journeyApproval{State: c.state, Problem: "no access"}
		offerJourneys(a, c.lifecycle, c.gate)
		if !strings.Contains(a.Line, c.says) {
			t.Errorf("%s: line %q; want it to say %q", c.name, a.Line, c.says)
		}
		got, _ := json.Marshal(a.Main)
		want, _ := json.Marshal(c.main)
		if string(got) != string(want) {
			t.Errorf("%s: main %s; want %s", c.name, got, want)
		}
	}
}

// approveWorld is an active project whose journeys document is committed,
// with the commands run in its checkout and the shipped workflows.
type approveWorld struct {
	repo string
	vars map[string]string
}

func newApproveWorld(t *testing.T, lifecycle string) approveWorld {
	t.Helper()
	repo, _ := gittest.Clone(t)
	writeFiles(t, repo, map[string]string{"docs/journeys.md": homeJourneysDoc, "docs/architecture.md": "architecture v1\n"})
	gittest.Git(t, repo, "add", "docs")
	gittest.Git(t, repo, "commit", "-q", "-m", "contracts")
	home := t.TempDir()
	w := approveWorld{repo: repo, vars: map[string]string{"HOME": home, "PRODCAPTAIN_HOME": filepath.Join(home, ".prodcaptain"), "PATH": "/usr/bin:/bin"}}
	doctortest.CurrentReleases(t, w.vars["PRODCAPTAIN_HOME"])
	writeFiles(t, home, map[string]string{"demo.json": `{"id": "demo", "worktree": "` + repo + `", "lifecycle": "` + lifecycle + `",
		"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}, {"role": "architecture", "path": "docs/architecture.md"}]},
		"agent_runner_profile": "default", "github": {"repo": "o/r", "base_branch": "main"}}`})
	if d := w.call(t, "profile", "import", filepath.Join(home, "demo.json")); d.Error != nil {
		t.Fatalf("profile import: %+v", d.Error)
	}
	return w
}

// approveDoc is one command's JSON envelope, with the run it names.
type approveDoc struct {
	RunID  string          `json:"run_id"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

func (w approveWorld) call(t *testing.T, args ...string) approveDoc {
	t.Helper()
	var stdout, stderr bytes.Buffer
	run(append([]string{args[0], "--json"}, args[1:]...), &stdout, &stderr, env{
		goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo,
	})
	var d approveDoc
	if err := json.Unmarshal(stdout.Bytes(), &d); err != nil {
		t.Fatalf("%v: stdout is not one JSON document (%v): %q\nstderr: %s", args, err, stdout.String(), stderr.String())
	}
	return d
}

func (w approveWorld) approval(t *testing.T) journeyApproval {
	t.Helper()
	var v homeView
	d := w.call(t, "home")
	if err := json.Unmarshal(d.Result, &v); d.Error != nil || err != nil || v.Journeys.Approval == nil {
		t.Fatalf("home: %+v, %v; want the journeys' approval", d.Error, err)
	}
	return *v.Journeys.Approval
}

// gitState is the checkout's HEAD and git status.
func (w approveWorld) gitState(t *testing.T) string {
	t.Helper()
	return gittest.Git(t, w.repo, "rev-parse", "HEAD") + gittest.Git(t, w.repo, "status", "--porcelain", "--untracked-files=all")
}

// The journeys document is approved from the Journeys screen (J9.7): Review
// and approve starts approve-journeys, which parks at the one gate with the
// journeys document alone, in a dirty worktree; while it waits, the screen
// leads to it and a second run is refused with it as the next action;
// approving turns the state to approved, leaves git status and HEAD as they
// were, and a run after that is refused as already approved.
//
// Not parallel: the run's driver runs in this process (--foreground), and its
// built-ins read ProdCaptain's home from the process's own environment.
func TestApproveJourneysFromScreen(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	writeFiles(t, w.repo, map[string]string{"docs/architecture.md": "architecture v2, not committed\n", "notes.txt": "untracked\n"})
	before := w.gitState(t)

	a := w.approval(t)
	if a.State != approvalNotApproved || a.Main == nil || !slices.Equal(a.Main.Argv, []string{"run", approveJourneys}) {
		t.Fatalf("approval %+v; want not_approved, with Review and approve", a)
	}
	d := w.call(t, append(a.Main.Argv, "--foreground")...)
	var started struct {
		Status string `json:"status"`
		Park   *struct {
			Data contract.GatePark `json:"data"`
		} `json:"park"`
	}
	if err := json.Unmarshal(d.Result, &started); d.Error != nil || err != nil || started.Status != string(model.ParkApproval) || started.Park == nil {
		t.Fatalf("run approve-journeys: %+v, %s; want it parked at the contracts gate", d.Error, d.Result)
	}
	id, park := d.RunID, started.Park.Data
	if len(park.Docs) != 1 || park.Docs[0].Path != "docs/journeys.md" || park.Since != contract.SinceApproved {
		t.Errorf("gate %+v; want the journeys document alone, since its last approval", park)
	}
	if a := w.approval(t); a.Main == nil || a.Main.ID != journeyOpenGate || a.Main.RunID != id || a.Main.Screen != "journeys" {
		t.Errorf("approval while the review waits %+v; want Open the review of %s", a, id)
	}
	if d := w.call(t, "run", approveJourneys); d.Error == nil || d.Error.Next != "prodcaptain status "+id || d.RunID != "" {
		t.Errorf("a second approve-journeys: %+v (run %q); want it refused, leading to %s", d.Error, d.RunID, id)
	}
	var status struct {
		Gate *gateView `json:"gate"`
	}
	if d := w.call(t, "status", id, "--graph"); d.Error != nil || json.Unmarshal(d.Result, &status) != nil || status.Gate == nil ||
		len(status.Gate.Documents) != 1 || status.Gate.Documents[0].Open != "file" || status.Gate.Documents[0].Note != noApproved || status.Gate.Approve == nil {
		t.Errorf("status --graph: %+v; want the gate with the journeys document opened whole, and Approve", status.Gate)
	}

	if d := w.call(t, "approve", id, "--sha256", park.ManifestSHA256, "--foreground"); d.Error != nil {
		t.Fatalf("approve: %+v", d.Error)
	}
	if a := w.approval(t); a.State != approvalApproved || a.Main != nil {
		t.Errorf("approval after approving %+v; want approved, with nothing to do", a)
	}
	if after := w.gitState(t); after != before {
		t.Errorf("git after approving:\n%s\nwant as before:\n%s", after, before)
	}
	if d := w.call(t, "run", approveJourneys); d.Error == nil || !strings.Contains(d.Error.Message, "already approved") || d.RunID != "" {
		t.Errorf("approve-journeys once approved: %+v (run %q); want it refused", d.Error, d.RunID)
	}
}

// During setup, the setup's own gate approves the journeys document:
// approve-journeys is refused, and the screen offers no approval.
func TestApproveJourneysRefusedDuringSetup(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleInception)
	if d := w.call(t, "run", approveJourneys); d.Error == nil || !strings.Contains(d.Error.Message, "being set up") || d.RunID != "" {
		t.Errorf("approve-journeys during setup: %+v (run %q); want it refused", d.Error, d.RunID)
	}
	if a := w.approval(t); a.Main != nil || !strings.Contains(a.Line, "set up") {
		t.Errorf("approval during setup %+v; want the setup's gate named, and no action", a)
	}
}
