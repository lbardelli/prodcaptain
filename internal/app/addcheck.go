package app

import (
	"slices"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Add a check (J1.4, #198): a run blocked because its profile requires no
// check has Add a check as its main action, in place of Resume, the same on
// Home, in the sidebar and on its Run screen. It opens the checks form,
// prefilled with the check the project's last setup run found, and runs
// `prodcaptain profile add-check … --for=<run>`, which saves the check, then
// continues the run. With documents to approve as well, the review stays the
// main action and Add a check shows beside it.

// mainAddCheck opens the checks form, then runs Argv with the check's values
// and Params: `prodcaptain profile add-check <id> --command=… [--for=<run>]`.
const mainAddCheck = "add_check"

// checkPrefill is the check the checks form of Add a check starts with: the
// candidate the project's last setup run found, and where it was found.
type checkPrefill struct {
	ID       string `json:"id"`
	Command  string `json:"command"`
	TimeoutS int    `json:"timeout_s"`
	Required bool   `json:"required"`
	Network  bool   `json:"network"`
	Source   string `json:"source,omitempty"`
}

// checkFacts are what the next step says of a run blocked because no check
// is required: whether the profile still requires none (needs), or requires
// one now (added), so Resume goes on; and the check Add a check starts with.
type checkFacts struct {
	needs   bool
	added   bool
	prefill *checkPrefill
	// setup is why the run waits for the project's setup, when it does
	// (#357); then needs and added are false.
	setup *checks.SetupBlock
}

// mainFixSetup runs `prodcaptain setup --fix --for=<run>`, which diagnoses
// the run's own files, repairs what ProdCaptain may, asks for what only the
// operator can provide, and continues the run (#357).
const mainFixSetup = "fix_setup"

// fixSetupAction is the Fix setup button for the run id.
func fixSetupAction(runID string) *mainAction {
	return &mainAction{ID: mainFixSetup, Label: "Fix setup", Short: "Fix setup", Argv: []string{"setup", "--fix"}, Params: map[string]string{"for": runID}}
}

// fixSetupStep is the next step of a run blocked on setup: the reason in one
// plain sentence, and Fix setup as its main action.
func fixSetupStep(info runs.Info, f runFacts) nextStep {
	b := f.checks.setup
	headline := map[string]string{
		checks.BlockPreflight: "This run is blocked: its environment isn't ready",
		checks.BlockChecks:    "This run is blocked: a check can't run here",
		checks.BlockAgent:     "This run is blocked: the agent couldn't run something here",
	}[b.Kind]
	if b.Kind == checks.BlockChecks && b.Check != "" {
		// A pending delivery (J5.7, #350): its reason is the question, and its
		// main action opens the setup view at it.
		line := b.Reason + " Answer it in the project's setup: the delivery continues by itself, with the same ID, once it is answered, and its patch is kept. In a terminal: `prodcaptain setup --fix --for=" + info.ID + "`."
		return nextStep{Headline: headline, Line: line, Tone: toneAttention, Main: answerSetupAction(b.Check)}
	}
	line := b.Reason + " Fix setup diagnoses the run's own files, repairs what ProdCaptain may, asks you for what only you can provide, and then the run continues by itself, with the same ID, from where it stopped. Its edits are kept: `prodcaptain setup --fix --for=" + info.ID + "`."
	return nextStep{Headline: headline, Line: line, Tone: toneAttention, Main: fixSetupAction(info.ID)}
}

// mainAnswerSetup opens the setup view at the question of the outstanding
// requirement a pending delivery waits for (J5.7, #350).
const mainAnswerSetup = "answer_setup"

// answerSetupAction is the Answer in setup button for the requirement of
// check.
func answerSetupAction(check string) *mainAction {
	return &mainAction{ID: mainAnswerSetup, Label: "Answer in setup", Short: "Answer", Question: check}
}

// checkFactsOf are the check facts of the run info, nil unless it is blocked
// because no check is required.
func (a *app) checkFactsOf(info runs.Info) *checkFacts {
	if info.Status != string(model.ParkBlocked) {
		return nil
	}
	if !checks.NeedsCheck(info.Park) {
		home, err := a.home()
		if err != nil {
			return nil
		}
		if b := checks.SetupBlockOf(home, info); b != nil {
			return &checkFacts{setup: b}
		}
		return nil
	}
	c := &checkFacts{needs: true}
	home, err := a.home()
	if err != nil {
		return c
	}
	if p, err := profile.Load(home, info.Project); err == nil {
		if ok, err := p.HasRequiredCheck(); err == nil && ok {
			return &checkFacts{added: true}
		}
	}
	c.prefill = prefillOf(home, info.Project)
	return c
}

// prefillOf is the check Add a check starts with for the project: the first
// required candidate of its last setup run whose ID the profile doesn't
// have, else none (checks.LastCandidate). With the profile unreadable, none:
// what it has can't be known.
func prefillOf(home, project string) *checkPrefill {
	p, err := profile.Load(home, project)
	if err != nil {
		return nil
	}
	have, err := p.Checks()
	if err != nil {
		return nil
	}
	cand, ok := checks.LastCandidate(home, project, have)
	if !ok {
		return nil
	}
	// Required: the check is added so that a delivery has one.
	return &checkPrefill{ID: cand.ID, Command: cand.Command, TimeoutS: cand.TimeoutS, Required: true, Network: cand.Network, Source: cand.Source}
}

// addCheckAction is the Add a check button, for the run id when it continues
// one, with the form's prefill.
func addCheckAction(runID string, prefill *checkPrefill) *mainAction {
	m := &mainAction{ID: mainAddCheck, Label: "Add a check", Short: "Add check", Argv: []string{"profile", "add-check"}, Params: map[string]string{}, Check: prefill}
	if runID != "" {
		m.Params["for"] = runID
	}
	return m
}

// addCheckStep is the next step of a run blocked because no check is
// required (J1.4): Add a check, which then continues it; or Resume, once the
// profile requires one. Its line keeps the other blockers, each with its own
// action.
func addCheckStep(info runs.Info, f runFacts, reason string) nextStep {
	other := withoutAddCheck(otherActions(info), info.ID)
	still := ""
	if len(other) > 0 {
		still = " It still needs you to " + strings.Join(other, "; ") + "."
	}
	if f.checks.added {
		n := nextStep{Headline: "This run is blocked at " + f.step(), Tone: toneAttention,
			Line: "The profile requires a check now. Resume runs the preflight again, with the profile as it is now." + still}
		if slices.Contains(info.Actions, runs.ActionResume) {
			n.Main = &mainAction{ID: runs.ActionResume, Label: "Resume", Short: "Resume"}
		}
		return n
	}
	line := "A delivery is certified by the project's required checks, and a missing check is never a pass. Add a check, such as the command that runs the project's tests: the run then continues by itself."
	if p := f.checks.prefill; p != nil {
		line += " The form starts with " + p.ID + ", which the project's last setup run found."
	}
	if reason != "" && !strings.HasPrefix(reason, "checks.required:") {
		line = reason + " " + line
	}
	return nextStep{Headline: "This run is blocked: no check is required", Tone: toneAttention, Line: line + still,
		Main: addCheckAction(info.ID, f.checks.prefill)}
}

// withoutAddCheck are the actions other, less Add a check for the run id,
// which the step offers as its button.
func withoutAddCheck(other []string, id string) []string {
	var out []string
	for _, a := range other {
		if !strings.Contains(a, "--for="+id+"`") {
			out = append(out, a)
		}
	}
	return out
}

// capitalized is s with its first letter upper-case.
func capitalized(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
