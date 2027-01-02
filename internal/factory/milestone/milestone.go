// Package milestone is the Milestone Runner (J3b): deliver-milestone's
// built-ins. milestone.awake keeps the Mac awake while the driver works;
// milestone.issues and milestone.report make the report on the milestone's
// open issues, without which no issue starts; milestone.round,
// milestone.round_lists, milestone.round_save and milestone.round_merge make
// the round that approves the contract changes the issues need, with what
// must be installed or proved by hand first, and merges them, before the
// first issue starts (J3b.8, ADR-023, ADR-027); milestone.next picks the
// milestone's first eligible open issue, milestone.deliver runs the child
// develop-issue run that delivers it, in this process and under the
// milestone run's worktree claim, waits out a child's quota park and sets
// aside a child that can't be delivered; milestone.merge, only with
// auto-merge on, merges the child's pull request at the head its readiness
// approved, unless it changes a contract document other than by filling in
// what the round approved for later or by only adding lines that describe
// its issue to the architecture. It selects the issues, classifies their
// failures, waits out quota and merges at the approved head. After its round, a
// milestone run never parks for a person (ADR-021, ADR-023).
//
// What the run has delivered is its ledger, milestone.json in the run folder:
// each built-in reads it first, so a resumed step carries on from what the
// run recorded, and never delivers or merges twice.
package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	AwakeName   = "milestone.awake"
	IssuesName  = "milestone.issues"
	ReportName  = "milestone.report"
	NextName    = "milestone.next"
	DeliverName = "milestone.deliver"
	MergeName   = "milestone.merge"
)

// SetAsideLimit is how many issues set aside in a row stop the run: going on
// is then pointless (ADR-021).
const SetAsideLimit = 3

// Workflow is the milestone run's workflow.
const Workflow = "deliver-milestone"

// LedgerFile is the milestone run's ledger, in its run folder.
const LedgerFile = "milestone.json"

// ReleaseLabel is the label of a release-readiness issue, which the runner
// never delivers, whatever milestone_runner.exclude_labels says (J3b.1): the
// operator owns it.
const ReleaseLabel = "release"

// DefaultMergeMethod is the merge method when milestone_runner.merge_method
// sets none.
const DefaultMergeMethod = "merge"

// The states of a ledger item.
const (
	// StateDelivering is an issue milestone.next picked, whose child run has
	// not completed.
	StateDelivering = "delivering"
	// StateReady is an issue whose child run completed with its pull request
	// at readiness.
	StateReady = "ready"
	// StateMerged is an issue whose pull request is merged.
	StateMerged = "merged"
	// StateClosed is a docs or tests closeout whose child run found no change
	// to make: it commented its report on the issue and closed it, with no
	// pull request (J3.7, #71). It is delivered.
	StateClosed = "closed"
	// StateSkipped is an issue whose child run was abandoned: the run goes on
	// without it.
	StateSkipped = "skipped"
	// StateSetAside is an issue the run couldn't deliver: its child failed,
	// blocked or asked a question, or the issue was closed during its
	// delivery. Its reason and next action are recorded, and the run went on
	// (J3b.2).
	StateSetAside = "set_aside"
	// StateWaitingApproval is an issue whose pull request changes a contract
	// document: it is merged only with Approve and merge (J3b.4, J3b.7).
	StateWaitingApproval = "waiting_approval"
)

// Ledger is milestone.json: the milestone, each issue the run picked, in
// order, and why each other open issue waited at the last selection.
type Ledger struct {
	V         int       `json:"v"`
	Repo      string    `json:"repo"`
	Milestone Milestone `json:"milestone"`
	Items     []Item    `json:"items"`
	Waiting   []Waiting `json:"waiting"`
	// InARow counts the issues set aside since the last one delivered, up to
	// SetAsideLimit.
	InARow int `json:"set_aside_in_a_row"`
	// Warnings are what the run warns of, such as a Mac on battery, each once.
	Warnings []string `json:"warnings,omitempty"`
	// RC is the milestone's release-candidate branch, which the run delivers
	// to, once milestone.round chose it (J3b.9, ADR-028). A run recorded
	// before it has none, and delivers to the base branch.
	RC *RC `json:"rc,omitempty"`
	// Promotion is the promotion of RC to the base branch, once a
	// promote-milestone run opened its pull request (J3b.11).
	Promotion *Promotion `json:"promotion,omitempty"`
}

// RC is a milestone's release-candidate branch (J3b.9): its name on origin,
// the base branch it starts from and is promoted to, and the link that
// compares the two. Described is true once the milestone's description on
// GitHub records it, so a later run of the milestone reuses it.
type RC struct {
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	Compare   string `json:"compare"`
	Described bool   `json:"described,omitempty"`
	// Pending is the commit the run is creating the branch at, saved before
	// the push and cleared once it is known to be the run's: a branch found
	// at another commit meanwhile is someone else's.
	Pending string `json:"pending,omitempty"`
}

// Promotion is the promotion of a milestone's release-candidate branch to
// the base branch (J3b.11): the promote-milestone run that made it, its pull
// request, its state (open, merged or closed), the heads of the two
// branches its description was written for, what keeps it from merging, and
// once merged, its merge commit, the release-candidate head it merged, the
// issues it closed, and the issues it left open or out, each with why. Until
// it is merged, Run is the latest promote-milestone run that took it over.
type Promotion struct {
	Run      string `json:"run"`
	PR       *PR    `json:"pr,omitempty"`
	State    string `json:"state"`
	Head     string `json:"head,omitempty"`
	BaseHead string `json:"base_head,omitempty"`
	Conflict string `json:"conflict,omitempty"`
	// Moved is the merge commit of a merge of other revisions than Head and
	// BaseHead, which the run parked on to show what else it holds: the
	// resume after it records the promotion.
	Moved      string    `json:"moved,omitempty"`
	Commit     string    `json:"commit,omitempty"`
	MergedHead string    `json:"merged_head,omitempty"`
	Closed     []int     `json:"closed,omitempty"`
	Open       []Waiting `json:"left_open,omitempty"`
	Out        []Waiting `json:"left_out,omitempty"`
}

// The states of a promotion.
const (
	PromotionOpen   = "open"
	PromotionMerged = "merged"
	PromotionClosed = "closed"
)

// Milestone is the milestone the run delivers.
type Milestone struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

// Item is one issue the run picked, and what became of it.
type Item struct {
	Issue int    `json:"issue"`
	Title string `json:"title"`
	State string `json:"state"`
	// Child is the ID of the develop-issue run that delivers it.
	Child string `json:"child,omitempty"`
	PR    *PR    `json:"pr,omitempty"`
	// Head is the head the child's readiness approved: the only one
	// milestone.merge merges.
	Head  string `json:"head,omitempty"`
	Merge *Merge `json:"merge,omitempty"`
	// Filled are the contract documents its pull request changes, merged on
	// the round's approval: it only fills in the parts the round marked to be
	// filled in later (J3b.8).
	Filled []string `json:"filled,omitempty"`
	// Described are the contract documents its pull request changes, merged
	// under ADR-027's rule: it only adds lines that describe the issue to the
	// architecture (#288).
	Described []string `json:"described,omitempty"`
	// QuotaWaits counts the waits on the child's quota parks, against
	// budgets.quota_retries; RetryAt is when the last one ends.
	QuotaWaits int    `json:"quota_waits"`
	RetryAt    string `json:"retry_at,omitempty"`
	// Resumed counts the times the runner resumed the child after it was
	// interrupted: at most once (J3b.2).
	Resumed int    `json:"resumed"`
	Reason  string `json:"reason,omitempty"`
	// Criteria is a StateClosed closeout that left criteria not confirmed
	// (#84): its issue stays open, and a new run doesn't deliver it again
	// until each has its outcome.
	Criteria bool `json:"criteria,omitempty"`
	// Next is the operator's next action for the issue, once the run left it:
	// set aside, waiting for approval, or ready but not merged.
	Next string `json:"next,omitempty"`
	// Patch is the child's uncommitted.patch, when it left changes it hadn't
	// committed; Left is true once the worktree was cleaned and put at
	// origin/<base> after the issue.
	Patch string `json:"patch,omitempty"`
	Left  bool   `json:"left,omitempty"`
	// Secrets are the secret-scan findings the child parked on, by place and
	// decision, never by value, when it was set aside on them: its review
	// decides each (J3.11, #322).
	Secrets []secretscan.ParkFinding `json:"secrets,omitempty"`
}

// PR is a child's pull request.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Merge is the merge of an item's pull request: the head it was asked at, and
// once GitHub confirms it, the merge commit and who merged it, the runner or
// someone else.
type Merge struct {
	Head        string `json:"head"`
	RequestedAt string `json:"requested_at,omitempty"`
	Commit      string `json:"commit,omitempty"`
	By          string `json:"by,omitempty"`
}

// Waiting is an open issue of the milestone the last selection passed over,
// and why.
type Waiting struct {
	Issue  int    `json:"issue"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
	// PR is the promoted pull request of an issue a promotion left open.
	PR int `json:"pr,omitempty"`
}

// WaitsFor is the item of a milestone run of the project that waits for
// the approval of pull request pr's contract changes (J3b.7), with that run,
// from the runs of the home: ok is false when no such run records one.
func WaitsFor(all []runs.Info, project string, pr int) (item Item, run runs.Info, ok bool, err error) {
	if MergedBy(all, project, pr) != "" {
		return Item{}, runs.Info{}, false, nil
	}
	for _, r := range all {
		if r.Workflow != Workflow || r.Project != project {
			continue
		}
		led, err := ReadLedger(r.Dir)
		if err != nil {
			return Item{}, runs.Info{}, false, err
		}
		for _, it := range led.Items {
			if it.State == StateWaitingApproval && it.PR != nil && it.PR.Number == pr {
				return it, r, true, nil
			}
		}
	}
	return Item{}, runs.Info{}, false, nil
}

// ExplainedFor is what the round of the milestone run that delivered pull
// request pr said its issue changes for the operator (#321), for the gate of
// Approve and merge (J3b.7): nil when no milestone run of the project, among
// all, records that pull request, or its round explained nothing for the
// issue, as a round recorded before the explanation.
func ExplainedFor(all []runs.Info, project string, pr int) []contract.Explained {
	for _, r := range all {
		if r.Workflow != Workflow || r.Project != project {
			continue
		}
		led, err := ReadLedger(r.Dir)
		if err != nil {
			continue
		}
		for _, it := range led.Items {
			if it.PR == nil || it.PR.Number != pr {
				continue
			}
			if round, ok, err := ReadRound(r.Dir); err == nil && ok {
				if e := round.Explained(it.Issue); len(e) > 0 {
					return e
				}
			}
		}
	}
	return nil
}

// MergedBy is the approve-contracts run of the project that merged pull
// request pr through Approve and merge (J3b.7), as its contract.merge
// recorded; "" when none did. The milestone run's ledger, which may have
// ended, still has the issue waiting for approval.
func MergedBy(all []runs.Info, project string, pr int) string {
	id, _ := approvedMerge(all, project, pr)
	return id
}

// approvedMerge is MergedBy, with the merge its contract.merge recorded.
func approvedMerge(all []runs.Info, project string, pr int) (string, contract.Merged) {
	for _, r := range all {
		if r.Workflow != contract.ApproveWorkflow || r.Project != project || strings.TrimPrefix(strings.TrimSpace(r.Params["pr"]), "#") != strconv.Itoa(pr) {
			continue
		}
		if merged, ok, err := contract.ReadMerged(r.Dir); err == nil && ok {
			return r.ID, merged
		}
	}
	return "", contract.Merged{}
}

// Settled is items as they are now: an issue that waits for approval
// whose pull request Approve and merge merged since (MergedBy) is merged,
// with no next action.
func Settled(items []Item, all []runs.Info, project string) []Item {
	out := slices.Clone(items)
	for i, it := range out {
		if it.State != StateWaitingApproval || it.PR == nil {
			continue
		}
		if by := MergedBy(all, project, it.PR.Number); by != "" {
			out[i].State, out[i].Next = StateMerged, ""
			out[i].Reason = fmt.Sprintf("its contract changes were approved, and it was merged by Approve and merge, in run %s", by)
		}
	}
	return out
}

// ReadLedger reads the ledger of the milestone run in runDir; a run with none
// yet has an empty one.
func ReadLedger(runDir string) (Ledger, error) {
	led := Ledger{V: 1, Items: []Item{}, Waiting: []Waiting{}}
	data, err := os.ReadFile(filepath.Join(runDir, LedgerFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return led, nil
	}
	if err != nil {
		return led, err
	}
	if err := json.Unmarshal(data, &led); err != nil {
		return led, fmt.Errorf("%s: %w", filepath.Join(runDir, LedgerFile), err)
	}
	if led.Items == nil {
		led.Items = []Item{}
	}
	if led.Waiting == nil {
		led.Waiting = []Waiting{}
	}
	return led, nil
}

// warn records warning, once.
func (l *Ledger) warn(warning string) {
	if !slices.Contains(l.Warnings, warning) {
		l.Warnings = append(l.Warnings, warning)
	}
}

// item is the ledger's item for issue, or nil.
func (l *Ledger) item(issue int) *Item {
	for i := range l.Items {
		if l.Items[i].Issue == issue {
			return &l.Items[i]
		}
	}
	return nil
}

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Runner{}).builtins() {
			steps.Register(name, fn)
		}
	})
}

// Runner runs the milestone built-ins. Its zero value is the process's own.
type Runner struct {
	Env []string // gh's environment; nil is the process's
	// Clock is the runner's time and its waits; nil is ghx.RealClock.
	Clock ghx.Clock
	// Children starts and drives the child runs; nil is Runs.
	Children Children
	// Power keeps the Mac awake; nil is MacPower.
	Power Power
}

// Children are the develop-issue runs a milestone run delivers its issues
// with.
type Children interface {
	// Start makes the child run that delivers issue, under the milestone run
	// in runDir, and returns its folder. It runs nothing.
	Start(runDir string, issue int) (string, error)
	// Drive drives the child run in dir, in this process, until it completes,
	// fails, parks or ctx is canceled, and returns its status then.
	Drive(ctx context.Context, dir string) (runs.Info, error)
	// Status is the child run's status.
	Status(dir string) (runs.Info, error)
	// Idle is the child run's status, read while it holds the child's run
	// lock; when no driver runs the child, it calls do before it lets the
	// lock go (runs.Idle).
	Idle(dir string, do func(runs.Info) error) (runs.Info, error)
	// Abandon abandons the child run in dir, which the run set aside.
	Abandon(dir string) error
	// Repin pins the child run in dir, which failed on a model its CLI
	// refused, as the milestone run in runDir pins that role (Runs.Repin).
	Repin(runDir, dir string) error
}

func (r Runner) builtins() map[string]steps.Func {
	return map[string]steps.Func{
		AwakeName:      r.step((*milestoneRun).awakeStep),
		IssuesName:     r.step((*milestoneRun).issues),
		ReportName:     r.step((*milestoneRun).report),
		NextName:       r.step((*milestoneRun).next),
		DeliverName:    r.step((*milestoneRun).deliver),
		MergeName:      r.step((*milestoneRun).merge),
		RoundName:      r.step((*milestoneRun).round),
		RoundListsName: r.step((*milestoneRun).roundLists),
		RoundSaveName:  r.step((*milestoneRun).roundSave),
		RoundMergeName: r.step((*milestoneRun).roundMerge),
		PromoteName:    r.step((*milestoneRun).promote),
		PromotedName:   r.step((*milestoneRun).promotedIssues),
	}
}

// settings are what the profile says about the runner.
type settings struct {
	Runner struct {
		ReadyStatuses []string `json:"ready_statuses"`
		ExcludeLabels []string `json:"exclude_labels"`
		MergeMethod   string   `json:"merge_method"`
	} `json:"milestone_runner"`
	GitHub struct {
		Repo       string `json:"repo"`
		BaseBranch string `json:"base_branch"`
		Project    *struct {
			Owner  string `json:"owner"`
			Number int    `json:"number"`
		} `json:"project"`
	} `json:"github"`
}

// milestoneRun is one run of a built-in.
type milestoneRun struct {
	in       steps.Input
	run      runs.Run
	home     string // the ProdCaptain home
	gh       ghx.Client
	clock    ghx.Clock
	children Children
	power    Power
	settings settings
	project  profile.Project
	git      gitx.Repo
	ledger   Ledger
	budgets  map[string]int
	// ledgerDir is the folder of the milestone run whose ledger the step
	// reads and writes, when it isn't the step's own run: a promotion's
	// (J3b.11).
	ledgerDir string
}

// refusal stops the step for a person: it fails with its next action.
type refusal struct{ reason, next string }

func (r *refusal) Error() string { return r.reason + "; " + r.next }

// refuse is a refusal whose next action ends with resuming the run. It is
// only for a fix after which the resume goes on: a next action that ends the
// run, or that a resume would refuse again, is a refusal of its own.
func (m *milestoneRun) refuse(fix, format string, a ...any) error {
	return &refusal{reason: fmt.Sprintf(format, a...), next: fix + ", then `" + m.resume() + "`"}
}

// resume is the command that resumes the milestone run.
func (m *milestoneRun) resume() string { return "prodcaptain resume " + m.in.RunID() }

// step makes op a built-in, and turns a refusal, or a gh command that failed,
// into a failed outcome with the next action.
func (r Runner) step(op func(*milestoneRun, context.Context) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		m, err := r.open(in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(m, ctx)
		if err == nil {
			return res, nil
		}
		var (
			refused *refusal
			denied  *ghx.PermissionError
			limited *ghx.RateLimitError
			ghErr   *ghx.CommandError
		)
		switch {
		case ctx.Err() != nil:
			return steps.Result{}, err // stopped: the run stops, and a resume runs the step again
		case errors.As(err, &refused):
			return steps.Result{Outcome: steps.Failed(refused.reason, refused.next)}, nil
		case errors.As(err, &denied):
			return steps.Result{Outcome: steps.Failed("gh "+strings.Join(denied.Args, " ")+": permission denied: "+denied.Message, denied.Next)}, nil
		case errors.As(err, &limited):
			return steps.Result{Outcome: steps.Failed(err.Error(), limited.Next())}, nil
		case errors.As(err, &ghErr):
			return steps.Result{Outcome: steps.Failed(err.Error(), "fix what it reports, such as the network or a sign-in, then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		return steps.Result{}, err
	}
}

func (r Runner) open(in steps.Input) (*milestoneRun, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("the Milestone Runner needs a run and its worktree")
	}
	env := r.Env
	if env == nil {
		env = os.Environ()
	}
	getenv := func(name string) string {
		value := ""
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok && k == name {
				value = v // the last one wins, as exec does
			}
		}
		return value
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(getenv)
	if err != nil {
		return nil, err
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return nil, err
	}
	m := &milestoneRun{in: in, run: run, home: home, clock: r.Clock, children: r.Children, power: r.Power,
		gh:  ghx.Client{Dir: in.ProjectRoot, Env: append(slices.Clone(env), "LC_ALL=C"), Clock: r.Clock},
		git: gitx.Repo{Dir: in.ProjectRoot, Env: append(slices.Clone(env), "LC_ALL=C"), NoHooks: true}}
	if m.power == nil {
		m.power = MacPower{}
	}
	if m.clock == nil {
		m.clock = ghx.RealClock
	}
	if m.children == nil {
		m.children = Runs{}
	}
	if err := json.Unmarshal(p.Doc, &m.settings); err != nil {
		return nil, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	if m.project, err = p.Project(); err != nil {
		return nil, err
	}
	if m.settings.GitHub.Repo == "" || m.settings.GitHub.BaseBranch == "" {
		return nil, fmt.Errorf("the profile %s needs github.repo and github.base_branch: set them", p.Path)
	}
	pins, err := profile.ReadPins(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run's pins: %w", err)
	}
	m.budgets = pins.Effective().Budgets
	if m.ledger, err = ReadLedger(in.RunDir); err != nil {
		return nil, err
	}
	m.ledger.Repo = m.settings.GitHub.Repo
	return m, nil
}

// target is the branch the run delivers to: the milestone's
// release-candidate branch once milestone.round chose it (J3b.9), else the
// base branch, as for a run recorded before it.
func (m *milestoneRun) target() string {
	if m.ledger.RC != nil && m.ledger.RC.Branch != "" {
		return m.ledger.RC.Branch
	}
	return m.settings.GitHub.BaseBranch
}

// budget is the run's pinned budget name, within its ceiling.
func (m *milestoneRun) budget(name string) (int, error) {
	limits := schema.Budgets[name]
	n, ok := m.budgets[name]
	if !ok {
		return limits.Default, nil
	}
	if n < 0 || n > limits.Ceiling {
		// The run reads its budgets from its pins, which a resume keeps: a
		// rerun takes them from the profile again.
		return 0, &refusal{
			reason: fmt.Sprintf("the %s budget must be from 0 to %d, not %d", name, limits.Ceiling, n),
			next:   "set budgets." + name + " from 0 to " + strconv.Itoa(limits.Ceiling) + ", then " + m.in.AbandonThenRerun(),
		}
	}
	return n, nil
}

// save writes the ledger, durably.
func (m *milestoneRun) save() error {
	dir := m.in.RunDir
	if m.ledgerDir != "" {
		dir = m.ledgerDir
	}
	return stateio.WriteJSONDurable(filepath.Join(dir, LedgerFile), m.ledger)
}

// number is the input name as a positive number; a leading # is dropped.
func (m *milestoneRun) number(name string) (int, error) {
	text := strings.TrimPrefix(strings.TrimSpace(m.in.With[name]), "#")
	n, err := strconv.Atoi(text)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("with.%s must be a positive number, not %q", name, m.in.With[name])
	}
	return n, nil
}

// picked is the ledger's item for with.issue, which milestone.next picked.
func (m *milestoneRun) picked() (*Item, error) {
	issue, err := m.number("issue")
	if err != nil {
		return nil, err
	}
	it := m.ledger.item(issue)
	if it == nil {
		return nil, fmt.Errorf("milestone.next picked no issue #%d in this run", issue)
	}
	return it, nil
}

// itemResult is a built-in's result about it: ok, with the item as its output.
func itemResult(it *Item, captures map[string]string) steps.Result {
	if captures == nil {
		captures = map[string]string{}
	}
	captures["issue"] = strconv.Itoa(it.Issue)
	captures["state"] = it.State
	if it.PR != nil {
		captures["pr"] = strconv.Itoa(it.PR.Number)
	}
	return steps.Result{Outcome: steps.OK(), Output: it, Captures: captures}
}
