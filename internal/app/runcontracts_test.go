package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// setContext replaces the context of profile id, under the approve world's
// home, with the JSON given, as an operator's edit or onboarding's contract
// setup would leave it.
func (w approveWorld) setContext(t *testing.T, id, context string) {
	t.Helper()
	file := filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects", id+".json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["context"] = json.RawMessage(context)
	out, _ := json.Marshal(doc)
	if err := os.WriteFile(file, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// J11.1, #182: with no contract document mapped, the Contracts screen and
// Home never say that every document is approved: they say none is mapped,
// and their main action sets the contracts up, by onboard-project.
func TestContractsScreenWithoutContracts(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleActive)
	w.setContext(t, "demo", `{"docs": []}`)

	v := w.contracts(t)
	if v.Mapped || v.Need != 0 || len(v.Documents) != 0 || strings.Contains(v.Line, "approved at") || !strings.Contains(v.Line, "maps no contract documents") {
		t.Errorf("contracts: mapped %t, need %d, %d documents, line %q; want none mapped, said so", v.Mapped, v.Need, len(v.Documents), v.Line)
	}
	if v.Main == nil || v.Main.ID != journeySetup || v.Main.Workflow != onboardProject || v.Main.Worktree != "" || v.Main.Label != contract.SetupLabel {
		t.Errorf("contracts main %+v; want Set up contracts, by onboard-project, here", v.Main)
	}
	var home homeView
	if d := w.call(t, "home"); json.Unmarshal(d.Result, &home) != nil || home.Contracts == nil || home.Contracts.Mapped ||
		home.Contracts.Main == nil || home.Contracts.Main.ID != journeySetup || strings.Contains(home.Contracts.Line, "approved at") {
		t.Errorf("Home's contracts %+v; want none mapped, with Set up contracts", home.Contracts)
	}
}

// J11.1, #182: a project whose profile links the project holding its
// contracts lists that project's documents, each with the project, their
// approval states read from its approvals, and their reviews in that
// project: none is selectable here, and an approve-contracts run of this
// project is refused.
func TestContractsScreenLinked(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleActive)
	design, _ := gittest.Clone(t)
	writeFiles(t, design, map[string]string{"docs/architecture.md": "the design's architecture\n"})
	gittest.Git(t, design, "add", "docs")
	gittest.Git(t, design, "commit", "-q", "-m", "contracts")
	writeFiles(t, filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects"), map[string]string{"design.json": `{"version": 1, "id": "design", "worktree": "` + design + `", "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`})
	w.setContext(t, "demo", `{"docs": [], "contracts_project": "design"}`)

	v := w.contracts(t)
	if !v.Mapped || v.Source == nil || v.Source.ID != "design" || v.Source.Worktree != design || v.Review != nil {
		t.Fatalf("contracts: mapped %t, source %+v, review %+v; want design's, with no selection here", v.Mapped, v.Source, v.Review)
	}
	if len(v.Documents) != 1 {
		t.Fatalf("documents %+v; want design's architecture alone", v.Documents)
	}
	d := v.Documents[0]
	if d.Path != "docs/architecture.md" || d.Project != "design" || d.Worktree != design || d.State != contract.StateNotApproved || d.Selectable {
		t.Errorf("document %+v; want design's architecture, not approved, not selectable here", d)
	}
	if m := d.Approval.Main; m == nil || m.ID != journeySetup || m.Workflow != approveContracts || m.Worktree != design || m.Params["documents"] != "docs/architecture.md" {
		t.Errorf("its review %+v; want approve-contracts in design", m)
	}
	if v.Main == nil || v.Main.Worktree != design || !strings.Contains(v.Line, "approve them there") {
		t.Errorf("main %+v, line %q; want the review in design", v.Main, v.Line)
	}
	if r := w.call(t, "run", approveContracts, "documents=docs/architecture.md"); r.Error == nil || !strings.Contains(r.Error.Message+r.Error.Next, "design") {
		t.Errorf("approve-contracts in demo: %+v; want it refused, naming design", r.Error)
	}
}

// J9.6, J9.7, ADR-018 (R2-1): in a project that links the project holding
// its contracts, Home's journeys are the holder's: its document, read in its
// worktree, with its approvals, and their review is a run there. demo's own
// journeys, approved here, are neither listed nor counted.
//
// Not parallel: approve-contracts' driver runs in this process
// (--foreground), and its built-ins read ProdCaptain's home from the process's
// own environment.
func TestLinkedJourneys(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	w.approveAlone(t, "docs/journeys.md")
	// A journey-builder run of demo's own, which no agent answers: open, it
	// is the builder demo's Journeys screen would show, before the link.
	if d := w.call(t, "run", journeyFlow, "--foreground"); d.RunID == "" {
		t.Fatalf("journey-builder in demo started no run: %+v", d.Error)
	}
	design, _ := gittest.Clone(t)
	writeFiles(t, design, map[string]string{"docs/journeys.md": strings.Replace(homeJourneysDoc, "J1 — Configure a project", "J1 — Plan in design", 1)})
	gittest.Git(t, design, "add", "docs")
	gittest.Git(t, design, "commit", "-q", "-m", "contracts")
	writeFiles(t, filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects"), map[string]string{"design.json": `{"version": 1, "id": "design", "worktree": "` + design + `", "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`})
	w.setContext(t, "demo", `{"docs": [], "contracts_project": "design"}`)

	var v homeView
	if d := w.call(t, "home"); d.Error != nil || json.Unmarshal(d.Result, &v) != nil {
		t.Fatalf("home: %+v", d.Error)
	}
	j := v.Journeys
	if j.Problem != "" || j.Document != "docs/journeys.md" || j.Project != "design" || j.Worktree != design {
		t.Fatalf("journeys: problem %q, document %q, project %q, worktree %q; want design's document, in its worktree", j.Problem, j.Document, j.Project, j.Worktree)
	}
	if len(j.List) == 0 || j.List[0].Title != "Plan in design" {
		t.Errorf("journeys %+v; want design's, read in its worktree", j.List)
	}
	a := j.Approval
	if a == nil || a.State != approvalNotApproved {
		t.Fatalf("approval %+v; want design's journeys not approved, whatever demo's own approvals say", a)
	}
	if m := a.Main; m == nil || m.ID != journeySetup || m.Workflow != approveContracts || m.Worktree != design || m.Params["documents"] != "docs/journeys.md" {
		t.Errorf("its review %+v; want approve-contracts in design, never in demo", m)
	}
	// They are built in design too (R3-1): no journey-builder is offered
	// here, and demo's own builder run isn't shown as theirs.
	if slices.ContainsFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == journeyFlow }) {
		t.Error("Home offers journey-builder in demo, whose journeys are design's")
	}
	if j.Builder != nil {
		t.Errorf("journeys builder %+v; want none from demo's runs", j.Builder)
	}
	// R4-3: so does a link that can't be followed.
	w.setContext(t, "demo", `{"docs": [], "contracts_project": "nowhere"}`)
	var broken homeView
	if d := w.call(t, "home"); d.Error != nil || json.Unmarshal(d.Result, &broken) != nil {
		t.Fatalf("home with a broken link: %+v", d.Error)
	}
	if slices.ContainsFunc(broken.Workflows, func(w homeWorkflow) bool { return w.Name == journeyFlow }) || broken.Journeys.Builder != nil {
		t.Errorf("with a link to nowhere: workflows %v, builder %+v; want no journey-builder here", broken.Workflows, broken.Journeys.Builder)
	}
}

// J1b.8, #182: a completed onboarding's next actions follow the contracts as
// they are now. While they aren't set up, setting them up comes first and
// Feature intake, which needs them, is not offered; a review of documents
// that only wait for approval follows the chosen issue; once every document
// is approved, the recorded setup goes and Feature intake is back.
//
// The actions are read from a next.json as a build before #182 wrote it,
// whose Feature intake is marked in no way: it waits for the contracts too.
func TestWithContracts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{onboarding.Dir + "/" + onboarding.NextFile: `{"v": 1, "actions": [
  {"id": "handoff", "label": "Develop issue #7", "workflow": "develop-issue", "values": {"issue": "7"}, "why": "The issue you chose."},
  {"id": "contracts", "label": "Set up contracts", "workflow": "onboard-project", "values": {}, "why": "None is mapped."},
  {"id": "contract-change-1", "label": "Feature intake", "workflow": "feature-intake", "values": {"goal": "Export"}, "why": "A contract change."}]}`})
	recorded := runNext(runs.Info{Status: runs.Completed, Workflow: onboardProject, Dir: dir})
	if len(recorded) != 3 {
		t.Fatalf("runNext read %v from the older next.json; want its 3 actions", recorded)
	}
	ids := func(c *contractsFacts) []string {
		var out []string
		for _, n := range withContracts(runFacts{next: slices.Clone(recorded)}, c).next {
			out = append(out, n.ID+" "+n.Workflow+" "+n.Worktree)
		}
		return out
	}
	setup := &contractsFacts{setup: &contract.SetupAction{Label: contract.SetupLabel, Workflow: onboardProject}}
	if got, want := ids(setup), []string{"contracts onboard-project ", "handoff develop-issue "}; !slices.Equal(got, want) {
		t.Errorf("unset contracts: %v; want %v", got, want)
	}
	linked := &contractsFacts{setup: &contract.SetupAction{Label: contract.SetupLabel, Workflow: onboardProject, Project: "design", Worktree: "/w/design", Linked: true}, mapped: true}
	if got, want := ids(linked), []string{"contracts onboard-project /w/design", "handoff develop-issue "}; !slices.Equal(got, want) {
		t.Errorf("unset contracts in design: %v; want %v", got, want)
	}
	approve := &contractsFacts{setup: &contract.SetupAction{Label: contract.ApproveLabel, Workflow: approveContracts}, mapped: true}
	if got, want := ids(approve), []string{"handoff develop-issue ", "contracts approve-contracts "}; !slices.Equal(got, want) {
		t.Errorf("contracts waiting for approval: %v; want %v", got, want)
	}
	if got, want := ids(&contractsFacts{mapped: true}), []string{"handoff develop-issue ", "contract-change-1 feature-intake "}; !slices.Equal(got, want) {
		t.Errorf("every contract approved: %v; want %v", got, want)
	}
	if got := ids(nil); len(got) != 3 {
		t.Errorf("no facts: %v; want the recorded actions", got)
	}

	// #191, R2-1: while the run's files wait to be saved or merged, Save the
	// contracts stays first, and no setup drafts them again; their review
	// stays.
	recorded = append([]nextAction{{ID: onboarding.SaveID, Label: "Merge the contracts' pull request", URL: "https://github.com/o/r/pull/12"}}, recorded...)
	if got, want := ids(setup), []string{"save  ", "handoff develop-issue "}; !slices.Equal(got, want) {
		t.Errorf("documents missing while the pull request waits: %v; want %v", got, want)
	}
	if got, want := ids(approve), []string{"save  ", "handoff develop-issue ", "contracts approve-contracts "}; !slices.Equal(got, want) {
		t.Errorf("documents to approve while the pull request waits: %v; want %v", got, want)
	}
}

// J11.3, J1b.8, ADR-018 (R4-1, R4-2): in a project that takes its contracts
// from another one, a run blocked on documents of that project is never
// offered Resume while they wait: its main action, on its screen and Home,
// reviews them in that project, for this run, whose Contracts screen offers
// the same review; once they are approved there, Resume checks again. A
// completed onboarding whose chosen issue cites them offers their review
// there first, and Develop issue first once they are approved.
//
// Not parallel, as TestBlockedRunAfterApprovalElsewhere.
func TestLinkedRunsApproveInTheHolder(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	design, _ := gittest.Clone(t)
	// design's roadmap is never approved: its review stays among the
	// onboarding's actions, wherever design's architecture puts it.
	writeFiles(t, design, map[string]string{"docs/architecture.md": "the design's architecture\n", "docs/roadmap.md": "the roadmap\n"})
	gittest.Git(t, design, "add", "docs")
	gittest.Git(t, design, "commit", "-q", "-m", "contracts")
	writeFiles(t, filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects"), map[string]string{"design.json": `{"version": 1, "id": "design", "worktree": "` + design + `", "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}, {"role": "roadmap", "path": "docs/roadmap.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`})
	w.setContext(t, "demo", `{"docs": [], "contracts_project": "design"}`)
	there := w
	there.repo = design
	const arch = "docs/architecture.md"

	id := w.parked(t, "develop-issue", func(id string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "contract", Reason: "the cited contract " + arch + " is not approved at its current revision in project design",
			Next: "approve " + arch + " in project design: open that project, and run `" + contract.ApproveCommand(id) + "` there, which then continues this run",
			Data: map[string]any{"v": 1, "linked": []any{arch}}}
	})
	review := func(m *mainAction, label string) bool {
		return m != nil && m.ID == mainStart && m.Label == label && m.Workflow == approveContracts && m.Worktree == design && m.Values["for"] == id
	}
	if s := w.stepOf(t, id); !review(s.Main, "Review and approve 1 document in design") || !strings.Contains(s.Line, "that approval continues this run") ||
		strings.Contains(s.Line, "It still needs you") {
		t.Errorf("blocked on design's architecture: %+v; want its review in design, for this run", s)
	}
	var home homeView
	if h := w.call(t, "home"); json.Unmarshal(h.Result, &home) != nil {
		t.Fatalf("home: %+v", h.Error)
	}
	if i := slices.IndexFunc(home.Runs.Waiting, func(r runRow) bool { return r.RunID == id }); i < 0 ||
		!review(home.Runs.Waiting[i].NextStep.Main, "Review and approve 1 document in design") || home.Runs.Waiting[i].State != "Blocked: 1 document needs approval in design" {
		t.Errorf("Home's waiting runs %+v; want %s with the review in design", home.Runs.Waiting, id)
	}
	if v := there.contracts(t); v.Main == nil || v.Main.ID != journeyReview || v.Main.Params["for"] != id || !strings.Contains(v.Line, "their review continues it") {
		t.Errorf("design's contracts main %+v, line %q; want the review for %s", v.Main, v.Line, id)
	}

	// R5-1: the screen a run's review in design opens leads with that run's
	// review, though another run waits for design's roadmap, which design
	// already reviews on its own.
	const roadmap = "docs/roadmap.md"
	other := w.parked(t, "develop-issue", func(id string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "contract", Reason: "the cited contract " + roadmap + " is not approved at its current revision in project design",
			Next: "approve " + roadmap + " in project design: open that project, and run `" + contract.ApproveCommand(id) + "` there, which then continues this run",
			Data: map[string]any{"v": 1, "linked": []any{roadmap}}}
	})
	reviewsFor := func(v contractsView, run string) bool {
		return v.Main != nil && v.Main.ID == journeyReview && v.Main.Label == "Review and approve 1 document for run "+run && v.Main.Params["for"] == run
	}
	for _, run := range []string{id, other} {
		if v := there.contracts(t, "--for="+run); !reviewsFor(v, run) {
			t.Errorf("design's contracts for %s: main %+v; want the review for %s, whichever run waits too", run, v.Main, run)
		}
	}
	unrelated := there.call(t, "run", approveContracts, "documents="+roadmap, "--foreground")
	if unrelated.Error != nil || unrelated.RunID == "" {
		t.Fatalf("approve-contracts documents=%s in design: %+v", roadmap, unrelated.Error)
	}
	if v := there.contracts(t); v.Main == nil || v.Main.RunID != unrelated.RunID {
		t.Errorf("design's contracts while %s reviews the roadmap: main %+v; want that review", unrelated.RunID, v.Main)
	}
	if v := there.contracts(t, "--for="+id); !reviewsFor(v, id) {
		t.Errorf("design's contracts for %s while %s reviews the roadmap: main %+v; want the review for %s", id, unrelated.RunID, v.Main, id)
	}
	// The roadmap's review doesn't continue the other run: it is opened,
	// and the run is resumed after.
	if v := there.contracts(t, "--for="+other); v.Main == nil || v.Main.ID != journeyOpenGate || v.Main.RunID != unrelated.RunID || !strings.Contains(v.Line, "then resume run "+other) {
		t.Errorf("design's contracts for %s while %s reviews the roadmap: main %+v, line %q; want that review, then Resume", other, unrelated.RunID, v.Main, v.Line)
	}
	if a := there.call(t, "abandon", unrelated.RunID); a.Error != nil {
		t.Fatalf("abandon %s: %+v", unrelated.RunID, a.Error)
	}
	if a := w.call(t, "abandon", other); a.Error != nil {
		t.Fatalf("abandon %s: %+v", other, a.Error)
	}
	// A run that no longer waits, or that is no run, leaves the screen as it is.
	for _, run := range []string{other, "no-such-run"} {
		if v := there.contracts(t, "--for="+run); !reviewsFor(v, id) {
			t.Errorf("design's contracts for %s: main %+v; want the review for %s, which still waits", run, v.Main, id)
		}
	}
	if d := there.call(t, "contracts", "--for="); d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("contracts --for= with no run: %+v; want it refused", d.Error)
	}

	// While design reviews them for this run, the run leads to it.
	d := there.call(t, "run", approveContracts, "for="+id, "--foreground")
	if d.Error != nil || d.RunID == "" {
		t.Fatalf("approve-contracts for=%s in design: %+v", id, d.Error)
	}
	if s := w.stepOf(t, id); !review(s.Main, "Open its review in design") || strings.Contains(s.Line, "then resume") {
		t.Errorf("while %s reviews it: %+v; want its review, which continues this run", d.RunID, s)
	}
	if v := there.contracts(t, "--for="+id); v.Main == nil || v.Main.ID != journeyOpenGate || v.Main.RunID != d.RunID || v.Main.Label != "Open its review" ||
		!strings.Contains(v.Line, "approving them there continues it") {
		t.Errorf("design's contracts for %s while %s reviews them for it: main %+v, line %q; want that review", id, d.RunID, v.Main, v.Line)
	}
	// Stopped before its gate lists them, it still reviews them for the run.
	if st := there.call(t, "stop", d.RunID); st.Error != nil {
		t.Fatalf("stop %s: %+v", d.RunID, st.Error)
	}
	if v := there.contracts(t, "--for="+id); v.Main == nil || v.Main.ID != journeyOpenGate || v.Main.RunID != d.RunID {
		t.Errorf("design's contracts for %s once %s stopped: main %+v; want that review still", id, d.RunID, v.Main)
	}
	if a := there.call(t, "abandon", d.RunID); a.Error != nil {
		t.Fatalf("abandon %s: %+v", d.RunID, a.Error)
	}
	// Approved there, by another review, Resume checks again.
	there.approveAlone(t, arch)
	if m := w.mainOf(t, id); m == nil || m.ID != runs.ActionResume {
		t.Errorf("approved in design: main %+v; want Resume", m)
	}
	if a := w.call(t, "abandon", id); a.Error != nil {
		t.Fatalf("abandon %s: %+v", id, a.Error)
	}

	// R4-2: the onboarding's chosen issue cites design's architecture.
	writeFiles(t, design, map[string]string{arch: "the design's architecture, v2\n"})
	onboarded := w.parked(t, onboardProject, func(string) *model.Park { return nil })
	var info struct {
		Dir string `json:"dir"`
	}
	if d := w.call(t, "status", onboarded); json.Unmarshal(d.Result, &info) != nil || info.Dir == "" {
		t.Fatalf("status %s: %+v", onboarded, d.Error)
	}
	writeFiles(t, filepath.Join(info.Dir, onboarding.Dir), map[string]string{onboarding.NextFile: `{"v": 1, "contracts_project": "design", "cited_elsewhere": ["` + arch + `"], "actions": [
  {"id": "handoff", "label": "Develop issue #7", "workflow": "develop-issue", "values": {"issue": "7"}, "why": "The issue you chose."},
  {"id": "contracts", "label": "Review and approve the contracts", "workflow": "approve-contracts", "values": {}, "why": "Not approved.", "project": "design", "worktree": "` + design + `"}]}`})
	actions := func() []nextAction {
		var g graphView
		if d := w.call(t, "status", onboarded, "--graph"); d.Error != nil || json.Unmarshal(d.Result, &g) != nil || len(g.NextActions) == 0 {
			t.Fatalf("status %s --graph: %+v", onboarded, d.Error)
		}
		return g.NextActions
	}
	first := func() nextAction { return actions()[0] }
	if n := first(); n.ID != onboarding.ContractsID || n.Worktree != design || !strings.Contains(n.Why, "Develop issue follows once they are approved there") {
		t.Errorf("first action %+v; want the review in design, before Develop issue", n)
	}
	there.approveAlone(t, arch)
	// The profile requires no check: Add a check comes with Develop issue,
	// just before it (#198), and the roadmap's review still follows.
	var order []string
	for _, n := range actions() {
		order = append(order, n.ID+" "+n.Workflow)
	}
	if want := []string{onboarding.AddCheckID + " ", "handoff " + onboarding.DevelopIssue, onboarding.ContractsID + " " + approveContracts}; !slices.Equal(order, want) {
		t.Errorf("next actions %v once design approved it; want Add a check, Develop issue, then the roadmap's review", order)
	}
}
