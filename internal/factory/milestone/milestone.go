// Package milestone is the Milestone Runner (J3b): deliver-milestone's
// built-ins. milestone.next picks the milestone's first eligible open issue,
// milestone.deliver runs the child develop-issue run that delivers it, in
// this process and under the milestone run's worktree claim, and waits out a
// child's quota park; milestone.merge, only with auto-merge on, merges the
// child's pull request at the head its readiness approved. Ports OldFactory's
// milestone.go (selection, failure classification, the quota wait and the
// merge at the approved head).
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
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	NextName    = "milestone.next"
	DeliverName = "milestone.deliver"
	MergeName   = "milestone.merge"
)

// LedgerFile is the milestone run's ledger, in its run folder.
const LedgerFile = "milestone.json"

// ReleaseLabel is the label of a release-readiness issue, which the runner
// never delivers, whatever milestone_runner.exclude_labels says (J3b.1,
// OldFactory #128): the operator owns it.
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
	// StateSkipped is an issue whose child run was abandoned: the run goes on
	// without it.
	StateSkipped = "skipped"
)

// Ledger is milestone.json: the milestone, each issue the run picked, in
// order, and why each other open issue waited at the last selection.
type Ledger struct {
	V         int       `json:"v"`
	Repo      string    `json:"repo"`
	Milestone Milestone `json:"milestone"`
	Items     []Item    `json:"items"`
	Waiting   []Waiting `json:"waiting"`
}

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
	// QuotaWaits counts the waits on the child's quota parks, against
	// budgets.quota_retries; RetryAt is when the last one ends.
	QuotaWaits int    `json:"quota_waits"`
	RetryAt    string `json:"retry_at,omitempty"`
	// Resumed counts the times the runner resumed the child after it was
	// interrupted: at most once (J3b.2).
	Resumed int    `json:"resumed"`
	Reason  string `json:"reason,omitempty"`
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
}

func (r Runner) builtins() map[string]steps.Func {
	return map[string]steps.Func{
		NextName:    r.step((*milestoneRun).next),
		DeliverName: r.step((*milestoneRun).deliver),
		MergeName:   r.step((*milestoneRun).merge),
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
	gh       ghx.Client
	clock    ghx.Clock
	children Children
	settings settings
	ledger   Ledger
	budgets  map[string]int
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
	m := &milestoneRun{in: in, run: run, clock: r.Clock, children: r.Children,
		gh: ghx.Client{Dir: in.ProjectRoot, Env: append(slices.Clone(env), "LC_ALL=C"), Clock: r.Clock}}
	if m.clock == nil {
		m.clock = ghx.RealClock
	}
	if m.children == nil {
		m.children = Runs{}
	}
	if err := json.Unmarshal(p.Doc, &m.settings); err != nil {
		return nil, fmt.Errorf("profile %s: %w", p.Path, err)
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
	return stateio.WriteJSONDurable(filepath.Join(m.in.RunDir, LedgerFile), m.ledger)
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
