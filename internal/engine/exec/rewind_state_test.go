package exec

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"prodcaptain/internal/engine/model"
)

// rewindWorkflow is develop-issue's shape: a top-level loop, then the review
// sub-workflow, whose read-only reviewer, challenger and verifier each read
// the inputs and prompt built-ins before them capture, and whose remediation
// loop edits the worktree before its verifier.
func rewindWorkflow() (top []model.Step, children Children) {
	ro := &model.ReadOnly{}
	review := []model.Step{
		{ID: "review-inputs", Builtin: "review.inputs", Capture: "reviewin"},
		{ID: "review-prompt", Builtin: "prompt.compose", With: map[string]string{"inputs": "{{reviewin.inputs}}"}, Capture: "reviewp"},
		{ID: "review", Agent: "reviewer", Prompt: "{{reviewp.prompt}}", ReadOnly: ro},
		{ID: "bind", Builtin: "review.bind", With: map[string]string{"head_sha": "{{reviewin.head_sha}}"}},
		{ID: "challenge-inputs", Builtin: "review.inputs", Capture: "challengein"},
		{ID: "challenge-prompt", Builtin: "prompt.compose", With: map[string]string{"inputs": "{{challengein.inputs}}"}, Capture: "challengep"},
		{ID: "challenge", Agent: "challenger", Prompt: "{{challengep.prompt}}", ReadOnly: ro},
		{ID: "select", Builtin: "review.select", Capture: "selected"},
		{ID: "remediation", Loop: &model.Loop{}, Steps: []model.Step{
			{ID: "remediation-input", Builtin: "review.prompt", Capture: "cycle"},
			{ID: "remediate", Agent: "implementer"},
			{ID: "remediation-commit", Builtin: "deliver.commit", With: map[string]string{"cycle": "{{cycle.cycle}}"}},
			{ID: "verify-inputs", Builtin: "review.inputs", With: map[string]string{"cycle": "{{cycle.cycle}}"}, Capture: "verifyin"},
			{ID: "verify-prompt", Builtin: "prompt.compose", With: map[string]string{"inputs": "{{verifyin.inputs}}"}, Capture: "verifyp"},
			{ID: "verify", Agent: "verifier", Prompt: "{{verifyp.prompt}}", ReadOnly: ro},
			{ID: "next", Builtin: "review.next"},
		}},
	}
	top = []model.Step{
		{ID: "implement", Agent: "implementer"},
		{ID: "checks", Loop: &model.Loop{}, Steps: []model.Step{{ID: "run-checks", Builtin: "checks.run"}}},
		{ID: "review", Workflow: "review-cycle.yaml"},
		{ID: "readiness", Builtin: "review.readiness"},
	}
	return top, func(s *model.Step) ([]model.Step, error) {
		if s.Workflow != "" {
			return review, nil
		}
		return s.Steps, nil
	}
}

// atVerify is a run stopped in the second remediation cycle, at verify.
func atVerify() model.RunState {
	two := 2
	captured := map[string]model.CapturedValue{"challengep": {}, "selected": {}}
	return model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
		StepID: "review", CapturedVariables: map[string]model.CapturedValue{"opened": {}},
		Child: &model.NestedStepState{
			StepID: "remediation", Iteration: &two, CapturedVariables: captured,
			Repair: &model.RepairFrame{CheckID: "next"},
			Child:  &model.NestedStepState{StepID: "verify", Completed: true},
		},
	}}}
}

// atSelect is a run stopped in the review sub-workflow at select, before any
// remediation.
func atSelect() model.RunState {
	captured := map[string]model.CapturedValue{"challengep": {}}
	return model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
		StepID: "review", CapturedVariables: map[string]model.CapturedValue{"opened": {}},
		Child: &model.NestedStepState{StepID: "select", CapturedVariables: captured},
	}}}
}

// atFirstRemediate is a run stopped in the first remediation cycle, at the
// remediate step, which may have edited the worktree already.
func atFirstRemediate() model.RunState {
	zero := 0
	return model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
		StepID: "review",
		Child: &model.NestedStepState{
			StepID: "remediation", Iteration: &zero,
			Child: &model.NestedStepState{StepID: "remediate"},
		},
	}}}
}

// The run's position goes back, in the scope the run is in, to the first of
// the steps that make the read-only node's inputs, so the node reads them from
// the current revision. The scope keeps its
// captures and nothing of the step it was at; the scopes above stay as they
// were. A capture made before an edit step, as the remediation pass's cycle,
// stays: its step is not run again.
func TestRewindStateMovesThePositionBack(t *testing.T) {
	t.Parallel()
	top, children := rewindWorkflow()
	inReview := func(want string) func(t *testing.T, s *model.RunState) {
		return func(t *testing.T, s *model.RunState) {
			child := s.CurrentStep.Nested.Child
			if child.StepID != want || child.Completed || child.Child != nil || child.Iteration != nil || child.Repair != nil {
				t.Errorf("the sub-workflow's position = %+v; want %s, pending, with no loop, inner position or repair", child, want)
			}
		}
	}
	for _, tc := range []struct {
		from, want string
		state      func() model.RunState
		check      func(t *testing.T, s *model.RunState)
	}{
		{"review/challenge", "review/challenge", atSelect, func(t *testing.T, s *model.RunState) {
			inReview("challenge-inputs")(t, s)
			if _, ok := s.CurrentStep.Nested.Child.CapturedVariables["challengep"]; !ok {
				t.Errorf("captures %v; want the sub-workflow's, the challenge's prompt among them", s.CurrentStep.Nested.Child.CapturedVariables)
			}
		}},
		{"challenge", "review/challenge", atSelect, inReview("challenge-inputs")},
		{"review/review", "review/review", atSelect, inReview("review-inputs")},
		// The remediation the run is at has delivered nothing yet.
		{"challenge", "review/challenge", atFirstRemediate, inReview("challenge-inputs")},
		{"review/review", "review/review", atFirstRemediate, inReview("review-inputs")},
		{"review/remediation/verify", "review/remediation/verify", atVerify, func(t *testing.T, s *model.RunState) {
			loop := s.CurrentStep.Nested.Child
			if loop.StepID != "remediation" || loop.Iteration == nil || *loop.Iteration != 2 || loop.Child.StepID != "verify-inputs" || loop.Child.Completed {
				t.Errorf("the loop's position = %+v, %+v; want cycle 2 at verify-inputs, pending, after its commit", loop, loop.Child)
			}
		}},
		{"verify", "review/remediation/verify", atVerify, nil},
	} {
		t.Run(tc.from+" from "+tc.state().CurrentStep.Nested.Child.StepID, func(t *testing.T) {
			s := tc.state()
			path, node, err := RewindState(&s, top, strings.Split(tc.from, "/"), children)
			if err != nil || strings.Join(path, "/") != tc.want || node == nil || node.ReadOnly == nil {
				t.Fatalf("RewindState(%s) = %v, %v, %v; want %s", tc.from, path, node, err, tc.want)
			}
			if top := s.CurrentStep.Nested; top.StepID != "review" || top.Completed {
				t.Errorf("the top position = %+v; want it still in review", top)
			}
			if tc.check != nil {
				tc.check(t, &s)
			}
		})
	}
}

// A node that is not read-only, not reached, left, or unknown is refused, and
// the state is left as it was.
func TestRewindStateRefuses(t *testing.T) {
	t.Parallel()
	top, children := rewindWorkflow()
	for from, want := range map[string]error{
		"implement":                    ErrNotReadOnly, // an edit step
		"review/bind":                  ErrNotReadOnly, // a built-in
		"review/remediation/remediate": ErrNotReadOnly,
		"readiness":                    ErrRewindRefused, // not reached
		"checks/run-checks":            ErrRewindRefused, // in a loop the run has left
		"review/nosuch":                ErrRewindRefused,
		"nosuch":                       ErrRewindRefused,
		"":                             ErrRewindRefused,
	} {
		s := atVerify()
		before := *s.CurrentStep.Nested.Child
		_, _, err := RewindState(&s, top, strings.Split(from, "/"), children)
		if !errors.Is(err, want) {
			t.Errorf("RewindState(%q) = %v; want %v", from, err, want)
		}
		if got := *s.CurrentStep.Nested.Child; s.CurrentStep.Nested.StepID != "review" || got.StepID != before.StepID ||
			got.Child != before.Child || got.Iteration != before.Iteration || got.Repair != before.Repair {
			t.Errorf("a refused rewind to %q moved the run to %+v", from, got)
		}
	}
}

// A rewind whose steps include one that has edited the worktree is refused,
// and the state is left as it was: those edits may have been delivered under
// the step's keys, which a re-run, as a remediation loop's first pass again,
// would use for other edits.
func TestRewindStateRefusesAfterDeliveredEdits(t *testing.T) {
	t.Parallel()
	top, children := rewindWorkflow()
	zero := 0
	// Past the first cycle's remediation, at its verifier.
	firstVerify := func() model.RunState {
		return model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
			StepID: "review",
			Child: &model.NestedStepState{StepID: "remediation", Iteration: &zero,
				Child: &model.NestedStepState{StepID: "verify"}},
		}}}
	}
	// The remediation loop is done.
	loopDone := func() model.RunState {
		return model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
			StepID: "review",
			Child:  &model.NestedStepState{StepID: "remediation", Completed: true},
		}}}
	}
	for _, tc := range []struct {
		name, from, edited string
		state              func() model.RunState
	}{
		{"in cycle 2", "review/review", "review/remediation", atVerify},
		{"in cycle 2", "review/challenge", "review/remediation", atVerify},
		{"after cycle 1's edit", "review/review", "review/remediation/remediate", firstVerify},
		{"after the loop", "challenge", "review/remediation", loopDone},
	} {
		t.Run(tc.from+" "+tc.name, func(t *testing.T) {
			s := tc.state()
			before := *s.CurrentStep.Nested.Child
			_, _, err := RewindState(&s, top, strings.Split(tc.from, "/"), children)
			if !errors.Is(err, ErrRewindRefused) || !strings.Contains(err.Error(), tc.edited+" has edited the worktree") {
				t.Fatalf("RewindState(%s) = %v; want it refused, naming %s", tc.from, err, tc.edited)
			}
			if got := *s.CurrentStep.Nested.Child; got.StepID != before.StepID || got.Child != before.Child || got.Iteration != before.Iteration {
				t.Errorf("a refused rewind moved the run to %+v", got)
			}
		})
	}
}

// A re-run whose first step skips on the previous step's outcome is refused:
// the run records the outcome of the step it was at, not of the one before
// that step. Once the step decides on a capture instead, the rewind is made.
func TestRewindStateRefusesPreviousSuccessSkip(t *testing.T) {
	t.Parallel()
	top, children := rewindWorkflow()
	review, err := children(&top[2])
	if err != nil {
		t.Fatal(err)
	}
	inputs := &review[indexOfStep(review, "challenge-inputs")]
	inputs.SkipIf = "previous_success"
	s := atSelect()
	if _, _, err := RewindState(&s, top, []string{"review", "challenge"}, children); !errors.Is(err, ErrRewindRefused) {
		t.Fatalf("RewindState(review/challenge) = %v; want %v", err, ErrRewindRefused)
	}
	if got := s.CurrentStep.Nested.Child.StepID; got != "select" {
		t.Errorf("a refused rewind moved the run to %s; want it still at select", got)
	}
	inputs.SkipIf = "{{selected.accepted_count}} == 0"
	if _, _, err := RewindState(&s, top, []string{"review", "challenge"}, children); err != nil {
		t.Fatalf("RewindState(review/challenge) with a capture skip_if = %v; want the rewind made", err)
	}
	if got := s.CurrentStep.Nested.Child.StepID; got != "challenge-inputs" {
		t.Errorf("the rewind moved the run to %s; want challenge-inputs", got)
	}
}

// In the shipped review cycle, a re-run of each read-only node starts at the
// built-in that reads the current revision for it, and never runs an edit
// step again: the verifier's starts after its pass's commit.
func TestRewindRefreshesReviewCycleInputs(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "workflows", "review-cycle-v1.0.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf model.Workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	remediation := wf.Steps[indexOfStep(wf.Steps, "remediation")].Steps
	for _, tc := range []struct {
		scope      []model.Step
		node, want string
	}{
		{wf.Steps, "review", "review-inputs"},
		{wf.Steps, "challenge", "challenge-inputs"},
		{remediation, "verify", "verify-inputs"},
	} {
		target := indexOfStep(tc.scope, tc.node)
		if target < 0 {
			t.Fatalf("the review cycle has no step %s", tc.node)
		}
		if got := tc.scope[InputsStart(tc.scope, target)].ID; got != tc.want {
			t.Errorf("a re-run of %s starts at %s; want %s", tc.node, got, tc.want)
		}
	}
}

// #175: RewindAgent goes back to the agent step whose handoff the step at
// the run's position found invalid, though that agent step edited the
// worktree, which RewindState refuses: nothing has delivered before the
// handoff check. The step runs again with the steps that make its prompt;
// the loop's pass and the scopes above stay. A step of another kind is
// refused, and leaves the run where it was.
func TestRewindAgent(t *testing.T) {
	t.Parallel()
	top, children := rewindWorkflow()
	zero := 0
	atCommit := func() model.RunState {
		return model.RunState{CurrentStep: model.CurrentStep{Nested: &model.NestedStepState{
			StepID: "review", CapturedVariables: map[string]model.CapturedValue{"opened": {}},
			Child: &model.NestedStepState{StepID: "remediation", Iteration: &zero,
				CapturedVariables: map[string]model.CapturedValue{"cycle": {}},
				Child:             &model.NestedStepState{StepID: "remediation-commit"}},
		}}}
	}
	s := atCommit()
	if _, _, err := RewindState(&s, top, []string{"review", "remediation", "verify-prompt"}, children); err == nil {
		t.Fatal("the fixture's remediate didn't count as an edit: RewindState would allow it")
	}
	full, node, err := RewindAgent(&s, top, []string{"review", "remediation", "remediate"}, children)
	if err != nil || node == nil || node.ID != "remediate" || strings.Join(full, "/") != "review/remediation/remediate" {
		t.Fatalf("RewindAgent = %v, %v, %v; want review/remediation/remediate", full, node, err)
	}
	pass := s.CurrentStep.Nested.Child
	if pass.StepID != "remediation" || pass.Iteration == nil || *pass.Iteration != 0 || pass.Child == nil || pass.Child.StepID != "remediate" {
		t.Errorf("the run is at %+v; want remediate, in pass 0 of remediation", pass)
	}
	if _, ok := s.CurrentStep.Nested.CapturedVariables["opened"]; !ok {
		t.Error("the review scope lost its captures")
	}

	s = atCommit()
	if _, _, err := RewindAgent(&s, top, []string{"review", "bind"}, children); !errors.Is(err, ErrNotAgent) {
		t.Errorf("RewindAgent to a built-in = %v; want %v", err, ErrNotAgent)
	}
	if got := s.CurrentStep.Nested.Child.Child.StepID; got != "remediation-commit" {
		t.Errorf("a refused rewind moved the run to %s", got)
	}
}
