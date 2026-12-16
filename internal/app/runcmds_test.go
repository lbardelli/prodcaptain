package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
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
