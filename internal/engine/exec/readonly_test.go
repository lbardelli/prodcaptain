package exec

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
)

// readOnlyRunner is a read-only agent: before answering it runs work in the
// worktree, then prints a stream whose init event lists tools.
type readOnlyRunner struct {
	mockRunner
	worktree string
	work     func(worktree string)
	tools    string // the init event's tools, as JSON
	result   string // the result event
}

func (r *readOnlyRunner) RunAgent(o *AgentProcessOptions) (ProcessResult, error) {
	r.calls = append(r.calls, o.Args)
	if r.work != nil {
		r.work(r.worktree)
	}
	stdout := `{"type":"system","subtype":"init","tools":` + r.tools + "}\n" + r.result + "\n"
	return ProcessResult{Started: true, Stdout: stdout}, nil
}

const readOnlyTools = `["Read","Grep","Glob","StructuredOutput"]`

// readOnlyStep is a reviewer step of a run in a git worktree, which answers
// to answer.json, with an earlier attempt's answer still there.
func readOnlyStep(t *testing.T) (*model.Step, *model.ExecutionContext, string) {
	t.Helper()
	dir := t.TempDir()
	worktree := filepath.Join(dir, "worktree")
	for _, args := range [][]string{{"init", "-q", worktree}, {"-C", worktree, "commit", "-q", "--allow-empty", "-m", "first"}} {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	schema := filepath.Join(dir, "findings.json")
	answer := filepath.Join(dir, "run", "answer.json")
	for path, text := range map[string]string{schema: `{"type":"object"}`, answer: `{"stale":true}`} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := makeCtx()
	ctx.WorkingDir, ctx.ProjectRoot, ctx.SessionDir = worktree, worktree, filepath.Join(dir, "run")
	ctx.Params["run"] = filepath.Join(dir, "run")
	ctx.ReadOnlyDeny = []string{filepath.Join(dir, "home", ".ssh")}
	ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{"reviewer": {DefaultMode: "autonomous", CLI: "claude"}}}
	step := &model.Step{
		ID: "review", Agent: "reviewer", Mode: model.ModeAutonomous, AutonomousBackend: "headless", Session: model.SessionNew,
		Prompt: "review", ReadOnly: &model.ReadOnly{Schema: schema, Answer: "{{run}}/answer.json"},
	}
	return step, ctx, answer
}

// A read-only step runs the read-only role's arguments and writes its answer;
// one that wrote to the worktree, ran with other tools or gave no answer
// fails, and leaves no answer, not even an earlier attempt's (P7).
func TestReadOnlyStep(t *testing.T) {
	answered := `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":{"findings":[]}}`
	for _, tc := range []struct {
		name   string
		runner readOnlyRunner
		reason string // "" when the step succeeds
	}{
		{"answers", readOnlyRunner{tools: readOnlyTools, result: answered}, ""},
		{"wrote a file", readOnlyRunner{tools: readOnlyTools, result: answered, work: func(w string) {
			_ = os.WriteFile(filepath.Join(w, "x.md"), []byte("x\n"), 0o600)
		}}, "permission_violation: the worktree's git status changed"},
		{"committed", readOnlyRunner{tools: readOnlyTools, result: answered, work: func(w string) {
			_ = exec.Command("git", "-C", w, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "moved").Run()
		}}, "permission_violation: HEAD moved"},
		{"ran with Bash", readOnlyRunner{tools: `["Read","Grep","Glob","Bash","StructuredOutput"]`, result: answered}, "permission_violation: the session's tools are"},
		{"gave no answer", readOnlyRunner{tools: readOnlyTools, result: `{"type":"result","subtype":"success","is_error":false,"result":"done"}`}, "gave no answer to --json-schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ctx, answer := readOnlyStep(t)
			runner := tc.runner
			runner.worktree = ctx.WorkingDir

			outcome, err := ExecuteAgentStep(step, ctx, &runner, &mockLogger{})
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Join(runner.calls[0], "\n")
			for _, w := range []string{"--tools\nRead,Grep,Glob\n", "--json-schema\n", "--no-session-persistence\n", "--permission-mode\ndontAsk\n", ".ssh"} {
				if !strings.Contains(args, w) {
					t.Errorf("the arguments lack %q:\n%s", w, args)
				}
			}
			got, readErr := os.ReadFile(answer)
			if tc.reason == "" {
				if outcome != OutcomeSuccess || readErr != nil || string(got) != `{"findings":[]}` {
					t.Fatalf("outcome %s, answer %q (%v); want success and the structured answer", outcome, got, readErr)
				}
				return
			}
			if outcome != OutcomeFailed || ctx.LastFailure == nil || !strings.Contains(ctx.LastFailure.Stderr, tc.reason) {
				t.Fatalf("outcome %s, failure %+v; want failed with %q", outcome, ctx.LastFailure, tc.reason)
			}
			if !os.IsNotExist(readErr) {
				t.Errorf("a failed read-only step left an answer: %q", got)
			}
		})
	}
}

// A read-only step's session is never persisted, so a later step that
// resumes a session never takes it.
func TestReadOnlyStepLeavesNoSessionToResume(t *testing.T) {
	step, ctx, _ := readOnlyStep(t)
	ctx.LastSessionStepID = "implement"
	runner := readOnlyRunner{tools: readOnlyTools, result: `{"type":"result","subtype":"success","structured_output":{}}`, worktree: ctx.WorkingDir}
	if outcome, err := ExecuteAgentStep(step, ctx, &runner, &mockLogger{}); outcome != OutcomeSuccess || err != nil {
		t.Fatalf("outcome %s, %v", outcome, err)
	}
	if ctx.LastSessionStepID != "implement" {
		t.Errorf("the session to resume is %q's, want implement's", ctx.LastSessionStepID)
	}
}

// read_only is only for a headless agent step with a session of its own.
func TestReadOnlyStepValidation(t *testing.T) {
	ro := &model.ReadOnly{Schema: "/s.json", Answer: "/a.json"}
	base := model.Step{ID: "r", Agent: "reviewer", Prompt: "p", Mode: model.ModeAutonomous, AutonomousBackend: "headless", Session: model.SessionNew, ReadOnly: ro}
	if err := base.Validate(nil); err != nil {
		t.Fatalf("a valid read-only step: %v", err)
	}
	for name, change := range map[string]func(*model.Step){
		"builtin":     func(s *model.Step) { *s = model.Step{ID: "r", Builtin: "review.select", ReadOnly: ro} },
		"interactive": func(s *model.Step) { s.Mode, s.AutonomousBackend = model.ModeInteractive, "" },
		"resume":      func(s *model.Step) { s.Agent, s.Session = "", model.SessionResume },
		"tools":       func(s *model.Step) { s.Tools = model.RunnerTools{model.RunnerToolCheck} },
		"no answer":   func(s *model.Step) { s.ReadOnly = &model.ReadOnly{Schema: "/s.json"} },
	} {
		s := base
		change(&s)
		if err := s.Validate(nil); err == nil || !strings.Contains(err.Error(), "read_only") {
			t.Errorf("%s: Validate = %v, want a read_only error", name, err)
		}
	}
}
