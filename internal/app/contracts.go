package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// contractsView is `prodcaptain contracts --json`, the Contracts screen's view
// model (J11.1): every contract document of the profile and each ADR,
// changed or not, with its role, its approval state, what that state means,
// the open issues whose Contract refs cite it and the actions allowed now.
// Need counts the documents that need approval, and Main reviews them all,
// unless a run already approves them. Go decides it all; the extension draws
// it (P22).
type contractsView struct {
	Project   homeProject    `json:"project"`
	Lifecycle string         `json:"lifecycle"`
	Line      string         `json:"line"`
	Documents []contractDoc  `json:"documents"`
	Need      int            `json:"need"`
	Main      *journeyMain   `json:"main,omitempty"`
	Review    *contractsPick `json:"review,omitempty"`
	// CitationsProblem says why the citing issues couldn't be read.
	CitationsProblem string `json:"citations_problem,omitempty"`
}

// contractsPick is how the screen reviews a selection of the documents that
// need approval: Argv with Param set to their paths, separated by commas.
type contractsPick struct {
	Argv  []string `json:"argv"`
	Param string   `json:"param"`
}

// contractDoc is one document of the Contracts screen. Approval is its state
// with what it means and its main action (offerApproval); Selectable marks
// one that may join a selection to review, and Open one the editor can open.
type contractDoc struct {
	contract.Doc
	Approval   journeyApproval `json:"approval"`
	CitedBy    []citation      `json:"cited_by"`
	Selectable bool            `json:"selectable"`
	Open       bool            `json:"open"`
}

// homeContracts is Home's and the navigation's count of the contract
// documents that need approval (J11.1): not the operator's turn, so it is
// never amber.
type homeContracts struct {
	Need int    `json:"need"`
	Line string `json:"line"`
}

// contractDocs are the project's contract documents with their approval
// states, from the project's approval records.
func (a *app) contractDocs(home string, p *profile.Profile, pr profile.Project) []contract.Doc {
	git := gitx.Repo{Dir: p.Worktree, Env: append(os.Environ(), "LC_ALL=C"), NoHooks: true}
	return contract.ReadDocuments(context.Background(), git, a.env.content, contract.ApprovalsDir(home, p.ID), p.Worktree, pr)
}

// needLine is what Home and the Contracts screen say of n documents that
// need approval.
func needLine(n int) string {
	switch n {
	case 0:
		return "Every contract document is approved at its current revision."
	case 1:
		return "1 contract document needs approval. A run whose issue gives it in its Contract refs, with its sha256, stops until you approve it."
	}
	return fmt.Sprintf("%d contract documents need approval. A run whose issue gives one in its Contract refs, with its sha256, stops until you approve it.", n)
}

// homeContractsOf is Home's count for the project p.
func (a *app) homeContractsOf(home string, p *profile.Profile) *homeContracts {
	pr, err := p.Project()
	if err != nil {
		return nil
	}
	n := 0
	for _, d := range a.contractDocs(home, p, pr) {
		if d.NeedsApproval() {
			n++
		}
	}
	return &homeContracts{Need: n, Line: needLine(n)}
}

// contractsCommand runs `prodcaptain contracts`, for the checkout's project.
func (a *app) contractsCommand(args []string) (any, error) {
	for _, s := range args {
		if s != "--json" {
			return nil, errf(KindInvalidInput, "contracts takes no arguments")
		}
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	p, setup, err := a.checkoutProfile(home)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, &Error{Kind: KindProfileNotFound, Message: setup.Message, Next: setup.Fix}
	}
	pr, err := p.Project()
	if err != nil {
		return nil, profileError(err)
	}
	repo, base, err := p.GitHub()
	if err != nil {
		return nil, profileError(err)
	}
	all, err := runs.List(home)
	if err != nil {
		return nil, err
	}
	projectRuns := checkoutRuns(all, p, p.Worktree)
	v := contractsView{Project: homeProject{ID: p.ID, Worktree: p.Worktree, Repo: repo, BaseBranch: base}, Lifecycle: pr.Lifecycle, Documents: []contractDoc{}}
	cited, problem := a.contractCitations(p.Worktree, repo)
	v.CitationsProblem = problem
	var need []string
	var lead *runs.Info
	for _, d := range a.contractDocs(home, p, pr) {
		c := contractDoc{Doc: d, CitedBy: cited[d.Path], Open: d.SHA256 != ""}
		if c.CitedBy == nil {
			c.CitedBy = []citation{}
		}
		c.Approval = journeyApproval{State: d.State, SHA256: d.SHA256, Problem: d.Problem}
		gate := contract.ApprovalRunFor(projectRuns, d.Path)
		offerApproval(&c.Approval, pr.Lifecycle, gate, d.Path, "contracts")
		if d.NeedsApproval() {
			need = append(need, d.Path)
			c.Selectable = gate == nil && pr.Lifecycle == profile.LifecycleActive
			if gate != nil && lead == nil {
				lead = gate
			}
		}
		v.Documents = append(v.Documents, c)
	}
	v.Need = len(need)
	v.Line = needLine(v.Need)
	switch {
	case v.Need == 0:
	case pr.Lifecycle != profile.LifecycleActive:
		v.Line = "The project is being set up: the setup's contracts gate approves the contract documents."
	case lead != nil:
		v.Main = &journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: lead.ID, Screen: gateScreen(lead, "contracts")}
		if lead.Workflow != approveContracts {
			v.Main.Label = "Open its gate"
		}
		v.Line += fmt.Sprintf(" Run %s (%s) already reviews some of them: approve them there.", lead.ID, workflowTitle(lead.Workflow))
	default:
		label := "Review and approve 1 document"
		if v.Need > 1 {
			label = fmt.Sprintf("Review and approve all %d documents", v.Need)
		}
		v.Main = reviewOf(label, need...)
	}
	if pr.Lifecycle == profile.LifecycleActive && slices.ContainsFunc(v.Documents, func(d contractDoc) bool { return d.Selectable }) {
		v.Review = &contractsPick{Argv: []string{"run", approveContracts}, Param: "documents"}
	}
	a.text("%s", v.Line)
	for _, d := range v.Documents {
		a.text("  %-12s %-12s %s", d.State, d.Role, d.Path)
	}
	if v.Main != nil && v.Main.ID == journeyReview {
		a.text("  next: prodcaptain run %s", approveContracts)
	}
	return v, nil
}

// contractCitations are the open issues of repo whose Contract refs section
// cites each contract document, by path, read from GitHub through gh, every
// page; with why they couldn't be read.
func (a *app) contractCitations(worktree, repo string) (map[string][]citation, string) {
	if repo == "" {
		return nil, "the profile names no GitHub repository (github.repo)"
	}
	path, found := a.ghPath()
	if !found {
		return nil, "gh not found on PATH: install GitHub's CLI to see the issues citing the contract documents"
	}
	ctx, cancel := context.WithTimeout(context.Background(), citationsTimeout)
	defer cancel()
	gh := ghx.Client{Path: path, Dir: worktree}
	endpoint := "repos/" + repo + "/issues?state=open&per_page=100"
	out, err := gh.Read(ctx, "api", "--paginate", "--slurp", endpoint)
	var pages [][]struct {
		Number int       `json:"number"`
		Title  string    `json:"title"`
		Body   *string   `json:"body"`
		URL    string    `json:"html_url"`
		State  string    `json:"state"`
		PR     *struct{} `json:"pull_request"`
	}
	if err == nil {
		err = json.Unmarshal(out, &pages)
	}
	if err != nil {
		return nil, "gh could not read " + endpoint + ": " + err.Error()
	}
	cited := map[string][]citation{}
	for _, page := range pages {
		for _, it := range page {
			if it.PR != nil || it.Body == nil {
				continue
			}
			for _, p := range contract.CitedPaths(*it.Body) {
				cited[p] = append(cited[p], citation{Kind: "issue", Number: it.Number, Title: it.Title, URL: it.URL, State: it.State, IDs: []string{}})
			}
		}
	}
	for p := range cited {
		openFirst(cited[p])
	}
	return cited, ""
}
