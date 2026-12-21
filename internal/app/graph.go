package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
)

// The states a graph node shows besides the run's own status, which the
// nodes at the run's position show.
const (
	nodePending = "pending"
	nodeDone    = "done"
)

// graphView is `prodcaptain status <run> --json --graph`: what status shows,
// the run's graph and the actions it allows now (J5.1). Go builds the graph;
// the webview only places and draws it, and offers only these actions.
type graphView struct {
	runView
	Allowed []action `json:"allowed"`
	Graph   runGraph `json:"graph"`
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
	// State is pending, done, or at the run's position, the run's status.
	State string `json:"state"`
	Role  string `json:"role,omitempty"`
	// Iteration is the pass a loop at the run's position is in, from 1, and
	// Budget the passes it may run.
	Iteration *int        `json:"iteration,omitempty"`
	Budget    *int        `json:"budget,omitempty"`
	Repair    *nodeRepair `json:"repair,omitempty"`
	Badges    []string    `json:"badges"`
	Actions   []action    `json:"actions"`
}

// nodeRepair is a check's repairs so far against its budget.
type nodeRepair struct {
	Attempts int    `json:"attempts"`
	Budget   int    `json:"budget"`
	Phase    string `json:"phase"`
}

// graphEdge joins a step to the next one in its container.
type graphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// graphView adds the run's graph and allowed actions to what status shows.
// state is the one the observation that gave view's status read, so the
// graph, the status and the actions show one moment of the run.
func (a *app) graphView(view runView, dir string, state model.RunState) (graphView, error) {
	g := graphView{runView: view, Allowed: runActions(view.ID, view.Actions)}
	file := state.WorkflowFile
	if file == "" { // the run has not started
		file = filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(view.WorkflowFile))
	}
	workflow, err := loader.LoadWorkflow(file, loader.Options{})
	if err != nil {
		return g, err
	}
	b := graphBuilder{status: view.Status, completed: view.Status == runs.Completed, graph: &g.Graph, checkRepair: checkRepairBudget(view.Pins)}
	if err := b.scope(workflow.Steps, file, "", positionOf(&state), active); err != nil {
		return g, err
	}
	if err := positionRole(&g.Graph, dir, &state, b.completed); err != nil {
		return g, err
	}
	if slices.Contains(view.Actions, runs.ActionResume) {
		a.rerunActions(&g, dir, view)
	}
	for _, n := range g.Graph.Nodes {
		a.text("  %-9s %s", n.State, n.ID)
	}
	return g, nil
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

// rerunActions offers resume --from on each read-only node the run can go
// back to now (J5.4): the engine's own rewind is tried, writing nothing.
func (a *app) rerunActions(g *graphView, dir string, view runView) {
	stateFile := filepath.Join(dir, runs.StateFile)
	for i := range g.Graph.Nodes {
		n := &g.Graph.Nodes[i]
		if !slices.Contains(n.Badges, badgeReadOnly) {
			continue
		}
		_, _, err := runner.Rewind(stateFile, n.ID)
		if err == nil && n.Role == review.RoleChallenger {
			step := &model.Step{ID: n.Step, Agent: n.Role}
			err = review.CheckRewind(context.Background(), dir, view.Worktree, view.ID, step)
		}
		if err == nil {
			n.Actions = append(n.Actions, action{ID: "resume_from", Argv: []string{"resume", view.ID, "--from", n.ID}})
		}
	}
}

// Node badges.
const (
	badgeReadOnly    = "read-only"
	badgeInteractive = "interactive"
)

// phase is where a scope stands against the run's position.
type phase int

const (
	before phase = iota // the run has not reached it
	active              // the run is in it
	after               // the run has left it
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
	// checkRepair is the run's pinned budgets.check_repair, which the
	// checks.repair gate of a check loop spends.
	checkRepair int
}

// checkRepairBudget is the run's pinned budgets.check_repair, or its default
// when the run pinned none, as checks.repair reads it.
func checkRepairBudget(pins profile.Pins) int {
	if n, ok := pins.Effective().Budgets["check_repair"]; ok {
		return n
	}
	return schema.Budgets["check_repair"].Default
}

// scope adds the steps of one container, in the phase given, and the edges
// between them. entry is the run's position in it while the run is in it.
func (b *graphBuilder) scope(steps []model.Step, file, parent string, entry *model.NestedStepState, p phase) error {
	at := -1
	if p == active {
		if entry == nil {
			p = before
		} else if at = slices.IndexFunc(steps, func(s model.Step) bool { return s.ID == entry.StepID }); at < 0 {
			p = before
		}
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
		switch {
		case b.completed || p == after || p == active && (i < at || i == at && entry.Completed):
			// A position the state records as completed is a run between
			// two steps: that step is done, and the run resumes after it.
			n.State, childPhase = nodeDone, after
		case p == active && i == at:
			n.State, childPhase = b.status, active
			loopPass(&n, s, entry)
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
			if err := b.scope(children, childFile, id, child, childPhase); err != nil {
				return err
			}
		}
	}
	return nil
}

// loopPass sets a loop's pass and budget from the run's entry for it, or
// from the entry of the step it is in.
func loopPass(n *graphNode, s *model.Step, entry *model.NestedStepState) {
	if s.Loop == nil {
		return
	}
	for _, e := range []*model.NestedStepState{entry, entry.Child} {
		if e != nil && e.Iteration != nil {
			pass := *e.Iteration + 1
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
	if n.Iteration != nil && n.Budget != nil && *n.Iteration > *n.Budget {
		// A loop that has run every pass records the one after its last.
		pass := *n.Budget
		n.Iteration = &pass
	}
}

// checkGate is the built-in that decides a check loop's repairs, against
// budgets.check_repair: the loop's max only caps it.
const checkGate = "checks.repair"

// checkRepairPass sets the repairs of a check loop the run is in: one for
// each pass before this one, as checks.repair counts them by the loop's
// index, and this pass's own once the run is past its gate.
func (b *graphBuilder) checkRepairPass(n *graphNode, s *model.Step, entry *model.NestedStepState) {
	if s.Loop == nil {
		return
	}
	gate := slices.IndexFunc(s.Steps, func(c model.Step) bool {
		name, _, _ := strings.Cut(c.Builtin, "@")
		return name == checkGate
	})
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
	n.Repair = &nodeRepair{Attempts: min(attempts, b.checkRepair), Budget: b.checkRepair, Phase: phase}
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

// attachReady turns on resume's terminal spec at an interactive step. It is
// off until `prodcaptain resume <run> --attach`, which the terminal runs, is
// built (#45); until then such a run allows no resume, and resume refuses.
var attachReady = false

// attachTerminal answers `prodcaptain resume <run> --json` on a run parked at an
// interactive step with the terminal that resumes it attached, once attach
// exists. ok says whether it answered.
func (a *app) attachTerminal(dir string, f runFlags) (any, bool, error) {
	if !attachReady || !a.json || len(f.values) > 0 {
		return nil, false, nil
	}
	info, err := runs.Status(dir)
	if err != nil {
		return nil, false, runError(err, a.runID)
	}
	if info.Park == nil || info.Park.Kind != model.ParkTerminal || info.Status != string(model.ParkTerminal) {
		return nil, false, nil
	}
	cwd := info.Worktree
	spec, err := a.terminal("Run "+info.ID+": "+info.Park.Step, cwd, "resume", info.ID, "--attach")
	return spec, err == nil, err
}
