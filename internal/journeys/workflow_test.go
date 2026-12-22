package journeys

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/schema"
)

const workflowFile = "workflows/journey-builder-v1.0.yaml"

func shipped(t *testing.T) model.Workflow {
	t.Helper()
	data, err := fs.ReadFile(prodcaptain.Content, workflowFile)
	if err != nil {
		t.Fatal(err)
	}
	w, err := loader.ParseWorkflowSource(data, "journey-builder-v1.0.yaml", loader.Options{})
	if err != nil {
		t.Fatalf("%s: %v", workflowFile, err)
	}
	return w
}

// ran lists the built-ins and agent roles of the steps that run with the
// given params, in order: a step whose skip_if holds is left out with every
// step it holds, as the engine's ShouldSkipStep decides from the params.
func ran(t *testing.T, list []model.Step, params map[string]string) []string {
	t.Helper()
	ctx := &model.ExecutionContext{Params: params, CapturedVariables: map[string]model.CapturedValue{}}
	var out []string
	for i := range list {
		s := &list[i]
		if s.SkipIf != "" && strings.Contains(s.SkipIf, "{{setup}}") {
			skip, err := exec.ShouldSkipStep(s.SkipIf, ctx, s.ID)
			if err != nil {
				t.Fatalf("%s: %v", s.ID, err)
			}
			if skip {
				continue
			}
		}
		switch {
		case s.Builtin != "":
			out = append(out, s.Builtin)
		case s.Agent != "":
			out = append(out, "agent:"+s.Agent)
		}
		out = append(out, ran(t, s.Steps, params)...)
	}
	return out
}

// Setup mode (J8.7, J1b.5): Done runs only journeys.write. The contracts gate,
// its manifest, the docs pull request's deliver.* and the run's summary run
// only on demand, and
// the setup's own gate approves the document; the claim is the setup run's,
// which takes and releases it. Decided by the engine's own condition
// evaluator.
func TestSetupModeSkipsGateAndPR(t *testing.T) {
	t.Parallel()
	w := shipped(t)
	if i := slices.IndexFunc(w.Params, func(p model.Param) bool { return p.Name == "setup" }); i < 0 || w.Params[i].Default != "false" {
		t.Fatalf("params = %+v; want setup, false by default", w.Params)
	}
	turns := []string{TurnInputName, "prompt.compose", "agent:designer", RenderName, "form.ask"}
	onDemand := ran(t, w.Steps, map[string]string{"setup": "false"})
	want := append(append([]string{"claim.take", "preflight.run", "pin.verify"}, turns...), WriteName,
		"contract.manifest", "gate.contracts", "deliver.branch", "checks.run", "deliver.commit", "deliver.push", "deliver.pr", "review.summary", "claim.release")
	if !slices.Equal(onDemand, want) {
		t.Errorf("on demand, the steps are\n%v\nwant\n%v", onDemand, want)
	}
	setupMode := ran(t, w.Steps, map[string]string{"setup": "true"})
	want = append(append([]string{"pin.verify"}, turns...), WriteName)
	if !slices.Equal(setupMode, want) {
		t.Errorf("in setup mode, the steps are\n%v\nwant\n%v", setupMode, want)
	}
	// journeys.write is told the mode, which keeps it from writing the docs
	// pull request's handoff.
	for _, s := range w.Steps {
		if s.Builtin == WriteName && s.With["setup"] != "{{setup}}" {
			t.Errorf("journeys.write gets setup %q; want {{setup}}", s.With["setup"])
		}
	}
}

// P6 (J9.2): each designer turn is a fresh read-only session. The designer
// step answers through read_only, with the journeys schema, in a new session;
// its prompt is composed for the read-only class as the designer, which is a
// read-only role there; and nothing in the turns writes to git or GitHub. A
// turn is tried at most twice, and the turns are bounded by the budget's
// ceiling, plus the turn that finds it spent (P17).
func TestJourneyDesignerTurnReadOnly(t *testing.T) {
	t.Parallel()
	w := shipped(t)
	i := slices.IndexFunc(w.Steps, func(s model.Step) bool { return s.Loop != nil })
	if i < 0 {
		t.Fatal("the workflow has no turns loop")
	}
	loop := w.Steps[i]
	if ceiling := schema.Budgets["journey_turns"].Ceiling; loop.Loop.Max == nil || *loop.Loop.Max != ceiling+1 || ceiling != 200 {
		t.Errorf("the turns loop's max is %v; want the journey-turn ceiling, 200, plus one", loop.Loop.Max)
	}
	if loop.Steps[0].Builtin != TurnInputName || loop.Steps[0].BreakIf == "" {
		t.Errorf("the turns loop starts with %s; want %s, which ends it at Done", loop.Steps[0].Builtin, TurnInputName)
	}
	var compose, designer *model.Step
	var walk func(list []model.Step)
	walk = func(list []model.Step) {
		for j := range list {
			s := &list[j]
			switch {
			case s.Builtin == "prompt.compose":
				compose = s
			case s.Agent != "":
				if designer != nil {
					t.Errorf("a second agent step in the turns: %s", s.ID)
				}
				designer = s
			case s.Loop != nil && (s.Loop.Max == nil || *s.Loop.Max != 2):
				t.Errorf("the designer's attempts loop %s has max %v; want 2: one retry", s.ID, s.Loop.Max)
			}
			for _, prefix := range []string{"deliver.", "comment.", "publish.", "inception.", "milestone.merge"} {
				if strings.HasPrefix(s.Builtin, prefix) {
					t.Errorf("%s runs %s inside the turns", s.ID, s.Builtin)
				}
			}
			walk(s.Steps)
		}
	}
	walk(loop.Steps)
	if designer == nil || compose == nil {
		t.Fatal("the turns have no designer step, or no prompt for it")
	}
	if designer.Agent != "designer" || designer.ReadOnly == nil || designer.Session != model.SessionNew ||
		designer.ReadOnly.Schema != "{{designp.schema}}" || designer.ReadOnly.Answer != "{{designp.answer}}" || len(designer.Tools) != 0 {
		t.Errorf("designer step = %+v; want the designer, read-only, in a new session, with no tools", designer)
	}
	if compose.With["class"] != "read-only" || compose.With["role"] != "designer" || compose.With["schema"] != "journeys" || compose.With["skill"] != "user-journeys" {
		t.Errorf("the designer's prompt is composed with %v; want the user-journeys skill, read-only, as the designer, answering per journeys", compose.With)
	}
	if !slices.Contains(selection.ReadOnlyRoles, "designer") {
		t.Errorf("read-only roles = %v; want the designer among them", selection.ReadOnlyRoles)
	}
	if _, err := fs.ReadFile(prodcaptain.Content, "skills/user-journeys/SKILL.md"); err != nil {
		t.Errorf("the designer's skill is not shipped: %v", err)
	}
}
