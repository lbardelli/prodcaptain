package app

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx"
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
	review := reviewOf("Review and approve", "docs/journeys.md")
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
		{"own review waiting", approvalNotApproved, profile.LifecycleActive, gate(approveContracts), "Your review of this document waits for you",
			&journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: "r-1", Screen: "journeys"}},
		{"own review under way", approvalNotApproved, profile.LifecycleActive, &runs.Info{Run: runs.Run{ID: "r-1", Workflow: approveContracts}, Status: runs.Interrupted},
			"Your review of this document is already under way: run r-1 is interrupted",
			&journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: "r-1", Screen: "journeys"}},
		{"builder at its gate", approvalChanged, profile.LifecycleActive, gate(journeyFlow), "Run r-1 (Map user journeys) waits at its contracts gate",
			&journeyMain{ID: journeyOpenGate, Label: "Open its gate", RunID: "r-1", Screen: "journeys"}},
		{"setup at its gate", approvalNotApproved, profile.LifecycleInception, gate(projectInception), "Run r-1 (New project) waits at its contracts gate",
			&journeyMain{ID: journeyOpenGate, Label: "Open its gate", RunID: "r-1", Screen: "run"}},
	} {
		a := &journeyApproval{State: c.state, Problem: "no access"}
		offerJourneys(a, c.lifecycle, c.gate, "docs/journeys.md")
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

// A review already under way blocks a second one whatever its status, until
// it ends: an approve-contracts run counts while it runs, is interrupted,
// stopped or parked, before its gate as at it, and no longer once it is
// completed, failed or abandoned. A run of another workflow counts only
// while it waits at a contracts gate that lists the document.
func TestApprovalRunFor(t *testing.T) {
	t.Parallel()
	const doc = "docs/journeys.md"
	atGate := func(paths ...string) *model.Park {
		docs := []any{}
		for _, p := range paths {
			docs = append(docs, map[string]any{"path": p})
		}
		return &model.Park{Kind: model.ParkApproval, Data: map[string]any{"docs": docs}}
	}
	for _, c := range []struct {
		name, workflow, status string
		park                   *model.Park
		counts                 bool
	}{
		{"review running", approveContracts, runs.Running, nil, true},
		{"review interrupted before its gate", approveContracts, runs.Interrupted, nil, true},
		{"review stopped", approveContracts, runs.Stopped, nil, true},
		{"review at its gate", approveContracts, string(model.ParkApproval), atGate(doc), true},
		{"review blocked", approveContracts, string(model.ParkBlocked), nil, true},
		{"review completed", approveContracts, runs.Completed, nil, false},
		{"review failed", approveContracts, runs.Failed, nil, false},
		{"review abandoned", approveContracts, runs.Abandoned, nil, false},
		{"builder at a gate listing it", journeyFlow, string(model.ParkApproval), atGate(doc), true},
		{"builder at a gate listing others", journeyFlow, string(model.ParkApproval), atGate("docs/architecture.md"), false},
		{"builder running", journeyFlow, runs.Running, nil, false},
		{"builder stopped", journeyFlow, runs.Stopped, nil, false},
	} {
		got := contract.ApprovalRunFor([]runs.Info{{Run: runs.Run{ID: "r-1", Workflow: c.workflow}, Status: c.status, Park: c.park}}, doc)
		if (got != nil) != c.counts {
			t.Errorf("%s: ApprovalRunFor found a run: %t; want %t", c.name, got != nil, c.counts)
		}
	}
	// A review for=<run>, before its gate, approves what that run is blocked
	// on: its own project's documents, or, for a run of a project whose
	// contracts another one holds, that project's (R4-1).
	for _, key := range []string{"approve", "linked"} {
		blocked := runs.Info{Run: runs.Run{ID: "r-2", Workflow: "develop-issue"}, Status: string(model.ParkBlocked),
			Park: &model.Park{Kind: model.ParkBlocked, Data: map[string]any{key: []any{doc}}}}
		review := runs.Info{Run: runs.Run{ID: "r-1", Workflow: approveContracts, Params: map[string]string{"for": "r-2"}}, Status: runs.Running}
		if got := contract.ApprovalRunFor([]runs.Info{review, blocked}, doc); got == nil || got.ID != "r-1" {
			t.Errorf("a review for a run blocked on %s %s: ApprovalRunFor = %+v; want r-1", key, doc, got)
		}
	}
}

// journeysRun is the command the Journeys screen's Review and approve runs.
var journeysRun = []string{"run", approveContracts, "documents=docs/journeys.md"}

// mainArgs is the command an approval action runs: its argv, then each
// param as <name>=<value>, by name.
func mainArgs(m *journeyMain) []string {
	out := slices.Clone(m.Argv)
	for _, k := range slices.Sorted(maps.Keys(m.Params)) {
		out = append(out, k+"="+m.Params[k])
	}
	return out
}

// oldADR is an ADR the approve world's project had from the start, which
// never changed.
const oldADR = "docs/adr/ADR-001-old.md"

// approveWorld is an active project whose journeys document is committed,
// with the commands run in its checkout and the shipped workflows.
type approveWorld struct {
	repo string
	vars map[string]string
}

func newApproveWorld(t *testing.T, lifecycle string) approveWorld {
	t.Helper()
	repo, _ := gittest.Clone(t)
	writeFiles(t, repo, map[string]string{"docs/journeys.md": homeJourneysDoc, "docs/architecture.md": "architecture v1\n", oldADR: "# ADR-001: an old decision\n"})
	gittest.Git(t, repo, "add", "docs")
	gittest.Git(t, repo, "commit", "-q", "-m", "contracts")
	home := t.TempDir()
	w := approveWorld{repo: repo, vars: map[string]string{"HOME": home, "PRODCAPTAIN_HOME": filepath.Join(home, ".prodcaptain"), "PATH": "/usr/bin:/bin"}}
	doctortest.CurrentReleases(t, w.vars["PRODCAPTAIN_HOME"])
	writeFiles(t, home, map[string]string{"demo.json": `{"id": "demo", "worktree": "` + repo + `", "lifecycle": "` + lifecycle + `",
		"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}, {"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}]},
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
// and approve starts approve-contracts, which parks at the one gate with the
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
	if a.State != approvalNotApproved || a.Main == nil || !slices.Equal(mainArgs(a.Main), journeysRun) {
		t.Fatalf("approval %+v; want not_approved, with Review and approve of the journeys document", a)
	}
	d := w.call(t, append(mainArgs(a.Main), "--foreground")...)
	var started struct {
		Status string `json:"status"`
		Park   *struct {
			Data contract.GatePark `json:"data"`
		} `json:"park"`
	}
	if err := json.Unmarshal(d.Result, &started); d.Error != nil || err != nil || started.Status != string(model.ParkApproval) || started.Park == nil {
		t.Fatalf("run approve-contracts: %+v, %s; want it parked at the contracts gate", d.Error, d.Result)
	}
	id, park := d.RunID, started.Park.Data
	if len(park.Docs) != 1 || park.Docs[0].Path != "docs/journeys.md" || park.Since != contract.SinceApproved {
		t.Errorf("gate %+v; want the journeys document alone, since its last approval", park)
	}
	if a := w.approval(t); a.Main == nil || a.Main.ID != journeyOpenGate || a.Main.RunID != id || a.Main.Screen != "journeys" {
		t.Errorf("approval while the review waits %+v; want Open the review of %s", a, id)
	}
	if d := w.call(t, journeysRun...); d.Error == nil || d.Error.Next != "prodcaptain status "+id || d.RunID != "" {
		t.Errorf("a second approve-contracts: %+v (run %q); want it refused, leading to %s", d.Error, d.RunID, id)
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
	if d := w.call(t, journeysRun...); d.Error == nil || !strings.Contains(d.Error.Message, "already approved") || d.RunID != "" {
		t.Errorf("approve-contracts once approved: %+v (run %q); want it refused", d.Error, d.RunID)
	}

	// The journeys change and are committed: the next review opens the
	// document as a diff against the approved text, which git has.
	writeFiles(t, w.repo, map[string]string{"docs/journeys.md": homeJourneysDoc + "\nA new line.\n"})
	gittest.Git(t, w.repo, "commit", "-q", "-m", "journeys changed", "--", "docs/journeys.md")
	d = w.call(t, append(journeysRun, "--foreground")...)
	if d.Error != nil || d.RunID == "" || d.RunID == id {
		t.Fatalf("the second approve-contracts: %+v (run %q); want a new review", d.Error, d.RunID)
	}
	status.Gate = nil
	if d := w.call(t, "status", d.RunID, "--graph"); d.Error != nil || json.Unmarshal(d.Result, &status) != nil || status.Gate == nil || len(status.Gate.Documents) != 1 {
		t.Fatalf("status --graph of the second review: %+v, %+v; want its gate with the journeys document", d.Error, status.Gate)
	}
	doc := status.Gate.Documents[0]
	if doc.Open != "diff" || doc.Note != "" || doc.Change != docChanged {
		t.Errorf("the second review's document opens %q, change %q, note %q; want a changed document as a diff, with no note", doc.Open, doc.Change, doc.Note)
	}
	if got := doc.Base != nil && *doc.Base == homeJourneysDoc; !got {
		t.Errorf("the second review's diff base is the approved text: %t; want true", got)
	}
}

// During setup, the setup's own gate approves the journeys document:
// approve-contracts is refused, and the screen offers no approval.
func TestApproveJourneysRefusedDuringSetup(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleInception)
	if d := w.call(t, journeysRun...); d.Error == nil || !strings.Contains(d.Error.Message, "being set up") || d.RunID != "" {
		t.Errorf("approve-contracts during setup: %+v (run %q); want it refused", d.Error, d.RunID)
	}
	if a := w.approval(t); a.Main != nil || !strings.Contains(a.Line, "set up") {
		t.Errorf("approval during setup %+v; want the setup's gate named, and no action", a)
	}
}

// A review started but not yet at its gate, here one whose driver never ran,
// already approves the document: Home leads to it, and a second
// approve-contracts is refused with it as the next action. Abandoning it, as
// its screen offers, clears the refusal, and Home offers Review and approve
// again.
func TestApproveJourneysUnderWay(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleActive)
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	id := filepath.Base(createRun(t, a, w.vars["PRODCAPTAIN_HOME"], approveContracts, map[string]string{"documents": "docs/journeys.md"}))

	if got := w.approval(t); got.Main == nil || got.Main.ID != journeyOpenGate || got.Main.RunID != id || !strings.Contains(got.Line, "already under way") {
		t.Errorf("approval while the review is under way %+v; want Open the review of %s", got, id)
	}
	if d := w.call(t, journeysRun...); d.Error == nil || d.Error.Next != "prodcaptain status "+id || d.RunID != "" {
		t.Errorf("a second approve-contracts: %+v (run %q); want it refused, leading to %s", d.Error, d.RunID, id)
	}
	if d := w.call(t, "abandon", id); d.Error != nil {
		t.Fatalf("abandon %s: %+v", id, d.Error)
	}
	if got := w.approval(t); got.Main == nil || got.Main.ID != journeyReview {
		t.Errorf("approval once the review is abandoned %+v; want Review and approve", got)
	}
	p, err := profile.Load(w.vars["PRODCAPTAIN_HOME"], "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.refuseApproveContracts(w.vars["PRODCAPTAIN_HOME"], p, map[string]string{"documents": "docs/journeys.md"}, ""); err != nil {
		t.Errorf("approve-contracts once the review is abandoned: %v; want it allowed", err)
	}
}

// Re-running a stopped review is never refused because of the run it
// replaces, which the rerun abandons; it is refused while another review is
// under way, with that one as the next action. Abandoning that other one, as
// the refusal leads to, lets the rerun start the replacement, which reaches
// its gate.
//
// Not parallel: the rerun's driver runs in this process (--foreground), and
// its built-ins read ProdCaptain's home from the process's own environment.
func TestRerunStoppedApproveJourneys(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	stopped := filepath.Base(createRun(t, a, w.vars["PRODCAPTAIN_HOME"], approveContracts, map[string]string{"documents": "docs/journeys.md"}))
	if d := w.call(t, "stop", stopped); d.Error != nil {
		t.Fatalf("stop %s: %+v", stopped, d.Error)
	}
	other := filepath.Base(createRun(t, a, w.vars["PRODCAPTAIN_HOME"], approveContracts, map[string]string{"documents": "docs/journeys.md"}))

	if d := w.call(t, "rerun", stopped); d.Error == nil || d.Error.Next != "prodcaptain status "+other || strings.Contains(d.Error.Message, stopped) || d.RunID != stopped {
		t.Errorf("rerun %s while %s is under way: %+v (run %q); want it refused, leading to %s, with no new run", stopped, other, d.Error, d.RunID, other)
	}
	if d := w.call(t, "abandon", other); d.Error != nil {
		t.Fatalf("abandon %s: %+v", other, d.Error)
	}
	d := w.call(t, "rerun", stopped, "--foreground")
	var started struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(d.Result, &started); d.Error != nil || err != nil || d.RunID == "" || d.RunID == stopped || started.Status != string(model.ParkApproval) {
		t.Fatalf("rerun %s once it is the only review: %+v (run %q, %s); want its replacement at the contracts gate", stopped, d.Error, d.RunID, d.Result)
	}
	if got := w.approval(t); got.Main == nil || got.Main.RunID != d.RunID {
		t.Errorf("approval after the rerun %+v; want Open the review of %s", got, d.RunID)
	}
}

// During setup, a setup run waiting at its contracts gate, which lists the
// journeys document, is the next action of a refused approve-contracts, as
// Home leads to it: found by the checkout, whatever id the setup run names.
// Once it no longer waits there, the refusal is the setup's own.
func TestApproveJourneysRefusedAtSetupGate(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleInception)
	bfHome := w.vars["PRODCAPTAIN_HOME"]
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	spec, err := a.setupSpec(bfHome, w.repo, "other-id")
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Workflow, spec.Params = nil, projectInception, map[string]string{"nothing_built_yet": "confirmed", "id": "other-id"}
	dir, r, err := runs.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{StepID: "prerequisites"}}, Params: r.Params}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	park := &model.Park{Kind: model.ParkApproval, Step: "prerequisites", Data: map[string]any{"docs": []any{map[string]any{"path": "docs/journeys.md"}}}}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status, l.Park = model.StatusParked, park }); err != nil {
		t.Fatal(err)
	}

	if got := w.approval(t); got.Main == nil || got.Main.RunID != r.ID {
		t.Errorf("Home during setup %+v; want it to lead to the setup run %s at its gate", got, r.ID)
	}
	if d := w.call(t, journeysRun...); d.Error == nil || d.Error.Next != "prodcaptain status "+r.ID || !strings.Contains(d.Error.Message, r.ID) || d.RunID != "" {
		t.Errorf("approve-contracts while the setup run waits at its gate: %+v (run %q); want it refused, leading to %s", d.Error, d.RunID, r.ID)
	}
	if d := w.call(t, "abandon", r.ID); d.Error != nil {
		t.Fatalf("abandon %s: %+v", r.ID, d.Error)
	}
	if d := w.call(t, journeysRun...); d.Error == nil || !strings.Contains(d.Error.Message, "being set up") || d.RunID != "" {
		t.Errorf("approve-contracts during setup, with no run at a gate: %+v (run %q); want the setup's refusal", d.Error, d.RunID)
	}
}

// A changed document at a since-approved gate opens whole with the true
// reason: no approved revision in git when the park names none, and its
// text unreadable or too long to carry when it names one.
func TestSinceApprovedDocNotes(t *testing.T) {
	t.Parallel()
	repo, _ := gittest.Clone(t)
	big := filepath.Join(t.TempDir(), "big.md")
	writeFiles(t, filepath.Dir(big), map[string]string{"big.md": strings.Repeat("x", maxBase+1)})
	bigBlob := strings.TrimSpace(gittest.Git(t, repo, "hash-object", "-w", big))
	for _, c := range []struct {
		name, blob, note string
	}{
		{"no approved revision", "", noApproved},
		{"approved revision git can't read", strings.Repeat("0", 40), noApprovedText},
		{"approved revision too long", bigBlob, noApprovedText},
	} {
		d := map[string]any{"path": "docs/journeys.md", "role": "user_journey", "changed": true}
		if c.blob != "" {
			d["base_blob"] = c.blob
		}
		doc := sinceApprovedDoc(t.Context(), gitx.Repo{Dir: repo}, repo, d)
		if doc.Open != "file" || doc.Note != c.note || doc.Base != nil {
			t.Errorf("%s: opens %q, note %q, base given %t; want the whole file, note %q, no base", c.name, doc.Open, doc.Note, doc.Base != nil, c.note)
		}
	}
}

// contracts is the Contracts screen's view model.
func (w approveWorld) contracts(t *testing.T, args ...string) contractsView {
	t.Helper()
	var v contractsView
	d := w.call(t, append([]string{"contracts"}, args...)...)
	if err := json.Unmarshal(d.Result, &v); d.Error != nil || err != nil {
		t.Fatalf("contracts %v: %+v, %v", args, d.Error, err)
	}
	return v
}

// J11.1, J11.2: the Contracts screen lists every contract document and each
// ADR, the one that never changed included, with its state; Review and
// approve of one document approves it alone, from the screen, with no claim
// and nothing written to git, and the count Home shows follows.
//
// Not parallel: the run's driver runs in this process (--foreground), and its
// built-ins read ProdCaptain's home from the process's own environment.
func TestContractsScreen(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	before := w.gitState(t)

	v := w.contracts(t)
	var paths []string
	for _, d := range v.Documents {
		paths = append(paths, d.Path)
		if d.State != contract.StateNotApproved || !d.Selectable || !d.Open || d.Approval.Main == nil || d.Approval.Main.ID != journeyReview {
			t.Errorf("%s: %+v; want not approved, selectable, openable, with Review and approve", d.Path, d)
		}
	}
	if want := []string{"docs/journeys.md", "docs/architecture.md", oldADR}; !slices.Equal(paths, want) {
		t.Fatalf("the screen lists %v; want %v", paths, want)
	}
	if v.Need != 3 || v.Main == nil || v.Main.Label != "Review and approve all 3 documents" || v.Review == nil {
		t.Errorf("need %d, main %+v, review %+v; want 3, Review and approve all, and a selection", v.Need, v.Main, v.Review)
	}
	var home homeView
	if d := w.call(t, "home"); json.Unmarshal(d.Result, &home) != nil || home.Contracts == nil || home.Contracts.Need != 3 {
		t.Errorf("Home's count %+v; want 3", home.Contracts)
	}

	// Review and approve the old ADR alone, as its row offers.
	adr := v.Documents[2].Approval.Main
	d := w.call(t, append(mainArgs(adr), "--foreground")...)
	var started struct {
		Park *struct {
			Data contract.GatePark `json:"data"`
		} `json:"park"`
	}
	if err := json.Unmarshal(d.Result, &started); d.Error != nil || err != nil || started.Park == nil || len(started.Park.Data.Docs) != 1 || started.Park.Data.Docs[0].Path != oldADR {
		t.Fatalf("%v: %+v, %s; want the gate with the old ADR alone", mainArgs(adr), d.Error, d.Result)
	}
	if v := w.contracts(t); v.Main == nil || v.Main.ID != journeyOpenGate || v.Main.RunID != d.RunID || v.Documents[2].Selectable {
		t.Errorf("while the review waits: main %+v, ADR %+v; want Open the review of %s, the ADR not selectable", v.Main, v.Documents[2], d.RunID)
	}
	if a := w.call(t, "approve", d.RunID, "--sha256", started.Park.Data.ManifestSHA256, "--foreground"); a.Error != nil {
		t.Fatalf("approve: %+v", a.Error)
	}
	v = w.contracts(t)
	if v.Documents[2].State != contract.StateApproved || v.Need != 2 || v.Documents[0].State != contract.StateNotApproved {
		t.Errorf("after approving the ADR: %+v (need %d); want it approved alone", v.Documents, v.Need)
	}
	if after := w.gitState(t); after != before {
		t.Errorf("git after approving:\n%s\nwant as before:\n%s", after, before)
	}
}

// text is one command's text output, as the terminal shows it.
func (w approveWorld) text(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	run(args, &stdout, &stderr, env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo})
	return stdout.String() + stderr.String()
}

// blockedOn makes a develop-issue run of the project blocked at its contract
// check on docs, which an approval resolves, as contract.check parks it.
func (w approveWorld) blockedOn(t *testing.T, docs ...string) string {
	t.Helper()
	return w.parked(t, "develop-issue", func(id string) *model.Park {
		approve := make([]any, len(docs))
		for i, d := range docs {
			approve[i] = d
		}
		return &model.Park{Kind: model.ParkBlocked, Step: "contract", Reason: "the cited contracts are not approved at their current revision",
			Next: contract.ApproveNext(id), Data: map[string]any{"v": 1, "approve": approve}}
	})
}

// parked is a new run of workflow in demo, at its contract step, with the
// lifecycle park gives it: parked at that step, or completed when park is
// nil.
func (w approveWorld) parked(t *testing.T, workflow string, park func(id string) *model.Park) string {
	t.Helper()
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	spec, err := a.runSpec(w.vars["PRODCAPTAIN_HOME"], "demo")
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Workflow, spec.Params = nil, workflow, map[string]string{}
	if workflow == "develop-issue" {
		spec.Params["issue"] = "7"
	}
	dir, r, err := runs.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{StepID: "contract"}}, Params: r.Params}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	p := park(r.ID)
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		if l.Status, l.Park = model.StatusParked, p; p == nil {
			l.Status = model.StatusCompleted
		}
	}); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// stepOf is the run id's next step on its own screen.
func (w approveWorld) stepOf(t *testing.T, id string) nextStep {
	t.Helper()
	var g graphView
	if d := w.call(t, "status", id, "--graph"); d.Error != nil || json.Unmarshal(d.Result, &g) != nil {
		t.Fatalf("status %s --graph: %+v", id, d.Error)
	}
	return g.NextStep
}

// mainOf is the main action of the run id's next step on its own screen.
func (w approveWorld) mainOf(t *testing.T, id string) *mainAction {
	t.Helper()
	return w.stepOf(t, id).Main
}

// approveAlone approves doc alone with approve-contracts documents=doc, as
// the Contracts screen's row does. waiting, when given, is called while
// that review waits at its gate, with its run.
func (w approveWorld) approveAlone(t *testing.T, doc string, waiting ...func(review string)) {
	t.Helper()
	d := w.call(t, "run", approveContracts, "documents="+doc, "--foreground")
	var started struct {
		Park *struct {
			Data contract.GatePark `json:"data"`
		} `json:"park"`
	}
	if err := json.Unmarshal(d.Result, &started); d.Error != nil || err != nil || started.Park == nil {
		t.Fatalf("approve-contracts documents=%s: %+v", doc, d.Error)
	}
	for _, f := range waiting {
		f(d.RunID)
	}
	if a := w.call(t, "approve", d.RunID, "--sha256", started.Park.Data.ManifestSHA256, "--foreground"); a.Error != nil {
		t.Fatalf("approve: %+v", a.Error)
	}
}

// J11.3 (R1-1): a blocked run's approval names only the documents it is
// blocked on that still need approval. Approved elsewhere, one at a time,
// they leave Review and approve 1 document, whose gate lists that one
// alone, and then Resume, in the CLI's next action too; its approval is
// then refused with Resume as the next action.
//
// Not parallel: the run's driver runs in this process (--foreground), and its
// built-ins read ProdCaptain's home from the process's own environment.
func TestBlockedRunAfterApprovalElsewhere(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	id := w.blockedOn(t, oldADR, "docs/architecture.md")
	forRun := []string{"run", approveContracts, "for=" + id}
	if m := w.mainOf(t, id); m == nil || m.ID != mainApprove || m.Label != "Review and approve 2 documents" {
		t.Fatalf("blocked on two documents: main %+v; want Review and approve 2 documents", m)
	}

	// While that review waits, the run leads to it, and says to resume
	// after it: only a review for this run continues it.
	w.approveAlone(t, oldADR, func(review string) {
		s := w.stepOf(t, id)
		if s.Main == nil || s.Main.ID != mainOpenGate || s.Main.RunID != review || !strings.Contains(s.Line, "then resume this run") || strings.Contains(s.Line, "continues on its own") {
			t.Errorf("while %s reviews the ADR: %+v; want Open the review, and Resume after it", review, s)
		}
		// The CLI's next action says the same (R2-1).
		if out := w.text(t, "status", id); !strings.Contains(out, "`prodcaptain status "+review+"`), then `prodcaptain resume "+id+"`") || strings.Contains(out, "for="+id) {
			t.Errorf("prodcaptain status %s while %s reviews the ADR:\n%s\nwant that review, then Resume, as the next action", id, review, out)
		}
	})
	if m := w.mainOf(t, id); m == nil || m.ID != mainApprove || m.Label != "Review and approve 1 document" {
		t.Errorf("with the ADR approved elsewhere: main %+v; want Review and approve 1 document", m)
	}
	d := w.call(t, append(forRun, "--foreground")...)
	var started struct {
		Park *struct {
			Data contract.GatePark `json:"data"`
		} `json:"park"`
	}
	if err := json.Unmarshal(d.Result, &started); d.Error != nil || err != nil || started.Park == nil {
		t.Fatalf("%v: %+v", forRun, d.Error)
	}
	var gate []string
	for _, doc := range started.Park.Data.Docs {
		gate = append(gate, doc.Path)
	}
	if !slices.Equal(gate, []string{"docs/architecture.md"}) {
		t.Errorf("the gate for %s lists %v; want only the document that still needs approval", id, gate)
	}
	if a := w.call(t, "abandon", d.RunID); a.Error != nil {
		t.Fatalf("abandon %s: %+v", d.RunID, a.Error)
	}

	w.approveAlone(t, "docs/architecture.md")
	if m := w.mainOf(t, id); m == nil || m.ID != runs.ActionResume {
		t.Errorf("with every document approved elsewhere: main %+v; want Resume", m)
	}
	var home homeView
	if h := w.call(t, "home"); json.Unmarshal(h.Result, &home) != nil {
		t.Fatalf("home: %+v", h.Error)
	}
	i := slices.IndexFunc(home.Runs.Waiting, func(r runRow) bool { return r.RunID == id })
	if i < 0 || home.Runs.Waiting[i].NextStep.Main == nil || home.Runs.Waiting[i].NextStep.Main.ID != runs.ActionResume {
		t.Errorf("Home's waiting runs %+v; want %s with Resume", home.Runs.Waiting, id)
	}
	if out := w.text(t, "status", id); !strings.Contains(out, "next: resume it with `prodcaptain resume "+id+"`") || strings.Contains(out, "for="+id) {
		t.Errorf("prodcaptain status %s:\n%s\nwant Resume as the next action, not the approval", id, out)
	}
	if r := w.call(t, forRun...); r.Error == nil || r.Error.Next != "prodcaptain resume "+id || r.RunID != "" {
		t.Errorf("%v once approved: %+v (run %q); want it refused, with Resume next", forRun, r.Error, r.RunID)
	}
}

// R2-2: a run blocked on an ADR deleted since needs no approval of it, and
// says so truly: Resume, with no claim that the ADR is approved, on its
// screen and in the refusal of its approval.
//
// Not parallel, as TestBlockedRunAfterApprovalElsewhere.
func TestBlockedRunOnDeletedDocument(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	id := w.blockedOn(t, oldADR)
	if err := os.Remove(filepath.Join(w.repo, filepath.FromSlash(oldADR))); err != nil {
		t.Fatal(err)
	}
	if s := w.stepOf(t, id); s.Main == nil || s.Main.ID != runs.ActionResume || strings.Contains(s.Line, "approved now") || !strings.Contains(s.Line, "gone") {
		t.Errorf("blocked on a deleted ADR: %+v; want Resume, saying it may be gone, not that it is approved", s)
	}
	if r := w.call(t, "run", approveContracts, "for="+id); r.Error == nil || r.Error.Next != "prodcaptain resume "+id || strings.Contains(r.Error.Message, "are approved") || !strings.Contains(r.Error.Message, "gone") {
		t.Errorf("approve-contracts for=%s: %+v; want it refused with Resume next, saying it may be gone, not that it is approved", id, r.Error)
	}
}

// J3b.7: `prodcaptain run approve-contracts pr=<n>`, Approve and merge, is
// refused unless a milestone run of the project records pull request n as
// waiting for approval and it is open on GitHub, with documents= or for=,
// and while another run approves it. Accepted, it sets ready_head to the
// head readiness approved. Following the refusal's next action, an ended
// review abandoned, clears it. Once Approve and merge merged it, or someone
// merged it by hand, it is refused, and its issue no longer waits.
func TestApproveAndMergeRefusals(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleActive)
	gh := ghtest.New(t)
	w.vars["PRODCAPTAIN_GH"] = gh.Path
	const view = "pr view 7 --repo o/r --json state"
	bfHome := w.vars["PRODCAPTAIN_HOME"]
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	p, err := profile.Load(bfHome, "demo")
	if err != nil {
		t.Fatal(err)
	}
	refused := func(params map[string]string, says string) {
		t.Helper()
		err := a.refuseApproveContracts(bfHome, p, params, "")
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("approve-contracts %v: %v; want it refused, saying %q", params, err, says)
		}
	}
	refused(map[string]string{"pr": "7"}, "no milestone run of demo waits for the approval of pull request #7")
	refused(map[string]string{"pr": "x"}, "is not a pull request's number")
	refused(map[string]string{"ready_head": "abc"}, "ready_head= goes only with pr=")

	dir := createRun(t, a, bfHome, "deliver-milestone", map[string]string{"milestone": "6"})
	writeFiles(t, dir, map[string]string{milestone.LedgerFile: `{"v": 1, "repo": "o/r", "milestone": {"number": 6, "title": "M6", "url": ""}, "waiting": [], "set_aside_in_a_row": 0,
		"items": [{"issue": 3, "title": "Edit the journeys", "state": "waiting_approval", "pr": {"number": 7, "url": "https://github.com/o/r/pull/7"}, "head": "` + strings.Repeat("a", 40) + `", "quota_waits": 0, "resumed": 0}]}`})
	refused(map[string]string{"pr": "7", "documents": "docs/journeys.md"}, "pr= chooses the documents to approve")
	// Merged by hand on GitHub: nothing to approve.
	gh.Once(t, view, ghtest.Reply{Stdout: "MERGED\n"})
	refused(map[string]string{"pr": "7"}, "pull request #7 is merged, not open")
	gh.On(t, view, ghtest.Reply{Stdout: "OPEN\n"})
	params := map[string]string{"pr": "#7"}
	if err := a.refuseApproveContracts(bfHome, p, params, ""); err != nil || params["pr"] != "7" || params["ready_head"] != strings.Repeat("a", 40) {
		t.Fatalf("approve-contracts pr=7: %v, params %v; want it allowed, with the head readiness approved", err, params)
	}

	// Another review of the same pull request, under way.
	id := filepath.Base(createRun(t, a, bfHome, approveContracts, map[string]string{"pr": "7"}))
	refused(map[string]string{"pr": "7"}, "run "+id+" already approves pull request #7")
	// R2-1: a rerun replaces it, as `prodcaptain rerun` of the stopped review
	// passes it, so it is no other review under way; a second, separate one
	// still is.
	if err := a.refuseApproveContracts(bfHome, p, map[string]string{"pr": "7"}, id); err != nil {
		t.Errorf("rerun of %s: %v; want it allowed", id, err)
	}
	other := filepath.Base(createRun(t, a, bfHome, approveContracts, map[string]string{"pr": "7"}))
	if err := a.refuseApproveContracts(bfHome, p, map[string]string{"pr": "7"}, id); err == nil || !strings.Contains(err.Error(), "run "+other+" already approves pull request #7") {
		t.Errorf("rerun of %s while %s reviews #7 too: %v; want it refused, naming %s", id, other, err, other)
	}
	if d := w.call(t, "abandon", other); d.Error != nil {
		t.Fatalf("abandon %s: %+v", other, d.Error)
	}
	if d := w.call(t, "abandon", id); d.Error != nil {
		t.Fatalf("abandon %s: %+v", id, d.Error)
	}
	if err := a.refuseApproveContracts(bfHome, p, map[string]string{"pr": "7"}, ""); err != nil {
		t.Errorf("approve-contracts pr=7 once the other review is abandoned: %v; want it allowed", err)
	}

	// Approve and merge to its end: its contract.merge recorded the merge.
	// The issue no longer waits, Approve and merge is no longer offered,
	// and a second one is refused.
	merger := createRun(t, a, bfHome, approveContracts, map[string]string{"pr": "7"})
	writeFiles(t, merger, map[string]string{contract.MergedFile: `{"pr": 7, "head": "` + strings.Repeat("a", 40) + `", "at": "2026-12-25T00:00:00Z"}`})
	refused(map[string]string{"pr": "7"}, "no milestone run of demo waits for the approval of pull request #7")
	info, err := runs.Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	if next := runNext(info); len(next) != 0 {
		t.Errorf("next = %+v, want no Approve and merge once it merged", next)
	}
	if m := outputOf(info).milestone; m == nil || m.Issues[0].State != milestone.StateMerged || !strings.Contains(m.Issues[0].Reason, filepath.Base(merger)) || m.Issues[0].Next != "" {
		t.Errorf("milestone output %+v, want #3 merged by %s, with no next action", m, filepath.Base(merger))
	}
}
