// Package publish publishes a reviewed plan's issues (J7): the built-ins
// publish.structure, publish.prefetch, publish.validate, publish.issues and
// publish.place: the markers, draft validation, plan binding, the ledger,
// dependencies and Project placement, with these rules:
//
//   - The plan is bound by its review, not by an approval: ProdCaptain has one
//     gate, the contracts gate (D5, P24). A plan publishes only while its
//     implementation-plan-review record names its current sha256 with
//     verdict pass, and the contract manifest it cites is approved at the
//     contracts gate with every document it lists unchanged. Every write
//     step checks that again.
//   - publish.validate requires, in a plan's publication, the guide-review
//     criterion on every item but the release-readiness one, a threshold,
//     verification, owner and timing on every production criterion, and one
//     release-readiness item labelled release, blocked by every other item.
//   - publish.structure creates, before the drafter, the labels, milestones
//     and Project Status option publication needs where they are missing,
//     only adding, as inception.apply does for a new project (#184).
//   - A refusal of the drafts is drafted again by a resume from the drafter,
//     not a new run, when the workflow names its step (#184).
//   - There is no preview gate: a publication follows only its validation.
//   - Each item's acceptance criteria are rendered as checkboxes, which
//     develop-gh reads as the issue's acceptance criteria.
//   - The publish lock is a flock held for the step, and every gh request
//     goes through ghx, which paces the writes at least 1 s apart and waits
//     out rate limits.
//   - A Project placement that fails, fails the step, so a resume places the
//     issues once the cause is fixed. Without a github.project, placement is
//     skipped.
//
// Each write first looks for its effect on GitHub, by the issue's marker, and
// reuses it, so a resumed or repeated run never creates an issue twice (P15,
// P19). The ledger in the run folder is a record, not the source of truth.
package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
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
	PrefetchName = "publish.prefetch"
	ValidateName = "publish.validate"
	IssuesName   = "publish.issues"
	PlaceName    = "publish.place"
)

// Dir is this package's folder in the run folder, and in the agents' run
// folder of the worktree, where the drafter reads the prefetched GitHub
// state. The files in the run folder are the ones the steps trust.
const Dir = "publish"

// The files in Dir of the run folder.
const (
	PublicationFile = "publication.json"
	LedgerFile      = "ledger.json"
)

// The kinds of source a publication is drafted from, as schemas/backlog.json
// names them.
const (
	KindPlan         = "plan"
	KindFeatureBrief = "feature-brief"
	KindDocs         = "docs"
	// KindTestAudit is the test audit's publication (J10): a ranked report
	// and its review, not drafts (testaudit.go).
	KindTestAudit = "test-audit"
)

// ReleaseLabel is the label of a plan's release-readiness issue.
const ReleaseLabel = "release"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Publisher{}).builtins() {
			steps.Register(name, fn)
		}
	})
}

// Publisher runs the publication built-ins. Its zero value is the process's
// own.
type Publisher struct {
	Env   []string   // gh's environment, and PRODCAPTAIN_HOME or HOME; nil is the process's
	Pacer *ghx.Pacer // nil is ghx.Writes

	// wrote, when set, is called right after each external write, before
	// anything records it. Tests kill the process there.
	wrote func()
}

// Builtin is the built-in name, run by this Publisher, or nil when it is not
// one of this package's: feature intake's tests publish through it.
func (p Publisher) Builtin(name string) steps.Func { return p.builtins()[name] }

func (p Publisher) builtins() map[string]steps.Func {
	return map[string]steps.Func{
		StructureName: p.step((*publication).structure),
		PrefetchName:  p.step((*publication).prefetch),
		ValidateName:  p.step((*publication).validate),
		IssuesName:    p.step((*publication).issues),
		PlaceName:     p.step((*publication).place),
	}
}

func (p Publisher) getenv(name string) string {
	env := p.Env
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

// publication is one run of a built-in.
type publication struct {
	Publisher
	in      steps.Input
	run     runs.Run
	home    string
	profile *profile.Profile
	github  githubConfig
	gh      ghx.Client
	schemas fs.FS
}

// githubConfig is what the profile says about where issues go.
type githubConfig struct {
	Repo  string `json:"repo"`
	Repos []struct {
		Repo string `json:"repo"`
	} `json:"repos"`
	Project   *projectConfig `json:"project"`
	DocsLabel string         `json:"docs_label"`
	// Labels are the profile's labels by family, and Milestones its
	// milestones: publish.structure creates any a repository lacks.
	Labels     map[string][]string `json:"labels"`
	Milestones []string            `json:"milestones"`
}

// repos is the profile's github.repo, then each github.repos[].repo.
func (g githubConfig) repos() []string {
	all := []string{g.Repo}
	for _, r := range g.Repos {
		all = append(all, r.Repo)
	}
	var out []string
	for _, r := range all {
		if r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// projectConfig is a GitHub Project issues are placed on: the profile's
// github.project, or the one a plan names (projectChoice).
type projectConfig struct {
	Owner  string `json:"owner"`
	Number int    `json:"number"`
	Status string `json:"status"`
}

// projectFor is the Project a publication places on: the one the plan's
// binding names, else the profile's. The Status is the profile's either way.
// It never falls back from a chosen Project to the profile's (#65).
func (p *publication) projectFor(b *binding) *projectConfig {
	if b == nil || b.Project == nil {
		return p.github.Project
	}
	c := &projectConfig{Owner: b.Project.Owner, Number: b.Project.Number}
	if p.github.Project != nil {
		c.Status = p.github.Project.Status
	}
	return c
}

// refusal stops the step for a person: it fails, and a resume tries again.
type refusal struct{ reason, next string }

func (r *refusal) Error() string { return r.reason + "; " + r.next }

// refuse is a refusal whose next action is fix, then a resume.
func (p *publication) refuse(fix, format string, a ...any) error {
	return &refusal{reason: fmt.Sprintf(format, a...), next: fix + ", then `prodcaptain resume " + p.in.RunID() + "`"}
}

// noDocsLabel refuses doc triage's publication (kind docs) when the profile
// names no github.docs_label: every docs item carries it, and Home counts the
// documentation issues by it (J6.3). next is how the step's refusal clears,
// after the label is set.
func (p *publication) noDocsLabel(kind, next string) error {
	if kind != KindDocs || strings.TrimSpace(p.github.DocsLabel) != "" {
		return nil
	}
	return &refusal{reason: "the profile names no docs label (github.docs_label), which every documentation issue carries, so nothing was created",
		next: "set github.docs_label in " + p.profile.Path + ", then " + next}
}

// again is a refusal that a new run fixes: the drafts are wrong, or the run
// is bound to a revision that is gone.
func (p *publication) again(format string, a ...any) error {
	return &refusal{reason: fmt.Sprintf(format, a...), next: p.in.AbandonThenRerun()}
}

// RefusalFile, in Dir of the run folder, holds the problems of the drafts
// publish.validate refused last; publish.prefetch gives it to the drafter
// that drafts again.
const RefusalFile = "refused-drafts.md"

// redraft is a refusal of the drafts. It records the reason in RefusalFile.
// With with.drafter, the drafter's step ID in this step's scope, the next
// action is a resume from that step: it drafts again from its source as it
// is then, told what was refused, and the run keeps everything before it. A
// corrected plan goes through its review again first, as publish.prefetch
// parks a plan changed since its review. Without it, the next action is a
// new run (again).
func (p *publication) redraft(format string, a ...any) error {
	reason := fmt.Sprintf(format, a...)
	text := "# Refused drafts\n\npublish.validate refused the last drafts. Draft every item again so that none of these problems recurs:\n\n" +
		"- " + strings.ReplaceAll(reason, "; ", "\n- ") + "\n"
	if err := stateio.WriteFileDurable(p.path(RefusalFile), []byte(text)); err != nil {
		return err
	}
	drafter := p.in.With["drafter"]
	if drafter == "" {
		return p.again("%s", reason)
	}
	step := drafter
	if dir := path.Dir(p.in.Path); p.in.Path != "" && dir != "." {
		step = path.Join(dir, drafter)
	}
	resume := "correct the drafts: `prodcaptain resume " + p.in.RunID() + " --from " + step + "` drafts them again"
	if kind, err := p.kind(); err == nil && kind != KindPlan {
		return &refusal{reason: reason, next: resume + ", told these problems, and the run keeps its earlier work"}
	}
	return &refusal{reason: reason, next: resume +
		" from the plan as it is then, told these problems, and the run keeps its earlier work. To correct the plan instead, edit it and review it again with implementation-plan-review in a fresh session first"}
}

// clearRefusal removes RefusalFile once drafts are accepted.
func (p *publication) clearRefusal() error {
	if err := os.Remove(p.path(RefusalFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// blocked parks the run until a person fixes the cause and resumes.
func (p *publication) blocked(reason, fix string) steps.Result {
	return steps.Result{Outcome: steps.Blocked(reason, fix+", then `prodcaptain resume "+p.in.RunID()+"`")}
}

// parked is a blocked outcome, as an error, so a helper deep in a step can
// park the run.
type parked struct{ res steps.Result }

func (p *parked) Error() string { return p.res.Outcome.Reason }

// step makes op a built-in: it opens the run's publication, and turns a
// refusal, a park, or a gh command that failed, into its outcome.
func (p Publisher) step(op func(*publication, context.Context) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		pb, err := p.open(in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(pb, ctx)
		if err == nil {
			return res, nil
		}
		// A failure after publish.structure created items names them.
		cause, note := err, ""
		var made *createdFirst
		if errors.As(err, &made) {
			cause, note = made.err, made.note
		}
		fail := func(reason, next string) (steps.Result, error) {
			return steps.Result{Outcome: steps.Failed(reason+note, next)}, nil
		}
		var (
			refused *refusal
			park    *parked
			denied  *ghx.PermissionError
			limited *ghx.RateLimitError
			ghErr   *ghx.CommandError
		)
		switch {
		case errors.As(cause, &park):
			return park.res, nil
		case errors.As(cause, &refused):
			return fail(refused.reason, refused.next)
		case errors.As(cause, &denied):
			return fail("gh "+strings.Join(denied.Args, " ")+": permission denied: "+denied.Message, denied.Next)
		case errors.As(cause, &limited):
			return fail(cause.Error(), limited.Next())
		case errors.As(cause, &ghErr):
			return fail(cause.Error(), "fix what it reports, such as the network or a sign-in, then `prodcaptain resume "+in.RunID()+"`")
		}
		return steps.Result{}, err
	}
}

func (p Publisher) open(in steps.Input) (*publication, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("a publication needs a run and its worktree")
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(p.getenv)
	if err != nil {
		return nil, err
	}
	prof, err := profile.Load(home, run.Project)
	if err != nil {
		return nil, err
	}
	var shape struct {
		GitHub githubConfig `json:"github"`
	}
	if err := json.Unmarshal(prof.Doc, &shape); err != nil {
		return nil, fmt.Errorf("profile %s: %w", prof.Path, err)
	}
	schemas, err := handoff.Content(in.RunDir)
	if err != nil {
		return nil, err
	}
	env := p.Env
	if env == nil {
		env = os.Environ()
	}
	return &publication{
		Publisher: p, in: in, run: run, home: home, profile: prof, github: shape.GitHub, schemas: schemas,
		gh: ghx.Client{Dir: in.ProjectRoot, Env: env, Pacer: p.Pacer},
	}, nil
}

// written marks the point right after an external write.
func (p *publication) written() {
	if p.wrote != nil {
		p.wrote()
	}
}

// path is name in this package's folder of the run folder.
func (p *publication) path(name ...string) string {
	return filepath.Join(append([]string{p.in.RunDir, Dir}, name...)...)
}

// abs is the worktree path rel.
func (p *publication) abs(rel string) string {
	return filepath.Join(p.in.ProjectRoot, filepath.FromSlash(rel))
}

// kind is with.kind, the kind of source the workflow publishes from: a
// plan by default. The drafts must name the same kind, so a drafter can't
// trade a plan's checks for another kind's.
func (p *publication) kind() (string, error) {
	switch k := p.in.With["kind"]; k {
	case "", KindPlan:
		return KindPlan, nil
	case KindFeatureBrief, KindDocs, KindTestAudit:
		return k, nil
	default:
		return "", fmt.Errorf("with.kind %q must be %s, %s, %s or %s", k, KindPlan, KindFeatureBrief, KindDocs, KindTestAudit)
	}
}

// ok is the ok result with these captures, and output.
func ok(captures map[string]string, output any) steps.Result {
	if output == nil {
		output = captures
	}
	return steps.Result{Outcome: steps.OK(), Output: output, Captures: captures}
}

// readJSON reads the JSON document at path into v.
func readJSON(path string, v any) error {
	data, err := os.ReadFile(path) // #nosec G304 -- a file of the run folder
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
