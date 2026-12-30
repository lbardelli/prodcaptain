package checks

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// diagEnv is what a diagnosis needs to run a check in the environment a run
// uses (#356): the project's VM session and, for a device check, the check
// service that runs its device operations, both on the copy, with a scratch
// run folder of their own.
type diagEnv struct {
	tasks []profile.Task
	tr    taskRunner
	svc   *Service
}

func noCLI(string) string { return "" }

// openDiagEnv opens the environment for the selected checks that run in the
// VM or on a device; nil when none does. The returned func ends it.
func (r Runner) openDiagEnv(o DiagnoseOptions, dir string, list []profile.Check, selected func(profile.Check) bool) (*diagEnv, func(), error) {
	needs, devs := false, false
	for _, c := range list {
		if selected(c) && (c.Runtime || len(c.Devices) > 0) {
			needs = true
			devs = devs || len(c.Devices) > 0
		}
	}
	if !needs {
		return nil, func() {}, nil
	}
	rt, err := o.Profile.Runtime()
	if err != nil {
		return nil, nil, err
	}
	tasks, err := o.Profile.Tasks()
	if err != nil {
		return nil, nil, err
	}
	scratch, err := os.MkdirTemp("", "prodcaptain-"+o.Profile.ID+"-diagnose-run-")
	if err != nil {
		return nil, nil, err
	}
	if real, err := filepath.EvalSymlinks(scratch); err == nil {
		scratch = real
	}
	var vm *lima.Session
	e := &diagEnv{tasks: tasks}
	e.tr = taskRunner{r: r, home: o.Home, project: o.Profile, runDir: scratch, worktree: dir, vm: func() (*lima.Session, error) {
		if vm == nil {
			s, err := r.session(o.Home, o.Profile, rt, scratch, dir)
			if err != nil {
				return nil, err
			}
			vm = s
		}
		return vm, nil
	}}
	if devs {
		if e.svc, err = StartService(scratch, dir, r, io.Discard, noCLI); err != nil {
			_ = os.RemoveAll(scratch)
			return nil, nil, err
		}
	}
	return e, func() {
		if e.svc != nil {
			_ = e.svc.Close()
		}
		_ = os.RemoveAll(scratch)
	}, nil
}

// diagnoseInRunEnvironment diagnoses a check that runs in the project's VM
// or on a test device the way a run certifies it: its setup tasks, then the
// check, in that environment. A check the environment can't run is the
// operator's, with what the refusal says; ProdCaptain repairs nothing here.
func (r Runner) diagnoseInRunEnvironment(ctx context.Context, o DiagnoseOptions, dir string, env *diagEnv, c profile.Check, cd CheckDiagnosis) (CheckDiagnosis, error) {
	operator := func(reason, next string) (CheckDiagnosis, error) {
		cd.State, cd.Reason, cd.Next = StateOperator, reason, next
		return cd, nil
	}
	var spec sandbox.Spec
	if !c.Runtime {
		var err error
		spec, err = r.specFor(ctx, o.Home, o.Profile.ID, dir, c, false)
		if errors.Is(err, ErrSandboxUnavailable) {
			return operator("the check sandbox can't run here, so no check can", sandbox.UnavailableFix)
		}
		if err != nil {
			return cd, err
		}
		spec = applySaved(ctx, o.Home, o.Profile.ID, c, spec)
	}
	end := func() {}
	if len(c.Devices) > 0 {
		if env.svc == nil {
			return operator("the check service that runs a device check's operations could not start", "run `prodcaptain doctor`")
		}
		vars, stop, err := env.svc.checkGrant(c)
		if err != nil {
			return cd, err
		}
		end = stop
		spec.Sockets, spec.Env = slices.Clone(spec.Sockets), slices.Clone(spec.Env)
		mobileSpec(&spec, env.svc.socket, vars)
	}
	out, err := os.CreateTemp(filepath.Dir(dir), "diagnose-*.out")
	if err != nil {
		end()
		return cd, err
	}
	outPath := out.Name()
	_ = out.Close()
	defer func() { _ = os.Remove(outPath) }()
	got, err := r.certifyOne(ctx, env.tr, c, env.tasks, spec, outPath)
	end()
	if ctx.Err() != nil {
		return cd, ctx.Err()
	}
	if ref, ok := isRefusal(err); ok {
		return operator("it can't run in the environment a run uses: "+ref.Reason, ref.Next)
	}
	if err != nil {
		return operator("the check couldn't start: "+err.Error(), "run `prodcaptain doctor`")
	}
	switch {
	case got.status == StatusPass:
		cd.State, cd.Reason = StateReady, "it passes in the environment a run uses, on the code as it is"
	case got.class.Class == ClassSetup:
		return operator("it couldn't run properly because of its environment: "+got.class.Why, "ProdCaptain has no repair for it here: "+got.next)
	default:
		cd.State = StateCode
		cd.Reason = "it fails because of the project's code: " + got.class.Why
		cd.Next = "fix what the check reports; a run's repair turn does it"
	}
	return cd, nil
}
