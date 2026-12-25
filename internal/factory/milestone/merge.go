package milestone

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/steps"
)

// livePR is a pull request as GitHub has it now.
type livePR struct {
	Number            int    `json:"number"`
	URL               string `json:"url"`
	State             string `json:"state"`
	HeadRefOid        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	MergeCommit       *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

// viewPR reads pull request number of the profile's repository.
func (m *milestoneRun) viewPR(ctx context.Context, number int) (livePR, error) {
	var pr livePR
	out, err := m.gh.Read(ctx, "pr", "view", strconv.Itoa(number), "--repo", m.ledger.Repo,
		"--json", "number,url,state,headRefOid,baseRefName,isCrossRepository,mergeCommit")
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

// merge is milestone.merge (J3b.4), which the workflow runs only with
// auto-merge on: it merges the item's pull request through the REST API at
// the head its child's readiness approved, with sha=<head>, so GitHub merges
// that head or nothing (OldFactory milestone.go:903-1054). It never uses GitHub's
// auto-merge. A pull request whose head moved since readiness, that targets
// another base or comes from another repository, is not merged: the step
// fails, and merging it is the operator's.
//
// It reads the pull request first: one merged already, by the runner or by
// hand, is recorded and not merged again (P15), so a resume never merges
// twice. A skipped issue has nothing to merge. With: issue. Captures: issue,
// state, pr and merged.
func (m *milestoneRun) merge(ctx context.Context) (steps.Result, error) {
	it, err := m.picked()
	if err != nil {
		return steps.Result{}, err
	}
	switch it.State {
	case StateMerged:
		return itemResult(it, map[string]string{"merged": "true"}), nil
	case StateSkipped:
		return itemResult(it, map[string]string{"merged": "false"}), nil
	case StateDelivering:
		return steps.Result{}, fmt.Errorf("#%d is not delivered yet: milestone.deliver comes first", it.Issue)
	}
	pr, err := m.viewPR(ctx, it.PR.Number)
	if err != nil {
		return steps.Result{}, err
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return m.recordMerged(it, pr)
	case "CLOSED":
		return steps.Result{}, m.refuse(fmt.Sprintf("reopen pull request #%d", pr.Number),
			"pull request #%d of #%d was closed without being merged", pr.Number, it.Issue)
	}
	byHand := fmt.Sprintf("review pull request #%d and merge it by hand", pr.Number)
	switch {
	case pr.HeadRefOid != it.Head:
		return steps.Result{}, m.refuse(byHand, "pull request #%d of #%d is at %s, not at %s, the head its readiness approved: a head that moved since readiness is not merged",
			pr.Number, it.Issue, short(pr.HeadRefOid), short(it.Head))
	case pr.BaseRefName != m.settings.GitHub.BaseBranch:
		return steps.Result{}, m.refuse(byHand, "pull request #%d of #%d targets %s, not %s", pr.Number, it.Issue, pr.BaseRefName, m.settings.GitHub.BaseBranch)
	case pr.IsCrossRepository:
		return steps.Result{}, m.refuse(byHand, "pull request #%d of #%d comes from another repository", pr.Number, it.Issue)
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
		return m.recordMerged(it, after)
	}
	why := "GitHub did not merge it"
	if mergeErr != nil {
		why = strings.SplitN(strings.TrimSpace(mergeErr.Error()), "\n", 2)[0]
	}
	return steps.Result{}, m.refuse("fix what GitHub reports, or "+byHand,
		"pull request #%d of #%d was not merged at %s: %s", pr.Number, it.Issue, short(it.Head), why)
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
