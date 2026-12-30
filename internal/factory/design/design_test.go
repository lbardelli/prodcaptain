package design

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// --- the workflows

func workflow(t *testing.T, name string) model.Workflow {
	t.Helper()
	data, err := fs.ReadFile(prodcaptain.Content, "workflows/"+name)
	if err != nil {
		t.Fatal(err)
	}
	w, err := loader.ParseWorkflowSource(data, name, loader.Options{})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return w
}

// ran lists what the steps of feature-intake run once its path is chosen,
// in order, sub-workflows inlined with the params they are given: each
// skill a prompt is composed for (as "skill:<name> <class>"), each other
// built-in, each agent (as "agent:<role> <mode>") and each sub-workflow. A
// step whose skip_if holds is left out with every step it holds, as the
// engine's ShouldSkipStep decides from the params and the chosen path.
func ran(t *testing.T, list []model.Step, params map[string]string, path string) []string {
	t.Helper()
	ctx := &model.ExecutionContext{Params: params, CapturedVariables: map[string]model.CapturedValue{
		"chosen": model.NewCapturedMap(map[string]string{"path": path}),
	}}
	var out []string
	for i := range list {
		s := &list[i]
		if s.SkipIf != "" {
			skip, err := exec.ShouldSkipStep(s.SkipIf, ctx, s.ID)
			if err != nil {
				t.Fatalf("%s: %v", s.ID, err)
			}
			if skip {
				continue
			}
		}
		switch {
		case s.Builtin == prompt.ComposeName:
			out = append(out, "skill:"+s.With["skill"]+" "+s.With["class"])
		case s.Builtin != "":
			out = append(out, s.Builtin)
		case s.Agent != "":
			out = append(out, "agent:"+s.Agent+" "+string(s.Mode))
		case s.Workflow != "":
			out = append(out, "workflow:"+s.Workflow)
			out = append(out, ran(t, workflow(t, s.Workflow).Steps, s.Params, path)...)
		}
		out = append(out, ran(t, s.Steps, params, path)...)
	}
	return out
}

// designed is what feature-intake runs after intake.path on the given path.
func designed(t *testing.T, path string) []string {
	t.Helper()
	all := ran(t, workflow(t, "feature-intake-v1.0.yaml").Steps, map[string]string{"goal": "g", "issue": "", "path": path}, path)
	i := slices.Index(all, intake.PathName)
	if i < 0 {
		t.Fatalf("feature-intake runs no %s: %v", intake.PathName, all)
	}
	return all[i+1:]
}

// The design path's steps after solution-architecture, in OldFactory's order
// (standard-design-v1.1.yaml:44-87): the contract-doc update, the gate, the
// plan reviews, plan-to-issues, then the claim's release.
var afterArchitecture = []string{
	"skill:contract-doc-update interactive", "guard.no_git_moves", "agent:designer interactive", "guard.no_git_moves", "handoff.validate",
	"contract.manifest", "gate.contracts",
	PlanInputName, "skill:implementation-plan interactive", "guard.no_git_moves", "agent:designer interactive", "guard.no_git_moves", "handoff.validate",
	PlanName, "skill:implementation-plan-review read-only", "agent:reviewer autonomous", ReviewName,
	intake.CheckReviewName, "workflow:plan-to-issues-v1.0.yaml",
	"preflight.run", "pin.verify", "publish.structure", "publish.prefetch", "skill:plan-to-issues read-only", "agent:drafter autonomous",
	"publish.validate", "publish.issues", "publish.place",
	"claim.release",
}

// research is the design's research pass, after its preflight and start.
var research = []string{
	"preflight.run", StartName,
	"skill:research-codebase edit", "guard.no_git_moves", "agent:designer autonomous", "guard.no_git_moves", "handoff.validate",
}

// J2.5: on the architecture path, feature-intake runs architecture-design,
// which runs standard-design with entry=architecture: solution-architecture
// runs, interactive as the designer between the git-move guards, after the
// research and before the contract-doc update. design.start names its
// output, which the contract-doc update reads and the manifest allows.
func TestArchitecturePathRunsSolutionArchitecture(t *testing.T) {
	t.Parallel()
	got := designed(t, intake.PathArchitecture)
	want := append([]string{"workflow:architecture-design-v1.0.yaml", "workflow:standard-design-v1.0.yaml"}, research...)
	want = append(want, "skill:solution-architecture interactive", "guard.no_git_moves", "agent:designer interactive", "guard.no_git_moves", "handoff.validate")
	want = append(want, afterArchitecture...)
	if !slices.Equal(got, want) {
		t.Errorf("the architecture path runs\n%v\nwant\n%v", got, want)
	}

	f := setup(t, intake.PathArchitecture)
	c := f.ok(t, StartName, "entry", EntryArchitecture)
	arch := "docs/" + f.date + "-export-summary-solution-architecture.md"
	if c["architecture"] != arch {
		t.Errorf("architecture = %q; want %s", c["architecture"], arch)
	}
	if !strings.Contains(c["architecture_args"], "write it to "+arch+", and no other file") {
		t.Errorf("architecture_args = %q; want the output named", c["architecture_args"])
	}
	for _, key := range []string{"contracts_inputs", "prior_outputs"} {
		if !slices.Contains(strings.Split(c[key], ","), arch) {
			t.Errorf("%s = %q; want the architecture among them", key, c[key])
		}
	}
	if !strings.Contains(c["contracts_args"], "writing each ADR it proposes that the operator agrees to") {
		t.Errorf("contracts_args = %q; want the ADRs written by the contract-doc update", c["contracts_args"])
	}
}

// J2.5: on the standard design path, feature-intake runs standard-design,
// which skips solution-architecture: design.start names no architecture
// output, and no step reads one.
func TestStandardPathSkipsSolutionArchitecture(t *testing.T) {
	t.Parallel()
	got := designed(t, intake.PathStandardDesign)
	want := append(append([]string{"workflow:standard-design-v1.0.yaml"}, research...), afterArchitecture...)
	if !slices.Equal(got, want) {
		t.Errorf("the standard design path runs\n%v\nwant\n%v", got, want)
	}
	// The direct and stop paths design nothing.
	for _, path := range []string{intake.PathDirect, intake.PathStop} {
		if got := designed(t, path); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "design") }) {
			t.Errorf("the %s path runs %v", path, got)
		}
	}

	f := setup(t, intake.PathStandardDesign)
	c := f.ok(t, StartName, "entry", EntryStandard)
	if c["architecture"] != "" || c["architecture_args"] != "" || strings.Contains(c["contracts_inputs"]+c["prior_outputs"]+c["contracts_args"], "architecture") {
		t.Errorf("the standard path's captures name an architecture: %v", c)
	}
	// The entry must be the intake's path.
	f.errs(t, StartName, []string{"entry", EntryArchitecture}, "the design record is for entry standard")
	g := setup(t, intake.PathStandardDesign)
	g.errs(t, StartName, []string{"entry", EntryArchitecture}, "the intake followed the standard_design path, not architecture")
}

// #182: in a project whose profile links the project that holds its
// contracts, the design parks blocked at its start, before any agent step:
// only a run of that project changes them. Its action plans the feature
// there, from this run's brief, and ending this run.
func TestDesignStartParksInALinkedProject(t *testing.T) {
	t.Parallel()
	f := setup(t, intake.PathStandardDesign)
	design := t.TempDir()
	writeFile(t, filepath.Join(f.home, "projects", "design.json"), `{"version": 1, "id": "design", "worktree": "`+design+`", "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`)
	w, _ := json.Marshal(f.worktree)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [], "contracts_project": "design", "plans_dir": "docs/plans", "research_dir": "docs/research"},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	// The goal goes with the action, quoted as one word where the operator
	// pastes it (R1-2): from a goal, the goal; from an issue, the issue by
	// its repository, which names it in design too.
	const goal = "Let operators export the summary, as JSON"
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "feature-intake", Project: "demo", Worktree: f.worktree, Params: map[string]string{"goal": goal}})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	park := func() (steps.Result, contract.SetupPark) {
		t.Helper()
		res, err := f.run(t, StartName, "entry", EntryStandard)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "only a run of that project changes them") ||
			!strings.Contains(res.Outcome.Next, "prodcaptain abandon run-1") || !strings.Contains(res.Outcome.Next, "in "+design) {
			t.Fatalf("design.start: %+v; want blocked, planning it in design and ending this run", res.Outcome)
		}
		p, ok := res.Output.(contract.SetupPark)
		if !ok || p.ContractSetup == nil || p.ContractSetup.Workflow != "feature-intake" || p.ContractSetup.Project != "design" || p.ContractSetup.Worktree != design {
			t.Fatalf("output %#v; want Feature intake in design", res.Output)
		}
		return res, p
	}
	res, p := park()
	if got := p.ContractSetup.Values["goal"]; got != goal {
		t.Errorf("Plan it in design carries goal %q; want the run's goal %q", got, goal)
	}
	if !strings.Contains(res.Outcome.Next, "prodcaptain run feature-intake 'goal="+goal+"'") {
		t.Errorf("next %q; want the goal quoted as one shell word", res.Outcome.Next)
	}

	ref := "o/r#7"
	state, _ := json.Marshal(intake.State{V: 1, Source: intake.Source{Kind: "issue", Ref: &ref, Number: 7, URL: "https://github.com/o/r/issues/7"}, Preset: intake.PathAuto,
		Slug: "export-summary", Brief: "docs/plans/export-summary.brief.json", Written: map[string]string{}, Research: []string{"docs/research/r1.md"}, Path: intake.PathStandardDesign})
	writeFile(t, filepath.Join(f.runDir, intake.Dir, intake.StateFile), string(state))
	writeFile(t, filepath.Join(f.runDir, intake.Dir, intake.IssueFile), `{"repo": "o/r", "number": 7, "title": "Export the summary", "url": "https://github.com/o/r/issues/7", "state": "OPEN", "body": "", "comments": []}`)
	if _, p = park(); p.ContractSetup.Values["goal"] != "o/r#7: Export the summary (https://github.com/o/r/issues/7)" || p.ContractSetup.Values["issue"] != "" {
		t.Errorf("from an issue, Plan it in design carries %v; want the goal o/r#7 with its title, and no issue number", p.ContractSetup.Values)
	}
}

// J2.5: the research pass runs before the contract-doc update, reads the
// brief and the intake loop's research, and writes the one document the
// contract-doc update then reads. The manifest allows both research
// documents, which the design wrote since its base.
func TestResearchRunsBeforeContractDocUpdate(t *testing.T) {
	t.Parallel()
	for _, path := range []string{intake.PathStandardDesign, intake.PathArchitecture} {
		got := designed(t, path)
		res, cdu := slices.Index(got, "skill:research-codebase edit"), slices.Index(got, "skill:contract-doc-update interactive")
		if res < 0 || cdu < 0 || res > cdu || got[res+2] != "agent:designer autonomous" {
			t.Errorf("on the %s path, the research pass doesn't run headless before the contract-doc update: %v", path, got)
		}
	}

	f := setup(t, intake.PathStandardDesign)
	c := f.ok(t, StartName, "entry", EntryStandard)
	doc := "docs/research/" + f.date + "-export-summary-design.md"
	if c["research"] != doc || !strings.Contains(c["research_args"], "write the research document to "+doc+", and no other file") {
		t.Errorf("research = %q, args %q; want %s", c["research"], c["research_args"], doc)
	}
	if want := "docs/plans/export-summary.brief.json,docs/plans/export-summary.brief.md,docs/research/r1.md"; c["research_inputs"] != want {
		t.Errorf("research_inputs = %q; want %s", c["research_inputs"], want)
	}
	if !slices.Contains(strings.Split(c["contracts_inputs"], ","), doc) || !strings.Contains(c["contracts_args"], "from its research "+doc) {
		t.Errorf("the contract-doc update doesn't read the research: inputs %q, args %q", c["contracts_inputs"], c["contracts_args"])
	}
	if want := "docs/research/r1.md," + doc; c["prior_outputs"] != want {
		t.Errorf("prior_outputs = %q; want %s", c["prior_outputs"], want)
	}

	// A resume reuses the record, and a taken name gets a suffix.
	writeFile(t, filepath.Join(f.worktree, filepath.FromSlash(doc)), "# research\n")
	if again := f.ok(t, StartName, "entry", EntryStandard); again["research"] != doc || again["base_git_sha"] != c["base_git_sha"] {
		t.Errorf("a resume gave %v; want the record's %v", again, c)
	}
	g := setup(t, intake.PathStandardDesign)
	writeFile(t, filepath.Join(g.worktree, filepath.FromSlash(doc)), "# kept\n")
	if c := g.ok(t, StartName, "entry", EntryStandard); c["research"] != strings.TrimSuffix(doc, ".md")+"-2.md" {
		t.Errorf("research = %q over a kept document; want the -2 name", c["research"])
	}
}

// J2.6: a brief edited after the intake wrote it stops the design before
// anything runs, and so does a kept contracts summary or manifest at the
// brief's names, which the design would write over; once moved out of the
// way, the design starts.
func TestStartRefusesAnEditedBrief(t *testing.T) {
	t.Parallel()
	f := setup(t, intake.PathStandardDesign)
	writeFile(t, filepath.Join(f.worktree, "docs/plans/export-summary.brief.json"), "{}\n")
	f.fails(t, StartName, []string{"entry", EntryStandard}, "changed after the intake wrote it", "restore docs/plans/export-summary.brief.json")

	for _, rel := range []string{"docs/plans/export-summary.contracts.md", "docs/plans/export-summary.contracts.json"} {
		g := setup(t, intake.PathStandardDesign)
		g.write(t, rel, "kept\n")
		g.fails(t, StartName, []string{"entry", EntryStandard}, "the design would write over "+rel, "move "+rel+" out of the way")
		if _, found, _ := ReadState(g.runDir); found {
			t.Errorf("a refused start over %s saved a design record", rel)
		}
		if err := os.Rename(filepath.Join(g.worktree, filepath.FromSlash(rel)), filepath.Join(g.worktree, filepath.FromSlash(rel))+".kept"); err != nil {
			t.Fatal(err)
		}
		if c := g.ok(t, StartName, "entry", EntryStandard); c["contracts"] != "docs/plans/export-summary.contracts.md" {
			t.Errorf("after the move: contracts %q", c["contracts"])
		}
	}
}

// J2.7, D5: each turn writes, then revises the plan, which must cite the
// approved manifest; a fresh reviewer reviews it, and ProdCaptain writes the
// review with the plan's sha256 it reviewed. A blocked review with reviews
// left ends the turn; one that passes ends the reviews, and
// intake.check_review then binds the plan.
func TestPlanReviewLoop(t *testing.T) {
	t.Parallel()
	f := setup(t, intake.PathStandardDesign)
	f.budget(t, 2)
	c := f.ok(t, StartName, "entry", EntryStandard)
	plan, review := c["plan"], c["review"]
	if plan != "docs/plans/"+f.date+"-export-summary.md" || review != strings.TrimSuffix(plan, ".md")+".review.md" {
		t.Errorf("plan %q, review %q", plan, review)
	}
	ref := f.manifest(t, c["manifest"])

	in := f.ok(t, PlanInputName, "turn", "0")
	if !strings.HasPrefix(in["args"], "Write the implementation plan") || !strings.Contains(in["args"], "contract_manifest: "+ref) ||
		strings.Contains(in["inputs"], review) || !strings.Contains(in["inputs"], c["manifest"]) {
		t.Errorf("turn 0's plan input = %v", in)
	}
	// #260: the plan step checks the plan as design.plan does before the
	// operator accepts it, with the command its grant allows; #329: with the
	// feature brief whose check plan it carries.
	check, err := prompt.PlanCheckCommand(plan)
	if err != nil {
		t.Fatal(err)
	}
	check += " --brief docs/plans/export-summary.brief.json"
	if !strings.Contains(in["args"], "Before you ask the operator to accept the plan, check it with exactly `"+check+"`") ||
		!strings.HasSuffix(in["args"], "contract_manifest: "+ref+".") {
		t.Errorf("turn 0's plan args = %q; want the plan check %q before the manifest", in["args"], check)
	}
	f.fails(t, PlanName, []string{"turn", "0"}, "there is no plan at "+plan, "write the plan to "+plan)
	f.write(t, plan, "---\ncontract_manifest: docs/plans/other.json@abc\n---\n# Plan\n")
	f.fails(t, PlanName, []string{"turn", "0"}, "not the approved manifest", "contract_manifest: "+ref)
	// #184: a production criterion without its own **P<n> is refused before
	// the review, naming its line.
	f.write(t, plan, "---\ncontract_manifest: "+ref+"\n---\n# Plan\n\n#### Production criteria:\n- [ ] Deployment replays. Threshold: every migration.\n")
	f.fails(t, PlanName, []string{"turn", "0"}, "line 7: production criterion \"Deployment replays. Threshold: every migration.\" has no **P<n>",
		"number each production criterion of "+plan)
	// #260: requirements that don't apply, listed as bare bullets, are
	// refused with the form that lists them as the fix; in that form, the
	// plan passes.
	criteria := "---\ncontract_manifest: " + ref + "\n---\n# Plan\n\n#### Production criteria:\n" +
		"- [ ] **P1 (replay).** Threshold: every migration. Verification: a test. Owner: operator. Timing: PR checks.\n"
	f.write(t, plan, criteria+"- Reliability: availability (no service).\n")
	f.fails(t, PlanName, []string{"turn", "0"}, "line 8: production criterion \"Reliability: availability (no service).\" has no **P<n>",
		publish.NotApplicableRequirement)
	f.write(t, plan, criteria+"- Not applicable — Reliability: availability: the product runs no service.\n")
	f.ok(t, PlanName, "turn", "0")
	first := "---\ncontract_manifest: " + ref + "\n---\n# Plan\n"
	f.write(t, plan, first)
	planned := f.ok(t, PlanName, "turn", "0")
	if planned["plan_sha256"] != contract.SHA256([]byte(first)) || !strings.HasPrefix(planned["inputs"], plan+",") ||
		strings.Contains(planned["inputs"], review) {
		t.Errorf("design.plan = %v", planned)
	}
	// The review's prose need not repeat the Blockers: the file the next
	// turn reads names each.
	f.answer(t, "plan-review-0.json", `{"verdict": "blocked", "blockers": ["Phase 2 cites no journey step.", "No rollback."], "review": "Blocked."}`)
	if got := f.ok(t, ReviewName, "turn", "0", "answer", "plan-review-0.json"); got["pass"] != "false" {
		t.Errorf("a blocked review with one left: pass %q; want false", got["pass"])
	}
	f.wantReview(t, review, contract.SHA256([]byte(first)), "blocked")
	if text, _ := os.ReadFile(filepath.Join(f.worktree, filepath.FromSlash(review))); !strings.Contains(string(text),
		"\n## Blockers\n\n- Phase 2 cites no journey step.\n- No rollback.\n\n## Review\n\nBlocked.\n") {
		t.Errorf("the review is %q; want it to list each Blocker, then the review", text)
	}

	in = f.ok(t, PlanInputName, "turn", "1")
	if !strings.HasPrefix(in["args"], "Revise the implementation plan "+plan) || !strings.Contains(in["args"], "every Blocker of its review "+review) ||
		!strings.HasSuffix(in["inputs"], ","+plan+","+review) {
		t.Errorf("turn 1's plan input = %v", in)
	}
	second := first + "\nPhase 2 delivers J2.7.\n"
	f.write(t, plan, second)
	// #252: a later reviewer reads the last review, to check its Blockers.
	if planned = f.ok(t, PlanName, "turn", "1"); !strings.HasSuffix(planned["inputs"], ","+review) {
		t.Errorf("turn 1's reviewer inputs = %q; want the last review %s among them", planned["inputs"], review)
	}
	f.answer(t, "plan-review-1.json", `{"verdict": "pass", "blockers": [], "review": "No Blocker."}`)
	if got := f.ok(t, ReviewName, "turn", "1", "answer", "plan-review-1.json"); got["pass"] != "true" {
		t.Errorf("a passing review: pass %q; want true", got["pass"])
	}
	f.wantReview(t, review, contract.SHA256([]byte(second)), "pass")
	if got := f.intake(t, intake.CheckReviewName, "plan", plan, "review", review); got.Outcome.Status != steps.StatusOK {
		t.Errorf("intake.check_review after the passing review: %+v", got.Outcome)
	}

	// The reviewer only reads: a plan changed during its review fails the
	// step, and no review is written.
	f.ok(t, PlanName, "turn", "1")
	f.write(t, plan, second+"edited\n")
	f.fails(t, ReviewName, []string{"turn", "1", "answer", "plan-review-1.json"}, "changed during its review", "restore "+plan)
	f.wantReview(t, review, contract.SHA256([]byte(second)), "pass")
}

// #329: the plan carries the feature brief's check plan, word for word, in
// its Check plan section, before its review: a plan without a line, or with
// one changed, is refused, naming the line to copy, and passes once it is
// copied, as the next action says.
func TestPlanCarriesTheBriefCheckPlan(t *testing.T) {
	t.Parallel()
	f := setup(t, intake.PathStandardDesign)
	entry := publish.CheckPlan{ID: "T1", Criterion: "The export holds every finding.", Check: "db-test",
		TestPlan:    &publish.TestPlan{Runner: "scripts/dev.sh test", Setup: "the local database stack", Data: "the test seed", DataSource: publish.DataFixture},
		Outstanding: []string{}}
	data, err := json.Marshal(map[string]any{"slug": "export-summary", "check_plan": []publish.CheckPlan{entry}})
	if err != nil {
		t.Fatal(err)
	}
	brief := "docs/plans/export-summary.brief.json"
	f.write(t, brief, string(data))
	state, _ := json.Marshal(intake.State{V: 1, Source: intake.Source{Kind: "goal"}, Preset: intake.PathAuto, Slug: "export-summary",
		Brief: brief, Written: map[string]string{brief: contract.SHA256(data)}, Research: []string{"docs/research/r1.md"}, Path: intake.PathStandardDesign})
	writeFile(t, filepath.Join(f.runDir, intake.Dir, intake.StateFile), string(state))
	c := f.ok(t, StartName, "entry", EntryStandard)
	plan := c["plan"]
	head := "---\ncontract_manifest: " + f.manifest(t, c["manifest"]) + "\n---\n# Plan\n"

	f.write(t, plan, head)
	res := f.fails(t, PlanName, []string{"turn", "0"}, "doesn't carry the check plan of the feature brief "+brief, "## Check plan section of "+plan)
	if !strings.Contains(res.Outcome.Reason, strings.TrimSuffix(entry.Line(), ".")) {
		t.Errorf("reason %q; want the line to copy", res.Outcome.Reason)
	}
	f.write(t, plan, head+"\n## Check plan\n\n- "+strings.Replace(entry.Line(), "the test seed", "production data", 1)+"\n")
	f.fails(t, PlanName, []string{"turn", "0"}, "the Check plan section's T1 differs from the brief's", "word for word")
	f.write(t, plan, head+"\n## Check plan\n\n- "+entry.Line()+"\n")
	f.ok(t, PlanName, "turn", "0")
}

// P17, J8.10: the plan reviews stop at the research budget. When the last
// one the budget allows finds Blockers, the run fails with
// plan_review_budget_exhausted, the Blockers and a next action; resuming
// passes only once the saved review names the plan's current sha256 with
// verdict: pass. A budget of 0 still allows one review.
func TestPlanReviewBudgetExhausted(t *testing.T) {
	t.Parallel()
	f := setup(t, intake.PathStandardDesign)
	f.budget(t, 0)
	c := f.ok(t, StartName, "entry", EntryStandard)
	plan, review := c["plan"], c["review"]
	f.write(t, plan, "---\ncontract_manifest: "+f.manifest(t, c["manifest"])+"\n---\n# Plan\n")
	f.ok(t, PlanName, "turn", "0")
	f.answer(t, "plan-review-0.json", `{"verdict": "blocked", "blockers": ["No rollback.", "No test of the gate."], "review": "Blocked."}`)
	with := []string{"turn", "0", "answer", "plan-review-0.json"}
	res := f.fails(t, ReviewName, with, ReviewBudgetExhausted+": 1 of 1 plan reviews found Blockers in "+plan+"; unresolved: No rollback.; No test of the gate.",
		"fix the Blockers in "+plan)
	if res.Captures["pass"] != "" {
		t.Errorf("an exhausted budget captures pass %q; want \"\", which never ends the reviews", res.Captures["pass"])
	}
	if !strings.Contains(res.Outcome.Next, "save the review to "+review) || !strings.Contains(res.Outcome.Next, "prodcaptain resume ") {
		t.Errorf("next %q", res.Outcome.Next)
	}

	// The resume re-runs the step: still blocked, then a plan fixed but not
	// reviewed, then the operator's fix and review.
	f.fails(t, ReviewName, with, `has verdict "blocked"`, "fix the Blockers")
	ref := f.manifest(t, c["manifest"])
	fixed := "---\ncontract_manifest: " + ref + "\n---\n# Plan\n\nRollback: revert.\n"
	f.write(t, plan, fixed)
	f.fails(t, ReviewName, with, "is of sha256", "fix the Blockers")

	// A plan fixed outside the run must still cite the approved manifest,
	// whatever its saved review says, before plan-to-issues publishes it.
	for _, wrong := range []string{"# Plan\n\nRollback: revert.\n", "---\ncontract_manifest: docs/plans/other.contracts.json@abc\n---\n# Plan\n"} {
		f.write(t, plan, wrong)
		f.write(t, review, "---\nplan_sha256: "+contract.SHA256([]byte(wrong))+"\nverdict: pass\n---\nNo Blocker.\n")
		f.fails(t, ReviewName, with, ReviewBudgetExhausted+": the plan "+plan+" cites contract_manifest", "write contract_manifest: "+ref+" in the frontmatter of "+plan)
	}
	f.write(t, plan, fixed)
	f.write(t, review, "---\nplan_sha256: "+contract.SHA256([]byte(fixed))+"\nverdict: pass\n---\nNo Blocker.\n")
	if got := f.ok(t, ReviewName, with...); got["pass"] != "true" {
		t.Errorf("after the fix: pass %q; want true", got["pass"])
	}
}

// J2.6–J2.8: the design publishes its plan only against the manifest the
// gate approved. It gives plan-to-issues that manifest, which hands it to
// every publish step, and each binds the plan to it (publish's
// TestPlanManifestBound), however the plan changed since design.review.
func TestDesignPublishesAgainstItsManifest(t *testing.T) {
	t.Parallel()
	i := slices.IndexFunc(workflow(t, "standard-design-v1.0.yaml").Steps, func(s model.Step) bool { return s.Workflow == "plan-to-issues-v1.0.yaml" })
	if i < 0 {
		t.Fatal("standard-design runs no plan-to-issues")
	}
	if got := workflow(t, "standard-design-v1.0.yaml").Steps[i].Params["approved_manifest"]; got != "{{design.manifest}}" {
		t.Errorf("plan-to-issues gets approved_manifest %q; want the design's, {{design.manifest}}", got)
	}
	var publish []string
	for _, s := range workflow(t, "plan-to-issues-v1.0.yaml").Steps {
		if strings.HasPrefix(s.Builtin, "publish.") {
			publish = append(publish, s.Builtin)
			if s.With["manifest"] != "{{approved_manifest}}" {
				t.Errorf("%s gets manifest %q; want {{approved_manifest}}", s.ID, s.With["manifest"])
			}
		}
	}
	if want := []string{"publish.structure", "publish.prefetch", "publish.validate", "publish.issues", "publish.place"}; !slices.Equal(publish, want) {
		t.Errorf("plan-to-issues' publish steps are %v; want %v", publish, want)
	}
}

// --- the fixture

// fixture is a run of feature-intake for the project demo whose intake
// followed a design path from the brief docs/plans/export-summary.brief.json,
// after one research pass, docs/research/r1.md.
type fixture struct {
	worktree, home, runDir, date string
	env                          []string
}

func setup(t *testing.T, path string) fixture {
	t.Helper()
	worktree, _ := gittest.Clone(t)
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	f := fixture{worktree: worktree, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1"), date: "2026-12-22"}
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}], "plans_dir": "docs/plans", "research_dir": "docs/research"},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+ReviewSchema+".json")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.runDir, stateio.SnapshotDir, "schemas", ReviewSchema+".json"), string(data))
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "feature-intake", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	brief := "docs/plans/export-summary.brief.json"
	text := `{"slug": "export-summary"}` + "\n"
	f.write(t, brief, text)
	f.write(t, "docs/plans/export-summary.brief.md", "# Export summary\n")
	f.write(t, "docs/research/r1.md", "# Research\n")
	state, _ := json.Marshal(intake.State{V: 1, Source: intake.Source{Kind: "goal"}, Preset: intake.PathAuto, Slug: "export-summary",
		Brief: brief, Written: map[string]string{brief: contract.SHA256([]byte(text))}, Research: []string{"docs/research/r1.md"}, Path: path})
	writeFile(t, filepath.Join(f.runDir, intake.Dir, intake.StateFile), string(state))
	f.env = append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home)
	return f
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// write writes the worktree file rel.
func (f fixture) write(t *testing.T, rel, text string) {
	t.Helper()
	writeFile(t, filepath.Join(f.worktree, filepath.FromSlash(rel)), text)
}

// budget pins the run's research budget.
func (f fixture) budget(t *testing.T, n int) {
	t.Helper()
	if err := profile.WritePins(f.runDir, profile.Pins{Budgets: map[string]int{"research": n}}); err != nil {
		t.Fatal(err)
	}
}

// manifest writes the contract manifest at rel, and gives its citation.
func (f fixture) manifest(t *testing.T, rel string) string {
	t.Helper()
	text := `{"feature_slug": "export-summary"}` + "\n"
	f.write(t, rel, text)
	return rel + "@" + contract.SHA256([]byte(text))
}

// answer saves the reviewer's answer as the engine does.
func (f fixture) answer(t *testing.T, name, text string) {
	t.Helper()
	writeFile(t, filepath.Join(f.runDir, prompt.AnswersDir, name), text)
}

func (f fixture) wantReview(t *testing.T, rel, sha, verdict string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.worktree, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	at, _ := contract.Frontmatter(string(data), "plan_sha256")
	v, _ := contract.Frontmatter(string(data), "verdict")
	if at != sha || v != verdict {
		t.Errorf("the review %s names plan_sha256 %q, verdict %q; want %s, %s", rel, at, v, sha, verdict)
	}
}

func (f fixture) input(with []string) steps.Input {
	in := steps.Input{StepID: "step", RunDir: f.runDir, ProjectRoot: f.worktree, WorkingDir: f.worktree, With: map[string]string{}}
	for i := 0; i+1 < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	return in
}

func (f fixture) run(t *testing.T, name string, with ...string) (steps.Result, error) {
	t.Helper()
	fn := Designer{Env: f.env, Now: func() time.Time { return time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC) }}.Builtins()[name]
	if fn == nil {
		t.Fatalf("no built-in %s", name)
	}
	return fn(context.Background(), f.input(with))
}

// intake runs one of intake's built-ins on the same run.
func (f fixture) intake(t *testing.T, name string, with ...string) steps.Result {
	t.Helper()
	res, err := intake.Intaker{Env: f.env}.Builtins()[name](context.Background(), f.input(with))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func (f fixture) ok(t *testing.T, name string, with ...string) map[string]string {
	t.Helper()
	res, err := f.run(t, name, with...)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s: %+v, %v; want ok", name, res.Outcome, err)
	}
	return res.Captures
}

// fails runs a built-in that must fail with a reason holding reason and a
// next action holding next.
func (f fixture) fails(t *testing.T, name string, with []string, reason, next string) steps.Result {
	t.Helper()
	res, err := f.run(t, name, with...)
	if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, reason) || !strings.Contains(res.Outcome.Next, next) {
		t.Fatalf("%s: %+v, %v; want failed with %q, next %q", name, res.Outcome, err, reason, next)
	}
	return res
}

// errs runs a built-in that can't decide an outcome.
func (f fixture) errs(t *testing.T, name string, with []string, says string) {
	t.Helper()
	if _, err := f.run(t, name, with...); err == nil || !strings.Contains(err.Error(), says) {
		t.Errorf("%s: error %v; want one saying %q", name, err, says)
	}
}
