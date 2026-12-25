package exec

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/steps"
)

// The test built-ins return what their with: map asks for, so each test owns
// its inputs and the shared registry holds no per-test state.
func init() {
	steps.Register("test_exec.echo", func(_ context.Context, in steps.Input) (steps.Result, error) {
		captures := map[string]string{"class": in.With["class"], "step": in.StepID}
		switch in.With["status"] {
		case "failed":
			return steps.Result{Outcome: steps.Failed("checks failed", "fix the checks"), Output: map[string]string{"failed": "go-test"}, Captures: captures}, nil
		case "blocked":
			o := steps.Blocked("contract changed", "approve the contract")
			o.ParkKind = in.With["park_kind"]
			return steps.Result{Outcome: o, Output: map[string]string{"doc": "brief.md"}, Captures: captures}, nil
		case "error":
			return steps.Result{}, errors.New("cannot read the issue")
		case "bogus":
			return steps.Result{Outcome: steps.Outcome{Status: "maybe"}}, nil
		}
		return steps.Result{Outcome: steps.OK(), Output: map[string]string{"class": in.With["class"]}, Captures: captures}, nil
	})
}

func builtinStep(with map[string]string) model.Step {
	return model.Step{ID: "b", Builtin: "test_exec.echo", With: with, Capture: "out"}
}

func TestBuiltinStepOK(t *testing.T) {
	ctx := makeCtx()
	ctx.Params["kind"] = "bug"
	step := builtinStep(map[string]string{"class": "{{kind}}"})

	outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{})
	if err != nil || outcome != OutcomeSuccess {
		t.Fatalf("DispatchStep() = (%q, %v), want success", outcome, err)
	}
	got := ctx.CapturedVariables["out"]
	if got.Kind != model.CaptureMap || got.Map["class"] != "bug" || got.Map["step"] != "b" {
		t.Fatalf("capture out = %+v, want the interpolated flat map {class: bug, step: b}", got)
	}
	if ctx.Halt.Park() != nil {
		t.Fatalf("an ok built-in recorded a park: %+v", ctx.Halt.Park())
	}
}

// A built-in's capture field that is empty compares equal to "" in a later
// step's skip_if, and one that isn't doesn't: approve-contracts skips its
// gate on an empty manifest (R4-1).
func TestBuiltinEmptyCaptureSkips(t *testing.T) {
	for _, tc := range []struct {
		class string
		skip  bool
	}{{"", true}, {"x", false}} {
		ctx := makeCtx()
		step := builtinStep(map[string]string{"class": tc.class})
		if outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{}); err != nil || outcome != OutcomeSuccess {
			t.Fatalf("DispatchStep() = (%q, %v), want success", outcome, err)
		}
		skip, err := ShouldSkipStep(`{{out.class}} == ""`, ctx, "next")
		if err != nil || skip != tc.skip {
			t.Errorf("class %q: skip = %v, %v; want %v", tc.class, skip, err, tc.skip)
		}
	}
}

func TestBuiltinStepFailed(t *testing.T) {
	ctx := makeCtx()
	step := builtinStep(map[string]string{"status": "failed", "class": "x"})

	outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{})
	if err != nil || outcome != OutcomeFailed {
		t.Fatalf("DispatchStep() = (%q, %v), want failed", outcome, err)
	}
	if ctx.LastFailure == nil || !strings.Contains(ctx.LastFailure.Stderr, "checks failed") || !strings.Contains(ctx.LastFailure.Stderr, "next: fix the checks") {
		t.Fatalf("LastFailure = %+v, want the reason and next action", ctx.LastFailure)
	}
	if ctx.CapturedVariables["out"].Map["class"] != "x" {
		t.Fatal("a failed built-in should still capture its fields")
	}
}

// E2: a blocked built-in parks the run. Its step ends aborted, so it stays
// incomplete and resume re-runs it, and it captures nothing, so no condition
// can read a blocker.
func TestBuiltinStepBlockedParks(t *testing.T) {
	for _, tc := range []struct {
		parkKind string
		want     model.ParkKind
	}{
		{"", model.ParkBlocked},
		{steps.ParkApproval, model.ParkApproval},
		{steps.ParkForm, model.ParkForm},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			ctx := makeCtx()
			group := model.Step{ID: "g", Steps: []model.Step{
				builtinStep(map[string]string{"status": "blocked", "park_kind": tc.parkKind}),
				{ID: "after", Command: "echo after"},
			}}
			runner := &mockRunner{}

			outcome, err := DispatchStep(&group, ctx, runner, &mockGlob{}, &mockLogger{})
			if err != nil || outcome != OutcomeAborted {
				t.Fatalf("DispatchStep() = (%q, %v), want aborted", outcome, err)
			}
			if len(runner.calls) != 0 {
				t.Fatalf("a step after the park ran: %v", runner.calls)
			}
			park := ctx.Halt.Park()
			if park == nil || park.Kind != tc.want || park.Step != "g/b" || park.Reason != "contract changed" || park.Next != "approve the contract" {
				t.Fatalf("park = %+v, want kind %s at g/b with reason and next", park, tc.want)
			}
			if data, ok := park.Data.(map[string]string); !ok || data["doc"] != "brief.md" {
				t.Fatalf("park data = %#v, want the built-in's output", park.Data)
			}
			if _, captured := ctx.CapturedVariables["out"]; captured {
				t.Fatal("a blocked built-in stored a capture a condition could read")
			}
		})
	}
}

// A built-in's typed result is written to output.json in its step's folder,
// whatever the outcome; each step and loop iteration has its own, and a later
// attempt replaces the earlier one's (ADR-004).
func TestBuiltinStepWritesItsOutput(t *testing.T) {
	run := func(t *testing.T, runDir string, step *model.Step, want StepOutcome) {
		t.Helper()
		ctx := model.NewRootContext(&model.RootContextOptions{Params: map[string]string{}, WorkflowFile: "test.yaml", SessionDir: runDir})
		if outcome, err := DispatchStep(step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{}); err != nil || outcome != want {
			t.Fatalf("DispatchStep() = (%q, %v), want %s", outcome, err, want)
		}
	}
	check := func(t *testing.T, runDir, folder, key, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(runDir, "steps", folder, "output.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal(data, &got); err != nil || got[key] != want {
			t.Fatalf("%s/output.json = %s (%v), want %s %q", folder, data, err, key, want)
		}
	}

	for _, tc := range []struct {
		status    string
		outcome   StepOutcome
		key, want string
	}{
		{"", OutcomeSuccess, "class", "bug"},
		{"failed", OutcomeFailed, "failed", "go-test"},
		{"blocked", OutcomeAborted, "doc", "brief.md"},
	} {
		t.Run("outcome "+string(tc.outcome), func(t *testing.T) {
			runDir := t.TempDir()
			group := model.Step{ID: "g", Steps: []model.Step{builtinStep(map[string]string{"status": tc.status, "class": "bug"})}}
			run(t, runDir, &group, tc.outcome)
			check(t, runDir, "g/b", tc.key, tc.want)
		})
	}
	t.Run("a later attempt", func(t *testing.T) {
		runDir := t.TempDir()
		for _, class := range []string{"one", "two"} {
			step := builtinStep(map[string]string{"class": class})
			run(t, runDir, &step, OutcomeSuccess)
			check(t, runDir, "b", "class", class)
		}
	})
	t.Run("loop iterations", func(t *testing.T) {
		runDir := t.TempDir()
		loop := model.Step{ID: "l", Loop: &model.Loop{Max: intPtr(2)}, Steps: []model.Step{builtinStep(map[string]string{"class": "bug"})}}
		run(t, runDir, &loop, OutcomeSuccess)
		check(t, runDir, "l.0/b", "class", "bug")
		check(t, runDir, "l.1/b", "class", "bug")
	})
	// Steps whose paths read alike, or differ only in case, which macOS
	// ignores in a file name, each keep their own result. So do steps whose
	// names are too long for a file name, as they are or once encoded.
	t.Run("steps named alike", func(t *testing.T) {
		runDir := t.TempDir()
		child := func(class, id string) model.Step {
			step := builtinStep(map[string]string{"class": class})
			step.ID = id
			return step
		}
		all := []model.Step{
			{ID: "l", Loop: &model.Loop{Max: intPtr(1)}, Steps: []model.Step{child("iteration 0 of l", "b")}},
			{ID: "x", Steps: []model.Step{{ID: "y", Steps: []model.Step{child("y in x", "b")}}}},
		}
		long := strings.Repeat("a", 255)
		ids := []string{
			"l-0", "l:0", "l.0", "l%3a0", "L-0", "l 0", "l/0", "l", "x, y", "x-y", "",
			long, long + "b", long + "c", long + "B", strings.Repeat("A", 85), strings.Repeat("A", 86), strings.Repeat("A", 87),
		}
		for _, id := range ids {
			all = append(all, model.Step{ID: id, Steps: []model.Step{child("group "+id, "b")}})
		}
		all = append(all, model.Step{ID: "g", Steps: []model.Step{child("lower", "c"), child("upper", "C"), {ID: "output.json", Steps: []model.Step{child("in output.json", "b")}}}}, child("g itself", "g"))
		for i := range all {
			run(t, runDir, &all[i], OutcomeSuccess)
		}
		got := map[string]string{}
		err := filepath.WalkDir(filepath.Join(runDir, "steps"), func(path string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var result map[string]string
			if err := json.Unmarshal(data, &result); err != nil {
				return err
			}
			got[result["class"]] = path
			return nil
		})
		if want := 2 + len(ids) + 4; err != nil || len(got) != want {
			t.Fatalf("%d steps kept their result (%v), want %d: %v", len(got), err, want, got)
		}
	})
	t.Run("a result that can't be written", func(t *testing.T) {
		ctx := model.NewRootContext(&model.RootContextOptions{Params: map[string]string{}, WorkflowFile: "test.yaml", SessionDir: filepath.Join(t.TempDir(), "gone")})
		step := builtinStep(nil)
		if outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{}); outcome != OutcomeFailed || err == nil || !strings.Contains(err.Error(), "write its result") {
			t.Fatalf("DispatchStep() = (%q, %v), want failed on the write", outcome, err)
		}
	})
}

func TestBuiltinStepErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		step model.Step
		want string
	}{
		{"unknown builtin", model.Step{ID: "b", Builtin: "test_exec.absent"}, `unknown builtin "test_exec.absent"`},
		{"undefined with reference", builtinStep(map[string]string{"class": "{{missing}}"}), "with.class: undefined variable"},
		{"built-in error", builtinStep(map[string]string{"status": "error"}), "cannot read the issue"},
		{"unknown status", builtinStep(map[string]string{"status": "bogus"}), `unknown status "maybe"`},
		{"unknown park kind", builtinStep(map[string]string{"status": "blocked", "park_kind": "quota"}), `unknown park kind "quota"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := makeCtx()
			outcome, err := DispatchStep(&tc.step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{})
			if outcome != OutcomeFailed || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("DispatchStep() = (%q, %v), want failed with %q", outcome, err, tc.want)
			}
			if ctx.Halt.Park() != nil {
				t.Fatalf("a failing built-in recorded a park: %+v", ctx.Halt.Park())
			}
		})
	}
}

// E2: a ProdCaptain UI handler cancels to park the run, with a typed park.
func TestUIStepCanceledWithParkParksRun(t *testing.T) {
	ctx := makeCtx()
	ctx.UIStepHandler = func(*model.UIStepRequest) (model.UIStepResult, error) {
		return model.UIStepResult{Canceled: true, Park: &model.Park{Kind: model.ParkForm, Reason: "question waiting"}}, nil
	}
	step := model.Step{ID: "ask", Mode: model.ModeUI, Title: "Q", Actions: []model.UIAction{{Label: "Done", Outcome: "done"}}}

	outcome, err := DispatchStep(&step, ctx, &mockRunner{}, &mockGlob{}, &mockLogger{})
	if err != nil || outcome != OutcomeAborted {
		t.Fatalf("DispatchStep() = (%q, %v), want aborted", outcome, err)
	}
	if park := ctx.Halt.Park(); park == nil || park.Kind != model.ParkForm || park.Step != "ask" {
		t.Fatalf("park = %+v, want a form park at step ask", park)
	}
}

// E3: once the stop-after leaf completes, no further step starts, at any depth.
func TestStopAfterNestedLeaf(t *testing.T) {
	ctx := model.NewRootContext(&model.RootContextOptions{Params: map[string]string{}, StopAfter: []string{"l", "a"}})
	loop := model.Step{ID: "l", Loop: &model.Loop{Max: intPtr(3)}, Steps: []model.Step{
		{ID: "a", Command: "echo a"},
		{ID: "b", Command: "echo b"},
	}}
	runner := &mockRunner{}

	outcome, err := DispatchStep(&loop, ctx, runner, &mockGlob{}, &mockLogger{})
	if err != nil || outcome != OutcomeAborted {
		t.Fatalf("DispatchStep() = (%q, %v), want aborted after the leaf", outcome, err)
	}
	if len(runner.calls) != 1 || !strings.Contains(runner.calls[0][2], "echo a") {
		t.Fatalf("calls = %v, want only the leaf l/a", runner.calls)
	}
	if !ctx.Halt.StopReached() || ctx.Halt.Park() != nil {
		t.Fatal("the stop should be reached, with no park")
	}
}
