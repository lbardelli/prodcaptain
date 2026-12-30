package factory_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Feature intake (J2) end to end: the stub drafter answers with
// $stub/drafter.json, the research pass is the implement phase script, and
// the direct path's issue goes to the recording gh.

// intakeBrief is a drafter's brief recommending path, on one line without a
// quote: the stub echoes it, and a script puts it in single quotes.
func intakeBrief(path string) string {
	questions := `[]`
	if path == "research_first" {
		questions = `["Which format do operators read?"]`
	}
	return `{"slug":"export-summary","goal":"Let operators export the summary of a run.","source":{"kind":"goal","ref":null},` +
		`"personas":["experienced engineer"],"journey_changes":[],"architecture_areas":[],` +
		`"acceptance":["The export holds every finding."],"check_plan":[],"non_goals":[],"open_questions":` + questions + `,"missing_roles":[],` +
		`"recommendation":{"path":"` + path + `","rationale":"Rule 5: small, with no journey or architecture impact."}}`
}

// containerCheck is the check plan of a container-backed check (#329), as
// in a project whose `scripts/dev.sh test` runs its database suite against
// the local stack and its test seed: the check db-test, which the profile
// doesn't have yet.
func containerCheck() publish.CheckPlan {
	return publish.CheckPlan{ID: "T1", Criterion: "The export holds every finding.", Check: "db-test",
		TestPlan: &publish.TestPlan{Runner: "scripts/dev.sh test, in the project VM", Setup: "the local database stack, reset before the check",
			Data: "the findings of the test seed", DataSource: publish.DataFixture}, Outstanding: []string{}}
}

// checkPlanBrief is intakeBrief(path) with containerCheck as its check plan.
func checkPlanBrief(t *testing.T, path string) string {
	t.Helper()
	plan, err := json.Marshal([]publish.CheckPlan{containerCheck()})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(intakeBrief(path), `"check_plan":[]`, `"check_plan":`+string(plan), 1)
}

// plannedLine is containerCheck's line as the run records it: with the
// outstanding requirement of its check, which the profile doesn't have.
func plannedLine() string {
	c := containerCheck()
	c.Outstanding = []string{intake.CheckNeed(c.Check, nil)}
	return c.Line()
}

// wantPlanned checks that body, a published issue's, carries the check plan
// line, unticked, shown as planned, never as passing, and requires its
// check, so the delivery runs it (#329).
func wantPlanned(t *testing.T, body string) {
	t.Helper()
	for _, want := range []string{"- [ ] " + strings.TrimSuffix(plannedLine(), "."), "Required checks: `db-test`",
		"Outstanding requirements: the check `db-test` is not in the profile", publish.PlannedStatus[:len(publish.PlannedStatus)-1]} {
		if !strings.Contains(body, want) {
			t.Errorf("the issue body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "- [x]") || strings.Contains(strings.ToLower(body), "passed") {
		t.Errorf("the issue shows a planned check as passing:\n%s", body)
	}
}

// newIntake is a delivery project whose profile has a user guide, a journeys
// document as its one contract role, and the budgets given, whose drafter
// recommends research first, and whose research pass writes the document
// its arguments name, then runs then.
func newIntake(t *testing.T, budgets, then string) delivery {
	t.Helper()
	return newIntakeWith(t, budgets, `[{"role": "user_journey", "path": "docs/journeys.md"}]`, then)
}

// newIntakeWith is newIntake with the profile's context.docs given.
func newIntakeWith(t *testing.T, budgets, docs, then string) delivery {
	t.Helper()
	d := newDelivery(t)
	w, _ := json.Marshal(d.worktree)
	if budgets != "" {
		budgets = `"budgets": ` + budgets + `, `
	}
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active", `+budgets+`
  "context": {"docs": `+docs+`, "canonical_docs": ["docs/user-guide.md"], "plans_dir": "docs/plans", "research_dir": "docs/research"},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`, 0o600)
	d.designer(t, intakeBrief("research_first"))
	d.phase(t, "implement", `out=$(printf '%s\n' "$args" | sed -n 's/.*write the research document to \([^,]*\), and no other file.*/\1/p' | head -1)
mkdir -p "$(dirname "$out")"
echo '# Research: operators read JSON' > "$out"
`+handoffDone("Wrote the research.", "[]")+then)
	return d
}

// J2.1–J2.4: a goal's first brief recommends research first; one research
// pass writes its document, and the next brief recommends the direct path,
// which publishes one issue with the guide-review criterion and the brief's
// check plan of a container-backed check (#329). The drafter ran read-only
// twice, and only publish.issues wrote to GitHub.
func TestFeatureIntake(t *testing.T) {
	t.Parallel()
	// After the research pass, the next draft recommends the direct path.
	d := newIntake(t, "", `printf '%s' '`+checkPlanBrief(t, "direct")+`' > "$stub/drafter.json"
`)
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[]`))
	d.gh.On(t, "api --include --paginate repos/o/r/issues", page(`[]`))
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/21\n"})
	d.gh.On(t, "issue view 21", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})

	r := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	launches := d.recorded(t, "launches")
	if strings.Count(launches, "--json-schema\n") != 2 || strings.Count(launches, "Skill: feature-intake") != 2 || strings.Count(launches, "Skill: research-codebase") != 1 {
		t.Errorf("want two read-only feature-intake drafts and one research pass; launches:\n%s", launches)
	}
	research, _ := filepath.Glob(filepath.Join(d.worktree, "docs/research/*-export-summary-r1.md"))
	if len(research) != 1 {
		t.Errorf("research documents = %v; want the one pass's", research)
	}
	if _, err := os.Stat(filepath.Join(d.worktree, "docs/plans/export-summary.brief.json")); err != nil {
		t.Errorf("no brief: %v", err)
	}
	var created []string
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "issue create") {
			created = append(created, c.Stdin)
		}
	}
	if len(created) != 1 || !strings.Contains(created[0], "<!-- factory-intake: ") ||
		!strings.Contains(created[0], "- [ ] `docs/user-guide.md` is updated for this change") {
		t.Errorf("created %q; want one issue with its marker and the guide review", created)
	}
	if len(created) == 1 {
		wantPlanned(t, created[0])
	}
	// The brief's rendering, written before publication, shows the line with
	// its outstanding requirement.
	brief, err := os.ReadFile(filepath.Join(d.worktree, "docs/plans/export-summary.brief.md"))
	if err != nil || !strings.Contains(string(brief), "## Check plan\n") || !strings.Contains(string(brief), "- "+plannedLine()+"\n") {
		t.Errorf("the brief's rendering (%v) lacks its check plan line %q:\n%s", err, plannedLine(), brief)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
	if len(writes) == 0 || !strings.HasPrefix(writes[0], "publish.issues: gh issue create") {
		t.Errorf("writes = %q; want publish.issues' create", writes)
	}
	if d.claimedBy(t) != "" {
		t.Error("the run kept the worktree's claim")
	}
}

// P17: a research budget spent while the brief still recommends research
// first fails the run at the draft, with the open questions; the run never
// goes on to a path, and nothing is published. Its next action, followed as
// written in the same worktree, starts a run that drafts.
func TestFeatureIntakeResearchBudgetExhausted(t *testing.T) {
	t.Parallel()
	d := newIntake(t, `{"research": 1}`, "")
	r := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "drafts/brief", "research_budget_exhausted: 1 of 1 research passes", "budgets.research")
	if launches := d.recorded(t, "launches"); strings.Count(launches, "Skill: research-codebase") != 1 {
		t.Errorf("want one research pass; launches:\n%s", launches)
	}
	if writes, _ := d.writes(t, r); len(writes) > 0 {
		t.Errorf("an exhausted intake wrote:\n%s", strings.Join(writes, "\n"))
	}

	// The next action followed as written, in the same worktree: once the
	// files it names are moved out, a new run from the answered goal passes
	// preflight, drafts from that goal, and writes its brief at the same
	// slug.
	d.moveLeft(t, r)
	d.designer(t, intakeBrief("stop"))
	again := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run as JSON", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	want(t, again, runs.Completed, "", "", "")
	if _, err := os.Stat(filepath.Join(d.worktree, "docs/plans/export-summary.brief.json")); err != nil {
		t.Errorf("the new run wrote no brief at the same slug: %v", err)
	}
	d.draftedFrom(t, again, "Let operators export the summary of a run as JSON")
}

// J2.1, #182: feature intake on an active profile with an empty
// context.docs, and no project that holds its contracts, blocks at its
// preflight, before the claim and any agent step, and its main action sets
// up the contracts. Once they are mapped, as onboarding's contracts step
// maps them, resume goes on with the same goal, which nobody types again.
func TestFeatureIntakeWithoutContracts(t *testing.T) {
	t.Parallel()
	d := newIntakeWith(t, "", "[]", "")
	d.designer(t, intakeBrief("stop"))
	const goal = "Let operators export the summary of a run"
	r := d.result(t, "run", "feature-intake", "goal="+goal, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "contracts", "maps no contract documents", "prodcaptain run onboard-project")
	if launches := d.recorded(t, "launches"); launches != "" {
		t.Errorf("an agent ran before the contracts preflight:\n%s", launches)
	}
	if d.claimedBy(t) != "" {
		t.Error("the blocked run claimed the worktree")
	}
	var screen struct {
		Result struct {
			NextStep struct {
				Main struct {
					ID       string `json:"id"`
					Label    string `json:"label"`
					Workflow string `json:"workflow"`
				} `json:"main"`
			} `json:"next_step"`
		} `json:"result"`
	}
	main := func() string {
		t.Helper()
		screen.Result.NextStep.Main.Workflow = ""
		if err := json.Unmarshal([]byte(d.prodcaptain(t, "status", r.ID, "--graph", "--json")), &screen); err != nil {
			t.Fatal(err)
		}
		m := screen.Result.NextStep.Main
		return m.ID + " " + m.Workflow + " " + m.Label
	}
	if got := main(); got != "start onboard-project Set up contracts" {
		t.Errorf("the blocked run's main action is %q; want Set up contracts, by onboard-project", got)
	}

	home := d.envValue("PRODCAPTAIN_HOME")
	p, err := profile.Load(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := profile.SetContracts(home, p, profile.DefaultDocs(), ""); err != nil {
		t.Fatal(err)
	}
	if got := main(); got != "resume  Resume" {
		t.Errorf("once the contracts are mapped, the main action is %q; want Resume", got)
	}
	r = d.result(t, "resume", r.ID, "--wait")
	want(t, r, runs.Completed, "", "", "")
	d.draftedFrom(t, r, goal)
}

// #182, ADR-018: in a project that takes its contracts from another one,
// the drafter's brief cites that project's journeys, which feature intake
// accepts; the design then parks, to be planned there with the same goal.
func TestFeatureIntakeLinkedCitesTheHolder(t *testing.T) {
	t.Parallel()
	d := newIntakeWith(t, "", `[], "contracts_project": "design"`, "")
	holder := t.TempDir()
	write(t, filepath.Join(holder, "docs", "journeys.md"), "# Journeys\n", 0o600)
	w, _ := json.Marshal(holder)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "design.json"), `{"version": 1, "id": "design", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`, 0o600)
	d.designer(t, strings.Replace(intakeBrief("standard_design"), `"journey_changes":[]`,
		`"journey_changes":[{"role":"user_journey","path":"docs/journeys.md","section":null,"step":"J2.1","change":"changed","description":"Export the summary."}]`, 1))
	const goal = "Let operators export the summary of a run"
	r := d.result(t, "run", "feature-intake", "goal="+goal, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "standard/start", "only a run of that project changes them", "in "+holder+", `prodcaptain run feature-intake 'goal="+goal+"'`")
}

// J2.4: a brief without acceptance criteria, a design path's with the
// direct path preset, stops the direct path before anything is published;
// its next action, followed as written in the same worktree, starts a run
// that passes preflight and drafts from the revised goal.
func TestFeatureIntakeDirectWithoutAcceptance(t *testing.T) {
	t.Parallel()
	d := newIntake(t, "", "")
	d.designer(t, strings.Replace(intakeBrief("standard_design"), `"acceptance":["The export holds every finding."]`, `"acceptance":[]`, 1))
	r := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "path=direct", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "", "has no acceptance criteria", "goal=")
	if writes, _ := d.writes(t, r); len(writes) > 0 {
		t.Errorf("a brief without acceptance criteria wrote:\n%s", strings.Join(writes, "\n"))
	}
	d.moveLeft(t, r)
	d.designer(t, intakeBrief("stop"))
	again := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run, as a JSON file", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	want(t, again, runs.Completed, "", "", "")
	d.draftedFrom(t, again, "Let operators export the summary of a run, as a JSON file")
}

// draftedFrom checks that run r's drafter drafted from goal: the run's
// request holds the whole goal on its line, and a drafter's input manifest
// lists that request at its sha256. The prompt's note names the request's
// path as well, so the path alone would prove nothing.
func (d delivery) draftedFrom(t *testing.T, r result, goal string) {
	t.Helper()
	request := filepath.ToSlash(filepath.Join(".prodcaptain", "runs", r.ID, "intake", "request.md"))
	text, err := os.ReadFile(filepath.Join(d.worktree, filepath.FromSlash(request)))
	if err != nil || !strings.Contains(string(text), "\n"+goal+"\n") {
		t.Errorf("run %s's request %s = %q, %v; want the goal %q on its line", r.ID, request, text, err, goal)
	}
	if line := "- `" + request + "` sha256:" + contract.SHA256(text); !strings.Contains(d.recorded(t, "launches"), line) {
		t.Errorf("no drafter of run %s had its request in its input manifest: want the line %q", r.ID, line)
	}
}

// moveLeft follows the first part of a failed intake's next action: every
// file the run left in the worktree is one it names, to move out of the
// worktree; they are moved, and the run is abandoned.
func (d delivery) moveLeft(t *testing.T, r result) {
	t.Helper()
	left, err := exec.Command("git", "-C", d.worktree, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil || len(left) == 0 {
		t.Fatalf("git status: %v, %q; want the files the run left", err, left)
	}
	var rels []string
	for _, line := range strings.Split(strings.TrimSpace(string(left)), "\n") {
		rels = append(rels, strings.TrimPrefix(line, "?? "))
	}
	if move := "move " + strings.Join(rels, ", ") + " out of the worktree"; !strings.Contains(r.Next, move) {
		t.Errorf("next %q; want %q, every file the run left", r.Next, move)
	}
	kept := t.TempDir()
	for _, rel := range rels {
		if err := os.Rename(filepath.Join(d.worktree, rel), filepath.Join(kept, filepath.Base(rel))); err != nil {
			t.Fatal(err)
		}
	}
	d.prodcaptain(t, "abandon", r.ID)
}
