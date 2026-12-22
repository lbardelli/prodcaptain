package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/exec"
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
		{"group/leaf", ""},
		{"sub/inner", ""},
		{"group", ""},
		{"group/missing", `no step "missing"`},
		{"loop/leaf", ""},
		{"loop/missing", `no step "missing"`},
		{"loop/leaf/deeper", "is a leaf step"},
		{"sub/inner/x", "is a leaf step"},
		{"dynamic/inner", "no static workflow path"},
		{"missing", "not found in top-level"},
	} {
		err := validateUntilStep(&w, "", parent, tc.until)
		if tc.wantErr == "" && err != nil {
			t.Errorf("--until %q: unexpected error %v", tc.until, err)
		}
		if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("--until %q: error = %v, want %q", tc.until, err, tc.wantErr)
		}
	}
	// A nested --until must name a leaf, not a container.
	w.Steps = append(w.Steps, model.Step{ID: "outer", Loop: &model.Loop{Max: intPtr(1)}, Steps: []model.Step{{ID: "inner_group", Steps: []model.Step{{ID: "x", Command: "echo"}}}}})
	if err := validateUntilStep(&w, "", parent, "outer/inner_group"); err == nil || !strings.Contains(err.Error(), "must name a leaf") {
		t.Errorf("--until outer/inner_group: error = %v, want a leaf error", err)
	}
}

// writeWorkflows writes each file into one fresh directory and loads root.
func writeWorkflows(t *testing.T, files map[string]string, root string) (model.Workflow, string) {
	t.Helper()
	dir := t.TempDir()
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, root)
	w, err := loader.LoadWorkflow(path, loader.Options{})
	if err != nil {
		t.Fatalf("load workflow: %v", err)
	}
	return w, path
}

// E3: once the nested --until leaf has completed or been skipped, the step
// after it does not start, and its skip_if is not evaluated: the run stops
// with success, whatever that condition would do.
func TestUntilNestedStopsBeforeNextStep(t *testing.T) {
	for _, tc := range []struct {
		name, until string
		files       map[string]string
		want        string
	}{
		{"leaf in sub-workflow, next condition fails", "sub/interactive", map[string]string{
			"child-v1.0.yaml": "name: child\nsteps:\n  - id: interactive\n    command: echo leaf\n  - id: sibling\n    command: echo sibling\n    skip_if: \"{{missing}} == x\"\n",
			"flow-v1.0.yaml":  "name: flow\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n  - id: last\n    command: echo last\n",
		}, "echo leaf"},
		{"leaf in loop, next condition fails", "cycle/work", map[string]string{
			"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: cycle\n    loop:\n      max: 2\n    steps:\n      - id: work\n        command: echo work\n      - id: review\n        command: echo review\n        skip_if: \"{{missing}} == x\"\n  - id: last\n    command: echo last\n",
		}, "echo work"},
		{"skipped leaf in sub-workflow", "sub/interactive", map[string]string{
			"child-v1.0.yaml": "name: child\nsteps:\n  - id: prep\n    command: echo prep\n  - id: interactive\n    command: echo leaf\n    skip_if: previous_success\n  - id: sibling\n    command: echo sibling\n",
			"flow-v1.0.yaml":  "name: flow\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n  - id: last\n    command: echo last\n",
		}, "echo prep"},
		{"skipped leaf in loop", "cycle/work", map[string]string{
			"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: cycle\n    loop:\n      max: 2\n    steps:\n      - id: prep\n        command: echo prep\n      - id: work\n        command: echo work\n        skip_if: previous_success\n      - id: review\n        command: echo review\n  - id: last\n    command: echo last\n",
		}, "echo prep"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			w, path := writeWorkflows(t, tc.files, "flow-v1.0.yaml")
			sessionDir := t.TempDir()
			runner := &mockRunner{}
			result, err := RunWorkflow(&w, map[string]string{}, &Options{
				WorkflowFile: path, SessionDir: sessionDir, Until: tc.until,
				ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if err != nil || result != ResultSuccess {
				t.Fatalf("RunWorkflow() = (%q, %v), want success after the --until leaf", result, err)
			}
			if got := strings.Join(commands(runner), ","); got != tc.want {
				t.Fatalf("commands = %s, want %s and nothing after the leaf", got, tc.want)
			}
			state, err := stateio.ReadState(filepath.Join(sessionDir, "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			if state.Completed {
				t.Fatal("a run stopped by --until was marked completed")
			}
		})
	}
}

// E3: a step that holds a nested --until leaf ends the run even when it ends
// without running the leaf, so no later step starts.
func TestUntilStopsAfterHoldingStepWhenLeafNeverRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w, path := writeWorkflow(t, `name: flow
steps:
  - id: cycle
    loop:
      max: 2
    steps:
      - id: work
        command: echo work
        break_if: success
      - id: review
        command: echo review
  - id: last
    command: echo last
`)
	runner := &mockRunner{}
	result, err := RunWorkflow(&w, map[string]string{}, &Options{
		WorkflowFile: path, SessionDir: t.TempDir(), Until: "cycle/review",
		ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil || result != ResultSuccess {
		t.Fatalf("RunWorkflow() = (%q, %v), want success", result, err)
	}
	if got := strings.Join(commands(runner), ","); got != "echo work" {
		t.Fatalf("commands = %s, want echo work and not the step after the loop", got)
	}
}

// E3: a leaf that ends the last iteration stops the run before the loop
// counts that iteration, so a loop with a break_if never reports exhaustion
// as a failure. Resume finds the iteration done, keeps its captures, and
// ends the loop as an uninterrupted run would.
func TestUntilLeafEndingLastIterationStopsBeforeExhaustion(t *testing.T) {
	for _, tc := range []struct {
		name, breakIf string
		wantResume    WorkflowResult
		wantCommands  string
	}{
		{"break_if never true", "\n        break_if: \"{{verdict}} == done\"", ResultFailed, ""},
		{"no break_if", "", ResultSuccess, "echo 'again'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			w, path := writeWorkflow(t, `name: flow
steps:
  - id: cycle
    loop:
      max: 1
    steps:
      - id: work
        command: echo work
      - id: review
        command: echo review
        capture: verdict`+tc.breakIf+`
  - id: last
    command: echo {{verdict}}
`)
			sessionDir := t.TempDir()
			runner := &mockRunner{results: []exec.ProcessResult{{}, {Stdout: "again"}}}
			result, err := RunWorkflow(&w, map[string]string{}, &Options{
				WorkflowFile: path, SessionDir: sessionDir, Until: "cycle/review",
				ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if err != nil || result != ResultSuccess {
				t.Fatalf("RunWorkflow() = (%q, %v), want success after the --until leaf", result, err)
			}
			if got := strings.Join(commands(runner), ","); got != "echo work,echo review" {
				t.Fatalf("commands = %s, want echo work,echo review", got)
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
			if err != nil || result != tc.wantResume {
				t.Fatalf("ResumeWorkflow() = (%q, %v), want %q", result, err, tc.wantResume)
			}
			if got := strings.Join(commands(resumed), ","); got != tc.wantCommands {
				t.Fatalf("resumed commands = %q, want %q and no body step again", got, tc.wantCommands)
			}
		})
	}
}

// E3: resume refuses a nested --until leaf its saved position is already
// past, unless a loop iteration left reaches the leaf again; when one does,
// the resumed run stops after the leaf in that iteration.
func TestResumeNestedUntilAgainstSavedPosition(t *testing.T) {
	sub := map[string]string{
		"child-v1.0.yaml": "name: child\nsteps:\n  - id: interactive\n    command: echo leaf\n  - id: sibling\n    command: echo sibling\n  - id: tail\n    command: echo tail\n",
		"flow-v1.0.yaml":  "name: flow\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n  - id: last\n    command: echo last\n",
	}
	loop := func(loop string) map[string]string {
		return map[string]string{"flow-v1.0.yaml": "name: flow\nparams:\n  - name: rounds\n    default: \"1\"\nsteps:\n  - id: cycle\n    loop:\n      " + loop +
			"\n    steps:\n      - id: work\n        command: echo work\n      - id: review\n        command: echo review\n      - id: extra\n        command: echo extra\n  - id: last\n    command: echo last\n"}
	}
	subLoop := func(loopLines string) map[string]string {
		return map[string]string{
			"child-v1.0.yaml": strings.Replace(loop(loopLines)["flow-v1.0.yaml"], "name: flow", "name: child", 1),
			"flow-v1.0.yaml":  "name: flow\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n  - id: after\n    command: echo after\n",
		}
	}
	forEach := "max: 2\n      over: \"*.md\"\n      as: task"
	// Both loops read the same mock glob: each matches one file or two.
	nestedForEach := map[string]string{"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: outer\n    loop:\n      max: 2\n      over: \"*.md\"\n      as: doc\n    steps:\n" +
		"      - id: cycle\n        loop:\n          max: 2\n          over: \"*.md\"\n          as: task\n        steps:\n" +
		"          - id: work\n            command: echo work\n          - id: review\n            command: echo review\n          - id: extra\n            command: echo extra\n" +
		"  - id: last\n    command: echo last\n"}
	// #94: a nested --until passes through groups. sharedID is a group s
	// whose member loop is also s: each keeps its own level of the position.
	group := map[string]string{"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: g\n    steps:\n      - id: interactive\n        command: echo leaf\n" +
		"      - id: sibling\n        command: echo sibling\n      - id: tail\n        command: echo tail\n  - id: last\n    command: echo last\n"}
	groupInLoop := map[string]string{"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: cycle\n    loop:\n      max: 2\n    steps:\n      - id: g\n        steps:\n" +
		"          - id: work\n            command: echo work\n          - id: review\n            command: echo review\n          - id: extra\n            command: echo extra\n  - id: last\n    command: echo last\n"}
	sharedID := map[string]string{"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: s\n    steps:\n      - id: s\n        loop:\n          max: 1\n        steps:\n" +
		"          - id: work\n            command: echo work\n          - id: review\n            command: echo review\n          - id: extra\n            command: echo extra\n" +
		"      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n"}
	// A for-each loop with one match runs one iteration, whatever its max.
	oneMatch := &mockGlob{matches: []string{"task-1.md"}}
	// A for-each loop matches its files again on resume: these globs stand for
	// a file added, a file replaced and every file removed since the stop.
	twoMatches := &mockGlob{matches: []string{"task-1.md", "task-2.md"}}
	otherMatch := &mockGlob{matches: []string{"task-2.md"}}
	noMatch := &mockGlob{}
	for _, tc := range []struct {
		name, first, resume string
		files               map[string]string
		glob, resumeGlob    *mockGlob
		wantErr, want       string
		// recovered is what a resume without --until runs after a refusal.
		recovered string
	}{
		{name: "sub-workflow, leaf already passed", first: "sub/sibling", resume: "sub/interactive", files: sub, wantErr: "already past"},
		{name: "sub-workflow, leaf ahead", first: "sub/sibling", resume: "sub/tail", files: sub, want: "echo tail"},
		{name: "loop, last iteration past the leaf", first: "cycle/review", resume: "cycle/work", files: loop("max: 1"), wantErr: "already past"},
		{name: "loop, an iteration left reaches the leaf", first: "cycle/review", resume: "cycle/work", files: loop("max: 2"), want: "echo extra,echo work"},
		{name: "loop, max_param leaves no iteration under max", first: "cycle/review", resume: "cycle/work", files: loop("max: 2\n      max_param: rounds"), wantErr: "already past"},
		{name: "loop in sub-workflow, max_param leaves no iteration", first: "sub/cycle/review", resume: "sub/cycle/work", files: subLoop("max: 2\n      max_param: rounds"), wantErr: "already past"},
		{name: "for-each, one match leaves no iteration under max", first: "cycle/review", resume: "cycle/work", files: loop(forEach), glob: oneMatch,
			wantErr: "already past", recovered: "echo extra,echo last"},
		{name: "for-each, a file added since the stop reaches the leaf", first: "cycle/review", resume: "cycle/work", files: loop(forEach), glob: oneMatch, resumeGlob: twoMatches,
			want: "echo extra,echo work"},
		{name: "for-each, the saved iteration's file replaced restarts it", first: "cycle/review", resume: "cycle/work", files: loop(forEach), glob: oneMatch, resumeGlob: otherMatch,
			want: "echo work"},
		{name: "for-each, the saved iteration gone leaves the leaf ahead unreachable", first: "cycle/work", resume: "cycle/review", files: loop(forEach), glob: oneMatch, resumeGlob: noMatch,
			wantErr: "already past", recovered: "echo last"},
		{name: "for-each in sub-workflow, one match leaves no iteration", first: "sub/cycle/review", resume: "sub/cycle/work", files: subLoop(forEach), glob: oneMatch,
			wantErr: "already past", recovered: "echo extra,echo last,echo after"},
		{name: "nested for-each, both on their last iteration", first: "outer/cycle/review", resume: "outer/cycle/work", files: nestedForEach, glob: oneMatch,
			wantErr: "already past", recovered: "echo extra,echo last"},
		{name: "nested for-each, a file added reaches the leaf", first: "outer/cycle/review", resume: "outer/cycle/work", files: nestedForEach, glob: oneMatch, resumeGlob: twoMatches,
			want: "echo extra,echo work"},
		{name: "group, leaf already passed", first: "g/sibling", resume: "g/interactive", files: group, wantErr: "already past", recovered: "echo tail,echo last"},
		{name: "group, leaf ahead", first: "g/sibling", resume: "g/tail", files: group, want: "echo tail"},
		{name: "group in a loop, an iteration left reaches the leaf", first: "cycle/g/review", resume: "cycle/g/work", files: groupInLoop, want: "echo extra,echo work"},
		{name: "loop member sharing its group's ID, leaf already passed", first: "s/s/review", resume: "s/s/work", files: sharedID,
			wantErr: "already past", recovered: "echo extra,echo after,echo last"},
		{name: "loop member sharing its group's ID, leaf ahead", first: "s/s/work", resume: "s/s/extra", files: sharedID, want: "echo review,echo extra"},
		{name: "for-each in sub-workflow, a file added since the stop reaches the leaf", first: "sub/cycle/review", resume: "sub/cycle/work", files: subLoop(forEach), glob: oneMatch, resumeGlob: twoMatches,
			want: "echo extra,echo work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			w, path := writeWorkflows(t, tc.files, "flow-v1.0.yaml")
			glob := tc.glob
			if glob == nil {
				glob = &mockGlob{}
			}
			resumeGlob := tc.resumeGlob
			if resumeGlob == nil {
				resumeGlob = glob
			}
			sessionDir := t.TempDir()
			if result, err := RunWorkflow(&w, map[string]string{}, &Options{
				WorkflowFile: path, SessionDir: sessionDir, Until: tc.first,
				ProcessRunner: &mockRunner{}, GlobExpander: glob, Log: &mockLog{},
			}); err != nil || result != ResultSuccess {
				t.Fatalf("RunWorkflow() = (%q, %v), want success", result, err)
			}
			statePath := filepath.Join(sessionDir, "state.json")
			resumed := &mockRunner{}
			result, err := ResumeWorkflow(statePath, &Options{
				Until: tc.resume, ProcessRunner: resumed, GlobExpander: resumeGlob, Log: &mockLog{},
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResumeWorkflow() = (%q, %v), want an error containing %q", result, err, tc.wantErr)
				}
				if len(resumed.calls) != 0 {
					t.Fatalf("a refused resume ran %v", commands(resumed))
				}
				if tc.recovered == "" {
					return
				}
				// The refusal keeps the saved position: resume without --until
				// continues from it and runs no completed step again.
				recovered := &mockRunner{}
				if result, err := ResumeWorkflow(statePath, &Options{
					ProcessRunner: recovered, GlobExpander: resumeGlob, Log: &mockLog{},
				}); err != nil || result != ResultSuccess {
					t.Fatalf("ResumeWorkflow() without --until = (%q, %v), want success", result, err)
				}
				if got := strings.Join(commands(recovered), ","); got != tc.recovered {
					t.Fatalf("commands after the refusal = %s, want %s", got, tc.recovered)
				}
				return
			}
			if err != nil || result != ResultSuccess {
				t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
			}
			if got := strings.Join(commands(resumed), ","); got != tc.want {
				t.Fatalf("resumed commands = %s, want %s", got, tc.want)
			}
		})
	}
}

// E2 and J5.3: a park inside a group saves the parked member, so resume
// starts there and never runs an earlier member again.
func TestParkInsideGroupResumesAtParkedMember(t *testing.T) {
	group := "    steps:\n      - id: first\n        command: echo first\n      - id: check\n        builtin: test_runner.gate_file\n        with:\n          path: \"{{gate}}\"\n      - id: after\n        command: echo after\n"
	indent := func(s string) string { return strings.ReplaceAll(s, "\n      ", "\n          ") }
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"top-level group", map[string]string{
			"flow-v1.0.yaml": "name: flow\nparams:\n  - name: gate\nsteps:\n  - id: g\n" + group + "  - id: last\n    command: echo last\n",
		}},
		{"group in a loop", map[string]string{
			"flow-v1.0.yaml": "name: flow\nparams:\n  - name: gate\nsteps:\n  - id: cycle\n    loop:\n      max: 1\n    steps:\n      - id: g\n" +
				strings.Replace(indent(group), "    steps:", "        steps:", 1) + "  - id: last\n    command: echo last\n",
		}},
		{"group in a sub-workflow", map[string]string{
			"child-v1.0.yaml": "name: child\nparams:\n  - name: gate\nsteps:\n  - id: g\n" + group,
			"flow-v1.0.yaml":  "name: flow\nparams:\n  - name: gate\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n    params:\n      gate: \"{{gate}}\"\n  - id: last\n    command: echo last\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			gate := filepath.Join(t.TempDir(), "gate")
			w, path := writeWorkflows(t, tc.files, "flow-v1.0.yaml")
			sessionDir := t.TempDir()
			runner := &mockRunner{}
			result, err := RunWorkflow(&w, map[string]string{"gate": gate}, &Options{
				WorkflowFile: path, SessionDir: sessionDir,
				ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if err != nil || result != ResultStopped {
				t.Fatalf("RunWorkflow() = (%q, %v), want stopped by the park", result, err)
			}
			if got := strings.Join(commands(runner), ","); got != "echo first" {
				t.Fatalf("commands = %s, want echo first before the park", got)
			}

			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			resumed := &mockRunner{}
			result, err = ResumeWorkflow(filepath.Join(sessionDir, "state.json"), &Options{
				ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if err != nil || result != ResultSuccess {
				t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
			}
			if got := strings.Join(commands(resumed), ","); got != "echo after,echo last" {
				t.Fatalf("resumed commands = %s, want echo after,echo last without echo first again", got)
			}
		})
	}
}

// A step and the step it saves beneath it may share an ID when they sit in
// different files. Each keeps its own level of the saved position, so resume
// after a park runs no completed step again (J5.3). Only a loop's own entry,
// which carries its iteration, merges into the step that runs it.
func TestParkResumeKeepsLevelsThatShareAnID(t *testing.T) {
	gateChild := "name: child\nparams:\n  - name: gate\nsteps:\n  - id: before\n    command: echo before\n" +
		"  - id: s\n    builtin: test_runner.gate_file\n    with:\n      path: \"{{gate}}\"\n  - id: tail\n    command: echo tail\n"
	sub := func(indent string) string {
		return indent + "- id: s\n" + indent + "  workflow: child-v1.0.yaml\n" + indent + "  params:\n" + indent + "    gate: \"{{gate}}\"\n"
	}
	head := "name: flow\nparams:\n  - name: gate\nsteps:\n"
	// loopS is a loop s whose first body step parks.
	loopS := func(indent string) string {
		return indent + "- id: s\n" + indent + "  loop:\n" + indent + "    max: 1\n" + indent + "  steps:\n" +
			indent + "    - id: wait\n" + indent + "      builtin: test_runner.gate_file\n" + indent + "      with:\n" + indent + "        path: \"{{gate}}\"\n" +
			indent + "    - id: use\n" + indent + "      command: echo tail\n"
	}
	for _, tc := range []struct {
		name    string
		files   map[string]string
		resumed string
	}{
		{"sub-workflow member of a group", map[string]string{
			"child-v1.0.yaml": gateChild,
			"flow-v1.0.yaml":  head + "  - id: g\n    steps:\n" + sub("      ") + "      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n",
		}, "echo tail,echo after,echo last"},
		{"sub-workflow in a loop body", map[string]string{
			"child-v1.0.yaml": gateChild,
			"flow-v1.0.yaml":  head + "  - id: cycle\n    loop:\n      max: 1\n    steps:\n" + sub("      ") + "      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n",
		}, "echo tail,echo after,echo last"},
		{"loop member of a group", map[string]string{
			"flow-v1.0.yaml": head + "  - id: g\n    steps:\n      - id: first\n        command: echo before\n" +
				"      - id: s\n        loop:\n          max: 1\n        steps:\n          - id: wait\n            builtin: test_runner.gate_file\n            with:\n              path: \"{{gate}}\"\n" +
				"          - id: use\n            command: echo tail\n      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n",
		}, "echo tail,echo after,echo last"},
		// #94: a group, or a sub-workflow, whose member loop shares its ID.
		// The loop's entry carries an iteration, but it describes the member,
		// not the step that holds it, so it stays a level of its own.
		{"loop member of a group with the group's ID", map[string]string{
			"flow-v1.0.yaml": head + "  - id: s\n    steps:\n      - id: first\n        command: echo before\n" + loopS("      ") +
				"      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n",
		}, "echo tail,echo after,echo last"},
		{"group in a loop body, its loop member sharing both IDs", map[string]string{
			"flow-v1.0.yaml": head + "  - id: s\n    loop:\n      max: 1\n    steps:\n      - id: s\n        steps:\n          - id: first\n            command: echo before\n" + loopS("          ") +
				"          - id: after\n            command: echo after\n  - id: last\n    command: echo last\n",
		}, "echo tail,echo after,echo last"},
		{"loop in a sub-workflow with the sub-workflow step's ID", map[string]string{
			"child-v1.0.yaml": "name: child\nparams:\n  - name: gate\nsteps:\n  - id: first\n    command: echo before\n" + loopS("  ") + "  - id: after\n    command: echo after\n",
			"flow-v1.0.yaml":  head + sub("  ") + "  - id: last\n    command: echo last\n",
		}, "echo tail,echo after,echo last"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			gate := filepath.Join(t.TempDir(), "gate")
			w, path := writeWorkflows(t, tc.files, "flow-v1.0.yaml")
			sessionDir := t.TempDir()
			runner := &mockRunner{}
			result, err := RunWorkflow(&w, map[string]string{"gate": gate}, &Options{
				WorkflowFile: path, SessionDir: sessionDir,
				ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if err != nil || result != ResultStopped {
				t.Fatalf("RunWorkflow() = (%q, %v), want stopped by the park", result, err)
			}
			if got := strings.Join(commands(runner), ","); got != "echo before" {
				t.Fatalf("commands = %s, want echo before, then the park", got)
			}

			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			resumed := &mockRunner{}
			result, err = ResumeWorkflow(filepath.Join(sessionDir, "state.json"), &Options{
				ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if got := strings.Join(commands(resumed), ","); err != nil || result != ResultSuccess || got != tc.resumed {
				t.Fatalf("ResumeWorkflow() = (%q, %v), commands %s; want success with %s and no echo before", result, err, got, tc.resumed)
			}
		})
	}
}

// A step that parks in a loop body after a finished inner loop saves its own
// position, not the inner loop's beneath it: the park names the step the run
// is at, which is what `prodcaptain answer` and approve check (J9, #54). Resume
// runs the parked step and what follows, not the inner loop again.
func TestParkAfterInnerLoopSavesItsOwnPosition(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	gate := filepath.Join(t.TempDir(), "gate")
	w, path := writeWorkflows(t, map[string]string{"flow-v1.0.yaml": "name: flow\nparams:\n  - name: gate\nsteps:\n  - id: turns\n    loop:\n      max: 1\n    steps:\n" +
		"      - id: attempts\n        loop:\n          max: 1\n        steps:\n          - id: work\n            command: echo work\n" +
		"      - id: ask\n        builtin: test_runner.gate_file\n        with:\n          path: \"{{gate}}\"\n" +
		"      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n"}, "flow-v1.0.yaml")
	sessionDir := t.TempDir()
	var summary PostFinalizationSummary
	if result, err := RunWorkflow(&w, map[string]string{"gate": gate}, &Options{
		WorkflowFile: path, SessionDir: sessionDir, ProcessRunner: &mockRunner{}, GlobExpander: &mockGlob{}, Log: &mockLog{},
		PostFinalizationHook: func(s PostFinalizationSummary) error { summary = s; return nil },
	}); err != nil || result != ResultStopped {
		t.Fatalf("RunWorkflow() = (%q, %v), want stopped by the park", result, err)
	}
	statePath := filepath.Join(sessionDir, "state.json")
	state, err := stateio.ReadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var at []string
	for n := state.CurrentStep.Nested; n != nil; n = n.Child {
		at = append(at, n.StepID)
	}
	if got := strings.Join(at, "/"); summary.Park == nil || got != "turns/ask" || summary.Park.Step != got {
		t.Fatalf("saved position %s, park %+v; want both at turns/ask", got, summary.Park)
	}

	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	resumed := &mockRunner{}
	result, err := ResumeWorkflow(statePath, &Options{ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{}})
	if got := strings.Join(commands(resumed), ","); err != nil || result != ResultSuccess || got != "echo after,echo last" {
		t.Fatalf("ResumeWorkflow() = (%q, %v), commands %s; want success with echo after,echo last", result, err, got)
	}
}

// J5.3: a loop in a loop body saves its own iteration and body position, and
// resume hands that entry to the inner loop, so no completed step runs again.
func TestResumeLoopInLoopKeepsInnerPosition(t *testing.T) {
	for _, tc := range []struct{ name, outer string }{
		{"counted outer loop", ""},
		{"for-each outer loop", "\n      over: \"*.md\"\n      as: doc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			w, path := writeWorkflows(t, map[string]string{"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: outer\n    loop:\n      max: 1" + tc.outer + "\n    steps:\n" +
				"      - id: cycle\n        loop:\n          max: 1\n        steps:\n" +
				"          - id: work\n            command: echo work\n          - id: review\n            command: echo review\n          - id: extra\n            command: echo extra\n" +
				"  - id: last\n    command: echo last\n"}, "flow-v1.0.yaml")
			glob := &mockGlob{matches: []string{"task-1.md"}}
			sessionDir := t.TempDir()
			if result, err := RunWorkflow(&w, map[string]string{}, &Options{
				WorkflowFile: path, SessionDir: sessionDir, Until: "outer/cycle/review",
				ProcessRunner: &mockRunner{}, GlobExpander: glob, Log: &mockLog{},
			}); err != nil || result != ResultSuccess {
				t.Fatalf("RunWorkflow() = (%q, %v), want success", result, err)
			}
			resumed := &mockRunner{}
			if result, err := ResumeWorkflow(filepath.Join(sessionDir, "state.json"), &Options{
				ProcessRunner: resumed, GlobExpander: glob, Log: &mockLog{},
			}); err != nil || result != ResultSuccess {
				t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
			}
			if got := strings.Join(commands(resumed), ","); got != "echo extra,echo last" {
				t.Fatalf("resumed commands = %s, want echo extra,echo last without the completed steps", got)
			}
		})
	}
}

// groupMembers is a group's member list at indent: the leaf ask between prep
// and sibling. ask stands for the interactive step attach runs: the driver
// stops after it whatever its mode, and an interactive step needs a terminal
// (exec's TestStopAfterInteractiveAgentLeafInGroup runs one).
func groupMembers(indent string) string {
	return indent + "steps:\n" +
		indent + "  - id: prep\n" + indent + "    command: echo prep\n" +
		indent + "  - id: ask\n" + indent + "    command: echo ask\n" +
		indent + "  - id: sibling\n" + indent + "    command: echo sibling\n"
}

// E3 and ADR-009 (#94): attach runs the leaf inside a group through a nested
// --until exactly once and leaves the leaf's next sibling
// pending. A normal resume then starts at that sibling.
func TestUntilLeafInsideGroupRunsOnce(t *testing.T) {
	last := "  - id: last\n    command: echo last\n"
	for _, tc := range []struct {
		name, until string
		files       map[string]string
	}{
		{"top-level group", "g/ask", map[string]string{
			"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: g\n" + groupMembers("    ") + last,
		}},
		{"group in a group", "outer/g/ask", map[string]string{
			"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: outer\n    steps:\n      - id: g\n" + groupMembers("        ") + last,
		}},
		{"group in a loop", "cycle/g/ask", map[string]string{
			"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: cycle\n    loop:\n      max: 1\n    steps:\n      - id: g\n" + groupMembers("        ") + last,
		}},
		{"group in a sub-workflow", "sub/g/ask", map[string]string{
			"child-v1.0.yaml": "name: child\nsteps:\n  - id: g\n" + groupMembers("    "),
			"flow-v1.0.yaml":  "name: flow\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n" + last,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			w, path := writeWorkflows(t, tc.files, "flow-v1.0.yaml")
			sessionDir := t.TempDir()
			runner := &mockRunner{}
			result, err := RunWorkflow(&w, map[string]string{}, &Options{
				WorkflowFile: path, SessionDir: sessionDir, Until: tc.until,
				ProcessRunner: runner, GlobExpander: &mockGlob{}, Log: &mockLog{},
			})
			if err != nil || result != ResultSuccess {
				t.Fatalf("RunWorkflow() = (%q, %v), want success after the leaf", result, err)
			}
			if got := strings.Join(commands(runner), ","); got != "echo prep,echo ask" {
				t.Fatalf("commands = %s, want echo prep,echo ask: the leaf once, and not its sibling", got)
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
			if got := strings.Join(commands(resumed), ","); err != nil || result != ResultSuccess || got != "echo sibling,echo last" {
				t.Fatalf("ResumeWorkflow() = (%q, %v), commands %s; want success with echo sibling,echo last", result, err, got)
			}
		})
	}
}

// #94: resume refuses a nested --until through a group whose saved repair
// frame restarts it from its first member, before any step runs: the leaf
// and the completed members would run again. A resume without --until
// continues the repair as before.
func TestUntilThroughGroupRefusedWithSavedRepairFrame(t *testing.T) {
	members := func(indent string) string {
		return indent + "steps:\n" +
			indent + "  - id: act\n" + indent + "    mode: autonomous\n" + indent + "    prompt: open it\n" + indent + "    agent: test-agent\n" + indent + "    session: new\n" +
			indent + "  - id: verify\n" + indent + "    command: exit 1\n" + indent + "    repair:\n" + indent + "      rerun: act\n" + indent + "      max: 2\n" +
			indent + "  - id: ask\n" + indent + "    command: echo ask\n" +
			indent + "  - id: sibling\n" + indent + "    command: echo sibling\n"
	}
	loop := func(max string) string {
		return "name: test\nsteps:\n  - id: cycle\n    loop:\n      max: " + max + "\n    steps:\n      - id: g\n" + members("        ")
	}
	for _, tc := range []struct {
		name, until, source string
		// iterations is how many passes of the group the recovering resume runs.
		iterations int
	}{
		{"top-level group", "g/ask", "name: test\nsteps:\n  - id: g\n" + members("    "), 1},
		{"group in a loop", "cycle/g/ask", loop("1"), 1},
		// R1-1: an iteration left that reaches the leaf again doesn't hide the
		// saved frame, which restarts the group in the saved iteration.
		{"group in a loop with an iteration left", "cycle/g/ask", loop("2"), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			sessionDir := t.TempDir()
			workflowPath := writeWorkflowFile(t, t.TempDir(), "test-v1.0.yaml", tc.source)
			// Calls: act, verify (fails, rewinds), act replay: interrupted.
			runInterrupted(t, workflowPath, sessionDir, &abortingRunner{
				mockRunner: mockRunner{results: []exec.ProcessResult{
					{ExitCode: 0, Stdout: claudeAgentOutput("opened (draft)")},
					{ExitCode: 1, Stderr: "not ready"},
				}},
				abortOnCall: 3,
			}, &Options{ProfileStore: testAgentProfileStore()})
			statePath := filepath.Join(sessionDir, "state.json")
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}

			refused := &mockRunner{}
			result, err := ResumeWorkflow(statePath, &Options{
				Until: tc.until, ProcessRunner: refused, GlobExpander: &mockGlob{}, Log: &mockLog{}, ProfileStore: testAgentProfileStore(),
			})
			if err == nil || !strings.Contains(err.Error(), "repair") {
				t.Fatalf("ResumeWorkflow(--until %s) = (%q, %v), want a repair refusal", tc.until, result, err)
			}
			if len(refused.calls) != 0 {
				t.Fatalf("a refused resume ran %v", refused.calls)
			}
			if after, err := os.ReadFile(statePath); err != nil || string(after) != string(before) {
				t.Fatalf("a refused resume changed state.json (err %v)", err)
			}

			// Each pass runs act, verify, ask and sibling.
			var results []exec.ProcessResult
			for range tc.iterations {
				results = append(results, exec.ProcessResult{Stdout: claudeAgentOutput("opened (ready)")}, exec.ProcessResult{Stdout: "pr is open"}, exec.ProcessResult{}, exec.ProcessResult{})
			}
			resumed := &mockRunner{results: results}
			result, err = ResumeWorkflow(statePath, &Options{
				ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{}, ProfileStore: testAgentProfileStore(),
			})
			if err != nil || result != ResultSuccess {
				t.Fatalf("ResumeWorkflow() = (%q, %v), want success", result, err)
			}
			if len(resumed.calls) != 4*tc.iterations {
				t.Fatalf("resumed calls = %v, want act, verify, ask, sibling %d times", resumed.calls, tc.iterations)
			}
		})
	}
}

// E3 and #94 (R1-2): a container on the leaf's path that completed in the
// saved position is past the leaf, as normal resume reads it, even when it
// was skipped and saved no member. Resume refuses the --until before any step
// runs, and a resume without it continues after the container.
func TestResumeNestedUntilRefusedPastCompletedGroup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sessionDir := t.TempDir()
	workflowPath := writeWorkflowFile(t, t.TempDir(), "flow-v1.0.yaml", "name: flow\nsteps:\n  - id: outer\n    steps:\n"+
		"      - id: prep\n        command: echo prep\n"+
		"      - id: g\n        skip_if: previous_success\n        steps:\n          - id: ask\n            command: echo ask\n          - id: sibling\n            command: echo sibling\n"+
		"      - id: after\n        command: echo after\n  - id: last\n    command: echo last\n")
	// Calls: prep, then after: interrupted, so the saved position is g, done.
	runInterrupted(t, workflowPath, sessionDir, &abortingRunner{abortOnCall: 2}, &Options{})
	statePath := filepath.Join(sessionDir, "state.json")
	state, err := stateio.ReadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if n := state.CurrentStep.Nested; n == nil || n.Child == nil || n.Child.StepID != "g" || !n.Child.Completed {
		t.Fatalf("saved position = %+v, want outer at g, completed", n)
	}

	refused := &mockRunner{}
	result, err := ResumeWorkflow(statePath, &Options{Until: "outer/g/ask", ProcessRunner: refused, GlobExpander: &mockGlob{}, Log: &mockLog{}})
	if err == nil || !strings.Contains(err.Error(), "already past") {
		t.Fatalf("ResumeWorkflow(--until outer/g/ask) = (%q, %v), want an already past refusal", result, err)
	}
	if len(refused.calls) != 0 {
		t.Fatalf("a refused resume ran %v", commands(refused))
	}

	recovered := &mockRunner{}
	result, err = ResumeWorkflow(statePath, &Options{ProcessRunner: recovered, GlobExpander: &mockGlob{}, Log: &mockLog{}})
	if got := strings.Join(commands(recovered), ","); err != nil || result != ResultSuccess || got != "echo after,echo last" {
		t.Fatalf("ResumeWorkflow() = (%q, %v), commands %s; want success with echo after,echo last", result, err, got)
	}
}
