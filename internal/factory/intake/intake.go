// Package intake is feature intake (J2): the built-ins of the
// feature-intake workflow, and intake.check_review, which the design paths'
// plan review runs. It ports OldFactory's intake.go at a903784, with these
// differences:
//
//   - There is no path gate: ProdCaptain has one gate, the contracts gate (D5,
//     P24). The path is the brief's recommendation, unless the launch form
//     preset one.
//   - The research loop runs while the drafter recommends research_first,
//     within the pinned research budget (default 3, ceiling 5; P17). Each
//     pass is research-codebase, run by the designer in the edit class,
//     which writes one research document; the next draft reads it. A budget
//     spent with research still recommended fails the run, whatever path the
//     launch form preset.
//   - ProdCaptain, not the drafter, records the brief's source: the goal, or
//     the issue's number (J2.1).
//   - The direct path drafts one issue from the brief, with the guide-review
//     criterion after the brief's acceptance (OldFactory #125), and publishes it
//     through publish.validate and publish.issues (J2.4). OldFactory's preview gate
//     is not ported (P24).
package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	RequestName      = "intake.request"
	InputsName       = "intake.inputs"
	BriefName        = "intake.brief"
	ResearchDoneName = "intake.research_done"
	PathName         = "intake.path"
	BriefToIssueName = "intake.brief_to_issue"
	CheckReviewName  = "intake.check_review"
)

// The paths a brief recommends, as schemas/feature-brief.json names them.
const (
	PathArchitecture   = "architecture"
	PathStandardDesign = "standard_design"
	PathDirect         = "direct"
	PathResearchFirst  = "research_first"
	PathStop           = "stop"
)

// PathAuto is the launch form's path when it presets none: the brief's
// recommendation is followed.
const PathAuto = "auto"

// Presets are the values of the launch form's path: automatic, or one of
// the paths a run can follow.
var Presets = []string{PathAuto, PathArchitecture, PathStandardDesign, PathDirect, PathStop}

// ResearchBudgetExhausted starts the reason of a run whose research budget
// is spent while the brief still recommends research first.
const ResearchBudgetExhausted = "research_budget_exhausted"

// Dir is this package's folder in the run folder, and in the agents' run
// folder of the worktree, where the drafter reads the request.
const Dir = "intake"

// The files in Dir.
const (
	StateFile   = "state.json"
	IssueFile   = "issue.json"
	RequestFile = "request.md"
)

// DraftsFile is the direct path's one-item backlog, in the run's answers
// folder, where publish.validate reads drafts.
const DraftsFile = "brief-issue.json"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Intaker{}).Builtins() {
			steps.Register(name, fn)
		}
	})
}

// Intaker runs the intake built-ins. Its zero value is the process's own.
type Intaker struct {
	Env []string // gh's environment, and PRODCAPTAIN_HOME or HOME; nil is the process's
}

// Builtins are the built-ins by name.
func (i Intaker) Builtins() map[string]steps.Func {
	// Each outcome has the step's captures, empty when it stops the run: a
	// loop's break_if reads them whatever the outcome, and a break ends the
	// loop as a success. So intake.brief's research is "" when it fails,
	// never false, which would end the drafts and go on to the path.
	return map[string]steps.Func{
		RequestName:      i.step((*intake).request, map[string]string{"source": "", "number": "", "request": ""}),
		InputsName:       i.step((*intake).inputs, map[string]string{"input": "", "request": ""}),
		BriefName:        i.step((*intake).brief, map[string]string{"research": "", "brief": "", "recommended": "", "research_path": "", "args": ""}),
		ResearchDoneName: i.step((*intake).researchDone, nil),
		PathName:         i.step((*intake).path, map[string]string{"path": "", "brief": ""}),
		BriefToIssueName: i.step((*intake).briefToIssue, map[string]string{"drafts": ""}),
		CheckReviewName:  i.step((*intake).checkReview, map[string]string{"pass": "false", "plan_sha256": ""}),
	}
}

func (i Intaker) getenv(name string) string {
	env := i.Env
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

// intake is one run of a built-in.
type intake struct {
	Intaker
	ctx     context.Context
	in      steps.Input
	profile *profile.Profile
	project profile.Project
	ctxDocs contextDocs
	pins    profile.Pins
	gh      ghx.Client
}

// contextDocs is what the profile's context says beyond profile.Project.
type contextDocs struct {
	CanonicalDocs []string `json:"canonical_docs"`
	ResearchDir   string   `json:"research_dir"`
}

// stop ends a step for a person: failed, or blocked, with the next action.
type stop struct{ outcome steps.Outcome }

func (s *stop) Error() string { return s.outcome.Reason }

// fail is a failed outcome, as an error, so a helper deep in a step can end
// it.
func fail(reason, next string) error { return &stop{steps.Failed(reason, next)} }

// afresh is a next action that starts feature intake again in this
// worktree, as then says: the files this run wrote there and still holds,
// its brief's and its research, are named to move out first, as a new run
// starts only from a clean worktree (the preflight's worktree.clean) and
// replaces no brief it didn't write.
func (n *intake) afresh(then string) string {
	s, found, err := ReadState(n.in.RunDir)
	if err != nil || !found {
		return then
	}
	var left []string
	for _, rel := range append(slices.Sorted(maps.Keys(s.Written)), append(slices.Clone(s.Research), s.Pending)...) {
		if rel == "" || slices.Contains(left, rel) {
			continue
		}
		if _, err := os.Lstat(n.abs(rel)); err == nil {
			left = append(left, rel)
		}
	}
	if len(left) == 0 {
		return then
	}
	return "first move " + strings.Join(left, ", ") + " out of the worktree, keeping them elsewhere to read: a new run starts only from a clean worktree, " +
		"and doesn't replace a brief it didn't write. Then " + then
}

// resume is the next action that fixes, then resumes the run.
func (n *intake) resume(fix string) string {
	return fix + ", then `prodcaptain resume " + n.in.RunID() + "`"
}

// step makes op a built-in: it opens the run's intake, and turns a stop, or
// a gh command that failed, into its outcome.
func (i Intaker) step(op func(*intake) (steps.Result, error), empty map[string]string) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		n, err := i.open(ctx, in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(n)
		var (
			stopped *stop
			denied  *ghx.PermissionError
			limited *ghx.RateLimitError
			ghErr   *ghx.CommandError
		)
		switch {
		case err == nil:
		case errors.As(err, &stopped):
			res, err = steps.Result{Outcome: stopped.outcome}, nil
		case errors.As(err, &denied):
			res, err = steps.Result{Outcome: steps.Failed("gh "+strings.Join(denied.Args, " ")+": permission denied: "+denied.Message, denied.Next)}, nil
		case errors.As(err, &limited):
			res, err = steps.Result{Outcome: steps.Failed(err.Error(), limited.Next())}, nil
		case errors.As(err, &ghErr):
			res, err = steps.Result{Outcome: steps.Failed(err.Error(), n.resume("fix what it reports, such as the network or a sign-in"))}, nil
		default:
			return steps.Result{}, err
		}
		if res.Captures == nil && empty != nil {
			res.Captures = empty
		}
		return res, nil
	}
}

func (i Intaker) open(ctx context.Context, in steps.Input) (*intake, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("an intake step needs a run and its worktree")
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(i.getenv)
	if err != nil {
		return nil, err
	}
	prof, err := profile.Load(home, run.Project)
	if err != nil {
		return nil, err
	}
	pr, err := prof.Project()
	if err != nil {
		return nil, err
	}
	var shape struct {
		Context contextDocs `json:"context"`
	}
	if err := json.Unmarshal(prof.Doc, &shape); err != nil {
		return nil, fmt.Errorf("profile %s: %w", prof.Path, err)
	}
	if shape.Context.ResearchDir == "" {
		shape.Context.ResearchDir = DefaultResearchDir
	}
	shape.Context.ResearchDir = strings.TrimRight(shape.Context.ResearchDir, "/") + "/"
	pins, err := profile.ReadPins(in.RunDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the run's pins: %w", err)
	}
	env := i.Env
	if env == nil {
		env = os.Environ()
	}
	return &intake{Intaker: i, ctx: ctx, in: in, profile: prof, project: pr, ctxDocs: shape.Context, pins: pins,
		gh: ghx.Client{Dir: in.ProjectRoot, Env: env}}, nil
}

// DefaultResearchDir is where research documents go when the profile sets no
// context.research_dir.
const DefaultResearchDir = "docs/research/"

// Source is what the intake started from: a goal, or an issue of the
// profile's repository.
type Source struct {
	Kind   string  `json:"kind"`
	Ref    *string `json:"ref"`
	Number int     `json:"number,omitempty"`
	URL    string  `json:"url,omitempty"`
}

// State is the run's intake record, in the run folder: what it started from,
// the brief it wrote, the research it recorded and the path it took. A
// resume reuses it.
type State struct {
	V      int    `json:"v"`
	Source Source `json:"source"`
	// Preset is the launch form's path, or PathAuto.
	Preset string `json:"preset"`
	Slug   string `json:"slug"`
	// Brief is the brief's path in the worktree; Written, the sha256 of each
	// file this run last wrote, by path.
	Brief   string            `json:"brief"`
	Written map[string]string `json:"written"`
	// Research are the research documents recorded, in order; Pending, the
	// one the research pass under way writes.
	Research []string `json:"research"`
	Pending  string   `json:"pending"`
	// Path is the path the run followed, once intake.path decided it.
	Path string `json:"path"`
}

func (n *intake) statePath() string { return n.runFile(StateFile) }

// ReadState reads the run's intake record; ok is false before
// intake.request wrote it.
func ReadState(runDir string) (s State, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, Dir, StateFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, false, fmt.Errorf("%s: %w", filepath.Join(runDir, Dir, StateFile), err)
	}
	if s.Written == nil {
		s.Written = map[string]string{}
	}
	return s, true, nil
}

// state is the run's intake record, which intake.request starts.
func (n *intake) state() (State, error) {
	s, ok, err := ReadState(n.in.RunDir)
	if err != nil {
		return State{}, err
	}
	if !ok {
		return State{}, fmt.Errorf("there is no intake record at %s: intake.request writes it first", n.statePath())
	}
	return s, nil
}

func (n *intake) save(s State) error { return stateio.WriteJSONDurable(n.statePath(), s) }

// abs is the worktree path rel.
func (n *intake) abs(rel string) string {
	return filepath.Join(n.in.ProjectRoot, filepath.FromSlash(rel))
}

// agentRel is name in this package's folder of the agents' run folder, as a
// worktree path.
func (n *intake) agentRel(name string) string {
	return filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(n.in.RunID())), Dir, name))
}

// repo is the profile's github.repo, which an issue source and the direct
// path's issue belong to.
func (n *intake) repo() (string, error) {
	repo, _, err := n.profile.GitHub()
	if err != nil {
		return "", err
	}
	if repo == "" {
		return "", fail("the profile "+n.profile.ID+" names no github.repo", n.afresh("set github.repo in "+n.profile.Path+", then "+n.in.AbandonThenRerun()))
	}
	return repo, nil
}

// ok is the ok result with these captures as its output.
func ok(captures map[string]string, output any) steps.Result {
	if output == nil {
		output = captures
	}
	return steps.Result{Outcome: steps.OK(), Output: output, Captures: captures}
}

// oneLine is s with its runs of white space, line breaks included, made one
// space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func short(sum string) string { return sum[:min(len(sum), 7)] }

func itoa(n int) string { return strconv.Itoa(n) }

// orNone is the list joined, or "none".
func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, "; ")
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return slices.Clip(s)
}
