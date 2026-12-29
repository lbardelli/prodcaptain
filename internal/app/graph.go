package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/design"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
)

// The states a graph node shows besides the run's own status, which the
// nodes at the run's position show.
const (
	nodePending = "pending"
	nodeDone    = "done"
	nodeSkipped = "skipped"
)

// graphView is `prodcaptain status <run> --json --graph`: what status shows,
// the run's graph and the actions it allows now (J5.1). Go builds the graph;
// the webview only places and draws it, and offers only these actions.
type graphView struct {
	runView
	Allowed []action `json:"allowed"`
	Graph   runGraph `json:"graph"`
	// Variables are the values the run's steps captured, as the steps at its
	// position read them, by name.
	Variables []runVariable `json:"variables"`
	// Journeys is a journey-builder run's journey graph, as its last answer
	// left the draft: the Journey builder screen draws it beside the
	// question (J9.3). Absent before the first question.
	Journeys *journeys.Graph `json:"journeys,omitempty"`
	// Title, DisplayStatus, NextStep and Unavailable are what the design
	// system shows of the run (ADR-017): its workflow in plain words, its
	// display status (J5.1), its next-step bar with its one main action, and
	// when each run control it doesn't allow becomes available.
	Title         string            `json:"title"`
	DisplayStatus string            `json:"display_status"`
	NextStep      nextStep          `json:"next_step"`
	Unavailable   map[string]string `json:"unavailable"`
	// Gate is the contracts gate the run waits at, with its documents (J8.9).
	Gate *gateView `json:"gate,omitempty"`
	// NextActions are the actions a completed onboarding hands off to, the
	// next-step bar's main action first (J1b.6, J1b.8).
	NextActions []nextAction `json:"next_actions,omitempty"`
	// Contracts are a completed onboarding's contract documents as they are
	// now, each with its state and the project that holds it (J1b.8, #182).
	Contracts []runContract `json:"contracts,omitempty"`
	// HasOutput says whether the Output tab has something to show: a
	// completed run without any doesn't offer Open output (#190).
	HasOutput bool `json:"has_output"`
	// Issue is the GitHub issue the run works on, which the Run screen's
	// header names; absent for a run without a single issue. StartedAt is
	// when the run first started, which a resume keeps; absent before its
	// driver started, when the header shows created_at instead (#320).
	Issue     *runIssue `json:"issue,omitempty"`
	StartedAt string    `json:"started_at,omitempty"`
}

// runVariable is one captured value: a string, a list, or a map of strings.
type runVariable struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

// runGraph is the run's workflow as nodes and edges: every step at every
// level, sub-workflows included, each with its parent container.
type runGraph struct {
	Nodes []graphNode `json:"nodes"`
	Edges []graphEdge `json:"edges"`
}

// graphNode is one step of the run's workflow.
type graphNode struct {
	// ID is the step's path from the top of the workflow, as the run's status
	// names its step (review/challenge).
	ID     string `json:"id"`
	Step   string `json:"step"`
	Parent string `json:"parent,omitempty"`
	// Kind is the engine's step type: agent, builtin, shell, script, ui,
	// loop, sub-workflow or group.
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// State is pending, done, skipped, or at the run's position, the run's
	// status.
	State string `json:"state"`
	Role  string `json:"role,omitempty"`
	// Agent is what an agent step runs on, and LastRun how the step's last
	// run ended.
	Agent   *nodeAgent   `json:"agent,omitempty"`
	LastRun *nodeLastRun `json:"last_run,omitempty"`
	// Iteration is the pass a loop at the run's position is in, from 1, and
	// Budget the passes it may run.
	Iteration *int        `json:"iteration,omitempty"`
	Budget    *int        `json:"budget,omitempty"`
	Repair    *nodeRepair `json:"repair,omitempty"`
	Badges    []string    `json:"badges"`
	Actions   []action    `json:"actions"`
	// Number is the step's place among the steps the run takes or may
	// still take, from 1: a container and a step the run skips, such as
	// one in a branch it didn't take, have none. Card is how its step card reads, and Main the
	// parked step's own main action.
	Number int         `json:"number,omitempty"`
	Card   nodeCard    `json:"card"`
	Main   *mainAction `json:"main,omitempty"`
	// Unavailable says, for each node action it doesn't offer now, why:
	// Re-run from here on a step that isn't read-only, or that the run
	// can't go back to now.
	Unavailable map[string]string `json:"unavailable,omitempty"`
}

// nodeRepair is a check's repairs so far against its budget.
type nodeRepair struct {
	Attempts int    `json:"attempts"`
	Budget   int    `json:"budget"`
	Phase    string `json:"phase"`
}

// nodeAgent is the agent CLI an agent step started on or, before it has
// started, the one the run's pins give its role. An empty model or effort is
// the CLI's default. Role is the one it ran as, which a resume may have
// changed from the step's own. Account is 0 when the run has moved to another
// account since the step ended, as nothing tells which of them it ran on.
type nodeAgent struct {
	Role     string `json:"role"`
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Account  int    `json:"account,omitempty"`
}

// nodeLastRun is how a step's last run ended, as the event log records it.
type nodeLastRun struct {
	Outcome    string `json:"outcome"`
	DurationMS int64  `json:"duration_ms"`
	// Tokens are the ones its agent used, when its CLI reported them.
	Tokens *model.TokenTotals `json:"tokens,omitempty"`
}

// graphEdge joins a step to the next one in its container.
type graphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// graphView adds the run's graph and allowed actions to what status shows.
// state is the one the observation that gave view's status read, the event
// log is read as that observation found it, and journeyG is the journey graph
// that same observation read, so the graph, the status, the actions and a
// journey builder's graph show one moment of the run.
func (a *app) graphView(view runView, dir string, state model.RunState, journeyG *journeys.Graph) (graphView, error) {
	g := graphView{runView: view, Allowed: runActions(view.Info), Variables: variables(&state)}
	if view.Workflow == journeyFlow {
		g.Journeys = journeyG
	}
	for i := range g.Allowed {
		// An interactive step resumes where it waits, with no change.
		if g.Allowed[i].ID == runs.ActionResume && (view.Park == nil || view.Park.Kind != model.ParkTerminal && !runs.StepQuestion(view.Park)) {
			g.Allowed[i].Params = resumeParams(view.Pins)
		}
	}
	var log []byte
	var err error
	if g.Graph, log, err = buildGraph(view.Info, dir, state, view.Pins); err != nil {
		return g, err
	}
	if err := positionRole(&g.Graph, dir, &state, view.Status == runs.Completed); err != nil {
		return g, err
	}
	nodeAgents(&g.Graph, view.Pins, state.AgentRuns)
	// A log that says the run completed, before its state could, leaves no
	// position to go back to; one that can't be parsed says nothing.
	completed, err := audit.LatestRunCompleted(bytes.NewReader(log))
	ended := view.Status == runs.Completed || view.Status == runs.Abandoned || err == nil && completed
	rerunActions(&g, dir, view, state, ended)
	var all []runs.Info
	if home, err := a.home(); err == nil {
		all, _ = runs.List(home)
	}
	describeGraph(&g, all, a.pendingApprovals(g.Info), a.runContracts(g.Info), a.checkFactsOf(g.Info))
	g.Issue, g.StartedAt = issueOf(g.Info, all), startedAt(log)
	for _, n := range g.Graph.Nodes {
		a.text("  %-9s %s", n.State, n.ID)
	}
	return g, nil
}

// approvable are the contract documents whose approval would unblock the
// run, as it recorded them when it blocked on them (J11.3).
func approvable(info runs.Info) []string {
	if info.Status != string(model.ParkBlocked) {
		return nil
	}
	return contract.Approvable(info.Park)
}

// pendingApprovals are the documents a blocked run is blocked on (approvable)
// that still need approval at their current revision: one approved since, at
// another gate, needs none (J11.3). When the project's documents can't be
// read, they are all kept.
func (a *app) pendingApprovals(info runs.Info) []string {
	docs := approvable(info)
	if len(docs) == 0 {
		return nil
	}
	home, err := a.home()
	if err != nil {
		return docs
	}
	p, err := profile.Load(home, info.Project)
	if err != nil {
		return docs
	}
	pr, err := p.Project()
	if err != nil {
		return docs
	}
	return contract.Pending(docs, a.contractDocs(home, p, pr))
}

// withPending sets f's approve to pending, the documents that still need
// approval (pendingApprovals), and approved when the run was blocked on
// documents that are all approved now.
func withPending(f runFacts, pending []string) runFacts {
	f.approved = len(f.approve) > 0 && len(pending) == 0
	f.approve = pending
	return f
}

// describeGraph adds what the design system shows of the run to its graph:
// each step's number and card, the parked step's main action, the run's
// display status and next step, and the gate it waits at. all are the runs
// ProdCaptain knows, among which a run blocked on approvals finds the one that
// already approves them; pending are the documents that still need approval
// (pendingApprovals).
func describeGraph(g *graphView, all []runs.Info, pending []string, contracts *contractsFacts, checks *checkFacts) {
	f := withPending(runFacts{stepLabel: g.Step, summary: g.Summary, next: runNext(g.Info), approve: approvable(g.Info), doing: runs.Doing(g.Info), checks: checks}, pending)
	f = withContracts(f, contracts).withOutput(runOutput{publication: g.Publication, approved: g.Approved, continued: g.Continued, milestone: g.Milestone})
	f.merged, f.reviewPR = prMerged(g.Info), reviewAgainPR(g.Info)
	if f.waitedBy, f.wait = waitedOnBy(g.Info); f.waitedBy != "" {
		// Its park's own next action resumes it by hand, which would race
		// the milestone run's resume.
		p := *g.Park
		p.Next = f.wait.childNext(f.waitedBy)
		g.Park = &p
	}
	if contracts != nil && g.Status == runs.Completed {
		g.Contracts = contracts.list
	}
	f.lead = leadOf(g.Info, f.approve, all)
	g.NextActions = f.next
	containers := stepFacts(&g.Graph, g.Step, &f)
	f.handoff = handoffFactsOf(g.Info, &g.Graph)
	for i := range g.Graph.Nodes {
		n := &g.Graph.Nodes[i]
		n.Card = cardOf(*n, containers[n.ID])
	}
	allows := func(id string) bool { return slices.Contains(g.Actions, id) }
	if p := g.Park; p != nil {
		for i := range g.Graph.Nodes {
			n := &g.Graph.Nodes[i]
			if n.ID != p.Step || n.State != g.Status {
				continue
			}
			switch {
			case p.Kind == model.ParkApproval && allows(runs.ActionApprove):
				n.Main = &mainAction{ID: runs.ActionApprove, Label: "Approve this version", Short: "Approve"}
			case p.Kind == model.ParkForm && allows(runs.ActionAnswer):
				n.Main = &mainAction{ID: runs.ActionAnswer, Label: "Answer", Short: "Answer"}
			case p.Kind == model.ParkTerminal && allows(runs.ActionResume):
				n.Main = &mainAction{ID: runs.ActionResume, Label: "Continue here", Short: "Continue"}
			}
		}
	}
	g.Gate = gateViewOf(g.Info, g.Allowed, all)
	if g.Gate != nil {
		f.gateDocs = len(g.Gate.Documents)
	}
	g.Title = workflowTitle(g.Workflow)
	g.DisplayStatus = displayOf(g.Info, f)
	g.NextStep = nextStepOf(g.Info, f)
	g.HasOutput = f.hasOutput()
	g.Unavailable = unavailable(g.Info)
}

// buildGraph is the run's workflow as a graph, each step in its state at
// state, as the run's event log records how its steps ended; with that log.
func buildGraph(info runs.Info, dir string, state model.RunState, pins profile.Pins) (runGraph, []byte, error) {
	var g runGraph
	file := state.WorkflowFile
	if file == "" { // the run has not started
		file = filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(info.WorkflowFile))
	}
	workflow, err := loader.LoadWorkflow(file, loader.Options{})
	if err != nil {
		return g, nil, err
	}
	log, err := info.EventLog()
	if err != nil {
		return g, nil, err
	}
	b := graphBuilder{status: info.Status, completed: info.Status == runs.Completed, graph: &g, pins: pins.Effective(), ends: stepEndsOf(log)}
	if err := b.scope(workflow.Steps, file, nil, positionOf(&state), active); err != nil {
		return g, nil, err
	}
	return g, log, nil
}

// stepFacts numbers the steps the run takes or may still take, from 1, and
// sets f's count of them and the label and number of the step at the run's
// position. It returns the graph's containers, which have no number.
func stepFacts(g *runGraph, step string, f *runFacts) map[string]bool {
	containers := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Parent != "" {
			containers[n.Parent] = true
		}
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if !containers[n.ID] && n.State != nodeSkipped {
			f.steps++
			n.Number = f.steps
		}
		if n.ID == step {
			f.stepLabel, f.stepN = n.Label, n.Number
		}
	}
	return containers
}

// rowFacts are what a run's row reads besides its status, read as the Run
// screen reads them: the label and number of the step the run is at, among
// the steps of its graph, so a run's next step says the same on Home, in the
// sidebar, in runs and on its own screen. An ended run's row names no step;
// one whose graph can't be read names its step by its path, as the CLI does.
func rowFacts(info runs.Info) runFacts {
	f := runFacts{stepLabel: info.Step, summary: runSummary(info), next: runNext(info), approve: approvable(info), doing: runs.Doing(info)}.withOutput(outputOf(info))
	f.merged, f.reviewPR = prMerged(info), reviewAgainPR(info)
	f.waitedBy, f.wait = waitedOnBy(info)
	if info.Status == string(model.ParkApproval) {
		f.gateDocs = len(gateParkDocs(info.Park))
	}
	if info.Status == runs.Completed && info.Dir != "" {
		// Criteria the run couldn't confirm, with no outcome yet (J3.10).
		if r, ok, err := runCriteria(info.Dir, info.ID); err == nil && ok {
			f.unconfirmed = len(r.Open())
		}
	}
	if info.Status == runs.Completed || info.Status == runs.Abandoned || info.Dir == "" {
		return f
	}
	observed, state, err := runs.Observe(info.Dir)
	if err != nil {
		return f
	}
	pins, err := profile.ReadPins(info.Dir)
	if err != nil {
		return f
	}
	g, _, err := buildGraph(observed, info.Dir, state, pins)
	if err != nil {
		return f
	}
	stepFacts(&g, info.Step, &f)
	f.handoff = handoffFactsOf(info, &g)
	return f
}

// handoffFactsOf is what the next step says of the invalid handoff the run
// info is blocked at, the agent step by its label in g; nil at any other
// park. The handoff counts as fixed only when it is valid against the run's
// own schema now.
func handoffFactsOf(info runs.Info, g *runGraph) *handoffFacts {
	r, ok := handoff.Pending(info.Park)
	if !ok || info.Status != string(model.ParkBlocked) {
		return nil
	}
	h := &handoffFacts{agent: r.Agent}
	for _, n := range g.Nodes {
		if n.ID == r.Agent {
			h.agent = n.Label
		}
	}
	if schemas, err := handoff.Content(info.Dir); err == nil {
		data, err := os.ReadFile(filepath.Join(info.Worktree, r.Path)) // #nosec G304 -- the run's handoff, in its worktree
		if err == nil {
			_, fault, err := handoff.Check(schemas, data)
			h.fixed = err == nil && fault == nil
		}
	}
	return h
}

// positionRole names the role the agent step at the run's position runs as
// when the run resumes, as the engine resolves it: a step that continues a
// session, such as a check repair, declares none of its own. Every other
// node keeps the role it declares.
func positionRole(g *runGraph, dir string, state *model.RunState, completed bool) error {
	if completed || positionOf(state) == nil || state.WorkflowFile == "" {
		return nil
	}
	pos, err := runner.IncompleteStep(filepath.Join(dir, runs.StateFile), state)
	if err != nil || pos.Role == "" {
		return err
	}
	for i := range g.Nodes {
		if g.Nodes[i].ID == pos.Path {
			g.Nodes[i].Role = pos.Role
		}
	}
	return nil
}

// resumeParams are the changes a resume may make (J5.3): a role of the
// run's, the provider and model it runs on, and the account of the incomplete
// step. Which of them go together is for resume to say.
func resumeParams(pins profile.Pins) []actionParam {
	var numbers []string
	for _, provider := range accounts.Providers {
		for _, acct := range pins.AccountOrder(provider) {
			if n := strconv.Itoa(acct.N); !slices.Contains(numbers, n) {
				numbers = append(numbers, n)
			}
		}
	}
	slices.Sort(numbers)
	return []actionParam{
		{Name: "role", Choices: slices.Sorted(maps.Keys(pins.Roles))},
		{Name: "provider", Choices: accounts.Providers},
		{Name: "model"},
		{Name: "account", Choices: numbers},
	}
}

// variables are the captured values at the run's position: a step inside a
// container reads its own scope's value before the container's.
func variables(state *model.RunState) []runVariable {
	values := map[string]model.CapturedValue{}
	for n := positionOf(state); n != nil; n = n.Child {
		maps.Copy(values, n.CapturedVariables)
	}
	out := make([]runVariable, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		out = append(out, runVariable{Name: name, Value: values[name].AuditValue()})
	}
	return out
}

// nodeAgents sets the agent of each agent step: the one it last started on,
// which ran holds by the step's path, unless the run has gone back before it;
// else the one its role is pinned to, with every later change.
func nodeAgents(g *runGraph, pins profile.Pins, ran map[string]model.AgentRun) {
	roles := pins.Effective().Roles
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Kind != "agent" {
			continue
		}
		run, started := ran[n.ID]
		if started = started && n.State != nodePending; !started {
			pin, ok := roles[n.Role]
			if !ok {
				continue
			}
			run = model.AgentRun{Role: n.Role, CLI: pin.Provider, Model: pin.Model}
		}
		// No command changes a role's effort, so its pin is the one it ran with.
		agent := nodeAgent{Role: run.Role, Provider: run.CLI, Model: run.Model, Effort: roles[run.Role].Effort}
		moved := slices.ContainsFunc(pins.Changes, func(c profile.PinChange) bool { return c.Key == profile.AccountKey(run.CLI) })
		left := started && (n.State == nodeDone || n.State == nodeSkipped)
		if !moved || !left {
			agent.Account = pins.Account(run.CLI).N
		}
		n.Agent = &agent
	}
}

// rerunActions offers resume --from on each read-only node the run can go
// back to now (J5.4): the engine's own rewind is tried on state, the one the
// graph shows, writing nothing. Every other node says why it can't, so its
// disabled button is never silent or wrong (P22): it isn't read-only, the run
// has ended, the rewind refuses it, or the run can go back to it once it
// stops.
func rerunActions(g *graphView, dir string, view runView, state model.RunState, ended bool) {
	resumes := slices.Contains(view.Actions, runs.ActionResume)
	for i := range g.Graph.Nodes {
		n := &g.Graph.Nodes[i]
		var err error
		switch {
		case !slices.Contains(n.Badges, badgeReadOnly):
			err = errors.New("only a read-only step can be re-run")
		case ended:
			err = errors.New("an ended run can't go back to a step. Re-run it instead")
		default:
			_, _, err = runner.RewindState(dir, state, n.ID)
			if err == nil && n.Role == review.RoleChallenger {
				step := &model.Step{ID: n.Step, Agent: n.Role}
				err = review.CheckRewind(context.Background(), dir, view.Worktree, view.ID, step)
			}
			if err == nil && !resumes {
				err = errors.New("a step can be re-run from here once the run stops")
			}
		}
		if err != nil {
			n.Unavailable = map[string]string{actionResumeFrom: sentence(err.Error())}
			continue
		}
		n.Actions = append(n.Actions, action{ID: actionResumeFrom, Argv: []string{"resume", view.ID, "--from", n.ID}})
	}
}

// actionResumeFrom is a node's action that resumes the run from it.
const actionResumeFrom = "resume_from"

// Node badges.
const (
	badgeReadOnly    = "read-only"
	badgeInteractive = "interactive"
)

// phase is where a scope stands against the run's position.
type phase int

const (
	before  phase = iota // the run has not reached it
	active               // the run is in it
	after                // the run has left it
	skipped              // the run skipped it or a step it is in, or its loop's final pass never reached it
)

// positionOf is the run's position at the top of its workflow; none before
// the run has started.
func positionOf(state *model.RunState) *model.NestedStepState {
	if state.CurrentStep.Nested != nil {
		return state.CurrentStep.Nested
	}
	if state.CurrentStep.StepID != "" {
		return &model.NestedStepState{StepID: state.CurrentStep.StepID}
	}
	return nil
}

type graphBuilder struct {
	status    string
	completed bool
	graph     *runGraph
	// pins are the run's, with every later change applied.
	pins profile.Pins
	ends stepEnds
}

// budget is the run's pinned budget name, or its default when the run pinned
// none, as the built-in that holds it reads it.
func (b *graphBuilder) budget(name string) int {
	if n, ok := b.pins.Budgets[name]; ok {
		return n
	}
	return schema.Budgets[name].Default
}

// stepEnds are the step_end events of a run's log, in order. The state
// records a skipped step as completed; only these tell the two apart.
type stepEnds []stepEnd

type stepEnd struct {
	path    []audit.PathStep
	skipped bool
	run     nodeLastRun
}

func stepEndsOf(log []byte) stepEnds {
	var ends stepEnds
	for line := range bytes.Lines(log) {
		// A line that can't be parsed, such as one being written, says nothing.
		if r, err := audit.ParseRecord(line); err == nil && r.Type == audit.EventStepEnd {
			end := stepEnd{path: r.Steps(), skipped: r.Data["outcome"] == string(exec.OutcomeSkipped)}
			end.run = lastRunOf(r.Data)
			ends = append(ends, end)
		}
	}
	return ends
}

// lastRunOf reads how a step's run ended from its step_end event.
func lastRunOf(data map[string]any) nodeLastRun {
	var end struct {
		nodeLastRun
		Usage struct {
			Totals *model.TokenTotals `json:"token_totals"`
		} `json:"usage"`
	}
	raw, err := json.Marshal(data)
	if err != nil || json.Unmarshal(raw, &end) != nil {
		return nodeLastRun{} // an event of another shape gives nothing
	}
	end.Tokens = end.Usage.Totals
	return end.nodeLastRun
}

// lastRun is how the step at path last ended, in whatever pass of the loops
// it is in; nil when it never ran.
func (e stepEnds) lastRun(path []audit.PathStep) *nodeLastRun {
	sameStep := func(a, b audit.PathStep) bool { return a.ID == b.ID }
	for _, end := range slices.Backward(e) {
		if !end.skipped && end.run.Outcome != "" && slices.EqualFunc(end.path, path, sameStep) {
			return &end.run
		}
	}
	return nil
}

// skipped reports whether the step at path was skipped the last time it ended.
func (e stepEnds) skipped(path []audit.PathStep) bool {
	for _, end := range slices.Backward(e) {
		if slices.Equal(end.path, path) {
			return end.skipped
		}
	}
	return false
}

// lastPass is the final pass of the loop at path, which the run has left, and
// the step of its body that pass ended at; ok is false when it ran none. The
// loop's last event gives both, whatever passes an earlier try at it, before
// a resume started it over, recorded.
func (e stepEnds) lastPass(path []audit.PathStep) (pass int, step string, ok bool) {
	n := len(path) - 1
	for _, end := range slices.Backward(e) {
		if len(end.path) > len(path) && slices.Equal(end.path[:n], path[:n]) && end.path[n].ID == path[n].ID && end.path[n].Iteration >= 0 {
			return end.path[n].Iteration, end.path[n+1].ID, true
		}
	}
	return -1, "", false
}

// scope adds the steps of the container at path, in the phase given, and the
// edges between them. entry is the run's position in it while the run is in it.
func (b *graphBuilder) scope(steps []model.Step, file string, path []audit.PathStep, entry *model.NestedStepState, p phase) error {
	var ids []string
	for _, s := range path {
		ids = append(ids, s.ID)
	}
	parent := strings.Join(ids, "/")
	at := -1
	if p == active {
		if entry == nil {
			p = before
		} else if at = slices.IndexFunc(steps, func(s model.Step) bool { return s.ID == entry.StepID }); at < 0 {
			p = before
		}
	}
	// The final pass of a loop the run has left may end before its last step,
	// at a break_if: it never reached the steps after that one.
	reached := len(steps)
	if p == after && len(path) > 0 && path[len(path)-1].Iteration >= 0 {
		_, last, _ := b.ends.lastPass(path)
		reached = slices.IndexFunc(steps, func(s model.Step) bool { return s.ID == last })
	}
	prev := ""
	for i := range steps {
		s := &steps[i]
		id := s.ID
		if parent != "" {
			id = parent + "/" + s.ID
		}
		n := graphNode{ID: id, Step: s.ID, Parent: parent, Kind: s.StepType(), Label: label(s), Role: s.Agent, Badges: badges(s), Actions: []action{}}
		childPhase := before
		here := audit.PathStep{ID: s.ID, Iteration: -1}
		n.LastRun = b.ends.lastRun(append(slices.Clone(path), here))
		switch {
		case p == skipped || i > reached:
			n.State, childPhase = nodeSkipped, skipped
		case b.completed || p == after || p == active && (i < at || i == at && entry.Completed):
			// A position the state records as completed is a run between
			// two steps: that step is done, and the run resumes after it.
			n.State, childPhase = nodeDone, after
			if b.ends.skipped(append(slices.Clone(path), here)) {
				n.State, childPhase = nodeSkipped, skipped
			}
			if s.Loop != nil && childPhase == after {
				pass, _, ok := b.ends.lastPass(append(slices.Clone(path), here))
				if here.Iteration = pass; !ok {
					childPhase = skipped
				}
			}
		case p == active && i == at:
			n.State, childPhase = b.status, active
			if s.Loop != nil {
				here.Iteration = b.loopPass(&n, s, entry)
			}
			b.checkRepairPass(&n, s, entry)
		default:
			n.State = nodePending
		}
		if p == active && entry.Repair != nil && entry.Repair.CheckID == s.ID {
			r := entry.Repair
			n.Repair = &nodeRepair{Attempts: r.Attempts, Budget: r.Budget, Phase: r.Phase}
		}
		b.graph.Nodes = append(b.graph.Nodes, n)
		if prev != "" {
			b.graph.Edges = append(b.graph.Edges, graphEdge{From: prev, To: id})
		}
		prev = id
		children, childFile, err := childSteps(s, file)
		if err != nil {
			return err
		}
		var child *model.NestedStepState
		if childPhase == active {
			child = entry.Child
		}
		if len(children) > 0 {
			if err := b.scope(children, childFile, append(slices.Clone(path), here), child, childPhase); err != nil {
				return err
			}
		}
	}
	return nil
}

// loopPass sets a loop's pass and budget from the run's entry for it, or
// from the entry of the step it is in, and returns the pass's index as the
// engine records it. The budget is the loop's max, or in the remediation loop
// the pinned budgets.remediation, which review.next holds, and in the journey
// builder's the pinned budgets.journey_turns: max only caps it.
func (b *graphBuilder) loopPass(n *graphNode, s *model.Step, entry *model.NestedStepState) int {
	index := -1
	for _, e := range []*model.NestedStepState{entry, entry.Child} {
		if e != nil && e.Iteration != nil {
			index = *e.Iteration
			pass := index + 1
			n.Iteration = &pass
			if e.Budget != nil {
				budget := *e.Budget
				n.Budget = &budget
			}
			break
		}
	}
	if n.Budget == nil && s.Loop.Max != nil {
		budget := *s.Loop.Max
		n.Budget = &budget
	}
	if builtinAt(s.Steps, review.NextName) >= 0 {
		budget := b.budget("remediation")
		n.Budget = &budget
	}
	// The journey builder's turns: journeys.turn_input holds the pinned
	// budgets.journey_turns, and max is one more, for the turn that finds
	// it spent.
	if builtinAt(s.Steps, journeys.TurnInputName) >= 0 {
		budget := b.budget("journey_turns")
		n.Budget = &budget
	}
	// Feature intake's drafts: intake.brief holds the pinned
	// budgets.research, and there is one draft more than research passes.
	if builtinAt(s.Steps, intake.BriefName) >= 0 {
		budget := b.budget("research") + 1
		n.Budget = &budget
	}
	// A design's plan reviews: design.review holds the pinned
	// budgets.research, and allows at least one review.
	if builtinAt(s.Steps, design.ReviewName) >= 0 {
		budget := max(b.budget("research"), 1)
		n.Budget = &budget
	}
	if n.Iteration != nil && n.Budget != nil && *n.Iteration > *n.Budget {
		// A loop that has run every pass records the one after its last.
		pass := *n.Budget
		n.Iteration = &pass
	}
	return index
}

// builtinAt is the index in steps of the step that runs the built-in name; -1
// for none.
func builtinAt(steps []model.Step, name string) int {
	return slices.IndexFunc(steps, func(s model.Step) bool {
		builtin, _, _ := strings.Cut(s.Builtin, "@")
		return builtin == name
	})
}

// checkRepairPass sets the repairs of a check loop the run is in, which
// checks.repair holds to budgets.check_repair: one for each pass before this one, as checks.repair counts them by the loop's
// index, and this pass's own once the run is past its gate.
func (b *graphBuilder) checkRepairPass(n *graphNode, s *model.Step, entry *model.NestedStepState) {
	if s.Loop == nil {
		return
	}
	gate := builtinAt(s.Steps, review.RepairName)
	if gate < 0 {
		return
	}
	attempts := 0
	if n.Iteration != nil {
		attempts = *n.Iteration - 1
	}
	phase := model.RepairPhaseChecking
	if entry.Child != nil {
		if at := slices.IndexFunc(s.Steps, func(c model.Step) bool { return c.ID == entry.Child.StepID }); at > gate {
			attempts, phase = attempts+1, model.RepairPhaseRepairing
		}
	}
	budget := b.budget("check_repair")
	n.Repair = &nodeRepair{Attempts: min(attempts, budget), Budget: budget, Phase: phase}
}

// childSteps are a container's steps, a sub-workflow's loaded from the run's
// snapshot beside the workflow that names it, and the file they are in. A
// sub-workflow named by a template has none to show.
func childSteps(s *model.Step, file string) ([]model.Step, string, error) {
	if s.Workflow == "" {
		return s.Steps, file, nil
	}
	if strings.Contains(s.Workflow, "{{") {
		return nil, "", nil
	}
	sub := loader.ResolveRelativeWorkflowPath(file, s.Workflow)
	w, err := loader.LoadWorkflow(sub, loader.Options{IsSubWorkflow: true})
	if err != nil {
		return nil, "", err
	}
	return w.Steps, sub, nil
}

// label is a step's title, else its ID.
func label(s *model.Step) string {
	if s.Title != "" {
		return s.Title
	}
	return s.ID
}

// badges are the marks a step carries whatever the run's state.
func badges(s *model.Step) []string {
	out := []string{}
	if s.ReadOnly != nil {
		out = append(out, badgeReadOnly)
	}
	if s.StepType() == "agent" && s.Mode == model.ModeInteractive {
		out = append(out, badgeInteractive)
	}
	if s.Builtin != "" {
		out = append(out, s.Builtin)
	}
	return out
}

// attachTerminal answers `prodcaptain resume <run> --json` on a run that waits
// at an interactive step with the terminal that resumes it attached
// (ADR-009): `prodcaptain resume <run> --attach`, in the run's worktree. ok says
// whether it answered.
func (a *app) attachTerminal(dir string, f runFlags) (any, bool, error) {
	// The extension continues the step in its box instead (ADR-019).
	if !a.json || len(f.values) > 0 || f.fixHandoff || a.asking() == runs.InBox {
		return nil, false, nil
	}
	// The park a resume that stopped half-way left is gone once it is
	// finished.
	info, err := runs.FinishResume(dir)
	if err != nil {
		return nil, false, runError(err, a.runID)
	}
	if info.Park == nil || info.Park.Kind != model.ParkTerminal || !slices.Contains(info.Actions, runs.ActionResume) {
		return nil, false, nil
	}
	// A run that goes back to the contracts gate first resumes in its
	// driver, which opens the gate (runs.ResumeAt).
	if gate, err := runs.Reopens(dir); err != nil || gate != "" {
		return nil, false, runError(err, a.runID)
	}
	cwd := info.Worktree
	spec, err := a.terminal("Run "+info.ID+": "+info.Park.Step, cwd, "resume", info.ID, "--attach")
	return spec, err == nil, err
}

// journeyGraph is the journey graph the journey builder last wrote in the run
// folder dir, or nil before it has written one.
func journeyGraph(dir string) (*journeys.Graph, error) {
	data, err := os.ReadFile(filepath.Join(dir, journeys.Dir, journeys.GraphFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g journeys.Graph
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, fmt.Errorf("the journey graph %s: %w", filepath.Join(dir, journeys.Dir, journeys.GraphFile), err)
	}
	return &g, nil
}
