package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
)

// claudeQuotaStdout is how Claude ends a turn on its account's usage limit:
// a rejected rate limit, which its adapter classifies as a structured quota.
const claudeQuotaStdout = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797627600,"rateLimitType":"seven_day"}}
{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}
`

// claudeModelRefusedStdout and claudeModelRefusedStderr are how the pinned
// Claude Code ends a turn whose model it doesn't know (#93).
const (
	claudeModelRefusedStdout = `{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","result":"There's an issue with the selected model (gpt-5.6-terra). It may not exist or you may not have access to it. Run --model to pick a different model."}
`
	claudeModelRefusedStderr = `[claude-code:unrecognized_model] {"model":"gpt-5.6-terra","query_source":"sdk"}
`
)

// R1-1, ADR-008: a quota failure stops the run at its step whatever the
// step's or its container's continue_on_failure or warn_on_failure says, at
// the top level and inside a group, a loop and a sub-workflow. The step
// stays incomplete: nothing after it runs, and resume runs it again. So does
// a model the CLI refused (#93): the run fails with the resume that pins the
// role to another model, and that resume runs the step on the new model.
func TestQuotaFailureBlocksWhateverTolerance(t *testing.T) {
	failures := []struct {
		name           string
		result         exec.ProcessResult
		kind           model.FailureKind
		pinned, resume string // the role's model as the run pins it, then as the resume does
	}{
		{"quota", exec.ProcessResult{Started: true, ExitCode: 1, Stdout: claudeQuotaStdout}, model.FailureQuota, "", ""},
		{"model refused", exec.ProcessResult{Started: true, ExitCode: 1, Stdout: claudeModelRefusedStdout, Stderr: claudeModelRefusedStderr}, model.FailureModel, "gpt-5.6-terra", "claude-opus-5-5"},
	}
	for _, f := range failures {
		t.Run(f.name, func(t *testing.T) { testStopFailureBlocks(t, f.result, f.kind, f.pinned, f.resume) })
	}
}

// store is the profile store of a run whose test-agent role runs Claude on
// the given model.
func store(model string) *config.Config {
	return &config.Config{ActiveAgents: map[string]*config.Agent{"test-agent": {CLI: "claude", Model: model}}}
}

func testStopFailureBlocks(t *testing.T, failed exec.ProcessResult, kind model.FailureKind, pinned, resume string) {
	const act = `    agent: test-agent
    session: new
    mode: autonomous
    prompt: work
`
	tolerances := map[string]string{"continue_on_failure": "    continue_on_failure: true\n", "warn_on_failure": "    warn_on_failure: true\n"}
	for name, tolerance := range tolerances {
		indent := func(s string) string { return strings.ReplaceAll(s, "\n    ", "\n        ") }
		layouts := []struct {
			name  string
			files map[string]string
		}{
			{"top level", map[string]string{
				"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: act\n" + act + tolerance + "  - id: after\n    command: echo AFTER\n",
			}},
			{"group", map[string]string{
				"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: g\n    steps:\n      - id: act\n    " + indent(act+tolerance) + "      - id: inner-after\n        command: echo AFTER\n  - id: after\n    command: echo AFTER\n",
			}},
			{"tolerant group", map[string]string{
				"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: g\n" + tolerance + "    steps:\n      - id: act\n    " + indent(act) + "  - id: after\n    command: echo AFTER\n",
			}},
			{"loop", map[string]string{
				"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: l\n    loop:\n      max: 1\n    steps:\n      - id: act\n    " + indent(act+tolerance) + "      - id: inner-after\n        command: echo AFTER\n  - id: after\n    command: echo AFTER\n",
			}},
			// R1-1 (round 4): a break_if that a failure would meet doesn't end
			// the loop as a success past a quota failure.
			{"loop with break_if: failure", map[string]string{
				"flow-v1.0.yaml": "name: flow\nsteps:\n  - id: l\n    loop:\n      max: 2\n    steps:\n      - id: act\n    " + indent(act+tolerance+"    break_if: failure\n") + "      - id: inner-after\n        command: echo AFTER\n        break_if: success\n  - id: after\n    command: echo AFTER\n",
			}},
			{"sub-workflow", map[string]string{
				"flow-v1.0.yaml":  "name: flow\nsteps:\n  - id: sub\n    workflow: child-v1.0.yaml\n" + tolerance + "  - id: after\n    command: echo AFTER\n",
				"child-v1.0.yaml": "name: child\nsteps:\n  - id: act\n" + act + tolerance + "  - id: inner-after\n    command: echo AFTER\n",
			}},
		}
		for _, layout := range layouts {
			t.Run(name+"/"+layout.name, func(t *testing.T) {
				t.Setenv("HOME", t.TempDir())
				dir := t.TempDir()
				for file, body := range layout.files {
					writeWorkflowFile(t, dir, file, body)
				}
				path := filepath.Join(dir, "flow-v1.0.yaml")
				w, err := loader.LoadWorkflow(path, loader.Options{})
				if err != nil {
					t.Fatal(err)
				}
				runDir := t.TempDir()
				limited := &mockRunner{results: []exec.ProcessResult{failed}}
				result, err := RunWorkflow(&w, map[string]string{}, &Options{
					WorkflowFile: path, SessionDir: runDir, ProcessRunner: limited,
					GlobExpander: &mockGlob{}, Log: &mockLog{}, ProfileStore: store(pinned),
				})
				if err != nil || result != ResultFailed {
					t.Fatalf("run = %s, %v; want failed", result, err)
				}
				if len(limited.calls) != 1 {
					t.Fatalf("the run went on past the %s failure, or ran the step again: %v", kind, limited.calls)
				}
				state, err := stateio.ReadState(filepath.Join(runDir, "state.json"))
				if err != nil {
					t.Fatal(err)
				}
				if state.FailureKind != kind {
					t.Fatalf("failure kind = %q, want %q", state.FailureKind, kind)
				}
				if kind == model.FailureModel {
					wantReason := "the CLI refused " + pinned + ", the model of the role test-agent"
					wantNext := "prodcaptain resume " + filepath.Base(runDir) + " --role test-agent --model <model>"
					if !strings.Contains(state.FailureReason, "(model_refused): "+wantReason) || !strings.Contains(state.FailureReason, "issue with the selected model") || state.FailureNext != wantNext {
						t.Fatalf("failure = %q, next %q; want a reason that says %q in the CLI's words, and next %q", state.FailureReason, state.FailureNext, wantReason, wantNext)
					}
				}
				events, err := os.ReadFile(filepath.Join(runDir, "events.jsonl"))
				if err != nil || strings.Contains(string(events), `"status":"warning"`) || state.WarningCount != 0 {
					t.Fatalf("the quota failure was recorded as a warning (%d, %v):\n%s", state.WarningCount, err, events)
				}

				// The resume pins the role as the failure's next action says.
				resumed := &mockRunner{}
				result, err = ResumeWorkflow(filepath.Join(runDir, "state.json"), &Options{
					ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{}, ProfileStore: store(resume),
				})
				if err != nil || result != ResultSuccess {
					t.Fatalf("resume = %s, %v; want success", result, err)
				}
				if len(resumed.calls) == 0 || argIndex(resumed.calls[0], "work") < 0 {
					t.Fatalf("resume ran %v; want the agent step again first", resumed.calls)
				}
				if i := argIndex(resumed.calls[0], "--model"); resume != "" && (i < 0 || i+1 >= len(resumed.calls[0]) || resumed.calls[0][i+1] != resume) {
					t.Fatalf("resume ran %v; want the agent step on --model %s", resumed.calls[0], resume)
				}
			})
		}
	}
}

// argIndex is the index of the first argument that ends with s, or -1.
func argIndex(args []string, s string) int {
	for i, a := range args {
		if strings.HasSuffix(a, s) {
			return i
		}
	}
	return -1
}

// codexQuotaStdout is a codex exec turn that failed on its account's usage
// limit, which its adapter reports only as text and confirms with a probe.
const codexQuotaStdout = `{"type":"thread.started","thread_id":"t-1"}
{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}
`

// probeStoppingRunner runs the workflow's processes as mockRunner does, and
// stops the run when the quota probe starts, as an operator's Stop would.
type probeStoppingRunner struct {
	mockRunner
	stop context.CancelFunc
}

func (r *probeStoppingRunner) RunAgent(options *exec.AgentProcessOptions) (exec.ProcessResult, error) {
	if args := options.Args; len(args) > 0 && args[len(args)-1] == "app-server" {
		r.stop()
		return exec.ProcessResult{}, exec.ErrRunInterrupted
	}
	return r.mockRunner.RunAgent(options)
}

// R1-4 (round 5): a Stop while the account is asked to confirm a quota, on a
// rerun-form repair replay, stops the run. It is neither a failed repair
// attempt nor a quota park, on the cycle's last attempt at the top level and
// on any attempt inside a loop, and resume runs the step again.
func TestStopDuringQuotaConfirmationInReplayStops(t *testing.T) {
	const act = "agent: test-agent\n    session: new\n    mode: autonomous\n    prompt: work\n"
	for _, tc := range []struct{ name, flow string }{
		{"top level, last attempt", "name: flow\nsteps:\n  - id: act\n    " + act +
			"  - id: check\n    command: \"exit 1\"\n    repair:\n      rerun: act\n      max: 1\n"},
		{"loop, first of two attempts", "name: flow\nsteps:\n  - id: l\n    loop:\n      max: 1\n    steps:\n      - id: act\n        " +
			strings.ReplaceAll(act, "\n    ", "\n        ") +
			"      - id: check\n        command: \"exit 1\"\n        repair:\n          rerun: act\n          max: 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			dir, runDir := t.TempDir(), t.TempDir()
			path := writeWorkflowFile(t, dir, "flow-v1.0.yaml", tc.flow)
			w, err := loader.LoadWorkflow(path, loader.Options{})
			if err != nil {
				t.Fatal(err)
			}
			profiles := &config.Config{ActiveAgents: map[string]*config.Agent{"test-agent": {CLI: "codex"}}}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			process := &probeStoppingRunner{stop: stop, mockRunner: mockRunner{results: []exec.ProcessResult{
				{Started: true}, {ExitCode: 1, Stderr: "check red"}, {Started: true, ExitCode: 1, Stdout: codexQuotaStdout},
			}}}
			result, err := RunWorkflow(&w, map[string]string{}, &Options{
				WorkflowFile: path, SessionDir: runDir, Context: ctx, ProcessRunner: process,
				GlobExpander: &mockGlob{}, Log: &mockLog{}, ProfileStore: profiles,
			})
			if err != nil || result != ResultStopped {
				t.Fatalf("run = %s, %v; want stopped", result, err)
			}
			state, err := stateio.ReadState(filepath.Join(runDir, "state.json"))
			if err != nil || state.FailureKind != "" || state.Park != nil {
				t.Fatalf("state = failure %q, park %+v, %v; want neither", state.FailureKind, state.Park, err)
			}

			resumed := &mockRunner{}
			result, err = ResumeWorkflow(filepath.Join(runDir, "state.json"), &Options{
				ProcessRunner: resumed, GlobExpander: &mockGlob{}, Log: &mockLog{}, ProfileStore: profiles,
			})
			if err != nil || result != ResultSuccess || len(resumed.calls) == 0 || argIndex(resumed.calls[0], "work") < 0 {
				t.Fatalf("resume = %s, %v, ran %v; want the agent step again, then success", result, err, resumed.calls)
			}
		})
	}
}
