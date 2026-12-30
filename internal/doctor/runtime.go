package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// RuntimeCheck is the check of each project's runtime (ADR-024): Lima, at
// least the minimum version pins.go names, and in doctor the runtime probe.
const RuntimeCheck = "runtime"

// projectProfiles are the profiles a project check looks at: in a run or a
// checkout, its profile; else every readable profile. stop, when not nil, is
// the check's result already.
func projectProfiles(e Env) ([]*profile.Profile, *Result) {
	var list []*profile.Profile
	if e.Worktree != "" {
		p, err := profile.ForWorktree(e.Home, e.Worktree)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &Result{Status: StatusSkipped, Summary: "no profile for this checkout"}
		}
		if err != nil {
			res := problem(StatusProblem, err.Error(), "correct or remove the profile the error names")
			return nil, &res
		}
		return append(list, p), nil
	}
	entries, err := os.ReadDir(filepath.Join(e.Home, "projects"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		res := problem(StatusProblem, err.Error(), "make "+filepath.Join(e.Home, "projects")+" readable")
		return nil, &res
	}
	for _, en := range entries {
		id, isProfile := strings.CutSuffix(en.Name(), ".json")
		if !isProfile || en.IsDir() {
			continue
		}
		// A profile that can't be read is the profiles check's to report.
		if p, err := profile.Load(e.Home, id); err == nil {
			list = append(list, p)
		}
	}
	return list, nil
}

// checkRuntime: a project with a runtime needs Lima at the minimum version
// (J1.2, J3.1), and ProdCaptain never installs it: the fix is brew install
// lima. doctor also runs the runtime probe for each one, which starts a
// stopped VM and stops it again; preflight.run leaves the probe to the run,
// which runs it before it first uses the VM. A project with no runtime
// starts no limactl.
func checkRuntime(ctx context.Context, e Env) Result {
	list, stop := projectProfiles(e)
	if stop != nil {
		return *stop
	}
	res := Result{Status: StatusOK, Problems: []Problem{}}
	var summaries []string
	for _, p := range list {
		rt, err := p.Runtime()
		if err != nil || rt == nil {
			continue
		}
		// The install advice is the problem's fix, said once: never also in
		// its message.
		vm, err := lima.New(e.Home, p.ID, e.Getenv)
		if err != nil {
			ref := lima.NotInstalled(err)
			res.Problems = append(res.Problems, Problem{Message: "project " + p.ID + ": " + ref.Reason, Fix: ref.Next})
			continue
		}
		version, err := vm.CheckVersion(ctx)
		if err != nil {
			ref := lima.NotInstalled(err)
			res.Problems = append(res.Problems, Problem{Message: "project " + p.ID + ": " + ref.Reason, Fix: ref.Next})
			continue
		}
		if e.RunDir != "" {
			summaries = append(summaries, p.ID+": Lima "+version)
			continue
		}
		state, err := lima.DoctorProbe(ctx, vm, *rt, p.Worktree, e.Getenv("HOME"), io.Discard)
		var ref *lima.Refusal
		switch {
		case errors.As(err, &ref):
			res.Problems = append(res.Problems, Problem{Message: "project " + p.ID + ": " + ref.Reason, Fix: ref.Next})
		case err != nil:
			res.Problems = append(res.Problems, Problem{Message: "project " + p.ID + ": the runtime probe: " + err.Error(), Fix: "run prodcaptain doctor again"})
		case state == lima.ProbeLater:
			summaries = append(summaries, p.ID+": Lima "+version+"; its VM is created, and probed, when a run first needs it")
		case state == lima.ProbeInUse:
			summaries = append(summaries, p.ID+": Lima "+version+"; a run uses its VM, which it probed when it started it")
		default:
			summaries = append(summaries, p.ID+": Lima "+version+"; the runtime probe passed")
		}
	}
	if len(res.Problems) > 0 {
		res.Status = StatusProblem
		res.Summary = fmt.Sprintf("%d runtime problems", len(res.Problems))
		return res
	}
	if len(summaries) == 0 {
		return Result{Status: StatusSkipped, Summary: "no project configures a runtime"}
	}
	res.Summary = strings.Join(summaries, "; ")
	return res
}
