package app

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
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

// The main actions that are places on the Run screen, not CLI commands: the
// contracts gate's documents, the question, the run's output, and the pull
// request it opened. Every other main action is the ID of an action the run
// allows.
const (
	mainReview   = "review"
	mainQuestion = "question"
	mainOutput   = "output"
	mainPR       = "pull_request"
)

// mainAction is the one blue button: an allowed action's ID, or a place
// (mainReview, mainQuestion, mainOutput, mainPR). Short is its label in a
// narrow panel, and URL the pull request mainPR opens.
type mainAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Short string `json:"short"`
	URL   string `json:"url,omitempty"`
}

// nextStep is the next-step bar: one sentence, its supporting line, its tone
// and the main action. A running run has none: there is nothing to do.
type nextStep struct {
	Headline string      `json:"headline"`
	Line     string      `json:"line"`
	Tone     string      `json:"tone"`
	Main     *mainAction `json:"main,omitempty"`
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
//	blocked or out of quota Resume            (Stop, Abandon)
//	running                none               (Stop)
//	interrupted or stopped Resume             (Re-run, Abandon)
//	failed                 Re-run             (Resume, Abandon)
//	completed              Open output        (Re-run, Delete)
//	abandoned              Re-run             (Delete)
//
// A main action that is a CLI command is offered only when the run allows it.
func nextStepOf(info runs.Info, f runFacts) nextStep {
	allows := func(id string) bool { return slices.Contains(info.Actions, id) }
	main := func(id, label, short string) *mainAction {
		switch id {
		case mainReview, mainQuestion, mainOutput, mainPR:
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
		return nextStep{Headline: "This step runs in a terminal", Line: f.position() + "Open the terminal to work on " + f.step() + " with the agent.",
			Tone: toneAttention, Main: main(runs.ActionResume, "Open terminal", "Terminal")}
	case string(model.ParkBlocked):
		return nextStep{Headline: "This run is blocked at " + f.step(), Line: orText(reason, "Resume it once the cause is fixed."),
			Tone: toneAttention, Main: main(runs.ActionResume, "Resume", "Resume")}
	case string(model.ParkQuota):
		return nextStep{Headline: "This run is out of quota", Line: orText(reason, "Resume it once the quota resets."),
			Tone: toneAttention, Main: main(runs.ActionResume, "Resume", "Resume")}
	case runs.Running:
		return nextStep{Headline: "Working on " + f.step(), Line: f.position() + "Nothing for you to do.", Tone: toneWorking}
	case runs.Interrupted:
		return nextStep{Headline: "This run was interrupted", Line: "It can go on from " + f.step() + ".", Tone: toneStopped,
			Main: main(runs.ActionResume, "Resume", "Resume")}
	case runs.Stopped:
		return nextStep{Headline: "You stopped this run", Line: "It can go on from " + f.step() + ".", Tone: toneStopped,
			Main: main(runs.ActionResume, "Resume", "Resume")}
	case runs.Failed:
		return nextStep{Headline: "This run failed at " + f.step(), Line: orText(sentence(info.Reason), "Re-run it, or resume it once the cause is fixed."),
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
		if f.summary != nil && f.summary.PR != nil && f.summary.PR.URL != "" {
			m := main(mainPR, "Open pull request", "Pull request")
			m.URL = f.summary.PR.URL
			return nextStep{Headline: "Done. The pull request is open", Line: left, Tone: toneDone, Main: m}
		}
		return nextStep{Headline: "Done", Line: left, Tone: toneDone, Main: main(mainOutput, "Open output", "Output")}
	case runs.Abandoned:
		return nextStep{Headline: "This run was abandoned", Line: "Re-run it to start again from the beginning.", Tone: toneStopped,
			Main: main(runs.ActionRerun, "Re-run", "Re-run")}
	}
	return nextStep{Headline: info.Status, Tone: toneStopped}
}

// stateLine is a run's one-line state in the sidebar.
func stateLine(info runs.Info, f runFacts) string {
	switch info.Status {
	case string(model.ParkApproval):
		return "Approve the contracts"
	case string(model.ParkForm):
		if q, _ := formFacts(info.Park); q != "" {
			return "Answer question " + q
		}
		return "Answer the question"
	case string(model.ParkTerminal):
		return "Open the terminal at " + f.step()
	case string(model.ParkBlocked):
		return "Blocked at " + f.step()
	case string(model.ParkQuota):
		if at := quotaReset(info.Park); at != "" {
			return "Out of quota at " + f.step() + " until " + at
		}
		return "Out of quota at " + f.step()
	case runs.Running:
		return "Running " + f.step()
	case runs.Interrupted:
		return "Interrupted at " + f.step()
	case runs.Stopped:
		return "Stopped at " + f.step()
	case runs.Failed:
		return "Failed at " + f.step()
	case runs.Completed:
		if f.summary != nil && f.summary.PR != nil {
			return "Pull request opened"
		}
		return "Completed"
	case runs.Abandoned:
		return "Abandoned"
	}
	return info.Status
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
}

// rowOf is the row of a run, from what rowFacts reads of it.
func rowOf(info runs.Info, f runFacts) runRow {
	r := runRow{RunID: info.ID, Workflow: info.Workflow, Title: workflowTitle(info.Workflow), Status: info.Status,
		DisplayStatus: displayStatus(info.Status), State: stateLine(info, f), NextStep: nextStepOf(info, f),
		Open: "Open", Actions: runActions(info)}
	switch r.DisplayStatus {
	case displayRunning:
		if slices.Contains(info.Actions, runs.ActionStop) {
			r.Inline = runs.ActionStop
		}
	case displayStopped, displayFailed:
		if m := r.NextStep.Main; m != nil && slices.Contains(info.Actions, m.ID) {
			r.Inline = m.ID
		}
	}
	if r.DisplayStatus == displayFailed {
		r.Open = "See what failed"
	}
	return r
}

// workflowTitles are the workflows' names in plain words, as the design
// writes them; a workflow without one shows its name.
var workflowTitles = map[string][2]string{
	"feature-intake":    {"Plan a new feature", "Drafts a feature brief from a goal or an issue, designs it, and gets its contracts approved."},
	"plan-to-issues":    {"Turn a plan into issues", "Publishes a reviewed plan's issues on GitHub."},
	"develop-issue":     {"Develop an issue", "Implements one GitHub issue, checks it, has it reviewed and opens a pull request."},
	"review-pr":         {"Review a pull request", "Reviews an open pull request, challenges the findings and posts the review."},
	"journey-builder":   {"Map user journeys", "Writes the project's user journeys through guided questions."},
	"approve-journeys":  {"Approve the journeys", "Approves the journeys document alone at the contracts gate, from the Journeys screen."},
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
