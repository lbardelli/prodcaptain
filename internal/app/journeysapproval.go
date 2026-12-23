package app

import (
	"fmt"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// approveJourneys is the workflow that approves the journeys document alone
// from the Journeys screen (J9.7): contract.manifest of that document, then
// the one gate.
const approveJourneys = "approve-journeys"

// journeyMain is the Journeys screen's main action for the document's
// approval, which Go chooses (ADR-017): review, which starts an
// approve-journeys run with Argv; or open_gate, which opens the gate of the
// run RunID already waits at, on Screen (journeys or run).
type journeyMain struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Argv   []string `json:"argv,omitempty"`
	RunID  string   `json:"run_id,omitempty"`
	Screen string   `json:"screen,omitempty"`
}

// The ids of the Journeys screen's main actions.
const (
	journeyReview   = "review"
	journeyOpenGate = "open_gate"
)

// approvalRunFor is the newest of the project's runs already under way to
// approve the document doc, or nil: an approve-journeys run that hasn't ended
// (running, interrupted, stopped or parked, at its gate or before it), which
// always approves the journeys document, or a run of another workflow that
// waits at a contracts gate listing doc. A completed, failed or abandoned
// approve-journeys run approves nothing more.
func approvalRunFor(projectRuns []runs.Info, doc string) *runs.Info {
	for i, r := range projectRuns {
		if r.Workflow == approveJourneys {
			if r.Status != runs.Completed && r.Status != runs.Failed && r.Status != runs.Abandoned {
				return &projectRuns[i]
			}
			continue
		}
		if r.Status != string(model.ParkApproval) {
			continue
		}
		for _, d := range gateParkDocs(r.Park) {
			if p, _ := d["path"].(string); p == doc {
				return &projectRuns[i]
			}
		}
	}
	return nil
}

// offerJourneys says what the document's approval state means and what to
// do about it, with the main action where there is one (J9.6, J9.7):
//   - a review already under way, or a run that waits at a contracts gate
//     listing the document, leads there, and no second approval is offered;
//   - an approved document needs nothing;
//   - during setup, the setup's own gate approves it;
//   - otherwise, Review and approve starts an approve-journeys run.
func offerJourneys(a *journeyApproval, lifecycle string, gate *runs.Info) {
	switch {
	case gate != nil && gate.Workflow == approveJourneys && gate.Status == string(model.ParkApproval):
		a.Line = "Your review of this document waits for you: read what changed, then approve it."
		a.Main = &journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: gate.ID, Screen: "journeys"}
	case gate != nil && gate.Workflow == approveJourneys:
		a.Line = fmt.Sprintf("Your review of this document is already under way: run %s is %s. Open it to continue it there.", gate.ID, gate.Status)
		a.Main = &journeyMain{ID: journeyOpenGate, Label: "Open the review", RunID: gate.ID, Screen: "journeys"}
	case gate != nil:
		screen := "run"
		if gate.Workflow == journeyFlow {
			screen = "journeys"
		}
		a.Line = fmt.Sprintf("Run %s (%s) waits at its contracts gate, which approves this document with the others it lists: approve it there.", gate.ID, workflowTitle(gate.Workflow))
		a.Main = &journeyMain{ID: journeyOpenGate, Label: "Open its gate", RunID: gate.ID, Screen: screen}
	case a.State == approvalApproved:
		a.Line = "Approved: the contracts gate approved this revision, so runs can rely on it. Nothing to do."
	case a.State == approvalUnknown:
		a.Line = "ProdCaptain couldn't tell whether this document is approved: " + a.Problem + ". Fix that, then refresh."
	case lifecycle != profile.LifecycleActive:
		a.Line = "The project is being set up: the setup's contracts gate approves this document with the other contract documents."
	case a.State == approvalChanged:
		a.Line = "Changed since you approved it: a run whose issue cites it stops at its contract check until you approve this revision."
		a.Main = &journeyMain{ID: journeyReview, Label: "Review and approve", Argv: []string{"run", approveJourneys}}
	default:
		a.Line = "Not approved: no contracts gate has approved this document, so a run whose issue cites it stops at its contract check. Review it, then approve it."
		a.Main = &journeyMain{ID: journeyReview, Label: "Review and approve", Argv: []string{"run", approveJourneys}}
	}
}

// refuseApproveJourneys refuses `prodcaptain run approve-journeys` in the cases
// the Journeys screen doesn't offer it, each with the next action (J9.7):
// a profile with no journeys document, a document a run already approves
// (approvalRunFor, among the runs Home lists, whatever the lifecycle), a
// project being set up, and a document approved at its current revision,
// or whose approval can't be read. replaces is the run a
// rerun replaces, which the rerun abandons, so it doesn't count as a review
// under way; "" for a new run.
func (a *app) refuseApproveJourneys(home string, p *profile.Profile, replaces string) error {
	pr, err := p.Project()
	if err != nil {
		return profileError(err)
	}
	doc, ok := pr.Doc("user_journey")
	if !ok {
		return &Error{Kind: KindInvalidInput, Message: "approve-journeys did not start: the profile names no user_journey document",
			Next: `add {"role": "user_journey", "path": "docs/journeys.md"} to the profile's context.docs`}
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
	if gate := approvalRunFor(mine, doc.Path); gate != nil {
		msg := fmt.Sprintf("approve-journeys did not start: run %s already waits at a contracts gate that lists %s", gate.ID, doc.Path)
		if gate.Workflow == approveJourneys && gate.Status != string(model.ParkApproval) {
			msg = fmt.Sprintf("approve-journeys did not start: run %s, which approves %s, is %s", gate.ID, doc.Path, gate.Status)
		}
		return &Error{Kind: KindInvalidInput, Message: msg, Next: "prodcaptain status " + gate.ID}
	}
	if pr.Lifecycle != profile.LifecycleActive {
		return &Error{Kind: KindInvalidInput, Message: "approve-journeys did not start: the project is being set up, and the setup's contracts gate approves " + doc.Path,
			Next: "approve it at the setup run's contracts gate"}
	}
	switch appr := a.journeyApprovalOf(home, p, doc.Path); appr.State {
	case approvalApproved:
		return &Error{Kind: KindInvalidInput, Message: "approve-journeys did not start: " + doc.Path + " is already approved at its current revision",
			Next: "nothing to approve until it changes"}
	case approvalUnknown:
		return &Error{Kind: KindInvalidInput, Message: "approve-journeys did not start: whether " + doc.Path + " is approved can't be told: " + appr.Problem,
			Next: "fix what it reports, then prodcaptain run " + approveJourneys}
	}
	return nil
}
