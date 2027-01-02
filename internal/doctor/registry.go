package doctor

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/factory/sandbox"
)

// The status of one check's result. Only a problem fails doctor or refuses a
// run. A warning is shown with its fix but refuses nothing, and a skipped check
// says why it did not apply.
const (
	StatusOK      = "ok"
	StatusWarning = "warning"
	StatusProblem = "problem"
	StatusSkipped = "skipped"
)

// Env is what a check reads from the machine. doctor and preflight.run build
// it from their process; tests give their own.
type Env struct {
	GOOS, GOARCH string
	Getenv       func(string) string
	// Home is ProdCaptain's folder: PRODCAPTAIN_HOME, else ~/.prodcaptain.
	Home string
	// Dir is the folder the command runs in; empty means the process's own.
	Dir string
	// Worktree is the run's checkout. When set, the profiles check reads
	// only the profile that names it; doctor leaves it empty and checks all.
	Worktree string
	// RunDir is the run's folder, and Issue the issue it delivers, for
	// preflight.run's run-only checks; doctor leaves both empty.
	RunDir, Issue string
	// Lent is the run whose worktree claim preflight.run's run works under, as
	// a milestone run's child does; "" when it holds its own.
	Lent string
	// SandboxSelfTest probes the check sandbox's boundaries; nil is
	// sandbox.SelfTest with /usr/bin/sandbox-exec.
	SandboxSelfTest func(context.Context) ([]sandbox.Boundary, error)
	// ClaudeReleases is Claude Code's release bucket, whose latest object the
	// newer-release check reads; "" is install.ClaudeReleases. HTTP gives
	// that read's transport; nil is http.DefaultTransport.
	ClaudeReleases string
	HTTP           *http.Client
	// Now is the time the newer-release check dates its findings by; nil is
	// time.Now.
	Now func() time.Time
	// Environ is the whole environment, whose API-billing variables the
	// api_keys and sign-in checks read; nil is os.Environ.
	Environ func() []string
	// Content is the shipped content whose skills the skills check reads;
	// nil is the binary's own.
	Content fs.FS
	// Roles are the roles a run start pins, which the models check reads in
	// place of the profiles and the settings; nil under doctor.
	Roles *RunRoles
}

// Problem is one thing wrong, with the one action that fixes it.
type Problem struct {
	Message string `json:"message"`
	Fix     string `json:"fix"`
	// Action is Fix as the arguments of the prodcaptain command it is, when
	// that command is one the extension runs as a button (ADR-006): Home
	// offers it, and every other fix is shown as its text.
	Action []string `json:"action,omitempty"`
	// Label is the words of Action's button, when a plain Fix it would not
	// say what it does.
	Label string `json:"label,omitempty"`
	// Approve is the contract document whose approval at its current
	// revision fixes the problem (J11.3), as contracts.approved finds it.
	Approve string `json:"approve,omitempty"`
	// Linked is, in its place, the document of the project that holds the
	// contracts whose approval there fixes the problem (#182).
	Linked string `json:"linked,omitempty"`
	// OtherRun is set when another run fixes the problem in this worktree, as
	// save-contracts saves a setup run's files: a run this problem blocks
	// releases its claim, or that run could never start (#242).
	OtherRun bool `json:"-"`
	// AddCheck marks the problem a required check added to the profile
	// fixes (J1.4, #198), as checks.required finds it.
	AddCheck bool `json:"add_check,omitempty"`
	// Recover marks the problem Recover the worktree fixes (J5.10, #319):
	// a worktree that isn't clean, as worktree.clean finds it.
	Recover bool `json:"recover,omitempty"`
}

// commandProblem is a problem whose fix is the prodcaptain command args, which
// the extension runs: its Fix and its Action are the same command.
func commandProblem(message string, args ...string) Problem {
	return Problem{Message: message, Fix: "prodcaptain " + strings.Join(args, " "), Action: args}
}

// Result is one check's result.
type Result struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Summary  string    `json:"summary"`
	Problems []Problem `json:"problems"`
	Detail   any       `json:"detail,omitempty"`
}

// Check is one registry entry. It is written once, and every caller runs this
// entry: doctor, preflight.run and run start.
type Check struct {
	ID string
	// RunOnly marks a check that only a run needs, such as a clean worktree:
	// preflight.run runs it when asked, and doctor never does.
	RunOnly bool
	// PrerequisiteOnly marks a check that only a workflow's prerequisites
	// run, such as New project's: doctor never does, as its finding says
	// nothing about the machine or the project's health.
	PrerequisiteOnly bool
	// UsesHome marks a check that reads or writes under ProdCaptain's home.
	// When the home check finds a problem, doctor doesn't run it (P5).
	UsesHome bool
	// NotRun is the result doctor gives a UsesHome check it doesn't run,
	// given the home check's problem; nil is StatusSkipped, naming it.
	NotRun func(why string) Result
	Run    func(ctx context.Context, e Env) Result
}

// Registry is an ordered set of checks with unique IDs.
type Registry struct {
	checks []Check
}

// Add appends a check. It panics on an empty or repeated ID or a nil
// function: each is a programming error found at start.
func (r *Registry) Add(c Check) {
	if c.ID == "" || c.Run == nil {
		panic(fmt.Sprintf("doctor: check %q needs an ID and a function", c.ID))
	}
	if _, ok := r.Lookup(c.ID); ok {
		panic(fmt.Sprintf("doctor: check %q registered twice", c.ID))
	}
	r.checks = append(r.checks, c)
}

// Lookup returns the check with the given ID.
func (r *Registry) Lookup(id string) (Check, bool) {
	for _, c := range r.checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

// IDs lists the registered check IDs, in order. Without withRunOnly, it
// lists the checks doctor runs: neither run-only nor prerequisite-only ones.
func (r *Registry) IDs(withRunOnly bool) []string {
	var ids []string
	for _, c := range r.checks {
		if withRunOnly || (!c.RunOnly && !c.PrerequisiteOnly) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// Run runs the checks with the given IDs, in the order given. An unknown ID
// is an error, and nothing runs.
func (r *Registry) Run(ctx context.Context, e Env, ids []string) ([]Result, error) {
	checks := make([]Check, 0, len(ids))
	for _, id := range ids {
		c, ok := r.Lookup(id)
		if !ok {
			return nil, fmt.Errorf("there is no check %q; the checks are %s", id, strings.Join(r.IDs(true), ", "))
		}
		checks = append(checks, c)
	}
	results := make([]Result, 0, len(checks))
	for _, c := range checks {
		results = append(results, finish(c, c.Run(ctx, e)))
	}
	return results, nil
}

// finish gives res its check's ID and a non-nil problem list.
func finish(c Check, res Result) Result {
	res.ID = c.ID
	if res.Problems == nil {
		res.Problems = []Problem{}
	}
	return res
}

// Report is what doctor found.
type Report struct {
	Checks   []Result `json:"checks"`
	Problems int      `json:"problems"`
	Warnings int      `json:"warnings"`
	// Approve are the contract documents whose approval fixes a problem,
	// each once: a blocked run's park carries them, apart from the other
	// problems (J11.3).
	Approve []string `json:"approve,omitempty"`
	// Linked are, in their place, those of the project that holds the
	// contracts, which a run of that project approves (#182).
	Linked []string `json:"linked,omitempty"`
	// AddCheck tells that a required check added to the profile fixes a
	// problem: a blocked run's park carries it, apart from the other
	// problems, and its action is Add a check (J1.4, #198).
	AddCheck bool `json:"add_check,omitempty"`
	// Recover tells that Recover the worktree fixes a problem: a blocked
	// run's park carries it (runs.Blocker), and the run offers the action
	// (J5.10, #319).
	Recover bool `json:"recover,omitempty"`
	// Setup tells that a problem is the environment's, such as a missing
	// tool, not the project's: a blocked run's park carries it, and its
	// action is Fix setup (#357).
	Setup bool `json:"setup,omitempty"`
}

// setupProblem tells whether a check's problem is the environment's: a tool
// or the platform, which only the operator can provide.
func setupProblem(id string) bool {
	return id == "platform" || strings.HasPrefix(id, "tool.")
}

// Prerequisites runs a workflow's prerequisites at run start, before the run
// has a folder. An ID CheckPrerequisites refuses is an error, and nothing runs.
func (r *Registry) Prerequisites(ctx context.Context, e Env, ids []string) (Report, error) {
	if err := r.CheckPrerequisites(ids); err != nil {
		return Report{}, err
	}
	results, err := r.Run(ctx, e, ids)
	if err != nil {
		return Report{}, err
	}
	return newReport(results), nil
}

// CheckPrerequisites refuses a workflow prerequisite that is not a check of
// the registry, or is one only a run can run, naming the ID.
func (r *Registry) CheckPrerequisites(ids []string) error {
	for _, id := range ids {
		c, ok := r.Lookup(id)
		switch {
		case !ok:
			var can []string
			for _, c := range r.checks {
				if !c.RunOnly {
					can = append(can, c.ID)
				}
			}
			return fmt.Errorf("prerequisites: there is no check %q; a prerequisite is one of %s", id, strings.Join(can, ", "))
		case c.RunOnly:
			return fmt.Errorf("prerequisites: only a run can run the check %q: list it in the workflow's %s step instead", id, PreflightName)
		}
	}
	return nil
}

// Doctor runs every check that is not run-only. When the home check finds a
// problem, a check that reads or writes under ProdCaptain's home doesn't run
// (P5): it is reported as not run, with that problem as the reason. Every
// other check still runs, so doctor lists every problem it can (J1.2).
func (r *Registry) Doctor(ctx context.Context, e Env) Report {
	var home *Result
	if c, ok := r.Lookup(HomeCheck); ok {
		res := finish(c, c.Run(ctx, e))
		home = &res
	}
	var results []Result
	for _, c := range r.checks {
		switch {
		case c.RunOnly || c.PrerequisiteOnly:
		case c.ID == HomeCheck:
			results = append(results, *home)
		case c.UsesHome && home != nil && home.Status == StatusProblem:
			results = append(results, finish(c, notRun(c, home.Summary)))
		default:
			results = append(results, finish(c, c.Run(ctx, e)))
		}
	}
	return newReport(results)
}

// notRun is the result of a UsesHome check doctor doesn't run, because of
// the home check's problem, why.
func notRun(c Check, why string) Result {
	if c.NotRun != nil {
		return c.NotRun(why)
	}
	return Result{Status: StatusSkipped, Summary: "not run, as it reads or writes under ProdCaptain's home, until the home check's problem is fixed: " + why}
}

func newReport(results []Result) Report {
	rep := Report{Checks: results}
	for _, res := range results {
		switch res.Status {
		case StatusProblem:
			rep.Problems += len(res.Problems)
			rep.Setup = rep.Setup || setupProblem(res.ID)
			for _, p := range res.Problems {
				if p.Approve != "" && !slices.Contains(rep.Approve, p.Approve) {
					rep.Approve = append(rep.Approve, p.Approve)
				}
				if p.Linked != "" && !slices.Contains(rep.Linked, p.Linked) {
					rep.Linked = append(rep.Linked, p.Linked)
				}
				rep.AddCheck = rep.AddCheck || p.AddCheck
				rep.Recover = rep.Recover || p.Recover
			}
		case StatusWarning:
			rep.Warnings += len(res.Problems)
		}
	}
	return rep
}

// Default is the registry doctor and preflight.run share.
var Default = newDefault()

func newDefault() *Registry {
	r := &Registry{}
	r.Add(Check{ID: "platform", Run: checkPlatform})
	r.Add(Check{ID: HomeCheck, Run: checkHome})
	for _, t := range tools {
		// An agent CLI's check looks for ProdCaptain's copy under its home.
		r.Add(Check{ID: "tool." + t.name, UsesHome: t.pin != "", Run: t.check})
	}
	r.Add(Check{ID: UnusedCLIsCheck, UsesHome: true, Run: checkUnusedCLIs})
	r.Add(Check{ID: GHAuthCheck, Run: ghScope("repo", "every GitHub read and write")})
	r.Add(Check{ID: GHProjectCheck, Run: ghScope("project", "placing issues on a GitHub Project")})
	r.Add(Check{ID: APIKeysCheck, Run: checkAPIKeys})
	r.Add(Check{ID: SkillsCheck, Run: checkSkills})
	r.Add(Check{ID: "profiles", UsesHome: true, Run: checkProfiles})
	r.Add(Check{ID: ProfileDocsCheck, UsesHome: true, Run: checkProfileDocs})
	r.Add(Check{ID: "leak_check", UsesHome: true, Run: checkLeak})
	r.Add(Check{ID: SandboxCheck, Run: checkSandbox})
	r.Add(Check{ID: RuntimeCheck, UsesHome: true, Run: checkRuntime})
	r.Add(Check{ID: DevicesCheck, UsesHome: true, Run: checkDevices})
	r.Add(Check{ID: LocalCICheck, UsesHome: true, Run: checkLocalCI})
	r.Add(Check{ID: NewerReleaseCheck, UsesHome: true, NotRun: newerReleaseNotRun, Run: checkNewerRelease})
	r.Add(Check{ID: AccountsCheck, UsesHome: true, Run: checkAccounts})
	r.Add(Check{ID: SignInCheck, UsesHome: true, Run: checkSignIns})
	r.Add(Check{ID: ModelsCheck, UsesHome: true, Run: checkModels})
	r.Add(Check{ID: NewProjectCheck, UsesHome: true, PrerequisiteOnly: true, Run: checkNewProject})
	r.Add(Check{ID: "worktree.clean", RunOnly: true, Run: checkCleanWorktree})
	r.Add(Check{ID: RequiredChecksCheck, RunOnly: true, Run: checkRequiredChecks})
	r.Add(Check{ID: ContractsCheck, RunOnly: true, Run: checkContracts})
	return r
}
