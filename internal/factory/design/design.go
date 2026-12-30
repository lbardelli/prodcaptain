// Package design is the design paths of feature intake (J2.5–J2.8): the
// built-ins of the standard-design workflow, which architecture-design runs
// with entry=architecture. Both are sub-workflows of feature-intake, which
// runs one when its path is architecture or standard_design, under its own
// claim. It ports OldFactory's design record (intake.go at a903784, designRecord and
// factory design paths), with these differences:
//
//   - Every step runs in the run: research-codebase headless as the designer,
//     solution-architecture (architecture path only), contract-doc-update and
//     implementation-plan interactive as the designer, and
//     implementation-plan-review read-only as the reviewer. OldFactory's manual steps
//     are gone.
//   - The contracts gate is the only gate (P24). There is no plan gate and no
//     merge prompt: a plan review that passes at the plan's sha256 binds the
//     plan, and plan-to-issues runs right after it (D5).
//   - The plan review is a loop within the research budget (P17). Each turn
//     writes or revises the plan, then a fresh read-only reviewer reviews it;
//     ProdCaptain writes the review with the plan's sha256 it reviewed.
package design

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
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	StartName     = "design.start"
	PlanInputName = "design.plan_input"
	PlanName      = "design.plan"
	ReviewName    = "design.review"
)

// The entries of standard-design: the standard path, and the architecture
// path, which architecture-design runs.
const (
	EntryStandard     = "standard"
	EntryArchitecture = "architecture"
)

// EntryInception marks the design record project inception writes with
// Save (J8.10): its plan reviews run design.plan_input, design.plan and
// design.review from the product brief, never design.start.
const EntryInception = "inception"

// paths are the intake paths each entry designs.
var paths = map[string]string{EntryStandard: intake.PathStandardDesign, EntryArchitecture: intake.PathArchitecture}

// ReviewBudgetExhausted starts the reason of a run whose plan reviews, as
// many as the research budget allows, all found Blockers.
const ReviewBudgetExhausted = "plan_review_budget_exhausted"

// ReviewSchema is the kind of the plan reviewer's answer.
const ReviewSchema = "plan-review"

// Dir is this package's folder in the run folder; StateFile, its record.
const (
	Dir       = "design"
	StateFile = "state.json"
)

// DefaultArchitectureDir is where the architecture document goes when the
// profile sets no context.architecture_dir.
const DefaultArchitectureDir = "docs/"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Designer{}).Builtins() {
			steps.Register(name, fn)
		}
	})
}

// Designer runs the design built-ins. Its zero value is the process's own.
type Designer struct {
	Env []string // git's environment, and PRODCAPTAIN_HOME or HOME; nil is the process's
	Now func() time.Time
}

// Builtins are the built-ins by name. Each outcome has the step's captures,
// empty when it stops the run: design.review's pass is "" when it fails,
// never true, which would end the plan reviews as a success.
func (d Designer) Builtins() map[string]steps.Func {
	return map[string]steps.Func{
		StartName:     d.step((*run).start, nil),
		PlanInputName: d.step((*run).planInput, map[string]string{"inputs": "", "args": ""}),
		PlanName:      d.step((*run).plan, map[string]string{"inputs": "", "plan_sha256": ""}),
		ReviewName:    d.step((*run).review, map[string]string{"pass": ""}),
	}
}

// State is the run's design record, in the run folder: the entry, the brief
// and the paths of the design's outputs, decided once by design.start, and
// the plan reviews. A resume reuses it.
type State struct {
	V     int    `json:"v"`
	Entry string `json:"entry"`
	Slug  string `json:"slug"`
	// Brief is the intake's brief, <plans_dir>/<slug>.brief.json; BriefMD,
	// its rendering.
	Brief   string `json:"brief"`
	BriefMD string `json:"brief_md"`
	// IntakeResearch are the research documents the intake loop saved.
	IntakeResearch []string `json:"intake_research"`
	Research       string   `json:"research"`
	// Architecture is "" on the standard path.
	Architecture string `json:"architecture"`
	Contracts    string `json:"contracts"`
	Manifest     string `json:"manifest"`
	Plan         string `json:"plan"`
	Review       string `json:"review"`
	// BaseGitSHA is HEAD when the design started: the contract manifest
	// lists what changed since.
	BaseGitSHA string `json:"base_git_sha"`
	// Reviews are the plan reviews, by turn.
	Reviews []Review `json:"reviews"`
	// Exhausted is set once every review the budget allows found Blockers.
	Exhausted bool `json:"exhausted"`
	// PlanInputs are the other documents every plan turn works from, such as
	// inception's project shape and security report.
	PlanInputs []string `json:"plan_inputs,omitempty"`
}

// Save writes the run's design record, which the plan reviews read: project
// inception writes one for its product brief (EntryInception).
func Save(runDir string, s State) error {
	return stateio.WriteJSONDurable(filepath.Join(runDir, Dir, StateFile), s)
}

// Review is one turn's plan review: the plan's sha256 it reviewed, and its
// verdict, "" until the reviewer answered.
type Review struct {
	PlanSHA256 string `json:"plan_sha256"`
	Verdict    string `json:"verdict"`
}

// ReadState reads the run's design record; ok is false before design.start
// wrote it.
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

// run is one run of a built-in.
type run struct {
	Designer
	ctx     context.Context
	in      steps.Input
	profile *profile.Profile
	project profile.Project
	dirs    contextDirs
	pins    profile.Pins
}

// contextDirs are the profile's folders beyond profile.Project's plans_dir,
// each ending with a slash.
type contextDirs struct {
	ResearchDir     string `json:"research_dir"`
	ArchitectureDir string `json:"architecture_dir"`
}

// stop ends a step for a person: failed, with the next action.
type stop struct{ outcome steps.Outcome }

func (s *stop) Error() string { return s.outcome.Reason }

func fail(reason, next string) error { return &stop{steps.Failed(reason, next)} }

func (d Designer) step(op func(*run) (steps.Result, error), empty map[string]string) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		r, err := d.open(ctx, in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(r)
		var stopped *stop
		if errors.As(err, &stopped) {
			res, err = steps.Result{Outcome: stopped.outcome}, nil
		}
		if err != nil {
			return steps.Result{}, err
		}
		if res.Captures == nil && empty != nil {
			res.Captures = empty
		}
		return res, nil
	}
}

func (d Designer) getenv(name string) string {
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

func (d Designer) open(ctx context.Context, in steps.Input) (*run, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("a design step needs a run and its worktree")
	}
	rec, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(d.getenv)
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
	dirs.ResearchDir = folder(dirs.ResearchDir, intake.DefaultResearchDir)
	dirs.ArchitectureDir = folder(dirs.ArchitectureDir, DefaultArchitectureDir)
	pins, err := profile.ReadPins(in.RunDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the run's pins: %w", err)
	}
	return &run{Designer: d, ctx: ctx, in: in, profile: prof, project: pr, dirs: dirs, pins: pins}, nil
}

// folder is dir ending with a slash, or def when dir is "".
func folder(dir, def string) string {
	if dir == "" {
		return def
	}
	return strings.TrimRight(dir, "/") + "/"
}

func (r *run) statePath() string { return filepath.Join(r.in.RunDir, Dir, StateFile) }

func (r *run) save(s State) error { return Save(r.in.RunDir, s) }

// state is the run's design record, which design.start writes.
func (r *run) state() (State, error) {
	s, ok, err := ReadState(r.in.RunDir)
	if err != nil {
		return State{}, err
	}
	if !ok {
		return State{}, fmt.Errorf("there is no design record at %s: %s writes it first", r.statePath(), StartName)
	}
	return s, nil
}

func (r *run) abs(rel string) string {
	return filepath.Join(r.in.ProjectRoot, filepath.FromSlash(rel))
}

func (r *run) exists(rel string) bool {
	_, err := os.Lstat(r.abs(rel))
	return err == nil
}

// resume is the next action that fixes, then resumes the run.
func (r *run) resume(fix string) string {
	return fix + ", then `prodcaptain resume " + r.in.RunID() + "`"
}

func (r *run) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// start is design.start (J2.5). Its input, entry: standard or
// architecture. It reads the intake's record, which must have followed the
// entry's path, with its brief unchanged, then records HEAD as the design's
// base and names the design's outputs:
//
//   - research: <research_dir>/<date>-<slug>-design.md;
//   - architecture (architecture path only):
//     <architecture_dir>/<date>-<slug>-solution-architecture.md;
//   - contracts, the contract-doc update's summary: <plans_dir>/<slug>.contracts.md,
//     and manifest, <plans_dir>/<slug>.contracts.json;
//   - plan, <plans_dir>/<date>-<slug>.md, and review, its .review.md.
//
// A research, architecture or plan path already taken gets the first free
// -<n> suffix. A resume reuses the record. Captures: each path, base_git_sha,
// brief, slug, prior_outputs (the research and architecture, which the
// manifest allows), and the arguments and inputs of the research,
// architecture and contract-doc steps.
func (r *run) start() (steps.Result, error) {
	entry := r.in.With["entry"]
	want, known := paths[entry]
	if !known {
		return steps.Result{}, fmt.Errorf("with.entry %q must be %s or %s", entry, EntryStandard, EntryArchitecture)
	}
	s, found, err := ReadState(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if found && s.Entry != entry {
		return steps.Result{}, fmt.Errorf("the design record is for entry %s, not %s", s.Entry, entry)
	}
	if o, err := r.linked(); err != nil || o != nil {
		if err != nil {
			return steps.Result{}, err
		}
		return *o, nil
	}
	if !found {
		if s, err = r.newState(entry, want); err != nil {
			return steps.Result{}, err
		}
		if err := r.save(s); err != nil {
			return steps.Result{}, err
		}
	}
	return r.started(s), nil
}

// newState is a design record for the intake's brief.
func (r *run) newState(entry, want string) (State, error) {
	is, ok, err := intake.ReadState(r.in.RunDir)
	if err != nil {
		return State{}, err
	}
	if !ok || is.Brief == "" {
		return State{}, fmt.Errorf("there is no feature brief: the design paths run in feature-intake, after %s", intake.PathName)
	}
	if is.Path != want {
		return State{}, fmt.Errorf("the intake followed the %s path, not %s", is.Path, want)
	}
	data, err := os.ReadFile(r.abs(is.Brief)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, fail("the brief "+is.Brief+" is gone", r.resume("restore "+is.Brief))
	}
	if err != nil {
		return State{}, err
	}
	if contract.SHA256(data) != is.Written[is.Brief] {
		return State{}, fail("the brief "+is.Brief+" changed after the intake wrote it", r.resume("restore "+is.Brief))
	}
	head, err := gitx.Repo{Dir: r.in.ProjectRoot, Env: r.Env}.Run(r.ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return State{}, err
	}
	date := r.now().UTC().Format("2006-01-02")
	plans := r.project.PlansDir
	s := State{V: 1, Entry: entry, Slug: is.Slug, Brief: is.Brief, BriefMD: strings.TrimSuffix(is.Brief, ".json") + ".md",
		IntakeResearch: slices.Clone(is.Research), BaseGitSHA: strings.TrimSpace(head), Reviews: []Review{},
		Contracts: plans + is.Slug + ".contracts.md", Manifest: plans + is.Slug + ".contracts.json"}
	// The contract-doc update and contract.manifest write these two at the
	// brief's fixed names, as the intake writes the brief: one already there
	// is a document a person keeps, never written over.
	for _, rel := range []string{s.Contracts, s.Manifest} {
		if r.exists(rel) {
			return State{}, fail("the design would write over "+rel, r.resume("move "+rel+" out of the way"))
		}
	}
	if s.IntakeResearch == nil {
		s.IntakeResearch = []string{}
	}
	s.Research = r.free(r.dirs.ResearchDir+date+"-"+is.Slug+"-design", ".md")
	if entry == EntryArchitecture {
		s.Architecture = r.free(r.dirs.ArchitectureDir+date+"-"+is.Slug+"-solution-architecture", ".md")
	}
	s.Plan = r.free(plans+date+"-"+is.Slug, ".md")
	s.Review = strings.TrimSuffix(s.Plan, ".md") + ".review.md"
	return s, nil
}

// free is base+ext, or base-<n>+ext with the first n from 2 that names no
// file, so the design never writes over a document a person keeps.
func (r *run) free(base, ext string) string {
	rel := base + ext
	for n := 2; r.exists(rel) || r.exists(strings.TrimSuffix(rel, ".md")+".review.md"); n++ {
		rel = base + "-" + strconv.Itoa(n) + ext
	}
	return rel
}

// linked is the outcome that parks a design whose project takes its contract
// documents from another project (#182): the contract-doc update and the
// contracts gate change and approve them, which only a run of that project
// does, so the design is planned there. Nil when the project holds its own.
func (r *run) linked() (*steps.Result, error) {
	home, err := profile.Home(r.getenv)
	if err != nil {
		return nil, err
	}
	src, err := contract.SourceOf(home, r.profile, r.project)
	if err != nil {
		return &steps.Result{Outcome: steps.Failed(err.Error(), "correct the profile "+r.profile.Path+", then `prodcaptain resume "+r.in.RunID()+"`")}, nil
	}
	if !src.Linked() {
		return nil, nil
	}
	a, err := PlanThere(src, r.profile.ID, r.in.RunDir)
	if err != nil {
		return nil, err
	}
	reason := "the design changes the contract documents, which are " + src.Where() + ", and only a run of that project changes them"
	next := "plan the feature in " + src.ID() + " from this run's goal: " + a.Command() + "; then end this run with `prodcaptain abandon " + r.in.RunID() + "`"
	return &steps.Result{Outcome: steps.Blocked(reason, next), Output: contract.SetupPark{ContractSetup: &a}}, nil
}

// PlanThere is Plan it in <holder>: Feature intake in src's project, which
// holds the contracts of project, with the goal of the feature-intake run in
// runDir (intake.Goal), so it isn't typed again there (#182).
func PlanThere(src contract.Source, project, runDir string) (contract.SetupAction, error) {
	goal, err := intake.Goal(runDir)
	if err != nil {
		return contract.SetupAction{}, err
	}
	values := map[string]string{}
	if goal != "" {
		values["goal"] = goal
	}
	return contract.SetupAction{Label: "Plan it in " + src.ID(), Workflow: "feature-intake", Values: values, Project: src.ID(), Worktree: src.Worktree(), Linked: true,
		Why: "The contracts of " + project + " are " + src.Where() + ": a design that changes them is planned there, from this run's goal."}, nil
}

// started is design.start's result for the record s.
func (r *run) started(s State) steps.Result {
	brief := []string{s.Brief}
	if r.exists(s.BriefMD) {
		brief = append(brief, s.BriefMD)
	}
	prior := append(slices.Clone(s.IntakeResearch), s.Research)
	contracts := append(slices.Clone(brief), s.Research)
	architecture := ""
	if s.Architecture != "" {
		prior = append(prior, s.Architecture)
		contracts = append(contracts, s.Architecture)
		architecture = "Design the solution architecture for the feature brief " + s.Brief + ", from its research " + s.Research +
			", and write it to " + s.Architecture + ", and no other file. List each ADR it proposes there; the contract-doc update writes those the operator agrees to."
	}
	contractArgs := "Update the contract documents for the feature brief " + s.Brief + ", from its research " + s.Research
	if s.Architecture != "" {
		contractArgs += " and its solution architecture " + s.Architecture + ", writing each ADR it proposes that the operator agrees to"
	}
	contractArgs += ", and write the summary of what changed and why to " + s.Contracts + "."
	captures := map[string]string{
		"brief": s.Brief, "slug": s.Slug, "base_git_sha": s.BaseGitSHA,
		"research": s.Research, "architecture": s.Architecture, "contracts": s.Contracts, "manifest": s.Manifest,
		"plan": s.Plan, "review": s.Review,
		"prior_outputs":       strings.Join(prior, ","),
		"research_args":       "Research the codebase for the feature brief " + s.Brief + ", and write the research document to " + s.Research + ", and no other file.",
		"research_inputs":     strings.Join(append(slices.Clone(brief), s.IntakeResearch...), ","),
		"architecture_args":   architecture,
		"architecture_inputs": strings.Join(append(slices.Clone(brief), s.Research), ","),
		"contracts_args":      contractArgs,
		"contracts_inputs":    strings.Join(contracts, ","),
	}
	return steps.Result{Outcome: steps.OK(), Captures: captures, Output: s}
}

// manifestRef is the approved manifest's citation, <path>@<sha256>, which
// the plan's frontmatter carries as contract_manifest.
func (r *run) manifestRef(s State) (string, error) {
	data, err := os.ReadFile(r.abs(s.Manifest)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return "", fail("there is no contract manifest at "+s.Manifest, r.in.AbandonThenRerun())
	}
	if err != nil {
		return "", err
	}
	return s.Manifest + "@" + contract.SHA256(data), nil
}

// planBase are the files every plan turn works from.
func (r *run) planBase(s State) []string {
	list := []string{s.Brief}
	if s.BriefMD != "" && r.exists(s.BriefMD) {
		list = append(list, s.BriefMD)
	}
	list = append(list, s.Manifest, s.Contracts, s.Research)
	if s.Architecture != "" {
		list = append(list, s.Architecture)
	}
	return append(list, s.PlanInputs...)
}

// briefKind names the brief the plan is written for: inception's product
// brief, or feature intake's feature brief.
func briefKind(s State) string {
	if s.Entry == EntryInception {
		return "product brief"
	}
	return "feature brief"
}

// planInput is design.plan_input (J2.7), at the turn of the plan reviews.
// The first turn writes the plan; a later one revises it to resolve every
// Blocker of the last review. With.checks (optional), the file the plan's
// test commands go to (#198). Captures: inputs and args, the plan step's.
func (r *run) planInput() (steps.Result, error) {
	s, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	turn, err := r.turn()
	if err != nil {
		return steps.Result{}, err
	}
	ref, err := r.manifestRef(s)
	if err != nil {
		return steps.Result{}, err
	}
	inputs := r.planBase(s)
	// New project's plan also names the project's test commands, which the
	// operator then confirms as its checks (J8.10, #198).
	tests := r.in.With["checks"]
	files := s.Plan + ", and no other file"
	if tests != "" {
		files = s.Plan + ", the test commands it names to " + tests + ", and no other file"
	}
	// The test commands' format and the plan check go before the manifest,
	// which stays the arguments' last sentence.
	format := ""
	if tests != "" {
		format = " " + checks.CandidatesFormat + " The code doesn't exist yet, so a command need not pass now."
	}
	// #260: the plan step checks the plan's production criteria as
	// design.plan does, before the operator accepts it, not after.
	check, err := prompt.PlanCheckCommand(s.Plan)
	if err != nil {
		return steps.Result{}, err
	}
	// #329: and that it carries the feature brief's check plan.
	if briefKind(s) == "feature brief" {
		check += " --brief " + s.Brief
	}
	format += " Before you ask the operator to accept the plan, check it with exactly `" + check +
		"` from the worktree, and fix each line it names until it passes: after this step, ProdCaptain checks the plan the same way."
	args := "Write the implementation plan for the " + briefKind(s) + " " + s.Brief + " to " + files + "." + format + " Its frontmatter cites the approved contract manifest: contract_manifest: " + ref + "."
	if turn > 0 && r.exists(s.Plan) && r.exists(s.Review) {
		inputs = append(inputs, s.Plan, s.Review)
		args = "Revise the implementation plan " + files + ", to resolve every Blocker of its review " + s.Review + "." + format +
			" Keep contract_manifest: " + ref + " in its frontmatter."
	}
	captures := map[string]string{"inputs": strings.Join(inputs, ","), "args": args}
	return steps.Result{Outcome: steps.OK(), Captures: captures, Output: captures}, nil
}

// plan is design.plan, after the plan step of a turn: the plan must exist
// and cite the approved manifest in its frontmatter. It records the plan's
// sha256 as the revision the turn's review reviews. Captures: inputs, the
// reviewer's, with the last review from the second turn on, whose Blockers
// it checks (#252), and plan_sha256.
func (r *run) plan() (steps.Result, error) {
	s, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	turn, err := r.turn()
	if err != nil {
		return steps.Result{}, err
	}
	text, err := os.ReadFile(r.abs(s.Plan)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fail("there is no plan at "+s.Plan, r.resume("write the plan to "+s.Plan))
	}
	if err != nil {
		return steps.Result{}, err
	}
	ref, problem, err := r.citation(s, text)
	if err != nil {
		return steps.Result{}, err
	}
	if problem != "" {
		return steps.Result{}, fail(problem, r.resume("write contract_manifest: "+ref+" in the frontmatter of "+s.Plan))
	}
	if problems := publish.CriteriaProblems(string(text)); len(problems) > 0 {
		return steps.Result{}, fail("the plan "+s.Plan+" has production criteria without their own **P<n>, which publication needs: "+strings.Join(problems, "; "),
			r.resume(publish.CriteriaFix(s.Plan)))
	}
	if problems, err := r.checkPlanProblems(s, text); err != nil {
		return steps.Result{}, err
	} else if len(problems) > 0 {
		return steps.Result{}, fail("the plan "+s.Plan+" doesn't carry the check plan of the feature brief "+s.Brief+", which its issues need: "+strings.Join(problems, "; "),
			r.resume(publish.CheckPlanFix(s.Plan, s.Brief)))
	}
	sum := contract.SHA256(text)
	for len(s.Reviews) <= turn {
		s.Reviews = append(s.Reviews, Review{})
	}
	s.Reviews[turn] = Review{PlanSHA256: sum}
	if err := r.save(s); err != nil {
		return steps.Result{}, err
	}
	inputs := []string{s.Plan, s.Manifest, s.Brief, s.Contracts}
	if turn > 0 && r.exists(s.Review) {
		inputs = append(inputs, s.Review)
	}
	captures := map[string]string{"inputs": strings.Join(inputs, ","), "plan_sha256": sum}
	return steps.Result{Outcome: steps.OK(), Captures: captures, Output: captures}, nil
}

// checkPlanProblems are the check plan lines of the feature brief that the
// plan text doesn't carry word for word in its Check plan section (#329):
// none for inception's product brief, which has no check plan.
func (r *run) checkPlanProblems(s State, text []byte) ([]string, error) {
	if briefKind(s) != "feature brief" {
		return nil, nil
	}
	data, err := os.ReadFile(r.abs(s.Brief)) // #nosec G304 -- a worktree file
	if err != nil {
		return nil, err
	}
	problems, err := publish.BriefCheckPlanProblems(string(text), data)
	if err != nil {
		return nil, fmt.Errorf("the brief %s: %w", s.Brief, err)
	}
	return problems, nil
}

// citation is the approved manifest's citation, ref, and, when the plan text
// doesn't carry it as contract_manifest in its frontmatter, why not.
func (r *run) citation(s State, text []byte) (ref, problem string, err error) {
	if ref, err = r.manifestRef(s); err != nil {
		return "", "", err
	}
	cited, err := contract.Frontmatter(string(text), "contract_manifest")
	switch {
	case err != nil:
		return ref, "the plan " + s.Plan + ": " + err.Error(), nil
	case cited != ref:
		return ref, fmt.Sprintf("the plan %s cites contract_manifest %q, not the approved manifest %s", s.Plan, cited, ref), nil
	}
	return ref, "", nil
}

// turn is with.turn, the plan reviews' index from 0.
func (r *run) turn() (int, error) {
	n, err := strconv.Atoi(r.in.With["turn"])
	if err != nil || n < 0 {
		return 0, fmt.Errorf("with.turn %q must be the plan reviews' index, from 0", r.in.With["turn"])
	}
	return n, nil
}

// budget is the number of plan reviews the run may make: its pinned research
// budget (P17), and at least one.
func (r *run) budget() (int, error) {
	limits := schema.Budgets["research"]
	b, set := r.pins.Effective().Budgets["research"]
	if !set {
		b = limits.Default
	}
	if b < 0 || b > limits.Ceiling {
		return 0, fail(fmt.Sprintf("the research budget must be from 0 to %d, not %d", limits.Ceiling, b),
			"set budgets.research from 0 to "+strconv.Itoa(limits.Ceiling)+", then "+r.in.AbandonThenRerun())
	}
	return max(b, 1), nil
}

// answer is the reviewer's answer, per the run's plan-review schema.
type answer struct {
	Verdict  string   `json:"verdict"`
	Blockers []string `json:"blockers"`
	Review   string   `json:"review"`
}

// review is design.review (J2.7), after the reviewer's turn. It reads the
// answer at with.answer, in the run's answers folder, and writes the review
// to the design's review path, with the frontmatter plan_sha256, the plan's
// sha256 design.plan recorded for the turn, and verdict. The plan must not
// have changed since. Captures: pass, true when the verdict is pass.
//
// A blocked verdict with reviews left ends the turn, and the next one
// revises the plan. One on the last review the budget allows fails the run
// with plan_review_budget_exhausted, the Blockers and the next action: fix
// the plan, review it in a fresh session and save the review, then resume.
// On that resume, the step passes only when the saved review names the
// plan's current sha256 with verdict: pass.
func (r *run) review() (steps.Result, error) {
	s, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	turn, err := r.turn()
	if err != nil {
		return steps.Result{}, err
	}
	budget, err := r.budget()
	if err != nil {
		return steps.Result{}, err
	}
	if s.Exhausted {
		if reason, ok := r.passes(s); !ok {
			return steps.Result{}, fail(reason, r.exhaustedNext(s))
		}
		// The plan was fixed outside the run, so design.plan's check of its
		// citation is made again here, before plan-to-issues publishes it.
		text, err := os.ReadFile(r.abs(s.Plan)) // #nosec G304 -- a worktree file
		if err != nil {
			return steps.Result{}, err
		}
		ref, problem, err := r.citation(s, text)
		if err != nil {
			return steps.Result{}, err
		}
		if problem != "" {
			return steps.Result{}, fail(ReviewBudgetExhausted+": "+problem, r.resume("write contract_manifest: "+ref+" in the frontmatter of "+s.Plan+
				", run implementation-plan-review on it in a fresh session and save the review to "+s.Review+", its frontmatter naming the plan's plan_sha256 and verdict: pass"))
		}
		return passed(s, turn), nil
	}
	if turn >= len(s.Reviews) || s.Reviews[turn].PlanSHA256 == "" {
		return steps.Result{}, fmt.Errorf("turn %d has no plan revision: %s records it first", turn, PlanName)
	}
	a, err := r.readAnswer()
	if err != nil {
		return steps.Result{}, err
	}
	text, err := os.ReadFile(r.abs(s.Plan)) // #nosec G304 -- a worktree file
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, err
	}
	reviewed := s.Reviews[turn].PlanSHA256
	if err != nil || contract.SHA256(text) != reviewed {
		return steps.Result{}, fail("the plan "+s.Plan+" changed during its review of sha256 "+short(reviewed),
			r.resume("restore "+s.Plan+" as it was reviewed"))
	}
	doc := "---\nplan_sha256: " + reviewed + "\nverdict: " + a.Verdict + "\n---\n\n"
	if len(a.Blockers) > 0 {
		// The next turn revises the plan from this file alone, so it names
		// every Blocker of the answer, whatever the review's prose says.
		doc += "## Blockers\n\n- " + strings.Join(a.Blockers, "\n- ") + "\n\n## Review\n\n"
	}
	doc += strings.TrimSpace(a.Review) + "\n"
	if err := stateio.WriteFileDurable(r.abs(s.Review), []byte(doc)); err != nil {
		return steps.Result{}, err
	}
	s.Reviews[turn].Verdict = a.Verdict
	if a.Verdict == "pass" {
		if err := r.save(s); err != nil {
			return steps.Result{}, err
		}
		return passed(s, turn), nil
	}
	if turn+1 < budget {
		if err := r.save(s); err != nil {
			return steps.Result{}, err
		}
		captures := map[string]string{"pass": "false"}
		return steps.Result{Outcome: steps.OK(), Captures: captures,
			Output: map[string]any{"review": s.Review, "verdict": a.Verdict, "blockers": a.Blockers, "turn": turn, "budget": budget}}, nil
	}
	s.Exhausted = true
	if err := r.save(s); err != nil {
		return steps.Result{}, err
	}
	reason := fmt.Sprintf("%s: %d of %d plan reviews found Blockers in %s; unresolved: %s",
		ReviewBudgetExhausted, turn+1, budget, s.Plan, strings.Join(a.Blockers, "; "))
	return steps.Result{Outcome: steps.Failed(reason, r.exhaustedNext(s)), Captures: map[string]string{"pass": ""},
		Output: map[string]any{"review": s.Review, "unresolved": a.Blockers, "budget": budget}}, nil
}

func passed(s State, turn int) steps.Result {
	return steps.Result{Outcome: steps.OK(), Captures: map[string]string{"pass": "true"},
		Output: map[string]any{"review": s.Review, "verdict": "pass", "turn": turn}}
}

// exhaustedNext is the next action of a spent plan-review budget.
func (r *run) exhaustedNext(s State) string {
	return r.resume("fix the Blockers in " + s.Plan + ", run implementation-plan-review on it in a fresh session and save the review to " + s.Review +
		", its frontmatter naming the plan's plan_sha256 and verdict: pass")
}

// passes reports whether the review file names the plan's current sha256
// with verdict: pass, or why not.
func (r *run) passes(s State) (string, bool) {
	plan, err := os.ReadFile(r.abs(s.Plan)) // #nosec G304 -- a worktree file
	if err != nil {
		return "there is no plan at " + s.Plan, false
	}
	text, err := os.ReadFile(r.abs(s.Review)) // #nosec G304 -- a worktree file
	if err != nil {
		return "there is no review at " + s.Review, false
	}
	sum := contract.SHA256(plan)
	at, err := contract.Frontmatter(string(text), "plan_sha256")
	if err != nil {
		return "the review " + s.Review + ": " + err.Error(), false
	}
	verdict, err := contract.Frontmatter(string(text), "verdict")
	if err != nil {
		return "the review " + s.Review + ": " + err.Error(), false
	}
	switch {
	case at != sum:
		return fmt.Sprintf("%s: the review %s is of sha256 %s, not the plan's %s", ReviewBudgetExhausted, s.Review, short(at), short(sum)), false
	case verdict != "pass":
		return fmt.Sprintf("%s: the review %s has verdict %q, not pass", ReviewBudgetExhausted, s.Review, verdict), false
	}
	return "", true
}

// readAnswer reads and checks the reviewer's answer.
func (r *run) readAnswer() (answer, error) {
	name := r.in.With["answer"]
	if name == "" || name != filepath.Base(name) || !filepath.IsLocal(name) {
		return answer{}, fmt.Errorf("with.answer %q must be a file name in the run's %s folder", name, prompt.AnswersDir)
	}
	data, err := os.ReadFile(filepath.Join(r.in.RunDir, prompt.AnswersDir, name)) // #nosec G304 -- the run's own folder
	if err != nil {
		return answer{}, fmt.Errorf("read the plan review: %w", err)
	}
	content, err := handoff.Content(r.in.RunDir)
	if err != nil {
		return answer{}, err
	}
	if err := schema.Validate(content, ReviewSchema, data); err != nil {
		return answer{}, fmt.Errorf("the plan review %s: %w", name, err)
	}
	var a answer
	if err := json.Unmarshal(data, &a); err != nil {
		return answer{}, err
	}
	return a, nil
}

func short(sum string) string { return sum[:min(len(sum), 7)] }
