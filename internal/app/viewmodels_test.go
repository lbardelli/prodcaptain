package app

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"prodcaptain"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

var update = flag.Bool("update", false, "rewrite the recorded view models in testdata/viewmodels")

// viewModels is where the recorded view models are kept, for the webview's
// tests to read: each file is one command's JSON envelope, as the extension
// receives it.
const viewModels = "../../testdata/viewmodels"

// runStates are the states a run's graph is recorded in: every status J5.1
// names, each park kind, and a stopped and a failed run at an interactive
// step, whose actions differ.
var runStates = []string{
	"running", "interrupted", "approval", "form", "terminal", "blocked", "quota",
	"stopped", "stopped-terminal", "failed", "failed-terminal", "completed", "abandoned",
}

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
	content fs.FS
	ids     map[string]string // state -> run ID
	paths   map[string]string // a folder of the test -> its placeholder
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
	// ProdCaptain's shipped workflows, the only content the graphs read.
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
		"codex":  "#!/bin/sh\ncase \"$*\" in *\"login status\"*) echo 'Logged in using ChatGPT'; exit 0;; esac\necho 'codex-cli 0.177.4'\n",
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
	w.repo = gitRepo(t, map[string]string{"go.mod": "module sample\n", "docs/journeys.md": journeysDoc})
	w.note(t, bin, "/fixture/bin")
	w.note(t, home, "/fixture/home")
	w.note(t, w.repo, "/fixture/sample")

	profileFile := filepath.Join(t.TempDir(), "sample.json")
	writeFiles(t, filepath.Dir(profileFile), map[string]string{"sample.json": `{"id": "sample", "worktree": "` + w.repo + `", "lifecycle": "active",
		"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "agent_runner_profile": "default",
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
		dir, r, err := runs.Create(spec)
		if err != nil {
			t.Fatal(err)
		}
		w.ids[name] = r.ID
		w.setState(t, name, dir, r)
	}
	return w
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
		pos, park = atSelect(), &model.Park{Kind: model.ParkApproval, Step: "review/select", Reason: "the contracts wait for the operator's approval", Next: "prodcaptain resume " + r.ID}
	case "form":
		park = &model.Park{Kind: model.ParkForm, Step: "implement", Reason: "the step asks a question", Next: "prodcaptain resume " + r.ID}
	case "terminal":
		park = &model.Park{Kind: model.ParkTerminal, Step: "implement", Reason: "the step is interactive"}
	case "blocked":
		park = &model.Park{Kind: model.ParkBlocked, Step: "implement", Reason: "the implementer is blocked: the issue's contract changed", Next: "prodcaptain resume " + r.ID}
	case "quota":
		park = &model.Park{Kind: model.ParkQuota, Step: "implement", Reason: "claude account 1 is out of quota until 2026-01-01 12:00", Next: "prodcaptain resume " + r.ID}
	case "stopped":
		pos, status, reason = atSelect(), model.StatusStopped, "stopped by the operator"
	case "stopped-terminal":
		status, reason = model.StatusStopped, "stopped by the operator"
		park = &model.Park{Kind: model.ParkTerminal, Step: "implement", Reason: "the step is interactive"}
	case "failed":
		pos, status = atSelect(), model.StatusFailed
	case "failed-terminal":
		status = model.StatusFailed
		park = &model.Park{Kind: model.ParkTerminal, Step: "implement", Reason: "the step is interactive"}
	case "completed":
		completed, status = true, model.StatusCompleted
	case "abandoned":
		pos, status = atSelect(), model.StatusAbandoned
	}
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: "develop-issue", CurrentStep: model.CurrentStep{Nested: pos}, Params: r.Params, Completed: completed}
	if name == "failed" || name == "failed-terminal" {
		state.FailureReason = "the review cycle's budget is spent with accepted findings open"
	}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) {
		l.Status, l.Park, l.StatusReason = status, park, reason
	})
	if err != nil {
		t.Fatal(err)
	}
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
`

var (
	createdAt  = regexp.MustCompile(`"(created_at|checked_at|at)":"[^"]*"`)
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
	record("runs", w.repo, "runs")
	record("home", w.repo, "home")
	record("config", w.repo, "config", "get")
	record("doctor", w.repo, "doctor")
	record("account-login", w.repo, "account", "login", "claude", "1")

	// Until attach exists (#45), resume refuses a run at an interactive step;
	// once it does, it answers with the terminal that resumes it attached.
	if out := w.call(t, w.repo, "resume", w.ids["terminal"]); !strings.Contains(out, `"kind":"`+KindInvalidInput+`"`) || !strings.Contains(out, "interactive step") {
		t.Errorf("resume at an interactive step = %s; want it refused while attach isn't built", out)
	}
	attachReady = true
	record("resume-terminal", w.repo, "resume", w.ids["terminal"])
	attachReady = false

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
	delete(w.vars, "PRODCAPTAIN_GH")
	// Each picker reads exactly its endpoint's open items, every page in one
	// paginated call, with no other argument.
	// Each argument is compared on its own, so one that merged two, or an
	// extra one, fails.
	calls := gh.Calls(t)
	var wantCalls [][]string
	for _, kind := range []string{"issues", "pulls", "milestones"} {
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
		for _, argv := range actionArgvs(d.Result) {
			total++
			if !isCommand(argv) {
				t.Errorf("%s: the action %v names no CLI command", filepath.Base(f), argv)
			}
		}
	}
	if total == 0 {
		t.Fatal("the recorded view models allow no action")
	}
}

// actionArgvs finds every action in a view model: each argv of an object in
// an actions or allowed list.
func actionArgvs(v any) [][]string {
	var out [][]string
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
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
	if !slices.Contains(commands["account"], "login") {
		t.Error("account login is not in the table")
	}
}

// In a checkout no profile names, Home shows no project, the fix that makes
// one, and every workflow without its run action.
func TestHomeWithoutProfile(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	vars := map[string]string{"HOME": t.TempDir()}
	code, stdout, _ := invoke(t, "darwin", "arm64", vars, repo, "home", "--json")
	d := decode(t, stdout)
	var v homeView
	if err := json.Unmarshal(d.Result, &v); code != 0 || err != nil {
		t.Fatalf("home: exit %d, %s (%v)", code, stdout, err)
	}
	if v.Project != nil || v.Setup == nil || v.Setup.Fix != "prodcaptain profile import <oldfactory-profile.json>" || len(v.Workflows) == 0 {
		t.Fatalf("home = %s; want no project, the import fix, and the workflows", stdout)
	}
	for _, w := range v.Workflows {
		if w.Ready || len(w.Actions) != 0 {
			t.Errorf("workflow %s is offered without a project: %+v", w.Name, w)
		}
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
// envelope whose run shows that state's status, with its graph, and which
// offers no resume, not even from a node, at an interactive step (J5.1).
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
	want, _, interactive := strings.Cut(state, "-terminal")
	interactive = interactive || state == "terminal"
	if d.V != Version || d.Error != nil || d.Result == nil || d.Result.Status != want || len(d.Result.Graph.Nodes) == 0 || len(d.Result.Graph.Edges) == 0 {
		t.Errorf("status-%s.json is not a graph of a %s run: %+v", state, want, d)
		return
	}
	// The actions J5.1 gives each status (the user guide's status table),
	// each allowed as that command on this run.
	wantActions := map[string][]string{
		"running": {"stop"}, "interrupted": {"resume", "stop", "abandon"},
		"approval": {"resume", "stop", "abandon"}, "form": {"resume", "stop", "abandon"},
		"blocked": {"resume", "stop", "abandon"}, "quota": {"resume", "stop", "abandon"},
		"terminal": {"stop", "abandon"}, "stopped": {"resume", "rerun", "abandon"}, "stopped-terminal": {"rerun", "abandon"},
		"failed": {"resume", "rerun", "abandon"}, "failed-terminal": {"rerun", "abandon"},
		"completed": {"rerun"}, "abandoned": {"rerun"},
	}[state]
	if !slices.Equal(d.Result.Actions, wantActions) {
		t.Errorf("status-%s.json allows %v, want %v", state, d.Result.Actions, wantActions)
	}
	if len(d.Result.Allowed) != len(wantActions) {
		t.Errorf("status-%s.json: allowed %v; want one command for each of %v", state, d.Result.Allowed, wantActions)
	}
	for i, a := range d.Result.Allowed {
		if i < len(wantActions) && (a.ID != wantActions[i] || !slices.Equal(a.Argv, []string{wantActions[i], "run-" + state})) {
			t.Errorf("status-%s.json: allowed %+v, want %s on run-%s", state, a, wantActions[i], state)
		}
	}
	if !interactive {
		return
	}
	offered := slices.Contains(d.Result.Actions, runs.ActionResume)
	for _, n := range d.Result.Graph.Nodes {
		offered = offered || len(n.Actions) > 0
	}
	if offered {
		t.Errorf("status-%s.json offers resume at an interactive step, which resume can't drive", state)
	}
}

// The graph shows a step the state records as completed as done, with the
// run resuming after it, never a loop's pass past its budget, and a check
// loop's repairs against the pinned budgets.check_repair.
func TestGraphNodeStates(t *testing.T) {
	t.Parallel()
	file := filepath.Join("..", "..", "workflows", "develop-issue-v1.0.yaml")
	workflow, err := loader.LoadWorkflow(file, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pass := func(n int) *int { return &n }
	for _, c := range []struct {
		name  string
		pos   *model.NestedStepState
		want  map[string]string // node -> state
		check func(t *testing.T, nodes map[string]graphNode)
	}{
		{name: "a completed step", pos: &model.NestedStepState{StepID: "implement", Completed: true},
			want: map[string]string{"implement": nodeDone, "checks": nodePending, "checks/run-checks": nodePending}},
		{name: "a completed loop", pos: &model.NestedStepState{StepID: "checks", Completed: true, Iteration: pass(6), Budget: pass(6)},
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
	} {
		t.Run(c.name, func(t *testing.T) {
			var g runGraph
			b := graphBuilder{status: runs.Stopped, graph: &g, checkRepair: 3}
			if err := b.scope(workflow.Steps, file, "", c.pos, active); err != nil {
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
