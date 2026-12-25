package milestone

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// ChildWorkflow is the workflow of each child run.
const ChildWorkflow = "develop-issue"

// QuotaBackoff is the first wait on a child's quota park that names no reset
// time; each later one doubles it, up to 60 minutes (OldFactory milestone.go:852-897).
const QuotaBackoff = 15 * time.Minute

// QuotaDelay is the wait before retry n (from 0) of a child parked on quota
// with no reset time: 15, then 30, then 60 minutes for every later one.
func QuotaDelay(n int) time.Duration {
	return QuotaBackoff << min(max(n, 0), 2)
}

// deliver is milestone.deliver (J3b.2, J3b.3): it runs the child develop-issue
// run of the issue milestone.next picked, in this process, under the
// milestone run's worktree claim, which it lends the child (claim.Lend), and
// records the child's pull request once it completes at readiness.
//
//   - A child parked on quota is waited out: until the reset its CLI
//     reported, else for QuotaDelay, then resumed, up to
//     budgets.quota_retries waits; then the step fails. Stop cancels the
//     wait. Only a quota park is waited out (P18).
//   - A child left interrupted is resumed once.
//   - A child that fails, waits for a person, or is stopped, stops the run
//     with what the child needs, and the run's resume resumes the child.
//   - An abandoned child skips its issue: the run goes on without it.
//   - An issue closed on GitHub during its delivery stops the run, unless its
//     pull request was merged.
//
// A resume of the milestone run resumes a child that may resume, whatever
// stopped it: the operator's resume is the child's. With: issue. Captures:
// issue, state, pr and child.
func (m *milestoneRun) deliver(ctx context.Context) (steps.Result, error) {
	it, err := m.picked()
	if err != nil {
		return steps.Result{}, err
	}
	if it.State != StateDelivering {
		return itemResult(it, map[string]string{"child": it.Child}), nil
	}
	budget, err := m.budget("quota_retries")
	if err != nil {
		return steps.Result{}, err
	}
	if it.QuotaWaits >= budget {
		// The waits ran out, which failed the step: this is the operator's
		// resume, after the limit's reset.
		it.QuotaWaits = 0
	}
	dir, err := m.child(it)
	if err != nil {
		return steps.Result{}, err
	}
	resumed := true // by the operator: the first drive continues the child as it is
	var driveErr error
	for {
		info, err := m.children.Status(dir)
		if err != nil {
			return steps.Result{}, err
		}
		switch info.Status {
		case runs.Completed:
			return m.completed(ctx, it, dir)
		case runs.Abandoned:
			it.State, it.Reason = StateSkipped, "its run "+it.Child+" was abandoned"
			if err := m.save(); err != nil {
				return steps.Result{}, err
			}
			return itemResult(it, map[string]string{"child": it.Child}), nil
		case runs.Running:
			return steps.Result{Outcome: steps.Blocked(
				fmt.Sprintf("the run %s, which delivers #%d, runs in its own driver", it.Child, it.Issue),
				fmt.Sprintf("wait for it to end (`prodcaptain status %s`), then `%s`", it.Child, m.resume()))}, nil
		}
		if ctx.Err() != nil {
			return steps.Result{}, ctx.Err()
		}
		switch {
		case info.Park != nil && info.Park.Kind == model.ParkTerminal:
			return m.childWaits(it, info), nil
		case resumed:
		case info.Park != nil && info.Park.Kind == model.ParkQuota:
			if res, stop, err := m.quotaWait(ctx, it, info, budget); err != nil || stop {
				return res, err
			}
			if ctx.Err() != nil {
				return steps.Result{}, ctx.Err() // Stop cancels the wait
			}
		case info.Status == runs.Interrupted && it.Resumed < 1:
			it.Resumed++
			if err := m.save(); err != nil {
				return steps.Result{}, err
			}
		case info.Status == runs.Failed || info.Status == runs.Stopped || info.Status == runs.Interrupted:
			return m.childFailed(it, info, driveErr), nil
		default: // parked for a person
			return m.childWaits(it, info), nil
		}
		resumed = false
		_, driveErr = m.children.Drive(ctx, dir)
		if ctx.Err() != nil {
			return steps.Result{}, ctx.Err()
		}
	}
}

// child is the folder of the child run that delivers it: the one the ledger
// records, else a new one, which the ledger then records. Either way, the
// milestone run lends it its worktree claim first.
func (m *milestoneRun) child(it *Item) (string, error) {
	gitDir, err := claim.GitDir(m.in.ProjectRoot)
	if err != nil {
		return "", err
	}
	home, ok := runs.HomeOf(m.in.RunDir)
	if !ok {
		return "", fmt.Errorf("the run folder %s is not in a ProdCaptain home", m.in.RunDir)
	}
	if it.Child != "" {
		dir, err := runs.Find(home, it.Child)
		if err != nil {
			// This run can't go on without it: a new one delivers #N again.
			return "", &refusal{
				reason: fmt.Sprintf("the run %s, which delivers #%d, has no run folder: %v", it.Child, it.Issue, err),
				next:   m.readyNext() + m.in.AbandonThenRerun() + ", which delivers #" + strconv.Itoa(it.Issue) + " with a new run",
			}
		}
		return dir, claim.Lend(gitDir, m.in.RunID(), it.Child)
	}
	dir, err := m.children.Start(m.in.RunDir, it.Issue)
	if err != nil {
		return "", fmt.Errorf("start the run that delivers #%d: %w", it.Issue, err)
	}
	it.Child = filepath.Base(dir)
	if err := claim.Lend(gitDir, m.in.RunID(), it.Child); err != nil {
		return "", err
	}
	return dir, m.save()
}

// quotaWait waits out the child's quota park, as it records in the ledger:
// until the reset the park names, when it is to come, else for
// QuotaDelay(it.QuotaWaits). With budget waits made, it waits no more, and
// stop is true with the failed result.
func (m *milestoneRun) quotaWait(ctx context.Context, it *Item, info runs.Info, budget int) (res steps.Result, stop bool, err error) {
	if it.QuotaWaits >= budget {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("quota_retries_exhausted: the run %s, which delivers #%d, stopped on its account's usage limit after %d waits, its budgets.quota_retries: %s", it.Child, it.Issue, it.QuotaWaits, info.Park.Reason),
			fmt.Sprintf("check the account's usage; once its limit resets, `%s`, which resumes %s", m.resume(), it.Child)),
			Output: it}, true, nil
	}
	now := m.clock.Now()
	wait := QuotaDelay(it.QuotaWaits)
	if reset, ok := resetsAt(info.Park); ok && reset.After(now) {
		wait = reset.Sub(now)
	}
	it.QuotaWaits++
	it.RetryAt = now.Add(wait).UTC().Format(time.RFC3339)
	if err := m.save(); err != nil {
		return steps.Result{}, false, err
	}
	// A canceled wait is Stop's: the caller stops on ctx.
	_ = m.clock.Sleep(ctx, wait)
	return steps.Result{}, false, nil
}

// resetsAt is the reset time a quota park names.
func resetsAt(p *model.Park) (time.Time, bool) {
	data, err := json.Marshal(p.Data)
	if err != nil {
		return time.Time{}, false
	}
	var q runs.QuotaPark
	if json.Unmarshal(data, &q) != nil || q.ResetsAt == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, q.ResetsAt)
	return t, err == nil
}

// childWaits is the result of a child that waits for a person: the milestone
// run parks too, with what the child needs (childNext).
func (m *milestoneRun) childWaits(it *Item, info runs.Info) steps.Result {
	why, next := info.Status, "`prodcaptain status "+it.Child+"`"
	if info.Park != nil {
		why = info.Park.Reason
		if info.Park.Next != "" {
			next = info.Park.Next
		}
	}
	return steps.Result{
		Outcome: steps.Blocked(
			fmt.Sprintf("the run %s, which delivers #%d, waits (%s): %s", it.Child, it.Issue, info.Status, why),
			m.childNext(it, next)),
		Output: it,
	}
}

// childFailed is the result of a child that failed, was stopped, or was
// interrupted again: the milestone run fails with what the child needs
// (childNext, J3b.2).
func (m *milestoneRun) childFailed(it *Item, info runs.Info, driveErr error) steps.Result {
	why := info.Reason
	if why == "" && driveErr != nil {
		why = driveErr.Error()
	}
	if why == "" {
		why = "no reason was recorded"
	}
	if info.Status == runs.Interrupted {
		why = "it was interrupted again after the runner resumed it once"
	}
	next := "see what it needs with `prodcaptain status " + it.Child + "`"
	if info.Next != "" {
		next = info.Next
	}
	return steps.Result{
		Outcome: steps.Failed(
			fmt.Sprintf("the run %s, which delivers #%d, is %s: %s", it.Child, it.Issue, info.Status, why),
			m.childNext(it, next)),
		Output: it,
	}
}

// childNext is the next action of a milestone run its child stopped: the
// child's own next, next, then how the milestone run goes on. The milestone
// run's resume goes on with the child as it is; a child that next abandons
// or reruns is abandoned instead, and the resume goes on without its issue.
// A rerun of it, a run on its own, waits for this run to release the
// worktree, which it holds until it ends.
func (m *milestoneRun) childNext(it *Item, next string) string {
	return fmt.Sprintf("for %s: %s. If that keeps %s, `%s` goes on with it. "+
		"If it abandons or reruns %s, or to go on without #%d: abandon %s with `prodcaptain abandon %s` and don't rerun it yet, then `%s`, which goes on without #%d; "+
		"once this run has released the worktree (it completed, or you abandoned it), `prodcaptain rerun %s` delivers #%d",
		it.Child, next, it.Child, m.resume(),
		it.Child, it.Issue, it.Child, it.Child, m.resume(), it.Issue,
		it.Child, it.Issue)
}

// completed records what the completed child delivered: its pull request, at
// the head its readiness approved. An issue closed on GitHub meanwhile stops
// the run, unless its pull request is merged.
func (m *milestoneRun) completed(ctx context.Context, it *Item, dir string) (steps.Result, error) {
	ready, err := readReadiness(dir)
	if err != nil {
		// A completed run is never abandoned, and a resume reads the same
		// folder: only a new milestone run goes on, once #N is closed.
		return steps.Result{}, &refusal{
			reason: fmt.Sprintf("the run %s, which delivers #%d, completed with no pull request at readiness: %v", it.Child, it.Issue, err),
			next: fmt.Sprintf("see what %s left with `prodcaptain status %s`; deliver #%d by hand and close it; %sthen %s, which no longer picks #%d",
				it.Child, it.Child, it.Issue, m.readyNext(), m.in.AbandonThenRerun(), it.Issue),
		}
	}
	it.PR, it.Head = &PR{Number: ready.PR.Number, URL: ready.PR.URL}, *ready.HeadSHA
	state, err := m.issueState(ctx, m.ledger.Repo, it.Issue)
	if err != nil {
		return steps.Result{}, err
	}
	if state == "closed" {
		pr, err := m.viewPR(ctx, it.PR.Number)
		if err != nil {
			return steps.Result{}, err
		}
		if !strings.EqualFold(pr.State, "merged") {
			if err := m.save(); err != nil {
				return steps.Result{}, err
			}
			return steps.Result{}, &refusal{
				reason: fmt.Sprintf("#%d was closed on GitHub during its delivery; its pull request #%d stays open", it.Issue, it.PR.Number),
				next:   fmt.Sprintf("reopen #%d, then `%s`; or close pull request #%d and end this run with `prodcaptain abandon %s`", it.Issue, m.resume(), it.PR.Number, m.in.RunID()),
			}
		}
		m.merged(it, pr)
	} else {
		it.State = StateReady
	}
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return itemResult(it, map[string]string{"child": it.Child}), nil
}

// readReadiness reads the readiness record of the completed child in dir:
// ready, with its pull request and head.
func readReadiness(dir string) (review.Summary, error) {
	var s review.Summary
	data, err := os.ReadFile(filepath.Join(dir, review.ReadinessFile)) // #nosec G304 -- the child's run folder
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", review.ReadinessFile, err)
	}
	if s.Outcome != "ready" || s.PR == nil || s.PR.Number == 0 || s.HeadSHA == nil || *s.HeadSHA == "" {
		return s, fmt.Errorf("%s is not a readiness record with a pull request and a head", review.ReadinessFile)
	}
	return s, nil
}

// Runs are the real child runs: each one a develop-issue run of the milestone
// run's project and worktree, from the milestone run's snapshot, pinned as
// the milestone run is, on the account it runs on now.
type Runs struct{}

// Start makes the child run of issue under the milestone run in runDir.
func (Runs) Start(runDir string, issue int) (string, error) {
	parent, err := runs.ReadRun(runDir)
	if err != nil {
		return "", err
	}
	home, ok := runs.HomeOf(runDir)
	if !ok {
		return "", fmt.Errorf("the run folder %s is not in a ProdCaptain home", runDir)
	}
	pins, err := profile.ReadPins(runDir)
	if err != nil {
		return "", fmt.Errorf("read the run's pins: %w", err)
	}
	// The child is pinned as the milestone run is now. Of the changes, only
	// the accounts carry over: a step's role names a milestone step.
	child := pins.Effective()
	child.Changes = []profile.PinChange{}
	for _, c := range pins.Changes {
		if strings.HasPrefix(c.Key, "accounts.") {
			child.Changes = append(child.Changes, c)
		}
	}
	dir, _, err := runs.Create(runs.Spec{
		Home: home, Content: os.DirFS(filepath.Join(runDir, stateio.SnapshotDir)),
		Workflow: ChildWorkflow, Params: map[string]string{"issue": strconv.Itoa(issue)},
		Project: parent.Project, Worktree: parent.Worktree, Pins: child,
		Version: parent.Version, Commit: parent.Commit, Within: parent.ID,
	})
	return dir, err
}

// Drive drives the child run in dir in this process (runs.DriveHere).
func (Runs) Drive(ctx context.Context, dir string) (runs.Info, error) {
	return runs.DriveHere(ctx, dir)
}

// Status is the child run's status.
func (Runs) Status(dir string) (runs.Info, error) { return runs.Status(dir) }
