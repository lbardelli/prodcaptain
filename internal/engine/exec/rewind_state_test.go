package exec

import (
	"errors"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
)

// rewindWorkflow is develop-issue's shape: a top-level loop, then a review
// sub-workflow whose remediation loop has a read-only verifier.
func rewindWorkflow() (top []model.Step, children Children) {
	ro := &model.ReadOnly{}
	review := []model.Step{
		{ID: "review", Agent: "reviewer", ReadOnly: ro},
		{ID: "bind", Builtin: "review.bind"},
		{ID: "challenge", Agent: "challenger", ReadOnly: ro},
		{ID: "select", Builtin: "review.select"},
		{ID: "remediation", Loop: &model.Loop{}, Steps: []model.Step{
			{ID: "remediate", Agent: "implementer"},
			{ID: "verify", Agent: "verifier", ReadOnly: ro},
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

// The run's position goes back to the read-only node, in the scope the run is
// in, with that scope's captures and nothing of the step it was at; the
// scopes above stay as they were.
func TestRewindStateMovesThePositionBack(t *testing.T) {
	t.Parallel()
	top, children := rewindWorkflow()
	for _, tc := range []struct {
		from, want string
		check      func(t *testing.T, s *model.RunState)
	}{
		{"review/challenge", "review/challenge", func(t *testing.T, s *model.RunState) {
			child := s.CurrentStep.Nested.Child
			if child.StepID != "challenge" || child.Completed || child.Child != nil || child.Iteration != nil || child.Repair != nil {
				t.Errorf("the sub-workflow's position = %+v; want challenge, pending, with no loop, inner position or repair", child)
			}
			if _, ok := child.CapturedVariables["challengep"]; !ok {
				t.Errorf("captures %v; want the sub-workflow's, the challenge's prompt among them", child.CapturedVariables)
			}
		}},
		{"challenge", "review/challenge", nil},
		{"review/remediation/verify", "review/remediation/verify", func(t *testing.T, s *model.RunState) {
			loop := s.CurrentStep.Nested.Child
			if loop.StepID != "remediation" || loop.Iteration == nil || *loop.Iteration != 2 || loop.Child.StepID != "verify" || loop.Child.Completed {
				t.Errorf("the loop's position = %+v, %+v; want cycle 2 at verify, pending", loop, loop.Child)
			}
		}},
		{"verify", "review/remediation/verify", nil},
	} {
		t.Run(tc.from, func(t *testing.T) {
			s := atVerify()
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
