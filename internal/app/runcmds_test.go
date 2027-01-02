package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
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
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default", "roles": {"reviewer": {"effort": "high"}},
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain")}
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"]) // run start asks no vendor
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

	if code, d := call(home, "profile", "import", "earlier.json"); code != 0 {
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
	// So is a setting no driver accepts, until it is corrected. config set
	// refuses it (#272), so it comes from an edit of the file.
	if code, d := call(home, "config", "set", "roles.implementer.effort", "extreme"); code == 0 || d.Error == nil || !strings.Contains(d.Error.Message, `"extreme" is not an effort`) {
		t.Errorf("config set of an unknown effort: exit %d, %+v; want it refused", code, d.Error)
	}
	writeFiles(t, vars["PRODCAPTAIN_HOME"], map[string]string{"config.json": `{"roles": {"implementer": {"effort": "extreme"}}}`})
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

// J5.3: resume refuses a run whose snapshot names a built-in this binary
// doesn't register, naming the version that started it, with abandon as the
// command that resolves it; abandon then closes the run. That the refusal
// comes before the run starts is checked in internal/runs
// (TestResumeRefusesAnUnsupportedSnapshot, by the run folder).
func TestResumeUnsupportedSnapshot(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	out := filepath.Join(t.TempDir(), "out")
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain")}
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"]) // run start asks no vendor
	content := fstest.MapFS{
		"workflows/flow-v1.0.yaml": {Data: []byte("name: flow\nparams:\n  - name: out\nsteps:\n  - id: write\n    command: \"echo ran >> {{out}}\"\n  - id: gone\n    builtin: deliver.retired@9\n")},
		"schemas/sample.json":      {Data: []byte("{}\n")},
	}
	call := func(dir string, args ...string) (int, runDoc) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append(args, "--json"), &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: dir, content: content,
		})
		var d runDoc
		if err := json.Unmarshal(stdout.Bytes(), &d); err != nil {
			t.Fatalf("%v: stdout is not one JSON document (%v): %q\nstderr: %s", args, err, stdout.String(), stderr.String())
		}
		return code, d
	}
	if code, d := call(home, "profile", "import", "earlier.json"); code != 0 {
		t.Fatalf("profile import: %+v", d.Error)
	}
	// The release this binary would replace ran the run up to the built-in.
	_, d := call(repo, "run", "flow", "out="+out, "--foreground")
	id := d.RunID
	if id == "" || d.Result.Status != "failed" {
		t.Fatalf("run --foreground = %+v, want a run failed at the built-in", d)
	}

	code, d := call(home, "resume", id)
	if code == 0 || d.Error == nil || d.Error.Kind != KindInvalidInput || d.Error.Next != "prodcaptain abandon "+id ||
		!strings.Contains(d.Error.Message, "this run needs prodcaptain ≤ ") ||
		!strings.Contains(d.Error.Message, strings.TrimPrefix(binaryVersion(), "v")+"; finish it with that version or abandon it") {
		t.Errorf("resume = exit %d, %+v; want it refused with the version that started the run, and abandon next", code, d.Error)
	}
	if code, d := call(home, "abandon", id); code != 0 || d.Error != nil {
		t.Errorf("abandon = exit %d, %+v; want the run closed", code, d.Error)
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
	writeFiles(t, home, map[string]string{"prodcaptain/leak-terms.txt": "leakyterm\n", "earlier.json": profileAt(repo)})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain"), "PATH": bin}
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"]) // run start asks no vendor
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

	if code, stdout, _ := call(home, "profile", "import", "earlier.json", "--json"); code != 0 {
		t.Fatalf("profile import: %s", stdout)
	}

	// Refused: the problem and its fix, the warning too, and no step or run.
	code, stdout, stderr := call(repo, "run", "needs", "out="+out)
	if code != 1 || !strings.Contains(stdout, "problem  tool.codex: codex not found on PATH, and ProdCaptain has no copy\n           fix: prodcaptain install-cli codex") ||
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
	reimport("earlier.json")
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

// SEC-2: every run start, and Home, runs the newer-release check, even for a
// workflow that lists no prerequisites. A newer release is shown and refuses
// nothing, and the run records it in its events.jsonl, naming both versions;
// a vendor that can't be reached gives "couldn't check", and the run starts.
func TestRunStartNewerRelease(t *testing.T) {
	t.Parallel()
	pinClaude := agentcli.Pins["claude"].Version
	latest := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("99.0.1\n"))
	}))
	defer latest.Close()
	gh := ghtest.New(t)
	gh.On(t, "api --include repos/openai/codex/releases/latest", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "rust-v" + agentcli.Pins["codex"].Version + "\n"})
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	out := filepath.Join(t.TempDir(), "out")
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	// The gh stub needs mkdir and cat.
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain"), "PATH": "/usr/bin:/bin", ghx.EnvGH: gh.Path}
	content := fstest.MapFS{
		"workflows/flow-v1.0.yaml": {Data: []byte("name: flow\nparams:\n  - name: out\nsteps:\n  - id: write\n    command: \"echo ran >> {{out}}\"\n")},
	}
	call := func(args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: repo, content: content,
			claudeReleases: latest.URL, releasesHTTP: latest.Client(),
		})
		return code, stdout.String(), stderr.String()
	}
	// events are the warning events the run's events.jsonl records.
	events := func(stdout string) []map[string]any {
		t.Helper()
		var d struct {
			Result struct {
				Dir    string `json:"dir"`
				Status string `json:"status"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdout), &d); err != nil || d.Result.Status != "completed" {
			t.Fatalf("run: %s (%v); want it completed", stdout, err)
		}
		data, err := os.ReadFile(filepath.Join(d.Result.Dir, audit.EventsFile))
		if err != nil {
			t.Fatal(err)
		}
		var warnings []map[string]any
		for line := range strings.Lines(string(data)) {
			record, err := audit.ParseRecord([]byte(line))
			if err != nil {
				t.Fatal(err)
			}
			if record.Type == audit.EventWarning {
				warnings = append(warnings, record.Data)
			}
		}
		if !strings.Contains(string(data), `"type":"run_start"`) {
			t.Errorf("events.jsonl:\n%s\nwant the engine's events after the start's", data)
		}
		return warnings
	}
	if code, stdout, _ := call("profile", "import", filepath.Join(home, "earlier.json"), "--json"); code != 0 {
		t.Fatalf("profile import: %s", stdout)
	}

	// wantHome checks Home shows the check's warning and still offers the run.
	wantHome := func(message string) {
		t.Helper()
		code, stdout, _ := call("home", "--json")
		var v homeView
		if err := json.Unmarshal(decode(t, stdout).Result, &v); code != 0 || err != nil {
			t.Fatalf("home --json: exit %d, %s (%v)", code, stdout, err)
		}
		if v.NewerRelease.Status != doctor.StatusWarning || !strings.Contains(v.NewerRelease.Summary, message) {
			t.Errorf("Home's newer_release = %+v; want a warning with %q", v.NewerRelease, message)
		}
		// Besides flow, Home has only the Feature intake card, which this
		// content doesn't ship.
		i := slices.IndexFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == "flow" })
		if len(v.Workflows) != 2 || i < 0 || !v.Workflows[i].Ready || len(v.Workflows[i].Actions) != 1 {
			t.Errorf("Home's workflows = %+v; want flow ready to run", v.Workflows)
		}
		if code, stdout, _ = call("home"); code != 0 || !strings.Contains(stdout, "warning  cli.newer_release: ") || !strings.Contains(stdout, message) {
			t.Errorf("home: exit %d, %q; want the warning with %q", code, stdout, message)
		}
	}
	wantHome("newer release: claude 99.0.1 (pinned " + pinClaude + ")")

	code, stdout, _ := call("run", "flow", "out="+out, "--foreground")
	if code != 0 || !strings.Contains(stdout, "warning  cli.newer_release: newer release: claude 99.0.1 (pinned "+pinClaude+")") {
		t.Errorf("run with a newer Claude: exit %d, stdout %q; want it started, showing both versions", code, stdout)
	}
	code, stdout, _ = call("run", "flow", "out="+out, "--foreground", "--json")
	if code != 0 || !strings.Contains(stdout, `"prerequisite_warnings":[{"id":"cli.newer_release"`) {
		t.Fatalf("run --json with a newer Claude: exit %d, %s; want the warning in the result", code, stdout)
	}
	// hasFix reports whether a recorded warning carries a fix: a string, and
	// not an empty one.
	hasFix := func(event map[string]any) bool {
		fix, ok := event["fix"].(string)
		return ok && fix != ""
	}
	// wantNewer checks a run recorded the one newer-release warning, naming
	// both versions, with its fix.
	wantNewer := func(command, stdout string) {
		t.Helper()
		got := events(stdout)
		if len(got) != 1 || got[0]["check"] != doctor.NewerReleaseCheck || !strings.Contains(got[0]["message"].(string), "99.0.1") ||
			!strings.Contains(got[0]["message"].(string), pinClaude) || !hasFix(got[0]) {
			t.Errorf("%s recorded warnings %v; want one from %s naming 99.0.1 and %s, with its fix", command, got, doctor.NewerReleaseCheck, pinClaude)
		}
	}
	wantNewer("run", stdout)

	// rerun starts a new run, which records the warning too.
	var started runDoc
	if err := json.Unmarshal([]byte(stdout), &started); err != nil || started.RunID == "" {
		t.Fatalf("run --json: %s (%v); want its run ID", stdout, err)
	}
	code, stdout, _ = call("rerun", started.RunID, "--foreground", "--json")
	if code != 0 || !strings.Contains(stdout, `"prerequisite_warnings":[{"id":"cli.newer_release"`) {
		t.Fatalf("rerun --json with a newer Claude: exit %d, %s; want the warning in the result", code, stdout)
	}
	wantNewer("rerun", stdout)

	// Offline, with nothing recorded: couldn't check, and the run starts.
	latest.Close()
	if err := os.Remove(doctor.ReleasesFile(vars["PRODCAPTAIN_HOME"])); err != nil {
		t.Fatal(err)
	}
	vars["PATH"] = t.TempDir() // no gh either
	delete(vars, ghx.EnvGH)
	code, stdout, _ = call("run", "flow", "out="+out, "--foreground", "--json")
	if code != 0 {
		t.Fatalf("run offline: exit %d, %s; want it started", code, stdout)
	}
	got := events(stdout)
	if len(got) != 2 || !strings.HasPrefix(got[0]["message"].(string), "couldn't check for a newer claude") || !strings.HasPrefix(got[1]["message"].(string), "couldn't check for a newer codex") ||
		!hasFix(got[0]) || !hasFix(got[1]) {
		t.Errorf("recorded warnings offline %v; want couldn't check for each CLI, each with its fix", got)
	}
	if data, _ := os.ReadFile(out); string(data) != "ran\nran\nran\nran\n" {
		t.Errorf("the step wrote %q; want each of the 4 runs to run it", data)
	}
	wantHome("couldn't check claude")
}

// #93: run and rerun check each role's model before the run is created. A
// Codex role's model Codex doesn't offer, and a role given another
// provider's model, refuse the start with the fix, and no run exists; a model
// list that can't be read refuses nothing, and the run records that the
// model wasn't checked. Following the fix, the run starts.
func TestRunChecksRoleModels(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	out := filepath.Join(t.TempDir(), "out")
	bin := t.TempDir()
	// codex answers debug models with the list models, or fails with no list.
	codex := func(models string, exit string) {
		t.Helper()
		writeFiles(t, bin, map[string]string{"codex": "#!/bin/sh\ncase \"$*\" in *\"debug models\"*) printf '%s\\n' '" + models + "'; exit " + exit + ";; esac\necho 'codex-cli " + doctor.PinnedCodexVersion + "'\n"})
		if err := os.Chmod(filepath.Join(bin, "codex"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	codex(`{"models":[{"slug":"gpt-6.2-sol","visibility":"list"},{"slug":"gpt-6-luna","visibility":"list"}]}`, "0")
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain"), "PATH": bin}
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"])
	content := fstest.MapFS{"workflows/flow-v1.0.yaml": &fstest.MapFile{Data: []byte("name: flow\nparams:\n  - name: out\nsteps:\n  - id: write\n    command: \"echo ran >> {{out}}\"\n")}}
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
	runCount := func() int {
		t.Helper()
		_, stdout, _ := call(home, "runs", "--json")
		var list struct{ Result []json.RawMessage }
		if err := json.Unmarshal([]byte(stdout), &list); err != nil {
			t.Fatalf("runs: %v: %s", err, stdout)
		}
		return len(list.Result)
	}
	if code, stdout, _ := call(home, "profile", "import", "earlier.json", "--json"); code != 0 {
		t.Fatalf("profile import: %s", stdout)
	}

	// A model Codex doesn't offer: refused, with the models it offers and
	// the command that changes it, and no run.
	if code, stdout, _ := call(home, "config", "set", "roles.reviewer.model", "gpt-5.6-terra", "--json"); code != 0 {
		t.Fatalf("config set: %s", stdout)
	}
	code, stdout, stderr := call(repo, "run", "flow", "out="+out, "--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem || !strings.Contains(string(d.Error.Detail), "roles.reviewer.model gpt-5.6-terra, from your settings, is not a model Codex offers codex account 1; it offers gpt-6.2-sol, gpt-6-luna") ||
		!strings.Contains(string(d.Error.Detail), "prodcaptain config set roles.reviewer.model \u003cmodel\u003e") || runCount() != 0 {
		t.Fatalf("run with an unoffered reviewer model: exit %d, %s, %s, %d runs; want it refused with the offered models and the fix, and no run", code, stdout, stderr, runCount())
	}
	// R1-8: Start a run shows flow not ready, with the same problem and fix.
	flow := func() homeWorkflow {
		t.Helper()
		code, stdout, _ := call(repo, "home", "--json")
		var v homeView
		if err := json.Unmarshal(decode(t, stdout).Result, &v); code != 0 || err != nil {
			t.Fatalf("home --json: exit %d, %s (%v)", code, stdout, err)
		}
		i := slices.IndexFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == "flow" })
		if i < 0 {
			t.Fatalf("Home's workflows = %+v; want flow", v.Workflows)
		}
		return v.Workflows[i]
	}
	if w := flow(); w.Ready || !slices.ContainsFunc(w.Checks, func(r doctor.Result) bool {
		return r.ID == doctor.ModelsCheck && r.Status == doctor.StatusProblem && len(r.Problems) == 1 &&
			strings.Contains(r.Problems[0].Message, "gpt-5.6-terra") && strings.HasPrefix(r.Problems[0].Fix, "prodcaptain config set roles.reviewer.model <model>")
	}) {
		t.Errorf("Start a run's flow = %+v; want it not ready, with the models problem and its fix", w)
	}

	// The fix: an offered model. The run starts.
	if code, stdout, _ := call(home, "config", "set", "roles.reviewer.model", "gpt-6.2-sol", "--json"); code != 0 {
		t.Fatalf("config set: %s", stdout)
	}
	code, stdout, _ = call(repo, "run", "flow", "out="+out, "--foreground", "--json")
	var started runDoc
	if err := json.Unmarshal([]byte(stdout), &started); err != nil || code != 0 || started.Result.Status != "completed" {
		t.Fatalf("run with an offered model: exit %d, %s; want it completed", code, stdout)
	}
	if w := flow(); !w.Ready {
		t.Errorf("Start a run's flow once the model is offered = %+v; want it ready", w)
	}

	// A list that can't be read refuses nothing: the run says the model
	// wasn't checked, and records it.
	codex("", "1")
	code, stdout, _ = call(repo, "run", "flow", "out="+out, "--foreground")
	if code != 0 || !strings.Contains(stdout, "warning  models: ") || !strings.Contains(stdout, "roles.reviewer.model gpt-6.2-sol, from your settings, wasn't checked") {
		t.Fatalf("run with no model list: exit %d, %s; want it started, with the warning", code, stdout)
	}
	// R1-10: the run records that warning in its events.jsonl.
	code, stdout, _ = call(repo, "run", "flow", "out="+out, "--foreground", "--json")
	var unchecked struct {
		Result struct {
			Dir    string `json:"dir"`
			Status string `json:"status"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &unchecked); err != nil || code != 0 || unchecked.Result.Status != "completed" {
		t.Fatalf("run with no model list: exit %d, %s (%v); want it completed", code, stdout, err)
	}
	data, err := os.ReadFile(filepath.Join(unchecked.Result.Dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	var recorded []map[string]any
	for line := range strings.Lines(string(data)) {
		record, err := audit.ParseRecord([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if record.Type == audit.EventWarning && record.Data["check"] == doctor.ModelsCheck {
			recorded = append(recorded, record.Data)
		}
	}
	if len(recorded) != 1 || !strings.Contains(recorded[0]["message"].(string), "roles.reviewer.model gpt-6.2-sol, from your settings, wasn't checked") {
		t.Errorf("the run's models warnings = %v; want the one that says the reviewer's model wasn't checked", recorded)
	}

	// A Claude role given a GPT model from the settings, as a settings file
	// written before config set refused it does: run and rerun refuse it,
	// naming both layers and the fix, and create no run.
	codex(`{"models":[{"slug":"gpt-6.2-sol","visibility":"list"}]}`, "0")
	writeFiles(t, vars["PRODCAPTAIN_HOME"], map[string]string{"config.json": `{"roles": {"implementer": {"model": "gpt-6.2-sol"}, "reviewer": {"model": "gpt-6.2-sol"}}}`})
	before := runCount()
	for _, args := range [][]string{{"run", "flow", "out=" + out, "--json"}, {"rerun", started.RunID, "--json"}} {
		code, stdout, _ = call(repo, args...)
		d = decode(t, stdout)
		if code != 1 || d.Error == nil || d.Error.Kind != KindInvalidInput || d.Error.Next != "prodcaptain config set roles.implementer.model <model>" ||
			d.Error.Message != "project sample: no run was started: roles.implementer runs claude, as the default sets it, but its model gpt-6.2-sol, from your settings, is a codex model; give the role a claude model, or an empty value for claude's default" ||
			runCount() != before {
			t.Errorf("%s with a Claude implementer on gpt-6.2-sol: exit %d, %s; want it refused with the fix, and no new run", args[0], code, stdout)
		}
	}
	// config set refuses that setting now.
	if code, stdout, _ := call(home, "config", "set", "roles.implementer.model", "gpt-6-luna", "--json"); code == 0 || !strings.Contains(stdout, "roles.implementer.model: gpt-6-luna is a codex model, and the role runs claude") {
		t.Errorf("config set of a GPT model for a Claude implementer: exit %d, %s; want it refused", code, stdout)
	}
	// The fix, as next says: the run starts.
	if code, stdout, _ := call(home, "config", "set", "roles.implementer.model", "claude-opus-5-5", "--json"); code != 0 {
		t.Fatalf("config set: %s", stdout)
	}
	if code, stdout, _ := call(repo, "run", "flow", "out="+out, "--foreground", "--json"); code != 0 || runCount() != before+1 {
		t.Errorf("run once the implementer has a Claude model: exit %d, %s; want it started", code, stdout)
	}
}
