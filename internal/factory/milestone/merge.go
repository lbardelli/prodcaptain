package milestone

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/steps"
)

// livePR is a pull request as GitHub has it now.
type livePR struct {
	Number            int    `json:"number"`
	URL               string `json:"url"`
	State             string `json:"state"`
	HeadRefOid        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	HeadRefName       string `json:"headRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	MergeCommit       *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

// viewPR reads pull request number of the profile's repository.
func (m *milestoneRun) viewPR(ctx context.Context, number int) (livePR, error) {
	var pr livePR
	out, err := m.gh.Read(ctx, "pr", "view", strconv.Itoa(number), "--repo", m.ledger.Repo,
		"--json", "number,url,state,headRefOid,headRefName,baseRefName,isCrossRepository,mergeCommit")
	if err != nil {
		return pr, err
	}
	if err := json.Unmarshal(out, &pr); err != nil || pr.Number != number {
		return pr, fmt.Errorf("gh pr view %d printed no pull request", number)
	}
	return pr, nil
}

// merged records that pr, the item's pull request, is merged: by the runner
// when it asked GitHub to merge it at that head, else by someone else.
func (m *milestoneRun) merged(it *Item, pr livePR) {
	if it.Merge == nil || it.Merge.Head != pr.HeadRefOid {
		it.Merge = &Merge{Head: pr.HeadRefOid, By: "outside"}
	} else {
		it.Merge.By = "runner"
	}
	if pr.MergeCommit != nil {
		it.Merge.Commit = pr.MergeCommit.Oid
	}
	it.State = StateMerged
}

// mergedElsewhere is why the item isn't delivered when pr, its pull request,
// was retargeted and merged into a branch other than the run's target.
func (m *milestoneRun) mergedElsewhere(it *Item, pr livePR) string {
	return fmt.Sprintf("pull request #%d of #%d was merged into %s, not %s, so its change is not in the milestone", pr.Number, it.Issue, pr.BaseRefName, m.target())
}

// ApproveMergeCommand is the command of Approve and merge for pull request
// pr (J3b.7): the contracts gate for the contract documents it changes, then
// its merge at the head the gate shows.
func ApproveMergeCommand(pr int) string {
	return "prodcaptain run approve-contracts pr=" + strconv.Itoa(pr)
}

// merge is milestone.merge (J3b.4), which the workflow runs only with
// auto-merge on: it merges the item's pull request through the REST API at
// the head its child's readiness approved, with sha=<head>, so GitHub merges
// that head or nothing (OldFactory milestone.go:903-1054). It never uses GitHub's
// auto-merge, and never stops the run (ADR-021):
//
//   - A pull request that changes a contract document, the profile's
//     context.docs or a file under its adr_dir, whichever step made the
//     edit, is not merged: the issue waits for approval (J3b.7). So does
//     one whose changed files can't be listed (ADR-020). The exceptions are
//     a pull request whose each contract document only fills in the parts
//     the round marked to be filled in later, or, for the architecture, only
//     adds lines that describe its issue (covered): the round's approval or
//     ADR-027's rule covers it, and it is merged (J3b.8, #288), and the
//     ledger lists each such document. When that can't be told, as when the
//     check fails, it waits for approval too.
//   - A pull request whose head moved since readiness, that targets another
//     base, comes from another repository, or that GitHub refuses to merge,
//     is not merged: the issue stays ready to merge, with the reason.
//   - One closed without being merged sets the issue aside.
//
// It reads the pull request first: one merged already, by the runner or by
// hand, is recorded and not merged again (P15), so a resume never merges
// twice. A skipped, set-aside or waiting issue has nothing to merge. With:
// issue. Captures: issue, state, pr and merged.
func (m *milestoneRun) merge(ctx context.Context) (steps.Result, error) {
	it, err := m.picked()
	if err != nil {
		return steps.Result{}, err
	}
	notMerged := map[string]string{"merged": "false"}
	switch it.State {
	case StateMerged:
		return itemResult(it, map[string]string{"merged": "true"}), nil
	case StateSkipped, StateSetAside, StateWaitingApproval:
		return itemResult(it, notMerged), nil
	case StateDelivering:
		return steps.Result{}, fmt.Errorf("#%d is not delivered yet: milestone.deliver comes first", it.Issue)
	}
	if it.Reason != "" {
		return itemResult(it, notMerged), nil // left ready to merge, with why
	}
	pr, err := m.viewPR(ctx, it.PR.Number)
	if err != nil {
		return steps.Result{}, err
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		if pr.BaseRefName != m.target() {
			it.State, it.Reason = StateSetAside, m.mergedElsewhere(it, pr)
			it.Next = "bring its change to " + m.target() + " with a new pull request"
			return m.leftUnmerged(it)
		}
		return m.recordMerged(it, pr)
	case "CLOSED":
		it.State = StateSetAside
		it.Reason = fmt.Sprintf("pull request #%d of #%d was closed without being merged", pr.Number, it.Issue)
		it.Next = fmt.Sprintf("reopen pull request #%d and merge it by hand, or deliver #%d again with a new milestone run", pr.Number, it.Issue)
		return m.leftUnmerged(it)
	}
	byHand := fmt.Sprintf("review pull request #%d and merge it by hand", pr.Number)
	ready := func(format string, a ...any) (steps.Result, error) {
		it.Reason, it.Next = fmt.Sprintf(format, a...), byHand
		return m.leftUnmerged(it)
	}
	switch {
	case pr.HeadRefOid != it.Head:
		return ready("pull request #%d of #%d is at %s, not at %s, the head its readiness approved: a head that moved since readiness is not merged",
			pr.Number, it.Issue, short(pr.HeadRefOid), short(it.Head))
	case pr.BaseRefName != m.target():
		return ready("pull request #%d of #%d targets %s, not %s", pr.Number, it.Issue, pr.BaseRefName, m.target())
	case pr.IsCrossRepository:
		return ready("pull request #%d of #%d comes from another repository", pr.Number, it.Issue)
	}
	waits := func(format string, a ...any) (steps.Result, error) {
		it.State = StateWaitingApproval
		it.Reason = fmt.Sprintf(format, a...)
		it.Next = fmt.Sprintf("Approve and merge: `%s`", ApproveMergeCommand(pr.Number))
		return m.leftUnmerged(it)
	}
	// A list it can't read, like a contract document, waits for approval
	// (ADR-020): Approve and merge reads the merge's changes itself.
	files, err := m.changedFiles(ctx, pr.Number, it.Head)
	if err != nil {
		return waits("the files pull request #%d of #%d changes can't be listed, so whether it changes a contract document can't be told: %v", pr.Number, it.Issue, err)
	}
	if docs := m.contractDocs(files); len(docs) > 0 {
		// Only filling in what the round approved for later (J3b.8), or only
		// adding lines that describe the issue to the architecture
		// (ADR-027), needs no other approval. One whose check fails, like
		// one whose files can't be listed, waits for approval: the run goes
		// on (J3b.4).
		filled, described, why, err := m.covered(ctx, pr.Number, it.Head, docs)
		if err != nil {
			if ctx.Err() != nil {
				return steps.Result{}, ctx.Err()
			}
			filled, described = nil, nil
			why = "; whether the round's approval or ADR-027's rule covers it can't be told: " + err.Error()
		}
		if len(filled)+len(described) == 0 {
			return waits("pull request #%d of #%d changes the contract documents %s, which need approval before it is merged%s", pr.Number, it.Issue, strings.Join(docs, ", "), why)
		}
		it.Filled, it.Described = filled, described
	}
	method := m.settings.Runner.MergeMethod
	if method == "" {
		method = DefaultMergeMethod
	}
	it.Merge = &Merge{Head: it.Head, RequestedAt: m.clock.Now().UTC().Format(time.RFC3339)}
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	// The REST merge merges now, at the approved head, or GitHub refuses it:
	// unlike gh pr merge, it never queues a deferred merge.
	_, mergeErr := m.gh.Write(ctx, "api", "-X", "PUT", "repos/"+m.ledger.Repo+"/pulls/"+strconv.Itoa(pr.Number)+"/merge",
		"-f", "sha="+it.Head, "-f", "merge_method="+method)
	if ctx.Err() != nil {
		return steps.Result{}, ctx.Err()
	}
	after, err := m.viewPR(ctx, pr.Number)
	if err != nil {
		return steps.Result{}, err
	}
	if strings.EqualFold(after.State, "merged") {
		if after.BaseRefName != m.target() {
			it.State, it.Reason = StateSetAside, m.mergedElsewhere(it, after)
			it.Next = "bring its change to " + m.target() + " with a new pull request"
			return m.leftUnmerged(it)
		}
		return m.recordMerged(it, after)
	}
	why := "GitHub did not merge it"
	if mergeErr != nil {
		why = strings.SplitN(strings.TrimSpace(mergeErr.Error()), "\n", 2)[0]
	}
	it.Next = "fix what GitHub reports, or " + byHand
	it.Reason = fmt.Sprintf("pull request #%d of #%d was not merged at %s: %s", pr.Number, it.Issue, short(it.Head), why)
	return m.leftUnmerged(it)
}

// leftUnmerged records the item, which the run leaves unmerged with its
// reason and next action, and is the step's result: the run goes on.
func (m *milestoneRun) leftUnmerged(it *Item) (steps.Result, error) {
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return itemResult(it, map[string]string{"merged": "false"}), nil
}

// changedFiles are the files pull request number changes at head, against
// its merge base with origin/<base>, a rename counted as both its paths
// (ADR-020). The head is fetched from the pull request when the worktree
// doesn't have it.
func (m *milestoneRun) changedFiles(ctx context.Context, number int, head string) ([]string, error) {
	base := m.target()
	tracking := "refs/remotes/origin/" + base
	fetch := []string{"fetch", "--quiet", "--no-tags", "origin", "+refs/heads/" + base + ":" + tracking}
	if _, err := m.git.Run(ctx, "cat-file", "-e", head+"^{commit}"); err != nil {
		fetch = append(fetch, "refs/pull/"+strconv.Itoa(number)+"/head")
	}
	if _, err := m.git.Run(ctx, fetch...); err != nil {
		return nil, err
	}
	if _, err := m.git.Run(ctx, "cat-file", "-e", head+"^{commit}"); err != nil {
		return nil, fmt.Errorf("the head %s is not on origin", short(head))
	}
	mergeBase, err := m.git.Run(ctx, "merge-base", tracking, head)
	if err != nil {
		return nil, err
	}
	out, err := m.git.Run(ctx, "diff", "--name-only", "-z", "--no-renames", strings.TrimSpace(mergeBase), head)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// contractDocs are the files of files that are the project's contract
// documents: its context.docs, and the files under its adr_dir.
func (m *milestoneRun) contractDocs(files []string) []string {
	var docs []string
	for _, f := range files {
		if _, ok := contract.RoleOf(m.project, f); ok {
			docs = append(docs, f)
		}
	}
	return docs
}

// recordMerged records the merge GitHub reports, and is the step's result.
func (m *milestoneRun) recordMerged(it *Item, pr livePR) (steps.Result, error) {
	m.merged(it, pr)
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return itemResult(it, map[string]string{"merged": "true"}), nil
}

// short is a commit's first 12 hex digits.
func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
