// Package deliver makes a run's external writes: the branch, the commit, the
// push, the pull request and its comments. Each built-in looks for the effect
// it would have before it writes, and reuses it, so a resumed or repeated run
// never writes twice (P15; architecture, Restart and recovery: idempotence
// keys). The names are those the develop-gh skill uses natively, so the
// branches, commits, pull requests and comments of a native delivery are
// found too.
//
// What a run delivered is in its delivery.json. That ledger is a record, not
// the source of truth: git and GitHub are read first, and a write the run was
// stopped before recording is found there.
package deliver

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
	"sync"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	BranchName  = "deliver.branch"
	Branch2Name = "deliver.branch@2" // with.carry a JSON array of paths, and with.only (#242)
	CommitName  = "deliver.commit"
	Commit2Name = "deliver.commit@2" // with.carry and with.only, as deliver.branch@2 takes them (#242)
	PR2Name     = "deliver.pr@2"     // with.carry and with.only, as deliver.commit@2 takes them (#242)
	PushName    = "deliver.push"
	PRName      = "deliver.pr"
	CommentName = "comment.post"
	// DescriptionName brings ProdCaptain's block of a pull request's
	// description into agreement with the review cycle's fix rounds (#326).
	DescriptionName = "deliver.description"
)

// Unchanged is deliver.commit's result for a fix round that changed no file:
// nothing is committed, and HEAD stays the certified head.
const Unchanged = "unchanged"

// NoChange is deliver.commit's result for a closeout issue whose agent
// reported done with no change (#71): there is no commit to push, and
// deliver.commit has recorded the report on the issue and closed it.
const NoChange = "nochange"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Deliverer{}).builtins() {
			steps.Register(name, fn)
		}
	})
}

// Deliverer runs the delivery built-ins. Its zero value is the process's own.
type Deliverer struct {
	Env   []string   // git's and gh's environment; nil is the process's
	Pacer *ghx.Pacer // nil is ghx.Writes

	// wrote, when set, is called right after each external write, before
	// anything records it. Tests kill the process there.
	wrote func()
}

func (d Deliverer) builtins() map[string]steps.Func {
	return map[string]steps.Func{
		BranchName:  d.step((*delivery).branch),
		Branch2Name: d.step((*delivery).branch2),
		CommitName:  d.step((*delivery).commit),
		Commit2Name: d.step((*delivery).commit2),
		PushName:    d.step((*delivery).push),
		PRName:      d.step((*delivery).pr),
		PR2Name:     d.step((*delivery).pr2),
		CommentName: d.step((*delivery).comment),

		DescriptionName: d.step((*delivery).description),
	}
}

func (d Deliverer) getenv(name string) string {
	env := d.Env
	if env == nil {
		env = os.Environ()
	}
	value := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value = v // the last one wins, as exec does
		}
	}
	return value
}

// LedgerFile is the ledger's name in the run folder.
const LedgerFile = "delivery.json"

// Ledger is what a run delivered.
type Ledger struct {
	Branch   string    `json:"branch,omitempty"`
	Base     string    `json:"base,omitempty"`
	Commits  []Commit  `json:"commits"`
	Pushed   string    `json:"pushed,omitempty"` // the last commit known to be on origin
	PR       *PR       `json:"pr,omitempty"`
	Comments []Comment `json:"comments"`
	// LocalCI is the last head the run posted its passing local result on,
	// in Local CI (ADR-029).
	LocalCI string `json:"local_ci,omitempty"`
	// LocalCIRerun is the last head whose failed pull request workflow
	// runs the run ran again after posting its local result there, so their
	// gate reads it.
	LocalCIRerun string `json:"local_ci_rerun,omitempty"`
	// Closed is the issue a closeout with no change commented its report on
	// and closed, with no commit and no pull request (#71).
	Closed *Closed `json:"closed,omitempty"`
}

// Closed is the issue a closeout with no change closed, and the comment that
// holds its report (#71).
type Closed struct {
	Issue  int     `json:"issue"`
	Report Comment `json:"report"`
	// Waiting is a closeout that left criteria not confirmed (#84): its
	// issue stays open until each has its outcome.
	Waiting bool `json:"waiting,omitempty"`
}

// Commit is one commit, by the Factory-Step trailer it carries.
type Commit struct {
	Step string `json:"step"`
	SHA  string `json:"sha"`
	Tree string `json:"tree"`
}

// PR is the run's pull request.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Comment is one comment on the pull request, or on the issue for a
// closeout's report, by its marker.
type Comment struct {
	Marker string `json:"marker"`
	ID     int64  `json:"id"`
	URL    string `json:"url"`
}

// ReadLedger reads the ledger of a run folder. A run that delivered nothing
// yet has an empty one.
func ReadLedger(runDir string) (Ledger, error) {
	l := Ledger{Commits: []Commit{}, Comments: []Comment{}}
	path := filepath.Join(runDir, LedgerFile)
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(data, &l); err != nil {
		return l, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// delivery is one run of a built-in.
type delivery struct {
	Deliverer
	in         steps.Input
	git        gitx.Repo
	gh         ghx.Client
	repo, base string // the profile's github.repo, and the branch the run delivers to: github.base_branch, or its target (runs.TargetBranch)
	home       string // the ProdCaptain home
	project    string // the run's project
	ledger     Ledger
	listed     bool     // deliver.branch@2, deliver.commit@2 or deliver.pr@2: with.carry is a JSON array, and with.only is taken
	putBack    []string // SaveBlock: the files the step before puts back, with nothing of them staged
	publishing bool     // deliver.pr@2's check, after the save's commit
}

// refusal is a delivery that stops for a person: the step fails, and a resume
// tries it again.
type refusal struct{ reason, next string }

func (r *refusal) Error() string { return r.reason + "; " + r.next }

// refuse is a refusal whose next action is fix, then a resume.
func (d *delivery) refuse(fix, format string, a ...any) error {
	return &refusal{reason: fmt.Sprintf(format, a...), next: fix + ", then `prodcaptain resume " + d.in.RunID() + "`"}
}

// step makes op a built-in: it opens the run's delivery, and turns a refusal,
// or a git or gh command that failed, into a failed outcome with the next
// action.
func (d Deliverer) step(op func(*delivery, context.Context) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		dl, err := d.open(in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(dl, ctx)
		if err == nil {
			return res, nil
		}
		var (
			refused *refusal
			denied  *ghx.PermissionError
			limited *ghx.RateLimitError
			gitErr  *gitx.Error
			ghErr   *ghx.CommandError
		)
		switch {
		case errors.As(err, &refused):
			return steps.Result{Outcome: steps.Failed(refused.reason, refused.next)}, nil
		case errors.As(err, &denied):
			return steps.Result{Outcome: steps.Failed("gh "+strings.Join(denied.Args, " ")+": permission denied: "+denied.Message, denied.Next)}, nil
		case errors.As(err, &limited):
			return steps.Result{Outcome: steps.Failed(err.Error(), limited.Next())}, nil
		case errors.As(err, &gitErr), errors.As(err, &ghErr):
			return steps.Result{Outcome: steps.Failed(err.Error(), "fix what it reports, such as the network or a sign-in, then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		return steps.Result{}, err
	}
}

func (d Deliverer) open(in steps.Input) (*delivery, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("a delivery needs a run and its worktree")
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home := d.getenv("PRODCAPTAIN_HOME")
	if home == "" {
		h := d.getenv("HOME")
		if h == "" {
			return nil, errors.New("neither PRODCAPTAIN_HOME nor HOME is set, so there is no ProdCaptain home")
		}
		home = filepath.Join(h, ".prodcaptain")
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return nil, err
	}
	repo, base, err := p.GitHub()
	if err != nil {
		return nil, err
	}
	if repo == "" || base == "" {
		return nil, fmt.Errorf("the profile %s has no github.repo or no github.base_branch: set both", p.Path)
	}
	// A milestone run, and each of its children, delivers to the milestone's
	// release-candidate branch (J3b.9, ADR-028).
	if base, err = runs.TargetBranch(in.RunDir, base); err != nil {
		return nil, err
	}
	ledger, err := ReadLedger(in.RunDir)
	if err != nil {
		return nil, err
	}
	env := d.Env
	if env == nil {
		env = os.Environ()
	}
	env = append(slices.Clone(env), "LC_ALL=C") // git's messages are read
	return &delivery{
		Deliverer: d, in: in, repo: repo, base: base, ledger: ledger, home: home, project: run.Project,
		git: gitx.Repo{Dir: in.ProjectRoot, Env: env, Pacer: d.Pacer, NoHooks: true},
		gh:  ghx.Client{Dir: in.ProjectRoot, Env: env, Pacer: d.Pacer},
	}, nil
}

// written marks the point right after an external write.
func (d *delivery) written() {
	if d.wrote != nil {
		d.wrote()
	}
}

// record writes the ledger.
func (d *delivery) record() error {
	return stateio.WriteJSONDurable(filepath.Join(d.in.RunDir, LedgerFile), d.ledger)
}

// done records the ledger and is the ok result with these captures, which are
// its output too.
func (d *delivery) done(captures map[string]string) (steps.Result, error) {
	if err := d.record(); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// number is the input name as a positive number, or 0 when it isn't given.
func (d *delivery) number(name string) (int, error) {
	text := d.in.With[name]
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("with.%s must be a positive number, not %q", name, text)
	}
	return n, nil
}

var stepRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// key names this attempt of this step of the run, joined by sep. The attempt
// is with.attempt, 1 by default: a step that a loop repeats gives each pass
// its own, and a resumed step keeps the one it had.
func (d *delivery) key(sep string) (string, error) {
	if !stepRe.MatchString(d.in.StepID) {
		return "", fmt.Errorf("the step ID %q can't name a delivery: use letters, digits, dots, hyphens and underscores", d.in.StepID)
	}
	attempt, err := d.number("attempt")
	if err != nil {
		return "", err
	}
	return strings.Join([]string{d.in.RunID(), d.in.StepID, strconv.Itoa(max(attempt, 1))}, sep), nil
}
