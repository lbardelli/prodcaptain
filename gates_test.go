package prodcaptain_test

import (
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/app"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/workflowcatalog"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/form"
	"prodcaptain/internal/steps"
)

// flatStep is one step of a workflow in run order, sub-workflows inlined,
// with the file it comes from.
type flatStep struct {
	file string
	step *model.Step
}

// flatten lists steps in run order: each group's, loop's and sub-workflow's
// steps after the step that holds them. A sub-workflow is read from the
// shipped workflows; seen stops a cycle.
func flatten(t *testing.T, content fs.FS, file string, list []model.Step, seen map[string]bool) []flatStep {
	t.Helper()
	var out []flatStep
	for i := range list {
		s := &list[i]
		out = append(out, flatStep{file, s})
		out = append(out, flatten(t, content, file, s.Steps, seen)...)
		if s.Workflow != "" && !seen[s.Workflow] {
			seen[s.Workflow] = true
			sub := "workflows/" + s.Workflow
			w := parse(t, content, sub)
			out = append(out, flatten(t, content, sub, w.Steps, seen)...)
			delete(seen, s.Workflow)
		}
	}
	return out
}

func parse(t *testing.T, content fs.FS, file string) model.Workflow {
	t.Helper()
	data, err := fs.ReadFile(content, file)
	if err != nil {
		t.Fatal(err)
	}
	w, err := loader.ParseWorkflowSource(data, path.Base(file), loader.Options{})
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return w
}

// isGate reports whether a step is a gate: a gate.* built-in, or an engine
// UI step, which waits for a person's decision.
func isGate(s *model.Step) bool {
	return strings.HasPrefix(s.Builtin, "gate.") || s.Mode == model.ModeUI
}

// parks reports whether a step waits for a person: a gate, a form question
// or an interactive step.
func parks(s *model.Step) bool {
	return isGate(s) || s.Builtin == form.AskName || s.Mode == model.ModeInteractive
}

// mentions reports whether the step names what in its ID, prompt or inputs.
func mentions(s *model.Step, what string) bool {
	text := s.ID + "\n" + s.Prompt
	for _, v := range s.With {
		text += "\n" + v
	}
	return strings.Contains(text, what)
}

// isPlanReview is a step of the plan review: the implementation-plan-review
// skill's run, or a step named for it.
func isPlanReview(s *model.Step) bool {
	return mentions(s, "plan-review") || mentions(s, "implementation-plan-review")
}

// isPublication is the step that publishes the issues: publish.issues, the
// one issue write with GitHub write access (architecture, J7; plan, Phase 6).
// publish.validate writes nothing to GitHub, and a step that only names
// plan-to-issues publishes nothing.
func isPublication(s *model.Step) bool {
	return s.Builtin == "publish.issues"
}

// violations are the steps of one workflow that break P24: a gate other
// than the contracts gate, or a step that parks after a plan review and
// before publication (D5).
func violations(steps []flatStep) []string {
	var bad []string
	review := false
	for _, f := range steps {
		s := f.step
		if isGate(s) && s.Builtin != contract.GateName {
			bad = append(bad, f.file+": "+s.ID+" is a gate other than "+contract.GateName)
		}
		// A step that parks is checked whatever it names: only a step that
		// doesn't park marks the plan review or publication.
		switch {
		case parks(s):
			if review {
				bad = append(bad, f.file+": "+s.ID+" parks between the plan review and publication")
			}
		case isPlanReview(s):
			review = true
		case isPublication(s):
			review = false
		}
	}
	return bad
}

// TestOnlyContractsGate: exactly one gate kind exists (P24). No built-in
// gate.* other than gate.contracts is registered, no shipped workflow holds
// another gate, and none parks for a form question, a gate or an interactive
// step between its plan review and publication (D5).
func TestOnlyContractsGate(t *testing.T) {
	app.RegisterBuiltins()
	gates := 0
	for _, name := range steps.Names() {
		if base, _, _ := strings.Cut(name, "@"); strings.HasPrefix(base, "gate.") {
			gates++
			if base != contract.GateName {
				t.Errorf("built-in %s is a gate other than %s", name, contract.GateName)
			}
		}
	}
	if gates == 0 {
		t.Errorf("%s is not registered", contract.GateName)
	}
	var files []string
	err := fs.WalkDir(prodcaptain.Content, "workflows", func(file string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && workflowcatalog.HasYAMLExtension(file) {
			files = append(files, file)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no shipped workflow found")
	}
	for _, file := range files {
		w := parse(t, prodcaptain.Content, file)
		for _, v := range violations(flatten(t, prodcaptain.Content, file, w.Steps, map[string]bool{})) {
			t.Error(v)
		}
	}

	// The check finds each kind of violation.
	for name, flow := range map[string]string{
		"another gate": "steps:\n  - id: preview\n    builtin: gate.preview\n",
		"a form after the plan review": "steps:\n  - id: plan-review\n    builtin: intake.check_review\n" +
			"  - id: ask\n    builtin: form.ask\n  - id: publish\n    builtin: publish.issues\n",
		"a form named for the plan review": "steps:\n  - id: plan-review\n    builtin: intake.check_review\n" +
			"  - id: plan-review-question\n    builtin: form.ask\n  - id: publish\n    builtin: publish.issues\n",
		"a form naming publication": "steps:\n  - id: plan-review\n    builtin: intake.check_review\n" +
			"  - id: ask\n    builtin: form.ask\n    with:\n      question: run plan-to-issues now?\n  - id: publish\n    builtin: publish.issues\n",
		"a form after publication's validation": "steps:\n  - id: plan-review\n    builtin: intake.check_review\n" +
			"  - id: validate\n    builtin: publish.validate\n  - id: ask\n    builtin: form.ask\n  - id: publish\n    builtin: publish.issues\n",
		"a form after a step named plan-to-issues": "steps:\n  - id: plan-review\n    builtin: intake.check_review\n" +
			"  - id: plan-to-issues\n    command: \"true\"\n  - id: ask\n    builtin: form.ask\n  - id: publish\n    builtin: publish.issues\n",
		"the contracts gate after the plan review": "steps:\n  - id: review\n    builtin: intake.check_review\n    with:\n      skill: implementation-plan-review\n" +
			"  - id: gate\n    builtin: gate.contracts\n  - id: plan-to-issues\n    builtin: publish.validate\n",
	} {
		w, err := loader.ParseWorkflowSource([]byte("name: probe\n"+flow), "probe-v1.0.yaml", loader.Options{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(violations(flatten(t, prodcaptain.Content, "probe-v1.0.yaml", w.Steps, map[string]bool{}))) == 0 {
			t.Errorf("%s: no violation found", name)
		}
	}
	// The contracts gate before the plan review is the design path's.
	ok := "steps:\n  - id: gate\n    builtin: gate.contracts\n  - id: plan-review\n    builtin: intake.check_review\n" +
		"  - id: publish\n    builtin: publish.issues\n  - id: ask\n    builtin: form.ask\n"
	w, err := loader.ParseWorkflowSource([]byte("name: probe\n"+ok), "probe-v1.0.yaml", loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if v := violations(flatten(t, prodcaptain.Content, "probe-v1.0.yaml", w.Steps, map[string]bool{})); len(v) > 0 {
		t.Errorf("the design path's order is refused: %v", v)
	}
}

// setupFlows are the setup workflows (J8, J1b): New project and Onboard
// existing project. Each one this build ships is checked; New project ships.
var setupFlows = []string{"workflows/project-inception-v1.0.yaml", "workflows/onboard-project-v1.0.yaml"}

// runSteps lists the steps a workflow runs with params, in run order, as
// flatten does, but without the steps a skip_if of the form
// "{{<param>}} == <value>" skips for those params: each sub-workflow gets the
// params its step passes, and its own defaults for the rest.
//
// It also leaves out an approval that runs only for the documents an
// approvable contract.check finds unapproved (approvalAfterCheck), once a
// contracts gate ran before it: that gate approved every contract document
// at its current revision, and nothing between changes one.
func runSteps(t *testing.T, content fs.FS, file string, w model.Workflow, params map[string]string) []flatStep {
	t.Helper()
	gated := false
	return runStepsFrom(t, content, file, w, params, &gated)
}

func runStepsFrom(t *testing.T, content fs.FS, file string, w model.Workflow, params map[string]string, gated *bool) []flatStep {
	t.Helper()
	values := map[string]string{}
	for _, p := range w.Params {
		values[p.Name] = p.Default
	}
	for k, v := range params {
		values[k] = v
	}
	approvable := map[string]bool{} // the captures of approvable contract.check steps
	var walk func(list []model.Step) []flatStep
	walk = func(list []model.Step) []flatStep {
		var out []flatStep
		for i := range list {
			s := &list[i]
			if name, value, ok := strings.Cut(s.SkipIf, " == "); ok && strings.HasPrefix(name, "{{") && strings.HasSuffix(name, "}}") &&
				values[strings.TrimSuffix(strings.TrimPrefix(name, "{{"), "}}")] == value {
				continue
			}
			if *gated && approvalAfterCheck(s, approvable) {
				continue
			}
			if s.Builtin == contract.CheckName && s.With["approvable"] == "true" && s.Capture != "" {
				approvable[s.Capture] = true
			}
			if s.Builtin == contract.GateName {
				*gated = true
			}
			out = append(out, flatStep{file, s})
			out = append(out, walk(s.Steps)...)
			if s.Workflow != "" {
				sub := "workflows/" + s.Workflow
				out = append(out, runStepsFrom(t, content, sub, parse(t, content, sub), s.Params, gated)...)
			}
		}
		return out
	}
	return walk(w.Steps)
}

// approvalAfterCheck reports whether a step runs only when the approvable
// contract.check whose capture is in approvable found a document to
// approve: its skip_if is "{{<capture>.approve}} == 0".
func approvalAfterCheck(s *model.Step, approvable map[string]bool) bool {
	name, ok := strings.CutSuffix(s.SkipIf, ".approve}} == 0")
	return ok && strings.HasPrefix(name, "{{") && approvable[strings.TrimPrefix(name, "{{")]
}

// TestSetupRunsGateOnce (P24, J8.7, J8.9, J1b.6): each setup workflow runs
// exactly one contracts gate, after the journey builder, which it runs with
// setup=true so that the setup's gate approves the journeys document too.
func TestSetupRunsGateOnce(t *testing.T) {
	app.RegisterBuiltins()
	shipped := 0
	for _, file := range setupFlows {
		if _, err := fs.Stat(prodcaptain.Content, file); err != nil {
			continue // not in this build yet
		}
		shipped++
		w := parse(t, prodcaptain.Content, file)
		gates, builders, builderAt, gateAt := 0, 0, -1, -1
		for i, f := range runSteps(t, prodcaptain.Content, file, w, nil) {
			s := f.step
			if isGate(s) {
				gates++
				gateAt = i
				if s.Builtin != contract.GateName {
					t.Errorf("%s: %s: %s is a gate other than %s", file, f.file, s.ID, contract.GateName)
				}
			}
			if s.Workflow == "journey-builder-v1.0.yaml" {
				builders++
				builderAt = i
				if s.Params["setup"] != "true" {
					t.Errorf("%s: %s runs the journey builder with setup %q; want true", file, s.ID, s.Params["setup"])
				}
			}
		}
		if gates != 1 {
			t.Errorf("%s runs %d gates; want exactly one, %s", file, gates, contract.GateName)
		}
		if builders != 1 || builderAt > gateAt {
			t.Errorf("%s runs the journey builder %d times, at %d, and the gate at %d; want it once, before the gate", file, builders, builderAt, gateAt)
		}
	}
	if shipped == 0 {
		t.Fatal("no setup workflow ships")
	}

	// J1b.8: onboarding's hand-off approves what the chosen issue cites at the
	// one gate, after the hand-off and before the run ends, and only what an
	// approvable contract.check found unapproved. After the setup's gate it
	// finds nothing, so a first onboarding still has one approval.
	w := parse(t, prodcaptain.Content, onboardingFlow)
	all := flatten(t, prodcaptain.Content, onboardingFlow, w.Steps, map[string]bool{})
	handoffAt, checkAt, approvalAt, finishAt := -1, -1, -1, -1
	approvable := map[string]bool{}
	for i, f := range all {
		s := f.step
		switch {
		case s.ID == "finish":
			finishAt = i
		case s.ID == "handoff":
			handoffAt = i
		case s.Builtin == contract.CheckName && s.With["approvable"] == "true":
			checkAt = i
			approvable[s.Capture] = true
		case approvalAfterCheck(s, approvable):
			approvalAt = i
			if !slices.ContainsFunc(all[i:], func(f flatStep) bool { return f.step.Builtin == contract.GateName }) {
				t.Errorf("%s: the hand-off's approval %s runs no %s", onboardingFlow, s.ID, contract.GateName)
			}
		}
	}
	if handoffAt < 0 || checkAt < handoffAt || approvalAt < checkAt || finishAt < approvalAt {
		t.Errorf("%s: hand-off at %d, its contract check at %d, its approval at %d, finish at %d; want them in that order",
			onboardingFlow, handoffAt, checkAt, approvalAt, finishAt)
	}
	// A gate after an approvable check, with no gate before it, counts.
	probe := "name: probe\nsteps:\n  - id: check\n    builtin: contract.check\n    with:\n      approvable: \"true\"\n    capture: c\n" +
		"  - id: approval\n    skip_if: \"{{c.approve}} == 0\"\n    steps:\n      - id: gate\n        builtin: gate.contracts\n"
	pw, err := loader.ParseWorkflowSource([]byte(probe), "probe-v1.0.yaml", loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := runSteps(t, prodcaptain.Content, "probe-v1.0.yaml", pw, nil); !slices.ContainsFunc(got, func(f flatStep) bool { return isGate(f.step) }) {
		t.Error("an approval after an approvable check, with no gate before it, is left out; want it counted")
	}

	// The check counts the journey builder's own gate when setup is not true.
	probe = "name: probe\nsteps:\n  - id: journeys\n    workflow: journey-builder-v1.0.yaml\n  - id: gate\n    builtin: gate.contracts\n"
	w, err = loader.ParseWorkflowSource([]byte(probe), "probe-v1.0.yaml", loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gates := 0
	for _, f := range runSteps(t, prodcaptain.Content, "probe-v1.0.yaml", w, nil) {
		if isGate(f.step) {
			gates++
		}
	}
	if gates != 2 {
		t.Errorf("a journey builder without setup=true and a gate run %d gates; want 2", gates)
	}
}

// onboardingFlow is the onboarding workflow (J1b).
const onboardingFlow = "workflows/onboard-project-v1.0.yaml"

// onboardingProblems are the ways the steps an onboarding runs, in run order,
// break D4: its contracts approval is the one contracts gate, on the manifest
// contract.manifest builds, after the journeys and the contract drafts and
// before profile.verify, with no docs pull request and none of OldFactory's
// docs-PR approval checks.
func onboardingProblems(list []flatStep) []string {
	var bad []string
	manifests := map[string]bool{} // the captures of contract.manifest steps so far
	gates, journeysAt, draftsAt, gateAt, verifyAt := 0, -1, -1, -1, -1
	for i, f := range list {
		s := f.step
		switch {
		case s.Builtin == "contract.manifest" && s.Capture != "":
			manifests[s.Capture] = true
		case s.Builtin == contract.GateName:
			gates++
			gateAt = i
			ref := strings.TrimSuffix(strings.TrimPrefix(s.With["manifest"], "{{"), ".manifest}}")
			if !manifests[ref] {
				bad = append(bad, f.file+": "+s.ID+" approves "+s.With["manifest"]+", not the manifest a contract.manifest step built before it")
			}
		case s.Workflow == "journey-builder-v1.0.yaml":
			journeysAt = i
		case mentions(s, "contract-doc-update"):
			draftsAt = i
		case s.Builtin == "profile.verify":
			verifyAt = i
		}
		switch {
		case strings.HasPrefix(s.Builtin, "deliver.") || s.Builtin == "comment.post":
			bad = append(bad, f.file+": "+s.ID+" runs "+s.Builtin+": onboarding opens no docs pull request (D4)")
		case mentions(s, "verify-approval") || mentions(s, "check-citations"):
			bad = append(bad, f.file+": "+s.ID+" runs OldFactory's docs-PR approval check (D4)")
		}
	}
	switch {
	case gates != 1:
		bad = append(bad, fmt.Sprintf("%d contracts gates; want exactly one", gates))
	case journeysAt < 0 || journeysAt > gateAt:
		bad = append(bad, "the journey builder doesn't run before the contracts gate")
	case draftsAt < 0 || draftsAt > gateAt:
		bad = append(bad, "the contract drafts don't run before the contracts gate")
	case verifyAt < gateAt:
		bad = append(bad, "profile.verify doesn't run after the contracts gate")
	}
	return bad
}

// TestOnboardingUsesContractsGate (D4, P24, J1b.6): onboarding approves its
// contract documents, the journeys included, at the one contracts gate, on
// the manifest ProdCaptain builds, between the drafts and profile.verify. There
// is no docs-PR approval: no delivery step, no comment, and none of OldFactory's
// verify-approval or check-citations.
func TestOnboardingUsesContractsGate(t *testing.T) {
	app.RegisterBuiltins()
	w := parse(t, prodcaptain.Content, onboardingFlow)
	for _, p := range onboardingProblems(runSteps(t, prodcaptain.Content, onboardingFlow, w, nil)) {
		t.Error(p)
	}
	// Each step the workflow names is registered, so none fails at run time
	// as unknown.
	for _, f := range flatten(t, prodcaptain.Content, onboardingFlow, w.Steps, map[string]bool{}) {
		if b := f.step.Builtin; b != "" && !slices.Contains(steps.Names(), b) {
			t.Errorf("%s: %s runs %s, which is not registered", f.file, f.step.ID, b)
		}
	}

	// The check passes an onboarding with the steps D4 asks for, and finds
	// each way to break it, by name.
	const (
		journeysStep = "  - id: journeys\n    workflow: journey-builder-v1.0.yaml\n    params:\n      setup: \"true\"\n"
		draftsStep   = "  - id: drafts\n    builtin: prompt.compose\n    with:\n      skill: contract-doc-update\n"
		gateSteps    = "  - id: manifest\n    builtin: contract.manifest\n    capture: m\n" +
			"  - id: gate\n    builtin: gate.contracts\n    with:\n      manifest: \"{{m.manifest}}\"\n"
		verifyStep = "  - id: verify\n    builtin: profile.verify\n"
	)
	for name, tc := range map[string]struct{ flow, want string }{
		"D4's order":                   {journeysStep + draftsStep + gateSteps + verifyStep, ""},
		"a docs pull request":          {journeysStep + draftsStep + gateSteps + "  - id: pr\n    builtin: deliver.pr\n" + verifyStep, "no docs pull request"},
		"OldFactory's approval check":          {journeysStep + draftsStep + gateSteps + "  - id: verify-approval\n    command: \"true\"\n" + verifyStep, "approval check"},
		"a gate on another manifest":   {journeysStep + draftsStep + strings.Replace(gateSteps, "{{m.manifest}}", "{{other.manifest}}", 1) + verifyStep, "not the manifest"},
		"verification before the gate": {journeysStep + draftsStep + verifyStep + gateSteps, "profile.verify"},
		"no gate":                      {journeysStep + draftsStep + verifyStep, "0 contracts gates"},
		"drafts after the gate":        {journeysStep + gateSteps + draftsStep + verifyStep, "contract drafts"},
	} {
		probe, err := loader.ParseWorkflowSource([]byte("name: probe\nsteps:\n"+tc.flow), "probe-v1.0.yaml", loader.Options{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := strings.Join(onboardingProblems(runSteps(t, prodcaptain.Content, "probe-v1.0.yaml", probe, nil)), "; ")
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q; want one naming %q", name, got, tc.want)
		}
	}
}
