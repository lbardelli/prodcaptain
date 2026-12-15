package runner

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/stateio"
)

const pinnedProfileWorkflow = `name: pinned
steps:
  - id: implement
    agent: implementor
    session: new
    mode: autonomous
    prompt: Implement it.
  - id: gate
    command: false
  - id: polish
    session: resume
    prompt: Polish it.
  - id: review
    agent: implementor
    session: new
    mode: autonomous
    prompt: Review it.
`

func implementorProfiles(cli, modelName string) *config.Config {
	return &config.Config{
		ActiveAgents: map[string]*config.Agent{
			"implementor": {DefaultMode: "autonomous", CLI: cli, Model: modelName},
		},
	}
}

// interruptPinnedRun runs the pinned workflow until the gate fails, after the
// implementor session is saved, and returns the session directory.
func interruptPinnedRun(t *testing.T) (sessionDir, workflowPath string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	workflowPath = writeWorkflowFile(t, t.TempDir(), "pinned-v1.0.yaml", pinnedProfileWorkflow)
	workflow, err := loader.LoadWorkflow(workflowPath, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sessionDir = t.TempDir()
	first := &mockRunner{results: []exec.ProcessResult{{ExitCode: 0}, {ExitCode: 1}}}
	handle, err := PrepareRun(&workflow, nil, &Options{
		WorkflowFile: workflowPath, SessionDir: sessionDir,
		ProfileStore:  implementorProfiles("claude", "sonnet"),
		ProcessRunner: first, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil {
		t.Fatalf("PrepareRun() error = %v", err)
	}
	if result := ExecuteFromHandle(handle, nil); result != ResultFailed {
		t.Fatalf("initial result = %q, want failure at the gate", result)
	}
	return sessionDir, workflowPath
}

// The run's pins are the only source of its agents (E11): a resume runs the
// provider and model the caller gives it, whatever the first run used.
func TestResumeUsesThePinsItIsGiven(t *testing.T) {
	sessionDir, _ := interruptPinnedRun(t)
	sessionID := savedSessionID(t, sessionDir)
	resumed := &mockRunner{}
	handle, err := PrepareResume(filepath.Join(sessionDir, "state.json"), &Options{
		ProfileStore:  implementorProfiles("claude", "opus"),
		ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{},
	})
	if err != nil {
		t.Fatalf("PrepareResume() error = %v", err)
	}
	if result := ExecuteFromHandle(handle, nil); result != ResultSuccess {
		t.Fatalf("resumed result = %q, want success", result)
	}
	calls := agentCallsOf(resumed)
	if len(calls) != 2 {
		t.Fatalf("resumed agent calls = %q, want polish and review", calls)
	}
	if polish := calls[0]; !containsSeq(polish, "--resume", sessionID) {
		t.Fatalf("polish args = %q, want the saved session", polish)
	}
	if review := calls[1]; review[0] != "claude" || !containsSeq(review, "--model", "opus") {
		t.Fatalf("review args = %q, want claude --model opus", review)
	}
}

func TestResumeFailsWithoutAPinForItsRole(t *testing.T) {
	sessionDir, _ := interruptPinnedRun(t)

	resumed := &mockRunner{}
	log := &mockLog{}
	handle, err := PrepareResume(filepath.Join(sessionDir, "state.json"), &Options{
		ProfileStore: &config.Config{
			ActiveAgents: map[string]*config.Agent{
				"reviewer": {DefaultMode: "autonomous", CLI: "codex"},
			},
		},
		ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: log,
	})
	if err != nil {
		t.Fatalf("PrepareResume() error = %v", err)
	}
	if result := ExecuteFromHandle(handle, nil); result != ResultFailed {
		t.Fatalf("resumed result = %q, want failure", result)
	}
	if calls := agentCallsOf(resumed); len(calls) != 0 {
		t.Fatalf("resumed agent calls = %q, want none", calls)
	}
	want := `agent "implementor" is not pinned for this run`
	if !slices.ContainsFunc(log.lines, func(line string) bool { return strings.Contains(line, want) }) {
		t.Fatalf("log lines = %q, want an error containing %q", log.lines, want)
	}
}

func agentCallsOf(r *mockRunner) [][]string {
	var calls [][]string
	for _, call := range r.calls {
		if len(call) > 0 && call[0] != "sh" {
			calls = append(calls, call)
		}
	}
	return calls
}

func containsSeq(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

// savedSessionID returns the session ID the interrupted run saved for the
// implement step.
func savedSessionID(t *testing.T, sessionDir string) string {
	t.Helper()
	state, err := stateio.ReadState(filepath.Join(sessionDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if state.CurrentStep.Nested == nil || state.CurrentStep.Nested.SessionIDs["implement"] == "" {
		t.Fatalf("state has no saved implement session: %#v", state.CurrentStep)
	}
	return state.CurrentStep.Nested.SessionIDs["implement"]
}
