package intake

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/steps"
)

// checkReview is intake.check_review (ports OldFactory intake.go:1216-1239): the
// plan review at with.review must name the plan at with.plan by its current
// sha256, in its frontmatter's plan_sha256, with verdict: pass. A review of
// another revision, or with any other verdict, fails the step, with the next
// action: review the plan again. Captures, on every outcome: pass, and
// plan_sha256, the plan's sha256 when it passed.
func (n *intake) checkReview() (steps.Result, error) {
	plan, review := n.in.With["plan"], n.in.With["review"]
	if !localPath(plan) || !localPath(review) {
		return steps.Result{}, fmt.Errorf("with.plan %q and with.review %q must be paths inside the worktree", plan, review)
	}
	text, err := os.ReadFile(n.abs(plan)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fail("there is no plan at "+plan, n.resume("write the plan to "+plan))
	}
	if err != nil {
		return steps.Result{}, err
	}
	sum := contract.SHA256(text)
	again := "run implementation-plan-review on " + plan + " in a fresh session and save the review to " + review
	reviewed, err := os.ReadFile(n.abs(review)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fail("there is no review of "+plan+" at "+review, n.resume(again))
	}
	if err != nil {
		return steps.Result{}, err
	}
	at, err := publish.Frontmatter(string(reviewed), "plan_sha256")
	switch {
	case err != nil:
		return steps.Result{}, fail("the review "+review+" names no single plan_sha256: "+err.Error(), n.resume(again))
	case at == "":
		return steps.Result{}, fail("the review "+review+" names no plan_sha256 in its frontmatter", n.resume(again))
	case at != sum:
		return steps.Result{}, fail(fmt.Sprintf("the plan changed after its review: %s reviewed sha256 %s, now %s", plan, short(at), short(sum)), n.resume(again))
	}
	if v, err := publish.Frontmatter(string(reviewed), "verdict"); err != nil {
		return steps.Result{}, fail("the review "+review+" names no single verdict: "+err.Error(), n.resume(again))
	} else if v != "pass" {
		return steps.Result{}, fail(fmt.Sprintf("the review %s has verdict %q, not pass: a plan with a Blocker goes no further", review, v),
			n.resume("fix the plan until no Blocker remains, then "+again))
	}
	return ok(map[string]string{"pass": "true", "plan_sha256": sum}, map[string]any{"plan": plan, "review": review, "plan_sha256": sum}), nil
}

// localPath reports whether p is a path inside the worktree.
func localPath(p string) bool {
	return p != "" && filepath.IsLocal(filepath.FromSlash(p))
}
