package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/prompt"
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
	Workflows     []homeWorkflow    `json:"workflows"`
	// NewerRelease is the newer-release check's result (SEC-2): a warning
	// when a vendor has published a newer agent CLI than the pinned one, or
	// couldn't be asked. It never keeps a workflow from starting.
	NewerRelease doctor.Result `json:"newer_release"`
	Sidebar      []treeItem    `json:"sidebar"`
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

// homeJourneys are the journeys of the project's user_journey document.
// Problem says why there are none to show: no such role in the profile, or a
// document that can't be read. Approval is the document's contract approval,
// and Builder the journey-builder run still open. CitationsProblem says why
// the issues and pull requests citing the journeys couldn't be read.
type homeJourneys struct {
	Document         string           `json:"document,omitempty"`
	Problem          string           `json:"problem,omitempty"`
	List             []journey        `json:"list"`
	Approval         *journeyApproval `json:"approval,omitempty"`
	CitationsProblem string           `json:"citations_problem,omitempty"`
	Builder          *journeyBuilder  `json:"builder,omitempty"`
}

// journey is one `## J<n> — <title>` section, with the steps of its table,
// and the issues and pull requests that cite it or its steps.
type journey struct {
	ID      string        `json:"id"`
	Title   string        `json:"title"`
	Steps   []journeyStep `json:"steps"`
	CitedBy []citation    `json:"cited_by"`
}

type journeyStep struct {
	ID       string `json:"id"`
	Step     string `json:"step"`
	Priority string `json:"priority,omitempty"`
}

// homeWorkflow is a workflow card: its prerequisites as doctor evaluates
// them, and the run action while none of them is a problem.
type homeWorkflow struct {
	runs.Workflow
	Checks  []doctor.Result `json:"checks"`
	Ready   bool            `json:"ready"`
	Actions []action        `json:"actions"`
}

// treeItem is one entry of the sidebar tree.
type treeItem struct {
	ID       string     `json:"id"`
	Label    string     `json:"label"`
	Kind     string     `json:"kind"` // section, group, workflow or run
	Status   string     `json:"status,omitempty"`
	RunID    string     `json:"run_id,omitempty"`
	Actions  []action   `json:"actions"`
	Children []treeItem `json:"children,omitempty"`
}

// homeCommand runs `prodcaptain home`.
func (a *app) homeCommand(args []string) (any, error) {
	for _, s := range args {
		if s != "--json" {
			return nil, errf(KindInvalidInput, "home takes no arguments")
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
	var projectRuns []runs.Info
	if p != nil {
		repo, base, err := p.GitHub()
		if err != nil {
			return nil, profileError(err)
		}
		v.Project = &homeProject{ID: p.ID, Worktree: p.Worktree, Repo: repo, BaseBranch: base}
		worktree = p.Worktree
		v.Journeys = readJourneys(p)
		switch {
		case v.Journeys.Problem == "":
			v.Journeys.Approval = a.journeyApprovalOf(home, p, v.Journeys.Document)
			a.cite(&v.Journeys, p.Worktree, repo)
		case len(v.Journeys.List) > 0:
			// A document read in part lists the journeys before its problem,
			// and its citations are not read: say so, so none is shown as
			// uncited without a read.
			v.Journeys.CitationsProblem = "the citations were not read, as the user_journey document was read only in part: " + v.Journeys.Problem
		}
		all, err := runs.List(home)
		if err != nil {
			return nil, err
		}
		for _, r := range all {
			if r.Project == p.ID {
				projectRuns = append(projectRuns, r)
			}
		}
		v.Journeys.Builder = builderRun(projectRuns)
	}
	v.DesignBacklog = designBacklog(projectRuns)
	for _, r := range projectRuns {
		v.Progress.Runs++
		v.Progress.ByStatus[r.Status]++
		if v.Progress.ByWorkflow[r.Workflow] == nil {
			v.Progress.ByWorkflow[r.Workflow] = map[string]int{}
		}
		v.Progress.ByWorkflow[r.Workflow][r.Status]++
	}
	if v.Workflows, v.NewerRelease, err = a.homeWorkflows(home, worktree, p != nil); err != nil {
		return nil, err
	}
	v.Sidebar = sidebar(v.Workflows, projectRuns)
	// Until the content ships feature intake, its card says so, and the
	// sidebar, which lists what can run, leaves it out.
	if !slices.ContainsFunc(v.Workflows, func(w homeWorkflow) bool { return w.Name == featureIntake }) {
		v.Workflows = append(v.Workflows, featureIntakeCard())
	}
	a.homeText(v)
	return v, nil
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
		return nil, &doctor.Problem{Message: "no profile names the checkout " + top, Fix: "prodcaptain profile import <oldfactory-profile.json>"}, nil
	}
	if err != nil {
		return nil, nil, profileError(err)
	}
	return p, nil, nil
}

// homeWorkflows evaluates every workflow's prerequisites once, through the
// registry run start uses, in the project's worktree, and with them the
// newer-release check, which every run start runs too (SEC-2).
func (a *app) homeWorkflows(home, worktree string, hasProject bool) ([]homeWorkflow, doctor.Result, error) {
	list, err := runs.Workflows(a.env.content)
	if err != nil {
		return nil, doctor.Result{}, err
	}
	ids := []string{doctor.NewerReleaseCheck}
	for _, w := range list {
		for _, id := range w.Prerequisites {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	rep, err := doctor.Default.Prerequisites(context.Background(), a.doctorEnv(home, worktree), ids)
	if err != nil {
		return nil, doctor.Result{}, errf(KindInvalidInput, "%v", err)
	}
	results := map[string]doctor.Result{}
	for _, r := range rep.Checks {
		results[r.ID] = r
	}
	skills, err := skillNames(a.env.content)
	if err != nil {
		return nil, doctor.Result{}, err
	}
	out := make([]homeWorkflow, 0, len(list))
	for _, w := range list {
		hw := homeWorkflow{Workflow: w, Checks: []doctor.Result{}, Ready: hasProject, Actions: []action{}}
		for _, id := range w.Prerequisites {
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
				switch p.Name {
				case "skill":
					param.Choices = skills
				case "class":
					param.Choices = []string{prompt.ClassEdit, prompt.ClassReadOnly, prompt.ClassInteractive}
				case "path":
					if w.Name == featureIntake {
						param.Choices = intake.Presets
					}
				}
				run.Params = append(run.Params, param)
			}
			hw.Actions = append(hw.Actions, run)
		}
		out = append(out, hw)
	}
	return out, results[doctor.NewerReleaseCheck], nil
}

// paramPickers are the pickers of the workflow parameters that name an open
// issue or pull request (J3.1, J4.1), by parameter.
var paramPickers = map[string]string{"issue": "issues", "pr": "prs"}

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

// sidebar is the tree the extension's TreeView shows: the workflows a run
// can start, then the project's runs, grouped by what they need from the
// operator (runGroups), newest first within each group. Each group's label
// gives its count, and a group with no run is left out.
func sidebar(workflows []homeWorkflow, projectRuns []runs.Info) []treeItem {
	wf := treeItem{ID: "workflows", Label: "Workflows", Kind: "section", Actions: []action{}, Children: []treeItem{}}
	for _, w := range workflows {
		wf.Children = append(wf.Children, treeItem{ID: "workflow:" + w.Name, Label: w.Name, Kind: "workflow", Actions: w.Actions})
	}
	rs := treeItem{ID: "runs", Label: "Runs", Kind: "section", Actions: []action{}, Children: []treeItem{}}
	for _, g := range runGroups {
		group := treeItem{ID: "runs:" + g.id, Kind: "group", Actions: []action{}, Children: []treeItem{}}
		for _, r := range projectRuns {
			if g.id != groupOf(r.Status) {
				continue
			}
			label := r.Workflow
			if r.Step != "" {
				label += " at " + r.Step
			}
			group.Children = append(group.Children, treeItem{ID: "run:" + r.ID, Label: label, Kind: "run", Status: r.Status, RunID: r.ID, Actions: runActions(r)})
		}
		if len(group.Children) > 0 {
			group.Label = fmt.Sprintf("%s (%d)", g.label, len(group.Children))
			rs.Children = append(rs.Children, group)
		}
	}
	return []treeItem{wf, rs}
}

// runGroups are the sidebar's groups of runs, in their order.
var runGroups = []struct{ id, label string }{
	{"waiting", "Waiting for you"},
	{"running", "Running"},
	{"stopped", "Stopped or failed"},
	{"completed", "Completed"},
	{"abandoned", "Abandoned"},
}

// groupOf is the sidebar group of a run's status: a parked run, at any park
// kind (approval, form, terminal, blocked or quota), waits for the operator.
func groupOf(status string) string {
	switch status {
	case runs.Running:
		return "running"
	case runs.Stopped, runs.Interrupted, runs.Failed:
		return "stopped"
	case runs.Completed:
		return "completed"
	case runs.Abandoned:
		return "abandoned"
	default:
		return "waiting"
	}
}

func (a *app) homeText(v homeView) {
	if v.Project == nil {
		a.text("no project: %s; fix: %s", v.Setup.Message, v.Setup.Fix)
	} else {
		a.text("project %s (%s), %d runs", v.Project.ID, v.Project.Worktree, v.Progress.Runs)
	}
	if v.NewerRelease.Status == doctor.StatusWarning {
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

var (
	journeyHeading = regexp.MustCompile(`^## (J\d+[a-z]?) — (.+)$`)
	journeyRow     = regexp.MustCompile(`^\| (J\d+[a-z]?\.\d+) \|`)
)

// readJourneys reads the journeys of the profile's user_journey document:
// each `## J<n> — <title>` section and the `| J<n>.<m> | <step> | …` rows of
// its table, with the step's priority in the last column.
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
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	in := false // inside a journey's section
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "## ") {
			// Any other section ends the journey before it.
			m := journeyHeading.FindStringSubmatch(line)
			if in = m != nil; in {
				j.List = append(j.List, journey{ID: m[1], Title: m[2], Steps: []journeyStep{}, CitedBy: []citation{}})
			}
			continue
		}
		if !in || !journeyRow.MatchString(line) {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), " | ")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		s := journeyStep{ID: cells[0]}
		if len(cells) > 1 {
			s.Step = cells[1]
		}
		if len(cells) > 2 {
			s.Priority = cells[len(cells)-1]
		}
		cur := &j.List[len(j.List)-1]
		cur.Steps = append(cur.Steps, s)
	}
	if err := sc.Err(); err != nil {
		j.Problem = err.Error()
	}
	return j
}
