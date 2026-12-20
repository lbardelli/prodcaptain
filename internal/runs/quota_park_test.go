package runs

import (
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
)

// R6-1: a quota park names the step the run is at, the one resume continues
// from, wherever the agent that hit the limit ran. An inline repair's agent
// runs as a made-up "repair" step under its check; the park names the check,
// at the top level and nested, as status does.
func TestQuotaParkNamesTheRunsStep(t *testing.T) {
	attempt := 1
	for _, tc := range []struct {
		name     string
		position model.CurrentStep
		crash    []model.NestingSegment
		want     string
	}{
		{"an inline repair at the top level",
			model.CurrentStep{Nested: &model.NestedStepState{StepID: "check"}},
			[]model.NestingSegment{{StepID: "check", RepairAttempt: &attempt}, {StepID: "repair"}}, "check"},
		{"an inline repair in a group",
			model.CurrentStep{Nested: &model.NestedStepState{StepID: "g", Child: &model.NestedStepState{StepID: "check"}}},
			[]model.NestingSegment{{StepID: "g"}, {StepID: "check", RepairAttempt: &attempt}, {StepID: "repair"}}, "g/check"},
		{"an agent step in a group",
			model.CurrentStep{Nested: &model.NestedStepState{StepID: "g", Child: &model.NestedStepState{StepID: "act"}}},
			[]model.NestingSegment{{StepID: "g"}, {StepID: "act"}}, "g/act"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := stateio.WriteState(&model.RunState{CurrentStep: tc.position}, dir); err != nil {
				t.Fatal(err)
			}
			origin := &model.CrashRecord{StepID: tc.crash[len(tc.crash)-1].StepID, Path: tc.crash, Quota: &model.Quota{Structured: true, ResetsAt: 1797627600, Evidence: "limit"}}
			summary := runner.PostFinalizationSummary{Result: runner.ResultFailed, Failure: model.StepFailure{Kind: model.FailureQuota, Origin: origin}}
			if err := finish(dir, "run-1", summary); err != nil {
				t.Fatal(err)
			}
			state := stateOf(t, dir)
			if park := state.Park; state.Status != model.StatusParked || park == nil || park.Kind != model.ParkQuota || park.Step != tc.want || park.Step != currentStep(state) {
				t.Fatalf("status %q, park = %+v; want a quota park at %q, the run's step", state.Status, park, tc.want)
			}
		})
	}
}

// stateOf is the run's state, as it is now.
func stateOf(t *testing.T, dir string) *model.RunState {
	t.Helper()
	state, err := readState(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &state
}
