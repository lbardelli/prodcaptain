package deliver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"time"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// Local CI (J1.6, ADR-029): a run that pinned it posts its local result on
// the head it delivers, as the commit status profile.LocalCIContext. The
// status is GitHub's record of the result: it is on the exact commit, it
// says the run's checks passed on the operator's Mac, and it names the tree
// they ran on and the run. The repository's workflow reads it for a pull
// request from one of its own branches, in place of the hosted jobs that
// would run the same checks; a pull request from a fork never reads it. Only
// a head whose tree the run certified is ever posted, and only as passing:
// a head with no passing result has no status, which the workflow's gate
// refuses as missing.

// localCIDescriptionMax is the most GitHub keeps of a status's description.
const localCIDescriptionMax = 140

// localMode reports whether the run in runDir pinned Local CI. A run with no
// pins, as one a test makes, is on GitHub-hosted CI.
func localMode(runDir string) (bool, error) {
	pins, err := profile.ReadPins(runDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return pins.Effective().CIMode() == profile.CILocal, nil
}

// postLocal posts the run's passing local result on head, whose tree is tree
// and whose required checks the run certified, unless the ledger records it
// posted already. It reports whether it posted. A run on GitHub-hosted CI
// posts nothing.
func (d *delivery) postLocal(ctx context.Context, head, tree string) (bool, error) {
	local, err := localMode(d.in.RunDir)
	if err != nil || !local || d.ledger.LocalCI == head {
		return false, err
	}
	// A commit certified by the secret scan alone, as a setup run's saved
	// documents are, has no result to post: its pull request waits for a
	// run that certifies its head, as Review a PR does.
	if _, failed, err := (checks.Runner{Getenv: d.getenv}).Certify(d.in.RunDir, tree); err != nil || len(failed) > 0 {
		return false, err
	}
	description := fmt.Sprintf("Checks passed on the operator's Mac: tree %s, ProdCaptain run %s", shortSHA(tree), d.in.RunID())
	if len(description) > localCIDescriptionMax {
		description = description[:localCIDescriptionMax]
	}
	if _, err := d.gh.Write(ctx, "api", "--method", "POST", "repos/"+d.repo+"/statuses/"+head,
		"-f", "state=success", "-f", "context="+profile.LocalCIContext, "-f", "description="+description); err != nil {
		return false, err
	}
	d.written()
	d.ledger.LocalCI = head
	return true, d.record()
}

// rerunGates runs again the failed jobs of head's pull request workflow runs:
// a gate that ran before the local result was posted failed for want of it.
// Running them is a use of GitHub-hosted CI, which the project must allow
// (J1.8): without hosted_ci, nothing runs, and the run records an
// outstanding requirement and returns its refusal.
func (d *delivery) rerunGates(ctx context.Context, head string) (*lima.Refusal, error) {
	data, err := d.gh.Read(ctx, "api", "repos/"+d.repo+"/actions/runs?head_sha="+head+"&event=pull_request&status=failure&per_page=100")
	if err != nil {
		return nil, err
	}
	var failed struct {
		WorkflowRuns []struct {
			ID int64 `json:"id"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(data, &failed); err != nil {
		return nil, fmt.Errorf("the workflow runs of %s: %w", head, err)
	}
	if len(failed.WorkflowRuns) == 0 {
		return nil, nil
	}
	p, err := profile.Load(d.home, d.project)
	if err != nil {
		return nil, err
	}
	perm, err := p.Permissions()
	if err != nil {
		return nil, err
	}
	if !perm.Allows(profile.UseHostedCI) {
		ref := checks.NeedsPermission(profile.UseHostedCI, "the pull request's gate on "+shortSHA(head)+
			" failed before its local result was posted, and running its failed jobs again uses GitHub-hosted CI")
		ref.Next += ", or run the failed jobs again on GitHub yourself"
		wait := checks.Delivery{Run: d.in.RunID(), Since: time.Now().UTC()}
		if run, err := runs.ReadRun(d.in.RunDir); err == nil {
			wait.Issue = run.Params["issue"]
		}
		q := checks.Requirement{Text: ref.Reason + "; " + ref.Next + ".", Check: checks.HostedCICheck, Permission: profile.UseHostedCI}
		if err := checks.RecordNeed(d.home, d.project, q, wait); err != nil {
			return nil, err
		}
		return ref, nil
	}
	for _, r := range failed.WorkflowRuns {
		if _, err := d.gh.Write(ctx, "api", "--method", "POST", "repos/"+d.repo+"/actions/runs/"+strconv.FormatInt(r.ID, 10)+"/rerun-failed-jobs"); err != nil {
			return nil, err
		}
		d.written()
	}
	return nil, nil
}

// shortSHA is a commit or tree's first 12 characters.
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// LocalResult is review.readiness's part of Local CI: when the run pinned it,
// it posts the passing local result on head, the pull request's head whose
// tree, tree, the run's checks certified, unless the run posted it already,
// as deliver.push does for the heads it pushes. A gate that ran before the
// post, by push or here, as for a pull request the run reviewed and pushed
// nothing to (J4), failed for want of it: once per head, the head's failed
// jobs are run again, so its gate reads the result. The ledger records the
// rerun only once it succeeded, so a rerun that fails fails readiness with
// the next action to take, and the resume runs it again. A project that
// doesn't allow hosted_ci fails readiness the same way, its outstanding
// requirement the reason, until it is allowed or no failed job is left; the
// requirement then no longer holds the run.
func (d Deliverer) LocalResult(ctx context.Context, in steps.Input, head, tree string) (steps.Outcome, error) {
	if local, err := localMode(in.RunDir); err != nil || !local {
		return steps.OK(), err
	}
	res, err := d.step(func(dl *delivery, ctx context.Context) (steps.Result, error) {
		if _, err := dl.postLocal(ctx, head, tree); err != nil {
			return steps.Result{}, err
		}
		if dl.ledger.LocalCI != head || dl.ledger.LocalCIRerun == head {
			return steps.Result{Outcome: steps.OK()}, nil
		}
		refused, err := dl.rerunGates(ctx, head)
		if err != nil {
			return steps.Result{}, err
		}
		if refused != nil {
			return steps.Result{Outcome: steps.Failed(refused.Reason, refused.Next+"; then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		if err := checks.ForgetNeed(dl.home, dl.project, checks.HostedCICheck, in.RunID()); err != nil {
			return steps.Result{}, err
		}
		dl.ledger.LocalCIRerun = head
		return steps.Result{Outcome: steps.OK()}, dl.record()
	})(ctx, in)
	return res.Outcome, err
}
