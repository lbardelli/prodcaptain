package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// PreflightName is the built-in that checks a run's prerequisites.
const PreflightName = "preflight.run"

// The run classes preflight.run knows. An edit run also needs a clean
// worktree, and a check sandbox whose boundaries hold.
const (
	ClassEdit     = "edit"
	ClassReadOnly = "read-only"
)

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(PreflightName, Default.Preflight(processEnv))
	})
}

// processEnv is the driver's own machine, for preflight.run. A detached
// driver gets PRODCAPTAIN_HOME made absolute by the command that started it, as
// it runs in the run folder.
func processEnv() (Env, error) {
	e, err := envFrom(os.Getenv)
	e.SandboxSelfTest = processSelfTest
	return e, err
}

// processSelfTest is processEnv's sandbox self-test; nil is the real one.
var processSelfTest func(context.Context) ([]sandbox.Boundary, error)

// UseSandboxSelfTest makes preflight.run probe the check sandbox with fn, in
// this process. Only a test binary that acts as prodcaptain calls it, before it
// starts, where the real seatbelt can't nest; no input at run time can.
func UseSandboxSelfTest(fn func(context.Context) ([]sandbox.Boundary, error)) {
	processSelfTest = fn
}

// envFrom is the machine getenv describes. Its home is PRODCAPTAIN_HOME, else
// ~/.prodcaptain; with neither PRODCAPTAIN_HOME nor HOME set there is none, and
// no check runs.
func envFrom(getenv func(string) string) (Env, error) {
	home := getenv("PRODCAPTAIN_HOME")
	if home == "" {
		h := getenv("HOME")
		if h == "" {
			return Env{}, errors.New("neither PRODCAPTAIN_HOME nor HOME is set, so preflight.run has no ProdCaptain home: set HOME, or PRODCAPTAIN_HOME to ProdCaptain's folder")
		}
		home = filepath.Join(h, ".prodcaptain")
	}
	return Env{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Getenv: getenv, Home: home}, nil
}

// roleTools are the tool checks of the CLIs the run in runDir pinned the
// listed roles to.
func roleTools(runDir, roles string) ([]string, error) {
	var ids []string
	for _, role := range strings.Split(roles, ",") {
		if role = strings.TrimSpace(role); role == "" {
			continue
		}
		pins, err := profile.ReadPins(runDir)
		if err != nil {
			return nil, fmt.Errorf("read the run's pins: %w", err)
		}
		pin, ok := pins.Effective().Roles[role]
		if !ok {
			return nil, fmt.Errorf("with.roles: the run pinned no role %q", role)
		}
		ids = append(ids, "tool."+pin.Provider)
	}
	return ids, nil
}

// Preflight is the preflight.run built-in on this registry. Its inputs:
//
//   - checks: the IDs of the registry's checks the run needs, separated by
//     commas;
//   - class: edit or read-only. An edit run adds worktree.clean and the
//     sandbox self-test;
//   - roles (optional): the roles the run starts agents for, separated by
//     commas. Each adds the tool check of the CLI the run pinned it to;
//   - issue (optional): the issue the run delivers, which the
//     contracts.approved check reads.
//
// A problem parks the run as blocked, naming each problem and its fix, so a
// resume checks again. A warning refuses nothing.
//
// An edit run works under its worktree's claim. When another run fixes the
// problem in that worktree (Problem.OtherRun), the blocked run, which has
// edited nothing yet, releases the claim so that run can take it (#242). So
// an edit run's preflight takes the claim first, each time it runs: one
// another run holds by then blocks it, naming that run.
func (r *Registry) Preflight(env func() (Env, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		lent := ""
		var ids []string
		add := func(id string) {
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		for _, id := range strings.Split(in.With["checks"], ",") {
			add(strings.TrimSpace(id))
		}
		tools, err := roleTools(in.RunDir, in.With["roles"])
		if err != nil {
			return steps.Result{}, err
		}
		for _, id := range tools {
			add(id)
		}
		switch in.With["class"] {
		case ClassEdit:
			if res, err := claim.TakeFor(ctx, in); err != nil || res.Outcome.Status != steps.StatusOK {
				return res, err
			}
			if lent, err = claim.LentBy(in); err != nil {
				return steps.Result{}, err
			}
			// Before worktree.clean, whose fix may be to start save-contracts,
			// which needs the sandbox too.
			add(SandboxCheck)
			// Lima and the test devices are not checked here: a missing or
			// unavailable runtime, device or tool affects only the checks
			// that need it, which don't run and are reported as not run. The
			// run implements the change and runs every check that can run.
			// doctor still reports them.
			// In Local CI, the repository set up to honour it (J3.1, #325).
			add(LocalCICheck)
			add("worktree.clean")
		case ClassReadOnly:
		default:
			return steps.Result{}, fmt.Errorf("with.class must be %s or %s, not %q", ClassEdit, ClassReadOnly, in.With["class"])
		}
		e, err := env()
		if err != nil {
			return steps.Result{}, err
		}
		e.Dir, e.Worktree, e.RunDir, e.Issue = in.WorkingDir, in.ProjectRoot, in.RunDir, in.With["issue"]
		e.Lent = lent
		results, err := r.Run(ctx, e, ids)
		if err != nil {
			return steps.Result{}, err
		}
		// The save another run is to do needs gh, which this run may not: its
		// fix comes before the step that starts the save.
		if in.With["class"] == ClassEdit && fixedByOther(results) && !slices.Contains(ids, GHAuthCheck) {
			gh, err := r.Run(ctx, e, []string{GHAuthCheck})
			if err != nil {
				return steps.Result{}, err
			}
			results = append(gh, results...)
		}
		rep := newReport(results)
		res := steps.Result{
			Output:   rep,
			Captures: map[string]string{"problems": strconv.Itoa(rep.Problems), "warnings": strconv.Itoa(rep.Warnings)},
			Outcome:  steps.OK(),
		}
		if rep.Problems > 0 {
			// Each fix once: every contract an approval fixes has the same
			// one, which approves them all and continues the run (J11.3).
			var reasons, fixes []string
			for _, c := range results {
				if c.Status == StatusProblem {
					for _, p := range c.Problems {
						reasons = append(reasons, c.ID+": "+p.Message)
						if !slices.Contains(fixes, p.Fix) {
							fixes = append(fixes, p.Fix)
						}
					}
				}
			}
			res.Outcome = steps.Blocked(strings.Join(reasons, "; "), strings.Join(fixes, "; "))
			if fixedByOther(results) && in.With["class"] == ClassEdit {
				if _, err := claim.ReleaseFor(in); err != nil {
					return steps.Result{}, err
				}
			}
		}
		return res, nil
	}
}

// fixedByOther reports whether another run fixes one of the problems found.
func fixedByOther(results []Result) bool {
	return slices.ContainsFunc(results, func(c Result) bool {
		return slices.ContainsFunc(c.Problems, func(p Problem) bool { return p.OtherRun })
	})
}
