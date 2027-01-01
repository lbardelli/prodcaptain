package exec

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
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
	exit     int    // the exit code
	startErr error  // the process's start error: no session runs
}

func (r *readOnlyRunner) RunAgent(o *AgentProcessOptions) (ProcessResult, error) {
	r.calls = append(r.calls, o.Args)
	if r.startErr != nil {
		return ProcessResult{}, r.startErr
	}
	if r.work != nil {
		r.work(r.worktree)
	}
	stdout := `{"type":"system","subtype":"init","tools":` + r.tools + "}\n" + r.result + "\n"
	return ProcessResult{Started: true, Stdout: stdout, ExitCode: r.exit}, nil
}

const readOnlyTools = `["Read","Grep","Glob","StructuredOutput"]`

// validFindings is an answer that meets the findings schema.
const validFindings = `{"reviewed":null,"findings":[],"assumptions":[],"follow_ups":[],"reported_problems":[]}`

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
	findings, err := fs.ReadFile(prodcaptain.Content, "schemas/findings.json")
	if err != nil {
		t.Fatal(err)
	}
	schema := filepath.Join(dir, "run", "snapshot", "schemas", "findings.json")
	answer := filepath.Join(dir, "run", "answer.json")
	for path, text := range map[string]string{schema: string(findings), answer: `{"stale":true}`} {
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
	answered := `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + validFindings + `}`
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
		// The CLI's check of its output schema is not relied on.
		{"answered off its schema", readOnlyRunner{tools: readOnlyTools, result: `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":{"findings":"none"}}`},
			"the answer does not meet schema findings"},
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
				if outcome != OutcomeSuccess || readErr != nil || string(got) != validFindings {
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

// R2-1, P7: a read-only step that wrote, or ran with a tool able to, fails
// as a permission violation, which no warn_on_failure, warn_on_quota or
// continue_on_failure tolerates: the run never goes on past the write. Its
// other failures, as no answer, stay warnings.
func TestReadOnlyStepViolationIsNeverAWarning(t *testing.T) {
	answered := `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + validFindings + `}`
	for _, tc := range []struct {
		name      string
		runner    readOnlyRunner
		tolerated bool
	}{
		{"wrote a file", readOnlyRunner{tools: readOnlyTools, result: answered, work: func(w string) {
			_ = os.WriteFile(filepath.Join(w, "x.md"), []byte("x\n"), 0o600)
		}}, false},
		{"ran with Bash", readOnlyRunner{tools: `["Read","Grep","Glob","Bash","StructuredOutput"]`, result: answered}, false},
		// R2-1, round 4: a turn that ran with Bash and then failed broke the
		// rule too; one that failed with its tools read-only is a failure.
		{"ran with Bash and exited 1", readOnlyRunner{tools: `["Read","Grep","Glob","Bash","StructuredOutput"]`, result: `{"type":"result","subtype":"error_during_execution","is_error":true}`, exit: 1}, false},
		{"exited 1 with read-only tools", readOnlyRunner{tools: readOnlyTools, result: `{"type":"result","subtype":"error_during_execution","is_error":true}`, exit: 1}, true},
		{"gave no answer", readOnlyRunner{tools: readOnlyTools, result: `{"type":"result","subtype":"success","is_error":false,"result":"done"}`}, true},
		// R2-1: a write no check could rule out is never tolerated.
		{"left a worktree whose state can't be read", readOnlyRunner{tools: readOnlyTools, result: answered, work: func(w string) {
			_ = os.RemoveAll(filepath.Join(w, ".git"))
		}}, false},
		// R1-1: a CLI whose process never started ran no session, as a
		// missing CLI runs none: the step's own flow control decides.
		{"its CLI's process never started", readOnlyRunner{startErr: errors.New("fork/exec claude: exec format error")}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ctx, _ := readOnlyStep(t)
			step.WarnOnFailure, step.WarnOnQuota, step.ContinueOnFailure = true, true, true
			runner := tc.runner
			runner.worktree = ctx.WorkingDir

			outcome, err := RunClassified(ctx, func() (StepOutcome, error) { return ExecuteAgentStep(step, ctx, &runner, &mockLogger{}) })
			if err != nil {
				t.Fatal(err)
			}
			if outcome != OutcomeFailed {
				t.Fatalf("outcome %s; want failed", outcome)
			}
			if got := ToleratedFailure(ctx, step, outcome); got != tc.tolerated {
				t.Errorf("tolerated = %v with failure kind %q; want %v", got, ctx.StepFailure.Kind, tc.tolerated)
			}
			if violation := ctx.StepFailure.Kind == model.FailurePermission; violation == tc.tolerated {
				t.Errorf("failure kind %q; want a permission violation %v", ctx.StepFailure.Kind, !tc.tolerated)
			}
		})
	}
}

// A read-only step that fails before its session starts, as when its CLI
// can't launch or its agent has no profile, leaves no answer either: not the
// earlier attempt's, which a later step would take as this one's (#68).
func TestReadOnlyStepFailingBeforeItsSessionLeavesNoAnswer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(ctx *model.ExecutionContext)
	}{
		{"the launch check fails", func(ctx *model.ExecutionContext) {
			ctx.AgentLaunch = func(context.Context, string) (model.AgentLaunch, error) {
				return model.AgentLaunch{}, errors.New("claude is not installed")
			}
		}},
		{"the agent has no profile", func(ctx *model.ExecutionContext) {
			ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ctx, answer := readOnlyStep(t)
			tc.setup(ctx)
			staged := answer + ".staged"
			if err := os.WriteFile(staged, []byte(`{"stale":true}`), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := readOnlyRunner{tools: readOnlyTools, worktree: ctx.WorkingDir}

			outcome, err := ExecuteAgentStep(step, ctx, &runner, &mockLogger{})
			if err != nil {
				t.Fatal(err)
			}
			if outcome != OutcomeFailed || len(runner.calls) != 0 {
				t.Fatalf("outcome %s after %d launches; want failed, and no session", outcome, len(runner.calls))
			}
			for _, path := range []string{answer, staged} {
				if got, err := os.ReadFile(path); !os.IsNotExist(err) {
					t.Errorf("the step left the earlier attempt's answer %s: %q", path, got)
				}
			}
		})
	}
}

// R1-2: a read-only session that hit its account's usage limit and also
// changed the worktree fails on the change, never as quota, so the run fails
// instead of parking to resume past the write; the same limit with no change
// is still quota.
func TestReadOnlyStepQuotaWithAWriteFails(t *testing.T) {
	limited := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797627600,"rateLimitType":"seven_day"}}` + "\n" +
		`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}`
	for _, tc := range []struct {
		name  string
		write bool
		kind  model.FailureKind
	}{
		// A permission violation, which no warning tolerates (R2-1).
		{"with a write", true, model.FailurePermission},
		{"without one", false, model.FailureQuota},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ctx, _ := readOnlyStep(t)
			runner := readOnlyRunner{tools: readOnlyTools, result: limited, exit: 1, worktree: ctx.WorkingDir}
			if tc.write {
				runner.work = func(w string) { _ = os.WriteFile(filepath.Join(w, "x.md"), []byte("x\n"), 0o600) }
			}
			outcome, err := runClassified(ctx, func() (StepOutcome, error) { return ExecuteAgentStep(step, ctx, &runner, &mockLogger{}) })
			if err != nil || outcome != OutcomeFailed {
				t.Fatalf("outcome %s, %v; want failed", outcome, err)
			}
			if ctx.StepFailure.Kind != tc.kind {
				t.Fatalf("failure kind %q, want %q", ctx.StepFailure.Kind, tc.kind)
			}
			if tc.write && (ctx.LastFailure == nil || !strings.Contains(ctx.LastFailure.Stderr, "permission_violation: the worktree's git status changed")) {
				t.Fatalf("failure %+v; want the worktree change named", ctx.LastFailure)
			}
		})
	}
}

// codexAnswerRunner is a read-only Codex: it writes answer to the file its -o
// names, then completes its turn.
type codexAnswerRunner struct {
	mockRunner
	answer string
	output string // the -o file
}

func (r *codexAnswerRunner) RunAgent(o *AgentProcessOptions) (ProcessResult, error) {
	r.calls = append(r.calls, o.Args)
	if i := slices.Index(o.Args, "-o"); i >= 0 && i+1 < len(o.Args) {
		r.output = o.Args[i+1]
		_ = os.WriteFile(r.output, []byte(r.answer), 0o600)
	}
	stdout := `{"type":"thread.started","thread_id":"019dc6a3-68a4-7751-8c3a-43c3c84a24ba"}` + "\n" +
		`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"reviewed"}}` + "\n" +
		`{"type":"turn.completed","usage":{"input_tokens":1}}` + "\n"
	return ProcessResult{Started: true, Stdout: stdout}, nil
}

// Codex writes its answer to a file of its own, and the step's answer path
// holds only an answer that passed every check: one off its schema is never
// left there, and the staged file never outlives the step.
func TestReadOnlyStepCodexStagesItsAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		ok           bool
	}{
		{"answers", validFindings, true},
		{"answered off its schema", `{"findings":"none"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ctx, answer := readOnlyStep(t)
			ctx.ProfileStore = &config.Config{ActiveAgents: map[string]*config.Agent{"reviewer": {DefaultMode: "autonomous", CLI: "codex"}}}
			runner := codexAnswerRunner{answer: tc.answer}
			outcome, err := ExecuteAgentStep(step, ctx, &runner, &mockLogger{})
			if err != nil {
				t.Fatal(err)
			}
			if runner.output == "" || runner.output == answer {
				t.Fatalf("codex -o is %q; want a staged file, not the answer path %s", runner.output, answer)
			}
			if _, err := os.Stat(runner.output); !os.IsNotExist(err) {
				t.Errorf("the staged answer %s outlived the step (%v)", runner.output, err)
			}
			got, readErr := os.ReadFile(answer)
			if tc.ok {
				if outcome != OutcomeSuccess || string(got) != validFindings {
					t.Fatalf("outcome %s, answer %q (%v); want success and the answer", outcome, got, readErr)
				}
				return
			}
			if outcome != OutcomeFailed || !os.IsNotExist(readErr) {
				t.Fatalf("outcome %s, answer %q (%v); want failed and no answer", outcome, got, readErr)
			}
		})
	}
}

// A change while another run holds the worktree's claim is that run's, not
// the read-only session's: the step answers. With no such run, or when the
// claim is the step's own run's, the change fails it.
func TestReadOnlyStepBesideAClaim(t *testing.T) {
	answered := `{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + validFindings + `}`
	for _, tc := range []struct {
		name   string
		holder string // the other run holding the claim, at the end
		ok     bool
	}{
		{"another run's claim", "run-edit", true},
		{"no other run's claim", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ctx, answer := readOnlyStep(t)
			holder := ""
			ctx.ClaimedByOther = func() string { return holder }
			runner := readOnlyRunner{tools: readOnlyTools, result: answered, worktree: ctx.WorkingDir, work: func(w string) {
				holder = tc.holder // the edit run claims the worktree and writes while the session reads
				_ = os.WriteFile(filepath.Join(w, "edited.md"), []byte("x\n"), 0o600)
			}}
			log := &mockLogger{}
			outcome, err := ExecuteAgentStep(step, ctx, &runner, log)
			if err != nil {
				t.Fatal(err)
			}
			got, readErr := os.ReadFile(answer)
			if !tc.ok {
				if outcome != OutcomeFailed || ctx.LastFailure == nil || !strings.Contains(ctx.LastFailure.Stderr, "permission_violation") || readErr == nil {
					t.Fatalf("outcome %s, failure %+v, answer %q; want permission_violation and no answer", outcome, ctx.LastFailure, got)
				}
				return
			}
			if outcome != OutcomeSuccess || string(got) != validFindings {
				t.Fatalf("outcome %s, answer %q (%v); want success and the answer", outcome, got, readErr)
			}
			if !slices.ContainsFunc(log.lines, func(l string) bool { return strings.Contains(l, "while run run-edit held its claim") }) {
				t.Errorf("log %q; want the change named as run-edit's", log.lines)
			}
		})
	}
}

// A read-only step's session is never persisted, so a later step that
// resumes a session never takes it.
func TestReadOnlyStepLeavesNoSessionToResume(t *testing.T) {
	step, ctx, _ := readOnlyStep(t)
	ctx.LastSessionStepID = "implement"
	runner := readOnlyRunner{tools: readOnlyTools, result: `{"type":"result","subtype":"success","structured_output":` + validFindings + `}`, worktree: ctx.WorkingDir}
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

// R2-1 (#68): a read-only step's permission violation ends neither a loop as
// a success, through a break_if on failure, nor leaves a rerun cycle budget
// to replay past the write; it stops both with its kind kept (P7).
func TestReadOnlyViolationStopsLoopsAndReplays(t *testing.T) {
	t.Run("a loop's break_if", func(t *testing.T) {
		iterCtx := makeCtx()
		iterCtx.StepFailure = model.StepFailure{Kind: model.FailurePermission}
		step := &model.Step{ID: "draft", Prompt: "p", BreakIf: "failure", WarnOnFailure: true}
		result, done := finishIterationBodyStep(iterCtx, "loop", intPtr(0), step, OutcomeFailed, func(*model.Step, bool) {})
		if !done || !result.failed || result.breakTriggered {
			t.Errorf("result %+v, done %v; want the loop failed, not broken out of", result, done)
		}
		if iterCtx.StepFailure.Kind != model.FailurePermission {
			t.Errorf("failure kind %q; want %q kept", iterCtx.StepFailure.Kind, model.FailurePermission)
		}
	})
	t.Run("a rerun cycle with budget left", func(t *testing.T) {
		ctx := makeCtx()
		ctx.AuditLogger = &mockAuditLogger{}
		ctx.StepFailure = model.StepFailure{Kind: model.FailurePermission}
		ctx.RepairFrame = &model.RepairFrame{CheckID: "check", Form: string(model.RepairRerun), Target: "draft", Budget: 3, Phase: model.RepairPhaseReplaying}
		if stop := AbsorbReplayFailure(ctx, &model.Step{ID: "check", Command: "check-it"}, "draft", OutcomeFailed); !stop {
			t.Fatal("the cycle goes on past the write; want it stopped")
		}
		if ctx.StepFailure.Kind != model.FailurePermission || ctx.RepairFrame.Phase != model.RepairPhaseFailed || ctx.PendingRewind != nil {
			t.Errorf("failure %q, frame %+v, rewind %+v; want the permission violation kept, the frame failed and no replay",
				ctx.StepFailure.Kind, ctx.RepairFrame, ctx.PendingRewind)
		}
	})
}
