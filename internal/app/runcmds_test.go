package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain/internal/factory/sandbox"
)

// runDoc is the envelope of a run command as a caller reads it.
type runDoc struct {
	RunID  string `json:"run_id"`
	Result struct {
		RunID    string            `json:"run_id"`
		Parent   string            `json:"parent"`
		Status   string            `json:"status"`
		Actions  []string          `json:"actions"`
		Snapshot map[string]string `json:"snapshot"`
		Pins     struct {
			Roles map[string]struct {
				Provider string `json:"provider"`
			} `json:"roles"`
		} `json:"pins"`
	} `json:"result"`
	Error *Error `json:"error"`
}

// The run commands work from a project's checkout, answer in the envelope
// with the run's ID, and refuse what a run's status doesn't allow with the
// command that resolves it.
func TestRunCommands(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	out := filepath.Join(t.TempDir(), "out")
	writeFiles(t, home, map[string]string{"oldfactory.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default", "roles": {"reviewer": {"effort": "high"}},
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain")}
	content := fstest.MapFS{
		"workflows/flow-v1.0.yaml": {Data: []byte("name: flow\nparams:\n  - name: out\nsteps:\n  - id: write\n    command: \"echo ran >> {{out}}\"\n")},
		"schemas/sample.json":      {Data: []byte("{}\n")},
	}
	call := func(dir string, args ...string) (int, runDoc) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append(args, "--json"), &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: dir, content: content,
		})
		var d runDoc
		if err := json.Unmarshal(stdout.Bytes(), &d); err != nil || strings.Count(stdout.String(), "\n") != 1 {
			t.Fatalf("%v: stdout is not one JSON document (%v): %q\nstderr: %s", args, err, stdout.String(), stderr.String())
		}
		return code, d
	}
	wantError := func(d runDoc, kind, next string) {
		t.Helper()
		if d.Error == nil || d.Error.Kind != kind || d.Error.Next != next {
			t.Errorf("error = %+v, want kind %s and next %q", d.Error, kind, next)
		}
	}

	if code, d := call(home, "profile", "import", "oldfactory.json"); code != 0 {
		t.Fatalf("profile import: %+v", d.Error)
	}
	_, d := call(repo, "run", "nosuch")
	if d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, "this build has: flow") {
		t.Errorf("run of an unknown workflow: %+v", d.Error)
	}
	// A missing input is refused before any run is created (the list below
	// has only the two runs that started).
	_, d = call(repo, "run", "flow")
	if d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, "missing required parameter: out") || d.RunID != "" {
		t.Errorf("run without its required parameter: %+v (run %q), want an input error and no run", d.Error, d.RunID)
	}
	// So is a setting no driver accepts, until it is corrected.
	if code, d := call(home, "config", "set", "roles.implementer.effort", "extreme"); code != 0 {
		t.Fatalf("config set: %+v", d.Error)
	}
	_, d = call(repo, "run", "flow", "out="+out)
	if d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, `role "implementer": invalid effort "extreme"`) || d.RunID != "" {
		t.Errorf("run with an invalid effort: %+v (run %q), want an input error and no run", d.Error, d.RunID)
	}
	if code, d := call(home, "config", "set", "roles.implementer.effort", "high"); code != 0 {
		t.Fatalf("config set: %+v", d.Error)
	}

	code, d := call(repo, "run", "flow", "out="+out, "--foreground")
	if code != 0 || d.RunID == "" || d.Result.RunID != d.RunID || d.Result.Status != "completed" {
		t.Fatalf("run --foreground = %d, %+v", code, d)
	}
	id := d.RunID
	if data, _ := os.ReadFile(out); string(data) != "ran\n" {
		t.Errorf("the run wrote %q", data)
	}

	_, d = call(home, "status", id)
	if d.Result.Status != "completed" || d.Result.Snapshot["workflows/flow-v1.0.yaml"] == "" || d.Result.Pins.Roles["reviewer"].Provider != "codex" {
		t.Errorf("status = %+v, want completed with its snapshot manifest and pins", d.Result)
	}
	_, d = call(home, "resume", id)
	wantError(d, KindRunCompleted, "prodcaptain rerun "+id)
	_, d = call(home, "abandon", id)
	wantError(d, KindRunCompleted, "prodcaptain rerun "+id)
	_, d = call(home, "status", "nope")
	wantError(d, KindRunNotFound, "prodcaptain runs")
	_, d = call(home, "stop", "../"+id)
	wantError(d, KindRunNotFound, "prodcaptain runs")
	_, d = call(home, "status", id, "--wait")
	if d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("status --wait: %+v, want it refused", d.Error)
	}

	code, d = call(home, "rerun", id, "--foreground")
	if code != 0 || d.RunID == id || d.Result.Parent != id || d.Result.Status != "completed" {
		t.Fatalf("rerun = %d, %+v; want a new completed run whose parent is %s", code, d, id)
	}
	if data, _ := os.ReadFile(out); string(data) != "ran\nran\n" {
		t.Errorf("the runs wrote %q", data)
	}

	var stdout bytes.Buffer
	if code := run([]string{"runs", "--json"}, &stdout, &bytes.Buffer{}, env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: home}); code != 0 {
		t.Fatalf("runs: %s", stdout.String())
	}
	var list struct {
		Result []struct {
			RunID string `json:"run_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &list); err != nil || len(list.Result) != 2 {
		t.Fatalf("runs = %s, want both runs", stdout.String())
	}
}

// prodcaptain run and rerun run the workflow's prerequisites from doctor's
// registry before the run has a folder. A problem refuses the start with its
// fix and no step runs; a warning is shown and refuses nothing; an unknown or
// run-only check ID refuses the workflow, naming the ID.
func TestRunPrerequisites(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// A checkout of ProdCaptain's source, so the leak check scans it.
	repo := gitRepo(t, map[string]string{"a.txt": "a\n", "go.mod": "module prodcaptain\n"})
	out := filepath.Join(t.TempDir(), "out")
	bin := t.TempDir() // the only PATH the checks see: no codex, no node
	profileAt := func(worktree string) string {
		return `{"id": "sample", "worktree": "` + worktree + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`
	}
	writeFiles(t, home, map[string]string{"prodcaptain/leak-terms.txt": "leakyterm\n", "oldfactory.json": profileAt(repo)})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain"), "PATH": bin}
	flow := func(name, prerequisites string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("name: " + name + "\nprerequisites: " + prerequisites +
			"\nparams:\n  - name: out\nsteps:\n  - id: write\n    command: \"echo " + name + " >> {{out}}\"\n")}
	}
	content := fstest.MapFS{
		// A problem until codex is installed; node is missing, a warning.
		"workflows/needs-v1.0.yaml":   flow("needs", "[tool.codex, tool.node]"),
		"workflows/warns-v1.0.yaml":   flow("warns", "[tool.node]"),
		"workflows/unknown-v1.0.yaml": flow("unknown", "[tool.node, no.such]"),
		"workflows/runonly-v1.0.yaml": flow("runonly", "[worktree.clean]"),
		"workflows/text-v1.0.yaml":    flow("text", `"tool.node"`),
		"workflows/nulls-v1.0.yaml":   flow("nulls", "null"),
		"workflows/blank-v1.0.yaml":   flow("blank", "[tool.node, ~]"),
		"workflows/leaks-v1.0.yaml":   flow("leaks", "[leak_check, tool.node]"),
	}
	call := func(dir string, args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: dir, content: content,
			sandboxSelfTest: func(context.Context) ([]sandbox.Boundary, error) {
				return []sandbox.Boundary{{Name: "network", Held: true}}, nil
			},
		})
		return code, stdout.String(), stderr.String()
	}
	// warnings are the check IDs of a started run's prerequisite warnings.
	warnings := func(stdout string) []string {
		t.Helper()
		var d struct {
			Result struct {
				Warnings []struct {
					ID, Status string
				} `json:"prerequisite_warnings"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdout), &d); err != nil {
			t.Fatalf("%v: %s", err, stdout)
		}
		var ids []string
		for _, w := range d.Result.Warnings {
			if w.Status != "warning" {
				t.Errorf("prerequisite warning %s has status %s", w.ID, w.Status)
			}
			ids = append(ids, w.ID)
		}
		return ids
	}
	type report struct {
		Checks   []json.RawMessage `json:"checks"`
		Problems int               `json:"problems"`
	}
	// result is the check's result in a report, as JSON.
	result := func(rep report, id string) string {
		t.Helper()
		for _, c := range rep.Checks {
			var r struct{ ID string }
			if err := json.Unmarshal(c, &r); err != nil {
				t.Fatal(err)
			}
			if r.ID == id {
				return string(c)
			}
		}
		t.Fatalf("no result for %s in %d checks", id, len(rep.Checks))
		return ""
	}
	runCount := func() int {
		t.Helper()
		_, stdout, _ := call(home, "runs", "--json")
		var list struct{ Result []json.RawMessage }
		if err := json.Unmarshal([]byte(stdout), &list); err != nil {
			t.Fatalf("runs: %v: %s", err, stdout)
		}
		return len(list.Result)
	}
	output := func() string {
		data, err := os.ReadFile(out)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(data)
	}

	if code, stdout, _ := call(home, "profile", "import", "oldfactory.json", "--json"); code != 0 {
		t.Fatalf("profile import: %s", stdout)
	}

	// Refused: the problem and its fix, the warning too, and no step or run.
	code, stdout, stderr := call(repo, "run", "needs", "out="+out)
	if code != 1 || !strings.Contains(stdout, "problem  tool.codex: codex not found on PATH, and ProdCaptain has no copy\n           fix: install Codex") ||
		!strings.Contains(stdout, "warning  tool.node: ") || !strings.Contains(stderr, "("+KindSetupProblem+")") {
		t.Errorf("run with codex missing: exit %d, stdout %q, stderr %q; want the problem with its fix, and the warning", code, stdout, stderr)
	}
	code, stdout, _ = call(repo, "run", "needs", "out="+out, "--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem || strings.Contains(stdout, `"run_id"`) {
		t.Fatalf("run --json with codex missing: exit %d, %s; want %s", code, stdout, KindSetupProblem)
	}
	var refused report
	if err := json.Unmarshal(d.Error.Detail, &refused); err != nil || refused.Problems != 1 {
		t.Fatalf("refusal detail %s (%v); want the report with 1 problem", d.Error.Detail, err)
	}
	if got := output(); got != "" || runCount() != 0 {
		t.Errorf("a refused start wrote %q and left %d runs; want no step run and no run", got, runCount())
	}

	// doctor gives run start's result for the same check IDs.
	_, stdout, _ = call(repo, "doctor", "--json")
	var doc report
	if err := json.Unmarshal(decode(t, stdout).Error.Detail, &doc); err != nil {
		t.Fatalf("doctor: %v: %s", err, stdout)
	}
	for _, id := range []string{"tool.codex", "tool.node"} {
		if got, want := result(refused, id), result(doc, id); got != want {
			t.Errorf("%s: run start %s; doctor %s", id, got, want)
		}
	}

	// A warning alone refuses nothing, and is shown.
	code, stdout, _ = call(repo, "run", "warns", "out="+out, "--foreground")
	if code != 0 || !strings.Contains(stdout, "warning  tool.node: ") || output() != "warns\n" {
		t.Errorf("run with a warning only: exit %d, stdout %q, wrote %q; want it to start and show the warning", code, stdout, output())
	}

	// Once the problem is fixed, the same workflow starts.
	writeFiles(t, bin, map[string]string{"codex": "#!/bin/sh\necho 'codex-cli 0.177.4'\n"})
	if err := os.Chmod(filepath.Join(bin, "codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = call(repo, "run", "needs", "out="+out, "--foreground", "--json")
	var started runDoc
	if err := json.Unmarshal([]byte(stdout), &started); err != nil || code != 0 || started.Result.Status != "completed" || output() != "warns\nneeds\n" {
		t.Fatalf("run with codex installed: exit %d, %s, wrote %q; want it completed", code, stdout, output())
	}
	// Under --json, the result carries the warning text output shows.
	if got := warnings(stdout); !slices.Equal(got, []string{"tool.node"}) {
		t.Errorf("run --json prerequisite warnings %q; want [tool.node]", got)
	}

	// rerun runs them again: with codex gone, it is refused and runs nothing.
	if err := os.Remove(filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = call(home, "rerun", started.RunID, "--foreground", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem || runCount() != 2 || output() != "warns\nneeds\n" {
		t.Errorf("rerun with codex missing: exit %d, %s, %d runs, wrote %q; want it refused with no new run", code, stdout, runCount(), output())
	}

	// reimport points the profile at another worktree, as the operator does:
	// delete it, then import it again.
	reimport := func(file string) {
		t.Helper()
		if err := os.Remove(filepath.Join(home, "prodcaptain", "projects", "sample.json")); err != nil {
			t.Fatal(err)
		}
		if code, stdout, _ := call(home, "profile", "import", file, "--json"); code != 0 {
			t.Fatalf("profile import %s: %s", file, stdout)
		}
	}

	// rerun checks the worktree it runs in, the old run's, wherever it is run
	// from and wherever the profile now points: a leak there refuses it, with
	// its fix, and once removed the rerun starts, with its warning in the
	// result.
	code, stdout, _ = call(repo, "run", "leaks", "out="+out, "--foreground", "--json")
	var leaks runDoc
	if err := json.Unmarshal([]byte(stdout), &leaks); err != nil || code != 0 || leaks.Result.Status != "completed" {
		t.Fatalf("run leaks with a clean checkout: exit %d, %s; want it completed", code, stdout)
	}
	moved := gitRepo(t, map[string]string{"a.txt": "a\n", "go.mod": "module prodcaptain\n"}) // clean
	writeFiles(t, home, map[string]string{"moved.json": profileAt(moved)})
	reimport("moved.json")
	writeFiles(t, repo, map[string]string{"cmd/leak.go": "// leakyterm\npackage cmd\n"})
	code, stdout, _ = call(home, "rerun", leaks.RunID, "--foreground", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem || !strings.Contains(string(d.Error.Detail), "leak_check") || !strings.Contains(string(d.Error.Detail), "remove or reword each term") {
		t.Errorf("rerun from outside a leaking checkout: exit %d, %s; want %s naming leak_check and its fix", code, stdout, KindSetupProblem)
	}
	if err := os.RemoveAll(filepath.Join(repo, "cmd")); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = call(home, "rerun", leaks.RunID, "--foreground", "--json")
	if err := json.Unmarshal([]byte(stdout), &started); err != nil || code != 0 || started.Result.Status != "completed" || started.Result.Parent != leaks.RunID {
		t.Fatalf("rerun once the leak is removed: exit %d, %s; want a completed rerun of %s", code, stdout, leaks.RunID)
	}
	if !strings.Contains(stdout, `"worktree":"`+repo+`"`) {
		t.Errorf("rerun: %s; want it in the old run's worktree %s", stdout, repo)
	}
	if got := warnings(stdout); !slices.Equal(got, []string{"tool.node"}) {
		t.Errorf("rerun --json prerequisite warnings %q; want [tool.node]", got)
	}
	reimport("oldfactory.json")
	if want := "warns\nneeds\nleaks\nleaks\n"; output() != want || runCount() != 4 {
		t.Fatalf("after the leaks runs: wrote %q, %d runs; want %q and 4 runs", output(), runCount(), want)
	}

	// A prerequisite that is no check, or only a run's check, or not a list,
	// or a null entry, refuses the workflow and names it.
	for name, want := range map[string]string{"unknown": `"no.such"`, "runonly": `"worktree.clean"`, "text": "prerequisites must be a list",
		"nulls": "prerequisites must be a list", "blank": "entry 2 is empty"} {
		_, stdout, _ := call(repo, "run", name, "out="+out, "--json")
		if d := decode(t, stdout); d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, want) || !strings.Contains(d.Error.Message, name) {
			t.Errorf("run %s: %s; want %s naming %s and the workflow", name, stdout, KindInvalidInput, want)
		}
	}
	if runCount() != 4 || output() != "warns\nneeds\nleaks\nleaks\n" {
		t.Errorf("refused workflows left %d runs and wrote %q", runCount(), output())
	}
}
