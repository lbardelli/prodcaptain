package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/inception"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// A run's output beyond its summary (#190): what it published on GitHub,
// and the contract documents it approved. The Output tab and `prodcaptain
// status` show the same, and a completed run offers Open output only when it
// has some.

// approvedDoc is a contract document a run approved at its contracts gate.
type approvedDoc struct {
	Path    string `json:"path"`
	Role    string `json:"role"`
	Changed bool   `json:"changed"`
}

// runOutput is what a run's folder records of its output besides its
// summary, read from the files it already has: its publication, and the
// documents it approved.
type runOutput struct {
	publication *publish.Result
	approved    []approvedDoc
	// continued is what an approve-contracts run's contract.continue did for
	// the blocked run it named (J11.3), when it recorded it.
	continued *contract.Continued
	// milestone is what a milestone run did with each issue, and its report
	// on them (J3b).
	milestone *milestoneOutput
}

// milestoneOutput is a milestone run's output (J3b): each issue it picked,
// what became of it, with its reason and next action; each other open issue
// that waits, with why (#203); what it warns of; and its report on the
// milestone's open issues, before the first started (J3b.5).
type milestoneOutput struct {
	Milestone milestone.Milestone `json:"milestone"`
	Issues    []milestone.Item    `json:"issues"`
	Waiting   []milestone.Waiting `json:"waiting"`
	Warnings  []string            `json:"warnings"`
	Report    *milestone.Report   `json:"report,omitempty"`
	// Round is the round that approves the contract changes the issues
	// need, before the first one starts (J3b.8), once the run decided it.
	Round *roundOutput `json:"round,omitempty"`
	// QuotaWait is the run's wait for its account's usage limit to reset,
	// while it waits (J3b.3, #218).
	QuotaWait *quotaWait `json:"quota_wait,omitempty"`
	// RC is the milestone's release-candidate branch, with its compare link,
	// which the run delivered to (J3b.9, J3b.10); absent for a run recorded
	// before it, which delivered to the base branch.
	RC *milestone.RC `json:"rc,omitempty"`
	// Promotion is the branch's promotion to the base branch, once a
	// promote-milestone run opened its pull request: its state, and once
	// merged, the issues it closed, left open or left out (J3b.11).
	Promotion *milestone.Promotion `json:"promotion,omitempty"`
}

// roundOutput is a milestone run's round (J3b.8): whether it has one, and
// why not; its issues; once approved, the documents it changed, each with
// its parts to be filled in later; its pull request and whether it is
// merged; and each issue whose contract changes are merged, and that the run
// didn't deliver, so the contracts describe something that isn't built.
type roundOutput struct {
	Needed bool                   `json:"needed"`
	Why    string                 `json:"why,omitempty"`
	Issues []milestone.RoundIssue `json:"issues"`
	// NoChange are the issues that need no contract change, and ByHand each
	// install or proof by hand an issue needs first, with the operator's
	// answer, once the designer listed them (#288).
	NoChange    []int                  `json:"no_change,omitempty"`
	ByHand      []milestone.ByHand     `json:"by_hand,omitempty"`
	Approved    bool                   `json:"approved"`
	Docs        []roundDoc             `json:"docs"`
	PR          *milestone.PR          `json:"pr,omitempty"`
	Merged      bool                   `json:"merged"`
	Undelivered []milestone.RoundIssue `json:"undelivered"`
}

// roundDoc is a contract document the round changed, with the IDs of its
// parts to be filled in later.
type roundDoc struct {
	Path  string   `json:"path"`
	Later []string `json:"later"`
}

// roundOf is the milestone run's round, with its ledger led; nil before the
// run decided it.
func roundOf(info runs.Info, led milestone.Ledger) *roundOutput {
	r, ok, err := milestone.ReadRound(info.Dir)
	if err != nil || !ok {
		return nil
	}
	ended := info.Status == runs.Completed || info.Status == runs.Failed || info.Status == runs.Abandoned
	o := &roundOutput{Needed: r.Needed, Why: r.Why, Issues: r.Issues, NoChange: r.NoChange, ByHand: r.ByHand, Approved: r.Approved, Docs: []roundDoc{}, PR: r.PR,
		Merged: r.Merged(), Undelivered: milestone.Undelivered(led, r, ended)}
	if o.Issues == nil {
		o.Issues = []milestone.RoundIssue{}
	}
	if o.Undelivered == nil {
		o.Undelivered = []milestone.RoundIssue{}
	}
	for _, d := range r.Docs {
		later := d.Later
		if later == nil {
			later = []string{}
		}
		o.Docs = append(o.Docs, roundDoc{Path: d.Path, Later: later})
	}
	return o
}

// undeliveredLine is what the run says of the issues whose contract changes
// the round merged, and that it didn't deliver (J3b.8); "" when there are
// none.
func undeliveredLine(r *roundOutput) string {
	if r == nil || len(r.Undelivered) == 0 {
		return ""
	}
	issues := make([]string, len(r.Undelivered))
	for i, u := range r.Undelivered {
		issues[i] = "#" + strconv.Itoa(u.Issue)
	}
	was := "were"
	if len(issues) == 1 {
		was = "was"
	}
	return fmt.Sprintf("The round merged contract changes for %s, which %s not delivered: the contracts describe something that isn't built yet.",
		strings.Join(issues, ", "), was)
}

// settled is items as they are now, when one waits for approval: Approve
// and merge may have merged its pull request since (J3b.7).
func settled(info runs.Info, items []milestone.Item) []milestone.Item {
	if !slices.ContainsFunc(items, func(it milestone.Item) bool { return it.State == milestone.StateWaitingApproval }) {
		return items
	}
	home, ok := runs.HomeOf(info.Dir)
	if !ok {
		return items
	}
	all, err := runs.List(home)
	if err != nil {
		return items
	}
	return milestone.Settled(items, all, info.Project)
}

// milestoneOf reads a milestone run's ledger and report; nil for another
// run, or one that has recorded neither yet.
func milestoneOf(info runs.Info) *milestoneOutput {
	if info.Workflow != milestone.Workflow || info.Dir == "" {
		return nil
	}
	led, err := milestone.ReadLedger(info.Dir)
	if err != nil {
		return nil
	}
	o := &milestoneOutput{Milestone: led.Milestone, Issues: settled(info, led.Items), Waiting: []milestone.Waiting{}, Warnings: led.Warnings,
		RC: led.RC, Promotion: led.Promotion}
	if o.Warnings == nil {
		o.Warnings = []string{}
	}
	// The issue it waits on says so, in place of "being delivered" alone.
	if o.QuotaWait = quotaWaitOf(info, o.Issues); o.QuotaWait != nil {
		o.Issues = slices.Clone(o.Issues)
		for i := range o.Issues {
			if o.Issues[i].Child == o.QuotaWait.Child {
				o.Issues[i].Reason = o.QuotaWait.reason()
			}
		}
	}
	// The last selection's reasons for the issues the run picked are the
	// issues' own lines: only the others wait.
	for _, w := range led.Waiting {
		if !slices.ContainsFunc(led.Items, func(it milestone.Item) bool { return it.Issue == w.Issue }) {
			o.Waiting = append(o.Waiting, w)
		}
	}
	if r, ok, err := milestone.ReadReport(info.Dir); err == nil && ok {
		o.Report = &r
		if o.Milestone.Number == 0 {
			o.Milestone = r.Milestone
		}
	}
	o.Round = roundOf(info, led)
	if len(o.Issues) == 0 && len(o.Waiting) == 0 && len(o.Warnings) == 0 && o.Report == nil && o.Round == nil {
		return nil
	}
	return o
}

// prMerged tells whether the pull request of the completed run info is known
// to be merged (#203): only a child of a milestone run knows it, from the
// milestone run's milestone.json, Approve and merge included. ProdCaptain
// doesn't ask GitHub, so for any other run the state is unknown.
func prMerged(info runs.Info) bool {
	if info.Within == "" || info.Status != runs.Completed {
		return false
	}
	home, ok := runs.HomeOf(info.Dir)
	if !ok {
		return false
	}
	dir, err := runs.Find(home, info.Within)
	if err != nil {
		return false
	}
	led, err := milestone.ReadLedger(dir)
	if err != nil {
		return false
	}
	parent := runs.Info{Run: runs.Run{ID: info.Within, Workflow: milestone.Workflow, Project: info.Project}, Dir: dir}
	for _, it := range settled(parent, led.Items) {
		if it.Child == info.ID {
			return it.State == milestone.StateMerged
		}
	}
	return false
}

// milestoneDone is the next step of a completed milestone run (#203): how
// many issues it delivered and merged, then what is left: the pull requests
// to merge, with auto-merge off or left ready with it on; the ones that wait
// for the approval of their contract changes; the issues set aside or
// skipped; and the issues that wait. Only a run that leaves none of these
// says nothing is left for you to do. main is its main action.
func milestoneDone(info runs.Info, m *milestoneOutput, main *mainAction) nextStep {
	var delivered, merged, ready, approval, setAside, skipped, closed, reported int
	for _, it := range m.Issues {
		switch it.State {
		case milestone.StateClosed:
			delivered++
			if it.Criteria {
				reported++
			} else {
				closed++
			}
		case milestone.StateMerged:
			delivered++
			merged++
		case milestone.StateReady:
			delivered++
			ready++
		case milestone.StateWaitingApproval:
			delivered++
			approval++
		case milestone.StateSetAside:
			setAside++
		case milestone.StateSkipped:
			skipped++
		}
	}
	var line []string
	switch {
	case ready > 0:
		line = append(line, plural(ready, "pull request is", "pull requests are")+" left for you to merge.")
	case info.Params["auto_merge"] != "true" && delivered > 0:
		line = append(line, "No pull request is left for you to merge.")
	}
	switch {
	case approval == 1:
		line = append(line, "1 pull request waits for you to approve its contract changes: Approve and merge.")
	case approval > 1:
		line = append(line, fmt.Sprintf("%d pull requests wait for you to approve their contract changes: Approve and merge.", approval))
	}
	if closed > 0 {
		line = append(line, plural(closed, "closeout was closed with its report", "closeouts were closed with their reports")+", with no change to make.")
	}
	if reported > 0 {
		line = append(line, plural(reported, "closeout left its report", "closeouts left their reports")+", with no change to make: the issue stays open for the criteria not confirmed, recorded with `prodcaptain criteria`.")
	}
	if setAside > 0 {
		line = append(line, plural(setAside, "issue was", "issues were")+" set aside: each one's line says why, and what to do.")
	}
	if skipped > 0 {
		line = append(line, plural(skipped, "issue was", "issues were")+" skipped.")
	}
	if n := len(m.Waiting); n > 0 {
		line = append(line, plural(n, "issue waits", "issues wait")+": each one's line says why.")
	}
	undelivered := undeliveredLine(m.Round)
	if undelivered != "" {
		line = append(line, undelivered)
	}
	// Each contract edit merged with no approval of its own (#288), for the
	// operator to read after the run.
	if n := len(mergedEdits(m.Issues)); n > 0 {
		line = append(line, plural(n, "contract edit was", "contract edits were")+" merged without a separate approval: each issue's line lists them.")
	}
	// The merged issues reach the base branch only when the operator
	// promotes the release-candidate branch (J3b.10, J3b.11).
	promote := m.RC != nil && (m.Promotion == nil || m.Promotion.State != milestone.PromotionMerged) && merged > 0
	if promote {
		line = append(line, fmt.Sprintf("The merged issues are on %s, and stay open until you promote it: %s.", m.RC.Branch, milestone.PromoteLabel(m.RC.Base)))
	}
	// An issue that waits may need you, such as one whose pull request from
	// an earlier run is still open: only a run with none says nothing is left.
	if ready == 0 && approval == 0 && reported == 0 && setAside == 0 && len(m.Waiting) == 0 && undelivered == "" && !promote {
		line = append(line, "Nothing is left for you to do.")
	}
	head := fmt.Sprintf("Done. %s delivered, %d merged", plural(delivered, "issue", "issues"), merged)
	return nextStep{Headline: head, Line: strings.Join(line, " "), Tone: toneDone, Main: main}
}

// mergedEdit is a contract edit milestone.merge merged with no approval of
// its own: its document, and the rule that covers it.
type mergedEdit struct {
	Path, Rule string
}

// mergedEdits are the contract edits of the merged pull requests of items
// that milestone.merge merged with no approval of their own (J3b.8, #288).
func mergedEdits(items []milestone.Item) []mergedEdit {
	var out []mergedEdit
	for _, it := range items {
		if it.State != milestone.StateMerged {
			continue
		}
		for _, p := range it.Filled {
			out = append(out, mergedEdit{Path: p, Rule: "it only fills in what the round marked to be filled in later"})
		}
		for _, p := range it.Described {
			out = append(out, mergedEdit{Path: p, Rule: "it only adds lines that describe the issue, under ADR-027"})
		}
	}
	return out
}

// outputOf reads the run's output from its folder. A file that can't be
// read counts as no output of that kind.
func outputOf(info runs.Info) runOutput {
	var o runOutput
	if info.Dir == "" {
		return o
	}
	if r, ok, err := publish.ReadResult(info.Dir); err == nil && ok {
		o.publication = &r
	}
	// A New project's inception.apply creates the repository's labels and
	// milestones before plan-to-issues' publish.structure finds them there
	// (J8.11, J8.12): they are part of what the run set up.
	// Each attempt records what it created as GitHub creates it, so an
	// attempt that then failed counts too; a run from before that record
	// has only its last attempt's, in Applied.
	if s, ok, err := inception.ReadState(info.Dir); err == nil && ok && (s.Applied != nil || len(s.Created) > 0) {
		if o.publication == nil {
			o.publication = &publish.Result{Issues: []publish.ResultIssue{}, Setup: []publish.ResultSetup{}, Warnings: []string{}}
		}
		o.publication.SetUp = true
		created := slices.Clone(s.Created)
		if s.Applied != nil {
			for _, c := range s.Applied.Created {
				if !slices.Contains(created, c) {
					created = append(created, c)
				}
			}
		}
		for _, c := range created {
			if kind, name, ok := strings.Cut(c, " "); ok {
				o.publication.AddCreated(s.Repo, kind, name)
			}
		}
	}
	if docs, _, ok, err := contract.RunApproved(info.Dir); err == nil && ok {
		o.approved = []approvedDoc{}
		for _, d := range docs {
			o.approved = append(o.approved, approvedDoc{Path: d.Path, Role: d.Role, Changed: d.Changed})
		}
	}
	if info.Workflow == approveContracts {
		if c, ok, err := contract.ReadContinued(info.Dir); err == nil && ok {
			o.continued = &c
		}
	}
	o.milestone = milestoneOf(info)
	return o
}

// withProject gives a publication placed before PlacementFile existed the
// Project of the run's profile, without its link: it is the one publish.place
// used, unless the profile changed since.
func withProject(r *publish.Result, home, project string) {
	if r == nil || r.Project != nil || r.Placed != "placed" {
		return
	}
	p, err := profile.Load(home, project)
	if err != nil {
		return
	}
	var shape struct {
		GitHub struct {
			Project *struct {
				Owner  string `json:"owner"`
				Number int    `json:"number"`
				Status string `json:"status"`
			} `json:"project"`
		} `json:"github"`
	}
	if json.Unmarshal(p.Doc, &shape) != nil || shape.GitHub.Project == nil || shape.GitHub.Project.Owner == "" {
		return
	}
	c := shape.GitHub.Project
	status := c.Status
	if status == "" {
		status = publish.DefaultStatus
	}
	r.Project = &publish.Placement{Owner: c.Owner, Number: c.Number, Status: status}
}

// hasOutput says whether the Output tab has something to show for the run:
// its pull request, its skill's handoff or answer, its next actions, a
// setup run's contracts, its publication, the documents it approved, or the
// run an approval continued.
func (f runFacts) hasOutput() bool {
	if s := f.summary; s != nil && (s.PR != nil && s.PR.URL != "" || s.Handoff != nil || s.Answer != nil) {
		return true
	}
	return len(f.next) > 0 || f.contracts != nil || f.publication != nil || f.approvedDocs != nil || f.continued || f.milestone != nil
}

// withOutput sets f's output facts to o.
func (f runFacts) withOutput(o runOutput) runFacts {
	f.publication, f.approvedDocs, f.continued, f.milestone = o.publication, o.approved, o.continued != nil, o.milestone
	return f
}

// projectName is "Project n of owner".
func projectName(p *publish.Placement) string {
	return fmt.Sprintf("Project %d of %s", p.Number, p.Owner)
}

// plural is "1 issue" or "n issues".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// publishedStep is the next step of a completed run that published issues:
// what it published, and the issues only the operator does, such as the
// release-readiness one, in place of "Nothing is left for you to do".
func publishedStep(r *publish.Result, main *mainAction) nextStep {
	published := r.Created + r.Reused
	line := plural(published, "issue is", "issues are") + " on GitHub"
	if r.Created > 0 && r.Reused > 0 {
		line += fmt.Sprintf(": %d created and %d reused", r.Created, r.Reused)
	} else if r.Reused > 0 {
		line += ", all of them found there already"
	}
	if p := r.Project; p != nil {
		line += fmt.Sprintf(", in %s as %s", projectName(p), p.Status)
	}
	line += "."
	if missing := len(r.Missing()); missing > 0 {
		line += " " + plural(missing, "issue is", "issues are") + " still missing."
	}
	var mine []string
	repo := ""
	if len(r.Issues) > 0 {
		repo = r.Issues[0].Repo
	}
	for _, i := range r.Operator() {
		mine = append(mine, publish.IssueRef(i, repo)+" "+i.Title)
	}
	switch len(mine) {
	case 0:
		line += " Nothing is left for you to do."
	case 1:
		line += " Yours to do: " + mine[0] + "."
	default:
		line += " Yours to do: " + strings.Join(mine, "; ") + "."
	}
	head := "Done. " + plural(published, "issue is", "issues are") + " published"
	return nextStep{Headline: head, Line: line, Tone: toneDone, Main: main}
}

// printOutput prints the run's output beyond its summary, as the Output tab
// shows it.
func (a *app) printOutput(v runView) {
	// A run that only set up GitHub drafted no issue: only its setup shows.
	if r := v.Publication; r != nil && r.Drafted {
		a.text("  published: %d created, %d reused, %d failed, %d pending", r.Created, r.Reused, r.Failed, r.Pending)
		for _, i := range r.Issues {
			ref := i.ItemID
			if i.URL != "" {
				ref = i.URL
			}
			mark := ""
			if i.URL == "" && i.Repo != "" {
				mark = " (in " + i.Repo + ")"
			}
			if i.Operator {
				mark += " (yours to do)"
			}
			a.text("  issue %-8s %s %s%s", i.Status, ref, i.Title, mark)
		}
		for _, i := range r.Missing() {
			where := ""
			if i.Repo != "" {
				where = " (in " + i.Repo + ")"
			}
			a.text("  still missing: %s %s%s", i.ItemID, i.Title, where)
		}
		if p := r.Project; p != nil {
			where := projectName(p)
			if p.URL != "" {
				where += " " + p.URL
			}
			a.text("  project: %s, Status %s", where, p.Status)
		} else if r.Placed == "skipped" {
			a.text("  project: none, as the profile names no GitHub Project")
		} else if r.Kind == "feature-brief" {
			// The direct path publishes one issue, and places none (J2.4).
			a.text("  project: none, as this path doesn't place its issue in a Project")
		} else {
			a.text("  project: not placed in a Project yet")
		}
	}
	if r := v.Publication; r != nil {
		if r.SetUp && len(r.Setup) == 0 {
			a.text("  set up: nothing, every label, milestone and Status option was there already")
		}
		for _, s := range r.Setup {
			for _, kind := range []struct {
				name  string
				items []string
			}{{"labels", s.Labels}, {"milestones", s.Milestones}, {"Status options", s.StatusOptions}} {
				if len(kind.items) > 0 {
					a.text("  created in %s: %s %s", s.Where, kind.name, quoted(kind.items))
				}
			}
		}
		for _, w := range r.Warnings {
			a.text("  warning: %s", w)
		}
	}
	for _, d := range v.Approved {
		state := "unchanged"
		if d.Changed {
			state = "changed"
		}
		a.text("  approved: %s (%s, %s)", d.Path, d.Role, state)
	}
	if c := v.Continued; c != nil {
		a.text("  continued: %s", c.Line)
	}
	if m := v.Milestone; m != nil {
		a.printMilestone(m)
	}
}

// milestoneStates are a milestone item's states in plain words.
var milestoneStates = map[string]string{
	milestone.StateDelivering:      "being delivered",
	milestone.StateReady:           "ready to merge",
	milestone.StateMerged:          "merged",
	milestone.StateClosed:          "closed with its report, no change to make",
	milestone.StateSkipped:         "skipped",
	milestone.StateSetAside:        "set aside",
	milestone.StateWaitingApproval: "waits for approval",
}

// reportResults are the report's results in plain words (J3b.5).
var reportResults = map[string]string{
	"ready":             "ready",
	"contract_approval": "will need a contract approval",
	"unclear":           "unclear",
	"hidden_dependency": "seems to depend on another issue",
}

// printMilestone prints a milestone run's output: its warnings, its report,
// and each issue with its state, reason and next action (J3b).
func (a *app) printMilestone(m *milestoneOutput) {
	for _, w := range m.Warnings {
		a.text("  warning: %s", w)
	}
	if rc := m.RC; rc != nil {
		a.text("  release-candidate branch: %s, from %s; compare: %s", rc.Branch, rc.Base, rc.Compare)
	}
	if line := promotionLine(m); line != "" {
		a.text("  promotion: %s", line)
		if p := m.Promotion; p != nil && p.State == milestone.PromotionMerged {
			for _, w := range p.Open {
				a.text("    left open #%d: %s", w.Issue, w.Reason)
			}
			for _, w := range p.Out {
				a.text("    left out #%d %s: %s", w.Issue, w.Title, w.Reason)
			}
		}
	}
	if r := m.Report; r != nil {
		if r.Warning != "" {
			a.text("  report: none, %s", r.Warning)
		}
		for _, i := range r.Issues {
			a.text("  report #%d %s: %s. %s", i.Issue, i.Title, reportResults[i.Result], i.Why)
		}
	}
	a.printRound(m.Round)
	for _, it := range m.Issues {
		state := milestoneStates[it.State]
		if state == "" {
			state = it.State
		}
		line := fmt.Sprintf("  issue #%d %s: %s", it.Issue, it.Title, state)
		if it.PR != nil {
			line += fmt.Sprintf(", pull request #%d %s", it.PR.Number, it.PR.URL)
		}
		a.text("%s", line)
		if it.Reason != "" {
			a.text("    why: %s", it.Reason)
		}
		for _, e := range mergedEdits([]milestone.Item{it}) {
			a.text("    merged without a separate approval: %s, as %s", e.Path, e.Rule)
		}
		if it.Patch != "" {
			a.text("    uncommitted changes: %s", it.Patch)
		}
		if it.Next != "" {
			a.text("    next: %s", it.Next)
		}
	}
	for _, w := range m.Waiting {
		a.text("  waits #%d %s: %s", w.Issue, w.Title, w.Reason)
	}
}

// promotionLine is what the overview says of the promotion of the run's
// release-candidate branch to the base branch (J3b.11); "" for a run with
// no such branch.
func promotionLine(m *milestoneOutput) string {
	rc, p := m.RC, m.Promotion
	if rc == nil {
		return ""
	}
	if p == nil || p.PR == nil {
		return "not promoted to " + rc.Base + " yet: Promote RC to " + rc.Base + " opens its pull request"
	}
	switch p.State {
	case milestone.PromotionMerged:
		closed := make([]string, len(p.Closed))
		for i, n := range p.Closed {
			closed[i] = "#" + strconv.Itoa(n)
		}
		line := fmt.Sprintf("promoted to %s in pull request #%d %s", rc.Base, p.PR.Number, p.PR.URL)
		if len(closed) > 0 {
			line += "; closed " + strings.Join(closed, ", ")
		}
		return line
	case milestone.PromotionClosed:
		return fmt.Sprintf("pull request #%d %s was closed without being merged: reopen it, then resume run %s", p.PR.Number, p.PR.URL, p.Run)
	}
	if p.Moved != "" {
		return fmt.Sprintf("pull request #%d %s was merged at other revisions than the ones shown: check %s, then resume run %s", p.PR.Number, p.PR.URL, rc.Base, p.Run)
	}
	line := fmt.Sprintf("pull request #%d %s waits for you to merge it on GitHub, then resume run %s", p.PR.Number, p.PR.URL, p.Run)
	if p.Conflict != "" {
		line += "; " + p.Conflict
	}
	return line
}

// printRound prints a milestone run's round (J3b.8): none, and why; or its
// issues, its state, the documents it changed with their parts to be filled
// in later, its pull request, and the issues it merged contract changes for
// that the run didn't deliver.
func (a *app) printRound(r *roundOutput) {
	if r == nil {
		return
	}
	if !r.Needed {
		a.text("  round: none, as %s", r.Why)
		return
	}
	state := "waits for your approval"
	switch {
	case r.Merged:
		state = "approved and merged"
	case r.Approved && len(r.Docs) == 0:
		state = "approved, with no contract change"
	case r.Approved:
		state = "approved, not merged yet"
	}
	a.text("  round: %s, before the first issue", state)
	for _, i := range r.Issues {
		line := fmt.Sprintf("  round #%d %s: %s", i.Issue, i.Title, reportResults[i.Result])
		if slices.Contains(r.NoChange, i.Issue) {
			line += ", needs no contract change"
		}
		a.text("%s", line)
	}
	for _, b := range r.ByHand {
		answer := "not done yet: it waits"
		if b.Answer == milestone.ByHandDone {
			answer = "done"
		}
		a.text("  round #%d needs %s by hand: %s (%s)", b.Issue, b.Kind, b.What, answer)
	}
	for _, d := range r.Docs {
		line := "  round changed: " + d.Path
		if len(d.Later) > 0 {
			line += ", with parts to be filled in later: " + strings.Join(d.Later, ", ")
		}
		a.text("%s", line)
	}
	if r.PR != nil {
		a.text("  round pull request: #%d %s", r.PR.Number, r.PR.URL)
	}
	if line := undeliveredLine(r); line != "" {
		a.text("  warning: %s", line)
	}
}

// quoted is the items, each quoted, separated by commas.
func quoted(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}
