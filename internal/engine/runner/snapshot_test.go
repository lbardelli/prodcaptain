package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
)

// snapshotWorkflow writes a run folder whose snapshot holds root, which calls
// the workflow at childRef, and child. It returns the root's path.
func snapshotWorkflow(t *testing.T, runDir, childRef string) string {
	t.Helper()
	snapshot := filepath.Join(runDir, stateio.SnapshotDir)
	if err := os.Mkdir(snapshot, 0o700); err != nil {
		t.Fatal(err)
	}
	writeWorkflowFile(t, snapshot, "child-v1.0.yaml", "name: child\nsteps:\n  - id: work\n    command: child\n")
	return writeWorkflowFile(t, snapshot, "root-v1.0.yaml",
		"name: root\nsteps:\n  - id: gate\n    command: gate\n  - id: call\n    workflow: "+childRef+"\n")
}

func runSnapshot(t *testing.T, runDir, root string, process *mockRunner, log *mockLog) (WorkflowResult, error) {
	t.Helper()
	workflow, err := loader.LoadWorkflow(root, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return RunWorkflow(&workflow, nil, &Options{
		WorkflowFile: root, SessionDir: runDir, ProcessRunner: process, GlobExpander: &mockGlob{}, Log: log,
	})
}

// A resume says when a sub-workflow of the snapshot changed, although the root
// workflow did not (E9).
func TestResumeNoticesAChangedSubWorkflowInTheSnapshot(t *testing.T) {
	for _, changed := range []bool{false, true} {
		runDir := t.TempDir()
		root := snapshotWorkflow(t, runDir, "child-v1.0.yaml")
		if result, err := runSnapshot(t, runDir, root, &mockRunner{results: []exec.ProcessResult{{ExitCode: 1}}}, &mockLog{}); err != nil || result != ResultFailed {
			t.Fatalf("first run = %v, %v; want a failure at the gate", result, err)
		}
		if changed {
			writeWorkflowFile(t, filepath.Dir(root), "child-v1.0.yaml", "name: child\nsteps:\n  - id: work\n    command: other\n")
		}
		log := &mockLog{}
		result, err := ResumeWorkflow(filepath.Join(runDir, "state.json"), &Options{ProcessRunner: &mockRunner{}, GlobExpander: &mockGlob{}, Log: log})
		if err != nil || result != ResultSuccess {
			t.Fatalf("resume = %v, %v", result, err)
		}
		if warned := strings.Contains(strings.Join(log.lines, "\n"), "workflows have changed"); warned != changed {
			t.Errorf("sub-workflow changed: %v, warned: %v", changed, warned)
		}
	}
}

func TestRunRefusesWorkflowsOutsideItsSnapshot(t *testing.T) {
	outside := writeWorkflowFile(t, t.TempDir(), "outside-v1.0.yaml", "name: outside\nsteps:\n  - id: work\n    command: outside\n")

	t.Run("root workflow", func(t *testing.T) {
		runDir := t.TempDir()
		snapshotWorkflow(t, runDir, "child-v1.0.yaml")
		process := &mockRunner{}
		if _, err := runSnapshot(t, runDir, outside, process, &mockLog{}); err == nil || !strings.Contains(err.Error(), "outside the run snapshot") || len(process.calls) != 0 {
			t.Fatalf("error = %v, calls = %v; want the run refused", err, process.calls)
		}
	})
	t.Run("sub-workflow", func(t *testing.T) {
		runDir := t.TempDir()
		ref, err := filepath.Rel(filepath.Join(runDir, stateio.SnapshotDir), outside)
		if err != nil {
			t.Fatal(err)
		}
		root := snapshotWorkflow(t, runDir, ref)
		process, log := &mockRunner{}, &mockLog{}
		result, err := runSnapshot(t, runDir, root, process, log)
		if err != nil || result != ResultFailed || len(process.calls) != 1 || !strings.Contains(strings.Join(log.lines, "\n"), "outside the run snapshot") {
			t.Fatalf("result = %v, %v, calls = %v, log = %v; want only the gate to run", result, err, process.calls, log.lines)
		}
	})
}

// The run executes the workflow its hash covers, not the parsed one a caller
// hands in, and a run that names no file of its snapshot does not start (E9).
func TestRunExecutesTheSnapshotsWorkflow(t *testing.T) {
	other := model.Workflow{Name: "other", Steps: []model.Step{{ID: "other", Command: "other"}}}

	runDir := t.TempDir()
	root := snapshotWorkflow(t, runDir, "child-v1.0.yaml")
	process := &mockRunner{}
	opts := &Options{WorkflowFile: root, SessionDir: runDir, ProcessRunner: process, GlobExpander: &mockGlob{}, Log: &mockLog{}}
	if result, err := RunWorkflow(&other, nil, opts); err != nil || result != ResultSuccess {
		t.Fatalf("run = %v, %v", result, err)
	}
	if got := fmt.Sprint(process.calls); !strings.Contains(got, "gate") || !strings.Contains(got, "child") || strings.Contains(got, "other") {
		t.Errorf("ran %s, want the snapshot's gate and child", got)
	}

	runDir = t.TempDir()
	snapshotWorkflow(t, runDir, "child-v1.0.yaml")
	process = &mockRunner{}
	opts = &Options{SessionDir: runDir, ProcessRunner: process, GlobExpander: &mockGlob{}, Log: &mockLog{}}
	if _, err := RunWorkflow(&other, nil, opts); err == nil || !strings.Contains(err.Error(), "names no workflow file") || len(process.calls) != 0 {
		t.Errorf("without a workflow file: error = %v, calls = %v; want the run refused", err, process.calls)
	}
}

// --until is checked against the snapshot's sub-workflows only, before any
// step starts.
func TestUntilRefusesASubWorkflowOutsideTheSnapshot(t *testing.T) {
	outside := writeWorkflowFile(t, t.TempDir(), "outside-v1.0.yaml", "name: outside\nsteps:\n  - id: work\n    command: outside\n")
	runDir := t.TempDir()
	ref, err := filepath.Rel(filepath.Join(runDir, stateio.SnapshotDir), outside)
	if err != nil {
		t.Fatal(err)
	}
	root := snapshotWorkflow(t, runDir, ref)
	workflow, err := loader.LoadWorkflow(root, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	process := &mockRunner{}
	_, err = RunWorkflow(&workflow, nil, &Options{
		WorkflowFile: root, SessionDir: runDir, Until: "call/work", ProcessRunner: process, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err == nil || !strings.Contains(err.Error(), "outside the run snapshot") || len(process.calls) != 0 {
		t.Fatalf("error = %v, calls = %v; want the run refused before its first step", err, process.calls)
	}
	saved := &model.NestedStepState{StepID: "call", Child: &model.NestedStepState{StepID: "work"}}
	if _, err := nestedUntilCheck(workflow.Steps, runDir, root, []string{"call", "work"}, saved); err == nil || !strings.Contains(err.Error(), "outside the run snapshot") {
		t.Fatalf("resume check error = %v, want the sub-workflow refused", err)
	}
}

// A resume that finds its workflows changed while it was being prepared runs
// nothing, because its resume point came from the old ones. Trying again runs
// the changed workflow under its own hash (E9).
func TestResumeRefusesWorkflowsChangedWhilePreparing(t *testing.T) {
	for _, withSnapshot := range []bool{true, false} {
		t.Run(fmt.Sprintf("snapshot %v", withSnapshot), func(t *testing.T) {
			runDir, folder := t.TempDir(), t.TempDir()
			if withSnapshot {
				folder = filepath.Join(runDir, stateio.SnapshotDir)
				if err := os.Mkdir(folder, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			root := writeWorkflowFile(t, folder, "root-v1.0.yaml", "name: root\nsteps:\n  - id: gate\n    command: old\n")
			if result, err := runSnapshot(t, runDir, root, &mockRunner{results: []exec.ProcessResult{{ExitCode: 1}}}, &mockLog{}); err != nil || result != ResultFailed {
				t.Fatalf("first run = %v, %v; want a failure at the gate", result, err)
			}
			statePath := filepath.Join(runDir, "state.json")
			process := &mockRunner{}
			opts := &Options{ProcessRunner: process, GlobExpander: &mockGlob{}, Log: &mockLog{}, BeforeResumeLock: func() {
				writeWorkflowFile(t, folder, "root-v1.0.yaml", "name: root\nsteps:\n  - id: gate\n    command: new\n")
			}}
			if _, err := ResumeWorkflow(statePath, opts); !errors.Is(err, ErrWorkflowsChanged) || len(process.calls) != 0 {
				t.Fatalf("resume = %v, calls = %v; want it refused", err, process.calls)
			}

			result, err := ResumeWorkflow(statePath, opts)
			if got := fmt.Sprint(process.calls); err != nil || result != ResultSuccess || !strings.Contains(got, "new") || strings.Contains(got, "old") {
				t.Fatalf("second resume = %v, %v, ran %s; want the changed workflow", result, err, got)
			}
			want, err := stateio.WorkflowHash(runDir, root)
			if err != nil {
				t.Fatal(err)
			}
			if state, err := stateio.ReadState(statePath); err != nil || state.WorkflowHash != want {
				t.Fatalf("recorded hash = %q, %v; want %q", state.WorkflowHash, err, want)
			}
		})
	}
}

// cancelingRunner cancels the run while its first process runs.
type cancelingRunner struct {
	mockRunner
	cancel context.CancelFunc
}

func (r *cancelingRunner) RunShell(cmd string, capture bool, workdir string) (exec.ProcessResult, error) {
	r.cancel()
	_, _ = r.mockRunner.RunShell(cmd, capture, workdir)
	return exec.ProcessResult{Started: true, ExitCode: -1}, exec.ErrRunInterrupted
}

// A canceled run stops: it is neither failed nor completed, a step that
// tolerates failure does not swallow it, and no later step starts (E7).
func TestCanceledRunStopsInsteadOfFailing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir, runDir := t.TempDir(), t.TempDir()
	path := writeWorkflowFile(t, dir, "stop-v1.0.yaml", "name: stop\nsteps:\n  - id: first\n    command: first\n    continue_on_failure: true\n  - id: second\n    command: second\n")
	workflow, err := loader.LoadWorkflow(path, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	process := &cancelingRunner{cancel: cancel}
	result, err := RunWorkflow(&workflow, nil, &Options{
		WorkflowFile: path, SessionDir: runDir, Context: ctx, ProcessRunner: process, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil || result != ResultStopped || len(process.calls) != 1 {
		t.Fatalf("result = %v, %v, calls = %v; want the run stopped in its first step", result, err, process.calls)
	}

	resumed := &mockRunner{}
	if result, err := ResumeWorkflow(filepath.Join(runDir, "state.json"), &Options{ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{}}); err != nil || result != ResultSuccess || len(resumed.calls) != 2 {
		t.Fatalf("resume = %v, %v, calls = %v; want both steps to run", result, err, resumed.calls)
	}
}
