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

	"prodcaptain/internal/steps"
)

// PreflightName is the built-in that checks a run's prerequisites.
const PreflightName = "preflight.run"

// The run classes preflight.run knows. An edit run also needs a clean
// worktree.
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
func processEnv() (Env, error) { return envFrom(os.Getenv) }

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

// Preflight is the preflight.run built-in on this registry. Its inputs:
//
//   - checks: the IDs of the registry's checks the run needs, separated by
//     commas;
//   - class: edit or read-only. An edit run adds worktree.clean.
//
// A problem parks the run as blocked, naming each problem and its fix, so a
// resume checks again. A warning refuses nothing.
func (r *Registry) Preflight(env func() (Env, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		var ids []string
		for _, id := range strings.Split(in.With["checks"], ",") {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		switch in.With["class"] {
		case ClassEdit:
			if !slices.Contains(ids, "worktree.clean") {
				ids = append(ids, "worktree.clean")
			}
		case ClassReadOnly:
		default:
			return steps.Result{}, fmt.Errorf("with.class must be %s or %s, not %q", ClassEdit, ClassReadOnly, in.With["class"])
		}
		e, err := env()
		if err != nil {
			return steps.Result{}, err
		}
		e.Dir, e.Worktree = in.WorkingDir, in.ProjectRoot
		results, err := r.Run(ctx, e, ids)
		if err != nil {
			return steps.Result{}, err
		}
		rep := newReport(results)
		res := steps.Result{
			Output:   rep,
			Captures: map[string]string{"problems": strconv.Itoa(rep.Problems), "warnings": strconv.Itoa(rep.Warnings)},
			Outcome:  steps.OK(),
		}
		if rep.Problems > 0 {
			var reasons, fixes []string
			for _, c := range results {
				if c.Status == StatusProblem {
					for _, p := range c.Problems {
						reasons = append(reasons, c.ID+": "+p.Message)
						fixes = append(fixes, p.Fix)
					}
				}
			}
			res.Outcome = steps.Blocked(strings.Join(reasons, "; "), strings.Join(fixes, "; "))
		}
		return res, nil
	}
}
