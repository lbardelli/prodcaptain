package app

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"prodcaptain"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

var update = flag.Bool("update", false, "rewrite the recorded view models in testdata/viewmodels and the watch output in testdata/watch")

// viewModels is where the recorded view models are kept, for the webview's
// tests to read: each file is one command's JSON envelope, as the extension
// receives it.
const viewModels = "../../testdata/viewmodels"

// runStates are the states a run's graph is recorded in: every status J5.1
// names, each park kind, and a stopped and a failed run at an interactive
// step, whose actions differ.
var runStates = []string{
	"running", "interrupted", "approval", "form", "terminal", "blocked", "blocked-approvals", "quota",
	"stopped", "stopped-terminal", "failed", "failed-terminal", "completed", "abandoned",
	// ADR-019: an interactive step that asks in the box, at its questions
	// and at its proposal to finish.
	"step-question", "step-finish",
}

// journeyQuestions is how many questions the world's one journey-builder
// run is recorded at, in turn, each after the answer before it: the first,
// with nothing drafted; the second, after a persona; the third, after that
// persona's goal (J9.2, J9.3). Each is status-journeys-<n>.json.
const journeyQuestions = 3

// gateSum is the manifest sha256 the approval state's contracts gate shows.
var gateSum = strings.Repeat("a", 64)

// atInteractive reports whether a run in state is parked at an interactive step.
func atInteractive(state string) bool {
	return strings.HasSuffix(state, "terminal") || strings.HasPrefix(state, "step-")
}

// stateStatus is the status a run in state shows.
func stateStatus(state string) string {
	if strings.HasPrefix(state, "step-") {
		return "form"
	}
	return strings.TrimSuffix(strings.TrimSuffix(state, "-terminal"), "-approvals")
}

// interactiveFlow is the workflow of the runs at an interactive step: no
// shipped workflow has one yet.
const interactiveFlow = `name: interactive-flow
steps:
  - id: claim
    builtin: claim.take
  - id: discuss
    agent: implementer
    mode: interactive
    session: new
    prompt: "Discuss the change with the operator."
`

// The positions a recorded run is at: an agent step; the check-repair loop's
// second pass, repairing; and the review cycle's selection, after the
// read-only review and challenge.
func atImplement() *model.NestedStepState { return &model.NestedStepState{StepID: "implement"} }

// inChecks is the check loop's first pass, at its repair: the loop's
// iteration, budget and child, and the implementer's session the repair
// continues, as the engine records them.
func inChecks() *model.NestedStepState {
	pass, budget := 0, 6
	sessions := func() *model.NestedStepState {
		return &model.NestedStepState{LastSessionStepID: "implement",
			SessionIDs: map[string]string{"implement": "session-1"}, SessionProfiles: map[string]string{"implement": "implementer"}}
	}
	top, child := sessions(), sessions()
	top.StepID, top.Iteration, top.Budget, top.Child = "checks", &pass, &budget, child
	child.StepID = "repair"
	return top
}

func atSelect() *model.NestedStepState {
	return &model.NestedStepState{StepID: "review", Child: &model.NestedStepState{StepID: "select"}}
}

// viewWorld is a project with one run in each state, on ProdCaptain's own
// workflows, and stubs for every tool doctor and the pickers run.
type viewWorld struct {
	vars    map[string]string
	repo    string
	bin     string // the tool stubs
	content fs.FS
	ids     map[string]string // state -> run ID
	paths   map[string]string // a folder of the test -> its placeholder
	// journeys is the journey-builder run, ids["journeys"], in its folder.
	journeys    runs.Run
	journeysDir string
}

func (w *viewWorld) env(dir string) env {
	return env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: dir, content: w.content,
		environ: func() []string { return nil }, executable: "/usr/local/bin/prodcaptain",
		sandboxSelfTest: func(context.Context) ([]sandbox.Boundary, error) {
			return []sandbox.Boundary{{Name: "network", Held: true}}, nil
		}}
}

// call runs one command with --json from dir and returns its stdout.
func (w *viewWorld) call(t *testing.T, dir string, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	run(append(args, "--json"), &stdout, &stderr, w.env(dir))
	if strings.Count(stdout.String(), "\n") != 1 {
		t.Fatalf("%v: stdout is not one JSON document: %q\nstderr: %s", args, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func newViewWorld(t *testing.T) *viewWorld {
	t.Helper()
	w := &viewWorld{ids: map[string]string{}, paths: map[string]string{}}
	// ProdCaptain's shipped workflows, the only content the graphs read: each
	// status lists the checksum of every file of the run's snapshot, so the
	// skills would change every recorded graph with each of their edits.
	mfs := fstest.MapFS{}
	err := fs.WalkDir(prodcaptain.Content, "workflows", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := fs.ReadFile(prodcaptain.Content, p)
		mfs[p] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w.content = mfs

	bin := t.TempDir()
	tools := map[string]string{
		"git":    "#!/bin/sh\necho 'git version 2.50.1'\n",
		"gh":     "#!/bin/sh\nif [ \"$1\" = auth ]; then echo \"  - Token scopes: 'project', 'repo'\"; else echo 'gh version 2.107.0'; fi\n",
		"claude": "#!/bin/sh\ncase \"$*\" in *\"auth status\"*) echo '{\"loggedIn\":true,\"authMethod\":\"claude.ai\"}'; exit 0;; esac\necho '2.1.332 (Claude Code)'\n",
		"codex":  "#!/bin/sh\ncase \"$*\" in *\"login status\"*) echo 'Logged in using ChatGPT'; exit 0;; *\"debug models\"*) echo '{\"models\":[{\"slug\":\"gpt-6.2-sol\",\"visibility\":\"list\"}]}'; exit 0;; esac\necho 'codex-cli 0.177.4'\n",
	}
	writeFiles(t, bin, tools)
	for name := range tools {
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	w.vars = map[string]string{"HOME": home, "PATH": bin}
	doctortest.CurrentReleases(t, filepath.Join(home, ".prodcaptain"))
	// The ADRs the blocked-approvals run is blocked on are the project's,
	// committed and never approved.
	w.repo = gitRepo(t, map[string]string{"go.mod": "module sample\n", "docs/journeys.md": journeysDoc,
		"docs/adr/ADR-001-old.md": "# ADR-001\n", "docs/adr/ADR-002-old.md": "# ADR-002\n"})
	// A project's checkout has a commit, as every real one does: Home's
	// setup cards depend on it (project.new).
	gittest.Git(t, w.repo, "commit", "-q", "-m", "first")
	w.bin = bin
	w.note(t, bin, "/fixture/bin")
	w.note(t, home, "/fixture/home")
	w.note(t, w.repo, "/fixture/sample")

	profileFile := filepath.Join(t.TempDir(), "sample.json")
	writeFiles(t, filepath.Dir(profileFile), map[string]string{"sample.json": `{"id": "sample", "worktree": "` + w.repo + `", "lifecycle": "active",
		"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}, {"role": "adr_dir", "path": "docs/adr"}]}, "agent_runner_profile": "default",
		"github": {"repo": "example/sample", "base_branch": "main"},
		"checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]}`})
	if out := w.call(t, home, "profile", "import", profileFile); strings.Contains(out, `"error"`) {
		t.Fatalf("profile import: %s", out)
	}

	a := &app{out: io.Discard, errOut: io.Discard, env: w.env(w.repo)}
	bfHome := filepath.Join(home, ".prodcaptain")
	for _, name := range runStates {
		spec, err := a.runSpec(bfHome, "sample")
		if err != nil {
			t.Fatal(err)
		}
		spec.Prerequisites, spec.Version, spec.Commit = nil, "v0.0.0-fixture", ""
		spec.Workflow, spec.Params = "develop-issue", map[string]string{"issue": "7"}
		if atInteractive(name) {
			content := maps.Clone(mfs)
			content["workflows/interactive-flow-v1.0.yaml"] = &fstest.MapFile{Data: []byte(interactiveFlow)}
			spec.Content, spec.Workflow, spec.Params = content, "interactive-flow", map[string]string{}
		}
		dir, r, err := runs.Create(spec)
		if err != nil {
			t.Fatal(err)
		}
		w.ids[name] = r.ID
		w.setState(t, name, dir, r)
	}
	spec, err := a.runSpec(bfHome, "sample")
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Version, spec.Commit = nil, "v0.0.0-fixture", ""
	spec.Workflow, spec.Params = "journey-builder", map[string]string{"setup": "false"}
	if w.journeysDir, w.journeys, err = runs.Create(spec); err != nil {
		t.Fatal(err)
	}
	w.ids["journeys"] = w.journeys.ID
	setJourneyState(t, 1, w.journeysDir, w.journeys)
	return w
}

// publishedRun creates a completed plan-to-issues run with the files its
// publication leaves (#190): two issues created and the release-readiness
// one reused, placed in Project 3 of example, after labels in two
// repositories and the Status option were created. It returns its folder.
func (w *viewWorld) publishedRun(t *testing.T) string {
	t.Helper()
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	a := &app{out: io.Discard, errOut: io.Discard, env: w.env(w.repo)}
	spec, err := a.runSpec(bfHome, "sample")
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Version, spec.Commit = nil, "v0.0.0-fixture", ""
	spec.Workflow = "plan-to-issues"
	spec.Params = map[string]string{"plan": "docs/plans/p.md", "review": "docs/plans/p.review.md", "approved_manifest": "docs/plans/p.contracts.json"}
	dir, r, err := runs.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	w.ids["published"] = r.ID
	item := func(id, repo, title string, labels ...string) map[string]any {
		return map[string]any{"item_id": id, "repo": repo, "marker": "<!-- factory-item: abc1234/" + id + " -->", "title": title, "body": "",
			"labels": labels, "milestone": nil, "depends_on": []any{}}
	}
	entry := func(id, status, url string) map[string]any {
		return map[string]any{"item_id": id, "marker": "<!-- factory-item: abc1234/" + id + " -->", "status": status, "url": url, "missing": []any{}}
	}
	files := map[string]any{
		"publication.json": map[string]any{"source": map[string]any{"kind": "plan", "path": "docs/plans/p.md", "sha256": strings.Repeat("5", 64)}, "binding": nil,
			"items": []any{
				item("api", "example/sample", "Build the API", "feature"),
				item("design-review", "example/sample-design", "Review the design", "docs"),
				item("release-p", "example/sample", "Verify release readiness for p", "release"),
			}},
		"ledger.json": map[string]any{"partial": false, "warnings": []any{},
			"items": []any{
				entry("api", "created", "https://github.com/example/sample/issues/10"),
				entry("design-review", "created", "https://github.com/example/sample-design/issues/4"),
				entry("release-p", "reused", "https://github.com/example/sample/issues/9"),
			}},
		"structure.json": map[string]any{"created": []any{`label "release" in example/sample`, `label "feature" in example/sample`,
			`label "docs" in example/sample-design`, `milestone "Phase 1" in example/sample-design`, `Status option "Backlog" in Project 3 of example`}},
		"placement.json": map[string]any{"owner": "example", "number": 3, "url": "https://github.com/users/example/projects/3", "status": "Backlog", "added": 3, "status_set": 3},
	}
	for name, v := range files {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, filepath.Join(dir, "publish"), map[string]string{name: string(data)})
	}
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{StepID: "place"}}, Params: r.Params, Completed: true}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted }); err != nil {
		t.Fatal(err)
	}
	return dir
}

// milestoneRun creates a completed deliver-milestone run with auto-merge on
// (#203): it delivered and merged three issues, and a fourth waits. #4's
// child is a completed develop-issue run within it, whose summary names
// pull request #8: the child's folder is the second one returned.
func (w *viewWorld) milestoneRun(t *testing.T) (string, string) {
	t.Helper()
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	a := &app{out: io.Discard, errOut: io.Discard, env: w.env(w.repo)}
	spec, err := a.runSpec(bfHome, "sample")
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Version, spec.Commit = nil, "v0.0.0-fixture", ""
	spec.Workflow = milestone.Workflow
	spec.Params = map[string]string{"milestone": "v0.2", "auto_merge": "true"}
	dir, r, err := runs.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	w.ids["milestone"] = r.ID
	complete := func(dir string, r runs.Run, step string) {
		t.Helper()
		state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
			WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{StepID: step}}, Params: r.Params, Completed: true}
		if err := stateio.WriteState(&state, dir); err != nil {
			t.Fatal(err)
		}
		if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted }); err != nil {
			t.Fatal(err)
		}
	}
	childSpec := spec
	childSpec.Workflow, childSpec.Params, childSpec.Within = "develop-issue", map[string]string{"issue": "4"}, r.ID
	childDir, child, err := runs.Create(childSpec)
	if err != nil {
		t.Fatal(err)
	}
	w.ids["milestone-child"] = child.ID
	writeFiles(t, childDir, map[string]string{review.SummaryFile: `{"pr": {"number": 8, "url": "https://github.com/example/sample/pull/8"}, "outcome": "done"}`})
	complete(childDir, child, "release")
	merged := func(issue, pr int) milestone.Item {
		return milestone.Item{Issue: issue, Title: fmt.Sprintf("Issue %d", issue), State: milestone.StateMerged, Child: fmt.Sprintf("child-%d", issue),
			PR:   &milestone.PR{Number: pr, URL: fmt.Sprintf("https://github.com/example/sample/pull/%d", pr)},
			Head: strings.Repeat("a", 40), Merge: &milestone.Merge{Head: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), By: "prodcaptain"}}
	}
	led := milestone.Ledger{V: 1, Repo: "example/sample", Milestone: milestone.Milestone{Number: 1, Title: "v0.2", URL: "https://github.com/example/sample/milestone/1"},
		Items:   []milestone.Item{merged(4, 8), merged(6, 9), merged(7, 10)},
		Waiting: []milestone.Waiting{{Issue: 4, Title: "Issue 4", Reason: "delivered by this run: pull request #8"}, {Issue: 11, Title: "Issue 11", Reason: "label release"}}}
	led.Items[0].Child = child.ID
	if err := stateio.WriteJSONDurable(filepath.Join(dir, milestone.LedgerFile), led); err != nil {
		t.Fatal(err)
	}
	complete(dir, r, "release")
	return dir, childDir
}

// checkMergedChild checks that the milestone run's child, whose pull request
// the milestone run merged, says so wherever its run shows (#203): its Run
// screen, from status --graph (describeGraph), whose view is child; its row
// in runs (rowFacts), as Home and the sidebar show it; and status's text.
func (w *viewWorld) checkMergedChild(t *testing.T, child []byte) {
	t.Helper()
	var screen struct {
		Result struct {
			NextStep nextStep `json:"next_step"`
		} `json:"result"`
	}
	if err := json.Unmarshal(child, &screen); err != nil {
		t.Fatal(err)
	}
	if n := screen.Result.NextStep; n.Headline != "Done. The pull request is merged" || n.Main == nil || n.Main.Label != "View pull request" {
		t.Errorf("the child's Run screen says %+v, want the pull request merged, with View pull request", n)
	}
	var list struct {
		Result []struct {
			RunID string `json:"run_id"`
			State string `json:"state"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(w.call(t, w.repo, "runs")), &list); err != nil {
		t.Fatal(err)
	}
	row := ""
	for _, r := range list.Result {
		if r.RunID == w.ids["milestone-child"] {
			row = r.State
		}
	}
	if row != "Pull request merged" {
		t.Errorf("the child's row says %q, want Pull request merged", row)
	}
	var text, errText bytes.Buffer
	run([]string{"status", w.ids["milestone-child"]}, &text, &errText, w.env(w.repo))
	if want := "pull request: #8 https://github.com/example/sample/pull/8 (merged)"; !strings.Contains(text.String(), want) {
		t.Errorf("status of the child lacks %q:\n%s%s", want, text.String(), errText.String())
	}
}

// setupRun creates the named New project run under the project id in
// worktree, as a run started there before profile.init, and stops it at its
// prerequisites step: parked, or failed with the reason.
func (w *viewWorld) setupRun(t *testing.T, name, worktree, id string, park *model.Park, failure string) {
	t.Helper()
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	spec, err := (&app{out: io.Discard, errOut: io.Discard, env: w.env(worktree)}).setupSpec(bfHome, worktree, id)
	if err != nil {
		t.Fatal(err)
	}
	spec.Prerequisites, spec.Version, spec.Commit = nil, "v0.0.0-fixture", ""
	spec.Workflow, spec.Params = "project-inception", map[string]string{"nothing_built_yet": "confirmed", "id": id}
	dir, r, err := runs.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	w.ids[name] = r.ID
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{StepID: "prerequisites"}}, Params: r.Params, FailureReason: failure}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	status := model.StatusParked
	if park == nil {
		status = model.StatusFailed
	} else {
		park.Next = "prodcaptain resume " + r.ID + " once fixed: " + park.Next
	}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status, l.Park = status, park }); err != nil {
		t.Fatal(err)
	}
}

// setJourneyState parks the journey-builder run in dir at question n, with
// the journey graph the answers before it drew, as journeys.render and
// form.ask leave it.
func setJourneyState(t *testing.T, n int, dir string, r runs.Run) {
	t.Helper()
	runsBy, persona := "runs the factory", "P1"
	draft := journeys.Draft{Personas: []journeys.Persona{}, Journeys: []journeys.Journey{}}
	// A list question takes several picks (#192); Don't know and Done are
	// whole answers, and the draft's items can be removed.
	question := map[string]any{"n": n, "options": []any{}, "open_questions": []any{}, "multiple": true, "single": []any{"Don't know", "Done"}}
	switch n {
	case 1:
		question["question"] = "Who uses the product? Name each persona and what they do."
		question["options"] = []any{"Operator: runs the factory", "Reviewer: reads the pull requests", "Don't know", "Done"}
	case 2:
		draft.Personas = []journeys.Persona{{ID: "P1", Name: "Operator", Description: &runsBy}}
		question["question"] = "What does the Operator want to achieve?"
		question["options"] = []any{"Deliver an issue", "Review a pull request", "Don't know", "Done"}
		question["removable"] = []any{map[string]any{"id": "P1", "label": "P1 Operator"}}
	default:
		draft.Personas = []journeys.Persona{{ID: "P1", Name: "Operator", Description: &runsBy}}
		draft.Journeys = []journeys.Journey{{ID: "J1", Title: "Deliver an issue", Persona: &persona, Steps: []journeys.Step{}, Decisions: []string{}, Failures: []string{}}}
		question["question"] = "What starts J1, Deliver an issue?"
		question["options"] = []any{"An issue is ready", "Don't know", "Done"}
		question["open_questions"] = []any{"Who else uses the product?"}
		question["multiple"] = false
		question["removable"] = []any{map[string]any{"id": "P1", "label": "P1 Operator"}, map[string]any{"id": "J1", "label": "J1 Deliver an issue"}}
	}
	graph, err := json.Marshal(draft.Graph())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Join(dir, journeys.Dir), map[string]string{journeys.GraphFile: string(graph)})
	turn, budget := n-1, 201
	pos := &model.NestedStepState{StepID: "turns", Iteration: &turn, Budget: &budget, Child: &model.NestedStepState{StepID: "ask"}}
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: pos}, Params: r.Params}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	park := &model.Park{Kind: model.ParkForm, Step: "turns/ask", Reason: fmt.Sprintf("question %d waits for an answer: %s", n, question["question"]),
		Next: "answer it with `prodcaptain answer " + r.ID + " -- <answer>`", Data: question}
	err = stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status, l.Park = model.StatusParked, park })
	if err != nil {
		t.Fatal(err)
	}
}

// toolsWithout is a folder of the world's tool stubs without the named one,
// for PATH.
func (w *viewWorld) toolsWithout(t *testing.T, name string) string {
	t.Helper()
	bin := w.toolsBut(t, name)
	w.note(t, bin, "/fixture/bin-without-"+name)
	return bin
}

// toolsWith is a folder of the world's tool stubs with the named one
// replaced by script, for PATH.
func (w *viewWorld) toolsWith(t *testing.T, name, script string) string {
	t.Helper()
	bin := w.toolsBut(t, name)
	writeFiles(t, bin, map[string]string{name: script})
	if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
		t.Fatal(err)
	}
	w.note(t, bin, "/fixture/bin-with-"+name)
	return bin
}

// toolsBut links every tool stub but the named one into a new folder.
func (w *viewWorld) toolsBut(t *testing.T, name string) string {
	t.Helper()
	bin := t.TempDir()
	for _, tool := range []string{"git", "gh", "claude", "codex"} {
		if tool == name {
			continue
		}
		if err := os.Symlink(filepath.Join(w.bin, tool), filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

// note records the placeholder of a folder, under each of its names.
func (w *viewWorld) note(t *testing.T, dir, placeholder string) {
	t.Helper()
	w.paths[dir] = placeholder
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		w.paths[real] = placeholder
	}
}

// setState puts the run in dir in the named state, as its driver and the
// run commands record it.
func (w *viewWorld) setState(t *testing.T, name string, dir string, r runs.Run) {
	t.Helper()
	pos, completed := atImplement(), false
	if atInteractive(name) {
		pos = &model.NestedStepState{StepID: "discuss"}
	}
	status, reason := model.StatusParked, ""
	var park *model.Park
	switch name {
	case "running":
		status = model.StatusRunning
		lock, err := os.Create(filepath.Join(dir, "lock"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lock.WriteString("4242\n"); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lock.Close() })
	case "interrupted":
		pos, status = inChecks(), model.StatusRunning
	case "approval":
		pos, park = atSelect(), &model.Park{Kind: model.ParkApproval, Step: "review/select", Reason: "the contract documents in docs/plans/f.contracts.json wait for approval at the contracts gate",
			Next: "read the diff, then approve them with `prodcaptain approve " + r.ID + " --sha256 " + gateSum + "`",
			Data: map[string]any{"gate": "contracts", "manifest": "docs/plans/f.contracts.json", "manifest_sha256": gateSum, "git_sha": strings.Repeat("1", 40),
				"docs": []any{
					map[string]any{"role": "architecture", "path": "docs/architecture.md", "sha256": strings.Repeat("2", 64), "changed": true},
					map[string]any{"role": "user_journey", "path": "docs/journeys.md", "sha256": strings.Repeat("3", 64), "changed": false},
					map[string]any{"role": "adr_dir", "path": "docs/adr/ADR-001-new.md", "sha256": strings.Repeat("4", 64), "changed": true},
				},
				"diff": "diff --git a/docs/architecture.md b/docs/architecture.md\n--- a/docs/architecture.md\n+++ b/docs/architecture.md\n@@ -1 +1 @@\n-v1\n+v2\n" +
					"diff --git a/docs/adr/ADR-001-new.md b/docs/adr/ADR-001-new.md\nnew file\n--- /dev/null\n+++ b/docs/adr/ADR-001-new.md\n+new\n"}}
		w.gateBase(t)
	case "form":
		park = &model.Park{Kind: model.ParkForm, Step: "implement", Reason: "question 1 waits for an answer: Who uses it?", Next: "answer it with `prodcaptain answer " + r.ID + " -- <answer>`",
			Data: map[string]any{"n": 1, "question": "Who uses it?", "options": []any{"operators", "reviewers"}, "open_questions": []any{"billing?"}}}
	case "terminal":
		park = &model.Park{Kind: model.ParkTerminal, Step: "discuss", Reason: "the step is interactive"}
	case "step-question", "step-finish":
		rec := ask.Record{Step: "discuss", CLI: "claude", Session: "sess-1",
			Answered: []ask.Answered{{Question: "Who uses it?", Answer: "Operators", Via: ask.ViaBox, At: "2026-01-01T00:00:00Z"}}}
		if name == "step-question" {
			if err := rec.Ask([]ask.Question{
				{Question: "Which journeys stay?\n\n| Journey | Status |\n|---|---|\n| J1 | built |\n| J2 | planned |", Header: "Journeys",
					Options: []ask.Option{{Label: "Both", Description: "Keep J1 and J2"}, {Label: "J1 only", Description: "Drop the planned one"}}},
				{Question: "Which parts change?", Header: "Parts", Options: []ask.Option{{Label: "API"}, {Label: "UI"}}, MultiSelect: true},
			}, "toolu_1"); err != nil {
				t.Fatal(err)
			}
		} else {
			rec.Propose("I wrote the assessment in docs/assessment.md.")
		}
		if err := ask.Save(dir, &rec); err != nil {
			t.Fatal(err)
		}
		p := exec.BoxPark(r.ID, &rec)
		park = &p
	case "blocked":
		park = &model.Park{Kind: model.ParkBlocked, Step: "implement", Reason: "the implementer is blocked: the issue's contract changed", Next: "prodcaptain resume " + r.ID}
	case "blocked-approvals":
		// J11.3: blocked at the contract check on two documents an approval
		// resolves, and on a cited file that is gone, which it doesn't.
		park = &model.Park{Kind: model.ParkBlocked, Step: "contract",
			Reason: "the cited contract docs/adr/ADR-001-old.md is not approved at its current revision; the cited contract docs/adr/ADR-002-old.md is not approved at its current revision; the cited contract docs/gone.md no longer exists",
			Next:   "review and approve them with `prodcaptain run approve-contracts for=" + r.ID + "`, which then continues this run; restore docs/gone.md, then `prodcaptain resume " + r.ID + "`",
			Data:   map[string]any{"v": 1, "approve": []any{"docs/adr/ADR-001-old.md", "docs/adr/ADR-002-old.md"}}}
	case "quota":
		park = &model.Park{Kind: model.ParkQuota, Step: "implement", Reason: "claude account 1 is out of quota until 2026-01-01 12:00", Next: "prodcaptain resume " + r.ID}
	case "stopped":
		pos, status, reason = atSelect(), model.StatusStopped, "stopped by the operator"
	case "stopped-terminal":
		status, reason = model.StatusStopped, "stopped by the operator"
		park = &model.Park{Kind: model.ParkTerminal, Step: "discuss", Reason: "the step is interactive"}
	case "failed":
		pos, status = atSelect(), model.StatusFailed
	case "failed-terminal":
		status = model.StatusFailed
		park = &model.Park{Kind: model.ParkTerminal, Step: "discuss", Reason: "the step is interactive"}
	case "completed":
		completed, status = true, model.StatusCompleted
		// The review accepted no finding, so the remediation was skipped.
		logEnd(t, dir, []audit.NestingInfo{{StepID: "review", SubWorkflowName: "review-cycle"}}, "remediation", exec.OutcomeSkipped)
	case "abandoned":
		pos, status = atSelect(), model.StatusAbandoned
	}
	if completed || pos.StepID == "review" {
		// The checks passed the first time, so their gate ended the loop before
		// the repair.
		first := 0
		for _, step := range []string{"run-checks", "repair-gate"} {
			logEnd(t, dir, []audit.NestingInfo{{StepID: "checks", Iteration: &first}}, step, exec.OutcomeSuccess)
		}
	}
	var ran map[string]model.AgentRun
	if name == "failed" {
		// Its implementer has run, on a model the pins don't name, and the
		// steps at its position read what earlier ones captured.
		ran = map[string]model.AgentRun{"implement": {Role: "implementer", CLI: "claude", Model: "opus"}}
		logEvent(t, dir, nil, "implement", map[string]any{"outcome": string(exec.OutcomeSuccess), "duration_ms": 61000,
			"usage": map[string]any{"token_totals": model.TokenTotals{Input: 1200, Output: 300, Total: 1500}}})
		pos.CapturedVariables = map[string]model.CapturedValue{"opened": model.NewCapturedMap(map[string]string{"number": "8"}), "scope": model.NewCapturedString("the run's")}
		pos.Child.CapturedVariables = map[string]model.CapturedValue{"scope": model.NewCapturedString("the review's")}
	}
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, CurrentStep: model.CurrentStep{Nested: pos}, Params: r.Params, Completed: completed}
	if name == "failed" || name == "failed-terminal" {
		state.FailureReason = "the review cycle's budget is spent with accepted findings open"
	}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Status, l.Park, l.StatusReason, l.AgentRuns = status, park, reason, ran
	})
	if err != nil {
		t.Fatal(err)
	}
}

// gateBase gives the approval run's contracts gate its manifest and the
// documents it lists: the manifest's base commit holds the architecture at
// v1 and the journeys as they are, the worktree holds the architecture at v2,
// and an ADR the base lacks. The base commit is written without moving HEAD,
// at a fixed date, so its ID is the same in every recording.
func (w *viewWorld) gateBase(t *testing.T) {
	t.Helper()
	index := filepath.Join(t.TempDir(), "index")
	git := func(stdin string, args ...string) string {
		t.Helper()
		cmd := osexec.Command("git", args...)
		cmd.Dir, cmd.Stdin = w.repo, strings.NewReader(stdin)
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	for path, text := range map[string]string{"docs/architecture.md": "v1\n", "docs/journeys.md": journeysDoc} {
		blob := git(text, "hash-object", "-w", "--stdin")
		git("", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+path)
	}
	base := git("", "commit-tree", git("", "write-tree"), "-m", "base")
	writeFiles(t, w.repo, map[string]string{
		"docs/architecture.md":        "v2\n",
		"docs/adr/ADR-001-new.md":     "new\n",
		"docs/plans/f.contracts.json": `{"feature_slug": "f", "brief": {"path": "docs/plans/f.brief.md", "sha256": "` + strings.Repeat("5", 64) + `"}, "docs": [], "base_git_sha": "` + base + `", "created_at": "2026-01-01T00:00:00Z"}` + "\n",
	})
}

// logEnd records in the event log of the run in dir that a step ended, as the
// engine does.
func logEnd(t *testing.T, dir string, nesting []audit.NestingInfo, step string, outcome exec.StepOutcome) {
	t.Helper()
	logEvent(t, dir, nesting, step, map[string]any{"outcome": string(outcome)})
}

// logEvent records a step's step_end event with data.
func logEvent(t *testing.T, dir string, nesting []audit.NestingInfo, step string, data map[string]any) {
	t.Helper()
	log, err := audit.NewLogger(filepath.Join(dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	log.Emit(audit.Event{Type: audit.EventStepEnd, Prefix: audit.BuildPrefix(nesting, step), Data: data})
	log.Close()
}

const journeysDoc = `# Sample — User journeys

## J1 — Configure a project

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J1.1 | Create the profile | The profile exists | An invalid one is refused | must |
| J1.2 | Check the setup | doctor lists every problem | — | must |

## Notes

| J9.9 | A row outside any journey | — | — | must |

## J5 — Recover

| ID | Step | Success condition | Trust and edge states | Priority |
| --- | --- | --- | --- | --- |
| J5.1 | See the run's state and the actions it allows | One state, its actions enabled | — | must |

## Open questions

- Who reviews the docs?
- No journey covers: billing
`

var (
	createdAt  = regexp.MustCompile(`"(created_at|started_at|checked_at|at)":"[^"]*"`)
	profileSum = regexp.MustCompile(`"profile_sha256":"[0-9a-f]*"`)
)

// normalize makes a command's output the same on every machine and run: the
// test's folders and run IDs become placeholders, and times and the
// profile's checksum fixed values. It is indented, so a change reads as a
// diff.
func (w *viewWorld) normalize(t *testing.T, out string) []byte {
	t.Helper()
	dirs := make([]string, 0, len(w.paths))
	for d := range w.paths {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		out = strings.ReplaceAll(out, d, w.paths[d])
	}
	for name, id := range w.ids {
		out = strings.ReplaceAll(out, id, "run-"+name)
	}
	out = createdAt.ReplaceAllString(out, `"$1":"2026-01-01T00:00:00Z"`)
	out = profileSum.ReplaceAllString(out, `"profile_sha256":"<sha256>"`)
	var b bytes.Buffer
	if err := json.Indent(&b, []byte(out), "", "  "); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	return bytes.TrimSpace(b.Bytes())
}

// TestViewModelFixtures records the JSON of every read the extension makes,
// and of the terminal specs, and checks that the recorded files are what the
// commands answer now. Run with -update to record them again.
func TestViewModelFixtures(t *testing.T) {
	w := newViewWorld(t)
	got := map[string][]byte{}
	record := func(name, dir string, args ...string) {
		t.Helper()
		got[name] = w.normalize(t, w.call(t, dir, args...))
	}
	for _, state := range runStates {
		record("status-"+state, w.repo, "status", w.ids[state], "--graph")
	}
	// The journey-builder run at each question in turn; Home sees it at the
	// last.
	for n := 1; n <= journeyQuestions; n++ {
		setJourneyState(t, n, w.journeysDir, w.journeys)
		record(fmt.Sprintf("status-journeys-%d", n), w.repo, "status", w.ids["journeys"], "--graph")
	}
	// A completed plan-to-issues run, with what it published (#190). Its
	// folder goes once it is recorded, so the other reads don't list it.
	published := w.publishedRun(t)
	record("status-published", w.repo, "status", w.ids["published"], "--graph")
	if err := os.RemoveAll(published); err != nil {
		t.Fatal(err)
	}
	// A completed milestone run, with what it delivered, and the child that
	// delivered #4, whose pull request it merged (#203); their folders go
	// too.
	delivered, childDir := w.milestoneRun(t)
	record("status-milestone", w.repo, "status", w.ids["milestone"], "--graph")
	record("status-milestone-child", w.repo, "status", w.ids["milestone-child"], "--graph")
	w.checkMergedChild(t, got["status-milestone-child"])
	for _, dir := range []string{delivered, childDir} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	record("runs", w.repo, "runs")
	// Home on the content ProdCaptain ships, whose skills run-skill offers, with
	// the issues and pull requests GitHub has: one citing a step of J1, a
	// merged one citing J1 and J5.1, and one citing no journey of the
	// document.
	shipped := *w
	shipped.content = prodcaptain.Content
	issues := `[{"number": 7, "title": "Build the view models", "body": "Delivers J1.2.", "html_url": "https://github.com/example/sample/issues/7", "state": "open"},
		{"number": 8, "title": "A pull request", "body": "Closes #7: J1 and J5.1", "html_url": "https://github.com/example/sample/pull/8", "state": "closed", "pull_request": {"merged_at": "2026-01-01T00:00:00Z"}},
		{"number": 9, "title": "Elsewhere", "body": "J9.2", "html_url": "https://github.com/example/sample/issues/9", "state": "open"}]`
	// The world's gh, which also answers the one read of every issue and pull
	// request, with shell built-ins only: PATH holds only the stubs.
	citing := "#!/bin/sh\ncase \"$1 $*\" in\n" +
		"auth*) echo \"  - Token scopes: 'project', 'repo'\" ;;\n" +
		"'api api --include --paginate repos/example/sample/issues?state=all&per_page=100') printf '%s' '" + ghtest.Head("200 OK") + strings.ReplaceAll(issues, "\n", " ") + "' ;;\n" +
		"*) echo 'gh version 2.107.0' ;;\nesac\n"
	cited := shipped
	cited.vars = maps.Clone(w.vars)
	cited.vars["PATH"] = w.toolsWith(t, "gh", citing)
	got["home"] = w.normalize(t, cited.call(t, w.repo, "home"))
	// The Contracts screen (J11.1), with an open issue citing the journeys
	// document in its Contract refs, and one that cites none.
	contractIssues := `[{"number": 7, "title": "Build the view models", "body": "## Contract refs\n- ` + "`docs/journeys.md`" + ` (J1.2)\n", "html_url": "https://github.com/example/sample/issues/7", "state": "open"},
		{"number": 9, "title": "Elsewhere", "body": "J9.2", "html_url": "https://github.com/example/sample/issues/9", "state": "open"}]`
	contractsGH := "#!/bin/sh\ncase \"$1 $*\" in\n" +
		"'api api --include --paginate repos/example/sample/issues?state=open&per_page=100') printf '%s' '" + ghtest.Head("200 OK") + strings.ReplaceAll(contractIssues, "\n\t\t", " ") + "' ;;\n" +
		"*) echo 'gh version 2.107.0' ;;\nesac\n"
	contracts := shipped
	contracts.vars = maps.Clone(w.vars)
	contracts.vars["PATH"] = w.toolsWith(t, "gh", contractsGH)
	got["contracts"] = w.normalize(t, contracts.call(t, w.repo, "contracts"))
	// Home on a Mac without gh: the workflows that need it show the problem
	// and its fix, and offer no run.
	noGH := *w
	noGH.vars = maps.Clone(w.vars)
	noGH.vars["PATH"] = w.toolsWithout(t, "gh")
	got["home-problem"] = w.normalize(t, noGH.call(t, w.repo, "home"))
	// Home in a checkout no profile names: only the setup cards (J1.1).
	// The checkout has a commit, so New project can start (J8.1).
	bare := gitRepo(t, map[string]string{"README.md": "new\n"})
	gittest.Git(t, bare, "commit", "-q", "-m", "first")
	w.note(t, bare, "/fixture/new")
	got["home-no-profile"] = w.normalize(t, shipped.call(t, bare, "home"))
	// Home in a checkout no profile names, with the New project run started
	// there that failed before profile.init: Home lists it (J8.1, J5.7).
	fresh := gitRepo(t, map[string]string{"README.md": "new\n"})
	gittest.Git(t, fresh, "commit", "-q", "-m", "first")
	w.note(t, fresh, "/fixture/fresh")
	w.setupRun(t, "setup", fresh, "fresh", nil, "the operator didn't confirm that nothing is built yet: start the run again with nothing_built_yet=confirmed")
	got["home-setup-run"] = w.normalize(t, shipped.call(t, fresh, "home"))
	// Config with a listed model, and a role that runs it.
	for _, set := range [][]string{{"models.codex.gpt-6.2-sol.efforts", "low,medium,high"}, {"models.codex.gpt-6.2-sol.label", "GPT-6.2 Sol"}, {"roles.reviewer.model", "gpt-6.2-sol"}} {
		if out := w.call(t, w.repo, "config", "set", set[0], set[1]); strings.Contains(out, `"error"`) {
			t.Fatalf("config set %v: %s", set, out)
		}
	}
	// The project sets its own implementer effort and remediation budget,
	// which win over the settings for it (#272).
	for _, set := range [][]string{{"roles.implementer.effort", "high"}, {"budgets.remediation", "4"}} {
		if out := w.call(t, w.repo, "profile", "set", set[0], set[1]); strings.Contains(out, `"error"`) {
			t.Fatalf("profile set %v: %s", set, out)
		}
	}
	record("config", w.repo, "config", "get")
	// doctor's two answers: a problem, here content without its skills, is an
	// error with the report in it; the content ProdCaptain ships passes.
	record("doctor-problem", w.repo, "doctor")
	got["doctor"] = w.normalize(t, shipped.call(t, w.repo, "doctor"))
	var report struct {
		Error  any            `json:"error"`
		Result *doctor.Report `json:"result"`
	}
	if err := json.Unmarshal(got["doctor"], &report); err != nil || report.Error != nil || report.Result == nil || report.Result.Problems != 0 {
		t.Errorf("doctor on the shipped content = %s (%v); want a result with no problem", got["doctor"], err)
	}
	record("account-login", w.repo, "account", "login", "claude", "1")
	// doctor with Claude signed out: the sign-in problem's fix is a command
	// the extension runs, so it carries its action.
	signedOut := shipped
	signedOut.vars = maps.Clone(w.vars)
	signedOut.vars["PATH"] = w.toolsWith(t, "claude", "#!/bin/sh\ncase \"$*\" in *\"auth status\"*) echo '{\"loggedIn\":false,\"authMethod\":\"none\"}'; exit 1;; esac\necho '2.1.332 (Claude Code)'\n")
	got["doctor-signed-out"] = w.normalize(t, signedOut.call(t, w.repo, "doctor"))
	// Home's whole Ready to start list, as the Start a run screen reads it:
	// gh signed in, and the claude account not.
	got["home-readiness"] = w.normalize(t, signedOut.call(t, w.repo, "home", "--readiness"))
	// Home in a checkout whose profile has another id than the setup run
	// started there, which project.new blocked: Home lists it too.
	w.setupRun(t, "setup-other-id", w.repo, "other", &model.Park{Kind: model.ParkBlocked, Step: "prerequisites",
		Reason: "project.new: the profile sample names this checkout", Next: "pick Onboard existing project"}, "")
	got["home-setup-other-id"] = w.normalize(t, shipped.call(t, w.repo, "home"))

	// Resume on a run at an interactive step answers with the terminal that
	// resumes it attached (ADR-009).
	record("resume-terminal", w.repo, "resume", w.ids["terminal"])

	gh := ghtest.New(t)
	page := func(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }
	// Each stub answers only the open items' endpoint; the issues come in two
	// pages, and every page is read.
	gh.On(t, "api --include --paginate repos/example/sample/issues?state=open&per_page=100", page(`[{"number": 7, "title": "Build the view models", "html_url": "https://github.com/example/sample/issues/7", "labels": [{"name": "feature"}], "milestone": {"title": "Stage 3"}},
		{"number": 8, "title": "A pull request", "html_url": "https://github.com/example/sample/pull/8", "labels": [], "pull_request": {}}]`+"\n"+ghtest.Head("200 OK")+
		`[{"number": 9, "title": "On the second page", "html_url": "https://github.com/example/sample/issues/9", "labels": [], "milestone": null}]`))
	gh.On(t, "api --include --paginate repos/example/sample/pulls?state=open&per_page=100", page(`[{"number": 8, "title": "A pull request", "html_url": "https://github.com/example/sample/pull/8", "draft": false, "head": {"ref": "feat/issue-7"}}]`))
	gh.On(t, "api --include --paginate repos/example/sample/milestones?state=open&per_page=100", page(`[{"number": 3, "title": "Stage 3", "html_url": "https://github.com/example/sample/milestone/3", "open_issues": 4, "closed_issues": 2, "due_on": null}]`))
	w.vars["PRODCAPTAIN_GH"] = gh.Path
	for _, kind := range []string{"issues", "prs", "milestones"} {
		record("pick-"+kind, w.repo, "pick", kind)
	}
	// Without --json, each milestone shows its number, as issues and pull
	// requests do: deliver-milestone takes it (#203). The --json output is
	// pick-milestones.json, unchanged.
	var text, textErr bytes.Buffer
	run([]string{"pick", "milestones"}, &text, &textErr, w.env(w.repo))
	if want := "#3 Stage 3: 4 open, 2 closed\n"; text.String() != want {
		t.Errorf("pick milestones printed %q (stderr %q), want %q", text.String(), textErr.String(), want)
	}
	delete(w.vars, "PRODCAPTAIN_GH")
	// Each picker reads exactly its endpoint's open items, every page in one
	// paginated call, with no other argument.
	// Each argument is compared on its own, so one that merged two, or an
	// extra one, fails.
	calls := gh.Calls(t)
	var wantCalls [][]string
	for _, kind := range []string{"issues", "pulls", "milestones", "milestones"} {
		wantCalls = append(wantCalls, []string{"api", "--include", "--paginate", "repos/example/sample/" + kind + "?state=open&per_page=100"})
	}
	if len(calls) != len(wantCalls) {
		t.Errorf("the pickers ran gh %d times (%+v), want %q", len(calls), calls, wantCalls)
	}
	for i := range min(len(calls), len(wantCalls)) {
		if !slices.Equal(calls[i].Args, wantCalls[i]) {
			t.Errorf("gh call %d had arguments %q, want %q", i+1, calls[i].Args, wantCalls[i])
		}
	}

	if *update {
		if err := os.RemoveAll(viewModels); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(viewModels, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, data := range got {
			if err := os.WriteFile(filepath.Join(viewModels, name+".json"), append(data, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	recorded, err := filepath.Glob(filepath.Join(viewModels, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(recorded) != len(got) {
		t.Errorf("%d recorded view models, want %d: run go test ./internal/app -run TestViewModelFixtures -update", len(recorded), len(got))
	}
	for name, data := range got {
		want, err := os.ReadFile(filepath.Join(viewModels, name+".json"))
		if err != nil || !bytes.Equal(bytes.TrimSpace(want), data) {
			t.Errorf("%s.json is not what the command answers now (%v); run go test ./internal/app -run TestViewModelFixtures -update and review the diff\n%s", name, err, data)
		}
	}
}

// TestEveryAllowedActionIsACLICommand reads the recorded view models, a
// graph for every run state among them, and checks that every action each
// one allows names a CLI command (P23): the UI can do nothing the CLI can't.
func TestEveryAllowedActionIsACLICommand(t *testing.T) {
	t.Parallel()
	for _, state := range runStates {
		checkGraphFixture(t, state)
	}
	// The agent step at the run's position names the role it resumes as,
	// even when it continues another step's session.
	var interrupted struct {
		Result struct {
			Graph runGraph `json:"graph"`
		} `json:"result"`
	}
	readFixture(t, "status-interrupted", &interrupted)
	repair := slices.IndexFunc(interrupted.Result.Graph.Nodes, func(n graphNode) bool { return n.ID == "checks/repair" })
	switch {
	case repair < 0:
		t.Error("the interrupted run's graph has no checks/repair node, where the run is")
	case interrupted.Result.Graph.Nodes[repair].Role != "implementer":
		t.Errorf("checks/repair, where the interrupted run is, has role %q, want implementer", interrupted.Result.Graph.Nodes[repair].Role)
	}
	for kind, want := range map[string]int{"issues": 2, "prs": 1, "milestones": 1} {
		var d struct {
			Result []any `json:"result"`
			Error  any   `json:"error"`
		}
		readFixture(t, "pick-"+kind, &d)
		if d.Error != nil || len(d.Result) != want {
			t.Errorf("pick-%s.json: %d results, error %v; want %d from every page of the open ones", kind, len(d.Result), d.Error, want)
		}
	}
	files, err := filepath.Glob(filepath.Join(viewModels, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	// The doctor problem's fix action is in its error envelope's detail.
	signIn := false
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			V      int `json:"v"`
			Result any `json:"result"`
			Error  any `json:"error"`
		}
		if err := json.Unmarshal(data, &d); err != nil || d.V != Version {
			t.Errorf("%s: not a version %d envelope (%v)", f, Version, err)
			continue
		}
		// A failed command's view model, such as doctor's report, is in its
		// error, and its actions are checked too.
		for _, argv := range append(actionArgvs(d.Result), actionArgvs(d.Error)...) {
			total++
			if !isCommand(argv) {
				t.Errorf("%s: the action %v names no CLI command", filepath.Base(f), argv)
			}
			if filepath.Base(f) == "doctor-signed-out.json" && slices.Equal(argv, []string{"account", "login", "claude", "1"}) {
				signIn = true
			}
		}
	}
	if total == 0 {
		t.Fatal("the recorded view models allow no action")
	}
	if !signIn {
		t.Error("doctor-signed-out.json: the sign-in problem's fix action account login claude 1 was not checked")
	}
}

// The recorded view models give the operator's choices with each action that
// takes values: the picker of an issue or a pull request, the skills and
// classes of run-skill (J3.1, J4.1, J10.1), and the changes a resume may make,
// except at an interactive step, which resumes in a terminal (J5.3).
func TestActionParams(t *testing.T) {
	t.Parallel()
	var home struct {
		Result homeView `json:"result"`
	}
	readFixture(t, "home", &home)
	params := map[string]actionParam{}
	for _, w := range home.Result.Workflows {
		for _, a := range w.Actions {
			for _, p := range a.Params {
				params[w.Name+" "+p.Name] = p
			}
		}
	}
	if p := params["develop-issue issue"]; p.Pick != "issues" || !p.Required {
		t.Errorf("develop-issue's issue = %+v; want a required one from pick issues", p)
	}
	if p := params["review-pr pr"]; p.Pick != "prs" || !p.Required {
		t.Errorf("review-pr's pr = %+v; want a required one from pick prs", p)
	}
	if p := params["run-skill skill"]; !slices.Contains(p.Choices, "code-review") || slices.Contains(p.Choices, "README.md") {
		t.Errorf("run-skill's skill = %+v; want the shipped skills as its choices", p)
	}
	if p := params["run-skill class"]; !slices.Equal(p.Choices, []string{"edit", "read-only", "interactive"}) || p.Default != "edit" {
		t.Errorf("run-skill's class = %+v; want the three classes, edit by default", p)
	}
	// An active project's checkout offers no New project: project.new rules
	// it out there (J8 trigger).
	for _, w := range home.Result.Workflows {
		if w.Name == projectInception {
			t.Errorf("home.json lists New project on an active project's Home: %+v", w)
		}
	}
	// In a checkout with a commit that no profile names, New project starts
	// from its card, whose form takes only the operator's confirmation
	// (J8.1).
	for _, name := range []string{"home-no-profile", "home-setup-run"} {
		var setup struct {
			Result homeView `json:"result"`
		}
		readFixture(t, name, &setup)
		i := slices.IndexFunc(setup.Result.Workflows, func(w homeWorkflow) bool { return w.Name == projectInception })
		if i < 0 {
			t.Errorf("%s.json lists no New project", name)
			continue
		}
		w := setup.Result.Workflows[i]
		var run *action
		for j := range w.Actions {
			if w.Actions[j].ID == "run" {
				run = &w.Actions[j]
			}
		}
		if !w.Ready || run == nil {
			t.Errorf("%s.json: New project ready %v, actions %+v; want it ready, with its run action", name, w.Ready, w.Actions)
			continue
		}
		confirmed := false
		for _, p := range run.Params {
			if p.Name == "nothing_built_yet" {
				confirmed = slices.Equal(p.Choices, []string{"confirmed"}) && p.Required
			}
		}
		if !confirmed {
			t.Errorf("%s.json: New project's run takes %+v; want nothing_built_yet, required, with the one choice confirmed", name, run.Params)
		}
	}
	for _, state := range runStates {
		var d struct {
			Result struct {
				Allowed []action `json:"allowed"`
			} `json:"result"`
		}
		readFixture(t, "status-"+state, &d)
		for _, a := range d.Result.Allowed {
			var names []string
			for _, p := range a.Params {
				names = append(names, p.Name)
			}
			var want []string
			switch {
			case a.ID == runs.ActionResume && !atInteractive(state):
				want = []string{"role", "provider", "model", "account"}
			case a.ID == runs.ActionAnswer:
				want = []string{"answer"}
			}
			if !slices.Equal(names, want) {
				t.Errorf("status-%s.json: %s takes %v, want %v", state, a.ID, names, want)
			}
		}
	}
}

// A node shows the agent its step ran on, else the one its role is pinned to,
// and how its last run ended; the run shows the values its position reads.
func TestGraphDetails(t *testing.T) {
	t.Parallel()
	var d struct {
		Result struct {
			Graph     runGraph      `json:"graph"`
			Variables []runVariable `json:"variables"`
		} `json:"result"`
	}
	readFixture(t, "status-failed", &d)
	nodes := map[string]graphNode{}
	for _, n := range d.Result.Graph.Nodes {
		nodes[n.ID] = n
	}
	if n := nodes["implement"]; n.Agent == nil || *n.Agent != (nodeAgent{Role: "implementer", Provider: "claude", Model: "opus", Account: 1}) {
		t.Errorf("implement ran on %+v; want claude opus on account 1", n.Agent)
	}
	if n := nodes["implement"]; n.LastRun == nil || n.LastRun.Outcome != "success" || n.LastRun.DurationMS != 61000 ||
		n.LastRun.Tokens == nil || *n.LastRun.Tokens != (model.TokenTotals{Input: 1200, Output: 300, Total: 1500}) {
		t.Errorf("implement's last run = %+v; want its outcome, time and tokens", n.LastRun)
	}
	if n := nodes["review/remediation/verify"]; n.Agent == nil || n.Agent.Provider != "claude" || n.LastRun != nil {
		t.Errorf("review/remediation/verify = %+v; want its role's pinned CLI and no run", n)
	}
	if n := nodes["push"]; n.Agent != nil {
		t.Errorf("push, a built-in, has the agent %+v", n.Agent)
	}
	want := []runVariable{{Name: "opened", Value: map[string]any{"number": "8"}}, {Name: "scope", Value: "the review's"}}
	if !reflect.DeepEqual(d.Result.Variables, want) {
		t.Errorf("variables = %+v, want %+v", d.Result.Variables, want)
	}

	// Once the run moves to another account, a step it has left, done or
	// skipped in a later pass, no longer says which it ran on; the one the run
	// is at does, and so does one that never ran. A step that ran as another
	// role says so, with that role's effort, also once the role has moved to
	// another CLI.
	pins := profile.Pins{Roles: map[string]config.RolePin{"implementer": {Provider: "claude", Effort: "high"}, "verifier": {Provider: "codex", Effort: "low"}},
		Accounts: map[string][]profile.AccountPin{"claude": {{N: 1}, {N: 2}}},
		Changes: []profile.PinChange{{Key: profile.AccountKey("claude"), From: "1", To: "2"},
			{Key: "roles.verifier.provider", From: "codex", To: "claude"}}}
	g := runGraph{Nodes: []graphNode{
		{ID: "a", Kind: "agent", Role: "implementer", State: nodeDone},
		{ID: "b", Kind: "agent", Role: "implementer", State: runs.Stopped},
		{ID: "c", Kind: "agent", Role: "implementer", State: nodePending},
		{ID: "d", Kind: "agent", Role: "implementer", State: nodeSkipped},
		{ID: "e", Kind: "agent", Role: "implementer", State: nodeSkipped},
		{ID: "f", Kind: "agent", Role: "implementer", State: nodeDone},
	}}
	old := model.AgentRun{Role: "implementer", CLI: "claude", Model: "old"}
	nodeAgents(&g, pins, map[string]model.AgentRun{"a": old, "b": old, "c": old, "d": old, "f": {Role: "verifier", CLI: "codex"}})
	for i, want := range []nodeAgent{
		{Role: "implementer", Provider: "claude", Model: "old", Effort: "high"},
		{Role: "implementer", Provider: "claude", Model: "old", Effort: "high", Account: 2},
		{Role: "implementer", Provider: "claude", Effort: "high", Account: 2},
		{Role: "implementer", Provider: "claude", Model: "old", Effort: "high"},
		{Role: "implementer", Provider: "claude", Effort: "high", Account: 2},
		{Role: "verifier", Provider: "codex", Effort: "low", Account: 1},
	} {
		if got := g.Nodes[i].Agent; got == nil || *got != want {
			t.Errorf("node %s runs on %+v, want %+v", g.Nodes[i].ID, got, want)
		}
	}
}

// actionArgvs finds every action in a view model: each argv of an object in
// an actions or allowed list.
func actionArgvs(v any) [][]string {
	var out [][]string
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			// A problem's fix action, as its argv.
			if list, ok := child.([]any); ok && k == "action" {
				var argv []string
				for _, s := range list {
					str, _ := s.(string)
					argv = append(argv, str)
				}
				out = append(out, argv)
			}
			if list, ok := child.([]any); ok && (k == "actions" || k == "allowed") {
				for _, item := range list {
					if name, ok := item.(string); ok { // a run's actions, by name
						out = append(out, []string{name})
						continue
					}
					if obj, ok := item.(map[string]any); ok {
						var argv []string
						if raw, ok := obj["argv"].([]any); ok {
							for _, s := range raw {
								str, _ := s.(string)
								argv = append(argv, str)
							}
						}
						out = append(out, argv)
					}
				}
			}
			out = append(out, actionArgvs(child)...)
		}
	case []any:
		for _, child := range x {
			out = append(out, actionArgvs(child)...)
		}
	}
	return out
}

// The table holds exactly the commands the dispatcher runs: one missing from
// it is refused as unknown, and a subcommand missing from its command's list
// is refused too.
func TestCommandTable(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"HOME": t.TempDir()}
	for _, args := range [][]string{{"serve"}, {"account", "frobnicate"}, {"pick", "labels"}, {"config", "unset", "x"}} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", append(args, "--json")...)
		if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Errorf("%v: exit %d, %s; want it refused as invalid input", args, code, stdout)
		}
	}
	for _, argv := range [][]string{{"stop", "r"}, {"resume", "r", "--from", "review/review"}, {"account", "login", "claude", "1"}, {"pick", "prs"}, {"config", "set", "k", "v"}} {
		if !isCommand(argv) {
			t.Errorf("isCommand(%v) = false", argv)
		}
	}
	for _, argv := range [][]string{nil, {"serve"}, {"account"}, {"account", "frobnicate"}, {"pick", "labels"}} {
		if isCommand(argv) {
			t.Errorf("isCommand(%v) = true", argv)
		}
	}
}

// A setup run is listed on the Home of the checkout it started in, and on
// no other's: also when another checkout's profile took its id after it
// stopped (J5.7, J8.1).
func TestCheckoutRunsListSetupRunsByCheckout(t *testing.T) {
	t.Parallel()
	a := gitRepo(t, map[string]string{"a.txt": "a\n"})
	b := gitRepo(t, map[string]string{"b.txt": "b\n"})
	run := func(id, workflow, project, worktree string) runs.Info {
		return runs.Info{Run: runs.Run{ID: id, Workflow: workflow, Project: project, Worktree: worktree}}
	}
	all := []runs.Info{
		run("setup-a", "project-inception", "demo", a), // stopped before profile.init; b's profile took demo since
		run("setup-b", "project-inception", "demo", b),
		run("develop-b", "develop-issue", "demo", b),
		run("develop-other", "develop-issue", "other", a),
	}
	ids := func(list []runs.Info) []string {
		out := []string{}
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	if got, want := ids(checkoutRuns(all, &profile.Profile{ID: "demo", Worktree: b}, b)), []string{"setup-b", "develop-b"}; !slices.Equal(got, want) {
		t.Errorf("runs on the Home of b, whose profile is demo: %v; want %v", got, want)
	}
	if got, want := ids(checkoutRuns(all, nil, a)), []string{"setup-a"}; !slices.Equal(got, want) {
		t.Errorf("runs on the Home of a, with no profile: %v; want %v", got, want)
	}
}

// In a checkout a profile names, Home lists New project only while
// project.new allows it there: for an inception under way, whose greenfield
// selection is in place, and not once the selection is gone (J8 trigger,
// J8.1).
func TestHomeListsNewProjectWhileItCanStart(t *testing.T) {
	t.Parallel()
	repo, _ := gittest.Clone(t)
	vars := map[string]string{"HOME": t.TempDir()}
	bfHome := filepath.Join(vars["HOME"], ".prodcaptain")
	doctortest.CurrentReleases(t, bfHome) // the newer-release check asks no vendor
	made, _, err := profile.Init(context.Background(), bfHome, repo, profile.InitOptions{ID: "demo", Repo: "example/demo", BaseBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(gittest.Git(t, repo, "rev-parse", "HEAD"))
	writeFiles(t, repo, map[string]string{guard.SelectionRecord: `{"profile_id": "demo", "worktree": "` + repo + `", "starting_commit": "` + head +
		`", "mode": "greenfield", "approver": "operator", "decided_at": "2026-01-01T00:00:00Z"}`})
	listed := func() bool {
		t.Helper()
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, "home", "--json")
		var v homeView
		if err := json.Unmarshal(decode(t, stdout).Result, &v); code != 0 || err != nil || v.Project == nil || v.Project.ID != made.ID {
			t.Fatalf("home: exit %d, %s (%v); want the demo project", code, stdout, err)
		}
		return slices.ContainsFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == projectInception })
	}
	if !listed() {
		t.Errorf("an inception under way, with its selection: Home lists no New project; want it listed")
	}
	if err := os.Remove(filepath.Join(repo, filepath.FromSlash(guard.SelectionRecord))); err != nil {
		t.Fatal(err)
	}
	if listed() {
		t.Errorf("a profile with no greenfield selection: Home lists New project; want it left out")
	}
}

// In a checkout no profile names, Home shows no project, the fix that makes
// one, only the two setup cards, New project and Onboard existing project
// (J1.1), which say they are not in this build until it ships their
// workflows, and the warning of a newer
// agent CLI release (SEC-2), which the operator can dismiss there until its
// words change. When an earlier profile names the checkout, the fix is
// a button that imports it, and after it Home shows the project (J1.1).
func TestHomeWithoutProfile(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	vars := map[string]string{"HOME": t.TempDir()}
	bfHome := filepath.Join(vars["HOME"], ".prodcaptain")
	doctortest.CurrentReleases(t, bfHome) // the newer-release check asks no vendor
	if err := doctor.RecordReleases(bfHome, map[string]string{"claude": "99.0.1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, "home", "--json")
	d := decode(t, stdout)
	var v homeView
	if err := json.Unmarshal(d.Result, &v); code != 0 || err != nil {
		t.Fatalf("home: exit %d, %s (%v)", code, stdout, err)
	}
	if v.Project != nil || v.Setup == nil || v.Setup.Fix != "prodcaptain profile import <earlier-profile.json>" || len(v.Workflows) == 0 {
		t.Fatalf("home = %s; want no project, the import fix, and the workflows", stdout)
	}
	if r := v.NewerRelease; r.Status != doctor.StatusWarning || !strings.Contains(r.Summary, "claude 99.0.1 (pinned "+agentcli.Pins["claude"].Version+")") {
		t.Errorf("newer_release = %+v; want the warning naming both versions", r)
	}
	var cards []string
	for _, w := range v.Workflows {
		cards = append(cards, w.Name+":"+w.Title)
		var items []string
		for _, r := range w.Readiness {
			items = append(items, r.ID)
		}
		// A setup workflow makes the profile, so it doesn't wait for one.
		switch {
		case !w.Setup || slices.Contains(items, "project"):
			t.Errorf("setup card %s = %+v; want a setup card that needs no profile", w.Name, w)
		case w.Name == "project-inception":
			// New project ships: it waits only for its prerequisites, this
			// checkout's being a new project with a commit among them (J8.1).
			if !slices.Equal(items, []string{"platform", "tool.git", "tool.gh", doctor.NewProjectCheck, doctor.ModelsCheck}) || w.Start == "Not in this build" {
				t.Errorf("New project = %+v; want it shipped, waiting for its prerequisites", w)
			}
		case w.Name == "onboard-project":
			// Onboard existing project ships (J1b.1): it waits only for its
			// prerequisites.
			if !slices.Equal(items, []string{"platform", "tool.git", "tool.gh", doctor.ModelsCheck}) || w.Start == "Not in this build" {
				t.Errorf("Onboard existing project = %+v; want it shipped, waiting for its prerequisites", w)
			}
		default:
			t.Errorf("setup card %s = %+v; want only New project and Onboard existing project", w.Name, w)
		}
	}
	if want := []string{"project-inception:New project", "onboard-project:Onboard existing project"}; !slices.Equal(cards, want) {
		t.Errorf("Home without a profile offers %v; want only %v", cards, want)
	}
	if v.Setup.Action != nil {
		t.Errorf("setup action = %v with no earlier profile; want the fix as text only", v.Setup.Action)
	}

	// The operator dismisses the warning: Home stops showing it, keeping the
	// check's result, until a newer release changes its words.
	home := func() homeView {
		t.Helper()
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, "home", "--json")
		var hv homeView
		if err := json.Unmarshal(decode(t, stdout).Result, &hv); code != 0 || err != nil {
			t.Fatalf("home: exit %d, %s (%v)", code, stdout, err)
		}
		return hv
	}
	dismiss := v.NewerReleaseDismiss
	want := []string{"dismiss", "newer-release", doctor.NoticeKey(v.NewerRelease.Summary)}
	if dismiss == nil || !slices.Equal(dismiss.Argv, want) || v.NewerReleaseDismissed {
		t.Fatalf("newer_release_dismiss = %+v, dismissed %v; want %v", dismiss, v.NewerReleaseDismissed, want)
	}
	for _, args := range [][]string{{"dismiss"}, {"dismiss", "newer-release"}, {"dismiss", "newer-release", "XYZ"}, {"dismiss", "newer-release", want[2], "x"}, {"dismiss", "newer-release", "--key=" + want[2]}} {
		if code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, append(args, "--json")...); code != 1 || decode(t, stdout).Error.Kind != KindInvalidInput {
			t.Errorf("%v: exit %d, %s; want it refused as invalid input", args, code, stdout)
		}
	}
	if code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, append(dismiss.Argv, "--json")...); code != 0 {
		t.Fatalf("%v: exit %d, %s", dismiss.Argv, code, stdout)
	}
	if hv := home(); !hv.NewerReleaseDismissed || hv.NewerReleaseDismiss != nil || hv.NewerRelease.Status != doctor.StatusWarning {
		t.Errorf("after dismiss: dismissed %v, action %+v, check %s; want it dismissed, with the check's warning kept", hv.NewerReleaseDismissed, hv.NewerReleaseDismiss, hv.NewerRelease.Status)
	}
	if err := doctor.RecordReleases(bfHome, map[string]string{"claude": "99.0.2"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if hv := home(); hv.NewerReleaseDismissed || hv.NewerReleaseDismiss == nil || !strings.Contains(hv.NewerRelease.Summary, "99.0.2") {
		t.Errorf("after a newer release: dismissed %v, action %+v, %q; want the new warning shown again", hv.NewerReleaseDismissed, hv.NewerReleaseDismiss, hv.NewerRelease.Summary)
	}

	earlier := filepath.Join(vars["HOME"], ".factory", "projects", "sample.json")
	writeFiles(t, filepath.Dir(earlier), map[string]string{"sample.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	code, stdout, _ = invoke(t, "darwin", "arm64", vars, repo, "home", "--json")
	v = homeView{}
	if err := json.Unmarshal(decode(t, stdout).Result, &v); code != 0 || err != nil || v.Setup == nil {
		t.Fatalf("home with an earlier profile: exit %d, %s (%v)", code, stdout, err)
	}
	want = []string{"profile", "import", earlier}
	if !slices.Equal(v.Setup.Action, want) || v.Setup.Fix != "prodcaptain "+strings.Join(want, " ") || v.Setup.Label != "Import the earlier profile" {
		t.Fatalf("setup = %+v; want the button that imports %s", *v.Setup, earlier)
	}
	// Start a run offers it on each setup card too, without keeping the card
	// from starting.
	for _, w := range v.Workflows {
		if p := w.Readiness[0]; p.ID != "project" || p.Status != doctor.StatusWarning || len(p.Problems) != 1 || !slices.Equal(p.Problems[0].Action, want) {
			t.Errorf("Start a run's project item of %s = %+v; want the same import button, as a warning", w.Name, p)
		}
	}
	// The operator presses it: the extension runs the action's argv.
	if code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, append(want, "--json")...); code != 0 {
		t.Fatalf("%v: exit %d, %s", want, code, stdout)
	}
	code, stdout, _ = invoke(t, "darwin", "arm64", vars, repo, "home", "--json")
	v = homeView{}
	if err := json.Unmarshal(decode(t, stdout).Result, &v); code != 0 || err != nil || v.Project == nil || v.Setup != nil {
		t.Errorf("home after the import: exit %d, %s (%v); want the project and no setup problem", code, stdout, err)
	}
}

// readFixture decodes the recorded view model name into v.
func readFixture(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(viewModels, name+".json"))
	if err != nil {
		t.Fatalf("no recorded %s: %v", name, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s.json: %v", name, err)
	}
}

// checkGraphFixture checks the recorded graph of a run in state: a success
// envelope whose run shows that state's status, with its graph. At an
// interactive step it offers resume, which runs it attached in a terminal
// (ADR-009), but no resume from a node, which a resume there refuses (J5.1).
func checkGraphFixture(t *testing.T, state string) {
	t.Helper()
	var d struct {
		V      int `json:"v"`
		Error  any `json:"error"`
		Result *struct {
			Status  string   `json:"status"`
			Actions []string `json:"actions"`
			Allowed []action `json:"allowed"`
			Graph   runGraph `json:"graph"`
		} `json:"result"`
	}
	readFixture(t, "status-"+state, &d)
	want := stateStatus(state)
	if d.V != Version || d.Error != nil || d.Result == nil || d.Result.Status != want || len(d.Result.Graph.Nodes) == 0 || len(d.Result.Graph.Edges) == 0 {
		t.Errorf("status-%s.json is not a graph of a %s run: %+v", state, want, d)
		return
	}
	// The actions J5.1 gives each status (the user guide's status table),
	// each allowed as that command on this run.
	wantActions := map[string][]string{
		"running": {"stop"}, "interrupted": {"resume", "stop", "abandon"},
		"approval": {"approve", "resume", "stop", "abandon"}, "form": {"answer", "resume", "stop", "abandon"},
		"blocked": {"resume", "stop", "abandon"}, "blocked-approvals": {"resume", "stop", "abandon"}, "quota": {"resume", "stop", "abandon"},
		"terminal": {"resume", "stop", "abandon"}, "stopped": {"resume", "rerun", "abandon"}, "stopped-terminal": {"resume", "rerun", "abandon"},
		"failed": {"resume", "rerun", "abandon"}, "failed-terminal": {"resume", "rerun", "abandon"},
		"completed": {"rerun", "delete"}, "abandoned": {"rerun", "delete"},
		"step-question": {"answer", "resume", "stop", "abandon"}, "step-finish": {"answer", "resume", "stop", "abandon"},
	}[state]
	if !slices.Equal(d.Result.Actions, wantActions) {
		t.Errorf("status-%s.json allows %v, want %v", state, d.Result.Actions, wantActions)
	}
	if len(d.Result.Allowed) != len(wantActions) {
		t.Errorf("status-%s.json: allowed %v; want one command for each of %v", state, d.Result.Allowed, wantActions)
	}
	for i, a := range d.Result.Allowed {
		if i >= len(wantActions) {
			break
		}
		argv := []string{wantActions[i], "run-" + state}
		if argv[0] == "approve" {
			// Bound to the manifest the gate shows (P24).
			argv = append(argv, "--sha256", gateSum)
		}
		if a.ID != wantActions[i] || !slices.Equal(a.Argv, argv) {
			t.Errorf("status-%s.json: allowed %+v, want %s on run-%s", state, a, wantActions[i], state)
		}
	}
	if !atInteractive(state) {
		return
	}
	// The run is at a step its workflow declares interactive, and shows it.
	if !slices.ContainsFunc(d.Result.Graph.Nodes, func(n graphNode) bool { return n.State == want && slices.Contains(n.Badges, badgeInteractive) }) {
		t.Errorf("status-%s.json has no %s node with the %s badge: %+v", state, want, badgeInteractive, d.Result.Graph.Nodes)
	}
	for _, n := range d.Result.Graph.Nodes {
		if len(n.Actions) > 0 {
			t.Errorf("status-%s.json offers %+v on node %s at an interactive step, where a resume from a node is refused", state, n.Actions, n.ID)
		}
	}
}

// The graph shows a step the state records as completed as done, or skipped
// when its log says so, with the run resuming after it, never a loop's pass
// past its budget, and the check and remediation loops against the pinned
// budgets their built-ins hold.
func TestGraphNodeStates(t *testing.T) {
	t.Parallel()
	file := filepath.Join("..", "..", "workflows", "develop-issue-v1.0.yaml")
	workflow, err := loader.LoadWorkflow(file, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pass := func(n int) *int { return &n }
	in := func(steps ...audit.PathStep) []audit.PathStep { return steps }
	step := func(id string) audit.PathStep { return audit.PathStep{ID: id, Iteration: -1} }
	inPass := func(n int, steps ...string) stepEnds { // in the check loop
		var ends stepEnds
		for _, id := range steps {
			ends = append(ends, stepEnd{path: in(audit.PathStep{ID: "checks", Iteration: n}, step(id))})
		}
		return ends
	}
	remediationChecks := func(cycle, n int, id string) stepEnd {
		return stepEnd{path: in(step("review"), audit.PathStep{ID: "remediation", Iteration: cycle}, audit.PathStep{ID: "checks", Iteration: n}, step(id))}
	}
	remediating := func(index int) *model.NestedStepState {
		return &model.NestedStepState{StepID: "review", Child: &model.NestedStepState{StepID: "remediation", Iteration: pass(index), Budget: pass(20), Child: &model.NestedStepState{StepID: "verify"}}}
	}
	remediationPass := func(want int) func(*testing.T, map[string]graphNode) {
		return func(t *testing.T, nodes map[string]graphNode) {
			if n := nodes["review/remediation"]; n.Iteration == nil || *n.Iteration != want || n.Budget == nil || *n.Budget != 2 {
				t.Errorf("remediation pass %v of %v; want %d of the pinned 2", n.Iteration, n.Budget, want)
			}
		}
	}
	for _, c := range []struct {
		name  string
		pos   *model.NestedStepState
		ends  stepEnds
		want  map[string]string // node -> state
		check func(t *testing.T, nodes map[string]graphNode)
	}{
		{name: "a completed step", pos: &model.NestedStepState{StepID: "implement", Completed: true},
			want: map[string]string{"implement": nodeDone, "checks": nodePending, "checks/run-checks": nodePending}},
		{name: "a completed loop", pos: &model.NestedStepState{StepID: "checks", Completed: true, Iteration: pass(6), Budget: pass(6)},
			ends: inPass(5, "run-checks", "repair-gate", "repair"),
			want: map[string]string{"checks": nodeDone, "checks/repair": nodeDone, "guard-after": nodePending},
			check: func(t *testing.T, nodes map[string]graphNode) {
				if n := nodes["checks"]; n.Iteration != nil || n.Repair != nil {
					t.Errorf("a completed loop shows pass %v and repairs %+v", n.Iteration, n.Repair)
				}
			}},
		{name: "a loop past its last pass", pos: &model.NestedStepState{StepID: "checks", Iteration: pass(6), Budget: pass(6), Child: &model.NestedStepState{StepID: "run-checks"}},
			want: map[string]string{"checks": runs.Stopped, "checks/run-checks": runs.Stopped},
			check: func(t *testing.T, nodes map[string]graphNode) {
				if n := nodes["checks"]; n.Iteration == nil || *n.Iteration != 6 || *n.Budget != 6 {
					t.Errorf("pass %v of %v; want 6 of 6", n.Iteration, n.Budget)
				}
			}},
		{name: "a completed step in a loop", pos: &model.NestedStepState{StepID: "checks", Iteration: pass(0), Budget: pass(6), Child: &model.NestedStepState{StepID: "run-checks", Completed: true}},
			want: map[string]string{"checks": runs.Stopped, "checks/run-checks": nodeDone, "checks/repair-gate": nodePending},
			check: func(t *testing.T, nodes map[string]graphNode) {
				if r := nodes["checks"].Repair; r == nil || *r != (nodeRepair{Attempts: 0, Budget: 3, Phase: model.RepairPhaseChecking}) {
					t.Errorf("repairs %+v; want 0 of the pinned 3, checking", r)
				}
			}},
		{name: "a check loop's second repair", pos: &model.NestedStepState{StepID: "checks", Iteration: pass(1), Budget: pass(6), Child: &model.NestedStepState{StepID: "repair"}},
			want: map[string]string{"checks": runs.Stopped, "checks/repair": runs.Stopped},
			check: func(t *testing.T, nodes map[string]graphNode) {
				if r := nodes["checks"].Repair; r == nil || *r != (nodeRepair{Attempts: 2, Budget: 3, Phase: model.RepairPhaseRepairing}) {
					t.Errorf("repairs %+v; want 2 of the pinned 3, repairing", r)
				}
			}},
		{name: "a remediation cycle", pos: remediating(0), check: remediationPass(1),
			want: map[string]string{"review/remediation": runs.Stopped, "review/remediation/remediate": nodeDone, "review/remediation/verify": runs.Stopped}},
		{name: "a remediation past its last cycle", pos: remediating(2), check: remediationPass(2),
			want: map[string]string{"review/remediation": runs.Stopped}},
		{name: "a skipped loop", pos: &model.NestedStepState{StepID: "review", Child: &model.NestedStepState{StepID: "remediation", Completed: true}},
			ends: stepEnds{{path: in(step("review"), step("select"))}, {path: in(step("review"), step("remediation")), skipped: true}},
			want: map[string]string{"review": runs.Stopped, "review/select": nodeDone, "review/remediation": nodeSkipped,
				"review/remediation/remediate": nodeSkipped, "review/remediation/checks/repair": nodeSkipped, "readiness": nodePending}},
		{name: "a loop skipped before a rewind", pos: &model.NestedStepState{StepID: "readiness"},
			ends: stepEnds{{path: in(step("review"), step("remediation")), skipped: true},
				{path: in(step("review"), audit.PathStep{ID: "remediation", Iteration: 0}, step("next"))}, {path: in(step("review"), step("remediation"))}},
			want: map[string]string{"review/remediation": nodeDone, "review/remediation/remediate": nodeDone}},
		{name: "checks that pass the first time", pos: &model.NestedStepState{StepID: "guard-after"},
			ends: inPass(0, "run-checks", "repair-gate"),
			want: map[string]string{"checks": nodeDone, "checks/run-checks": nodeDone, "checks/repair-gate": nodeDone, "checks/repair": nodeSkipped}},
		{name: "checks that pass after a repair", pos: &model.NestedStepState{StepID: "guard-after"},
			ends: slices.Concat(inPass(0, "run-checks", "repair-gate", "repair"), inPass(1, "run-checks", "repair-gate")),
			want: map[string]string{"checks/repair-gate": nodeDone, "checks/repair": nodeSkipped}},
		{name: "a loop started over", pos: &model.NestedStepState{StepID: "guard-after"},
			ends: slices.Concat(inPass(0, "run-checks", "repair-gate", "repair"), inPass(1, "run-checks", "repair-gate", "repair"), inPass(0, "run-checks", "repair-gate")),
			want: map[string]string{"checks/repair-gate": nodeDone, "checks/repair": nodeSkipped}},
		{name: "a loop in a loop's final pass", pos: &model.NestedStepState{StepID: "readiness"},
			ends: stepEnds{remediationChecks(0, 0, "repair"), remediationChecks(0, 1, "repair-gate"), remediationChecks(1, 0, "repair-gate"),
				{path: in(step("review"), audit.PathStep{ID: "remediation", Iteration: 1}, step("next"))}},
			want: map[string]string{"review/remediation/next": nodeDone, "review/remediation/checks": nodeDone,
				"review/remediation/checks/repair-gate": nodeDone, "review/remediation/checks/repair": nodeSkipped}},
		{name: "a loop that ran no pass", pos: &model.NestedStepState{StepID: "guard-after"},
			ends: stepEnds{{path: in(step("checks"))}},
			want: map[string]string{"checks": nodeDone, "checks/run-checks": nodeSkipped}},
		{name: "a step skipped in another pass", pos: &model.NestedStepState{StepID: "checks", Iteration: pass(1), Budget: pass(6), Child: &model.NestedStepState{StepID: "repair-gate"}},
			ends: stepEnds{{path: in(audit.PathStep{ID: "checks", Iteration: 1}, step("run-checks"))}, {path: in(audit.PathStep{ID: "checks", Iteration: 2}, step("run-checks")), skipped: true}},
			want: map[string]string{"checks/run-checks": nodeDone, "checks/repair-gate": runs.Stopped}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var g runGraph
			b := graphBuilder{status: runs.Stopped, graph: &g, pins: profile.Pins{Budgets: map[string]int{"check_repair": 3, "remediation": 2}}, ends: c.ends}
			if err := b.scope(workflow.Steps, file, nil, c.pos, active); err != nil {
				t.Fatal(err)
			}
			nodes := map[string]graphNode{}
			for _, n := range g.Nodes {
				nodes[n.ID] = n
			}
			for id, want := range c.want {
				if got := nodes[id].State; got != want {
					t.Errorf("%s is %q, want %q", id, got, want)
				}
			}
			if c.check != nil {
				c.check(t, nodes)
			}
		})
	}
}

// A design's plan reviews show against the pinned research budget, and at
// least one review (J2.7, P17).
func TestGraphPlanReviewBudget(t *testing.T) {
	t.Parallel()
	file := filepath.Join("..", "..", "workflows", "standard-design-v1.0.yaml")
	workflow, err := loader.LoadWorkflow(file, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ research, index, review, budget int }{{2, 1, 2, 2}, {0, 0, 1, 1}} {
		pass := c.index
		pos := &model.NestedStepState{StepID: "plans", Iteration: &pass, Child: &model.NestedStepState{StepID: "plan"}}
		var g runGraph
		b := graphBuilder{status: runs.Stopped, graph: &g, pins: profile.Pins{Budgets: map[string]int{"research": c.research}}}
		if err := b.scope(workflow.Steps, file, nil, pos, active); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(g.Nodes, func(n graphNode) bool { return n.ID == "plans" })
		if i < 0 {
			t.Fatal("the graph has no plans node")
		}
		if n := g.Nodes[i]; n.Budget == nil || *n.Budget != c.budget || n.Iteration == nil || *n.Iteration != c.review {
			t.Errorf("with a research budget of %d, the plan reviews show review %v of %v; want %d of %d", c.research, n.Iteration, n.Budget, c.review, c.budget)
		}
	}
}

// TestRerunFromOnceStopped: in a running run, a read-only step it has
// reached says it can be re-run once the run stops, and one it hasn't
// reached gives the engine's refusal, which stopping wouldn't change (J5.4).
func TestRerunFromOnceStopped(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	// The failed run, past the review's review and challenge, running again.
	dir, err := runs.Find(filepath.Join(w.vars["HOME"], ".prodcaptain"), w.ids["failed"])
	if err != nil {
		t.Fatal(err)
	}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status = model.StatusRunning }); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if _, err := lock.WriteString("4242\n"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	info, state, err := runs.Observe(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Status != runs.Running || slices.Contains(info.Actions, runs.ActionResume) {
		t.Fatalf("status %s, actions %v; want a running run that can't resume", info.Status, info.Actions)
	}
	a := &app{out: io.Discard, errOut: io.Discard, env: w.env(w.repo)}
	view, err := a.showRun(info, dir)
	if err != nil {
		t.Fatal(err)
	}
	g, err := a.graphView(view, dir, state, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"review/review":             "A step can be re-run from here once the run stops.",
		"review/challenge":          "A step can be re-run from here once the run stops.",
		"review/remediation/verify": "The run can't be rewound to that node: the run has not reached review/remediation.",
	}
	for _, n := range g.Graph.Nodes {
		reason, ok := want[n.ID]
		if !ok {
			continue
		}
		delete(want, n.ID)
		if len(n.Actions) != 0 || n.Unavailable[actionResumeFrom] != reason {
			t.Errorf("%s: actions %v, reason %q; want no action and %q", n.ID, n.Actions, n.Unavailable[actionResumeFrom], reason)
		}
	}
	if len(want) != 0 {
		t.Errorf("no node %v in the graph", slices.Collect(maps.Keys(want)))
	}
}

// The nodes a graph offers to run again come from the observation that gave
// its status and node states: a resume that moves the run on meanwhile, even
// to its end, changes none of them, and trying one node changes no other. The
// line a crash cut short, which that resume cuts off to write its own events
// in its place, leaves room for none of them.
func TestGraphFromOneObservation(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	dir, err := runs.Find(filepath.Join(w.vars["HOME"], ".prodcaptain"), w.ids["failed"])
	if err != nil {
		t.Fatal(err)
	}
	logEnd(t, dir, nil, "claim", exec.OutcomeSuccess)
	cut, err := os.OpenFile(filepath.Join(dir, audit.EventsFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cut.WriteString(`{"seq":2,"type":"step_end","data":{"output":"` + strings.Repeat("x", 1000)); err != nil {
		t.Fatal(err)
	}
	if err := cut.Close(); err != nil {
		t.Fatal(err)
	}
	info, state, err := runs.Observe(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{out: io.Discard, errOut: io.Discard, env: w.env(w.repo)}
	graph := func() string {
		t.Helper()
		view, err := a.showRun(info, dir)
		if err != nil {
			t.Fatal(err)
		}
		g, err := a.graphView(view, dir, state, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	want := graph()
	for _, node := range []string{"review/review", "review/challenge"} {
		if !strings.Contains(want, `"--from","`+node+`"`) {
			t.Fatalf("the failed run's graph offers no resume --from %s: %s", node, want)
		}
	}

	moved := state
	moved.CurrentStep = model.CurrentStep{Nested: atImplement()}
	if err := stateio.WriteState(&moved, dir); err != nil {
		t.Fatal(err)
	}
	logEnd(t, dir, nil, "claim", exec.OutcomeSkipped)
	log, err := audit.NewLogger(filepath.Join(dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	log.Emit(audit.Event{Type: audit.EventRunEnd, Data: map[string]any{"outcome": "success"}})
	log.Close()
	if got := graph(); got != want {
		t.Errorf("the graph of one observation changed with the run:\n%s\nwant\n%s", got, want)
	}
}

// A journey builder's graph comes from the observation that gave its
// question: an answer applied after the observation began, which writes the
// run's state and its graph, is observed again, so a snapshot never shows a
// question beside the graph of a later answer (J9.3).
func TestJourneyGraphFromOneObservation(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	dir := w.journeysDir
	reads := 0
	var jg *journeys.Graph
	info, state, err := runs.ObserveWith(dir, func() error {
		reads++
		if reads == 1 {
			// The operator's answer to question 1 is applied between the
			// observation and this read: question 2, and its graph.
			setJourneyState(t, 2, dir, w.journeys)
		}
		var err error
		jg, err = journeyGraph(dir)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &app{out: io.Discard, errOut: io.Discard, env: w.env(w.repo)}
	view, err := a.showRun(info, dir)
	if err != nil {
		t.Fatal(err)
	}
	g, err := a.graphView(view, dir, state, jg)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := g.Park.Data.(map[string]any)
	if g.Park == nil || fmt.Sprint(data["n"]) != "2" || g.Journeys == nil || len(g.Journeys.Nodes) != 1 {
		t.Fatalf("question %v beside a graph of %v; want question 2 beside its graph, of the persona P1 (reads: %d)", data["n"], g.Journeys, reads)
	}
}

// A step the engine skips shows as skipped, with every step inside it,
// wherever its skip_if is: at the top level, in a group, in a sub-workflow
// and in a loop, whose last pass counts. So does a step that ran in an earlier
// pass, when a break_if ended the last one before it. The steps that ran show
// done.
func TestGraphSkippedSteps(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain"), "PATH": "/usr/bin:/bin"}
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"]) // run start asks no vendor
	content := fstest.MapFS{
		"workflows/flow-v1.0.yaml": {Data: []byte(`name: flow
params:
  - name: go
steps:
  - {id: ran, command: "true"}
  - {id: top, command: "true", skip_if: "{{go}} == no"}
  - id: group
    steps:
      - {id: ran, command: "true"}
      - {id: member, command: "true", skip_if: "{{go}} == no"}
  - {id: sub, workflow: sub-v1.0.yaml, params: {go: "{{go}}"}}
  - id: whole
    skip_if: "{{go}} == no"
    loop: {max: 2}
    steps:
      - {id: inside, command: "true"}
  - id: loop
    loop: {max: 2, as_index: index}
    steps:
      - {id: first, command: "true", skip_if: "{{index}} != 0"}
      - {id: second, command: "true", skip_if: "{{index}} == 0"}
      - {id: last, command: "echo {{index}}", capture: at, break_if: "{{at}} == 1"}
      - {id: bypassed, command: "true"}
`)},
		"workflows/sub-v1.0.yaml": {Data: []byte(`name: sub
hidden: true
params:
  - name: go
steps:
  - {id: ran, command: "true"}
  - {id: child, command: "true", skip_if: "{{go}} == no"}
`)},
	}
	call := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append(args, "--json"), &stdout, &stderr, env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: repo, content: content})
		if code != 0 {
			t.Fatalf("%v: exit %d, %s\n%s", args, code, stdout.String(), stderr.String())
		}
		return stdout.String()
	}
	call("profile", "import", filepath.Join(home, "earlier.json"))
	var started runDoc
	if err := json.Unmarshal([]byte(call("run", "flow", "go=no", "--foreground")), &started); err != nil {
		t.Fatal(err)
	}
	var v graphView
	if err := json.Unmarshal(decode(t, call("status", started.RunID, "--graph")).Result, &v); err != nil {
		t.Fatal(err)
	}
	if v.Status != runs.Completed {
		t.Fatalf("the run is %s, want it completed", v.Status)
	}
	got := map[string]string{}
	for _, n := range v.Graph.Nodes {
		got[n.ID] = n.State
	}
	want := map[string]string{
		"ran": nodeDone, "top": nodeSkipped,
		"group": nodeDone, "group/ran": nodeDone, "group/member": nodeSkipped,
		"sub": nodeDone, "sub/ran": nodeDone, "sub/child": nodeSkipped,
		"whole": nodeSkipped, "whole/inside": nodeSkipped,
		"loop": nodeDone, "loop/first": nodeSkipped, "loop/second": nodeDone, "loop/last": nodeDone, "loop/bypassed": nodeSkipped,
	}
	if !maps.Equal(got, want) {
		t.Errorf("node states %v, want %v", got, want)
	}
	// Only the steps the run took are numbered, from 1 and in order: a
	// skipped step, such as one in a branch it didn't take, and a box have
	// none.
	numbers := map[string]int{}
	for _, n := range v.Graph.Nodes {
		if n.Number != 0 {
			numbers[n.ID] = n.Number
		}
	}
	wantNumbers := map[string]int{"ran": 1, "group/ran": 2, "sub/ran": 3, "loop/second": 4, "loop/last": 5}
	if !maps.Equal(numbers, wantNumbers) {
		t.Errorf("step numbers %v, want %v", numbers, wantNumbers)
	}
}
