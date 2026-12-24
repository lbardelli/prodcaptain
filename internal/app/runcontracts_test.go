package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
}
