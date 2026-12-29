package milestone

import (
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
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The round (J3b.8, ADR-023, ADR-027): before the first issue, the run drafts
// the contract changes the milestone's eligible issues need, asks the
// operator about each journey they serve in one interactive step, with what
// must be installed or proved by hand first, approves them at the contracts
// gate, and merges them to the base branch in one pull request. With no
// change, the operator accepts the round's lists: no gate opens and no pull
// request is made. Every issue then works from the approved contracts.
// milestone.round decides whether
// there is one, milestone.round_lists records the designer's lists,
// milestone.round_save keeps its approval in the run folder, and
// milestone.round_merge merges its pull request; between them run the
// workflow's own steps: the designer's interactive step, contract.manifest,
// gate.contracts and the deliver steps.
const (
	RoundName      = "milestone.round"
	RoundListsName = "milestone.round_lists"
	RoundSaveName  = "milestone.round_save"
	RoundMergeName = "milestone.round_merge"
)

// RoundFile is the round, in the run folder; RoundTemplates is the folder,
// in the run folder, that keeps the text of each document it approved;
// RoundInput is what the round's designer reads, and RoundLists where it
// writes its lists, in the agents' run folder of the worktree, which git
// ignores.
const (
	RoundFile      = "round.json"
	RoundTemplates = "round"
	RoundInput     = "milestone-round.json"
	RoundLists     = "milestone-round-lists.json"
)

// The answers to an install or a proof by hand.
const (
	ByHandDone   = "done"
	ByHandNotYet = "not_yet"
)

// Round is RoundFile: whether the run has a round, and why not; the issues
// in it; once its designer answered, its lists; once approved, the documents
// it changed, each with its approved text kept in the run folder; and its
// pull request and merge.
type Round struct {
	V int `json:"v"`
	// Needed is false when the milestone has no issue the run may deliver:
	// Why then says so, and the run has nothing to deliver.
	Needed bool         `json:"needed"`
	Why    string       `json:"why,omitempty"`
	Issues []RoundIssue `json:"issues"`
	// Listed is true once milestone.round_lists recorded the designer's lists:
	// NoChange, the issues that need no contract change, and ByHand, each
	// install or proof by hand an issue needs before its delivery, with the
	// operator's answer. ListsSHA256 is the sha256 of the lists the
	// operator accepted, and Unchanged is true when the designer changed no
	// file since Base: no contracts gate opens then, and accepting the lists
	// approves the round (J3b.8).
	Listed      bool     `json:"listed,omitempty"`
	NoChange    []int    `json:"no_change,omitempty"`
	ByHand      []ByHand `json:"by_hand,omitempty"`
	ListsSHA256 string   `json:"lists_sha256,omitempty"`
	Unchanged   bool     `json:"unchanged,omitempty"`
	// Explanation says, for each change, what it means for the operator: the
	// issue it serves, with its title and link, the journey and step, and
	// Today and After delivery (#321). The contracts gate shows it above the
	// diffs, and Approve and merge an issue's part of it. A round recorded
	// before it has none.
	Explanation []contract.Explained `json:"explanation,omitempty"`
	// Base is origin/<base>'s commit the round drafted at, Branch its pull
	// request's branch, Slug its manifest's name and Input the designer's
	// input, a worktree path.
	Base   string `json:"base,omitempty"`
	Branch string `json:"branch,omitempty"`
	Slug   string `json:"slug,omitempty"`
	Input  string `json:"input,omitempty"`
	// Approved is true once the contracts gate approved the round's
	// manifest, Manifest at ManifestSHA256, or, for a round Unchanged, once
	// milestone.round_save recorded the lists the operator accepted, with no
	// manifest.
	Approved       bool       `json:"approved"`
	Manifest       string     `json:"manifest,omitempty"`
	ManifestSHA256 string     `json:"manifest_sha256,omitempty"`
	Docs           []RoundDoc `json:"docs"`
	// PR is the round's pull request, Head the head the run pushed and
	// Merge its merge; Left is true once the worktree went back to
	// origin/<base> after it.
	PR    *PR    `json:"pr,omitempty"`
	Head  string `json:"head,omitempty"`
	Merge *Merge `json:"merge,omitempty"`
	Left  bool   `json:"left,omitempty"`
}

// RoundIssue is an issue of the round, with its link, and the report's result
// and why.
type RoundIssue struct {
	Issue  int    `json:"issue"`
	Title  string `json:"title"`
	URL    string `json:"url,omitempty"`
	Result string `json:"result"`
	Why    string `json:"why"`
}

// Explained is the part of the round's explanation that serves issue (#321).
func (r Round) Explained(issue int) []contract.Explained {
	var out []contract.Explained
	for _, e := range r.Explanation {
		if e.Issue == issue {
			out = append(out, e)
		}
	}
	return out
}

// ByHand is what must be installed or proved by hand before an issue of the
// round is delivered, which an agent's step can't do (J3b.8, #288): Kind is
// install or proof, and Answer the operator's, done or not_yet. An issue
// with one not done yet isn't delivered in this run.
type ByHand struct {
	Issue  int    `json:"issue"`
	Kind   string `json:"kind"`
	What   string `json:"what"`
	Answer string `json:"answer"`
}

// NotYet are the installs and proofs by hand of issue that the operator
// answered are not done yet.
func (r Round) NotYet(issue int) []ByHand {
	var out []ByHand
	for _, b := range r.ByHand {
		if b.Issue == issue && b.Answer != ByHandDone {
			out = append(out, b)
		}
	}
	return out
}

// RoundDoc is a contract document the round changed: its approved revision,
// the copy of that text in the run folder, and the IDs of its parts marked to
// be filled in later. Problem says why its marked parts can't be read, when
// they can't: no pull request then fills it in on this approval.
type RoundDoc struct {
	Path     string   `json:"path"`
	Role     string   `json:"role"`
	SHA256   string   `json:"sha256"`
	Template string   `json:"template"`
	Later    []string `json:"later"`
	Problem  string   `json:"problem,omitempty"`
}

// Merged tells whether the round's pull request is merged.
func (r Round) Merged() bool { return r.Merge != nil && r.Merge.By != "" }

// Done tells whether the round lets the first issue start: there is none,
// or its changes are approved and, when it changed a document, merged.
func (r Round) Done() bool {
	return !r.Needed || r.Approved && (len(r.Docs) == 0 || r.Merged())
}

// doc is the round's document at path, or nil.
func (r Round) doc(path string) *RoundDoc {
	for i := range r.Docs {
		if r.Docs[i].Path == path {
			return &r.Docs[i]
		}
	}
	return nil
}

// ReadRound reads the round of the milestone run in runDir; ok is false
// before milestone.round decided it.
func ReadRound(runDir string) (r Round, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, RoundFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, false, fmt.Errorf("%s: %w", filepath.Join(runDir, RoundFile), err)
	}
	return r, true, nil
}

// Undelivered are the issues of a round whose contract changes are merged,
// and that the run didn't deliver: each it set aside or skipped and, once
// the run ended (ended), each it never picked or left being delivered. The
// contracts then describe something that isn't built (J3b.8).
func Undelivered(led Ledger, r Round, ended bool) []RoundIssue {
	if !r.Merged() {
		return nil
	}
	var out []RoundIssue
	for _, i := range r.Issues {
		it := led.item(i.Issue)
		switch {
		case it == nil || it.State == StateDelivering:
			if ended {
				out = append(out, i)
			}
		case it.State == StateSetAside || it.State == StateSkipped:
			out = append(out, i)
		}
	}
	return out
}

func (m *milestoneRun) saveRound(r Round) error {
	if r.Issues == nil {
		r.Issues = []RoundIssue{}
	}
	if r.Docs == nil {
		r.Docs = []RoundDoc{}
	}
	return stateio.WriteJSONDurable(filepath.Join(m.in.RunDir, RoundFile), r)
}

// readRound is the run's round, which milestone.round decided.
func (m *milestoneRun) readRound() (Round, error) {
	r, ok, err := ReadRound(m.in.RunDir)
	if err == nil && !ok {
		err = errors.New("the run has no round yet: milestone.round comes first")
	}
	return r, err
}

// roundInput is RoundInput: what the round's designer reads.
type roundInput struct {
	Repo       string            `json:"repo"`
	Milestone  Milestone         `json:"milestone"`
	BaseBranch string            `json:"base_branch"`
	BaseSHA    string            `json:"base_sha"`
	Issues     []roundInputIssue `json:"issues"`
	// LaterMarkers are the two marker lines of a part to be filled in later.
	LaterMarkers []string `json:"later_markers"`
	// Lists is where the designer writes its lists (RoundLists), a worktree
	// path.
	Lists string `json:"lists"`
}

type roundInputIssue struct {
	inputIssue
	Result string `json:"result"`
	Why    string `json:"why"`
}

// notSlug is what a manifest's slug can't hold.
var notSlug = regexp.MustCompile(`[^a-z0-9-]+`)

// round is milestone.round (J3b.8, ADR-027), after the report: it decides
// the round before the first issue. Its issues are every open issue the run
// may deliver, whatever the report's result: not labelled to be excluded, at
// a ready Project Status, with no open pull request from an earlier run, and
// no merged one whose criteria not confirmed wait for their outcomes
// (outOfRun). An issue blocked by
// another one is in it: it becomes eligible in the same run. With none, there
// is no round, RoundFile says why, and the run has nothing to deliver. With
// no valid report, the step fails, and no issue starts: its next action runs
// the report again. Otherwise it creates or reuses the milestone's
// release-candidate branch (stageRC, J3b.9), puts the worktree at its head on
// origin, detached, where each issue starts, and writes RoundInput for the
// designer.
// A resume reads the decision RoundFile recorded. With: report (optional),
// the report's agent step, which a resume --from runs again. Captures: needed,
// ask (true until the round is approved), input, lists, base_git_sha,
// branch, slug and issues.
func (m *milestoneRun) round(ctx context.Context) (steps.Result, error) {
	r, ok, err := ReadRound(m.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !ok {
		if r, err = m.newRound(ctx); err != nil {
			return steps.Result{}, err
		}
	}
	var issues []string
	for _, i := range r.Issues {
		issues = append(issues, "#"+strconv.Itoa(i.Issue))
	}
	captures := map[string]string{"needed": strconv.FormatBool(r.Needed), "ask": strconv.FormatBool(r.Needed && !r.Approved),
		"input": r.Input, "lists": r.lists(), "base_git_sha": r.Base, "branch": r.Branch, "slug": r.Slug, "issues": strings.Join(issues, ", ")}
	return steps.Result{Outcome: steps.OK(), Output: r, Captures: captures}, nil
}

// lists is where the round's designer writes its lists: RoundLists, beside
// its input.
func (r Round) lists() string {
	if r.Input == "" {
		return ""
	}
	return path.Join(path.Dir(r.Input), RoundLists)
}

// reportAgain is the next action of a run whose report on the issues is
// missing or not valid: the report runs again from its agent step, with.report,
// and no issue starts before then (ADR-027).
func (m *milestoneRun) reportAgain() string {
	if step := m.in.With["report"]; step != "" {
		return "`prodcaptain resume " + m.in.RunID() + " --from " + step + "` runs the report again; no issue starts before it is valid"
	}
	return m.in.AbandonThenRerun()
}

// newRound decides the round, and records it. A report it can't read fails
// the step: no issue starts without a valid report and its round (ADR-027).
func (m *milestoneRun) newRound(ctx context.Context) (Round, error) {
	none := func(why string) (Round, error) {
		r := Round{V: 1, Why: why}
		return r, m.saveRound(r)
	}
	noReport := func(why string) (Round, error) {
		return Round{}, &refusal{reason: why + ", so no issue starts: each one starts only after the round, which needs the report", next: m.reportAgain()}
	}
	report, ok, err := ReadReport(m.in.RunDir)
	switch {
	case err != nil:
		return noReport("the report on the issues can't be read (" + err.Error() + ")")
	case !ok:
		return noReport("there is no report on the issues")
	case report.Warning != "":
		return noReport("there is no valid report on the issues (" + report.Warning + ")")
	case len(report.Issues) == 0:
		return none("the milestone has no open issue")
	}
	data, err := os.ReadFile(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(m.inputPath()))) // #nosec G304 -- the run's agents' folder
	if err != nil {
		return noReport("the issues the report read can't be read again (" + err.Error() + ")")
	}
	var in reportInput
	if err := json.Unmarshal(data, &in); err != nil {
		return noReport("the issues the report read can't be read again (" + err.Error() + ")")
	}
	statuses, err := m.boardStatuses(ctx)
	if err != nil {
		return Round{}, err
	}
	earlier, err := m.earlierWork(ctx)
	if err != nil {
		return Round{}, err
	}
	r := Round{V: 1, Needed: true}
	var inputs []roundInputIssue
	for _, w := range report.Issues {
		idx := slices.IndexFunc(in.Issues, func(i inputIssue) bool { return i.Number == w.Issue })
		if idx < 0 {
			continue
		}
		read := in.Issues[idx]
		i := issue{Number: read.Number, Title: read.Title, Body: read.Body, URL: read.URL}
		for _, l := range read.Labels {
			i.Labels = append(i.Labels, struct {
				Name string `json:"name"`
			}{l})
		}
		if m.outOfRun(i, statuses, earlier) != "" {
			continue
		}
		r.Issues = append(r.Issues, RoundIssue{Issue: w.Issue, Title: read.Title, URL: read.URL, Result: w.Result, Why: w.Why})
		inputs = append(inputs, roundInputIssue{inputIssue: read, Result: w.Result, Why: w.Why})
	}
	if len(r.Issues) == 0 {
		return none("no open issue of the milestone is one the run may deliver")
	}
	// The milestone's release-candidate branch, which the round's pull
	// request and every issue's target (J3b.9). An issue an earlier run of
	// the milestone merged there is delivered: it is not in the round.
	if err := m.stageRC(ctx); err != nil {
		return Round{}, err
	}
	inRC, err := m.deliveredInto(ctx, m.target())
	if err != nil {
		return Round{}, err
	}
	merged := func(issue int) bool {
		_, ok := inRC[issue]
		return ok
	}
	r.Issues = slices.DeleteFunc(r.Issues, func(i RoundIssue) bool { return merged(i.Issue) })
	inputs = slices.DeleteFunc(inputs, func(i roundInputIssue) bool { return merged(i.Number) })
	if len(r.Issues) == 0 {
		return none("every open issue of the milestone the run may deliver is merged into " + m.target() + " already, and closes once it is promoted")
	}
	if r.Base, err = m.toBase(ctx, "the round drafts the contract changes at origin/"+m.target()); err != nil {
		return Round{}, err
	}
	id := strings.ToLower(m.in.RunID())
	r.Slug = strings.Trim(notSlug.ReplaceAllString("milestone-"+strconv.Itoa(m.ledger.Milestone.Number)+"-"+id, "-"), "-")
	if len(r.Slug) > 63 {
		r.Slug = strings.TrimRight(r.Slug[:63], "-")
	}
	r.Branch = "docs/milestone-" + m.in.RunID()
	r.Input = filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(m.in.RunID())), RoundInput))
	input := roundInput{Repo: m.ledger.Repo, Milestone: m.ledger.Milestone, BaseBranch: m.target(), BaseSHA: r.Base,
		Issues: inputs, LaterMarkers: []string{LaterOpen, LaterEnd}, Lists: r.lists()}
	if err := stateio.WriteJSONDurable(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(r.Input)), input); err != nil {
		return Round{}, err
	}
	return r, m.saveRound(r)
}

// toBase puts the clean worktree at origin/<base>, detached, and returns that
// commit. A worktree with changes is refused: why says what needs it there.
func (m *milestoneRun) toBase(ctx context.Context, why string) (string, error) {
	status, err := m.git.Run(ctx, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) != "" {
		return "", m.refuse("make the worktree "+m.in.ProjectRoot+" clean, keeping what you need of its changes",
			"the worktree has uncommitted changes, and %s:\n%s", why, strings.TrimRight(status, "\n"))
	}
	base := m.target()
	tracking := "refs/remotes/origin/" + base
	if _, err := m.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking); err != nil {
		return "", err
	}
	if _, err := m.git.Run(ctx, "checkout", "--quiet", "--detach", tracking); err != nil {
		return "", err
	}
	sha, err := m.git.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	return strings.TrimSpace(sha), err
}

// roundSave is milestone.round_save (J3b.8), after the round's contracts
// gate: it keeps the round's approval in the run folder, so the run applies
// it later without asking again, a resume included. For each document the
// approved manifest lists as changed, it records its sha256 and the IDs of
// its parts marked to be filled in later, and copies its approved text to
// RoundTemplates. A document that changed since the approval is refused:
// the gate opens again on resume. A round that changed no document is
// settled: its manifest leaves the worktree, and no pull request opens. A
// round whose designer changed no file (Unchanged) has no gate: the operator
// accepted its lists in the interactive step, and that approves it, with no
// manifest and no pull request.
// Captures: pr (true while the round's pull request is to be opened and
// merged), carry (the files its branch takes: the changed documents and the
// manifest), changed (their number), subject and title.
func (m *milestoneRun) roundSave(ctx context.Context) (steps.Result, error) {
	r, err := m.readRound()
	if err != nil {
		return steps.Result{}, err
	}
	switch {
	case !r.Needed || r.Approved:
	case r.Listed && r.Unchanged:
		r.Approved, r.Docs = true, []RoundDoc{}
		if err := m.saveRound(r); err != nil {
			return steps.Result{}, err
		}
	default:
		if err := m.approveRound(&r); err != nil {
			return steps.Result{}, err
		}
	}
	carry := []string{}
	for _, d := range r.Docs {
		carry = append(carry, d.Path)
		// contract.manifest writes journeys.json from a changed journeys
		// document the builder wrote, or accepts it removed (#248): the
		// branch takes the change too, a deletion included.
		if d.Role == "user_journey" {
			j := journeys.JSONBeside(d.Path)
			status, err := m.git.Run(ctx, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all", "--", ":(literal)"+j)
			if err != nil {
				return steps.Result{}, err
			}
			if strings.TrimSpace(status) != "" {
				carry = append(carry, j)
			}
		}
	}
	if len(carry) > 0 {
		carry = append(carry, r.Manifest)
	}
	title := "Contract changes for milestone " + m.ledger.Milestone.Title
	if m.ledger.Milestone.Title == "" {
		title = "Contract changes for milestone " + strconv.Itoa(m.ledger.Milestone.Number)
	}
	captures := map[string]string{"pr": strconv.FormatBool(r.Needed && r.Approved && len(r.Docs) > 0 && !r.Merged()),
		"carry": strings.Join(carry, ","), "changed": strconv.Itoa(len(r.Docs)),
		"subject": "docs: " + strings.ToLower(title[:1]) + title[1:], "title": title}
	return steps.Result{Outcome: steps.OK(), Output: r, Captures: captures}, nil
}

// approveRound records the round's approval, which the run's contracts gate
// just gave, in r and RoundFile.
func (m *milestoneRun) approveRound(r *Round) error {
	docs, a, ok, err := contract.RunApproved(m.in.RunDir)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the round's contracts gate recorded no approval: gate.contracts comes first")
	}
	r.Manifest, r.ManifestSHA256, r.Docs = a.Artifact, a.SHA256, []RoundDoc{}
	for _, d := range docs {
		if !d.Changed {
			continue
		}
		text, err := os.ReadFile(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(d.Path))) // #nosec G304 -- a contract document of the worktree
		if err != nil {
			return err
		}
		if contract.SHA256(text) != d.SHA256 {
			return m.refuse("undo the edit, so the gate shows the documents as approved, or approve them again when the gate opens",
				"%s changed after the round's approval at the contracts gate", d.Path)
		}
		rel := filepath.Join(RoundTemplates, d.SHA256)
		if err := os.MkdirAll(filepath.Join(m.in.RunDir, RoundTemplates), 0o700); err != nil {
			return err
		}
		if err := stateio.WriteFileDurable(filepath.Join(m.in.RunDir, rel), text); err != nil {
			return err
		}
		doc := RoundDoc{Path: d.Path, Role: d.Role, SHA256: d.SHA256, Template: filepath.ToSlash(rel), Later: []string{}}
		if ids, err := LaterIDs(string(text)); err != nil {
			doc.Problem = err.Error()
		} else {
			doc.Later = ids
		}
		r.Docs = append(r.Docs, doc)
	}
	if len(r.Docs) == 0 {
		// Nothing to merge: the manifest, which no branch takes, leaves the
		// worktree, so the first issue starts in a clean one.
		if err := contract.WriteSettled(m.in.RunDir, "the round changed no contract document"); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(r.Manifest))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	r.Approved = true
	return m.saveRound(*r)
}

// roundMerge is milestone.round_merge (J3b.8): it merges the round's pull
// request, which deliver.pr opened, before the first issue starts,
// whatever auto_merge says: the operator approved its text at the contracts
// gate. It merges at the head the run pushed, through the REST API with
// sha=<head>, and only when the merge leaves each document the round changed
// at its approved sha256 on the base branch. It reads the pull request first,
// so a resume never merges twice, and one merged by hand counts. Once merged,
// the approved documents are settled (contract.SettledFile), and the worktree
// goes back to origin/<base>, detached, for the first issue. Anything that
// keeps it from merging fails the step with its next action: no issue starts
// before the round is merged. A round with no pull request has nothing to
// merge. Captures: merged and pr.
func (m *milestoneRun) roundMerge(ctx context.Context) (steps.Result, error) {
	r, err := m.readRound()
	if err != nil {
		return steps.Result{}, err
	}
	result := func() (steps.Result, error) {
		captures := map[string]string{"merged": strconv.FormatBool(r.Merged()), "pr": ""}
		if r.PR != nil {
			captures["pr"] = strconv.Itoa(r.PR.Number)
		}
		return steps.Result{Outcome: steps.OK(), Output: r, Captures: captures}, nil
	}
	if !r.Needed || len(r.Docs) == 0 {
		return result()
	}
	if !r.Approved {
		return steps.Result{}, errors.New("the round is not approved: milestone.round_save comes first")
	}
	if r.Merged() {
		if err := m.leaveRound(ctx, &r); err != nil {
			return steps.Result{}, err
		}
		return result()
	}
	if r.PR == nil {
		// The pull request deliver.pr opened, at the head deliver.push
		// pushed, as the run's delivery ledger records them.
		led, err := deliver.ReadLedger(m.in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		if led.PR == nil || led.Pushed == "" {
			return steps.Result{}, errors.New("the round's pull request is not open yet: deliver.push and deliver.pr come first")
		}
		r.PR, r.Head = &PR{Number: led.PR.Number, URL: led.PR.URL}, led.Pushed
		if err := m.saveRound(r); err != nil {
			return steps.Result{}, err
		}
	}
	pr, err := m.viewPR(ctx, r.PR.Number)
	if err != nil {
		return steps.Result{}, err
	}
	if r.PR.URL == "" {
		r.PR.URL = pr.URL
	}
	resume := "then `" + m.resume() + "`, which merges it before the first issue starts"
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return m.roundMerged(ctx, &r, pr, result)
	case "CLOSED":
		return steps.Result{}, &refusal{
			reason: fmt.Sprintf("pull request #%d, with the contract changes the round approved, was closed without being merged; no issue starts before they are merged", pr.Number),
			next:   "reopen it on GitHub, " + resume,
		}
	}
	switch {
	case pr.HeadRefOid != r.Head:
		return steps.Result{}, &refusal{
			reason: fmt.Sprintf("pull request #%d, with the round's contract changes, is at %s, not at %s, the head the run pushed after their approval", pr.Number, short(pr.HeadRefOid), short(r.Head)),
			next:   fmt.Sprintf("put its branch %s back at %s, %s", r.Branch, short(r.Head), resume),
		}
	case pr.BaseRefName != m.target():
		return steps.Result{}, &refusal{
			reason: fmt.Sprintf("pull request #%d, with the round's contract changes, targets %s, not %s", pr.Number, pr.BaseRefName, m.target()),
			next:   "retarget it to " + m.target() + ", " + resume,
		}
	case pr.IsCrossRepository:
		return steps.Result{}, fmt.Errorf("pull request #%d comes from another repository, not the round's branch %s", pr.Number, r.Branch)
	}
	if err := m.roundAsApproved(ctx, r); err != nil {
		return steps.Result{}, err
	}
	method := m.settings.Runner.MergeMethod
	if method == "" {
		method = DefaultMergeMethod
	}
	r.Merge = &Merge{Head: r.Head, RequestedAt: m.clock.Now().UTC().Format(time.RFC3339)}
	if err := m.saveRound(r); err != nil {
		return steps.Result{}, err
	}
	_, mergeErr := m.gh.Write(ctx, "api", "-X", "PUT", "repos/"+m.ledger.Repo+"/pulls/"+strconv.Itoa(pr.Number)+"/merge",
		"-f", "sha="+r.Head, "-f", "merge_method="+method)
	if ctx.Err() != nil {
		return steps.Result{}, ctx.Err()
	}
	after, err := m.viewPR(ctx, pr.Number)
	if err != nil {
		return steps.Result{}, err
	}
	if strings.EqualFold(after.State, "merged") {
		return m.roundMerged(ctx, &r, after, result)
	}
	why := "GitHub did not merge it"
	if mergeErr != nil {
		why = strings.SplitN(strings.TrimSpace(mergeErr.Error()), "\n", 2)[0]
	}
	return steps.Result{}, &refusal{
		reason: fmt.Sprintf("pull request #%d, with the round's contract changes, was not merged at %s: %s; no issue starts before it is merged", pr.Number, short(r.Head), why),
		next:   "fix what GitHub reports, or merge it on GitHub, " + resume,
	}
}

// roundAsApproved refuses a merge of the round's pull request that would
// leave a document it changed other than approved on the base branch, as
// when the base branch changed it since the round drafted it.
func (m *milestoneRun) roundAsApproved(ctx context.Context, r Round) error {
	tree, _, err := m.mergeTree(ctx, r.PR.Number, r.Head)
	if err != nil {
		return &refusal{
			reason: fmt.Sprintf("the merge of pull request #%d, with the round's contract changes, can't be computed: %v", r.PR.Number, err),
			next:   "resolve its conflicts with " + m.target() + " on GitHub, then end this run with `prodcaptain abandon " + m.in.RunID() + "` and start a new one, whose round shows the documents as they are then",
		}
	}
	var changed []string
	for _, d := range r.Docs {
		text, _, ok, err := m.treeFile(ctx, tree, d.Path)
		if err != nil {
			return err
		}
		if !ok || contract.SHA256([]byte(text)) != d.SHA256 {
			changed = append(changed, d.Path)
		}
	}
	if len(changed) > 0 {
		return &refusal{
			reason: fmt.Sprintf("%s changed on %s since the round's approval, so merging pull request #%d would leave other text than the operator approved", strings.Join(changed, ", "), m.target(), r.PR.Number),
			next:   "close pull request #" + strconv.Itoa(r.PR.Number) + ", end this run with `prodcaptain abandon " + m.in.RunID() + "`, and start a new one, whose round shows the documents as they are then",
		}
	}
	return nil
}

// roundMerged records the round's merge GitHub reports, settles its approved
// documents and puts the worktree back at origin/<base>.
func (m *milestoneRun) roundMerged(ctx context.Context, r *Round, pr livePR, result func() (steps.Result, error)) (steps.Result, error) {
	if r.Merge == nil || r.Merge.Head != pr.HeadRefOid {
		r.Merge = &Merge{Head: pr.HeadRefOid, By: "outside"}
	} else {
		r.Merge.By = "runner"
	}
	if pr.MergeCommit != nil {
		r.Merge.Commit = pr.MergeCommit.Oid
	}
	if err := m.saveRound(*r); err != nil {
		return steps.Result{}, err
	}
	if err := m.leaveRound(ctx, r); err != nil {
		return steps.Result{}, err
	}
	return result()
}

// leaveRound settles the round's merged documents (contract.SettledFile), so
// the base branch's later changes to them never take the run back to its
// gate, and puts the worktree at origin/<base> for the first issue.
func (m *milestoneRun) leaveRound(ctx context.Context, r *Round) error {
	if r.Left {
		return nil
	}
	if err := contract.WriteSettled(m.in.RunDir, fmt.Sprintf("merged to %s in pull request #%d", m.target(), r.PR.Number)); err != nil {
		return err
	}
	if _, err := m.toBase(ctx, "the first issue starts at origin/"+m.target()); err != nil {
		return err
	}
	r.Left = true
	return m.saveRound(*r)
}

// errConflicts is a merge that doesn't apply cleanly.
var errConflicts = errors.New("it has conflicts")

// mergeTree is the tree the merge of pull request number at head into
// origin/<base> would leave, computed in git without touching the worktree,
// with the base branch's commit it was computed from.
func (m *milestoneRun) mergeTree(ctx context.Context, number int, head string) (tree, base string, err error) {
	branch := m.target()
	tracking := "refs/remotes/origin/" + branch
	fetch := []string{"fetch", "--quiet", "--no-tags", "origin", "+refs/heads/" + branch + ":" + tracking}
	if _, err := m.git.Run(ctx, "cat-file", "-e", head+"^{commit}"); err != nil {
		fetch = append(fetch, "refs/pull/"+strconv.Itoa(number)+"/head")
	}
	if _, err := m.git.Run(ctx, fetch...); err != nil {
		return "", "", err
	}
	if base, err = m.git.Run(ctx, "rev-parse", "--verify", tracking+"^{commit}"); err != nil {
		return "", "", err
	}
	base = strings.TrimSpace(base)
	out, err := m.git.Run(ctx, "merge-tree", "--write-tree", "--no-messages", base, head)
	if err != nil {
		var gitErr *gitx.Error
		if errors.As(err, &gitErr) && strings.TrimSpace(gitErr.Stderr) == "" {
			return "", "", errConflicts // exit 1, with the conflicts on stdout
		}
		return "", "", err
	}
	tree, _, _ = strings.Cut(strings.TrimSpace(out), "\n")
	return tree, base, nil
}

// treeFile is the text of the file at path in tree, with its git blob; ok is
// false when tree has none.
func (m *milestoneRun) treeFile(ctx context.Context, tree, path string) (text, blob string, ok bool, err error) {
	out, err := m.git.Run(ctx, "ls-tree", "-z", tree, "--", path)
	if err != nil {
		return "", "", false, err
	}
	// "<mode> blob <oid>\t<path>"
	meta, _, found := strings.Cut(strings.TrimSuffix(out, "\x00"), "\t")
	fields := strings.Fields(meta)
	if !found || len(fields) != 3 || fields[1] != "blob" {
		return "", "", false, nil
	}
	if text, err = m.git.Run(ctx, "cat-file", "blob", fields[2]); err != nil {
		return "", "", false, err
	}
	return text, fields[2], true, nil
}

// covered tells whether each contract document of docs, as the merge of
// pull request number at head would leave it on the base branch, meets one
// of the two rules that merge it with no approval of its own (J3b.4):
//
//   - it only fills in parts the round marked to be filled in later (J3b.8,
//     Fills): the round's approval, kept in the run folder, covers it;
//   - it is the profile's architecture, whose text on the base branch is
//     approved, and the merge only adds lines that describe the issue
//     (ADR-027, Describes): the rule the operator set once covers it.
//
// Each document's approval is then recorded at its new revision
// (contract.RecordFilled), with the rule that covers it, so later runs that
// cite it find it approved; filled and described are the documents of each
// rule. Otherwise why says, for each document, what keeps it from both,
// starting with "; ". A check it can't make, such as an approval it can't
// record, is err: the pull request then waits too.
func (m *milestoneRun) covered(ctx context.Context, number int, head string, docs []string) (filled, described []string, why string, err error) {
	r, found, err := ReadRound(m.in.RunDir)
	if err != nil {
		return nil, nil, "", err
	}
	if !found || !r.Approved {
		return nil, nil, "; the run's round approved nothing, so neither its approval nor ADR-027's rule covers it", nil
	}
	// What the round's approval is of: its manifest, or, for a round that
	// changed nothing and so had no gate, the lists the operator accepted.
	round, round256 := r.Manifest, r.ManifestSHA256
	if round == "" {
		round, round256 = r.lists(), r.ListsSHA256
	}
	tree, base, err := m.mergeTree(ctx, number, head)
	if err != nil {
		return nil, nil, "; its merge can't be computed, so whether the round's approval or ADR-027's rule covers it can't be told: " + err.Error(), nil
	}
	home, found := runs.HomeOf(m.in.RunDir)
	if !found {
		return nil, nil, "", fmt.Errorf("the run folder %s is not in a ProdCaptain home", m.in.RunDir)
	}
	schemas, err := handoff.Content(m.in.RunDir)
	if err != nil {
		return nil, nil, "", err
	}
	var approved contract.Approved
	var fills, descs []contract.FilledDoc
	var whys []string
	for _, path := range docs {
		text, blob, present, err := m.treeFile(ctx, tree, path)
		if err != nil {
			return nil, nil, "", err
		}
		if !present {
			whys = append(whys, "it deletes "+path)
			continue
		}
		role, _ := contract.RoleOf(m.project, path)
		doc := contract.FilledDoc{Role: role, Path: path, SHA256: contract.SHA256([]byte(text)), GitBlob: blob}
		fill := m.fillsRound(r, path, text)
		if fill == "" {
			fills = append(fills, doc)
			continue
		}
		if approved == nil && role == "architecture" {
			if approved, err = contract.ReadApproved(ctx, m.git, schemas, contract.ApprovalsDir(home, m.run.Project)); err != nil {
				return nil, nil, "", err
			}
		}
		desc, err := m.describes(ctx, base, role, path, text, approved)
		if err != nil {
			return nil, nil, "", err
		}
		if desc == "" {
			descs = append(descs, doc)
			continue
		}
		whys = append(whys, fill+", and "+desc)
	}
	if len(whys) > 0 {
		return nil, nil, "; " + strings.Join(whys, "; "), nil
	}
	for _, set := range []struct {
		docs      []contract.FilledDoc
		described bool
		out       *[]string
	}{{fills, false, &filled}, {descs, true, &described}} {
		if len(set.docs) == 0 {
			continue
		}
		if _, err := contract.RecordFilled(ctx, m.git, schemas, home, m.run.Project, contract.Filled{
			Round: round, Round256: round256, RunID: m.in.RunID(), Base: base, Head: head, Docs: set.docs, Described: set.described,
		}); err != nil {
			return nil, nil, "", err
		}
		for _, d := range set.docs {
			*set.out = append(*set.out, d.Path)
		}
	}
	return filled, described, "", nil
}

// fillsRound says why text, the document at path as a merge would leave it,
// doesn't only fill in parts the round r marked to be filled in later
// (J3b.8, Fills): "" when it does.
func (m *milestoneRun) fillsRound(r Round, path, text string) string {
	d := r.doc(path)
	switch {
	case d == nil:
		return "the round did not approve " + path
	case !r.Merged():
		return "the round's pull request, which approved " + path + ", is not merged"
	}
	template, err := os.ReadFile(filepath.Join(m.in.RunDir, filepath.FromSlash(d.Template))) // #nosec G304 -- the run's own folder
	if err != nil {
		return "the round's approved text of " + path + " can't be read: " + err.Error()
	}
	if contract.SHA256(template) != d.SHA256 {
		return "the round's approved text of " + path + " is not the one it approved"
	}
	if err := Fills(string(template), text); err != nil {
		return path + " is not only filled in at the parts the round approved for later: " + err.Error()
	}
	return ""
}

// describes says why text, the document at path as the merge would leave it
// on the base branch at commit base, isn't an edit that only describes its
// issue (ADR-027, Describes): "" when it is. Only the profile's architecture
// document can be one, with its text at base approved, which approved says.
func (m *milestoneRun) describes(ctx context.Context, base, role, path, text string, approved contract.Approved) (string, error) {
	if role != "architecture" {
		return path + " is not the architecture, the one document to which ADR-027 lets an edit that only describes its issue be merged with no approval", nil
	}
	was, _, present, err := m.treeFile(ctx, base, path)
	if err != nil {
		return "", err
	}
	if !present {
		return path + " is not on " + m.target() + ", so ADR-027's rule, which compares it with its approved text there, can't cover it", nil
	}
	if approved.Record(path, contract.SHA256([]byte(was))) == "" {
		return path + " on " + m.target() + " is not at a revision the project approved, so ADR-027's rule can't cover it", nil
	}
	if err := Describes(was, text); err != nil {
		return path + " is not only described under ADR-027's rule: " + err.Error(), nil
	}
	return "", nil
}
