package app

import (
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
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
}

// The ids of the approval actions.
const (
	journeyReview   = "review"
	journeyOpenGate = "open_gate"
)

// reviewOf is the action that reviews and approves docs: an
// approve-contracts run with documents=<docs>.
func reviewOf(label string, docs ...string) *journeyMain {
	return &journeyMain{ID: journeyReview, Label: label, Argv: []string{"run", approveContracts}, Params: map[string]string{"documents": strings.Join(docs, ",")}}
}

// ended tells whether a run has ended: it approves nothing more.
func ended(r runs.Info) bool {
	return r.Status == runs.Completed || r.Status == runs.Failed || r.Status == runs.Abandoned
}

// approves tells whether the approve-contracts run r, not yet at its gate,
// approves doc: the documents its params name; for a blocked run, the ones
// that run is blocked on; with neither, every document that needs it.
func approves(r runs.Info, projectRuns []runs.Info, doc string) bool {
	switch docs, blocked := r.Params["documents"], r.Params["for"]; {
	case docs != "":
		for _, d := range strings.Split(docs, ",") {
			if strings.TrimSpace(d) == doc {
				return true
			}
		}
		return false
	case blocked != "":
		i := slices.IndexFunc(projectRuns, func(x runs.Info) bool { return x.ID == blocked })
		return i >= 0 && slices.Contains(contract.Approvable(projectRuns[i].Park), doc)
	}
	return true
}

// approvalRunFor is the newest of the project's runs already under way to
// approve the document doc, or nil: an approve-contracts run that hasn't
// ended (running, interrupted, stopped or parked, at its gate or before it)
// and approves doc, or a run of another workflow that waits at a contracts
// gate listing doc. A completed, failed or abandoned approve-contracts run
// approves nothing more.
func approvalRunFor(projectRuns []runs.Info, doc string) *runs.Info {
	for i, r := range projectRuns {
		if r.Workflow == approveContracts && ended(r) {
			continue
		}
		if r.Status == string(model.ParkApproval) {
			for _, d := range gateParkDocs(r.Park) {
				if p, _ := d["path"].(string); p == doc {
					return &projectRuns[i]
				}
			}
			continue
		}
		if r.Workflow == approveContracts && approves(r, projectRuns, doc) {
			return &projectRuns[i]
		}
	}
	return nil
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
		a.Line = "Changed since you approved it: a run whose issue cites it stops at its contract check until you approve this revision."
		a.Main = reviewOf("Review and approve", doc)
	default:
		a.Line = "Not approved: no contracts gate has approved this document, so a run whose issue cites it stops at its contract check. Review it, then approve it."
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
		if lead := approvalRunFor(mine, d); lead != nil {
			return lead
		}
	}
	return nil
}

// refuseApproveContracts refuses `prodcaptain run approve-contracts` in the
// cases the app doesn't offer it, each with the next action (J9.7, J11): a
// project being set up; both documents= and for=; a document that isn't one
// of the project's contract documents; for= a run that isn't this project's
// or isn't blocked on approvals; a document a run already approves
// (approvalRunFor, among the runs Home lists, whatever the lifecycle); and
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
	docs := a.contractDocs(home, p, pr)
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
		i := slices.IndexFunc(mine, func(r runs.Info) bool { return r.ID == blocked })
		if i < 0 {
			return refuse("prodcaptain runs", "run %s is not a run of this project", blocked)
		}
		r := mine[i]
		chosen = contract.Approvable(r.Park)
		if r.Status != string(model.ParkBlocked) || len(chosen) == 0 {
			return refuse("prodcaptain status "+blocked, "run %s is %s, not blocked on contract approvals", blocked, r.Status)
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
		if gate := approvalRunFor(mine, d); gate != nil {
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
