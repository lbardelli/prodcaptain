package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// approveContracts is the workflow that approves chosen contract documents
// outside a design or setup run (J9.7, J11): contract.manifest of those
// documents, the one gate, then contract.continue for a blocked run.
const approveContracts = contract.ApproveWorkflow

// journeyMain is a document's approval action, which Go chooses (ADR-017):
// review, which starts an approve-contracts run with Argv and Params; or
// open_gate, which opens the gate of the run RunID already waits at, on
// Screen (journeys, contracts or run).
type journeyMain struct {
	ID     string            `json:"id"`
	Label  string            `json:"label"`
	Argv   []string          `json:"argv,omitempty"`
	Params map[string]string `json:"params,omitempty"`
	RunID  string            `json:"run_id,omitempty"`
	Screen string            `json:"screen,omitempty"`
	// Workflow is the workflow journeySetup opens on Start a run, prefilled
	// with Params; Project and Worktree name the project it opens in, when it
	// isn't this one, and Why says why (#182).
	Workflow string `json:"workflow,omitempty"`
	Project  string `json:"project,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Why      string `json:"why,omitempty"`
}

// The ids of the approval actions, and of the contract setup (#182).
const (
	journeyReview   = "review"
	journeyOpenGate = "open_gate"
	journeySetup    = "setup"
)

// reviewOf is the action that reviews and approves docs: an
// approve-contracts run with documents=<docs>.
func reviewOf(label string, docs ...string) *journeyMain {
	return &journeyMain{ID: journeyReview, Label: label, Argv: []string{"run", approveContracts}, Params: map[string]string{"documents": strings.Join(docs, ",")}}
}

// gateScreen is the screen where run r's contracts gate shows: an
// approve-contracts run's on the screen it serves, a journey builder's on
// Journeys, and any other on its Run screen.
func gateScreen(r *runs.Info, from string) string {
	switch {
	case r.Workflow == approveContracts:
		return from
	case r.Workflow == journeyFlow:
		return "journeys"
	}
	return "run"
}

// offerApproval says what the approval state of the document doc means and
// what to do about it, with the main action where there is one (J9.6, J9.7,
// J11.1, J11.2), as shown on screen (journeys or contracts):
//   - a review already under way, or a run that waits at a contracts gate
//     listing the document, leads there, and no second approval is offered;
//   - an approved document needs nothing;
//   - during setup, the setup's own gate approves it;
//   - otherwise, Review and approve starts an approve-contracts run.
func offerApproval(a *journeyApproval, lifecycle string, gate *runs.Info, doc, screen string) {
	switch {
	case gate != nil && gate.Workflow == approveContracts && gate.Status == string(model.ParkApproval):
		a.Line = "Your review of this document waits for you: read what changed, then approve it."
		a.Main = &journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: gate.ID, Screen: screen}
	case gate != nil && gate.Workflow == approveContracts:
		a.Line = fmt.Sprintf("Your review of this document is already under way: run %s is %s. Open it to continue it there.", gate.ID, gate.Status)
		a.Main = &journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: gate.ID, Screen: screen}
	case gate != nil:
		a.Line = fmt.Sprintf("Run %s (%s) waits at its contracts gate, which approves this document with the others it lists: approve it there.", gate.ID, workflowTitle(gate.Workflow))
		a.Main = &journeyMain{ID: journeyOpenGate, Label: "Open its gate", RunID: gate.ID, Screen: gateScreen(gate, screen)}
	case a.State == approvalApproved:
		a.Line = "Approved: the contracts gate approved this revision, so runs can rely on it. Nothing to do."
	case a.State == approvalUnknown:
		a.Line = "ProdCaptain couldn't tell whether this document is approved: " + a.Problem + ". Fix that, then refresh."
	case lifecycle != profile.LifecycleActive:
		a.Line = "The project is being set up: the setup's contracts gate approves this document with the other contract documents."
	case a.State == approvalChanged:
		a.Line = "Changed since you approved it: a run whose issue gives it in its Contract refs, with its sha256, stops at its contract check until you approve this revision."
		a.Main = reviewOf("Review and approve", doc)
	default:
		a.Line = "Not approved: no contracts gate has approved this document, so a run whose issue gives it in its Contract refs, with its sha256, stops at its contract check. Review it, then approve it."
		a.Main = reviewOf("Review and approve", doc)
	}
}

// offerJourneys is offerApproval for the journeys document doc, on the
// Journeys screen (J9.7).
func offerJourneys(a *journeyApproval, lifecycle string, gate *runs.Info, doc string) {
	offerApproval(a, lifecycle, gate, doc, "journeys")
}

// leadOf is the run that already approves one of docs, the documents the run
// info is blocked on, among the runs of its project: its gate leads there,
// in place of a second approval (J11.2, J11.3). nil when there is none.
func leadOf(info runs.Info, docs []string, all []runs.Info) *runs.Info {
	if len(docs) == 0 {
		return nil
	}
	var mine []runs.Info
	for _, r := range all {
		if r.Project == info.Project && r.ID != info.ID {
			mine = append(mine, r)
		}
	}
	for _, d := range docs {
		if lead := contract.ApprovalRunFor(mine, d); lead != nil {
			return lead
		}
	}
	return nil
}

// refusePR refuses `prodcaptain run approve-contracts pr=<number>`, Approve
// and merge (J3b.7), unless a milestone run of the project records that pull
// request as waiting for approval, whether that run still works or has
// ended, and that is still open on GitHub, not merged by Approve and merge
// or by hand, nor closed; with documents= or for=; in a project being set
// up, or whose contracts another project holds; and while another run
// approves that pull request, other than replaces, the run a rerun
// replaces. It sets ready_head, the head the issue's readiness approved,
// which the gate compares the pull request's head with.
func (a *app) refusePR(refuse func(next, format string, args ...any) error, all []runs.Info, p *profile.Profile, pr profile.Project, number string, other bool, params map[string]string, replaces string) error {
	n, err := strconv.Atoi(number)
	switch {
	case err != nil || n <= 0:
		return refuse("give pr=<number>", "pr=%q is not a pull request's number", params["pr"])
	case other:
		return refuse("give pr=<number> alone", "pr= chooses the documents to approve: those the pull request changes")
	case pr.Lifecycle != profile.LifecycleActive:
		return refuse("finish the project's setup first", "the project is being set up")
	case pr.ContractsProject != "":
		return refuse("approve them in project "+pr.ContractsProject, "the contract documents of %s are those of project %s", p.ID, pr.ContractsProject)
	}
	item, _, ok, err := milestone.WaitsFor(all, p.ID, n)
	if err != nil {
		return refuse("prodcaptain runs", "%v", err)
	}
	if !ok {
		return refuse("review and merge pull request #"+number+" on GitHub", "no milestone run of %s waits for the approval of pull request #%d's contract changes", p.ID, n)
	}
	for _, r := range all {
		if r.Workflow == approveContracts && r.Project == p.ID && r.ID != replaces && strings.TrimPrefix(strings.TrimSpace(r.Params["pr"]), "#") == number && !slices.Contains([]string{runs.Completed, runs.Failed, runs.Abandoned}, r.Status) {
			return refuse("prodcaptain status "+r.ID, "run %s already approves pull request #%d's contract changes", r.ID, n)
		}
	}
	repo, _, err := p.GitHub()
	if err != nil {
		return profileError(err)
	}
	gh := ghx.Client{Path: ghx.Executable(a.env.getenv), Dir: p.Worktree}
	out, err := gh.Read(context.Background(), "pr", "view", strconv.Itoa(n), "--repo", repo, "--json", "state", "--jq", ".state")
	if err != nil {
		return refuse("check gh's sign-in and the network, then run it again", "whether pull request #%d is still open can't be read: %v", n, err)
	}
	if state := strings.TrimSpace(string(out)); !strings.EqualFold(state, "open") {
		return refuse("nothing to approve: its issue no longer waits", "pull request #%d is %s, not open", n, strings.ToLower(state))
	}
	params["pr"], params["ready_head"] = strconv.Itoa(n), item.Head
	return nil
}

// refuseApproveContracts refuses `prodcaptain run approve-contracts` in the
// cases the app doesn't offer it, each with the next action (J9.7, J11): a
// project being set up; both documents= and for=; a document that isn't one
// of the project's contract documents; for= a run that is neither this
// project's nor one of a project whose contracts it holds (#182), or isn't
// blocked on approvals; a document a run already approves
// (contract.ApprovalRunFor, among the runs Home lists, whatever the lifecycle); and
// documents approved at their current revision, or whose approval can't be
// read. replaces is the run a rerun replaces, which the rerun abandons, so it
// doesn't count as a review under way; "" for a new run.
func (a *app) refuseApproveContracts(home string, p *profile.Profile, params map[string]string, replaces string) error {
	pr, err := p.Project()
	if err != nil {
		return profileError(err)
	}
	refuse := func(next, format string, args ...any) error {
		return &Error{Kind: KindInvalidInput, Message: approveContracts + " did not start: " + fmt.Sprintf(format, args...), Next: next}
	}
	all, err := runs.List(home)
	if err != nil {
		return err
	}
	// The runs Home lists, setup runs by the project's checkout: so a setup
	// run waiting at its gate is found whatever id it names.
	var mine []runs.Info
	for _, r := range checkoutRuns(all, p, p.Worktree) {
		if r.ID != replaces {
			mine = append(mine, r)
		}
	}
	given, blocked := strings.TrimSpace(params["documents"]), strings.TrimSpace(params["for"])
	if number := strings.TrimPrefix(strings.TrimSpace(params["pr"]), "#"); number != "" {
		return a.refusePR(refuse, all, p, pr, number, given != "" || blocked != "", params, replaces)
	}
	if strings.TrimSpace(params["ready_head"]) != "" {
		return refuse("give pr=<number>, the pull request whose contract changes a milestone run waits on", "ready_head= goes only with pr=, and ProdCaptain sets it")
	}
	src, docs, err := a.contractSource(home, p, pr)
	if err != nil {
		return refuse("correct context.contracts_project in "+p.Path, "%v", err)
	}
	if src.Linked() {
		// Only a run of the project that holds them approves them (#182).
		return refuse("open project "+src.ID()+" at "+src.Worktree()+" and run `prodcaptain run "+approveContracts+"` there",
			"the contract documents of %s are those of project %s", p.ID, src.ID())
	}
	state := func(path string) (contract.Doc, bool) {
		i := slices.IndexFunc(docs, func(d contract.Doc) bool { return d.Path == path })
		if i < 0 {
			return contract.Doc{}, false
		}
		return docs[i], true
	}
	var chosen []string
	switch {
	case given != "" && blocked != "":
		return refuse("give documents=<path>,… or for=<run>", "documents= and for= each choose the documents to approve")
	case given != "":
		for _, d := range strings.Split(given, ",") {
			if d = strings.TrimSpace(d); d == "" || slices.Contains(chosen, d) {
				continue
			}
			if _, ok := state(d); !ok {
				return refuse("choose among the documents `prodcaptain contracts` lists", "%s is not one of the project's contract documents", d)
			}
			chosen = append(chosen, d)
		}
	case blocked != "":
		// A run of this project, or of one whose contracts it holds (#182).
		var r runs.Info
		if i := slices.IndexFunc(mine, func(r runs.Info) bool { return r.ID == blocked }); i >= 0 {
			r = mine[i]
		} else if i := slices.IndexFunc(all, func(r runs.Info) bool { return r.ID == blocked && r.Project != p.ID }); i >= 0 {
			r = all[i]
		} else {
			return refuse("prodcaptain runs", "run %s is not a run of this project", blocked)
		}
		recorded, err := contract.BlockedOn(home, p.ID, r)
		if err != nil {
			return refuse("prodcaptain runs", "%v", err)
		}
		if r.Status != string(model.ParkBlocked) || len(recorded) == 0 {
			return refuse("prodcaptain status "+blocked, "run %s is %s, not blocked on contract approvals", blocked, r.Status)
		}
		// Only the ones that still need it: one approved since, at another
		// gate, is neither approved again nor looked for in other gates.
		chosen = contract.Pending(recorded, docs)
		if len(chosen) == 0 {
			return refuse("prodcaptain resume "+blocked, "none of the contract documents run %s is blocked on needs approval any more: each is approved, gone, or no longer a contract document", blocked)
		}
	default:
		for _, d := range docs {
			if d.NeedsApproval() {
				chosen = append(chosen, d.Path)
			}
		}
		if len(chosen) == 0 {
			return refuse("nothing to approve until a contract document changes", "every contract document is approved at its current revision")
		}
	}
	for _, d := range chosen {
		if gate := contract.ApprovalRunFor(mine, d); gate != nil {
			msg := "run %s already waits at a contracts gate that lists %s"
			if gate.Workflow == approveContracts && gate.Status != string(model.ParkApproval) {
				msg = "run %s, which approves %s, is " + gate.Status
			}
			return refuse("prodcaptain status "+gate.ID, msg, gate.ID, d)
		}
	}
	if pr.Lifecycle != profile.LifecycleActive {
		return refuse("approve them at the setup run's contracts gate", "the project is being set up, and the setup's contracts gate approves %s", strings.Join(chosen, ", "))
	}
	var need []string
	for _, path := range chosen {
		d, ok := state(path)
		switch {
		case !ok:
			return refuse("choose among the documents `prodcaptain contracts` lists", "%s is not one of the project's contract documents", path)
		case d.State == contract.StateUnknown:
			return refuse("fix what it reports, then prodcaptain run "+approveContracts, "whether %s is approved can't be told: %s", path, d.Problem)
		case d.NeedsApproval():
			need = append(need, path)
		}
	}
	if len(need) == 0 {
		next := "nothing to approve until it changes"
		if blocked != "" {
			next = "prodcaptain resume " + blocked
		}
		return refuse(next, "%s already approved at the current revision", strings.Join(chosen, ", ")+map[bool]string{true: " is", false: " are"}[len(chosen) == 1])
	}
	return nil
}
