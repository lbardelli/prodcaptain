package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

// The round (J3b.8, ADR-023): before the first issue, the run drafts the
// contract changes the milestone's eligible issues need, asks the operator
// about each journey they serve in one interactive step, approves them at the
// contracts gate, and merges them to the base branch in one pull request.
// Every issue then works from the approved contracts. milestone.round decides
// whether there is one, milestone.round_save keeps its approval in the run
// folder, and milestone.round_merge merges its pull request; between them run
// the workflow's own steps: the designer's interactive step, contract.manifest,
// gate.contracts and the deliver steps.
const (
	RoundName      = "milestone.round"
	RoundSaveName  = "milestone.round_save"
	RoundMergeName = "milestone.round_merge"
)

// RoundFile is the round, in the run folder; RoundTemplates is the folder,
// in the run folder, that keeps the text of each document it approved;
// RoundInput is what the round's designer reads, in the agents' run folder
// of the worktree, which git ignores.
const (
	RoundFile      = "round.json"
	RoundTemplates = "round"
	RoundInput     = "milestone-round.json"
)

// The report's results that put an issue in the round.
var roundResults = []string{"contract_approval", "unclear"}

// Round is RoundFile: whether the run has a round, and why not; the issues
// in it; once approved, the documents it changed, each with its approved
// text kept in the run folder; and its pull request and merge.
type Round struct {
	V int `json:"v"`
	// Needed is false when no eligible issue needs a contract change or is
	// unclear, or the report is missing: Why then says so, and the run
	// starts delivering with no round.
	Needed bool         `json:"needed"`
	Why    string       `json:"why,omitempty"`
	Issues []RoundIssue `json:"issues"`
	// Base is origin/<base>'s commit the round drafted at, Branch its pull
	// request's branch, Slug its manifest's name and Input the designer's
	// input, a worktree path.
	Base   string `json:"base,omitempty"`
	Branch string `json:"branch,omitempty"`
	Slug   string `json:"slug,omitempty"`
	Input  string `json:"input,omitempty"`
	// Approved is true once the contracts gate approved the round's
	// manifest, Manifest at ManifestSHA256.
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

// RoundIssue is an issue of the round, with the report's result and why.
type RoundIssue struct {
	Issue  int    `json:"issue"`
	Title  string `json:"title"`
	Result string `json:"result"`
	Why    string `json:"why"`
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
}

type roundInputIssue struct {
	inputIssue
	Result string `json:"result"`
	Why    string `json:"why"`
}

// notSlug is what a manifest's slug can't hold.
var notSlug = regexp.MustCompile(`[^a-z0-9-]+`)

// round is milestone.round (J3b.8), after the report: it decides whether the
// run opens a round before the first issue, from the report's results. Its
// issues are the open issues the report says will need a contract approval
// or are unclear, among those the run may deliver: not labelled to be
// excluded, at a ready Project Status, and with no open pull request from an
// earlier run. An issue blocked by another one of them is in it: it becomes
// eligible in the same run. With none, or with no valid report, there is no
// round, and RoundFile says why. Otherwise it puts the worktree at
// origin/<base>, detached, where each issue starts, and writes RoundInput for
// the designer. A resume reads the decision RoundFile recorded. Captures:
// needed, ask (true until the gate approved the round), input,
// base_git_sha, branch, slug and issues.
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
		"input": r.Input, "base_git_sha": r.Base, "branch": r.Branch, "slug": r.Slug, "issues": strings.Join(issues, ", ")}
	return steps.Result{Outcome: steps.OK(), Output: r, Captures: captures}, nil
}

// newRound decides the round, and records it.
func (m *milestoneRun) newRound(ctx context.Context) (Round, error) {
	none := func(why string) (Round, error) {
		r := Round{V: 1, Why: why}
		return r, m.saveRound(r)
	}
	noReport := ", so the run can't tell which issues need a contract change: it starts with no round, and a pull request that changes a contract document waits for Approve and merge (J3b.4)"
	report, ok, err := ReadReport(m.in.RunDir)
	switch {
	case err != nil:
		return none("the report on the issues can't be read (" + err.Error() + ")" + noReport)
	case !ok:
		return none("there is no report on the issues" + noReport)
	case report.Warning != "":
		return none("there is no report on the issues (" + report.Warning + ")" + noReport)
	}
	data, err := os.ReadFile(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(m.inputPath()))) // #nosec G304 -- the run's agents' folder
	if err != nil {
		return none("the issues the report read can't be read again (" + err.Error() + ")" + noReport)
	}
	var in reportInput
	if err := json.Unmarshal(data, &in); err != nil {
		return none("the issues the report read can't be read again (" + err.Error() + ")" + noReport)
	}
	var wanted []ReportIssue
	for _, i := range report.Issues {
		if slices.Contains(roundResults, i.Result) {
			wanted = append(wanted, i)
		}
	}
	if len(wanted) == 0 {
		return none("no open issue of the milestone needs a contract change or is unclear")
	}
	statuses, err := m.boardStatuses(ctx)
	if err != nil {
		return Round{}, err
	}
	earlier, err := m.openPRs(ctx)
	if err != nil {
		return Round{}, err
	}
	r := Round{V: 1, Needed: true}
	var inputs []roundInputIssue
	for _, w := range wanted {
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
		r.Issues = append(r.Issues, RoundIssue{Issue: w.Issue, Title: read.Title, Result: w.Result, Why: w.Why})
		inputs = append(inputs, roundInputIssue{inputIssue: read, Result: w.Result, Why: w.Why})
	}
	if len(r.Issues) == 0 {
		return none("no issue the run may deliver needs a contract change or is unclear")
	}
	if r.Base, err = m.toBase(ctx, "the round drafts the contract changes at origin/"+m.settings.GitHub.BaseBranch); err != nil {
		return Round{}, err
	}
	id := strings.ToLower(m.in.RunID())
	r.Slug = strings.Trim(notSlug.ReplaceAllString("milestone-"+strconv.Itoa(m.ledger.Milestone.Number)+"-"+id, "-"), "-")
	if len(r.Slug) > 63 {
		r.Slug = strings.TrimRight(r.Slug[:63], "-")
	}
	r.Branch = "docs/milestone-" + m.in.RunID()
	r.Input = filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(m.in.RunID())), RoundInput))
	input := roundInput{Repo: m.ledger.Repo, Milestone: m.ledger.Milestone, BaseBranch: m.settings.GitHub.BaseBranch, BaseSHA: r.Base,
		Issues: inputs, LaterMarkers: []string{LaterOpen, LaterEnd}}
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
	base := m.settings.GitHub.BaseBranch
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
// settled: its manifest leaves the worktree, and no pull request opens.
// Captures: pr (true while the round's pull request is to be opened and
// merged), carry (the files its branch takes: the changed documents and the
// manifest), changed (their number), subject and title.
func (m *milestoneRun) roundSave(ctx context.Context) (steps.Result, error) {
	r, err := m.readRound()
	if err != nil {
		return steps.Result{}, err
	}
	if r.Needed && !r.Approved {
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
	case pr.BaseRefName != m.settings.GitHub.BaseBranch:
		return steps.Result{}, &refusal{
			reason: fmt.Sprintf("pull request #%d, with the round's contract changes, targets %s, not %s", pr.Number, pr.BaseRefName, m.settings.GitHub.BaseBranch),
			next:   "retarget it to " + m.settings.GitHub.BaseBranch + ", " + resume,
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
			next:   "resolve its conflicts with " + m.settings.GitHub.BaseBranch + " on GitHub, then end this run with `prodcaptain abandon " + m.in.RunID() + "` and start a new one, whose round shows the documents as they are then",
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
			reason: fmt.Sprintf("%s changed on %s since the round's approval, so merging pull request #%d would leave other text than the operator approved", strings.Join(changed, ", "), m.settings.GitHub.BaseBranch, r.PR.Number),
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
	if err := contract.WriteSettled(m.in.RunDir, fmt.Sprintf("merged to %s in pull request #%d", m.settings.GitHub.BaseBranch, r.PR.Number)); err != nil {
		return err
	}
	if _, err := m.toBase(ctx, "the first issue starts at origin/"+m.settings.GitHub.BaseBranch); err != nil {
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
	branch := m.settings.GitHub.BaseBranch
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

// fillsRound tells whether each contract document of docs, as the merge of
// pull request number at head would leave it on the base branch, only fills
// in parts the round marked to be filled in later (J3b.8, Fills): the
// round's approval, kept in the run folder, then covers them, and is
// recorded for their new revisions (contract.RecordFilled), so later runs
// that cite them find them approved. Otherwise why says what it doesn't
// cover, starting with "; ".
func (m *milestoneRun) fillsRound(ctx context.Context, number int, head string, docs []string) (ok bool, why string, err error) {
	r, found, err := ReadRound(m.in.RunDir)
	if err != nil || !found || !r.Merged() {
		return false, "", err
	}
	tree, base, err := m.mergeTree(ctx, number, head)
	if err != nil {
		return false, "; its merge can't be computed, so whether it only fills in what the round approved for later can't be told: " + err.Error(), nil
	}
	var filled []contract.FilledDoc
	for _, path := range docs {
		d := r.doc(path)
		if d == nil {
			return false, "; the round did not approve " + path, nil
		}
		text, blob, present, err := m.treeFile(ctx, tree, path)
		if err != nil {
			return false, "", err
		}
		if !present {
			return false, "; it deletes " + path, nil
		}
		template, err := os.ReadFile(filepath.Join(m.in.RunDir, filepath.FromSlash(d.Template))) // #nosec G304 -- the run's own folder
		if err != nil {
			return false, "; the round's approved text of " + path + " can't be read: " + err.Error(), nil
		}
		if contract.SHA256(template) != d.SHA256 {
			return false, "; the round's approved text of " + path + " is not the one it approved", nil
		}
		if err := Fills(string(template), text); err != nil {
			return false, "; " + path + " is not only filled in at the parts the round approved for later: " + err.Error(), nil
		}
		filled = append(filled, contract.FilledDoc{Role: d.Role, Path: path, SHA256: contract.SHA256([]byte(text)), GitBlob: blob})
	}
	schemas, err := handoff.Content(m.in.RunDir)
	if err != nil {
		return false, "", err
	}
	home, found := runs.HomeOf(m.in.RunDir)
	if !found {
		return false, "", fmt.Errorf("the run folder %s is not in a ProdCaptain home", m.in.RunDir)
	}
	if _, err := contract.RecordFilled(ctx, m.git, schemas, home, m.run.Project, contract.Filled{
		Round: r.Manifest, Round256: r.ManifestSHA256, RunID: m.in.RunID(), Base: base, Head: head, Docs: filled,
	}); err != nil {
		return false, "", err
	}
	return true, "", nil
}
