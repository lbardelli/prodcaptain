package app

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/runs"
)

// What the design system shows of a run (ADR-017): its display status, the
// next-step bar with its one main action, the step cards, and why an action
// isn't available. Go chooses all of it from the run's state, by the
// design's status table ("The one blue button, by status"); the extension
// only draws it (P22).

// The six display statuses (J5.1).
const (
	displayWaiting   = "waiting"
	displayRunning   = "running"
	displayStopped   = "stopped"
	displayFailed    = "failed"
	displayCompleted = "completed"
	displayAbandoned = "abandoned"
)

// displayStatus is the display status of a run's status: a run parked at
// any kind waits for the operator; an interrupted run shows as stopped.
func displayStatus(status string) string {
	switch status {
	case runs.Running:
		return displayRunning
	case runs.Stopped, runs.Interrupted:
		return displayStopped
	case runs.Failed:
		return displayFailed
	case runs.Completed:
		return displayCompleted
	case runs.Abandoned:
		return displayAbandoned
	default:
		return displayWaiting
	}
}

// The tones of a next-step bar: the operator's turn, ProdCaptain working, a
// failure, a stopped run, or a run that has ended.
const (
	toneAttention = "attention"
	toneWorking   = "working"
	toneProblem   = "problem"
	toneStopped   = "stopped"
	toneDone      = "done"
)

// The main actions that are places, not CLI commands: on the Run screen, the
// contracts gate's documents, the question and the run's output; the pull
// request it opened; and Start a run on the workflow the run hands off to.
// Every other main action is the ID of an action the run allows.
const (
	mainReview   = "review"
	mainQuestion = "question"
	mainOutput   = "output"
	mainPR       = "pull_request"
	mainStart    = "start"
	// mainApprove starts an approve-contracts run, Argv with Params, for
	// the documents a blocked run needs (J11.3); mainOpenGate opens the gate
	// of the run RunID already waits at, on Screen.
	mainApprove  = "approve_contracts"
	mainOpenGate = "open_gate"
	// mainSave starts a save-contracts run, Argv with Params, for the files
	// a completed setup run left uncommitted (#191).
	mainSave = "save_contracts"
	// mainRecordOutcomes opens the Run screen's Output tab, where the
	// operator records the outcome of each criterion the completed run
	// couldn't confirm (J3.10, J5.7).
	mainRecordOutcomes = "record_outcomes"
)

// mainAction is the one blue button: an allowed action's ID, or a place
// (mainReview, mainQuestion, mainOutput, mainPR, mainStart, mainApprove,
// mainOpenGate). Short is its label in a narrow panel, URL the pull request
// mainPR opens, Workflow and Values the workflow mainStart opens on Start a
// run, and the values its form is prefilled with, Argv and Params the run
// mainApprove starts, and RunID and Screen the gate mainOpenGate opens.
type mainAction struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Short    string            `json:"short"`
	URL      string            `json:"url,omitempty"`
	Workflow string            `json:"workflow,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
	Argv     []string          `json:"argv,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
	RunID    string            `json:"run_id,omitempty"`
	Screen   string            `json:"screen,omitempty"`
	// Project and Worktree name the project mainStart opens in, when it isn't
	// the run's: the project that holds its contracts (#182).
	Project  string `json:"project,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	// Check is the check mainAddCheck's form starts with, when the project's
	// last setup run found one (J1.4).
	Check *checkPrefill `json:"check,omitempty"`
	// Question is the check whose outstanding requirement mainAnswerSetup
	// opens the setup view at (#350).
	Question string `json:"question,omitempty"`
}

// nextAction is one action a completed run hands off to (J1b.8): Start a run
// on Workflow, its form prefilled with Values, and why. Project and Worktree
// name the project it opens in, when it isn't the run's (#182).
type nextAction struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Workflow string            `json:"workflow"`
	Values   map[string]string `json:"values"`
	Why      string            `json:"why"`
	Project  string            `json:"project,omitempty"`
	Worktree string            `json:"worktree,omitempty"`
	// URL is the pull request an action with no workflow leads to: the
	// contracts', until it is merged (#191).
	URL string `json:"url,omitempty"`
	// Check is the check Add a check's form starts with (#198).
	Check *checkPrefill `json:"check,omitempty"`
}

// command is the CLI command that starts the next action's run, its values
// as the form would give them, each word quoted for the shell when it needs
// it, and in the project it opens in when that is another one.
func (n nextAction) command() string {
	words := []string{"prodcaptain", "run", n.Workflow}
	for _, k := range slices.Sorted(maps.Keys(n.Values)) {
		words = append(words, contract.ShellWord(k+"="+n.Values[k]))
	}
	if n.Worktree != "" {
		return "cd " + contract.ShellWord(n.Worktree) + " && " + strings.Join(words, " ")
	}
	return strings.Join(words, " ")
}

// runNext are the next actions of a completed setup run as they stand now:
// for an onboard-project run, those it recorded, the chosen goal or issue
// first, then what the assessment found (J1b.6, J1b.8); and for it and a
// project-inception run, Save the contracts first while the files the run
// wrote aren't on origin's base branch (#191). Any other run has none.
func runNext(info runs.Info) []nextAction {
	if info.Workflow == milestone.Workflow {
		return milestoneNext(info)
	}
	actions, ok := onboarding.SetupNext(context.Background(), info, nil)
	if !ok {
		return nil
	}
	out := make([]nextAction, 0, len(actions))
	for _, a := range actions {
		values := a.Values
		if values == nil {
			values = map[string]string{}
		}
		n := nextAction{ID: a.ID, Label: a.Label, Workflow: a.Workflow, Values: values, Why: a.Why,
			Project: a.Project, Worktree: a.Worktree, URL: a.URL}
		if a.ID == onboarding.AddCheckID {
			if home, ok := runs.HomeOf(info.Dir); ok {
				n.Check = prefillOf(home, info.Project)
			}
		}
		out = append(out, n)
	}
	return out
}

// milestoneNext are a milestone run's Approve and merge actions, one for
// each pull request that waits for the approval of its contract changes
// (J3b.7), whether the run still works or has ended.
func milestoneNext(info runs.Info) []nextAction {
	m := milestoneOf(info)
	if m == nil {
		return nil
	}
	var out []nextAction
	for _, it := range m.Issues {
		if it.State != milestone.StateWaitingApproval || it.PR == nil {
			continue
		}
		out = append(out, nextAction{ID: fmt.Sprintf("approve_merge_%d", it.PR.Number), Label: "Approve and merge",
			Workflow: approveContracts, Values: map[string]string{"pr": strconv.Itoa(it.PR.Number)},
			Why: fmt.Sprintf("#%d %s: %s", it.Issue, it.Title, it.Reason), URL: it.PR.URL})
	}
	// Promote RC to <base> (J3b.11), on a run that has ended, until its
	// promotion is merged.
	if led, err := milestone.ReadLedger(info.Dir); err == nil && milestone.Promotable(info, led) == "" {
		why := fmt.Sprintf("opens the pull request that promotes %s to %s, with this overview; you merge it on GitHub", led.RC.Branch, led.RC.Base)
		url := ""
		if p := led.Promotion; p != nil && p.PR != nil {
			why = fmt.Sprintf("pull request #%d promotes %s to %s: merge it on GitHub, then resume run %s", p.PR.Number, led.RC.Branch, led.RC.Base, p.Run)
			if p.Moved != "" {
				why = fmt.Sprintf("pull request #%d was merged at other revisions than the ones shown: check %s, then resume run %s", p.PR.Number, led.RC.Base, p.Run)
			}
			url = p.PR.URL
		}
		out = append(out, nextAction{ID: "promote_rc", Label: milestone.PromoteLabel(led.RC.Base), Workflow: milestone.PromoteWorkflow,
			Values: map[string]string{"run": info.ID}, Why: why, URL: url})
	}
	return out
}

// nextStep is the next-step bar: one sentence, its supporting line, its tone
// and the main action. A running run has none: there is nothing to do.
type nextStep struct {
	Headline string      `json:"headline"`
	Line     string      `json:"line"`
	Tone     string      `json:"tone"`
	Main     *mainAction `json:"main,omitempty"`
	// Also is the one button beside the main one: Add a check, when a run
	// blocked on documents to approve also needs a required check (J1.4).
	Also *mainAction `json:"also,omitempty"`
}

// runFacts are what the next step reads beyond the run's status: the step
// the run is at, by its label, and its place among the workflow's steps
// (zero when unknown); the documents the gate lists; and the run's summary.
type runFacts struct {
	stepLabel string
	stepN     int
	steps     int
	gateDocs  int
	summary   *review.Summary
	// next are the actions a completed run hands off to.
	next []nextAction
	// handoff is the invalid handoff a blocked run waits at, if it is one.
	handoff *handoffFacts
	// approve are the contract documents whose approval would unblock a
	// blocked run (J11.3), only the ones that still need it; approved tells
	// that the ones it was blocked on were all approved since, elsewhere.
	// lead is the run that already approves one of them, whose gate the run
	// leads to in place of a second approval.
	approve  []string
	approved bool
	lead     *runs.Info
	// contracts are the project's contracts now, for a completed onboarding
	// and a run blocked on their setup (#182).
	contracts *contractsFacts
	// publication is what the run published, approvedDocs the contract
	// documents it approved at its gate, and continued whether it recorded
	// the run its approval continued (#190).
	publication  *publish.Result
	approvedDocs []approvedDoc
	continued    bool
	// milestone is what a milestone run recorded of its issues and report,
	// or nil.
	milestone *milestoneOutput
	// merged is whether the run's pull request is known to be merged
	// (prMerged).
	merged bool
	// doing is what the agent of a running step that asks in the box is
	// doing (ADR-019).
	doing string
	// checks are the facts of a run blocked because no check is required
	// (J1.4, #198), nil for any other.
	checks *checkFacts
	// waitedBy is the running milestone run that resumes this run, parked
	// on quota, by itself, and wait is that run's wait (#218); "" and nil
	// for any other run.
	waitedBy string
	wait     *quotaWait
	// unconfirmed counts the criteria a completed run couldn't confirm that
	// have no outcome yet (J3.10): the run waits for the operator to record
	// them (J5.7).
	unconfirmed int
	// reviewPR is the open pull request a failed or abandoned run's recorded
	// next action reviews again with review-pr (reviewAgainPR), 0 for any
	// other run: Re-run would repeat the whole delivery (J3.8, #326).
	reviewPR int
}

// reviewAgainPR is the pull request the next action of the failed or
// abandoned run info reviews again with review-pr, as its review cycle or its
// readiness recorded it, or 0 when it names no such review. The bar then
// leads where the recorded next action does.
func reviewAgainPR(info runs.Info) int {
	if info.Dir == "" || info.Status != runs.Failed && info.Status != runs.Abandoned {
		return 0
	}
	next := info.Next
	if next == "" {
		// An abandoned run's info has none; its state keeps it.
		_, state, err := runs.Observe(info.Dir)
		if err != nil {
			return 0
		}
		next = state.FailureNext
	}
	l, err := deliver.ReadLedger(info.Dir)
	if err != nil || l.PR == nil || l.PR.Number <= 0 || !strings.Contains(next, "`prodcaptain run review-pr pr="+strconv.Itoa(l.PR.Number)+"`") {
		return 0
	}
	return l.PR.Number
}

// handoffFacts are what the next step says of an invalid handoff a run is
// blocked at (#175): the agent step that wrote it, by its label, and whether
// the file in the worktree is valid now, as when the operator fixed it.
type handoffFacts struct {
	agent string
	fixed bool
}

// position is "Step n of m. ", or "" when unknown.
func (f runFacts) position() string {
	if f.stepN == 0 || f.steps == 0 {
		return ""
	}
	return fmt.Sprintf("Step %d of %d. ", f.stepN, f.steps)
}

// step is the label of the step the run is at, or "its last step".
func (f runFacts) step() string {
	if f.stepLabel == "" {
		return "its last step"
	}
	return f.stepLabel
}

// nextStepOf is the next-step bar of a run, by the design's status table:
//
//	waiting for approval   Review documents   (Stop, Resume, Abandon)
//	waiting for an answer  Answer question    (Stop, Resume, Abandon)
//	interactive step       Open terminal      (Stop, Abandon)
//	blocked on approvals   Review and approve n documents (Stop, Resume, Abandon)
//	blocked or out of quota Resume            (Stop, Abandon)
//	running                none               (Stop)
//	interrupted or stopped Resume             (Re-run, Abandon)
//	failed                 Re-run             (Resume, Abandon)
//	failed, its open PR    End this run       (Resume, Re-run)
//	  to be reviewed again
//	completed              Open output        (Re-run, Delete), only when
//	                       the run has output (#190)
//	abandoned              Re-run             (Delete)
//	abandoned, its open PR Review PR #n again (Re-run, Delete)
//	  to be reviewed again
//
// A main action that is a CLI command is offered only when the run allows it.
func nextStepOf(info runs.Info, f runFacts) nextStep {
	allows := func(id string) bool { return slices.Contains(info.Actions, id) }
	main := func(id, label, short string) *mainAction {
		switch id {
		case mainReview, mainQuestion, mainOutput, mainPR, mainStart:
		default:
			if !allows(id) {
				return nil
			}
		}
		return &mainAction{ID: id, Label: label, Short: short}
	}
	reason := ""
	if info.Park != nil {
		reason = sentence(info.Park.Reason)
	}
	switch info.Status {
	case string(model.ParkApproval):
		label := "Review documents"
		if f.gateDocs == 1 {
			label = "Review 1 document"
		} else if f.gateDocs > 1 {
			label = fmt.Sprintf("Review %d documents", f.gateDocs)
		}
		n := nextStep{Headline: "This run needs you: approve the contracts", Line: f.position() + "The run goes on once you approve them.", Tone: toneAttention}
		if allows(runs.ActionApprove) {
			n.Main = main(mainReview, label, "Review")
		}
		return n
	case string(model.ParkForm):
		if runs.StepQuestion(info.Park) {
			n := stepQuestionStep(info.Park, f)
			switch {
			case !allows(runs.ActionAnswer):
			case stepProposes(info.Park):
				n.Main = main(mainQuestion, "Review the summary", "Review")
			default:
				n.Main = main(mainQuestion, "Answer", "Answer")
			}
			return n
		}
		if form, ok := checks.FormOf(info.Park); ok {
			// The project's checks (#198): a command runs only once confirmed.
			n := nextStep{Headline: "Confirm the project's checks", Tone: toneAttention,
				Line: fmt.Sprintf("%s found %s. Keep, change, add or remove each one, then confirm: ProdCaptain runs only the checks you confirm, and a delivery needs at least one required.",
					capitalized(orText(form.Source, "the setup run")), plural(len(form.Candidates), "check", "checks"))}
			if allows(runs.ActionAnswer) {
				n.Main = main(mainQuestion, "Confirm the checks", "Confirm")
			}
			return n
		}
		if _, ok := checks.PermissionsFormOf(info.Park); ok {
			// The project's permissions, on its first run (J1.8).
			n := nextStep{Headline: "Give the project's permissions", Tone: toneAttention,
				Line: "Say what the project's checks may use, what ProdCaptain may download, and where each platform's evidence can come from. ProdCaptain tries each one you give, then goes on; you can change them later in Review setup."}
			if allows(runs.ActionAnswer) {
				n.Main = main(mainQuestion, "Give the permissions", "Give")
			}
			return n
		}
		q, open := formFacts(info.Park)
		n := nextStep{Headline: "Answer question " + q, Line: openQuestions(open), Tone: toneAttention}
		if q == "" {
			n.Headline = "Answer the question"
		}
		if allows(runs.ActionAnswer) {
			n.Main = main(mainQuestion, "Answer question", "Answer")
		}
		return n
	case string(model.ParkTerminal):
		// The extension continues the step here, in the box (ADR-019).
		return nextStep{Headline: "This step waits for you", Line: f.position() + "Continue to work on " + f.step() + " with the agent: its questions show here.",
			Tone: toneAttention, Main: main(runs.ActionResume, "Continue here", "Continue")}
	case string(model.ParkBlocked):
		// Secret-scan findings wait for the operator's review (J3.11).
		if p, ok := checks.SecretsPark(info.Dir, parkData(info.Park)); ok {
			return secretsStep(p, main)
		}
		// Documents to approve lead, and Add a check shows beside the
		// review while no check is required (J1.4).
		var also *mainAction
		if c := f.checks; c != nil && c.needs {
			also = addCheckAction(info.ID, c.prefill)
		}
		if e := f.elsewhere(); e != nil && len(e.docs) > 0 {
			n := approveThereStep(info, e, reason)
			n.Also = also
			return n
		}
		if len(f.approve) > 0 {
			n := approveStep(info, f, reason)
			n.Also = also
			return n
		}
		if f.checks != nil && f.checks.setup != nil {
			// The cause is the environment, never the project's code (#357).
			return fixSetupStep(info, f)
		}
		if f.checks != nil {
			return addCheckStep(info, f, reason)
		}
		if n, ok := setupStep(info, f, reason); ok {
			return n
		}
		if f.approved || f.elsewhere() != nil {
			line := "None of the contract documents it was blocked on needs approval any more: each is approved, gone, or no longer a contract document. Resume checks its contracts again."
			if other := otherActions(info); len(other) > 0 {
				line += " It still needs you to " + strings.Join(other, "; ") + "."
			}
			return nextStep{Headline: "This run is blocked at " + f.step(), Line: line, Tone: toneAttention, Main: main(runs.ActionResume, "Resume", "Resume")}
		}
		if h := f.handoff; h != nil {
			// The agent step writes its handoff again; a handoff fixed in
			// place is checked again by Resume. Never the whole run's Re-run.
			if h.fixed {
				return nextStep{Headline: "This run is blocked at " + h.agent + ": its handoff was invalid",
					Line: "The handoff is valid now. Resume checks it again and goes on.", Tone: toneAttention, Main: main(runs.ActionResume, "Resume", "Resume")}
			}
			return nextStep{Headline: "This run is blocked at " + h.agent + ": its handoff is invalid",
				Line: orText(reason, "The agent wrote an invalid handoff.") + " The agent writes it again in a new session; the step's other files stay.",
				Tone: toneAttention, Main: main(runs.ActionFixHandoff, "Ask the agent to fix its handoff", "Fix handoff")}
		}
		if b, ok := runs.BlockerOf(info); ok {
			return recoverStep(info, b, reason, main)
		}
		return nextStep{Headline: "This run is blocked at " + f.step(), Line: orText(reason, "Resume it once the cause is fixed."),
			Tone: toneAttention, Main: main(runs.ActionResume, "Resume", "Resume")}
	case string(model.ParkQuota):
		if f.waitedBy != "" {
			return f.wait.childStep(f.waitedBy)
		}
		return nextStep{Headline: "This run is out of quota", Line: orText(reason, "Resume it once the quota resets."),
			Tone: toneAttention, Main: main(runs.ActionResume, "Resume", "Resume")}
	case runs.Running:
		if m := f.milestone; m != nil && m.QuotaWait != nil {
			return m.QuotaWait.step(f)
		}
		line := f.position() + "Nothing for you to do."
		if f.doing != "" {
			line = f.position() + "The agent: " + strings.ToLower(f.doing[:1]) + f.doing[1:] + ". Nothing for you to do."
		}
		return nextStep{Headline: "Working on " + f.step(), Line: line, Tone: toneWorking}
	case runs.Interrupted:
		return nextStep{Headline: "This run was interrupted", Line: "It can go on from " + f.step() + ".", Tone: toneStopped,
			Main: main(runs.ActionResume, "Resume", "Resume")}
	case runs.Stopped:
		return nextStep{Headline: "You stopped this run", Line: "It can go on from " + f.step() + ".", Tone: toneStopped,
			Main: main(runs.ActionResume, "Resume", "Resume")}
	case runs.Failed:
		if b, ok := runs.BlockerOf(info); ok {
			n := recoverStep(info, b, sentence(info.Reason), main)
			n.Headline, n.Tone = "This run failed at "+f.step()+": its worktree blocks it", toneProblem
			return n
		}
		if f.reviewPR > 0 {
			// The run holds the worktree until it ends, so it ends first.
			return nextStep{Headline: "This run failed at " + f.step(),
				Line: strings.TrimSpace(sentence(info.Reason) + fmt.Sprintf(" Its work is kept in pull request #%d. End this run, then review the pull request again: only its checks and review run again.", f.reviewPR)),
				Tone: toneProblem, Main: main(runs.ActionAbandon, "End this run", "End run")}
		}
		line := orText(sentence(info.Reason), "Re-run it, or resume it once the cause is fixed.")
		if info.ModelRefused != nil && info.Next != "" {
			// #93: the step runs again only on a model the operator chooses.
			line += " To go on with another model of your choice: `" + info.Next + "`."
		}
		return nextStep{Headline: "This run failed at " + f.step(), Line: line,
			Tone: toneProblem, Main: main(runs.ActionRerun, "Re-run", "Re-run")}
	case runs.Completed:
		todo := 0
		if f.summary != nil && f.summary.Handoff != nil {
			todo = len(f.summary.Handoff.OperatorActions)
		}
		left := "Nothing is left for you to do."
		switch {
		case todo == 1:
			left = "1 thing is left for you to do."
		case todo > 1:
			left = fmt.Sprintf("%d things are left for you to do.", todo)
		}
		if m := f.milestone; m != nil && info.Workflow == milestone.Workflow {
			// What the run delivered (#203), and Approve and merge first
			// when a pull request waits for it (J3b.7).
			main := main(mainOutput, "Open output", "Output")
			if len(f.next) > 0 {
				first := f.next[0]
				main = &mainAction{ID: mainApprove, Label: first.Label, Short: "Approve", Argv: []string{"run", approveContracts}, Params: first.Values}
			}
			return milestoneDone(info, m, main)
		}
		if f.unconfirmed > 0 {
			// Criteria the run couldn't confirm wait for their outcomes, after
			// the merge too: the issue stays open until then (J3.10, J5.7).
			return nextStep{Headline: "Done. " + plural(f.unconfirmed, "criterion is", "criteria are") + " not confirmed",
				Line: "Record the outcome of each, confirmed or not met: ProdCaptain posts it on the issue, and closes the issue once every criterion is confirmed. A criterion not met leaves the issue open, for a new delivery.",
				Tone: toneAttention, Main: &mainAction{ID: mainRecordOutcomes, Label: "Record outcomes", Short: "Record"}}
		}
		if len(f.next) > 0 {
			// The hand-off: Start a run on the chosen goal or issue, prefilled;
			// or first the contracts' setup, in the project that holds them.
			first := f.next[0]
			m := main(mainStart, first.Label, "Start")
			m.Workflow, m.Values, m.Project, m.Worktree = first.Workflow, first.Values, first.Project, first.Worktree
			switch {
			case first.Workflow == approveContracts && first.Worktree == "":
				// Review and approve the documents: approve-contracts is
				// hidden from Start a run, so it starts here, as on a blocked
				// run (#182).
				m = &mainAction{ID: mainApprove, Label: first.Label, Short: "Approve", Argv: []string{"run", approveContracts}, Params: first.Values}
			case first.Workflow == onboarding.SaveWorkflow:
				// Save the contracts: save-contracts is hidden from Start a
				// run, and one confirmation starts it (#191).
				m = &mainAction{ID: mainSave, Label: first.Label, Short: "Save", Argv: []string{"run", onboarding.SaveWorkflow}, Params: first.Values}
			case first.ID == onboarding.SaveID && first.URL != "":
				m = &mainAction{ID: mainPR, Label: first.Label, Short: "Pull request", URL: first.URL}
			case first.ID == onboarding.SaveID:
				m = main(mainOutput, "Open output", "Output")
			case first.ID == onboarding.AddCheckID:
				m = addCheckAction("", first.Check)
			}
			line := first.Why
			if first.ID == onboarding.SaveID && f.publication != nil && len(f.publication.Issues) > 0 {
				// #66: the publication result says the documents come first.
				line = plural(f.publication.Created+f.publication.Reused, "issue is", "issues are") +
					" published. Save the documents the run left uncommitted before delivering them. " + line
			}
			if first.ID == onboarding.ContractsID {
				line += " Plan a new feature is offered once every contract document is approved."
			}
			if more := len(f.next) - 1; more == 1 {
				line += " 1 more next action is in the output."
			} else if more > 1 {
				line += fmt.Sprintf(" %d more next actions are in the output.", more)
			}
			return nextStep{Headline: "Done. Next: " + first.Label, Line: line, Tone: toneDone, Main: m}
		}
		if f.summary != nil && f.summary.PR != nil && f.summary.PR.URL != "" {
			// The pull request exists: the button views it (#203). Only a
			// merge ProdCaptain knows of is said; otherwise the headline says
			// what the run did, not that the pull request is still open.
			m := main(mainPR, "View pull request", "Pull request")
			m.URL = f.summary.PR.URL
			head := "Done. It opened " + prName(f.summary.PR)
			if f.merged {
				head = "Done. The pull request is merged"
			}
			return nextStep{Headline: head, Line: left, Tone: toneDone, Main: m}
		}
		if f.publication != nil && len(f.publication.Issues) > 0 {
			return publishedStep(f.publication, main(mainOutput, "Open output", "Output"))
		}
		if !f.hasOutput() {
			// Nothing to show: no Open output onto an empty page (#190).
			return nextStep{Headline: "Done", Line: left, Tone: toneDone}
		}
		if n := len(f.approvedDocs); n > 0 && todo == 0 {
			return nextStep{Headline: "Done. " + plural(n, "document is", "documents are") + " approved", Line: left, Tone: toneDone,
				Main: main(mainOutput, "Open output", "Output")}
		}
		return nextStep{Headline: "Done", Line: left, Tone: toneDone, Main: main(mainOutput, "Open output", "Output")}
	case runs.Abandoned:
		if f.reviewPR > 0 {
			// ProdCaptain doesn't ask GitHub whether it is still open.
			m := main(mainStart, fmt.Sprintf("Review PR #%d again", f.reviewPR), "Review PR")
			m.Workflow, m.Values = "review-pr", map[string]string{"pr": strconv.Itoa(f.reviewPR)}
			return nextStep{Headline: "This run was abandoned", Line: fmt.Sprintf("Its work is kept in pull request #%d. While it is open, review it again: only its checks and review run again. Re-run repeats the whole delivery.", f.reviewPR),
				Tone: toneStopped, Main: m}
		}
		return nextStep{Headline: "This run was abandoned", Line: "Re-run it to start again from the beginning.", Tone: toneStopped,
			Main: main(runs.ActionRerun, "Re-run", "Re-run")}
	}
	return nextStep{Headline: info.Status, Tone: toneStopped}
}

// recoverStep is the next step of a run its worktree blocks (J5.10): Recover
// the worktree, which saves the changes, cleans the checkout and resumes the
// run; or, for a stale registration that holds the run's branch, removing it,
// which the operator confirms. A live checkout on the branch is the
// operator's to move first. main makes the button, when the run allows it.
func recoverStep(info runs.Info, b runs.Blocker, reason string, main func(id, label, short string) *mainAction) nextStep {
	n := nextStep{Tone: toneAttention}
	switch {
	case b.Branch != "" && b.Stale && !b.Locked:
		n.Headline = "This run is blocked: a stale registration holds its branch"
		n.Line = orText(reason, "A checkout whose folder is gone still holds the branch "+b.Branch+".") +
			" Removing it removes that registration only, never another, then the run resumes with the same ID."
		n.Main = main(runs.ActionRemoveStale, "Remove the stale registration", "Remove")
	case b.Branch != "":
		n.Headline = "This run is blocked: another checkout is on its branch"
		n.Line = orText(reason, "Another checkout is on the branch "+b.Branch+".") +
			" ProdCaptain never moves another checkout: move it off the branch yourself, then Recover the worktree checks again and resumes the run."
		n.Main = main(runs.ActionRecover, "Recover the worktree", "Recover")
	default:
		n.Headline = "This run is blocked: its worktree isn't clean"
		n.Line = orText(reason, "The checkout has changes.") +
			" Recover the worktree saves every staged, unstaged and untracked change in a run folder, where you can restore them, cleans the checkout, ignored files left alone, and resumes the run with the same ID."
		n.Main = main(runs.ActionRecover, "Recover the worktree", "Recover")
	}
	return n
}

// otherActions are the actions of a blocked run's other blockers, the ones
// an approval can't fix, which its park's next action gives after the
// approval's.
func otherActions(info runs.Info) []string {
	var other []string
	if info.Park != nil {
		for _, a := range strings.Split(info.Park.Next, "; ") {
			// The approval for this run, here or in the project that holds
			// its contracts, continues it by itself.
			if a != "" && !strings.Contains(a, "`"+contract.ApproveCommand(info.ID)+"`") {
				other = append(other, a)
			}
		}
	}
	return other
}

// continuesRun tells whether approving at the gate of lead, the run that
// already approves documents the run info is blocked on, continues info by
// itself: only an approve-contracts run for info does (contract.continue).
// With no lead, the approval Go offers is that run.
func continuesRun(info runs.Info, lead *runs.Info) bool {
	return lead == nil || lead.Workflow == approveContracts && lead.Params["for"] == info.ID
}

// withoutLead are the actions other, less any that names lead's status:
// the run's next action names lead itself.
func withoutLead(other []string, lead *runs.Info) []string {
	return slices.DeleteFunc(other, func(a string) bool { return strings.Contains(a, "`prodcaptain status "+lead.ID+"`") })
}

// approveStep is the next step of a run blocked on contract documents an
// approval resolves (J11.3): Review and approve n documents, which starts an
// approve-contracts run for it, in place of Resume; or the gate of the run
// that already approves them. Its line keeps every blocker, the ones an
// approval can't fix included, each with its own action.
// setupStep is the next step of a run blocked on its project's contracts
// (#182), and ok is false for any other blocked run:
//
//   - parked by contract.roles, with no contract role mapped: the contract
//     setup, in the project that holds the contracts; once it maps roles,
//     Resume, which keeps the run's goal;
//   - parked by a design whose contracts another project holds: planning it
//     there;
//   - blocked by an agent whose step runs again on resume: planning it in the
//     project that holds the contracts, when a design's are another
//     project's now; else the contract setup while no role is mapped; else
//     Resume.
func setupStep(info runs.Info, f runFacts, reason string) (nextStep, bool) {
	s, parked := contract.SetupOf(info.Park)
	_, rerun := handoff.RerunOf(info.Park)
	if !parked && !rerun {
		return nextStep{}, false
	}
	c := f.contracts
	start := func(a contract.SetupAction, line string) nextStep {
		label := a.Label
		if a.Linked && a.Workflow != "feature-intake" {
			label += " in " + a.Project
		}
		m := &mainAction{ID: mainStart, Label: label, Short: "Set up", Workflow: a.Workflow, Values: a.Values}
		if a.Linked {
			m.Project, m.Worktree = a.Project, a.Worktree
		}
		return nextStep{Headline: "This run is blocked: its contracts aren't set up", Line: line, Tone: toneAttention, Main: m}
	}
	resume := func(line string) nextStep {
		n := nextStep{Headline: "This run is blocked at " + f.step(), Line: line, Tone: toneAttention}
		if slices.Contains(info.Actions, runs.ActionResume) {
			n.Main = &mainAction{ID: runs.ActionResume, Label: "Resume", Short: "Resume"}
		}
		return n
	}
	switch {
	case parked && s.Workflow == contract.OnboardWorkflow:
		if c != nil && c.mapped {
			return resume("The contracts are set up now. Resume goes on, and keeps the run's goal."), true
		}
		if c != nil && c.setup != nil {
			s = *c.setup
		}
		return start(s, s.Why+" Then resume this run: it keeps its goal."), true
	case parked:
		n := start(s, s.Why)
		n.Headline = "This run is blocked: its contracts are another project's"
		return n, true
	case c != nil && c.planThere != nil:
		// Resume would run the agent again, to be refused here.
		n := start(*c.planThere, c.planThere.Why+" Then end this run with `prodcaptain abandon "+info.ID+"`.")
		n.Headline = "This run is blocked: its contracts are another project's"
		return n, true
	case c != nil && !c.mapped && c.setup != nil:
		return start(*c.setup, orText(reason, "The agent is blocked.")+" Set up the contracts, then resume this run: the step runs again with them, and the run keeps its earlier steps."), true
	}
	return resume(orText(reason, "The agent is blocked.") + " Once the cause is fixed, Resume runs the step again, with the project as it is then, and keeps the earlier steps."), true
}

func approveStep(info runs.Info, f runFacts, reason string) nextStep {
	n := len(f.approve)
	docs := "1 contract document isn't"
	label := "Review and approve 1 document"
	if n > 1 {
		docs = fmt.Sprintf("%d contract documents aren't", n)
		label = fmt.Sprintf("Review and approve %d documents", n)
	}
	other := otherActions(info)
	// Only a review for this run continues it: after any other, Resume
	// checks again. A run that waits for that review names it in its next
	// action, which the line gives in place of the other blockers'.
	lead := f.lead
	continues := continuesRun(info, lead)
	if lead != nil {
		other = withoutLead(other, lead)
	}
	after := " Once you approve them, the run continues on its own."
	switch {
	case continues && len(other) > 0:
		after = " Once you approve them, the run continues and checks again; it then still needs you to " + strings.Join(other, "; ") + "."
	case !continues:
		after = fmt.Sprintf(" Run %s (%s) already reviews them: approve them there, then resume this run, which checks its contracts again.", lead.ID, workflowTitle(lead.Workflow))
		if len(other) > 0 {
			after += " It still needs you to " + strings.Join(other, "; ") + "."
		}
	}
	step := nextStep{Headline: "This run is blocked: " + docs + " approved", Tone: toneAttention, Line: strings.TrimSpace(reason + after)}
	if lead != nil {
		screen := "run"
		switch lead.Workflow {
		case approveContracts:
			screen = "contracts"
		case journeyFlow:
			screen = "journeys"
		}
		m := &mainAction{ID: mainOpenGate, Label: "Open its gate", Short: "Gate", RunID: lead.ID, Screen: screen}
		if lead.Workflow == approveContracts {
			m.Label, m.Short = "Open the review", "Review"
		}
		step.Main = m
		if continues {
			step.Line += fmt.Sprintf(" Run %s (%s) already reviews them: approve them there.", lead.ID, workflowTitle(lead.Workflow))
		}
		return step
	}
	step.Main = &mainAction{ID: mainApprove, Label: label, Short: "Approve", Argv: []string{"run", approveContracts}, Params: map[string]string{"for": info.ID}}
	return step
}

// elsewhere are the facts of the documents of another project a blocked run
// waits for, or nil.
func (f runFacts) elsewhere() *elsewhereFacts {
	if f.contracts == nil {
		return nil
	}
	return f.contracts.elsewhere
}

// approveThereStep is the next step of a run blocked on documents of the
// project that holds its contracts (#182, J11.3): reviewing them there, by an
// approve-contracts run for this run, which then continues it; or the review
// that project already has under way. Its line keeps the other blockers.
func approveThereStep(info runs.Info, e *elsewhereFacts, reason string) nextStep {
	n, holder := len(e.docs), e.src.ID()
	docs := "1 contract document isn't"
	label := "Review and approve 1 document"
	if n > 1 {
		docs = fmt.Sprintf("%d contract documents aren't", n)
		label = fmt.Sprintf("Review and approve %d documents", n)
	}
	after := " Approve them there: that approval continues this run, which checks its contracts again."
	other := otherActions(info)
	if lead := e.lead; lead != nil {
		label = "Open its review"
		other = withoutLead(other, lead)
		if !continuesRun(info, lead) {
			after = fmt.Sprintf(" Run %s (%s) of %s already reviews them: approve them there, then resume this run, which checks its contracts again.", lead.ID, workflowTitle(lead.Workflow), holder)
		}
	}
	if len(other) > 0 {
		after += " It still needs you to " + strings.Join(other, "; ") + "."
	}
	return nextStep{Headline: "This run is blocked: " + docs + " approved in " + holder, Tone: toneAttention, Line: strings.TrimSpace(reason + after),
		Main: &mainAction{ID: mainStart, Label: label + " in " + holder, Short: "Approve", Workflow: approveContracts,
			Values: map[string]string{"for": info.ID}, Project: holder, Worktree: e.src.Worktree()}}
}

// stateLine is a run's one-line state in the sidebar.
func stateLine(info runs.Info, f runFacts) string {
	switch info.Status {
	case string(model.ParkApproval):
		return "Approve the contracts"
	case string(model.ParkForm):
		if runs.StepQuestion(info.Park) {
			if stepProposes(info.Park) {
				return "Accept " + f.step() + ", or ask for a change"
			}
			return "Answer " + f.step() + "'s question"
		}
		if _, ok := checks.FormOf(info.Park); ok {
			return "Confirm the project's checks"
		}
		if _, ok := checks.PermissionsFormOf(info.Park); ok {
			return "Give the project's permissions"
		}
		if q, _ := formFacts(info.Park); q != "" {
			return "Answer question " + q
		}
		return "Answer the question"
	case string(model.ParkTerminal):
		return "Continue " + f.step() + " with the agent"
	case string(model.ParkBlocked):
		if e := f.elsewhere(); e != nil && len(e.docs) == 1 {
			return "Blocked: 1 document needs approval in " + e.src.ID()
		} else if e != nil && len(e.docs) > 1 {
			return fmt.Sprintf("Blocked: %d documents need approval in %s", len(e.docs), e.src.ID())
		}
		if n := len(f.approve); n == 1 {
			return "Blocked: 1 document needs approval"
		} else if n > 1 {
			return fmt.Sprintf("Blocked: %d documents need approval", n)
		}
		if f.handoff != nil {
			return "Blocked at " + f.handoff.agent + ": invalid handoff"
		}
		if f.checks != nil && f.checks.needs {
			return "Blocked: no check is required"
		}
		if f.checks != nil && f.checks.setup != nil {
			return "Blocked: setup needs fixing"
		}
		return "Blocked at " + f.step()
	case string(model.ParkQuota):
		if at := quotaReset(info.Park); at != "" {
			return "Out of quota at " + f.step() + " until " + at
		}
		return "Out of quota at " + f.step()
	case runs.Running:
		if m := f.milestone; m != nil && m.QuotaWait != nil {
			return fmt.Sprintf("Waiting for the usage limit to reset%s, then #%d", m.QuotaWait.until(), m.QuotaWait.Issue)
		}
		return "Running " + f.step()
	case runs.Interrupted:
		return "Interrupted at " + f.step()
	case runs.Stopped:
		return "Stopped at " + f.step()
	case runs.Failed:
		return "Failed at " + f.step()
	case runs.Completed:
		if f.summary != nil && f.summary.PR != nil {
			if f.merged {
				return "Pull request merged"
			}
			return "Opened " + prName(f.summary.PR)
		}
		return "Completed"
	case runs.Abandoned:
		return "Abandoned"
	}
	return info.Status
}

// prName is "pull request #n", or "a pull request" when its number is
// unknown.
func prName(pr *review.PR) string {
	if pr.Number <= 0 {
		return "a pull request"
	}
	return fmt.Sprintf("pull request #%d", pr.Number)
}

// quotaReset is when the account a quota park waits on resets, in local
// time as the park's reason writes it, or "" when the park doesn't record it.
func quotaReset(p *model.Park) string {
	if p == nil {
		return ""
	}
	var at string
	switch d := p.Data.(type) {
	case runs.QuotaPark:
		at = d.ResetsAt
	case map[string]any:
		at, _ = d["resets_at"].(string)
	}
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04 MST")
}

// formFacts are the number of the question a form park asks, "" when it has
// none, and how many questions are still open.
func formFacts(p *model.Park) (string, int) {
	if p == nil {
		return "", 0
	}
	data, _ := p.Data.(map[string]any)
	q := ""
	switch n := data["n"].(type) {
	case float64:
		q = fmt.Sprintf("%d", int(n))
	case int:
		q = fmt.Sprintf("%d", n)
	}
	open, _ := data["open_questions"].([]any)
	return q, len(open)
}

// stepQuestionStep is the next step of a run waiting at an interactive
// step's pause in the box (ADR-019): its questions, or its proposal to
// finish.
func stepQuestionStep(p *model.Park, f runFacts) nextStep {
	if stepProposes(p) {
		return nextStep{Headline: "Step " + f.step() + " proposes to finish", Line: "Read the agent's summary, then accept it or ask for a change. Accepting is not an approval of the contracts.", Tone: toneAttention}
	}
	data, _ := p.Data.(map[string]any)
	questions, _ := data["questions"].([]any)
	line := "The agent waits for your answer."
	if n := len(questions); n > 1 {
		line = fmt.Sprintf("The agent asks %d questions and waits for your answers.", n)
	}
	return nextStep{Headline: "Step " + f.step() + " asks you", Line: line, Tone: toneAttention}
}

// stepProposes reports whether the interactive step's pause in the box is
// its proposal to finish, which has no question.
func stepProposes(p *model.Park) bool {
	data, _ := p.Data.(map[string]any)
	questions, _ := data["questions"].([]any)
	return len(questions) == 0
}

func openQuestions(n int) string {
	switch n {
	case 0:
		return "No other question is open."
	case 1:
		return "1 other question is still open."
	}
	return fmt.Sprintf("%d other questions are still open.", n)
}

// sentence is s with a capital first letter and a full stop.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "?") && !strings.HasSuffix(s, "!") {
		s += "."
	}
	return s
}

func orText(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

// runControls are the run actions the Run screen always draws, in the
// header or under More actions; a park's own actions (approve, answer) are
// the parked step's.
var runControls = []string{runs.ActionStop, runs.ActionResume, runs.ActionRerun, runs.ActionAbandon, runs.ActionDelete}

// unavailable says, for each run control the run doesn't allow now, when it
// becomes available, so a disabled button is never silent.
func unavailable(info runs.Info) map[string]string {
	ended := info.Status == runs.Completed || info.Status == runs.Abandoned
	out := map[string]string{}
	for _, id := range runControls {
		if slices.Contains(info.Actions, id) {
			continue
		}
		var why string
		switch id {
		case runs.ActionStop:
			why = "Stop is available while the run is running or waiting for you."
			if ended {
				why = "The run has ended: there is nothing to stop."
			}
		case runs.ActionResume:
			why = "Resume becomes available when the run stops."
			if ended {
				why = "An ended run can't resume. Re-run it instead."
			}
		case runs.ActionRerun:
			why = "Re-run becomes available when the run stops."
		case runs.ActionAbandon:
			why = "Abandon becomes available when the run stops."
			if ended {
				why = "The run has already ended."
			}
		case runs.ActionDelete:
			why = "Delete becomes available once the run is completed or abandoned."
		}
		out[id] = why
	}
	return out
}

// runRow is one run in the sidebar and on Home: what it is, its display
// status, its one-line state, its next step, the one worded action the
// sidebar shows beside it, the label of the button that opens it, and every
// action it allows, for the sidebar's selection.
type runRow struct {
	RunID         string   `json:"run_id"`
	Workflow      string   `json:"workflow"`
	Title         string   `json:"title"`
	Status        string   `json:"status"`
	DisplayStatus string   `json:"display_status"`
	State         string   `json:"state"`
	NextStep      nextStep `json:"next_step"`
	// Inline is the ID of the one action the sidebar's row shows, "" for
	// none: Stop on a running run, the main action on a stopped or failed
	// one.
	Inline string `json:"inline,omitempty"`
	// Open is the label of the button that opens the run's screen.
	Open    string   `json:"open"`
	Actions []action `json:"actions"`
	// Waiting marks a completed run with criteria not confirmed: it is listed
	// under Waiting for you, and counted there, with Record outcomes as its
	// main action (J5.7).
	Waiting bool `json:"waiting,omitempty"`
}

// waits tells whether the row is listed under Waiting for you (J5.7).
func (r runRow) waits() bool { return r.DisplayStatus == displayWaiting || r.Waiting }

// rowOf is the row of a run, from what rowFacts reads of it.
func rowOf(info runs.Info, f runFacts) runRow {
	r := runRow{RunID: info.ID, Workflow: info.Workflow, Title: workflowTitle(info.Workflow), Status: info.Status,
		DisplayStatus: displayOf(info, f), State: stateLine(info, f), NextStep: nextStepOf(info, f),
		Open: "Open", Actions: runActions(info)}
	switch r.DisplayStatus {
	case displayRunning:
		// A run a milestone run waits on shows no Stop of its own: that
		// Stop would stop it, not the wait, and leave it to be resumed by
		// hand. The milestone run's Stop ends the wait.
		if f.waitedBy == "" && slices.Contains(info.Actions, runs.ActionStop) {
			r.Inline = runs.ActionStop
		}
	case displayStopped, displayFailed:
		// Ending a run asks to confirm, which only the run's screen does.
		if m := r.NextStep.Main; m != nil && m.ID != runs.ActionAbandon && slices.Contains(info.Actions, m.ID) {
			r.Inline = m.ID
		}
	}
	if r.DisplayStatus == displayFailed {
		r.Open = "See what failed"
	}
	r.Waiting = r.DisplayStatus == displayCompleted && f.unconfirmed > 0
	return r
}

// workflowTitles are the workflows' names in plain words, as the design
// writes them; a workflow without one shows its name.
var workflowTitles = map[string][2]string{
	"feature-intake":    {"Plan a new feature", "Drafts a feature brief from a goal or an issue, designs it, and gets its contracts approved."},
	"plan-to-issues":    {"Turn a plan into issues", "Publishes a reviewed plan's issues on GitHub."},
	"develop-issue":     {"Develop an issue", "Implements one GitHub issue, checks it, has it reviewed and opens a pull request."},
	"deliver-milestone": {"Deliver milestone", "Delivers a milestone's eligible issues one at a time, waits out quota limits, and merges only with auto-merge on."},
	"promote-milestone": {"Promote a milestone", "Opens the pull request that promotes a milestone's release-candidate branch to the base branch, then closes the promoted issues once you merge it."},
	"review-pr":         {"Review a pull request", "Reviews an open pull request, challenges the findings and posts the review."},
	"journey-builder":   {"Map user journeys", "Writes the project's user journeys through guided questions."},
	"approve-contracts": {"Approve contract documents", "Approves chosen contract documents at the contracts gate, from the Journeys or Contracts screen or for a blocked run."},
	"save-contracts":    {"Save the contracts", "Opens one pull request with the files a setup run wrote, the contracts approved at its gate among them."},
	"doc-triage":        {"Doc triage", "Finds stale documentation, with evidence, and opens one docs issue for each finding. It runs only when you start it."},
	"audit-tests":       {"Audit tests", "Ranks the slowest tests from the project's timing reports, has the top ones reviewed, and opens one issue for each actionable finding."},
	"run-skill":         {"Run one skill", "Runs one skill with the project's context."},
	"project-inception": {"New project", "Sets up a project with nothing built yet: its brief, design and contracts, then its first backlog."},
	"onboard-project":   {"Onboard existing project", "Brings in a GitHub project that has software, history or a backlog, and hands it off to one goal or issue."},
}

func workflowTitle(name string) string {
	if t, ok := workflowTitles[name]; ok {
		return t[0]
	}
	return name
}

func workflowSummary(name, description string) string {
	if t, ok := workflowTitles[name]; ok {
		return t[1]
	}
	return description
}

// The tones of a step card.
const (
	cardDone    = "done"
	cardCurrent = "current"
	cardWaiting = "waiting"
	cardFailed  = "failed"
	cardStopped = "stopped"
	cardPending = "pending"
	cardSkipped = "skipped"
)

// nodeCard is how a step's card reads: who runs it ("Drafter · opus", "You"
// or "ProdCaptain"), its status in words, and its tone. A container has a
// group title instead ("design sub-workflow").
type nodeCard struct {
	Who    string `json:"who,omitempty"`
	Status string `json:"status"`
	Tone   string `json:"tone"`
	Group  string `json:"group,omitempty"`
}

// The built-ins that wait for the operator: their step is the operator's.
var operatorBuiltins = []string{"gate.contracts", "form.ask"}

// cardOf is the card of a graph node.
func cardOf(n graphNode, container bool) nodeCard {
	c := nodeCard{}
	switch {
	case n.Kind == "agent" && slices.Contains(n.Badges, badgeInteractive):
		c.Who = "You, with " + roleName(roleOf(n))
	case n.Kind == "agent":
		c.Who = roleName(roleOf(n))
		if n.Agent != nil {
			model := n.Agent.Model
			if model == "" {
				model = n.Agent.Provider
			}
			c.Who += " · " + model
		}
	case n.Kind == "ui" || n.State == string(model.ParkApproval) || n.State == string(model.ParkForm) || slices.ContainsFunc(n.Badges, func(b string) bool {
		name, _, _ := strings.Cut(b, "@")
		return slices.Contains(operatorBuiltins, name)
	}):
		c.Who = "You"
	default:
		c.Who = "ProdCaptain"
	}
	pass := ""
	if n.Iteration != nil && n.Budget != nil {
		pass = fmt.Sprintf("pass %d of %d", *n.Iteration, *n.Budget)
	}
	switch n.State {
	case nodeDone:
		c.Status, c.Tone = "✓ Done", cardDone
		if pass != "" {
			c.Status += ", " + pass
		}
	case nodePending:
		c.Status, c.Tone = "Not started", cardPending
	case nodeSkipped:
		c.Status, c.Tone = "Skipped", cardSkipped
	case runs.Running:
		c.Status, c.Tone = "Running", cardCurrent
		if pass != "" {
			c.Status = strings.ToUpper(pass[:1]) + pass[1:]
		}
	case runs.Failed:
		c.Status, c.Tone = "Failed", cardFailed
		if n.Repair != nil {
			c.Status += fmt.Sprintf(", repair %d of %d", n.Repair.Attempts, n.Repair.Budget)
		}
	case runs.Stopped, runs.Interrupted:
		c.Status, c.Tone = "Stopped", cardStopped
	case runs.Completed:
		c.Status, c.Tone = "✓ Done", cardDone
	case runs.Abandoned:
		c.Status, c.Tone = "Abandoned", cardStopped
	default: // a park's kind
		c.Status, c.Tone = "Waiting for you", cardWaiting
	}
	if container {
		c.Who = ""
		c.Group = n.Label + " " + strings.ReplaceAll(n.Kind, "-", " ")
		if n.Kind == "sub-workflow" {
			c.Group = n.Label + " sub-workflow"
		}
	}
	return c
}

func roleOf(n graphNode) string {
	if n.Agent != nil && n.Agent.Role != "" {
		return n.Agent.Role
	}
	return n.Role
}

// roleName is a role in words: "drafter" is "Drafter".
func roleName(role string) string {
	if role == "" {
		return "Agent"
	}
	return strings.ToUpper(role[:1]) + strings.ReplaceAll(role[1:], "_", " ")
}

// gateParkDocs are the documents a contracts-gate park lists.
func gateParkDocs(p *model.Park) []map[string]any {
	if p == nil || p.Kind != model.ParkApproval {
		return nil
	}
	data, _ := p.Data.(map[string]any)
	list, _ := data["docs"].([]any)
	var out []map[string]any
	for _, d := range list {
		if m, ok := d.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// docName is the file name of a worktree path.
func docName(p string) string { return path.Base(p) }
