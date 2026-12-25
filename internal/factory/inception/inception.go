// Package inception is project inception (J8): the built-ins of the
// project-inception workflow around its agent steps. It ports OldFactory's inception
// (inception.go at a903784), with these differences:
//
//   - The run starts in a checkout no profile names: inception.check checks
//     New project's prerequisites and the operator's confirmation and, once
//     both hold, records the greenfield selection the inception skills'
//     guard reads, before profile.init writes the profile. So a run that
//     stops after profile.init leaves a profile New project still takes.
//     inception.start writes the record again only when the guard doesn't
//     pass.
//   - There is one gate, the contracts gate (P24). OldFactory's preview gate of the
//     repository setup is gone: inception.check_shape validates the project
//     shape's setup block once its step ends and records its sha256, and
//     inception.apply applies only that block, unchanged.
//   - inception.apply creates only the labels and milestones the repository
//     lacks, never deletes or edits one, and reads what exists afresh on
//     every run of the step, so a resume after a crash creates nothing twice
//     (P15). It writes through ghx, paced. It does not create the
//     repository: New project starts in a checkout whose origin is on GitHub.
//   - The plan reviews are the design paths' (design.plan_input, design.plan
//     and design.review), on the design record inception.start writes.
package inception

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
	"strconv"
	"strings"
	"sync"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/design"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	CheckName      = "inception.check"
	StartName      = "inception.start"
	CheckShapeName = "inception.check_shape"
	ApplyName      = "inception.apply"
)

// Confirmed is the value of the launch form's confirmation that no product
// is built and there is no delivery history (J8.1).
const Confirmed = "confirmed"

// Dir is this package's folder in the run folder; StateFile, its record.
const (
	Dir       = "inception"
	StateFile = "state.json"
	// ShapeCopy is the project shape inception.check_shape checked, kept in
	// the run's inception folder.
	ShapeCopy = "shape.md"
)

// The folders the profile may set, and their defaults.
const (
	defaultResearchDir     = "docs/research/"
	defaultArchitectureDir = "docs/"
)

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Inception{}).Builtins() {
			steps.Register(name, fn)
		}
	})
}

// Inception runs the built-ins. Its zero value is the process's own.
type Inception struct {
	Env   []string // git's and gh's environment, with PRODCAPTAIN_HOME or HOME; nil is the process's
	Now   func() time.Time
	Pacer *ghx.Pacer // nil is ghx.Writes
	// wrote, when set, is called right after each GitHub write: a test's
	// crash point.
	wrote func()
}

// Builtins are the built-ins by name.
func (i Inception) Builtins() map[string]steps.Func {
	return map[string]steps.Func{
		CheckName:      i.check,
		StartName:      i.step((*run).start),
		CheckShapeName: i.step((*run).checkShape),
		ApplyName:      i.step((*run).apply),
	}
}

// State is the run's inception record: the outputs' paths, which
// inception.start decides once, and what the later steps recorded.
type State struct {
	V         int    `json:"v"`
	ProfileID string `json:"profile_id"`
	// Brief and Journeys are the brief and user_journey roles' documents.
	Brief    string `json:"brief"`
	Journeys string `json:"journeys"`
	Research string `json:"research"`
	// Shape is the project-shape output, whose setup block repository setup
	// applies; ShapeSHA256 is its sha256 once inception.check_shape
	// validated it.
	Shape        string `json:"shape"`
	ShapeSHA256  string `json:"shape_sha256"`
	Architecture string `json:"architecture"`
	Security     string `json:"security"`
	Contracts    string `json:"contracts"`
	Manifest     string `json:"manifest"`
	Plan         string `json:"plan"`
	Review       string `json:"review"`
	// BaseGitSHA is HEAD when the inception started: the contract manifest
	// lists what changed since.
	BaseGitSHA string `json:"base_git_sha"`
	Repo       string `json:"repo"`
	BaseBranch string `json:"base_branch"`
	// Created is every label and milestone inception.apply created, in any
	// attempt, each recorded as soon as GitHub created it: a resume after an
	// attempt that failed finds those already there, and creates only the
	// rest.
	Created []string `json:"created,omitempty"`
	// Applied is set once inception.apply wrote the profile's github fields.
	Applied *Applied `json:"applied,omitempty"`
}

// Applied is what inception.apply did: the setup block it applied, by its
// sha256, and the labels and milestones its last attempt created (State's
// Created has every attempt's).
type Applied struct {
	ShapeSHA256 string   `json:"shape_sha256"`
	Created     []string `json:"created"`
}

// ReadState reads the run's inception record; ok is false before
// inception.start wrote it.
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
	return s, true, nil
}

func (i Inception) getenv(name string) string {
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

func (i Inception) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

// check is inception.check (J8.1), the run's first step: New project's
// prerequisites (guard.NewProject) hold for the run's worktree, and with.
// confirmed is Confirmed, the operator's confirmation in the launch form that
// no product is built and there is no delivery history. Missing contract
// documents never decide it. A prerequisite that fails blocks the run, with
// its fix, and a resume checks again, but for a profile that names the
// checkout, which no fix there clears: the run is ended first, for
// onboarding. A missing confirmation fails it, for a
// new run, since a resume keeps the launch form's values. Once both hold, and
// no profile names the checkout yet, it records the greenfield selection for
// the profile profile.init writes next, with.id or else profile.DefaultID's.
func (i Inception) check(ctx context.Context, in steps.Input) (steps.Result, error) {
	dir := in.ProjectRoot
	if dir == "" {
		dir = in.WorkingDir
	}
	if dir == "" {
		return steps.Result{}, errors.New("inception.check needs the run's worktree")
	}
	home, err := profile.Home(i.getenv)
	if err != nil {
		return steps.Result{}, err
	}
	top, problems := guard.NewProject(ctx, home, dir)
	if len(problems) > 0 {
		var reasons, fixes []string
		for _, p := range problems {
			reasons, fixes = append(reasons, p.Message), append(fixes, p.Fix)
		}
		next := strings.Join(fixes, "; ")
		switch id := in.RunID(); {
		case id == "":
		case slices.Contains(fixes, guard.OnboardFix):
			// A profile names the checkout: a resume would block again.
			next = "end this run with `prodcaptain abandon " + id + "`, then " + next
		default:
			next += ", then `prodcaptain resume " + id + "`"
		}
		return steps.Result{Outcome: steps.Blocked(strings.Join(reasons, "; "), next), Output: map[string]any{"problems": problems}}, nil
	}
	if in.With["confirmed"] != Confirmed {
		next := "confirm that no product is built yet and there is no delivery history by starting New project again with nothing_built_yet=" + Confirmed +
			"; for a project with software, history or a backlog, pick Onboard existing project"
		if id := in.RunID(); id != "" {
			next = "end this run with `prodcaptain abandon " + id + "`, then " + next
		}
		return steps.Result{Outcome: steps.Failed("New project needs the operator's confirmation that no product is built and there is no delivery history", next)}, nil
	}
	// The selection is recorded now, before profile.init writes the profile:
	// a run that stops anywhere after it leaves a profile project.new still
	// takes, so a rerun or a new run continues this inception.
	if _, err := profile.ForWorktree(home, top); errors.Is(err, fs.ErrNotExist) {
		id := in.With["id"]
		if id == "" {
			id = profile.DefaultID(top)
		}
		head, err := gitx.Repo{Dir: top, Env: i.Env}.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return steps.Result{}, err
		}
		// An id profile.init refuses fails there, with its fix.
		if profile.ValidID(id) {
			if err := writeSelection(ctx, i.Env, top, id, strings.TrimSpace(head), in.RunID(), i.now()); err != nil {
				return steps.Result{}, err
			}
		}
	} else if err != nil {
		return steps.Result{}, err
	}
	out := map[string]string{"worktree": top}
	return steps.Result{Outcome: steps.OK(), Output: out, Captures: out}, nil
}

// run is one run of a built-in after profile.init.
type run struct {
	Inception
	ctx     context.Context
	in      steps.Input
	home    string
	profile *profile.Profile
	project profile.Project
	dirs    contextDirs
}

// contextDirs are the profile's folders beyond profile.Project's plans_dir.
type contextDirs struct {
	ResearchDir     string `json:"research_dir"`
	ArchitectureDir string `json:"architecture_dir"`
}

// stop ends a step for a person: failed, with the next action.
type stop struct{ outcome steps.Outcome }

func (s *stop) Error() string { return s.outcome.Reason }

func fail(reason, next string) error { return &stop{steps.Failed(reason, next)} }

func (i Inception) step(op func(*run) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		r, err := i.open(ctx, in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(r)
		var stopped *stop
		if errors.As(err, &stopped) {
			return steps.Result{Outcome: stopped.outcome}, nil
		}
		return res, err
	}
}

func (i Inception) open(ctx context.Context, in steps.Input) (*run, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("an inception step needs a run and its worktree")
	}
	rec, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(i.getenv)
	if err != nil {
		return nil, err
	}
	prof, err := profile.Load(home, rec.Project)
	if err != nil {
		return nil, err
	}
	pr, err := prof.Project()
	if err != nil {
		return nil, err
	}
	var shape struct {
		Context contextDirs `json:"context"`
	}
	if err := json.Unmarshal(prof.Doc, &shape); err != nil {
		return nil, fmt.Errorf("profile %s: %w", prof.Path, err)
	}
	dirs := shape.Context
	dirs.ResearchDir = folder(dirs.ResearchDir, defaultResearchDir)
	dirs.ArchitectureDir = folder(dirs.ArchitectureDir, defaultArchitectureDir)
	return &run{Inception: i, ctx: ctx, in: in, home: home, profile: prof, project: pr, dirs: dirs}, nil
}

// folder is dir ending with a slash, or def when dir is "".
func folder(dir, def string) string {
	if dir == "" {
		return def
	}
	return strings.TrimRight(dir, "/") + "/"
}

func (r *run) abs(rel string) string { return filepath.Join(r.in.ProjectRoot, filepath.FromSlash(rel)) }

func (r *run) exists(rel string) bool {
	_, err := os.Lstat(r.abs(rel))
	return err == nil
}

// resume is the next action that fixes, then resumes the run.
func (r *run) resume(fix string) string {
	return fix + ", then `prodcaptain resume " + r.in.RunID() + "`"
}

func (r *run) git() gitx.Repo { return gitx.Repo{Dir: r.in.ProjectRoot, Env: r.Env} }

func (r *run) statePath() string { return filepath.Join(r.in.RunDir, Dir, StateFile) }

func (r *run) save(s State) error { return stateio.WriteJSONDurable(r.statePath(), s) }

// state is the run's inception record, which inception.start writes.
func (r *run) state() (State, error) {
	s, ok, err := ReadState(r.in.RunDir)
	if err != nil {
		return State{}, err
	}
	if !ok {
		return State{}, fmt.Errorf("there is no inception record at %s: %s writes it first", r.statePath(), StartName)
	}
	return s, nil
}

// start is inception.start, after profile.init and the run's claim. It
// needs the profile at lifecycle inception with its brief and user_journey
// roles and a GitHub repository and base branch. The operator's greenfield
// selection, in the worktree's guard.SelectionRecord, which the inception
// skills' guard reads, is normally there already, from inception.check:
// start writes it, with .factory/ ignored through the repository's
// info/exclude, only when the guard doesn't pass. It records HEAD as the
// inception's base, and names the outputs, each at the first free name:
//
//   - research: <research_dir>/<date>-<id>-greenfield.md;
//   - shape: <architecture_dir>/<date>-<id>-project-shape.md;
//   - architecture: <architecture_dir>/<date>-<id>-solution-architecture.md;
//   - security: <architecture_dir>/<date>-<id>-security.md;
//   - contracts and manifest: <plans_dir>/<id>.contracts.md and .json, as
//     contract.manifest names them for a profile at lifecycle inception;
//   - plan, <plans_dir>/<date>-<id>.md, and review, its .review.md.
//
// It also writes the design record the plan reviews read (design.Save). A
// resume reuses both records. Captures: each path, base_git_sha, repo, base,
// prior_outputs (the outputs the contract manifest allows), and the
// arguments and inputs of each agent step.
func (r *run) start() (steps.Result, error) {
	if r.project.Lifecycle != profile.LifecycleInception {
		return steps.Result{}, fail("the profile "+r.profile.ID+" is "+r.project.Lifecycle+", not at lifecycle inception",
			"pick Onboard existing project to reassess an active project")
	}
	s, found, err := ReadState(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !found {
		if s, err = r.newState(); err != nil {
			return steps.Result{}, err
		}
	}
	if err := r.recordSelection(s); err != nil {
		return steps.Result{}, err
	}
	if !found {
		if err := r.save(s); err != nil {
			return steps.Result{}, err
		}
		ds := design.State{V: 1, Entry: design.EntryInception, Slug: s.ProfileID, Brief: s.Brief, Research: s.Research,
			Architecture: s.Architecture, Contracts: s.Contracts, Manifest: s.Manifest, Plan: s.Plan, Review: s.Review,
			BaseGitSHA: s.BaseGitSHA, IntakeResearch: []string{}, Reviews: []design.Review{}, PlanInputs: []string{s.Shape, s.Security}}
		if err := design.Save(r.in.RunDir, ds); err != nil {
			return steps.Result{}, err
		}
	}
	return r.started(s), nil
}

func (r *run) newState() (State, error) {
	brief, ok := r.project.Doc("brief")
	if !ok {
		return State{}, fail("the profile has no brief role", r.resume("add the brief role to context.docs in "+r.profile.Path))
	}
	journeys, ok := r.project.Doc("user_journey")
	if !ok {
		return State{}, fail("the profile has no user_journey role", r.resume("add the user_journey role to context.docs in "+r.profile.Path))
	}
	repo, base, err := r.profile.GitHub()
	if err != nil {
		return State{}, err
	}
	if repo == "" || base == "" {
		return State{}, fail("the profile names no GitHub repository and base branch", r.resume("set github.repo and github.base_branch in "+r.profile.Path))
	}
	head, err := r.git().Run(r.ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return State{}, err
	}
	id, date, plans := r.profile.ID, r.now().UTC().Format("2006-01-02"), r.project.PlansDir
	s := State{V: 1, ProfileID: id, Brief: brief.Path, Journeys: journeys.Path, BaseGitSHA: strings.TrimSpace(head), Repo: repo, BaseBranch: base,
		Contracts: plans + id + ".contracts.md", Manifest: plans + id + ".contracts.json"}
	for _, rel := range []string{s.Contracts, s.Manifest} {
		if r.exists(rel) {
			return State{}, fail("the inception would write over "+rel, r.resume("move "+rel+" out of the way"))
		}
	}
	s.Research = r.free(r.dirs.ResearchDir+date+"-"+id+"-greenfield", ".md")
	s.Shape = r.free(r.dirs.ArchitectureDir+date+"-"+id+"-project-shape", ".md")
	s.Architecture = r.free(r.dirs.ArchitectureDir+date+"-"+id+"-solution-architecture", ".md")
	s.Security = r.free(r.dirs.ArchitectureDir+date+"-"+id+"-security", ".md")
	s.Plan = r.free(plans+date+"-"+id, ".md")
	s.Review = strings.TrimSuffix(s.Plan, ".md") + ".review.md"
	return s, nil
}

// free is base+ext, or base-<n>+ext with the first n from 2 that names no
// file, so the inception never writes over a document a person keeps.
func (r *run) free(base, ext string) string {
	rel := base + ext
	for n := 2; r.exists(rel) || r.exists(strings.TrimSuffix(rel, ".md")+".review.md"); n++ {
		rel = base + "-" + strconv.Itoa(n) + ext
	}
	return rel
}

// recordSelection records the operator's greenfield selection, which the launch form
// confirmed, for the profile and this worktree from the inception's base,
// unless the record there already passes the guard: inception.check wrote it
// before profile.init, or an earlier run of this inception did.
func (r *run) recordSelection(s State) error {
	if guard.Greenfield(r.ctx, r.in.ProjectRoot, r.profile.Path) == nil {
		return nil
	}
	if err := writeSelection(r.ctx, r.Env, r.in.ProjectRoot, s.ProfileID, s.BaseGitSHA, r.in.RunID(), r.now()); err != nil {
		return err
	}
	if err := guard.Greenfield(r.ctx, r.in.ProjectRoot, r.profile.Path); err != nil {
		return fail("the greenfield selection "+guard.SelectionRecord+" doesn't pass the guard: "+err.Error(), r.in.AbandonThenRerun())
	}
	return nil
}

// writeSelection writes the greenfield selection record of the checkout at
// root for the profile id, from the starting commit, as the operator's
// confirmation in the launch form of the run runID, after ignoreFactoryDir.
func writeSelection(ctx context.Context, env []string, root, id, startingCommit, runID string, now time.Time) error {
	repo := gitx.Repo{Dir: root, Env: env}
	top, err := repo.Run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if err := ignoreFactoryDir(ctx, repo); err != nil {
		return err
	}
	record := map[string]string{
		"profile_id": id, "worktree": strings.TrimSpace(top), "starting_commit": startingCommit, "mode": "greenfield",
		"approver":   "the operator, in the New project launch form of run " + runID,
		"decided_at": now.UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(root, filepath.FromSlash(guard.SelectionRecord))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { // #nosec G301 -- a folder of the project
		return err
	}
	return stateio.WriteFileDurable(path, append(data, '\n'))
}

// ignoreFactoryDir has git ignore .factory/, where the selection record is,
// through the repository's info/exclude, so it never shows as a change.
func ignoreFactoryDir(ctx context.Context, repo gitx.Repo) error {
	// Judged with the step's git environment, as every other git call here.
	if _, err := repo.Run(ctx, "check-ignore", "-q", "--no-index", ".factory/"); err == nil {
		return nil
	}
	common, err := repo.Run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	exclude := filepath.Join(strings.TrimSpace(common), "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil { // #nosec G301 -- git's own folder
		return err
	}
	// Appended in one write, never by replacing the file: linked worktrees
	// share it. The newline before it ends a last line that has none.
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) // #nosec G302 G304 -- git's own file and mode
	if err != nil {
		return err
	}
	_, werr := f.WriteString("\n.factory/\n")
	if err := f.Close(); werr == nil {
		werr = err
	}
	return werr
}

// ChecksFile is the file of the agents' folder where the plan's test
// commands go (#198), which checks.confirm shows.
const ChecksFile = "checks.json"

// started is inception.start's result for the record s.
func (r *run) started(s State) steps.Result {
	journeysJSON := strings.TrimSuffix(s.Journeys, ".md") + ".json"
	only := ", and no other file."
	repo := "The repository is " + s.Repo + ", on base branch " + s.BaseBranch + "; it exists on GitHub."
	captures := map[string]string{
		"brief": s.Brief, "journeys": s.Journeys, "research": s.Research, "shape": s.Shape, "architecture": s.Architecture,
		"security": s.Security, "contracts": s.Contracts, "manifest": s.Manifest, "plan": s.Plan, "review": s.Review,
		"base_git_sha": s.BaseGitSHA, "repo": s.Repo, "base": s.BaseBranch,
		// The plan's test commands, which the operator confirms as the
		// project's checks (J8.10, #198), in the agents' folder git ignores.
		"checks": path.Join(path.Dir(filepath.ToSlash(handoff.Rel(r.in.RunID()))), ChecksFile),
		// What the agent steps write besides the contract documents, which
		// the contract manifest allows: the journey builder writes
		// journeys.json beside the journeys document.
		"prior_outputs": strings.Join([]string{s.Research, s.Shape, s.Architecture, s.Security, journeysJSON}, ","),
		"intake_args":   "Interview the operator about the new project and write its product brief to " + s.Brief + only,
		"research_args": "Research what the new project " + s.ProfileID + " starts from, for its product brief " + s.Brief +
			": there is no code yet. Write Greenfield mode's five sections (supplied assets, prior repositories, integration surfaces, provider limits and unresolved brief questions) in place of the findings, and write the research document to " +
			s.Research + only,
		"research_inputs": s.Brief,
		"shape_args": "Recommend the repository and GitHub project structure of the new project from its product brief " + s.Brief +
			" and its research " + s.Research + ", and write the output to " + s.Shape + only + " " + repo +
			" End the output with the setup block, its repo naming that repository and base branch.",
		"shape_inputs": strings.Join([]string{s.Brief, s.Research}, ","),
		"architecture_args": "Design the solution architecture of the new project from its product brief " + s.Brief + ", its research " + s.Research +
			" and its project shape " + s.Shape + ", and write it to " + s.Architecture + only + " List each ADR it proposes there; the contract-doc update writes those the operator agrees to.",
		"architecture_inputs": strings.Join([]string{s.Brief, s.Research, s.Shape}, ","),
		"security_args": "Set the security baseline of the new project, from its product brief " + s.Brief + ", its solution architecture " + s.Architecture +
			" and its project shape " + s.Shape + ", and write the report to " + s.Security + only + " " + repo,
		"security_inputs": strings.Join([]string{s.Brief, s.Research, s.Shape, s.Architecture}, ","),
		"contracts_args": "Create the new project's contract documents in create mode, from its product brief " + s.Brief + ", its research " + s.Research +
			", its project shape " + s.Shape + ", its solution architecture " + s.Architecture + " and its security report " + s.Security +
			", writing each ADR the solution architecture proposes that the operator agrees to. The journeys document " + s.Journeys +
			" exists already, from the journey builder. Write the summary of what changed and why to " + s.Contracts + ".",
		"contracts_inputs": strings.Join([]string{s.Brief, s.Research, s.Shape, s.Architecture, s.Security, s.Journeys}, ","),
	}
	return steps.Result{Outcome: steps.OK(), Captures: captures, Output: s}
}

// checkShape is inception.check_shape, after the project-shape step: the
// output's setup block, its last fenced json block, must satisfy the
// project-shape-setup schema, name the profile's repository and base branch,
// and have the release label, which every plan's release-readiness issue
// carries. It records the output's sha256, the revision inception.apply may
// apply. Captures: shape_sha256, labels and milestones (the block's counts).
func (r *run) checkShape() (steps.Result, error) {
	s, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	block, text, err := r.setupBlock(s)
	if err != nil {
		return steps.Result{}, err
	}
	// The checked bytes, kept in the run folder, are what a changed project
	// shape is restored from before inception.apply.
	if err := stateio.WriteFileDurable(r.shapeCopy(), text); err != nil {
		return steps.Result{}, err
	}
	sum := contract.SHA256(text)
	s.ShapeSHA256 = sum
	if err := r.save(s); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"shape_sha256": sum, "labels": strconv.Itoa(len(block.Labels)), "milestones": strconv.Itoa(len(block.Milestones))}
	return steps.Result{Outcome: steps.OK(), Captures: captures, Output: map[string]any{"shape": s.Shape, "shape_sha256": sum, "setup": block}}, nil
}

// Label and Milestone are a setup block's.
type Label struct {
	Name        string `json:"name"`
	Family      string `json:"family"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

type Milestone struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

// Setup is the setup block the project-shape skill ends its output with.
type Setup struct {
	Repo struct {
		Owner      string `json:"owner"`
		Name       string `json:"name"`
		Visibility string `json:"visibility"`
		BaseBranch string `json:"base_branch"`
	} `json:"repo"`
	Labels     []Label     `json:"labels"`
	DocsLabel  string      `json:"docs_label"`
	Milestones []Milestone `json:"milestones"`
}

// shapeCopy is where inception.check_shape keeps the project shape it
// checked, in the run folder.
func (r *run) shapeCopy() string { return filepath.Join(r.in.RunDir, Dir, ShapeCopy) }

// setupBlock reads and checks the project shape's setup block, and gives the
// output's bytes.
func (r *run) setupBlock(s State) (Setup, []byte, error) {
	text, err := os.ReadFile(r.abs(s.Shape)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return Setup{}, nil, fail("there is no project shape at "+s.Shape, r.resume("write the project shape, ending with its setup block, to "+s.Shape))
	}
	if err != nil {
		return Setup{}, nil, err
	}
	fix := func(what string) string {
		return r.resume("fix the setup block at the end of " + s.Shape + ": " + what)
	}
	data, ok := lastJSONBlock(string(text))
	if !ok {
		return Setup{}, nil, fail("the project shape "+s.Shape+" has no setup block", fix("end the output with one fenced json block"))
	}
	if err := schema.Validate(nil, "project-shape-setup", []byte(data)); err != nil {
		return Setup{}, nil, fail("the setup block in "+s.Shape+" is not valid: "+err.Error(), fix("correct each field the error names"))
	}
	var b Setup
	if err := json.Unmarshal([]byte(data), &b); err != nil {
		return Setup{}, nil, err
	}
	repo := b.Repo.Owner + "/" + b.Repo.Name
	switch {
	case !strings.EqualFold(repo, s.Repo):
		return Setup{}, nil, fail(fmt.Sprintf("the setup block names the repository %s, not the profile's %s", repo, s.Repo), fix("name "+s.Repo+" in its repo"))
	case b.Repo.BaseBranch != s.BaseBranch:
		return Setup{}, nil, fail(fmt.Sprintf("the setup block names the base branch %s, not the profile's %s", b.Repo.BaseBranch, s.BaseBranch), fix("name "+s.BaseBranch+" as its base_branch"))
	case !slices.ContainsFunc(b.Labels, func(l Label) bool { return strings.EqualFold(l.Name, publish.ReleaseLabel) }):
		return Setup{}, nil, fail("the setup block has no "+publish.ReleaseLabel+" label, which each plan's release-readiness issue carries", fix("add the "+publish.ReleaseLabel+" label"))
	}
	return b, text, nil
}

// lastJSONBlock is the content of the last fenced ```json block of text.
func lastJSONBlock(text string) (string, bool) {
	var block, cur []string
	in, found := false, false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimRight(line, "\r")
		switch {
		case !in && strings.TrimSpace(t) == "```json":
			in, cur = true, nil
		case in && strings.TrimSpace(t) == "```":
			in, found, block = false, true, cur
		case in:
			cur = append(cur, t)
		}
	}
	return strings.Join(block, "\n"), found
}
