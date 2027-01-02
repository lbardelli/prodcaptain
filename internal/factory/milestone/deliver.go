package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// ChildWorkflow is the workflow of each child run.
const ChildWorkflow = "develop-issue"

// QuotaBackoff is the first wait on a child's quota park that names no reset
// time; each later one doubles it, up to 60 minutes.
const QuotaBackoff = 15 * time.Minute

// QuotaDelay is the wait before retry n (from 0) of a child parked on quota
// with no reset time: 15, then 30, then 60 minutes for every later one.
func QuotaDelay(n int) time.Duration {
	return QuotaBackoff << min(max(n, 0), 2)
}

// deliver is milestone.deliver (J3b.2, J3b.3): it runs the child develop-issue
// run of the issue milestone.next picked, in this process, under the
// milestone run's worktree claim, which it lends the child (claim.Lend), and
// records the child's pull request once it completes at readiness. It never
// parks the run for a person (ADR-021):
//
//   - A child parked on quota is waited out: until the reset its CLI
//     reported, else for QuotaDelay, then resumed, up to
//     budgets.quota_retries waits; then the step fails. Stop cancels the
//     wait. Only a quota park is waited out (P18).
//   - A child left interrupted is resumed once.
//   - A child that fails, blocks, asks a question, is stopped or is
//     interrupted again is set aside (setAside), and so is an issue closed on
//     GitHub during its delivery with its pull request unmerged: the run goes
//     on with the next issue. Three in a row fail the step.
//   - A cause that affects every issue (everyIssue) fails the step instead,
//     and the run's resume goes on with the child.
//   - An abandoned child skips its issue: the run goes on without it.
//
// Before each drive of the child, and before it acts on the child's status,
// the run stops what it started itself, and what the child left, in the
// project's VM and on its test devices (release, #82); and first, what the
// children of its other issues still record there (earlier).
//
// After each issue, the worktree is clean and at origin/<base>, detached
// (leave). A resume of the milestone run resumes a child that may resume,
// whatever stopped it: the operator's resume is the child's. With: issue.
// Captures: issue, state, pr and child.
func (m *milestoneRun) deliver(ctx context.Context) (steps.Result, error) {
	it, err := m.picked()
	if err != nil {
		return steps.Result{}, err
	}
	m.keepAwake(ctx)
	if res, stop, err := m.earlier(ctx, it); stop || err != nil {
		return res, err
	}
	if it.State != StateDelivering {
		// Its outcome is recorded, maybe by an earlier version that
		// didn't clean up after the child first.
		if dir := m.childDir(it); dir != "" {
			if _, res, stop, err := m.idle(ctx, it, dir); stop || err != nil {
				return res, err
			}
		}
		return m.after(ctx, it)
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
	// A child its CLI refused a model goes on pinned as the milestone run is
	// now, as the operator's resume of the milestone run set it (#93).
	if err := m.children.Repin(m.in.RunDir, dir); err != nil {
		return steps.Result{}, err
	}
	resumed := true // by the operator: the first drive continues the child as it is
	var driveErr error
	for {
		info, res, stop, err := m.idle(ctx, it, dir)
		if stop || err != nil {
			return res, err
		}
		switch info.Status {
		case runs.Completed:
			return m.completed(ctx, it, dir)
		case runs.Abandoned:
			it.State, it.Reason = StateSkipped, "its run "+it.Child+" was abandoned"
			if err := m.save(); err != nil {
				return steps.Result{}, err
			}
			return m.after(ctx, it)
		}
		if ctx.Err() != nil {
			return steps.Result{}, ctx.Err()
		}
		switch {
		case info.Park != nil && info.Park.Kind == model.ParkTerminal:
			return m.childStopped(ctx, it, dir, info, nil)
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
		default: // failed, stopped, interrupted again, or parked for a person
			return m.childStopped(ctx, it, dir, info, driveErr)
		}
		resumed = false
		_, driveErr = m.children.Drive(ctx, dir)
		if ctx.Err() != nil {
			return steps.Result{}, ctx.Err()
		}
	}
}

// childDir is the folder of the child run the ledger records for it; ""
// when it records none, or the folder is gone.
func (m *milestoneRun) childDir(it *Item) string {
	if it.Child == "" {
		return ""
	}
	home, ok := runs.HomeOf(m.in.RunDir)
	if !ok {
		return ""
	}
	dir, _ := runs.Find(home, it.Child)
	return dir
}

// earlier stops what the child runs of the ledger's other issues still
// record in the project's VM and on its test devices, each under its run
// lock, as idle does for its own (R1-2). Their outcomes are recorded, but a
// child's own cleanup may have failed after that, or an earlier version
// recorded it without cleaning up, and the next child would be refused what
// they left. A child whose folder records nothing is passed over, with no
// lock taken.
func (m *milestoneRun) earlier(ctx context.Context, it *Item) (steps.Result, bool, error) {
	for i := range m.ledger.Items {
		x := &m.ledger.Items[i]
		if x.Issue == it.Issue {
			continue
		}
		if dir := m.childDir(x); dir != "" && records(dir) {
			if _, res, stop, err := m.idle(ctx, x, dir); stop || err != nil {
				return res, true, err
			}
		}
	}
	return steps.Result{}, false, nil
}

// records says whether the run in dir records something it started in the
// project's VM or on its test devices; a record it can't read counts, so
// its cleanup reports why.
func records(dir string) bool {
	for _, name := range []string{lima.RecordFile, devices.RecordFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// idle reads the status of the child run in dir under its run lock and,
// when no driver runs it, releases what it and the milestone run left
// (release) before it lets the lock go, so no driver of the child starts
// meanwhile (R2-2). A child a driver runs is refused, and nothing is
// touched. stop says the step ends with res, or err.
func (m *milestoneRun) idle(ctx context.Context, it *Item, dir string) (info runs.Info, res steps.Result, stop bool, err error) {
	info, err = m.children.Idle(dir, func(runs.Info) error {
		var releaseErr error
		res, stop, releaseErr = m.release(ctx, it, dir)
		return releaseErr
	})
	if err != nil {
		return info, steps.Result{}, true, err
	}
	if info.Status == runs.Running {
		return info, steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("the run %s, which delivers #%d, runs in its own driver", it.Child, it.Issue),
			fmt.Sprintf("wait for it to end (`prodcaptain status %s`), then `%s`", it.Child, m.resume()))}, true, nil
	}
	return info, res, stop, nil
}

// release stops what the milestone run itself started in the project's VM
// and on its test devices, and what the child run in dir left there, as
// their runtime.json and devices.json record them (#82). The run calls it
// whenever the child isn't running, under its run lock (idle): before it
// drives the child, and before it acts on the child's status, a recorded
// one included, so the next child never meets them.
//
// The round's checks may have started them, and a run uses only a VM or
// device it started itself. One owner at a time keeps that rule: the child
// starts them again when a check needs them, and its own driver stops them
// when it exits; a cleanup that failed there kept its records, and is tried
// again here. What another run, a crashed run or the operator started is
// never touched, and the child's run still refuses it.
//
// A cleanup that fails stops the step with its fix, and the child's run is
// left as it is, so the resume tries again and reads its outcome. A Stop
// ends the step at once (err is ctx's): what the cleanup didn't stop stays
// recorded, and the driver's exit stops the milestone run's own.
func (m *milestoneRun) release(ctx context.Context, it *Item, dir string) (res steps.Result, stop bool, err error) {
	var errs []error
	for _, d := range []string{m.in.RunDir, dir} {
		errs = append(errs, lima.Cleanup(ctx, d, io.Discard), devices.Cleanup(ctx, d, io.Discard))
	}
	if ctx.Err() != nil {
		return steps.Result{}, true, ctx.Err()
	}
	if err := errors.Join(errs...); err != nil {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("the project's VM or test devices that this run or its run %s, which delivers #%d, started could not be stopped: %v", it.Child, it.Issue, err),
			fmt.Sprintf("fix what the error names, or stop them as it says, then `%s`, which stops what is left before it goes on", m.resume()))}, true, nil
	}
	return steps.Result{}, false, nil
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

// why is what stopped the child, as its status says: its park's reason, or
// why it failed, and the action its run names.
func why(info runs.Info, driveErr error) (reason, next string) {
	reason, next = info.Reason, info.Next
	if info.Park != nil {
		reason = info.Park.Reason
		if info.Park.Next != "" {
			next = info.Park.Next
		}
	}
	if reason == "" && driveErr != nil {
		reason = driveErr.Error()
	}
	if info.Status == runs.Interrupted {
		reason = "it was interrupted again after the runner resumed it once"
	}
	if reason == "" {
		reason = "no reason was recorded"
	}
	return reason, next
}

// childStopped is the result of a child that stopped short of readiness: it
// failed, was stopped, was interrupted again, or waits for a person. A cause
// that affects every issue fails the step, and the run's resume goes on with
// the child; any other sets the issue aside.
func (m *milestoneRun) childStopped(ctx context.Context, it *Item, dir string, info runs.Info, driveErr error) (steps.Result, error) {
	reason, next := why(info, driveErr)
	stopped := fmt.Sprintf("the run %s, which delivers #%d, is %s: %s", it.Child, it.Issue, info.Status, reason)
	cause, err := m.everyIssue(ctx, info)
	if err != nil {
		return steps.Result{}, err
	}
	if r := info.ModelRefused; cause != "" && r != nil {
		// The milestone run's pin reaches this child on the resume, and
		// every later child is pinned as the milestone run is (Repin).
		return steps.Result{Outcome: steps.Failed(stopped+"; "+cause,
			fmt.Sprintf("`%s --role %s --model <model>`, with a model you choose: it goes on with #%d's run, and every later issue's, on that model", m.resume(), r.Role, it.Issue)), Output: it}, nil
	}
	if cause != "" {
		fix := "see what it needs with `prodcaptain status " + it.Child + "`"
		if next != "" {
			fix = next
		}
		return steps.Result{Outcome: steps.Failed(stopped+"; "+cause,
			fmt.Sprintf("for %s: %s. Then `%s`, which goes on with #%d", it.Child, fix, m.resume(), it.Issue)), Output: it}, nil
	}
	if info.Status == string(model.ParkBlocked) && info.Park != nil {
		if p, ok := checks.SecretsPark(dir, info.Park.Data); ok {
			// The child's findings stay in its folder, for its review (J3.11),
			// and the result lists them by place, never by value.
			it.Secrets = p.Findings
			next = "review each finding of " + it.Child + " with `" + secretscan.ReviewCommand(it.Child) + "`: remove a real secret, " +
				"or merge a false positive's entry of " + secretscan.AllowFile + " into the base branch"
		}
	}
	return m.setAside(ctx, it, dir, true, stopped, next)
}

// everyIssue says what makes the child's stop a cause that affects every
// issue, or "" when it isn't one (ADR-021): GitHub out of reach or its
// sign-in lost, which a read of GitHub finds; a problem the child's
// preflight found other than an issue's contracts, such as a lost provider
// sign-in, refused billing or no required check; CLIs off their pins; or a
// role's model its CLI refused, which every child is pinned to (#93).
func (m *milestoneRun) everyIssue(ctx context.Context, info runs.Info) (string, error) {
	if r := info.ModelRefused; r != nil {
		return fmt.Sprintf("its CLI refused %s, the model of the role %s, which every issue's run is pinned to, so it affects every issue", r.Model, r.Role), nil
	}
	// A refused permission, a rate limit or GitHub out of reach fails the
	// step (step), with gh's own next action.
	if _, err := m.gh.Read(ctx, "api", "rate_limit"); err != nil {
		return "", err
	}
	step := info.Step
	if i := strings.LastIndex(step, "/"); i >= 0 {
		step = step[i+1:]
	}
	switch step {
	case "pins":
		return "the agent CLIs are not the pinned ones, which affects every issue", nil
	case "preflight":
		reason, _ := why(info, nil)
		for _, part := range strings.Split(reason, "; ") {
			id, _, ok := strings.Cut(part, ": ")
			if ok && preflightID.MatchString(id) && id != "contracts.approved" {
				return "its preflight found a problem that affects every issue (" + id + ")", nil
			}
		}
	}
	return "", nil
}

// preflightID is a preflight check's ID, as each of its problems starts.
var preflightID = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+)+$`)

// setAside records the issue as set aside, with why and the next action
// (J3b.2): it saves the changes the child left uncommitted, cleans the
// worktree and puts it at origin/<base> (leave), then abandons the child, so
// that nothing waits for the operator; a completed child, as abandon
// refuses, is left as it is. The child's commits, branch and pull request
// stay. The third issue set aside in a row fails the step; the run's resume
// goes on with the next issue, and the count starts again.
func (m *milestoneRun) setAside(ctx context.Context, it *Item, dir string, abandon bool, why, next string) (steps.Result, error) {
	fix := "fix the cause"
	if next != "" {
		fix = next
	}
	it.State, it.Reason = StateSetAside, why
	it.Next = fmt.Sprintf("%s; then, once this run has released the worktree, `prodcaptain rerun %s` delivers #%d again", strings.TrimSuffix(fix, "."), it.Child, it.Issue)
	m.ledger.InARow++
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	if res, err := m.leave(ctx, it, dir); err != nil || res.Outcome.Status != steps.StatusOK {
		return res, err
	}
	if abandon {
		if err := m.abandon(dir); err != nil {
			return steps.Result{}, err
		}
	}
	if m.ledger.InARow < SetAsideLimit {
		return itemResult(it, map[string]string{"child": it.Child}), nil
	}
	var last []string
	for i := len(m.ledger.Items) - 1; i >= 0 && len(last) < SetAsideLimit; i-- {
		if x := m.ledger.Items[i]; x.State == StateSetAside {
			last = append([]string{fmt.Sprintf("#%d (%s)", x.Issue, x.Reason)}, last...)
		}
	}
	m.ledger.InARow = 0
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.Failed(
		fmt.Sprintf("%d issues in a row were set aside, so going on is pointless: %s", SetAsideLimit, strings.Join(last, "; ")),
		"find what they have in common, such as a sign-in or a check every issue fails, and fix it; then `"+m.resume()+"`, which goes on with the next issue"),
		Output: it}, nil
}

// abandon abandons the child in dir, unless it already ended so.
func (m *milestoneRun) abandon(dir string) error {
	info, err := m.children.Status(dir)
	if err != nil {
		return err
	}
	if info.Status == runs.Abandoned {
		return nil
	}
	return m.children.Abandon(dir)
}

// after is milestone.deliver's result for an issue the run already left,
// once the worktree is left as leave leaves it, and a set-aside child is
// abandoned: a step that stopped half-way finishes on resume.
func (m *milestoneRun) after(ctx context.Context, it *Item) (steps.Result, error) {
	dir := m.childDir(it)
	if !it.Left {
		if res, err := m.leave(ctx, it, dir); err != nil || res.Outcome.Status != steps.StatusOK {
			return res, err
		}
	}
	if it.State == StateSetAside && dir != "" {
		if info, err := m.children.Status(dir); err == nil && info.Status != runs.Completed {
			if err := m.abandon(dir); err != nil {
				return steps.Result{}, err
			}
		}
	}
	// The third set aside in a row whose step ended before it started the
	// count again, as when the worktree couldn't be left: the resume goes on
	// with the next issue, the first of three.
	if it.State == StateSetAside && m.ledger.InARow >= SetAsideLimit {
		m.ledger.InARow = 0
		if err := m.save(); err != nil {
			return steps.Result{}, err
		}
	}
	return itemResult(it, map[string]string{"child": it.Child}), nil
}

// completed records what the completed child delivered: its pull request, at
// the head its readiness approved; or, for a closeout that found no change to
// make, the issue it closed with its report (#71). An issue closed on GitHub
// meanwhile stops the run, unless its pull request is merged.
func (m *milestoneRun) completed(ctx context.Context, it *Item, dir string) (steps.Result, error) {
	if l, err := deliver.ReadLedger(dir); err == nil && l.Closed != nil && l.Closed.Issue == it.Issue && l.PR == nil {
		it.State, it.Next, it.Criteria = StateClosed, "", l.Closed.Waiting
		it.Reason = fmt.Sprintf("the run %s found no change to make, so it opened no pull request: it closed #%d with its report, %s", it.Child, it.Issue, l.Closed.Report.URL)
		if l.Closed.Waiting {
			it.Reason = fmt.Sprintf("the run %s found no change to make, so it opened no pull request: its report is on #%d, %s, and the issue stays open for the criteria it lists as not confirmed", it.Child, it.Issue, l.Closed.Report.URL)
			it.Next = fmt.Sprintf("record each outcome with `prodcaptain criteria %s <n> %s|%s`", it.Child, criteria.Confirmed, criteria.NotMet)
		}
		m.ledger.InARow = 0
		if err := m.save(); err != nil {
			return steps.Result{}, err
		}
		return m.after(ctx, it)
	}
	ready, err := readReadiness(dir)
	if err != nil {
		return m.setAside(ctx, it, dir, false,
			fmt.Sprintf("the run %s, which delivers #%d, completed with no pull request at readiness: %v", it.Child, it.Issue, err),
			fmt.Sprintf("see what %s left with `prodcaptain status %s`", it.Child, it.Child))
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
			return m.setAside(ctx, it, dir, false,
				fmt.Sprintf("#%d was closed on GitHub during its delivery; its pull request #%d stays open", it.Issue, it.PR.Number),
				fmt.Sprintf("reopen #%d to deliver it, or close pull request #%d", it.Issue, it.PR.Number))
		}
		if pr.BaseRefName != m.target() {
			return m.setAside(ctx, it, dir, false, m.mergedElsewhere(it, pr), "bring its change to "+m.target()+" with a new pull request")
		}
		m.merged(it, pr)
	} else {
		it.State = StateReady
	}
	m.ledger.InARow = 0
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return m.after(ctx, it)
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
	// The child delivers to the milestone's release-candidate branch: its
	// branch starts there, and its pull request targets it (J3b.9). Without
	// one, it would deliver to the base branch, so none starts.
	led, err := ReadLedger(runDir)
	if err != nil {
		return "", err
	}
	if led.RC == nil || led.RC.Branch == "" || led.RC.Pending != "" {
		return "", fmt.Errorf("the milestone run %s records no release-candidate branch, so #%d can't start: it would deliver to the base branch", parent.ID, issue)
	}
	dir, _, err := runs.Create(runs.Spec{
		Home: home, Content: os.DirFS(filepath.Join(runDir, stateio.SnapshotDir)),
		Workflow: ChildWorkflow, Params: map[string]string{"issue": strconv.Itoa(issue)},
		Project: parent.Project, Worktree: parent.Worktree, Pins: child,
		Version: parent.Version, Commit: parent.Commit, Within: parent.ID,
		Target: &runs.Target{Branch: led.RC.Branch, By: parent.ID},
	})
	return dir, err
}

// Repin pins the role whose model the CLI refused to the child run in dir,
// when it failed so (#93), as the milestone run in runDir pins that role now:
// the operator's `prodcaptain resume <milestone run> --role <role> --model
// <model>` reaches the child the run goes on with, as it reaches the
// children started later. It changes nothing when the two pin the role
// alike, and never picks a model itself (P9).
func (Runs) Repin(runDir, dir string) error {
	info, err := runs.Status(dir)
	if err != nil || info.ModelRefused == nil {
		return err
	}
	role := info.ModelRefused.Role
	parent, err := profile.ReadPins(runDir)
	if err != nil {
		return fmt.Errorf("read the run's pins: %w", err)
	}
	child, err := profile.ReadPins(dir)
	if err != nil {
		return fmt.Errorf("read the pins of %s: %w", info.ID, err)
	}
	want, have := parent.Effective().Roles[role], child.Effective().Roles[role]
	reason := "the milestone run " + filepath.Base(runDir) + " pins it"
	var changes []profile.PinChange
	for _, f := range []struct{ field, want, have string }{
		{"provider", want.Provider, have.Provider}, {"model", want.Model, have.Model}, {"effort", want.Effort, have.Effort},
	} {
		if f.want != f.have {
			changes = append(changes, profile.PinChange{Key: "roles." + role + "." + f.field, To: f.want, Reason: reason})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return profile.AppendPinChanges(dir, changes)
}

// Drive drives the child run in dir in this process (runs.DriveHere).
func (Runs) Drive(ctx context.Context, dir string) (runs.Info, error) {
	return runs.DriveHere(ctx, dir)
}

// Status is the child run's status.
func (Runs) Status(dir string) (runs.Info, error) { return runs.Status(dir) }

// Idle is runs.Idle.
func (Runs) Idle(dir string, do func(runs.Info) error) (runs.Info, error) {
	return runs.Idle(dir, do)
}

// Abandon abandons the child run in dir (runs.Abandon). It releases no
// claim: the milestone run holds the worktree's, and only lent it.
func (Runs) Abandon(dir string) error {
	_, err := runs.Abandon(dir)
	return err
}
