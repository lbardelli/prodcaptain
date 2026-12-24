package onboarding

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"

	"gopkg.in/yaml.v3"
)

// fixture is a run of onboard-project for the project demo, whose checkout
// is at origin's main, whose profile names o/r, and whose gh is the
// recording stub.
type fixture struct {
	worktree, remote, home, runDir string
	gh                             *ghtest.Stub
	o                              Onboarding
}

// demoProfile is demo's profile: its contract documents, a system design
// among them, and settings a reassessment must keep.
const demoProfile = `{"version": 1, "id": "demo", "worktree": %q, "lifecycle": "%s",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "user_journey", "path": "docs/journeys.md"},
    {"role": "architecture", "path": "docs/architecture.md"}, {"role": "system_design", "path": "docs/system-design.md"},
    {"role": "adr_dir", "path": "docs/adr/"}]},
  "github": {"repo": "o/r", "base_branch": "main", "labels": {"type": ["feature"]}, "milestones": ["Stage 1"]},
  "checks": [{"id": "test", "command": "go test ./...", "required": true, "timeout_s": 60}]}`

// newFixture commits docs (path to text) on main, pushed to origin, and
// writes demo's profile at lifecycle.
func newFixture(t *testing.T, lifecycle string, docs map[string]string) fixture {
	t.Helper()
	worktree, remote := gittest.Clone(t)
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	f := fixture{worktree: worktree, remote: remote, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1"), gh: ghtest.New(t)}
	for p, text := range docs {
		writeFile(t, filepath.Join(worktree, p), text)
	}
	if len(docs) > 0 {
		gittest.Git(t, worktree, "add", "-A")
		gittest.Git(t, worktree, "commit", "-q", "-m", "docs")
		gittest.Git(t, worktree, "push", "-q", "origin", "main")
	}
	writeFile(t, filepath.Join(home, "projects", "demo.json"), fmt.Sprintf(demoProfile, worktree, lifecycle))
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "onboard-project", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	// The schemas the run's snapshot holds, as onboarding.finish reads the
	// contracts' approvals with them (#182).
	for _, name := range []string{"approval", "contract-manifest"} {
		data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name+".json")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(f.runDir, stateio.SnapshotDir, "schemas", name+".json"), string(data))
	}
	f.o = Onboarding{Env: append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home, f.gh.Env())}
	return f
}

// allDocs are every contract document of demo's profile, and one ADR.
var allDocs = map[string]string{
	"docs/brief.md": "# Brief\n", "docs/journeys.md": "# Journeys\n", "docs/architecture.md": "# Architecture\n",
	"docs/system-design.md": "# System design\n\nOne process.\n", "docs/adr/ADR-001-go.md": "# ADR-001: Go\n",
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f fixture) call(t *testing.T, name string) steps.Result {
	t.Helper()
	return f.callWith(t, name, nil)
}

// callWith runs a built-in with the step's with: values. A name the
// onboarding package doesn't have is looked up in the registry, as for
// guard.no_git_moves.
func (f fixture) callWith(t *testing.T, name string, with map[string]string) steps.Result {
	t.Helper()
	in := steps.Input{StepID: "s", WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.runDir, With: with}
	fn, ok := f.o.Builtins()[name]
	if !ok {
		if fn, ok = steps.Lookup(name); !ok {
			t.Fatalf("no built-in %s", name)
		}
	}
	res, err := fn(context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// ok runs a built-in that must pass, and gives its captures.
func (f fixture) ok(t *testing.T, name string) map[string]string {
	t.Helper()
	res := f.call(t, name)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s: %s: %s (next: %s)", name, res.Outcome.Status, res.Outcome.Reason, res.Outcome.Next)
	}
	return res.Captures
}

// failed runs a built-in that must fail, naming each of words in its reason
// or its next action.
func (f fixture) failed(t *testing.T, name string, words ...string) steps.Outcome {
	t.Helper()
	o := f.call(t, name).Outcome
	text := o.Reason + " | " + o.Next
	if o.Status != steps.StatusFailed {
		t.Fatalf("%s: %s (%s); want failed", name, o.Status, text)
	}
	for _, w := range words {
		if !strings.Contains(text, w) {
			t.Errorf("%s: %q; want it to name %q", name, text, w)
		}
	}
	return o
}

// handoff writes the hand-off the onboard-project skill writes.
func (f fixture) handoff(t *testing.T, h string) {
	t.Helper()
	writeFile(t, filepath.Join(f.worktree, ".prodcaptain", "runs", "run-1", Dir, HandoffFile), h)
}

// shippedStep is a step of the shipped onboard-project workflow, as far as
// the tests read it.
type shippedStep struct {
	ID       string         `yaml:"id"`
	Builtin  string         `yaml:"builtin"`
	Agent    string         `yaml:"agent"`
	Workflow string         `yaml:"workflow"`
	SkipIf   string         `yaml:"skip_if"`
	With     map[string]any `yaml:"with"`
	Steps    []shippedStep  `yaml:"steps"`
}

// shipped is the shipped onboard-project workflow.
func shipped(t *testing.T) struct{ Steps []shippedStep } {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "workflows", "onboard-project-v1.0.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Steps []shippedStep `yaml:"steps"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	return struct{ Steps []shippedStep }{w.Steps}
}

// shippedSkip is the skip_if of the shipped onboard-project workflow's step
// that runs the built-in name; it fails the test unless one step runs it.
func shippedSkip(t *testing.T, name string) string {
	t.Helper()
	w := shipped(t)
	var found []string
	for _, s := range w.Steps {
		if s.Builtin == name {
			found = append(found, s.SkipIf)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the workflow runs %s in %d top-level steps; want 1", name, len(found))
	}
	return found[0]
}

func (f fixture) head(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
}

// J1b.2, J1b.6, J1b.8: a reassessment of an active profile keeps the profile
// as it was, drafts only the missing role from a stub, and ends with the
// chosen issue first, then Doc triage for the stale documents and Feature
// intake for each contract change, the technology set's included. The two
// profile steps of the shipped workflow keep it as it was too: profile.init
// is skipped on a reassessment, and profile.activate leaves an active
// profile unchanged.
func TestOnboardReassessActiveProfile(t *testing.T) {
	t.Parallel()
	docs := map[string]string{}
	for p, text := range allDocs {
		if p != "docs/system-design.md" {
			docs[p] = text
		}
	}
	f := newFixture(t, "active", docs)
	profileFile := filepath.Join(f.home, "projects", "demo.json")
	before := readFile(t, profileFile)

	if c := f.ok(t, CheckName); c["reassess"] != "true" {
		t.Errorf("check = %v; want a reassessment of the active profile", c)
	}
	c := f.ok(t, StartName)
	want := map[string]string{"reassess": "true", "base_git_sha": f.head(t), "repo": "o/r", "base": "main",
		"brief_step": "false", "journeys_step": "false", "contracts_step": "true", "gate_step": "true", "slug": "demo-reassessment"}
	for k, v := range want {
		if c[k] != v {
			t.Errorf("start captured %s = %q; want %q", k, c[k], v)
		}
	}
	if !strings.Contains(c["contracts_args"], "fill only the stubbed documents docs/system-design.md") || !strings.Contains(c["assess_args"], "reassessment") {
		t.Errorf("the agents' arguments don't say it is a reassessment drafting only the stub:\n%s\n%s", c["contracts_args"], c["assess_args"])
	}
	if s := f.ok(t, StubName); s["stubs"] != "docs/system-design.md" {
		t.Errorf("stub wrote %q; want the missing system design only", s["stubs"])
	}
	if got := readFile(t, filepath.Join(f.worktree, "docs", "system-design.md")); got != "# System design\n" {
		t.Errorf("the stub holds %q; want its title only", got)
	}
	// contract-doc-update fills the stub: that is not an edit to a document
	// that existed.
	writeFile(t, filepath.Join(f.worktree, "docs", "system-design.md"), "# System design\n\nOne process.\n")
	f.ok(t, UnchangedName)

	f.gh.On(t, "issue view 12 --repo o/r", ghtest.Reply{Stdout: `{"number":12,"title":"Export as CSV","state":"OPEN"}`})
	f.handoff(t, `{"choice": {"kind": "issue", "issue": 12},
  "stale_documents": [{"path": "docs/architecture.md", "reason": "names a queue the code no longer has"}, {"path": "./README.md", "reason": "old install steps"}],
  "contract_changes": [{"summary": "Approve the technology set: Go 1.26 and SQLite", "technology_set": true}, {"summary": "Add a journey for exports", "technology_set": false}]}`)
	fin := f.ok(t, FinishName)
	if fin["choice"] != ChoiceIssue || fin["action"] != SaveWorkflow {
		t.Errorf("finish = %v; want the issue, with Save the contracts first (#191)", fin)
	}
	n, ok, err := ReadNext(f.runDir)
	if err != nil || !ok {
		t.Fatalf("next: %v, %v", ok, err)
	}
	var got []string
	for _, a := range n.Actions {
		values, _ := json.Marshal(a.Values)
		got = append(got, a.ID+" "+a.Workflow+" "+string(values))
	}
	// The stub the run wrote is uncommitted: saving it comes first (#191).
	// None of the contract documents is approved: their review follows the
	// chosen issue, and Feature intake, which needs them, is marked so
	// (#182).
	const review = `contracts approve-contracts {"documents":"docs/brief.md,docs/journeys.md,docs/architecture.md,docs/system-design.md,docs/adr/ADR-001-go.md"}`
	wantActions := []string{
		`save save-contracts {"run":"run-1"}`,
		`handoff develop-issue {"issue":"12"}`,
		review,
		`doc-triage doc-triage {}`,
		`contract-change-1 feature-intake {"goal":"Approve the technology set: Go 1.26 and SQLite"}`,
		`contract-change-2 feature-intake {"goal":"Add a journey for exports"}`,
	}
	if !slices.Equal(got, wantActions) {
		t.Errorf("next actions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantActions, "\n"))
	}
	if !n.Reassess || !strings.Contains(n.Actions[0].Why, "1 file, left uncommitted: docs/system-design.md.") ||
		!strings.Contains(n.Actions[1].Why, "Export as CSV") || !strings.Contains(n.Actions[1].Why, "waits for the contracts to be saved") ||
		!strings.Contains(n.Actions[2].Why, "5 contract documents need approval") ||
		!strings.Contains(n.Actions[3].Why, "docs/architecture.md, README.md") || !strings.Contains(n.Actions[4].Why, "technology set") ||
		!slices.Equal(n.Files, []string{"docs/system-design.md"}) {
		t.Errorf("next = %+v; want why each action is there, and the run's one file", n)
	}
	var states []string
	for _, c := range n.Contracts {
		states = append(states, fmt.Sprintf("%s %s %s drafted=%t", c.Role, c.Path, c.State, c.Drafted))
	}
	if want := []string{"brief docs/brief.md not_approved drafted=false", "user_journey docs/journeys.md not_approved drafted=false",
		"architecture docs/architecture.md not_approved drafted=false", "system_design docs/system-design.md not_approved drafted=true",
		"adr_dir docs/adr/ADR-001-go.md not_approved drafted=false"}; !slices.Equal(states, want) {
		t.Errorf("the run's contracts:\n%s\nwant:\n%s", strings.Join(states, "\n"), strings.Join(want, "\n"))
	}
	if after := readFile(t, profileFile); after != before {
		t.Errorf("the reassessment changed the profile:\n%s\nwant it kept as it was:\n%s", after, before)
	}

	// The shipped workflow skips profile.init on the reassessment check
	// captured, and its profile.activate leaves the verified active profile
	// as it was, byte for byte.
	if skip := shippedSkip(t, profile.InitName); skip != "{{check.reassess}} == true" {
		t.Errorf("the workflow's profile.init step has skip_if %q; want it skipped on a reassessment", skip)
	}
	gittest.Git(t, f.worktree, "remote", "set-url", "origin", "https://github.com/o/r.git")
	a, problems, err := profile.Activate(context.Background(), f.home, f.worktree)
	if err != nil || len(problems) > 0 || a.Changed || a.Lifecycle != profile.LifecycleActive {
		t.Fatalf("profile.activate = %+v, %v, %v; want the active profile verified and left as it was", a, problems, err)
	}
	if after := readFile(t, profileFile); after != before {
		t.Errorf("profile.activate changed the active profile:\n%s\nwant it kept as it was:\n%s", after, before)
	}
	for _, call := range f.gh.Calls(t) {
		if !slices.Contains([]string{"view", "list"}, call.Args[1]) {
			t.Errorf("gh %v: a reassessment only reads GitHub", call.Args)
		}
	}
}

// J1b.6: a reassessment edits no contract document that existed when it
// started, an ADR included: a changed or deleted one fails the check and the
// run's last step, naming it and how to put it back.
func TestReassessEditsNoContractDoc(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "active", allDocs)
	c := f.ok(t, StartName)
	for _, k := range []string{"brief_step", "journeys_step", "contracts_step", "gate_step"} {
		if c[k] != "false" {
			t.Errorf("start captured %s = %q; want false, as no role is missing", k, c[k])
		}
	}
	f.ok(t, UnchangedName)
	if s := f.ok(t, StubName); s["stubs"] != "" {
		t.Errorf("stub wrote %q with no role missing", s["stubs"])
	}
	f.handoff(t, `{"choice": {"kind": "goal", "goal": "Faster exports"}, "stale_documents": [], "contract_changes": []}`)

	base := f.head(t)
	for _, edit := range []struct {
		path string
		do   func(string)
	}{
		{"docs/architecture.md", func(p string) { writeFile(t, p, "# Architecture\n\nA new section.\n") }},
		{"docs/adr/ADR-001-go.md", func(p string) { writeFile(t, p, "# ADR-001: Rust\n") }},
		{"docs/brief.md", func(p string) { _ = os.Remove(p) }},
	} {
		edit.do(filepath.Join(f.worktree, edit.path))
		restore := "git restore --source=" + base + " -- " + edit.path
		f.failed(t, UnchangedName, edit.path, restore)
		f.failed(t, FinishName, edit.path, restore)
		if _, ok, _ := ReadNext(f.runDir); ok {
			t.Fatalf("finish recorded next actions after %s changed", edit.path)
		}
		gittest.Git(t, f.worktree, "restore", "--source="+base, "--", edit.path)
	}
	f.ok(t, UnchangedName)
	// The goal opens Feature intake, which needs the contracts approved:
	// none is, so reviewing them comes first (#182).
	fin := f.ok(t, FinishName)
	n, _, _ := ReadNext(f.runDir)
	if fin["action"] != "approve-contracts" || len(n.Actions) != 2 || n.Actions[1].Workflow != FeatureIntake {
		t.Errorf("finish = %v, next %+v; want the contracts' review, then the goal, opening Feature intake", fin, n.Actions)
	}
	if out := gittest.Git(t, f.worktree, "status", "--porcelain"); out != "" {
		t.Errorf("the reassessment left changes:\n%s", out)
	}
}

// J1b.1, J1b.2: with no profile, or one at lifecycle inception, the run
// onboards; an active profile makes it a reassessment; a profile New project
// is setting up blocks it.
func TestOnboardingCheck(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "inception", nil)
	if c := f.ok(t, CheckName); c["reassess"] != "false" || c["worktree"] != f.worktree {
		t.Errorf("check at lifecycle inception = %v; want an onboarding of %s", c, f.worktree)
	}
	writeFile(t, filepath.Join(f.worktree, filepath.FromSlash(guard.SelectionRecord)), fmt.Sprintf(
		`{"profile_id": "demo", "worktree": %q, "starting_commit": %q, "mode": "greenfield", "approver": "the operator", "decided_at": "2026-12-01T00:00:00Z"}`,
		f.worktree, f.head(t)))
	o := f.call(t, CheckName).Outcome
	if o.Status != steps.StatusBlocked || !strings.Contains(o.Reason, "New project") || !strings.Contains(o.Next, "prodcaptain abandon run-1") ||
		!strings.Contains(o.Next, "remove "+guard.SelectionRecord) {
		t.Errorf("check with New project's selection = %+v; want it blocked, naming both ways on", o)
	}
	if err := os.Remove(filepath.Join(f.home, "projects", "demo.json")); err != nil {
		t.Fatal(err)
	}
	if c := f.ok(t, CheckName); c["reassess"] != "false" {
		t.Errorf("check with no profile = %v; want an onboarding", c)
	}
}

// J1b.3: the assessment is pinned to origin's base branch, fetched when the
// run starts, and the checkout must be at it. A resume keeps the pin, and the
// run's evidence goes in a folder git ignores.
func TestOnboardingStartPinsBase(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "inception", nil)
	// Another clone moves origin's main on.
	other := filepath.Join(t.TempDir(), "other")
	gittest.Git(t, "", "clone", "-q", f.remote, other)
	writeFile(t, filepath.Join(other, "b.txt"), "b\n")
	gittest.Git(t, other, "add", "b.txt")
	gittest.Git(t, other, "commit", "-q", "-m", "b")
	gittest.Git(t, other, "push", "-q", "origin", "main")
	moved := strings.TrimSpace(gittest.Git(t, other, "rev-parse", "HEAD"))

	f.failed(t, StartName, "not at origin/main ("+moved+")", "git pull --ff-only", "prodcaptain resume run-1")
	if _, ok, _ := ReadState(f.runDir); ok {
		t.Fatal("start recorded a pin while the checkout was off the base")
	}
	gittest.Git(t, f.worktree, "pull", "-q", "--ff-only")
	c := f.ok(t, StartName)
	if c["base_git_sha"] != moved || c["reassess"] != "false" {
		t.Errorf("start = %v; want the onboarding pinned to %s", c, moved)
	}
	for _, k := range []string{"brief_step", "journeys_step", "contracts_step", "gate_step"} {
		if c[k] != "true" {
			t.Errorf("start captured %s = %q; want every step of an onboarding", k, c[k])
		}
	}
	if c["slug"] != "demo" || c["prior_outputs"] != "docs/journeys.json" || !strings.HasPrefix(c["assessment"], ".prodcaptain/runs/run-1/onboarding/") {
		t.Errorf("start = %v; want the profile's slug, journeys.json and the run's onboarding folder", c)
	}
	if !strings.Contains(c["assess_args"], "o/r at base commit "+moved) || !strings.Contains(c["research_args"], "write the research document to") && !strings.Contains(c["research_args"], "Write the research document to "+c["research"]) {
		t.Errorf("the agents' arguments don't name the pin and their output:\n%s\n%s", c["assess_args"], c["research_args"])
	}
	gittest.Git(t, f.worktree, "check-ignore", "-q", c["folder"]+"/x")

	// A resume keeps the pin, wherever origin is now.
	writeFile(t, filepath.Join(other, "c.txt"), "c\n")
	gittest.Git(t, other, "add", "c.txt")
	gittest.Git(t, other, "commit", "-q", "-m", "c")
	gittest.Git(t, other, "push", "-q", "origin", "main")
	if again := f.ok(t, StartName); again["base_git_sha"] != moved {
		t.Errorf("a resumed start pinned %s; want %s still", again["base_git_sha"], moved)
	}

	// A checkout moved off the pin since then fails the resumed start and
	// every later step, and finish records no next action; the fix brings
	// the checkout back, and the run goes on.
	gittest.Git(t, f.worktree, "pull", "-q", "--ff-only")
	if f.head(t) == moved {
		t.Fatal("the checkout did not move")
	}
	f.handoff(t, `{"choice":{"kind":"goal","goal":"Export as CSV"},"stale_documents":[],"contract_changes":[]}`)
	fix := "git switch --detach " + moved
	for _, name := range []string{StartName, EvidenceName, ScanName, AssessedName, PinnedName, StubName, UnchangedName, FinishName} {
		f.failed(t, name, "since the run pinned the base commit "+moved, fix)
	}
	if _, ok, _ := ReadNext(f.runDir); ok {
		t.Error("finish recorded next actions from a checkout off the pin")
	}
	gittest.Git(t, f.worktree, "switch", "-q", "--detach", moved)
	f.ok(t, StartName)
	f.ok(t, PinnedName)
	f.ok(t, UnchangedName)
}

// J1b.3: around an agent step, the check before its guard-before catches a
// move made while the run was stopped, and its fix, switching back and
// resuming, then passes the guard, the check after it and the agent's
// guard-after. A move the guard already recorded is refused by the guarded
// check after it with abandon and rerun, as switching back would trip the
// guard: with the checkout at origin's base branch, as it names, the new
// run's start pins it.
func TestOnboardingPinAroundTheAgentGuard(t *testing.T) {
	t.Parallel()
	guard.Register()
	f := newFixture(t, "inception", nil)
	pin := f.head(t)
	f.ok(t, StartName)
	before := map[string]string{"phase": "before", "key": "agent"}
	after := map[string]string{"phase": "after", "key": "agent"}
	guarded := map[string]string{"guarded": "true"}
	pass := func(name string, with map[string]string) {
		t.Helper()
		if o := f.callWith(t, name, with).Outcome; o.Status != steps.StatusOK {
			t.Fatalf("%s %v: %s: %s (next: %s)", name, with, o.Status, o.Reason, o.Next)
		}
	}
	moveOrigin := func() {
		t.Helper()
		other := t.TempDir()
		gittest.Git(t, other, "clone", "-q", f.remote, ".")
		writeFile(t, filepath.Join(other, "n.txt"), f.head(t)+"\n")
		gittest.Git(t, other, "add", "n.txt")
		gittest.Git(t, other, "commit", "-q", "-m", "n")
		gittest.Git(t, other, "push", "-q", "origin", "HEAD:main")
		gittest.Git(t, f.worktree, "pull", "-q", "--ff-only")
	}

	// A pull while the run was stopped: the check before the guard fails,
	// and its fix lets every step around the agent pass.
	moveOrigin()
	o := f.callWith(t, PinnedName, nil).Outcome
	if o.Status != steps.StatusFailed || !strings.Contains(o.Next, "git switch --detach "+pin) || !strings.Contains(o.Next, "prodcaptain resume run-1") || strings.Contains(o.Next, "abandon") {
		t.Fatalf("the check before the guard: %s: %s (next: %s); want it to fail with switch back and resume", o.Status, o.Reason, o.Next)
	}
	gittest.Git(t, f.worktree, "switch", "-q", "--detach", pin)
	pass(PinnedName, nil)
	pass(guard.NoGitMovesName, before)
	pass(PinnedName, guarded)
	pass(guard.NoGitMovesName, after)

	// A pull while the agent works, as the workflow's guard-after has it:
	// its fix brings the checkout to origin/main, where the rerun starts,
	// never back to the pin, which the rerun refuses.
	rerunAt := map[string]string{"phase": "after", "key": "agent", "rerun_at": "origin/main"}
	pass(guard.NoGitMovesName, before)
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	moveOrigin()
	o = f.callWith(t, guard.NoGitMovesName, rerunAt).Outcome
	if o.Status != steps.StatusFailed || !strings.Contains(o.Next, "origin/main") || !strings.Contains(o.Next, "`git pull --ff-only`") ||
		!strings.Contains(o.Next, "prodcaptain abandon run-1") || !strings.Contains(o.Next, "prodcaptain rerun run-1") ||
		strings.Contains(o.Next, pin) || strings.Contains(o.Next, "prodcaptain resume") {
		t.Errorf("the agent's guard-after: %s: %s (next: %s); want abandon and rerun at origin/main, never resume or the pin", o.Status, o.Reason, o.Next)
	}

	// A move the guard recorded: switching back would trip the guard, so
	// the guarded check names abandon and rerun at origin's base branch,
	// never the old pin.
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	moveOrigin()
	pass(guard.NoGitMovesName, before)
	o = f.callWith(t, PinnedName, guarded).Outcome
	if o.Status != steps.StatusFailed || !strings.Contains(o.Next, "prodcaptain abandon run-1") || !strings.Contains(o.Next, "prodcaptain rerun run-1") ||
		!strings.Contains(o.Next, "`git pull --ff-only`") || !strings.Contains(o.Next, "origin/main") ||
		strings.Contains(o.Next, "prodcaptain resume") || strings.Contains(o.Next, pin) {
		t.Errorf("the check after the guard: %s: %s (next: %s); want abandon and rerun at origin/main, never resume or the old pin", o.Status, o.Reason, o.Next)
	}
	// Following it: the checkout is at origin/main after the pull, and the
	// rerun, a new run with no record, pins it.
	rerun := f
	rerun.runDir = filepath.Join(filepath.Dir(f.runDir), "run-2")
	record, _ := json.Marshal(runs.Run{ID: "run-2", Workflow: "onboard-project", Project: "demo", Worktree: f.worktree})
	writeFile(t, filepath.Join(rerun.runDir, runs.RunFile), string(record))
	if c := rerun.ok(t, StartName); c["base_git_sha"] != rerun.head(t) || c["base_git_sha"] == pin {
		t.Errorf("the rerun's start pinned %s; want origin/main at %s", c["base_git_sha"], rerun.head(t))
	}
}

// J1b.3: in the shipped workflow, every agent step, top-level or in a
// group, starts after onboarding.check_base, the agent's guard-before, then
// onboarding.check_base with guarded: "true". The first check catches a move
// made while the run was stopped, where switching back and resuming works;
// the guard then records the pinned commit and fails a move while the agent
// works. The journey builder is followed by the check too, so the brief and
// the drafts start at the pin.
func TestShippedAgentsStartAtThePin(t *testing.T) {
	t.Parallel()
	w := shipped(t)
	agents := 0
	var check func(list []shippedStep, where string)
	check = func(list []shippedStep, where string) {
		for i, s := range list {
			check(s.Steps, where+s.ID+"/")
			switch {
			case s.Agent != "":
				agents++
				if i < 3 || list[i-1].Builtin != PinnedName || list[i-1].With["guarded"] != "true" ||
					list[i-2].Builtin != guard.NoGitMovesName || list[i-2].With["phase"] != "before" ||
					list[i-3].Builtin != PinnedName || list[i-3].With != nil {
					t.Errorf("the agent step %s%s doesn't follow %s, its guard-before, then %s with guarded: \"true\"", where, s.ID, PinnedName, PinnedName)
				}
			case s.Workflow == "journey-builder-v1.0.yaml":
				if i+1 >= len(list) || list[i+1].Builtin != PinnedName || list[i+1].With != nil {
					t.Errorf("the journey builder %s%s isn't followed by %s, unguarded", where, s.ID, PinnedName)
				}
			}
		}
	}
	check(w.Steps, "")
	// A move while an agent works fails its guard-after, whose fix brings
	// the checkout to origin's base branch, where the rerun starts.
	guardsAfter := 0
	var afters func(list []shippedStep, where string)
	afters = func(list []shippedStep, where string) {
		for _, s := range list {
			afters(s.Steps, where+s.ID+"/")
			if s.Builtin == guard.NoGitMovesName && s.With["phase"] == "after" {
				guardsAfter++
				if s.With["rerun_at"] != "origin/{{onboarding.base}}" {
					t.Errorf("the guard-after %s%s has rerun_at %v; want origin/{{onboarding.base}}", where, s.ID, s.With["rerun_at"])
				}
			}
		}
	}
	afters(w.Steps, "")
	if guardsAfter != 6 {
		t.Errorf("the workflow has %d guard-after steps; want one per agent step", guardsAfter)
	}
	if agents != 6 {
		t.Errorf("the workflow has %d agent steps; want the research, assessment, security, brief, drafts and hand-off", agents)
	}
}

// J1b.4: the secret scan reads the base commit's tree: a hit there is
// recorded by path:line, never its value, with exit status 1; a secret only
// in the worktree is not in the base revision.
func TestOnboardingScanReadsTheBase(t *testing.T) {
	t.Parallel()
	const key = "AKIA" + "ABCDEFGHIJKLMNOP"
	f := newFixture(t, "inception", map[string]string{"config/aws.txt": "id\n" + key + "\n"})
	f.ok(t, StartName)
	writeFile(t, filepath.Join(f.worktree, "local.txt"), key+"\n")
	c := f.ok(t, ScanName)
	scan := readFile(t, filepath.Join(f.worktree, ".prodcaptain", "runs", "run-1", Dir, "scan.txt"))
	if c["status"] != "1" || scan != "config/aws.txt:2\n" || strings.Contains(scan+c["security_args"], key) {
		t.Errorf("scan = %v, file %q; want status 1 and the base's hit at config/aws.txt:2, with no value", c, scan)
	}
	if !strings.Contains(c["security_args"], "exit status 1") || !strings.Contains(c["security_args"], "scan_sha "+f.head(t)) {
		t.Errorf("the security baseline's arguments don't give the scan's status and revision: %s", c["security_args"])
	}
	if s, _, _ := ReadState(f.runDir); s.ScanStatus == nil || *s.ScanStatus != 1 {
		t.Errorf("the record's scan status = %v; want 1", s.ScanStatus)
	}

	clean := newFixture(t, "inception", nil)
	clean.ok(t, StartName)
	if c := clean.ok(t, ScanName); c["status"] != "0" {
		t.Errorf("a clean base scans %v; want status 0", c)
	}
}

// J1b.3: the GitHub evidence is read, never written: each read with its
// output, a full list marked truncated, and a failed read unverified.
func TestOnboardingEvidence(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "inception", nil)
	f.ok(t, StartName)
	releases := make([]map[string]string, 30)
	for i := range releases {
		releases[i] = map[string]string{"tagName": fmt.Sprintf("v1.%d", i)}
	}
	data, _ := json.Marshal(releases)
	f.gh.On(t, "release list --repo o/r", ghtest.Reply{Stdout: string(data)})
	f.gh.On(t, "run list --repo o/r", ghtest.Reply{Stderr: "HTTP 404: Not Found", Code: 1})
	f.gh.On(t, "issue list --repo o/r", ghtest.Reply{Stdout: `[{"number":12,"title":"Export as CSV"}]`})
	f.gh.On(t, "api --include --paginate repos/o/r/milestones", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"title":"Stage 1"}]`})
	c := f.ok(t, EvidenceName)
	text := readFile(t, filepath.Join(f.worktree, filepath.FromSlash(c["evidence"])))
	for _, want := range []string{"## gh release list --repo o/r", "Truncated: it returned 30 items", "## gh run list --repo o/r --branch main",
		"Unverified: the read failed", `"title":"Export as CSV"`, `"title":"Stage 1"`, "## gh label list --repo o/r"} {
		if !strings.Contains(text, want) {
			t.Errorf("the evidence lacks %q:\n%s", want, text)
		}
	}
	if c["unverified"] == "0" {
		t.Errorf("evidence = %v; want the failed read counted", c)
	}
	for _, call := range f.gh.Calls(t) {
		if call.Args[0] == "api" && slices.Contains(call.Args, "--method") || call.Args[0] != "api" && !slices.Contains([]string{"list"}, call.Args[1]) {
			t.Errorf("gh %v: the evidence only reads", call.Args)
		}
	}
}

// J1b.3: the assessment names the repository and its base commit.
func TestOnboardingChecksAssessment(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "inception", nil)
	c := f.ok(t, StartName)
	file := filepath.Join(f.worktree, filepath.FromSlash(c["assessment"]))
	f.failed(t, AssessedName, "there is no assessment")
	writeFile(t, file, "# Onboarding assessment — demo\n\nRepository: o/r\nBase: main @ 0000000\n")
	f.failed(t, AssessedName, "Base: main @ "+c["base_git_sha"])
	writeFile(t, file, "# Onboarding assessment — demo\n\nOnboarding run: run-1\nRepository: `O/R`\nBase: main @ "+c["base_git_sha"]+"\n")
	if a := f.ok(t, AssessedName); a["assessment"] != c["assessment"] || len(a["sha256"]) != 64 {
		t.Errorf("check_assessment = %v", a)
	}
}

// J1b.8: the hand-off is one goal or one open issue; anything else fails the
// run's last step with what to correct, and records no next action.
func TestOnboardingHandoff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "inception", nil)
	f.ok(t, StartName)
	f.gh.On(t, "issue view 3 --repo o/r", ghtest.Reply{Stdout: `{"number":3,"title":"Old","state":"CLOSED"}`})
	f.failed(t, FinishName, "there is no hand-off")
	for h, want := range map[string]string{
		`{"choice": {"kind": "issue", "issue": 3}}`:                                        "is closed, not open",
		`{"choice": {"kind": "both", "issue": 3}}`:                                         `"both", not issue or goal`,
		`{"choice": {"kind": "goal", "goal": "x", "issue": 3}}`:                            "names an issue too",
		`{"choice": {"kind": "issue"}}`:                                                    "names no issue number",
		`{"choice": {"kind": "goal", "goal": " "}}`:                                        "has no goal",
		`{"choice": {"kind": "goal", "goal": "x"}, "pick": 1}`:                             "not valid",
		`{"choice": {"kind": "goal", "goal": "x"}, "stale_documents": [{"path": "../x"}]}`: "not a path in the worktree",
		`{"choice": {"kind": "goal", "goal": "x"}, "contract_changes": [{"summary": ""}]}`: "no summary",
	} {
		f.handoff(t, h)
		f.failed(t, FinishName, want, "prodcaptain resume run-1")
	}
	if _, ok, _ := ReadNext(f.runDir); ok {
		t.Fatal("a refused hand-off recorded next actions")
	}
	f.handoff(t, `{"choice": {"kind": "goal", "goal": "Export\nsummaries  as CSV"}}`)
	f.ok(t, FinishName)
	// No contract document exists yet: setting them up comes before the
	// goal, which needs them (#182).
	n, _, _ := ReadNext(f.runDir)
	if len(n.Actions) != 2 || n.Actions[0].ID != ContractsID || n.Actions[0].Workflow != "onboard-project" ||
		n.Actions[1].Workflow != FeatureIntake || n.Actions[1].Values["goal"] != "Export summaries as CSV" || n.Reassess {
		t.Errorf("next = %+v; want Set up contracts, then Feature intake, prefilled with the goal on one line", n)
	}
}

// noContractsProfile is demo's profile, active, mapping no contract
// documents and naming no project that holds them (#182).
const noContractsProfile = `{"version": 1, "id": "demo", "worktree": %q, "lifecycle": "active", "context": {"docs": []},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "test", "command": "go test ./...", "required": true, "timeout_s": 60}]}`

// setup writes the contract setup the assessment records.
func (f fixture) setup(t *testing.T, text string) {
	t.Helper()
	writeFile(t, filepath.Join(f.worktree, ".prodcaptain", "runs", "run-1", Dir, SetupFile), text)
}

// J1b.6, #182: onboarding an active profile that maps no contract documents
// lists the existing profiles for the assessment, which has the operator
// choose the contract setup, and onboarding.contracts applies it: create maps
// the usual documents and the roadmap, every one drafted by the run and
// approved at its gate; map maps the project's own documents, drafting only
// a missing one, the gate approving them; link names the project that holds
// them, and the run drafts and approves none, its first next action opening
// in that project. A setup it refuses says what to correct, and passes once
// corrected.
func TestOnboardingContractSetup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, setup string
		mapped      []string
		steps       string // brief, journeys, contracts, gate
	}{
		{"create", `{"choice": "create"}`,
			[]string{"brief docs/brief.md", "user_journey docs/journeys.md", "architecture docs/architecture.md", "adr_dir docs/adr/", "roadmap docs/roadmap.md"}, "true true true true"},
		{"map", `{"choice": "map", "docs": [{"role": "architecture", "path": "docs/architecture.md"}, {"role": "brief", "path": "docs/product.md"}]}`,
			[]string{"architecture docs/architecture.md", "brief docs/product.md"}, "true false false true"},
		{"link", `{"choice": "link", "project": "design"}`, nil, "false false false false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "active", map[string]string{"docs/architecture.md": "# Architecture\n"})
			design := t.TempDir()
			// demo lists design's repository, so design is named first,
			// before chained, which sorts ahead of it.
			demo := strings.Replace(fmt.Sprintf(noContractsProfile, f.worktree), `"base_branch": "main"`, `"base_branch": "main", "repos": [{"repo": "o/design"}]`, 1)
			writeFile(t, filepath.Join(f.home, "projects", "demo.json"), demo)
			writeFile(t, filepath.Join(f.home, "projects", "design.json"), fmt.Sprintf(`{"version": 1, "id": "design", "worktree": %q, "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`, design))
			writeFile(t, filepath.Join(f.home, "projects", "chained.json"), fmt.Sprintf(`{"version": 1, "id": "chained", "worktree": %q, "lifecycle": "active",
  "context": {"docs": [], "contracts_project": "design"}, "github": {"repo": "o/other", "base_branch": "main"}}`, t.TempDir()))

			c := f.ok(t, StartName)
			if c["gate_step"] != "false" || c["contracts_step"] != "false" || !strings.Contains(c["assess_args"], "have the operator choose the contract setup") ||
				!strings.Contains(c["assess_inputs"], ProfilesFile) {
				t.Errorf("start captured %v; want no drafts yet, and the assessment asked for the setup, with the profiles", c)
			}
			profiles := readFile(t, filepath.Join(f.worktree, ".prodcaptain", "runs", "run-1", Dir, ProfilesFile))
			var rows []string
			for _, l := range strings.Split(profiles, "\n") {
				if strings.HasPrefix(l, "| ") && !strings.HasPrefix(l, "| Profile |") && !strings.HasPrefix(l, "| --- |") {
					rows = append(rows, l)
				}
			}
			if len(rows) != 2 || !strings.HasPrefix(rows[0], "| design | o/design |") || !strings.HasSuffix(rows[0], "| listed under github.repos of demo |") ||
				!strings.HasPrefix(rows[1], "| chained | o/other |") || strings.HasSuffix(rows[1], "of demo |") {
				t.Errorf("the profiles listed:\n%s\nwant design first, related, then chained, and no row for demo", profiles)
			}

			// Refused setups, each with what to correct.
			f.failed(t, ContractsName, "there is no contract setup", "write the operator's choice")
			for setup, says := range map[string]string{
				`{"choice": "copy"}`:                                                "correct",
				`{"choice": "link", "project": "demo"}`:                             "to itself",
				`{"choice": "link", "project": "nowhere"}`:                          "has no profile here",
				`{"choice": "link", "project": "chained"}`:                          "link design, which holds them",
				`{"choice": "map", "docs": [{"role": "brief", "path": "../x.md"}]}`: "not a path in the worktree",
			} {
				f.setup(t, setup)
				f.failed(t, ContractsName, says)
			}
			if after := readFile(t, filepath.Join(f.home, "projects", "demo.json")); after != demo {
				t.Errorf("a refused setup changed the profile:\n%s", after)
			}

			f.setup(t, tc.setup)
			got := f.ok(t, ContractsName)
			if steps := strings.Join([]string{got["brief_step"], got["journeys_step"], got["contracts_step"], got["gate_step"]}, " "); steps != tc.steps {
				t.Errorf("after %s, brief, journeys, contracts and gate steps = %s; want %s", tc.name, steps, tc.steps)
			}
			p, err := profile.Load(f.home, "demo")
			if err != nil {
				t.Fatal(err)
			}
			pr, _ := p.Project()
			var mapped []string
			for _, d := range pr.Docs {
				mapped = append(mapped, d.Role+" "+d.Path)
			}
			if !slices.Equal(mapped, tc.mapped) || (pr.ContractsProject == "design") != (tc.name == "link") {
				t.Errorf("the profile maps %v, links %q; want %v", mapped, pr.ContractsProject, tc.mapped)
			}
			// Applied once: a resume through the step changes nothing.
			before := readFile(t, filepath.Join(f.home, "projects", "demo.json"))
			if again := f.ok(t, ContractsName); again["gate_step"] != got["gate_step"] || readFile(t, filepath.Join(f.home, "projects", "demo.json")) != before {
				t.Errorf("onboarding.contracts again: %v; want the same captures and profile", again)
			}

			if tc.name != "link" {
				return
			}
			f.handoff(t, `{"choice": {"kind": "goal", "goal": "Export summaries"}}`)
			f.ok(t, FinishName)
			n, _, _ := ReadNext(f.runDir)
			if len(n.Actions) != 2 || n.Actions[0].ID != ContractsID || n.Actions[0].Project != "design" || n.Actions[0].Worktree != design ||
				n.ContractsProject != "design" || n.Actions[1].Workflow != FeatureIntake {
				t.Errorf("next = %+v; want the contracts set up in design first, then the goal", n)
			}

			// J1b.8 (R4-2): design holds an architecture that isn't approved.
			// An issue that cites it is never offered first: no gate of this
			// run approves design's documents, so their review in design is.
			gittest.Git(t, design, "init", "-q")
			writeFile(t, filepath.Join(design, "docs", "architecture.md"), "# Architecture\n")
			gittest.Git(t, design, "add", "docs")
			gittest.Git(t, design, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "contracts")
			f.gh.On(t, "issue view 12 --repo o/r", ghtest.Reply{Stdout: `{"number":12,"title":"Export as CSV","state":"OPEN"}`})
			f.handoff(t, `{"choice": {"kind": "issue", "issue": 12}}`)
			for _, tc := range []struct {
				cited string
				first string
			}{
				{`[]`, DevelopIssue},
				{`["docs/architecture.md"]`, contract.ApproveWorkflow},
			} {
				// As the hand-off's contract.check left it.
				writeFile(t, filepath.Join(f.runDir, contract.CheckFile), `{"v": 1, "checked_at": "2026-12-24T00:00:00Z", "contract": null, "contract_refs": [], "blocked": null, "linked": `+tc.cited+`}`)
				f.ok(t, FinishName)
				n, _, _ := ReadNext(f.runDir)
				if len(n.Actions) < 2 || n.Actions[0].Workflow != tc.first || n.Actions[0].Workflow == contract.ApproveWorkflow &&
					(n.Actions[0].Worktree != design || !strings.Contains(n.Actions[0].Why, "Develop issue follows once they are approved there")) {
					t.Errorf("cited in design %s: next = %+v; want %s first", tc.cited, n.Actions, tc.first)
				}
			}
		})
	}
}
