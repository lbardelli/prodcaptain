package checks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// setPermission gives or takes back the permission id of the fixture's
// project, as `prodcaptain setup --allow` and `--deny` do.
func (f fixture) setPermission(t *testing.T, id string, allowed bool) {
	t.Helper()
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := profile.SetPermission(f.home, p, id, allowed); err != nil {
		t.Fatal(err)
	}
}

// J1.8: a project set up before its permissions gains none by itself, and
// a run uses nothing the profile doesn't allow. A required check that runs
// in the project's VM without runtime, or on the iOS Simulator without
// ios.simulator, is not run: the VM is never started, the delivery is
// pending, and its one outstanding requirement is answered with `prodcaptain
// setup --allow=<permission>`. A diagnosis says the same, and a device
// operation is refused. Once the permission is given, the same step runs the
// check.
func TestChecksNeedTheirPermissions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, permission, check string
		profile                 func(fixture, *testing.T)
	}{
		{"runtime", profile.UseRuntime, "sql", func(f fixture, t *testing.T) {
			f.runtimeProfile(t, "true")
			writeFile(t, filepath.Join(f.in.ProjectRoot, ".gitignore"), "resets.log\n.prodcaptain/\n")
		}},
		{"simulator", "ios.simulator", "ios-smoke", func(f fixture, t *testing.T) { f.mobileProfile(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			tc.profile(f, t)
			f.setPermission(t, tc.permission, false)
			vm := f.withLimactl(t)
			f.r.Exe = stub(t, passthrough)
			ctx := context.Background()
			answer := "`prodcaptain setup --allow=" + tc.permission + "`"

			res, err := f.r.Run(ctx, f.in)
			if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the delivery is pending") ||
				!strings.Contains(res.Outcome.Next, answer) {
				t.Fatalf("a required check without %s: %+v, %v; want blocked, the delivery pending, answered with %s", tc.permission, res.Outcome, err, answer)
			}
			if calls := vm.Calls(t); len(calls) != 0 {
				t.Errorf("limactl ran %q without %s; want the VM never used", calls, tc.permission)
			}
			reqs, err := ReadRequirements(f.home, "demo")
			if err != nil || len(reqs) != 1 || reqs[0].Check != tc.check || AllowAsked(reqs[0].Text) != tc.permission ||
				len(reqs[0].Deliveries) != 1 || reqs[0].Deliveries[0].Run != f.in.RunID() {
				t.Fatalf("the outstanding requirements %+v, %v; want one for %s, answered with %s, naming this run", reqs, err, tc.check, answer)
			}

			p, err := profile.Load(f.home, "demo")
			if err != nil {
				t.Fatal(err)
			}
			d, err := f.r.Diagnose(ctx, DiagnoseOptions{Home: f.home, Profile: p, Worktree: f.in.ProjectRoot})
			if err != nil || len(d.Checks) != 1 || d.Checks[0].State != StateOperator || AllowAsked(d.Checks[0].Next) != tc.permission {
				t.Fatalf("the diagnosis without %s: %+v, %v; want the check the operator's, answered with %s", tc.permission, d.Checks, err, answer)
			}
			if calls := vm.Calls(t); len(calls) != 0 {
				t.Errorf("the diagnosis ran limactl %q without %s; want the VM never used", calls, tc.permission)
			}

			if tc.name == "simulator" {
				s := f.startService(t)
				access, err := s.Access(ctx, "implement", "claude")
				if err != nil {
					t.Fatal(err)
				}
				defer access.End()
				if _, err := Ask(ctx, envOf(access.Env), KindDevice, "ios", []string{"info"}, os.Stderr); err == nil || !strings.Contains(err.Error(), answer) {
					t.Errorf("a device operation without ios.simulator: %v; want it refused, answered with %s", err, answer)
				}
				return
			}
			f.setPermission(t, tc.permission, true)
			res, err = f.r.Run(ctx, f.in)
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
				t.Fatalf("the step once %s is allowed: %+v, %v; want the check run and passed", tc.permission, res, err)
			}
			if reqs, _ = ReadRequirements(f.home, "demo"); len(reqs) != 0 {
				t.Errorf("the requirements once the delivery continued %+v; want none", reqs)
			}
		})
	}
}

// A required check that can't run leaves a pending delivery (#332, J3.5,
// J5.11): the patch is saved and the worktree is clean, so the project's next
// run isn't stopped, one outstanding requirement names the run, and, once the
// requirement is met, the same step restores the patch and runs the check.
func TestRequiredCheckThatCannotRunLeavesAPendingDelivery(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.mobileProfile(t)
	f.withLimactl(t)
	f.withSSH(t)
	f.r.Exe = stub(t, passthrough)
	ctx := context.Background()
	writeFile(t, filepath.Join(f.in.ProjectRoot, "feature.txt"), "the patch\n")

	res, err := f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the delivery is pending") {
		t.Fatalf("a required check that can't run: %+v, %v; want blocked with the delivery pending", res.Outcome, err)
	}
	status, err := exec.Command("git", "-C", f.in.ProjectRoot, "status", "--porcelain").Output()
	if err != nil || strings.TrimSpace(string(status)) != "" {
		t.Errorf("the worktree after the park holds %q (%v); want it clean, for the project's next run", status, err)
	}
	if _, err := os.Stat(filepath.Join(f.in.RunDir, pendingDir, pendingPatch)); err != nil {
		t.Errorf("the patch is not saved: %v", err)
	}
	reqs, err := ReadRequirements(f.home, "demo")
	if err != nil || len(reqs) != 1 || reqs[0].Check != "ios-smoke" || len(reqs[0].Deliveries) != 1 || reqs[0].Deliveries[0].Run != f.in.RunID() {
		t.Fatalf("the outstanding requirements %+v, %v; want one for ios-smoke naming this run", reqs, err)
	}

	// The requirement is met: the service runs, and the same step goes on.
	s := f.startService(t)
	access, err := s.Access(ctx, "implement", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := Ask(ctx, envOf(access.Env), KindTask, "backend", nil, os.Stderr); err != nil || reply.Status != StatusPass {
		t.Fatalf("the backend task: %+v, %v", reply, err)
	}
	access.End()
	res, err = f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
		t.Fatalf("the step once the requirement is met: %+v, %v; want the check passed", res, err)
	}
	if got, err := os.ReadFile(filepath.Join(f.in.ProjectRoot, "feature.txt")); err != nil || string(got) != "the patch\n" {
		t.Errorf("the restored patch: %q, %v", got, err)
	}
	if reqs, _ = ReadRequirements(f.home, "demo"); len(reqs) != 0 {
		t.Errorf("the requirements once the delivery continued %+v; want none", reqs)
	}
}
