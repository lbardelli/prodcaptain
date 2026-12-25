package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"time"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// The workflows of Home's Design and Backlog part (Stage 4): the design
// workflows, which write and approve the contract documents, and the backlog
// workflow, which publishes a reviewed plan's issues.
var (
	designWorkflows  = []string{"journey-builder", "feature-intake", "standard-design", "architecture-design"}
	backlogWorkflows = []string{"plan-to-issues"}
)

// The workflows whose cards Home shows in its Design and Backlog part,
// instead of among the other workflows.
const (
	featureIntake = "feature-intake"
	planToIssues  = "plan-to-issues"
	journeyFlow   = "journey-builder"
)

// citationsTimeout bounds Home's one read of GitHub.
const citationsTimeout = 30 * time.Second

// homeDesignBacklog is Home's Design and Backlog part: the runs of the
// design workflows and of the backlog workflow, by status; the plan items of
// the plan-to-issues runs, by their publication status in the ledger
// (created and reused are published, pending and failed are not), each item
// counted once, as its newest run records it; and the workflows whose cards
// the part shows.
type homeDesignBacklog struct {
	Design  homeStage      `json:"design"`
	Backlog homeStage      `json:"backlog"`
	Issues  map[string]int `json:"issues"`
	Cards   []string       `json:"cards"`
}

// homeStage is the runs of a stage's workflows.
type homeStage struct {
	Workflows []string       `json:"workflows"`
	Runs      int            `json:"runs"`
	ByStatus  map[string]int `json:"by_status"`
}

// citation is an issue or pull request whose title or body cites a journey,
// or one of its steps: IDs are the journey and step IDs it cites, in order.
type citation struct {
	Kind   string   `json:"kind"` // issue or pr
	Number int      `json:"number"`
	Title  string   `json:"title"`
	URL    string   `json:"url"`
	State  string   `json:"state"` // open or closed; a pull request may be merged
	IDs    []string `json:"ids"`
}

// journeyApproval is the journeys document's contract approval: approved
// when a contracts approval of the project lists it at its current sha256;
// changed when one lists it at another; not_approved when none lists it.
type journeyApproval struct {
	State  string `json:"state"`
	SHA256 string `json:"sha256,omitempty"`
	// Record is the approval record of the approved revision.
	Record string `json:"record,omitempty"`
	// Problem says why the approvals couldn't be read; State is then unknown.
	Problem string `json:"problem,omitempty"`
	// Line says in one sentence what the state means and what to do, and
	// Main is the one main action, when there is one (offerJourneys).
	Line string       `json:"line"`
	Main *journeyMain `json:"main,omitempty"`
}

// The journeys document's approval states.
const (
	approvalApproved    = "approved"
	approvalChanged     = "changed"
	approvalNotApproved = "not_approved"
	approvalUnknown     = "unknown"
)

// journeyBuilder is the project's newest journey-builder run that has not
// ended: the Journey builder screen shows it.
type journeyBuilder struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
}

// citedID is a journey or step ID as an issue or pull request cites it.
var citedID = regexp.MustCompile(`\bJ[0-9]+[a-z]?(?:\.[0-9]+)?\b`)

// designBacklog counts the project's runs of the design and backlog
// workflows, newest first, and the issues the backlog runs' ledgers record.
func designBacklog(projectRuns []runs.Info) homeDesignBacklog {
	d := homeDesignBacklog{
		Design:  homeStage{Workflows: designWorkflows, ByStatus: map[string]int{}},
		Backlog: homeStage{Workflows: backlogWorkflows, ByStatus: map[string]int{}},
		Issues:  map[string]int{},
		Cards:   []string{featureIntake, planToIssues},
	}
	seen := map[string]bool{} // the markers counted, from the newest run
	for _, r := range projectRuns {
		switch {
		case slices.Contains(designWorkflows, r.Workflow):
			d.Design.Runs++
			d.Design.ByStatus[r.Status]++
		case slices.Contains(backlogWorkflows, r.Workflow):
			d.Backlog.Runs++
			d.Backlog.ByStatus[r.Status]++
			l, err := publish.ReadLedger(r.Dir)
			if err != nil { // no ledger yet
				continue
			}
			for _, it := range l.Items {
				if !seen[it.Marker] {
					seen[it.Marker] = true
					d.Issues[it.Status]++
				}
			}
		}
	}
	return d
}

// builderRun is the newest of the project's journey-builder runs that has not
// ended, or nil.
func builderRun(projectRuns []runs.Info) *journeyBuilder {
	for _, r := range projectRuns {
		if r.Workflow == journeyFlow && r.Status != string(model.StatusCompleted) && r.Status != string(model.StatusAbandoned) {
			return &journeyBuilder{RunID: r.ID, Status: r.Status}
		}
	}
	return nil
}

// featureIntakeCard is the Feature intake card while the content ships no
// feature-intake workflow: it offers no run, and its check says why.
func featureIntakeCard() homeWorkflow {
	return unshippedCard(featureIntake, "Draft a feature brief from a goal or an issue, and follow its design path (J2).")
}

// unshippedCard is the card of a workflow the content doesn't ship: it offers
// no run, and its check says why.
func unshippedCard(name, description string) homeWorkflow {
	return homeWorkflow{
		Workflow: runs.Workflow{Name: name, Params: []model.Param{}, Prerequisites: []string{}, Description: description},
		Checks: []doctor.Result{{ID: "workflow.shipped", Status: doctor.StatusProblem, Summary: "the " + name + " workflow is not in this build",
			Problems: []doctor.Problem{{Message: "this build of ProdCaptain ships no " + name + " workflow", Fix: "install a build of ProdCaptain that ships it"}}}},
		Actions: []action{},
	}
}

// The setup workflows, New project (J8) and Onboard existing project (J1b):
// the only cards Home offers in a checkout no profile names. profile.init is
// their first step.
const (
	projectInception = "project-inception"
	onboardProject   = "onboard-project"
)

type setupWorkflow struct{ name, description string }

var setupWorkflows = []setupWorkflow{
	{projectInception, "Set up a project from scratch, from its brief to its first backlog (J8)."},
	{onboardProject, "Bring an existing GitHub project in, from an assessment to one goal or issue (J1b)."},
}

// isSetup tells whether the workflow of this name is a setup workflow.
func isSetup(name string) bool {
	return slices.ContainsFunc(setupWorkflows, func(s setupWorkflow) bool { return s.name == name })
}

// setupCards are the setup workflows' cards: each as the content ships it,
// or, until it does, a card that says so.
func setupCards(shipped []homeWorkflow) []homeWorkflow {
	out := make([]homeWorkflow, 0, len(setupWorkflows))
	for _, s := range setupWorkflows {
		i := slices.IndexFunc(shipped, func(w homeWorkflow) bool { return w.Name == s.name })
		card := unshippedCard(s.name, s.description)
		if i >= 0 {
			card = shipped[i]
		}
		out = append(out, card)
	}
	return out
}

// journeyApprovalOf is the approval state of the journeys document at path
// in p's worktree, from the project's contract approvals.
func (a *app) journeyApprovalOf(home string, p *profile.Profile, path string) *journeyApproval {
	data, err := os.ReadFile(filepath.Join(p.Worktree, filepath.FromSlash(path))) // #nosec G304 -- the profile's own document
	if err != nil {
		return &journeyApproval{State: approvalUnknown, Problem: err.Error()}
	}
	h := sha256.Sum256(data)
	sum := hex.EncodeToString(h[:])
	git := gitx.Repo{Dir: p.Worktree, Env: append(os.Environ(), "LC_ALL=C"), NoHooks: true}
	approved, err := contract.ReadApproved(context.Background(), git, a.env.content, contract.ApprovalsDir(home, p.ID))
	if err != nil {
		return &journeyApproval{State: approvalUnknown, SHA256: sum, Problem: "the contract approvals can't be read: " + err.Error()}
	}
	if record := approved.Record(path, sum); record != "" {
		return &journeyApproval{State: approvalApproved, SHA256: sum, Record: record}
	}
	if len(approved[path]) > 0 {
		return &journeyApproval{State: approvalChanged, SHA256: sum}
	}
	return &journeyApproval{State: approvalNotApproved, SHA256: sum}
}

// ghPath is the gh Home runs: PRODCAPTAIN_GH, else the first gh on the PATH the
// command was given, as doctor's tool.gh check finds it. found is false when
// there is none. It runs, as the pickers' gh does, in this process's
// environment.
func (a *app) ghPath() (path string, found bool) {
	if gh := a.env.getenv(ghx.EnvGH); gh != "" {
		return gh, true
	}
	for _, dir := range filepath.SplitList(a.env.getenv("PATH")) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, "gh")
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// ghIssue is one of a repository's issues or pull requests, as GitHub's
// issues endpoint gives it: a pull request has PR set.
type ghIssue struct {
	Number int     `json:"number"`
	Title  string  `json:"title"`
	Body   *string `json:"body"`
	URL    string  `json:"html_url"`
	State  string  `json:"state"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PR *struct {
		MergedAt *string `json:"merged_at"`
	} `json:"pull_request"`
}

// issueRead is Home's one read of the repository's issues and pull
// requests, open and closed, from GitHub through gh, every page: the
// journeys' citations and the Docs part share it, and it runs at most once,
// only when one of them asks for it.
type issueRead struct {
	a              *app
	worktree, repo string
	done           bool
	pages          [][]ghIssue
	// problem says why the read failed; noGH is set when no gh was found.
	problem string
	noGH    bool
}

// issues are the repository's issues and pull requests; with a problem, none,
// and why. The read runs on the first call.
func (r *issueRead) issues() ([][]ghIssue, string) {
	if r.done {
		return r.pages, r.problem
	}
	r.done = true
	if r.repo == "" {
		r.problem = "the profile names no GitHub repository (github.repo)"
		return nil, r.problem
	}
	path, found := r.a.ghPath()
	if !found {
		r.problem, r.noGH = "gh not found on PATH", true
		return nil, r.problem
	}
	ctx, cancel := context.WithTimeout(context.Background(), citationsTimeout)
	defer cancel()
	gh := ghx.Client{Path: path, Dir: r.worktree}
	endpoint := "repos/" + r.repo + "/issues?state=all&per_page=100"
	out, err := gh.Read(ctx, "api", "--paginate", "--slurp", endpoint)
	if err == nil {
		err = json.Unmarshal(out, &r.pages)
	}
	if err != nil {
		r.pages, r.problem = nil, "gh could not read "+endpoint+": "+err.Error()
	}
	return r.pages, r.problem
}

// cite adds to each journey of j the issues and pull requests of the
// repository, open or closed, whose title or body cites it or one of its
// steps, from Home's one read of them. A failed read leaves the journeys
// without them, and CitationsProblem says why.
func (a *app) cite(j *homeJourneys, read *issueRead) {
	if len(j.List) == 0 {
		return
	}
	pages, problem := read.issues()
	if read.noGH {
		problem += ": install GitHub's CLI to see the issues and pull requests citing the journeys"
	}
	if problem != "" {
		j.CitationsProblem = problem
		return
	}
	// Each journey ID, and each of its step IDs, as the document has them ->
	// that journey's index in j.List; a cited ID the document lacks, as a
	// step its journey doesn't have, cites nothing.
	index := map[string]int{}
	for i, jr := range j.List {
		index[jr.ID] = i
		for _, st := range jr.Steps {
			index[st.ID] = i
		}
	}
	for _, page := range pages {
		for _, it := range page {
			text := it.Title
			if it.Body != nil {
				text += "\n" + *it.Body
			}
			ids := map[int][]string{} // journey index -> the IDs cited
			for _, id := range citedID.FindAllString(text, -1) {
				i, ok := index[id]
				if ok && !slices.Contains(ids[i], id) {
					ids[i] = append(ids[i], id)
				}
			}
			c := citation{Kind: "issue", Number: it.Number, Title: it.Title, URL: it.URL, State: it.State}
			if it.PR != nil {
				c.Kind = "pr"
				if it.PR.MergedAt != nil {
					c.State = "merged"
				}
			}
			for i, list := range ids {
				c.IDs = list
				jr := &j.List[i]
				jr.CitedBy = append(jr.CitedBy, c)
				for k := range jr.Steps {
					if slices.Contains(list, jr.Steps[k].ID) {
						jr.Steps[k].CitedBy = append(jr.Steps[k].CitedBy, c)
					}
				}
			}
		}
	}
	for i := range j.List {
		openFirst(j.List[i].CitedBy)
		for k := range j.List[i].Steps {
			openFirst(j.List[i].Steps[k].CitedBy)
		}
	}
}

// openFirst orders citations open ones first, then closed and merged ones,
// each by number: the Journeys screen collapses all but the open ones.
func openFirst(list []citation) {
	sort.SliceStable(list, func(x, y int) bool {
		if ox, oy := list[x].State == "open", list[y].State == "open"; ox != oy {
			return ox
		}
		return list[x].Number < list[y].Number
	})
}
