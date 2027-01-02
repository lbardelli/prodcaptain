package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/devices/devicestest"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/lima/limatest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The stub's guest tries no port, and a check's own sandbox may refuse to
// open one: the probe's port is a stand-in.
func init() { lima.UseProbeListener(limatest.NoPort) }

// TestChildrenUseTheVMAndDevicesTheRoundStarted (#82): the round's checks
// start the project's VM, boot its simulator and start an emulator for the
// milestone run; each child it then delivers starts and uses them as its
// own, the second as the first, as the milestone run stops what it started
// before it drives a child. A VM the milestone run didn't start is still
// refused to a child, and left running.
func TestChildrenUseTheVMAndDevicesTheRoundStarted(t *testing.T) {
	f := newFixture(t, "", nil)
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main:refs/heads/"+rcStage6)
	f.gh.On(t, "api --include repos/o/r/issues/", ok(`{"state": "open"}`))
	ctx := context.Background()

	vmStub := limatest.New(t, lima.InstanceName("demo"))
	vars := map[string]string{lima.EnvLimactl: vmStub.Path, "PATH": os.Getenv("PATH"), "HOME": f.home}
	vm, err := lima.New(f.home, "demo", func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	rt := profile.Runtime{Kind: profile.RuntimeLima}
	devStub := devicestest.New(t)
	tools := devices.Find(func(k string) string { return devStub.Env()[k] })
	cfg := profile.Devices{IOS: &profile.IOSDevice{DeviceType: "com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation", Runtime: devicestest.Runtime}}
	// use is what a check of the run in dir does: it starts the VM and
	// boots the simulator, or uses them as the run's own.
	use := func(dir string) error {
		if err := lima.Open(dir, f.worktree, f.home, vm, rt).Ensure(ctx, io.Discard); err != nil {
			return err
		}
		_, err := devices.Open(dir, f.worktree, "shop", cfg, tools).Ensure(ctx, profile.PlatformIOS, io.Discard)
		return err
	}

	// The round's checks, in the milestone run: the VM and the simulator,
	// and an emulator that runs for it.
	if err := use(f.dir); err != nil {
		t.Fatalf("the round's checks: %v", err)
	}
	pid := devStub.StartEmulator(t, 5554)
	identity, err := interactive.ReadProcessIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}
	rec, _, err := devices.ReadRecord(f.dir)
	if err != nil || rec.IOS == nil {
		t.Fatalf("the milestone run's devices.json = %+v, %v; want its simulator", rec, err)
	}
	rec.Android = &devices.AndroidRecord{Emulator: tools.Emulator, ADB: tools.ADB, AVD: "Pixel_8_API_35", Serial: "emulator-5554", Port: 5554, PID: pid, Identity: identity}
	data, _ := json.Marshal(rec)
	write(t, filepath.Join(f.dir, devices.RecordFile), string(data))

	// Each child's checks use the VM and the simulator; its driver stops
	// them when it exits.
	var used []string
	f.children.drive = func(_ context.Context, dir string, _ int) runs.Info {
		if _, err := os.Stat(filepath.Join(devStub.Dir, "running")); err == nil {
			t.Errorf("the milestone run's emulator still runs as %s starts", filepath.Base(dir))
		}
		err := use(dir)
		err = errors.Join(err, lima.Cleanup(ctx, dir, io.Discard), devices.Cleanup(ctx, dir, io.Discard))
		if err != nil {
			return runs.Info{Status: runs.Failed, Reason: err.Error()}
		}
		used = append(used, filepath.Base(dir))
		return runs.Info{Status: runs.Completed}
	}
	call := func(issue int) (steps.Result, Item) {
		t.Helper()
		res, err := f.call(t, ctx, DeliverName, map[string]string{"issue": fmt.Sprint(issue)})
		if err != nil {
			t.Fatal(err)
		}
		led := f.ledger(t)
		return res, led.Items[len(led.Items)-1]
	}
	deliverIssue := func(issue int) (steps.Result, Item) {
		t.Helper()
		led := f.ledger(t)
		led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
		led.Items = append(led.Items, Item{Issue: issue, Title: fmt.Sprintf("Issue %d", issue), State: StateDelivering})
		f.setLedger(t, led)
		return call(issue)
	}

	// A VM that can't be stopped fails the step before the child runs, with
	// the record kept; once limactl works, the resume it names stops it and
	// goes on with the child.
	if err := os.Chmod(vmStub.Path, 0o600); err != nil {
		t.Fatal(err)
	}
	res, _ := deliverIssue(1)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "could not be stopped before the run child-1, which delivers #1") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain resume m-1`") {
		t.Fatalf("#1 with a VM that can't be stopped = %+v; want failed, naming the resume", res.Outcome)
	}
	if n := f.children.count(); n != 0 {
		t.Errorf("the child was driven %d times; want none while the milestone run's VM runs", n)
	}
	if _, found, err := lima.ReadRecord(f.dir); !found || err != nil {
		t.Errorf("the milestone run's runtime.json: %t, %v; want it kept, so the resume stops the VM", found, err)
	}
	if err := os.Chmod(vmStub.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if res, it := call(1); res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#1 resumed = %+v, %s (%s); want ok and ready", res.Outcome, it.State, it.Reason)
	}
	if res, it := deliverIssue(2); res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#2 = %+v, %s (%s); want ok and ready", res.Outcome, it.State, it.Reason)
	}
	if want := "child-1 child-2"; strings.Join(used, " ") != want {
		t.Errorf("the children that used the VM and the simulator = %q, want %q", used, want)
	}
	for _, c := range []string{"adb -s emulator-5554 emu kill", "xcrun simctl shutdown NEW-UDID"} {
		if !devStub.Called(t, c) {
			t.Errorf("no call %q; calls:\n%s", c, strings.Join(devStub.Calls(t), "\n"))
		}
	}
	for _, name := range []string{lima.RecordFile, devices.RecordFile} {
		if _, err := os.Stat(filepath.Join(f.dir, name)); !os.IsNotExist(err) {
			t.Errorf("the milestone run's %s: %v; want it gone, with what it recorded stopped", name, err)
		}
	}
	if got := vmStub.State(t); got != lima.StatusStopped {
		t.Errorf("the VM is %q after the children; want it stopped", got)
	}

	// The operator starts the VM: the milestone run didn't, so the next
	// child is refused it, and it keeps running.
	vmStub.SetState(t, lima.StatusRunning)
	res, it := deliverIssue(3)
	if res.Outcome.Status != steps.StatusOK || it.State != StateSetAside || !strings.Contains(it.Reason, "this run didn't start it") {
		t.Errorf("#3 with the operator's VM = %+v, %s (%s); want it set aside, refused the VM", res.Outcome, it.State, it.Reason)
	}
	if got := vmStub.State(t); got != lima.StatusRunning {
		t.Errorf("the operator's VM is %q; want it left running", got)
	}
}
