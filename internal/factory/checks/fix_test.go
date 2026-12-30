package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

const tempRefusedCommand = "if [ -n \"$JAVA_TOOL_OPTIONS\" ]; then exit 0; fi; echo 'Could not create temporary directory /var/folders/x: Operation not permitted'; exit 1"

func demoOptions(t *testing.T, f fixture) DiagnoseOptions {
	t.Helper()
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	return DiagnoseOptions{Home: f.home, Profile: p, Worktree: f.in.ProjectRoot}
}

// J1.7, #356: --fix makes the repair its permissions allow and runs the
// affected check again, and reports a fix only for a check that could run;
// what only the operator can provide becomes one requirement and one
// question; a requirement whose check can run is met, with the deliveries
// that waited for it. Nothing is removed from the profile.
func TestFixRepairsAsksAndMeetsRequirements(t *testing.T) {
	t.Parallel()
	f := setup(t,
		check("temp", tempRefusedCommand, true, ""),
		check("tool", "echo 'sh: frobnicate: command not found'; exit 127", true, ""),
		check("broken", "echo 'assertion failed: want 1, got 2'; exit 1", false, ""),
	)
	f.r.Exe = stub(t, passthrough)
	since := time.Now().UTC()
	for _, id := range []string{"temp", "tool"} {
		if err := record(f.home, "demo", Requirement{Text: "Old sentence for " + id + ".", Check: id}, Delivery{Run: "run-" + id, Since: since}); err != nil {
			t.Fatal(err)
		}
	}
	profileBefore, err := os.ReadFile(demoOptions(t, f).Profile.Path)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := f.r.Fix(context.Background(), demoOptions(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Fixed) != 1 || rep.Fixed[0].ID != "temp" || rep.Fixed[0].Repair != "temp-folder" || rep.Fixed[0].State != StateReady {
		t.Errorf("fixed = %+v; want only temp, by temp-folder, now ready", rep.Fixed)
	}
	if saved := readSaved(f.home, "demo"); len(saved) != 1 || saved["temp-folder"].Run == "" {
		t.Errorf("saved repairs = %+v; want temp-folder, saved for the next run", saved)
	}
	states := map[string]string{}
	for _, c := range rep.Diagnosis.Checks {
		states[c.ID] = c.State
	}
	want := map[string]string{"temp": StateReady, "tool": StateOperator, "broken": StateCode}
	for id, s := range want {
		if states[id] != s {
			t.Errorf("state of %s = %q; want %q (all %v)", id, states[id], s, states)
		}
	}
	if len(rep.Questions) != 1 || !slices.Equal(rep.Questions[0].Checks, []string{"tool"}) || rep.Questions[0].Text == "" || rep.Questions[0].Answer == "" {
		t.Errorf("questions = %+v; want one for tool", rep.Questions)
	}
	if len(rep.Met) != 1 || rep.Met[0].Check != "temp" || len(rep.Met[0].Deliveries) != 1 || rep.Met[0].Deliveries[0].Run != "run-temp" {
		t.Errorf("met = %+v; want temp's requirement, with the delivery that waited", rep.Met)
	}
	reqs, err := ReadRequirements(f.home, "demo")
	if err != nil || len(reqs) != 1 || reqs[0].Check != "tool" || strings.HasPrefix(reqs[0].Text, "Old sentence") ||
		len(reqs[0].Deliveries) != 1 || reqs[0].Deliveries[0].Run != "run-tool" {
		t.Errorf("requirements = %+v, %v; want tool's alone, in its new sentence, still holding its delivery", reqs, err)
	}
	if last, err := ReadDiagnosis(f.home, "demo"); err != nil || last == nil || len(last.Checks) != 3 {
		t.Errorf("last diagnosis = %+v, %v; want the one the fix ended with", last, err)
	}
	if after, _ := os.ReadFile(demoOptions(t, f).Profile.Path); string(after) != string(profileBefore) {
		t.Error("the fix changed the profile; it may not remove a check, make it optional or widen a permission")
	}

	// A second fix has nothing left to repair, and keeps the one question.
	again, err := f.r.Fix(context.Background(), demoOptions(t, f))
	if err != nil || len(again.Questions) != 1 || len(again.Met) != 0 {
		t.Errorf("second fix = %+v, %v; want one question and no requirement met", again, err)
	}
}

// #356: a repair that made one check run stays saved when another check that
// uses it still can't run, whatever the order of the checks.
func TestFixKeepsARepairThatMadeAnyCheckRun(t *testing.T) {
	t.Parallel()
	f := setup(t,
		check("a-temp", tempRefusedCommand, true, ""),
		check("z-temp", "if [ -n \"$JAVA_TOOL_OPTIONS\" ]; then echo 'sh: frobnicate: command not found'; exit 127; fi; echo 'Could not create temporary directory /var/folders/x: Operation not permitted'; exit 1", true, ""),
	)
	f.r.Exe = stub(t, passthrough)
	rep, err := f.r.Fix(context.Background(), demoOptions(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Fixed) != 1 || rep.Fixed[0].ID != "a-temp" {
		t.Errorf("fixed = %+v; want only a-temp", rep.Fixed)
	}
	if saved := readSaved(f.home, "demo"); saved["temp-folder"].Run == "" {
		t.Errorf("saved repairs = %+v; want temp-folder kept, it made a-temp run", saved)
	}
}

// J1.7, #350: a Stop while the fix runs the repaired checks again leaves the
// project's saved repairs and last diagnosis exactly as they were before the
// fix: a repair the fix saved first is forgotten, and one a run had saved,
// which the fix overwrote, is put back.
func TestFixStoppedInItsSecondPassPutsTheRepairsBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		saved map[string]savedRepair
	}{
		{"none saved before", nil},
		{"saved by a run", map[string]savedRepair{
			"temp-folder":       {Versions: "older tools", Run: "run-7", At: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
			"stale-build-files": {Versions: "older tools", Run: "run-6", At: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, check("temp", tempRefusedCommand, true, ""), check("lint", "true", true, ""))
			f.r.Exe = stub(t, passthrough)
			if tc.saved != nil {
				if err := updateRepairs(f.home, "demo", func(m map[string]savedRepair) {
					for id, s := range tc.saved {
						m[id] = s
					}
				}); err != nil {
					t.Fatal(err)
				}
			}
			o := demoOptions(t, f)
			if _, err := f.r.Diagnose(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			repairsBefore := fmt.Sprintf("%+v", ReadRepairs(f.home, "demo"))
			diagBefore, err := ReadDiagnosis(f.home, "demo")
			if err != nil || diagBefore == nil {
				t.Fatalf("last diagnosis = %+v, %v", diagBefore, err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var saw []string
			o.Progress = func(check string, n, of int) {
				saw = append(saw, fmt.Sprintf("%s %d/%d", check, n, of))
				if check == "temp" && of == 1 {
					// The second pass: the repair is saved by now.
					if s := readSaved(f.home, "demo")["temp-folder"]; s.Run != "setup" {
						t.Errorf("temp-folder while the fix runs temp again = %+v; want the fix's", s)
					}
					cancel() // Stop
				}
			}
			if _, err := f.r.Fix(ctx, o); !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped fix = %v; want it to end as stopped", err)
			}
			if want := []string{"temp 1/2", "lint 2/2", "temp 1/1"}; !slices.Equal(saw, want) {
				t.Fatalf("checks begun = %q; want %q, the stop in the second pass", saw, want)
			}
			if after := fmt.Sprintf("%+v", ReadRepairs(f.home, "demo")); after != repairsBefore {
				t.Errorf("saved repairs after the stop = %s; want them as before the fix, %s", after, repairsBefore)
			}
			diagAfter, err := ReadDiagnosis(f.home, "demo")
			if err != nil || diagAfter == nil || !diagAfter.At.Equal(diagBefore.At) {
				t.Errorf("last diagnosis after the stop = %+v, %v; want the one before the fix, unchanged", diagAfter, err)
			}
		})
	}
}

// J1.7, #356: a fix waits while a run is in progress in the project, and
// goes on once the run's claim is gone.
func TestWaitIdleWaitsForTheRunInProgress(t *testing.T) {
	t.Parallel()
	f := setup(t)
	gitDir, err := claim.GitDir(f.in.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := RunInProgress(f.home, f.in.ProjectRoot); err != nil || run != "" {
		t.Fatalf("run in progress before any claim = %q, %v", run, err)
	}
	if err := claim.Take(gitDir, "run-5", claim.Self()); err != nil {
		t.Fatal(err)
	}
	var told []string
	err = WaitIdle(context.Background(), f.home, f.in.ProjectRoot, 10*time.Millisecond, 50*time.Millisecond, func(run string) { told = append(told, run) })
	if err == nil || !strings.Contains(err.Error(), "run-5") || !slices.Equal(told, []string{"run-5"}) {
		t.Errorf("wait with a run in progress = %v, told %v; want a refusal naming run-5, said once", err, told)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		_, _ = claim.Release(gitDir, "run-5")
	}()
	if err := WaitIdle(context.Background(), f.home, f.in.ProjectRoot, 10*time.Millisecond, 5*time.Second, nil); err != nil {
		t.Errorf("wait until the run finished = %v; want nil", err)
	}
}

// J1.7, #356: a proposed command is shown, and only the operator's
// confirmation changes the check; nothing else of the check changes, and a
// proposal for a command the check no longer has is dropped.
func TestConfirmProposalChangesOnlyTheCommand(t *testing.T) {
	t.Parallel()
	cmd := "echo build > /tmp/out; true"
	f := setup(t, check("build", cmd, true, `, "network": true`))
	if err := recordProposal(f.home, "demo", Proposal{Check: "build", Text: "Use $TMPDIR.", From: cmd, Command: "echo build > $TMPDIR/out; true"}); err != nil {
		t.Fatal(err)
	}
	p := demoOptions(t, f).Profile
	if _, err := ConfirmProposal(f.home, p, "other"); err != ErrNoCommandProposal {
		t.Errorf("confirming a check nothing proposed = %v; want ErrNoCommandProposal", err)
	}
	if _, err := ConfirmProposal(f.home, p, "build"); err != nil {
		t.Fatal(err)
	}
	got, _ := profile.Load(f.home, "demo")
	list, _ := got.Checks()
	if len(list) != 1 || list[0].Command != "echo build > $TMPDIR/out; true" || !list[0].Required || !list[0].Network || list[0].TimeoutS != 60 {
		t.Errorf("check after the confirmation = %+v; want the new command, every other value kept", list)
	}
	if props, _ := ReadProposals(f.home, "demo"); len(props) != 0 {
		t.Errorf("proposals after the confirmation = %+v; want none", props)
	}

	// A check that changed since is not changed again, and its proposal goes.
	if err := recordProposal(f.home, "demo", Proposal{Check: "build", Text: "Use $TMPDIR.", From: cmd, Command: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmProposal(f.home, got, "build"); err == nil {
		t.Error("a proposal made for another command was applied")
	}
	if props, _ := ReadProposals(f.home, "demo"); len(props) != 0 {
		t.Errorf("proposals after a stale confirmation = %+v; want it dropped", props)
	}
}

// ADR-024, ADR-025, #356: a diagnosis runs a VM check and a device check in
// the environment a run uses, never as "not started": a VM check runs in the
// project's VM, with its setup task, and a device check runs through the
// check service with the services its setup started. Both run on the copy.
func TestDiagnoseRunsVMAndDeviceChecksInTheRunEnvironment(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, f fixture) CheckDiagnosis {
		t.Helper()
		f.r.Exe = stub(t, passthrough)
		d, err := f.r.Diagnose(context.Background(), demoOptions(t, f))
		if err != nil || len(d.Checks) != 1 {
			t.Fatalf("diagnose: %+v, %v", d, err)
		}
		return d.Checks[0]
	}
	t.Run("vm", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.runtimeProfile(t, "true")
		vm := f.withLimactl(t)
		if c := check(t, f); c.State != StateReady || !strings.Contains(c.Reason, "environment a run uses") {
			t.Errorf("vm check = %+v; want it run in the VM, and ready", c)
		}
		// Left running, the VM would block the project's next run.
		if got := vm.State(t); got != lima.StatusStopped {
			t.Errorf("the VM is %q after the diagnosis; want it stopped", got)
		}
		// Nor may a copy left in the VM make its probe refuse the next one.
		if !slices.ContainsFunc(vm.Calls(t), func(c string) bool {
			return strings.Contains(c, "sudo find ") && strings.Contains(c, "-name prodcaptain-demo-diagnose-* ! -name prodcaptain-demo-diagnose-")
		}) {
			t.Errorf("calls = %q; want the copies of earlier diagnoses removed from the VM", vm.Calls(t))
		}
	})
	t.Run("device", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.mobileProfile(t)
		f.withLimactl(t)
		f.withSSH(t)
		if c := check(t, f); c.State != StateReady || !strings.Contains(c.Reason, "environment a run uses") {
			t.Errorf("device check = %+v; want it run through the check service, and ready", c)
		}
		if _, err := os.Stat(filepath.Join(f.in.ProjectRoot, ".artifacts", "env.txt")); err == nil {
			t.Error("the device check wrote in the worktree: it must run on the copy")
		}
	})
	// As a run settles it: a device check's network error is the operator's
	// only when the sandbox refused the check itself; quoted, it is the code's.
	for _, tc := range []struct{ name, command, state string }{
		{"device check refused the network", "echo 'dial tcp: lookup example.com: no such host'; exit 1", StateOperator},
		{"device check quoting a network error", "echo 'want error: no such host, got nil'; exit 1", StateCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.mobileProfile(t)
			path := filepath.Join(f.home, "projects", "demo.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			q, _ := json.Marshal(tc.command)
			writeFile(t, path, strings.Replace(string(data), `"mkdir -p .artifacts && env > .artifacts/env.txt"`, string(q), 1))
			f.withLimactl(t)
			f.withSSH(t)
			c := check(t, f)
			out := outputPath(f.home, "demo", c.ID)
			_, statErr := os.Stat(out)
			hint := strings.Contains(c.Next, NetworkHint)
			if c.State != tc.state || hint != (tc.state == StateOperator) || (statErr == nil) != (tc.state == StateCode) ||
				tc.state == StateCode && !strings.Contains(c.Next, out) {
				t.Errorf("check = %+v, output %v; want %s, with the network advice only when refused and the output kept only for code", c, statErr, tc.state)
			}
		})
	}
	// A setup task that fails with a setup-class error leaves the check to the
	// operator, with a next action naming the task and the check, never the
	// diagnosis's scratch output, which is gone once the diagnosis ends.
	t.Run("setup task refused a connection", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.mobileProfile(t)
		path := filepath.Join(f.home, "projects", "demo.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		task := `{"id": "backend", "command": "echo backend", "timeout_s": 60, "runtime": true, "service": true, "ports": [54321]}`
		failing := `{"id": "backend", "command": "echo 'Error: connect ECONNREFUSED 127.0.0.1:5432'; exit 1", "timeout_s": 60}`
		if !strings.Contains(string(data), task) {
			t.Fatalf("profile %s has no task %s to replace", data, task)
		}
		writeFile(t, path, strings.Replace(string(data), task, failing, 1))
		f.withLimactl(t)
		f.withSSH(t)
		c := check(t, f)
		if c.State != StateOperator || !strings.Contains(c.Next, "the setup task backend of check ios-smoke failed, so the check did not run") {
			t.Errorf("check = %+v; want the operator's, its next action naming the failed task and the check", c)
		}
		if strings.Contains(c.Next, "diagnose-") {
			t.Errorf("next action %q names the diagnosis's scratch output", c.Next)
		}
		for _, w := range strings.Fields(c.Next) {
			if p := strings.Trim(w, "`'\".,:;"); strings.HasPrefix(p, "/") {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("next action %q names %s, missing after the diagnosis: %v", c.Next, p, err)
				}
			}
		}
	})
	// A diagnosis has no run record: its service serves the profile diagnosed,
	// so a device check's operations reach the device code.
	t.Run("device operation", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.mobileProfile(t)
		o := demoOptions(t, f)
		list, err := o.Profile.Checks()
		if err != nil {
			t.Fatal(err)
		}
		env, end, err := f.r.openDiagEnv(o, f.in.ProjectRoot, list, func(profile.Check) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = end() }()
		vars, stop, err := env.svc.checkGrant(list[0])
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		if _, err := Ask(context.Background(), envOf(vars), KindDevice, "android", []string{"info"}, io.Discard); err == nil || !strings.Contains(err.Error(), "may use the ios device, not android") {
			t.Errorf("a device operation in a diagnosis: %v; want it judged by the check's own devices", err)
		}
	})
}
