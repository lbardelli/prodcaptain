package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/inception"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// homeView is `prodcaptain home --json`: Home and the sidebar for the checkout
// the command runs in (ADR-006). Go evaluates every prerequisite and decides
// every action; the extension only draws them.
type homeView struct {
	// Project is the checkout's project; null when it has none, and Setup
	// then says why, with its fix.
	Project  *homeProject    `json:"project"`
	Setup    *doctor.Problem `json:"setup,omitempty"`
	Progress homeProgress    `json:"progress"`
	Journeys homeJourneys    `json:"journeys"`
	// DesignBacklog is the Design and Backlog part: its runs, the plan items
	// by publication status, and the workflows whose cards it shows.
	DesignBacklog homeDesignBacklog `json:"design_backlog"`
	// Docs is the Docs progress (J6, D2): the open documentation issues, and
	// the date of the last completed doc triage; absent with no project.
	Docs      *homeDocs      `json:"docs,omitempty"`
	Workflows []homeWorkflow `json:"workflows"`
	// NewerRelease is the newer-release check's result (SEC-2): a warning
	// when a vendor has published a newer agent CLI than the pinned one, or
	// couldn't be asked. It never keeps a workflow from starting.
	NewerRelease doctor.Result `json:"newer_release"`
	// NewerReleaseDismiss dismisses this warning on Home: `prodcaptain dismiss
	// newer-release <key>`, the key naming its words. It is absent when the
	// check found nothing, or when the operator dismissed this warning, and
	// NewerReleaseDismissed then says so: Home doesn't show it, until its words
	// change. doctor and every run start still give it (SEC-2).
	NewerReleaseDismiss   *action `json:"newer_release_dismiss,omitempty"`
	NewerReleaseDismissed bool    `json:"newer_release_dismissed,omitempty"`
	// Sidebar is the sidebar's runs, by group; Waiting the runs waiting for
	// the operator, which the status bar counts (J5.7).
	Sidebar homeSidebar `json:"sidebar"`
	Waiting int         `json:"waiting"`
	// Runs are Home's two lists: the runs waiting for the operator, and the
	// runs in progress, running, stopped or failed.
	Runs homeRuns `json:"runs"`
	// JourneyDrift is the banner shown while the journeys document has
	// changed since its approval.
	JourneyDrift *journeyDrift `json:"journey_drift,omitempty"`
	// Contracts counts the contract documents that need approval (J11.1),
	// for Home and the navigation; absent with no project.
	Contracts *homeContracts `json:"contracts,omitempty"`
}

// homeSidebar is the sidebar's runs, grouped by display status (ADR-017).
type homeSidebar struct {
	Groups []runGroup `json:"groups"`
}

// runGroup is one group of the sidebar's runs, newest first; Tone colours its
// heading.
type runGroup struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Tone  string   `json:"tone"`
	Count int      `json:"count"`
	Runs  []runRow `json:"runs"`
}

type homeRuns struct {
	Waiting    []runRow `json:"waiting"`
	InProgress []runRow `json:"in_progress"`
}

// journeyDrift says the journeys changed since their approval, and which open
// issues cite them.
type journeyDrift struct {
	Headline string `json:"headline"`
	Line     string `json:"line"`
	CitedBy  []int  `json:"cited_by"`
}

type homeProject struct {
	ID         string `json:"id"`
	Worktree   string `json:"worktree"`
	Repo       string `json:"repo,omitempty"`
	BaseBranch string `json:"base_branch,omitempty"`
}

// homeProgress is the project's delivery progress: its runs, counted by
// status and by workflow, from the run folders.
type homeProgress struct {
	Runs       int                       `json:"runs"`
	ByStatus   map[string]int            `json:"by_status"`
	ByWorkflow map[string]map[string]int `json:"by_workflow"`
}

// homeJourneys are the journeys of the project's user_journey document
// (J9.6). Problem says why there are none to show: no such role in the
// profile, or a document that can't be read. Structured is true when
// journeys.json renders to exactly the document, so each journey's graph has
// its trigger, decisions, failures and success; otherwise a graph is the
// journey's steps in order. Approval is the document's contract approval,
// with what it means and the main action (J9.7), and Builder the
// journey-builder run still open. CitationsProblem says why the issues and
// pull requests citing the journeys couldn't be read.
type homeJourneys struct {
	Document string `json:"document,omitempty"`
	// Project and Worktree name the project that holds the document, when it
	// isn't this one (#182).
	Project          string           `json:"project,omitempty"`
	Worktree         string           `json:"worktree,omitempty"`
	Problem          string           `json:"problem,omitempty"`
	Structured       bool             `json:"structured"`
	List             []journey        `json:"list"`
	Approval         *journeyApproval `json:"approval,omitempty"`
	CitationsProblem string           `json:"citations_problem,omitempty"`
	Builder          *journeyBuilder  `json:"builder,omitempty"`
}

// journey is one `## J<n> — <title>` section, with the steps of its table,
// its graph, and the issues and pull requests that cite it or its steps,
// open ones first.
type journey struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Steps   []journeyStep  `json:"steps"`
	Graph   journeys.Graph `json:"graph"`
	CitedBy []citation     `json:"cited_by"`
}

// journeyStep is one step of a journey, with its success condition, edge
// states and priority where the document has them, and the issues and pull
// requests that cite this step, open ones first.
type journeyStep struct {
	ID         string     `json:"id"`
	Step       string     `json:"step"`
	Success    string     `json:"success,omitempty"`
	EdgeStates string     `json:"edge_states,omitempty"`
	Priority   string     `json:"priority,omitempty"`
	CitedBy    []citation `json:"cited_by"`
}

// homeWorkflow is a workflow card: its prerequisites as doctor evaluates
// them, and the run action while none of them is a problem.
type homeWorkflow struct {
	runs.Workflow
	Checks  []doctor.Result `json:"checks"`
	Ready   bool            `json:"ready"`
	Actions []action        `json:"actions"`
	// Title and Summary are the workflow in plain words; Readiness is the
	// Start a run screen's Ready to start list (J3.1); Start is the label of
	// the button that starts it, which names the fix while it can't start,
	// and NotReady the short mark of that fix ("Needs GitHub").
	Title     string          `json:"title"`
	Summary   string          `json:"summary"`
	Readiness []readinessItem `json:"readiness"`
	Start     string          `json:"start"`
	NotReady  string          `json:"not_ready,omitempty"`
	// Setup marks a setup workflow, New project or Onboard existing
	// project: it makes the profile, so it doesn't need one, and its form
	// asks which folder in a multi-root workspace.
	Setup bool `json:"setup,omitempty"`
}

// readinessItem is one item of the Ready to start list: ok, a problem or a
// warning, with every problem its check found, each with its fix (and the
// command that fixes it, when there is one).
type readinessItem struct {
	ID       string           `json:"id"`
	Label    string           `json:"label"`
	Status   string           `json:"status"`
	Problems []doctor.Problem `json:"problems"`
}

// readinessFlag asks home for the Start a run screen's whole Ready to start
// list: also whether gh and the agent accounts are signed in, which asks gh
// and each account's CLI, too slow for the Home every watch line reads.
const readinessFlag = "--readiness"

// signInChecks are the checks only the readiness read runs. They show in the
// list, and keep no workflow from starting: a run's preflight checks them.
var signInChecks = []string{doctor.GHAuthCheck, doctor.SignInCheck}

// homeCommand runs `prodcaptain home [--readiness]`.
func (a *app) homeCommand(args []string) (any, error) {
	withSignIns := false
	for _, s := range args {
		switch s {
		case "--json":
		case readinessFlag:
			withSignIns = true
		default:
			return nil, errf(KindInvalidInput, "home takes no arguments but "+readinessFlag)
		}
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	v := homeView{Journeys: homeJourneys{List: []journey{}}, Progress: homeProgress{ByStatus: map[string]int{}, ByWorkflow: map[string]map[string]int{}}}
	p, setup, err := a.checkoutProfile(home)
	if err != nil {
		return nil, err
	}
	v.Setup = setup
	worktree := ""
	all, err := runs.List(home)
	if err != nil {
		return nil, err
	}
	var src contract.Source
	var read *issueRead
	if p != nil {
		repo, base, err := p.GitHub()
		if err != nil {
			return nil, profileError(err)
		}
		v.Project = &homeProject{ID: p.ID, Worktree: p.Worktree, Repo: repo, BaseBranch: base}
		worktree = p.Worktree
		read = &issueRead{a: a, worktree: p.Worktree, repo: repo}
		// The journeys are those of the project that holds the contracts,
		// another one's when the profile links it (#182, ADR-018).
		var srcErr error
		if src, srcErr = journeysSource(home, p); srcErr != nil {
			v.Journeys = homeJourneys{List: []journey{}, Problem: srcErr.Error()}
		} else {
			v.Journeys = readJourneys(src.Holder.Profile)
			if src.Linked() {
				v.Journeys.Project, v.Journeys.Worktree = src.ID(), src.Worktree()
			}
		}
		switch {
		case srcErr != nil:
		case v.Journeys.Problem == "":
			v.Journeys.Approval = a.journeyApprovalOf(home, src.Holder.Profile, v.Journeys.Document)
			a.cite(&v.Journeys, read)
		case len(v.Journeys.List) > 0:
			// A document read in part lists the journeys before its problem,
			// and its citations are not read: say so, so none is shown as
			// uncited without a read.
			v.Journeys.CitationsProblem = "the citations were not read, as the user_journey document was read only in part: " + v.Journeys.Problem
		}
	}
	projectRuns := checkoutRuns(all, p, a.env.dir)
	if p != nil {
		// A linked project's journeys are built in the project that holds
		// them, whose own Journeys screen shows its builder (#182): even
		// while the link can't be followed, as no run here writes them.
		if !linksContracts(p) {
			v.Journeys.Builder = builderRun(projectRuns)
		}
		if a := v.Journeys.Approval; a != nil {
			// Its approval is the holder's, by a run of the holder.
			gate := contract.ApprovalRunFor(checkoutRuns(all, src.Holder.Profile, src.Worktree()), v.Journeys.Document)
			offerJourneys(a, src.Project().Lifecycle, gate, v.Journeys.Document)
			if src.Linked() && a.Main != nil {
				a.Main = linkedReview(src, v.Journeys.Document, gate)
			}
		}
	}
	v.DesignBacklog = designBacklog(projectRuns)
	if p != nil {
		v.Docs = docsProgress(p, projectRuns, read)
	}
	for _, r := range projectRuns {
		v.Progress.Runs++
		v.Progress.ByStatus[r.Status]++
		if v.Progress.ByWorkflow[r.Workflow] == nil {
			v.Progress.ByWorkflow[r.Workflow] = map[string]int{}
		}
		v.Progress.ByWorkflow[r.Workflow][r.Status]++
	}
	var signIns []doctor.Result
	if v.Workflows, v.NewerRelease, signIns, err = a.homeWorkflows(home, worktree, p != nil, withSignIns); err != nil {
		return nil, err
	}
	if v.NewerRelease.Status != doctor.StatusOK {
		key := doctor.NoticeKey(v.NewerRelease.Summary)
		if doctor.NewerReleaseDismissed(home, key) {
			v.NewerReleaseDismissed = true
		} else {
			v.NewerReleaseDismiss = &action{ID: "dismiss", Argv: []string{"dismiss", "newer-release", key}}
		}
	}
	if p != nil {
		v.Contracts = a.homeContractsOf(home, p)
	}
	rows := make([]runRow, 0, len(projectRuns))
	for _, r := range projectRuns {
		f := a.facts(rowFacts(r), r)
		f.lead = leadOf(r, f.approve, projectRuns)
		rows = append(rows, rowOf(r, f))
	}
	v.Sidebar, v.Runs = sidebar(rows), homeRunsOf(rows)
	v.Waiting = len(v.Runs.Waiting)
	v.JourneyDrift = driftOf(v.Journeys)
	if v.Project != nil {
		// A checkout a profile names lists a setup workflow only while
		// project.new allows it there, as for an inception under way: New
		// project is for a checkout no profile names (J8).
		v.Workflows = slices.DeleteFunc(v.Workflows, ruledOutHere)
	}
	if linksContracts(p) {
		// It writes the journeys, which only a run of the project holding
		// them changes (ADR-018): the Journeys screen offers it there.
		v.Workflows = slices.DeleteFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == journeyFlow })
	}
	switch {
	case v.Project == nil:
		// With no profile, only setup can start (J1): profile.init is its
		// first step.
		v.Workflows = setupCards(v.Workflows)
	case !slices.ContainsFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == featureIntake }):
		// Until the content ships feature intake, its card says so.
		v.Workflows = append(v.Workflows, featureIntakeCard())
	}
	for i := range v.Workflows {
		v.Workflows[i].Setup = isSetup(v.Workflows[i].Name)
		describeWorkflow(&v.Workflows[i], v.Setup, signIns)
	}
	a.homeText(v)
	return v, nil
}

// ruledOutHere tells whether w is a setup workflow that project.new rules out
// for this checkout.
func ruledOutHere(w homeWorkflow) bool {
	return isSetup(w.Name) && slices.ContainsFunc(w.Checks, func(r doctor.Result) bool {
		return r.ID == doctor.NewProjectCheck && r.Status == doctor.StatusProblem
	})
}

// checkoutRuns are the runs this checkout's Home lists: its profile's, and
// every setup run started in the checkout, which may stop before its
// profile.init writes the profile, or name another id than the profile's
// (J8.1, J5.7). A setup run is listed by its checkout alone: one started
// elsewhere under an id this profile took since is that checkout's.
func checkoutRuns(all []runs.Info, p *profile.Profile, dir string) []runs.Info {
	top, err := profile.Toplevel(dir)
	var out []runs.Info
	for _, r := range all {
		mine := p != nil && r.Project == p.ID
		if isSetup(r.Workflow) {
			mine = err == nil && profile.SameFolder(r.Worktree, top)
		}
		if mine {
			out = append(out, r)
		}
	}
	return out
}

// checkoutProfile is the profile of the checkout the command runs in; with
// none, the problem that says why, and its fix.
func (a *app) checkoutProfile(home string) (*profile.Profile, *doctor.Problem, error) {
	top, err := profile.Toplevel(a.env.dir)
	if err != nil {
		return nil, &doctor.Problem{Message: "this folder is not in a git checkout", Fix: "open the project's checkout"}, nil
	}
	p, err := profile.ForWorktree(home, top)
	if errors.Is(err, fs.ErrNotExist) {
		p := doctor.ImportProblem("no profile names the checkout "+top, "prodcaptain profile import <earlier-profile.json>", top, a.env.getenv)
		return nil, &p, nil
	}
	if err != nil {
		return nil, nil, profileError(err)
	}
	return p, nil, nil
}

// homeWorkflows evaluates every workflow's prerequisites once, through the
// registry run start uses, in the project's worktree, and with them the
// checks every run start runs too: the newer-release check (SEC-2), and the
// roles' models (#93), which each workflow lists, so one a run start would
// refuse is never Ready. With withSignIns, the sign-in checks too, whose
// results it returns apart.
func (a *app) homeWorkflows(home, worktree string, hasProject, withSignIns bool) ([]homeWorkflow, doctor.Result, []doctor.Result, error) {
	list, err := runs.Workflows(a.env.content)
	if err != nil {
		return nil, doctor.Result{}, nil, err
	}
	ids := []string{doctor.NewerReleaseCheck, doctor.ModelsCheck}
	if withSignIns {
		ids = append(ids, signInChecks...)
	}
	for _, w := range list {
		for _, id := range w.Prerequisites {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	rep, err := doctor.Default.Prerequisites(context.Background(), a.doctorEnv(home, worktree), ids)
	if err != nil {
		return nil, doctor.Result{}, nil, errf(KindInvalidInput, "%v", err)
	}
	results := map[string]doctor.Result{}
	for _, r := range rep.Checks {
		results[r.ID] = r
	}
	skills, err := skillNames(a.env.content)
	if err != nil {
		return nil, doctor.Result{}, nil, err
	}
	out := make([]homeWorkflow, 0, len(list))
	for _, w := range list {
		// A setup workflow makes the profile, so it needs none to start.
		hw := homeWorkflow{Workflow: w, Checks: []doctor.Result{}, Ready: hasProject || isSetup(w.Name), Actions: []action{}}
		checks := w.Prerequisites
		if !slices.Contains(checks, doctor.ModelsCheck) {
			checks = append(slices.Clone(checks), doctor.ModelsCheck)
		}
		for _, id := range checks {
			r := results[id]
			hw.Checks = append(hw.Checks, r)
			if r.Status == doctor.StatusProblem {
				hw.Ready = false
			}
		}
		if hw.Ready {
			run := action{ID: "run", Argv: []string{"run", w.Name}}
			for _, p := range w.Params {
				param := actionParam{Name: p.Name, Required: p.IsRequired(), Default: p.Default, Pick: paramPickers[p.Name]}
				if hint, ok := numberHints[param.Pick]; ok {
					param.Format, param.Hint = "number", hint
				}
				if p.Long {
					param.Format = formatText
				}
				switch p.Name {
				case "skill":
					param.Choices = skills
				case "class":
					param.Choices = []string{prompt.ClassEdit, prompt.ClassReadOnly, prompt.ClassInteractive}
				case "path":
					if w.Name == featureIntake {
						param.Choices = intake.Presets
					}
				case "goal", "issue":
					// Feature intake starts from one source: a goal, typed or
					// loaded from a file, or an open issue (#189).
					if w.Name == featureIntake {
						param.Help = featureIntakeHelp[p.Name]
					}
				case "auto_merge":
					// Merging stays manual unless the operator turns it on
					// (J3b.4).
					if w.Name == deliverMilestone {
						param.Choices = []string{"false", "true"}
					}
				case "nothing_built_yet":
					// The operator's confirmation that no product is built and
					// there is no delivery history (J8.1).
					if w.Name == projectInception {
						param.Choices = []string{inception.Confirmed}
					}
				}
				run.Params = append(run.Params, param)
			}
			hw.Actions = append(hw.Actions, run)
		}
		out = append(out, hw)
	}
	var signIns []doctor.Result
	if withSignIns {
		for _, id := range signInChecks {
			signIns = append(signIns, results[id])
		}
	}
	return out, results[doctor.NewerReleaseCheck], signIns, nil
}

// featureIntakeHelp says under feature-intake's goal and issue that it
// takes one of them (#189).
var featureIntakeHelp = map[string]string{
	"goal":  "Describe the feature: paragraphs, headings and lists are kept. Or choose a Markdown or text file to load here, where you can edit it. Give a goal or an issue, not both.",
	"issue": "Or an open issue, in place of a goal.",
}

// deliverMilestone is the Milestone Runner's workflow (J3b).
const deliverMilestone = "deliver-milestone"

// paramPickers are the pickers of the workflow parameters that name an open
// issue, pull request or milestone (J3.1, J4.1, J3b.1), by parameter.
var paramPickers = map[string]string{"issue": "issues", "pr": "prs", "milestone": "milestones"}

// numberHints say what to type in a field whose picker lists numbers.
var numberHints = map[string]string{"issues": "Type an issue number, like 62.", "prs": "Type a pull request number, like 8.", "milestones": "Type a milestone number, like 6."}

// skillNames are the skills content ships, which run-skill runs (J10.1).
func skillNames(content fs.FS) ([]string, error) {
	files, err := fs.Glob(content, "skills/*/SKILL.md")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range files {
		names = append(names, path.Base(path.Dir(f)))
	}
	return names, nil
}

// sidebar is the sidebar's runs, grouped by display status, in the
// design's order: Waiting for you, Running, Stopped or failed, Completed, and
// Abandoned. A group with no run is left out.
func sidebar(rows []runRow) homeSidebar {
	out := homeSidebar{Groups: []runGroup{}}
	for _, g := range runGroups {
		group := runGroup{ID: g.id, Label: g.label, Tone: g.tone, Runs: []runRow{}}
		for _, r := range rows {
			// A completed run with criteria not confirmed waits for the
			// operator: it is under Waiting for you, not Completed (J5.7).
			in := slices.Contains(g.statuses, r.DisplayStatus) && !r.Waiting
			if g.id == waitingGroup {
				in = r.waits()
			}
			if in {
				group.Runs = append(group.Runs, r)
			}
		}
		if group.Count = len(group.Runs); group.Count > 0 {
			out.Groups = append(out.Groups, group)
		}
	}
	return out
}

// waitingGroup is the sidebar's Waiting for you group (J5.7).
const waitingGroup = "waiting"

// runGroups are the sidebar's groups of runs, in their order, each with the
// display statuses it holds and the tone of its heading.
var runGroups = []struct {
	id, label, tone string
	statuses        []string
}{
	{waitingGroup, "Waiting for you", toneAttention, []string{displayWaiting}},
	{"running", "Running", toneWorking, []string{displayRunning}},
	{"stopped", "Stopped or failed", toneProblem, []string{displayStopped, displayFailed}},
	{"completed", "Completed", toneDone, []string{displayCompleted}},
	{"abandoned", "Abandoned", toneStopped, []string{displayAbandoned}},
}

// homeRunsOf are Home's two lists of runs.
func homeRunsOf(rows []runRow) homeRuns {
	out := homeRuns{Waiting: []runRow{}, InProgress: []runRow{}}
	for _, r := range rows {
		switch {
		case r.waits():
			out.Waiting = append(out.Waiting, r)
		case r.DisplayStatus == displayRunning, r.DisplayStatus == displayStopped, r.DisplayStatus == displayFailed:
			out.InProgress = append(out.InProgress, r)
		}
	}
	return out
}

// runSummary is the summary a run has written, or nil.
func runSummary(r runs.Info) *review.Summary {
	if r.Status != runs.Completed {
		return nil
	}
	s, err := review.Read(r.Dir)
	if err != nil {
		return nil
	}
	return &s
}

// driftOf is the journey drift banner, while the journeys document has
// changed since its approval: with the open issues that cite it.
func driftOf(j homeJourneys) *journeyDrift {
	if j.Approval == nil || j.Approval.State != approvalChanged {
		return nil
	}
	d := &journeyDrift{Headline: "User journeys changed since you approved them.", CitedBy: []int{}}
	for _, jr := range j.List {
		for _, c := range jr.CitedBy {
			if c.Kind == "issue" && c.State == "open" && !slices.Contains(d.CitedBy, c.Number) {
				d.CitedBy = append(d.CitedBy, c.Number)
			}
		}
	}
	slices.Sort(d.CitedBy)
	switch len(d.CitedBy) {
	case 0:
		d.Line = "No open issue cites them."
	default:
		var refs []string
		for _, n := range d.CitedBy {
			refs = append(refs, fmt.Sprintf("#%d", n))
		}
		word := "issues"
		if len(refs) == 1 {
			word = "issue"
		}
		d.Line = "Cited by " + word + " " + joinAnd(refs) + "."
	}
	return d
}

// joinAnd is "a", "a and b" or "a, b and c".
func joinAnd(items []string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// readiness names each prerequisite in the Ready to start list, with the
// short fix the start button names while it fails and the mark the list of
// workflows shows.
var readiness = map[string]struct{ label, start, mark string }{
	"project":  {"Project profile found", "Open the project first", "Needs a project"},
	"platform": {"This Mac can run ProdCaptain", "Needs an Apple silicon Mac", "Needs Apple silicon"},
	"tool.git": {"git is installed", "Install git first", "Needs git"},
	"tool.gh":  {"gh is installed", "Install gh first", "Needs gh"},
	// The sign-in checks, which only the readiness read runs (signInChecks).
	doctor.GHAuthCheck: {"GitHub is connected", "Connect GitHub first", "Needs GitHub"},
	doctor.SignInCheck: {"Your agent accounts are signed in", "Sign in first", "Needs a sign-in"},
	"profiles":         {"Project profiles are valid", "Fix the profiles first", "Needs setup"},
	// New project's prerequisite (J8.1): a checkout with a commit and no
	// profile.
	doctor.NewProjectCheck: {"This checkout is a new project", "Fix the checkout first", "Checkout not ready"},
	// The roles' models, which every run start checks (#93).
	doctor.ModelsCheck: {"Each role's model is one its provider offers", "Fix a role's model first", "Needs a model"},
	// Every card of a workflow this build doesn't ship (unshippedCard): Feature
	// intake's and the setup cards.
	"workflow.shipped": {"This build ships the workflow", "Not in this build", "Not in this build"},
}

// describeWorkflow adds a workflow card's plain words, its Ready to start
// list and its start button's label. The project comes first: without one,
// setup says why, and nothing can start. A setup workflow, which makes the
// profile, has no project item, except to offer an earlier profile for import
// as a warning. The sign-in checks, when read, come
// last, with their fixes; they don't change whether the workflow can start,
// or the start button's label: a run's preflight checks them.
func describeWorkflow(w *homeWorkflow, setup *doctor.Problem, signIns []doctor.Result) {
	w.Title, w.Summary = workflowTitle(w.Name), workflowSummary(w.Name, w.Description)
	w.Readiness = []readinessItem{}
	project := readinessItem{ID: "project", Label: readiness["project"].label, Status: doctor.StatusOK, Problems: []doctor.Problem{}}
	if setup != nil {
		project.Status, project.Problems = doctor.StatusProblem, []doctor.Problem{*setup}
	}
	switch {
	case !w.Setup:
		w.Readiness = append(w.Readiness, project)
	case setup != nil && len(setup.Action) > 0:
		// A setup workflow makes the profile, so it doesn't wait for one; but
		// when an earlier profile names the checkout, importing it is offered too
		// (J1.1), as a warning that keeps nothing from starting.
		project.Status = doctor.StatusWarning
		w.Readiness = append(w.Readiness, project)
	}
	for _, c := range append(slices.Clone(w.Checks), signIns...) {
		item := readinessItem{ID: c.ID, Label: c.Summary, Status: c.Status, Problems: c.Problems}
		if r, ok := readiness[c.ID]; ok {
			item.Label = r.label
		}
		if item.Problems == nil {
			item.Problems = []doctor.Problem{}
		}
		w.Readiness = append(w.Readiness, item)
	}
	w.Start = "Start"
	if w.Ready {
		return
	}
	w.Start, w.NotReady = "Fix the setup first", "Needs setup"
	for _, item := range w.Readiness {
		if item.Status == doctor.StatusProblem {
			if r, ok := readiness[item.ID]; ok {
				w.Start, w.NotReady = r.start, r.mark
			}
			return
		}
	}
}

func (a *app) homeText(v homeView) {
	if v.Project == nil {
		a.text("no project: %s; fix: %s", v.Setup.Message, v.Setup.Fix)
	} else {
		a.text("project %s (%s), %d runs", v.Project.ID, v.Project.Worktree, v.Progress.Runs)
	}
	if d := v.Docs; d != nil {
		issues := "open documentation issues unknown (" + d.Problem + ")"
		if d.OpenIssues != nil {
			issues = fmt.Sprintf("%d open documentation issues", *d.OpenIssues)
		}
		a.text("docs: %s; last doc triage: %s", issues, d.LastTriage)
	}
	if v.NewerRelease.Status == doctor.StatusWarning && !v.NewerReleaseDismissed {
		a.checkResult(v.NewerRelease)
	}
	for _, w := range v.Workflows {
		mark := "✓"
		if !w.Ready {
			mark = "✗"
		}
		a.text("%s %s", mark, w.Name)
		for _, c := range w.Checks {
			if c.Status == doctor.StatusProblem {
				for _, p := range c.Problems {
					a.text("    %s: %s; fix: %s", c.ID, p.Message, p.Fix)
				}
			}
		}
	}
}

// linksContracts tells whether the profile p takes its contracts from
// another project (context.contracts_project), whether or not the link can
// be followed (#182).
func linksContracts(p *profile.Profile) bool {
	if p == nil {
		return false
	}
	pr, err := p.Project()
	return err == nil && pr.ContractsProject != ""
}

// journeysSource is the source of p's contract documents, the journeys among
// them.
func journeysSource(home string, p *profile.Profile) (contract.Source, error) {
	pr, err := p.Project()
	if err != nil {
		return contract.Source{}, err
	}
	return contract.SourceOf(home, p, pr)
}

// readJourneys reads the journeys of the profile's user_journey document,
// each with its steps and graph (journeys.ReadDocument), drawn from
// journeys.json beside the document when it renders to exactly the document.
func readJourneys(p *profile.Profile) homeJourneys {
	j := homeJourneys{List: []journey{}}
	var shape struct {
		Context struct {
			Docs []struct {
				Role string `json:"role"`
				Path string `json:"path"`
			} `json:"docs"`
		} `json:"context"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		j.Problem = err.Error()
		return j
	}
	for _, d := range shape.Context.Docs {
		if d.Role == "user_journey" {
			j.Document = d.Path
		}
	}
	if j.Document == "" {
		j.Problem = "the profile names no user_journey document"
		return j
	}
	data, err := os.ReadFile(filepath.Join(p.Worktree, filepath.FromSlash(j.Document))) // #nosec G304 -- the profile's own document
	if err != nil {
		j.Problem = fmt.Sprintf("the user_journey document can't be read: %v", err)
		return j
	}
	// journeys.json beside it, when it is one: an unreadable or invalid one
	// only leaves the graphs as the steps in order.
	var draft *journeys.Draft
	if raw, err := os.ReadFile(filepath.Join(p.Worktree, filepath.FromSlash(path.Join(path.Dir(j.Document), journeys.JSONFile)))); err == nil { // #nosec G304 -- beside the profile's own document
		if d, err := journeys.Read(raw); err == nil {
			draft = &d
		}
	}
	doc := journeys.ReadDocument(data, draft)
	j.Problem, j.Structured = doc.Problem, doc.Structured
	for _, dj := range doc.Journeys {
		jr := journey{ID: dj.ID, Title: dj.Title, Steps: []journeyStep{}, Graph: dj.Graph, CitedBy: []citation{}}
		for _, s := range dj.Steps {
			jr.Steps = append(jr.Steps, journeyStep{ID: s.ID, Step: s.Text, Success: s.Success, EdgeStates: s.EdgeStates, Priority: s.Priority, CitedBy: []citation{}})
		}
		j.List = append(j.List, jr)
	}
	return j
}
