package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/ghx"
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
//
// A project whose profile links the project that holds its contracts lists
// that project's documents, with Source naming it, and its actions open
// there (#182). With no contract role mapped, Mapped is false, and Main sets
// the contracts up.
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
	// Mapped is false when no contract role is mapped; Source is the project
	// that holds the documents, when it isn't this one; Problem, why the
	// link to it can't be followed.
	Mapped  bool         `json:"mapped"`
	Source  *homeProject `json:"source,omitempty"`
	Problem string       `json:"problem,omitempty"`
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
// Project is the id of the project that holds it, and Worktree its checkout
// when it isn't this project's (#182).
type contractDoc struct {
	contract.Doc
	Approval   journeyApproval `json:"approval"`
	CitedBy    []citation      `json:"cited_by"`
	Selectable bool            `json:"selectable"`
	Open       bool            `json:"open"`
	Project    string          `json:"project"`
	Worktree   string          `json:"worktree,omitempty"`
}

// homeContracts is Home's and the navigation's count of the contract
// documents that need approval (J11.1): not the operator's turn, so it is
// never amber. With no contract role mapped, Mapped is false and Main sets
// the contracts up (#182).
type homeContracts struct {
	Need   int          `json:"need"`
	Line   string       `json:"line"`
	Mapped bool         `json:"mapped"`
	Main   *journeyMain `json:"main,omitempty"`
}

// contractSource is where the project's contract documents are (#182), and
// the documents with their approval states, from the approvals of the
// project that holds them.
func (a *app) contractSource(home string, p *profile.Profile, pr profile.Project) (contract.Source, []contract.Doc, error) {
	src, err := contract.SourceOf(home, p, pr)
	if err != nil {
		return contract.Source{}, nil, err
	}
	return src, src.Documents(context.Background(), home, append(os.Environ(), "LC_ALL=C"), a.env.content), nil
}

// contractDocs are the project's contract documents with their approval
// states (contractSource); none when the link to the project that holds them
// can't be followed.
func (a *app) contractDocs(home string, p *profile.Profile, pr profile.Project) []contract.Doc {
	_, docs, _ := a.contractSource(home, p, pr)
	return docs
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

// unmappedLine is what Home and the Contracts screen say when no contract
// role is mapped (#182): never that every document is approved.
func unmappedLine(src contract.Source) string {
	where := "The profile maps no contract documents"
	if src.Linked() {
		where = "Project " + src.ID() + ", which holds this project's contracts, maps no contract documents"
	}
	return where + ", so there is nothing to approve and no feature can be planned on them yet. Set them up: create them, map the documents the project has, or link the project that holds them."
}

// setupMain is the main action that sets the contracts up (#182): Start a run
// of the setup's workflow, in the project that holds the contracts.
func setupMain(s *contract.SetupAction) *journeyMain {
	if s == nil {
		return nil
	}
	m := &journeyMain{ID: journeySetup, Label: s.Label, Workflow: s.Workflow, Params: s.Values, Why: s.Why}
	if s.Linked {
		m.Project, m.Worktree = s.Project, s.Worktree
		m.Label += " in " + s.Project
	}
	return m
}

// homeContractsOf is Home's count for the project p.
func (a *app) homeContractsOf(home string, p *profile.Profile) *homeContracts {
	pr, err := p.Project()
	if err != nil {
		return nil
	}
	src, docs, err := a.contractSource(home, p, pr)
	if err != nil {
		return &homeContracts{Line: sentence(err.Error())}
	}
	if !src.Mapped() {
		return &homeContracts{Line: unmappedLine(src), Main: setupMain(contract.Setup(src, docs))}
	}
	n := 0
	for _, d := range docs {
		if d.NeedsApproval() {
			n++
		}
	}
	c := &homeContracts{Need: n, Line: needLine(n), Mapped: true}
	if src.Linked() {
		c.Line += " The contracts are those of project " + src.ID() + "."
		if n > 0 {
			c.Main = setupMain(contract.Setup(src, docs))
		}
	}
	return c
}

// contractsCommand runs `prodcaptain contracts`, for the checkout's project.
// With --for=<run>, a blocked run of a project whose contracts these are, its
// main action is the review that continues that run while the run waits for
// any of them (J11.3): the screen that run's Review and approve in this
// project opens.
func (a *app) contractsCommand(args []string) (any, error) {
	forRun := ""
	for _, s := range args {
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "--for=") && len(s) > len("--for=") && forRun == "":
			forRun = strings.TrimPrefix(s, "--for=")
		default:
			return nil, errf(KindInvalidInput, "contracts takes only --for=<run>, a run waiting for these contracts")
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
	v := contractsView{Project: homeProject{ID: p.ID, Worktree: p.Worktree, Repo: repo, BaseBranch: base}, Lifecycle: pr.Lifecycle, Documents: []contractDoc{}}
	src, docs, err := a.contractSource(home, p, pr)
	if err != nil {
		v.Problem = err.Error()
		v.Line = "The contracts can't be read: " + sentence(err.Error())
		a.text("%s", v.Line)
		return v, nil
	}
	v.Mapped = src.Mapped()
	if src.Linked() {
		hrepo, hbase, _ := src.Holder.Profile.GitHub()
		v.Source = &homeProject{ID: src.ID(), Worktree: src.Worktree(), Repo: hrepo, BaseBranch: hbase}
	}
	if !v.Mapped {
		v.Line = unmappedLine(src)
		v.Main = setupMain(contract.Setup(src, docs))
		a.text("%s", v.Line)
		a.text("  next: %s", contract.Setup(src, docs).Command())
		return v, nil
	}
	// The runs that approve the documents are those of the project that holds
	// them.
	projectRuns := checkoutRuns(all, src.Holder.Profile, src.Worktree())
	cited, problem := a.contractCitations(p.Worktree, repo)
	v.CitationsProblem = problem
	var need []string
	var lead *runs.Info
	for _, d := range docs {
		c := contractDoc{Doc: d, CitedBy: cited[d.Path], Open: d.SHA256 != "", Project: src.ID()}
		if src.Linked() {
			c.Worktree = src.Worktree()
		}
		if c.CitedBy == nil {
			c.CitedBy = []citation{}
		}
		c.Approval = journeyApproval{State: d.State, SHA256: d.SHA256, Problem: d.Problem}
		gate := contract.ApprovalRunFor(projectRuns, d.Path)
		offerApproval(&c.Approval, src.Project().Lifecycle, gate, d.Path, "contracts")
		if src.Linked() && c.Approval.Main != nil {
			c.Approval.Main = linkedReview(src, d.Path, gate)
		}
		if d.NeedsApproval() {
			need = append(need, d.Path)
			c.Selectable = gate == nil && pr.Lifecycle == profile.LifecycleActive && !src.Linked()
			if gate != nil && lead == nil {
				lead = gate
			}
		}
		v.Documents = append(v.Documents, c)
	}
	v.Need = len(need)
	v.Line = needLine(v.Need)
	waiting := linkedWaiting(home, p.ID, all, docs)
	named, namedDocs := waitingRun(home, p.ID, all, docs, forRun)
	switch {
	case v.Need == 0:
	case src.Linked():
		v.Line += " They are those of project " + src.ID() + ": approve them there."
		v.Main = setupMain(contract.Setup(src, docs))
	case pr.Lifecycle != profile.LifecycleActive:
		v.Line = "The project is being set up: the setup's contracts gate approves the contract documents."
	case named != nil:
		// The run whose Review and approve in this project opened this
		// screen comes first, whatever else waits or is under review.
		there := append(slices.Clone(projectRuns), *named)
		var gate *runs.Info
		for _, d := range namedDocs {
			if gate = contract.ApprovalRunFor(there, d); gate != nil {
				break
			}
		}
		switch {
		case gate == nil:
			v.Main = reviewFor(named, len(namedDocs))
			v.Line += fmt.Sprintf(" Run %s (%s) of project %s waits for %d of them: their review continues it.", named.ID, workflowTitle(named.Workflow), named.Project, len(namedDocs))
		case continuesRun(*named, gate):
			v.Main = &journeyMain{ID: journeyOpenGate, Label: "Open its review", RunID: gate.ID, Screen: gateScreen(gate, "contracts")}
			v.Line += fmt.Sprintf(" Run %s of project %s waits for %d of them: run %s reviews them for it, and approving them there continues it.", named.ID, named.Project, len(namedDocs), gate.ID)
		default:
			v.Main = &journeyMain{ID: journeyOpenGate, Label: "Open its review", RunID: gate.ID, Screen: gateScreen(gate, "contracts")}
			if gate.Workflow != approveContracts {
				v.Main.Label = "Open its gate"
			}
			v.Line += fmt.Sprintf(" Run %s of project %s waits for %d of them: run %s (%s) already reviews them, so approve them there, then resume run %s.", named.ID, named.Project, len(namedDocs), gate.ID, workflowTitle(gate.Workflow), named.ID)
		}
	case lead != nil:
		v.Main = &journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: lead.ID, Screen: gateScreen(lead, "contracts")}
		if lead.Workflow != approveContracts {
			v.Main.Label = "Open its gate"
		}
		v.Line += fmt.Sprintf(" Run %s (%s) already reviews some of them: approve them there.", lead.ID, workflowTitle(lead.Workflow))
	case waiting != nil:
		// A run of a project whose contracts these are waits for some of
		// them (#182): its review continues it (J11.3).
		r := waiting
		waits := len(waitsFor(home, p.ID, *r, docs))
		v.Main = reviewFor(r, waits)
		v.Line += fmt.Sprintf(" Run %s (%s) of project %s waits for %d of them: their review continues it.", r.ID, workflowTitle(r.Workflow), r.Project, waits)
	default:
		label := "Review and approve 1 document"
		if v.Need > 1 {
			label = fmt.Sprintf("Review and approve all %d documents", v.Need)
		}
		v.Main = reviewOf(label, need...)
	}
	if src.Linked() && v.Need == 0 {
		v.Line += " They are those of project " + src.ID() + "."
	}
	if pr.Lifecycle == profile.LifecycleActive && slices.ContainsFunc(v.Documents, func(d contractDoc) bool { return d.Selectable }) {
		v.Review = &contractsPick{Argv: []string{"run", approveContracts}, Param: "documents"}
	}
	a.text("%s", v.Line)
	for _, d := range v.Documents {
		a.text("  %-12s %-12s %s", d.State, d.Role, d.Path)
	}
	switch {
	case v.Main != nil && v.Main.ID == journeyReview && v.Main.Params["for"] != "":
		a.text("  next: %s", contract.ApproveCommand(v.Main.Params["for"]))
	case v.Main != nil && v.Main.ID == journeyReview:
		a.text("  next: prodcaptain run %s", approveContracts)
	case v.Main != nil && v.Main.ID == journeySetup:
		a.text("  next: %s", contract.Setup(src, docs).Command())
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

// linkedReview is the action that reviews the document doc of a linked
// project's contracts, which is a run of the project that holds them (#182):
// Open its review when gate, a run there, already approves it, else Review
// and approve it there. Never an approve-contracts run of this project.
func linkedReview(src contract.Source, doc string, gate *runs.Info) *journeyMain {
	if gate != nil {
		return setupMain(&contract.SetupAction{Label: "Open its review", Workflow: contract.ApproveWorkflow,
			Values: map[string]string{}, Project: src.ID(), Worktree: src.Worktree(), Linked: true})
	}
	return setupMain(&contract.SetupAction{Label: "Review and approve", Workflow: contract.ApproveWorkflow,
		Values: map[string]string{"documents": doc}, Project: src.ID(), Worktree: src.Worktree(), Linked: true})
}

// linkedWaiting is the newest run of a project whose contracts the project
// holder holds that is blocked on documents of docs, holder's contracts,
// that still need approval (#182), or nil.
func linkedWaiting(home, holder string, all []runs.Info, docs []contract.Doc) *runs.Info {
	for i, r := range all {
		if len(waitsFor(home, holder, r, docs)) > 0 {
			return &all[i]
		}
	}
	return nil
}

// waitingRun is the run id of all, with the documents of holder it waits
// for, when it is a blocked run of a project whose contracts holder holds
// and some of them still need approval; nil otherwise, as for no id.
func waitingRun(home, holder string, all []runs.Info, docs []contract.Doc, id string) (*runs.Info, []string) {
	if id == "" {
		return nil, nil
	}
	i := slices.IndexFunc(all, func(r runs.Info) bool { return r.ID == id })
	if i < 0 {
		return nil, nil
	}
	if waits := waitsFor(home, holder, all[i], docs); len(waits) > 0 {
		return &all[i], waits
	}
	return nil, nil
}

// waitsFor are the documents of holder, among docs, that still need approval
// and that run r, of a project whose contracts holder holds, is blocked on.
func waitsFor(home, holder string, r runs.Info, docs []contract.Doc) []string {
	if r.Project == holder || r.Status != string(model.ParkBlocked) || len(contract.Linked(r.Park)) == 0 {
		return nil
	}
	blocked, err := contract.BlockedOn(home, holder, r)
	if err != nil {
		return nil
	}
	return contract.Pending(blocked, docs)
}

// reviewFor is the main action that reviews the n documents run r waits for,
// for r, so that their approval continues it (J11.3).
func reviewFor(r *runs.Info, n int) *journeyMain {
	label := "Review and approve 1 document"
	if n > 1 {
		label = fmt.Sprintf("Review and approve %d documents", n)
	}
	return &journeyMain{ID: journeyReview, Label: label + " for run " + r.ID, Argv: []string{"run", approveContracts}, Params: map[string]string{"for": r.ID}}
}
