package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/steps"
)

// test_runner.gate_file is blocked until the file at with.path exists: a
// person fixes the cause by creating it, then resumes.
func init() {
	steps.Register("test_runner.gate_file", func(_ context.Context, in steps.Input) (steps.Result, error) {
		if _, err := os.Stat(in.With["path"]); err != nil {
			return steps.Result{Outcome: steps.Blocked("gate file missing", "create "+in.With["path"])}, nil
		}
		return steps.Result{Outcome: steps.OK(), Captures: map[string]string{"state": "open"}}, nil
	})
}

// writeWorkflow writes source as a workflow file in a fresh directory and
// loads it, as a run does from its snapshot.
func writeWorkflow(t *testing.T, source string) (model.Workflow, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flow-v1.0.yaml")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := loader.LoadWorkflow(path, loader.Options{})
	if err != nil {
		t.Fatalf("load workflow: %v", err)
	}
	return w, path
}

func commands(r *mockRunner) []string {
	out := make([]string, len(r.calls))
	for i, call := range r.calls {
		out[i] = call[2]
	}
	return out
}

// E2: a built-in that returns blocked parks the run: the run stops with a
// typed park, the step stays incomplete, and resume re-runs it.
func TestBuiltinBlockedParksRunAndResumeReRunsIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	gate := filepath.Join(t.TempDir(), "gate")
	w, path := writeWorkflow(t, `name: flow
params:
  - name: gate
steps:
  - id: before
    command: echo before
  - id: check
    builtin: test_runner.gate_file
    with:
      path: "{{gate}}"
    capture: check
  - id: after
    command: echo after
    skip_if: "{{check.state}} != open"
`)
	sessionDir := t.TempDir()
	var summary PostFinalizationSummary
	runner := &mockRunner{}
	result, err := RunWorkflow(&w, map[string]string{"gate": gate}, &Options{
		WorkflowFile: path, SessionDir: sessionDir,
		ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
		PostFinalizationHook: func(s PostFinalizationSummary) error { summary = s; return nil },
	})
	if err != nil || result != ResultStopped {
		t.Fatalf("RunWorkflow() = (%q, %v), want stopped by the park", result, err)
	}
	if got := commands(runner); len(got) != 1 || !strings.Contains(got[0], "before") {
		t.Fatalf("commands = %v, want only the step before the park", got)
	}
	park := summary.Park
	if park == nil || park.Kind != model.ParkBlocked || park.Step != "check" || park.Reason != "gate file missing" || park.Next != "create "+gate {
		t.Fatalf("park = %+v, want a blocked park at check with reason and next", park)
	}
	state, err := stateio.ReadState(filepath.Join(sessionDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	current := state.CurrentStep.StepID
	if state.CurrentStep.Nested != nil {
		current = state.CurrentStep.Nested.StepID
	}
	if state.Completed || current != "check" {
		t.Fatalf("state = completed %v at %q, want incomplete at check", state.Completed, current)
	}

	// The person fixes the cause, then resumes: check runs again and passes.
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	resumed := &mockRunner{}
	summary = PostFinalizationSummary{}
	result, err = ResumeWorkflow(filepath.Join(sessionDir, "state.json"), &Options{
		ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{},
		PostFinalizationHook: func(s PostFinalizationSummary) error { summary = s; return nil },
	})
	if err != nil || result != ResultSuccess {
		t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
	}
	if got := commands(resumed); len(got) != 1 || !strings.Contains(got[0], "after") {
		t.Fatalf("resumed commands = %v, want the step after check", got)
	}
	if summary.Park != nil {
		t.Fatalf("the resumed run kept a park: %+v", summary.Park)
	}
}

// E3: --until names a nested leaf; the run stops right after it, and resume
// continues with the next step.
func TestUntilStopsAfterNestedLeaf(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "child-v1.0.yaml"), []byte(`name: child
steps:
  - id: interactive
    command: echo leaf
  - id: sibling
    command: echo sibling
`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "flow-v1.0.yaml")
	if err := os.WriteFile(path, []byte(`name: flow
steps:
  - id: sub
    workflow: child-v1.0.yaml
  - id: last
    command: echo last
`), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := loader.LoadWorkflow(path, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sessionDir := t.TempDir()
	runner := &mockRunner{}
	result, err := RunWorkflow(&w, map[string]string{}, &Options{
		WorkflowFile: path, SessionDir: sessionDir, Until: "sub/interactive",
		ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil || result != ResultSuccess {
		t.Fatalf("RunWorkflow() = (%q, %v), want success after the leaf", result, err)
	}
	if got := commands(runner); len(got) != 1 || !strings.Contains(got[0], "leaf") {
		t.Fatalf("commands = %v, want only sub/interactive", got)
	}
	state, err := stateio.ReadState(filepath.Join(sessionDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if state.Completed {
		t.Fatal("a run stopped by --until was marked completed")
	}

	resumed := &mockRunner{}
	result, err = ResumeWorkflow(filepath.Join(sessionDir, "state.json"), &Options{
		ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil || result != ResultSuccess {
		t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
	}
	got := commands(resumed)
	if len(got) != 2 || !strings.Contains(got[0], "sibling") || !strings.Contains(got[1], "last") {
		t.Fatalf("resumed commands = %v, want sibling then last, without the leaf again", got)
	}
}

func TestUntilNestedLeafInLoopStopsAfterFirstIteration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, path := writeWorkflow(t, `name: flow
steps:
  - id: cycle
    loop:
      max: 3
    steps:
      - id: work
        command: echo work
      - id: review
        command: echo review
`)
	sessionDir := t.TempDir()
	runner := &mockRunner{}
	result, err := RunWorkflow(&w, map[string]string{}, &Options{
		WorkflowFile: path, SessionDir: sessionDir, Until: "cycle/work",
		ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil || result != ResultSuccess {
		t.Fatalf("RunWorkflow() = (%q, %v), want success", result, err)
	}
	if got := commands(runner); len(got) != 1 || !strings.Contains(got[0], "work") {
		t.Fatalf("commands = %v, want one cycle/work", got)
	}

	resumed := &mockRunner{}
	if result, err := ResumeWorkflow(filepath.Join(sessionDir, "state.json"), &Options{
		ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{},
	}); err != nil || result != ResultSuccess {
		t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
	}
	if got := strings.Join(commands(resumed), ","); got != "echo review,echo work,echo review,echo work,echo review" {
		t.Fatalf("resumed commands = %s, want the rest of iteration 0, then iterations 1 and 2", got)
	}
}

func TestUntilNestedPathValidation(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "child-v1.0.yaml")
	if err := os.WriteFile(child, []byte("name: child\nsteps:\n  - id: inner\n    command: echo inner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(dir, "parent-v1.0.yaml")
	if err := os.WriteFile(parent, []byte(`name: parent
steps:
  - id: group
    steps:
      - id: leaf
        command: echo leaf
  - id: loop
    loop:
      max: 2
    steps:
      - id: leaf
        command: echo leaf
  - id: sub
    workflow: child-v1.0.yaml
  - id: dynamic
    workflow: "{{name}}-v1.0.yaml"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := loader.LoadWorkflow(parent, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ until, wantErr string }{
		{"group/leaf", "is a group"},
		{"sub/inner", ""},
		{"group", ""},
		{"group/missing", "is a group"},
		{"loop/leaf", ""},
		{"loop/missing", `no step "missing"`},
		{"loop/leaf/deeper", "is a leaf step"},
		{"sub/inner/x", "is a leaf step"},
		{"dynamic/inner", "no static workflow path"},
		{"missing", "not found in top-level"},
	} {
		err := validateUntilStep(&w, parent, tc.until)
		if tc.wantErr == "" && err != nil {
			t.Errorf("--until %q: unexpected error %v", tc.until, err)
		}
		if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("--until %q: error = %v, want %q", tc.until, err, tc.wantErr)
		}
	}
	// A nested --until must name a leaf, not a container.
	w.Steps = append(w.Steps, model.Step{ID: "outer", Loop: &model.Loop{Max: intPtr(1)}, Steps: []model.Step{{ID: "inner_group", Steps: []model.Step{{ID: "x", Command: "echo"}}}}})
	if err := validateUntilStep(&w, parent, "outer/inner_group"); err == nil || !strings.Contains(err.Error(), "must name a leaf") {
		t.Errorf("--until outer/inner_group: error = %v, want a leaf error", err)
	}
}
