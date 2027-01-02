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
	"time"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/devices/devicestest"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/runlock"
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

// runtimeWorld is a milestone run of the project demo whose limactl and
// device tools are the recording stubs, and whose children's drives are
// f.children.drive.
type runtimeWorld struct {
	f       *fixture
	vmStub  *limatest.Stub
	devStub *devicestest.Stub
	// limactl is the limactl the runs use: the stub, behind a wrapper
	// whose list hangs while a file slow is beside it, as a slow limactl
	// does.
	limactl string
	use     func(dir string) error
}

func newRuntimeWorld(t *testing.T) *runtimeWorld {
	t.Helper()
	f := newFixture(t, "", nil)
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main:refs/heads/"+rcStage6)
	f.gh.On(t, "api --include repos/o/r/issues/", ok(`{"state": "open"}`))
	w := &runtimeWorld{f: f, vmStub: limatest.New(t, lima.InstanceName("demo")), devStub: devicestest.New(t)}
	dir := t.TempDir()
	w.limactl = filepath.Join(dir, "limactl")
	write(t, w.limactl, "#!/bin/sh\nif [ \"$1\" = list ] && [ -e '"+dir+"/slow' ]; then : > '"+dir+"/listing'; exec sleep 30; fi\nexec '"+w.vmStub.Path+"' \"$@\"\n")
	if err := os.Chmod(w.limactl, 0o700); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{lima.EnvLimactl: w.limactl, "PATH": os.Getenv("PATH"), "HOME": f.home}
	vm, err := lima.New(f.home, "demo", func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	rt := profile.Runtime{Kind: profile.RuntimeLima}
	tools := devices.Find(func(k string) string { return w.devStub.Env()[k] })
	cfg := profile.Devices{IOS: &profile.IOSDevice{DeviceType: "com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation", Runtime: devicestest.Runtime}}
	// use is what a check of the run in dir does: it starts the VM and
	// boots the simulator, or uses them as the run's own.
	w.use = func(dir string) error {
		if err := lima.Open(dir, f.worktree, f.home, vm, rt).Ensure(context.Background(), io.Discard); err != nil {
			return err
		}
		_, err := devices.Open(dir, f.worktree, "shop", cfg, tools).Ensure(context.Background(), profile.PlatformIOS, io.Discard)
		return err
	}

	// The round's checks, in the milestone run: the VM and the simulator,
	// and an emulator that runs for it.
	if err := w.use(f.dir); err != nil {
		t.Fatalf("the round's checks: %v", err)
	}
	pid := w.devStub.StartEmulator(t, 5554)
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
	return w
}

// breakLimactl makes limactl fail to start, as a broken install does, or,
// at false, work again.
func (w *runtimeWorld) breakLimactl(t *testing.T, broken bool) {
	t.Helper()
	mode := os.FileMode(0o700)
	if broken {
		mode = 0o600
	}
	if err := os.Chmod(w.limactl, mode); err != nil {
		t.Fatal(err)
	}
}

// call runs milestone.deliver for issue, which the ledger holds, and
// returns its result and the issue's item.
func (w *runtimeWorld) call(t *testing.T, ctx context.Context, issue int) (steps.Result, Item, error) {
	t.Helper()
	res, err := w.f.call(t, ctx, DeliverName, map[string]string{"issue": fmt.Sprint(issue)})
	for _, it := range w.f.ledger(t).Items {
		if it.Issue == issue {
			return res, it, err
		}
	}
	t.Fatalf("the ledger has no #%d", issue)
	return res, Item{}, err
}

// deliver adds issue to the ledger, picked, and runs milestone.deliver for
// it.
func (w *runtimeWorld) deliver(t *testing.T, issue int) (steps.Result, Item) {
	t.Helper()
	led := w.f.ledger(t)
	led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
	led.Items = append(led.Items, Item{Issue: issue, Title: fmt.Sprintf("Issue %d", issue), State: StateDelivering})
	w.f.setLedger(t, led)
	res, it, err := w.call(t, context.Background(), issue)
	if err != nil {
		t.Fatal(err)
	}
	return res, it
}

// useAndExit is a child's drive: its checks use the VM and the simulator,
// and its driver stops them when it exits, as runs.Drive does, reporting
// only a warning when that fails. exitFails breaks limactl just before.
func (w *runtimeWorld) useAndExit(t *testing.T, used *[]string, exitFails func(dir string) bool) func(context.Context, string, int) runs.Info {
	return func(_ context.Context, dir string, _ int) runs.Info {
		if _, err := os.Stat(filepath.Join(w.devStub.Dir, "running")); err == nil {
			t.Errorf("the milestone run's emulator still runs as %s starts", filepath.Base(dir))
		}
		if err := w.use(dir); err != nil {
			return runs.Info{Status: runs.Failed, Reason: err.Error()}
		}
		*used = append(*used, filepath.Base(dir))
		if exitFails != nil && exitFails(dir) {
			w.breakLimactl(t, true)
		}
		_ = lima.Cleanup(context.Background(), dir, io.Discard)
		_ = devices.Cleanup(context.Background(), dir, io.Discard)
		return runs.Info{Status: runs.Completed}
	}
}

// TestChildrenUseTheVMAndDevicesTheRoundStarted (#82): the round's checks
// start the project's VM, boot its simulator and start an emulator for the
// milestone run; each child it then delivers starts and uses them as its
// own, the second as the first, as the milestone run stops what it started
// before it drives a child. A VM the milestone run didn't start is still
// refused to a child, and left running.
func TestChildrenUseTheVMAndDevicesTheRoundStarted(t *testing.T) {
	w := newRuntimeWorld(t)
	f := w.f
	var used []string
	f.children.drive = w.useAndExit(t, &used, nil)

	// A VM that can't be stopped fails the step before the child runs, with
	// the record kept; once limactl works, the resume it names stops it and
	// goes on with the child.
	w.breakLimactl(t, true)
	res, _ := w.deliver(t, 1)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "could not be stopped") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain resume m-1`") {
		t.Fatalf("#1 with a VM that can't be stopped = %+v; want failed, naming the resume", res.Outcome)
	}
	if n := f.children.count(); n != 0 {
		t.Errorf("the child was driven %d times; want none while the milestone run's VM runs", n)
	}
	if _, found, err := lima.ReadRecord(f.dir); !found || err != nil {
		t.Errorf("the milestone run's runtime.json: %t, %v; want it kept, so the resume stops the VM", found, err)
	}
	w.breakLimactl(t, false)
	if res, it, err := w.call(t, context.Background(), 1); err != nil || res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#1 resumed = %+v, %s (%s), %v; want ok and ready", res.Outcome, it.State, it.Reason, err)
	}
	if res, it := w.deliver(t, 2); res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#2 = %+v, %s (%s); want ok and ready", res.Outcome, it.State, it.Reason)
	}
	if want := "child-1 child-2"; strings.Join(used, " ") != want {
		t.Errorf("the children that used the VM and the simulator = %q, want %q", used, want)
	}
	for _, c := range []string{"adb -s emulator-5554 emu kill", "xcrun simctl shutdown NEW-UDID"} {
		if !w.devStub.Called(t, c) {
			t.Errorf("no call %q; calls:\n%s", c, strings.Join(w.devStub.Calls(t), "\n"))
		}
	}
	for _, name := range []string{lima.RecordFile, devices.RecordFile} {
		if _, err := os.Stat(filepath.Join(f.dir, name)); !os.IsNotExist(err) {
			t.Errorf("the milestone run's %s: %v; want it gone, with what it recorded stopped", name, err)
		}
	}
	if got := w.vmStub.State(t); got != lima.StatusStopped {
		t.Errorf("the VM is %q after the children; want it stopped", got)
	}

	// The operator starts the VM: the milestone run didn't, so the next
	// child is refused it, and it keeps running.
	w.vmStub.SetState(t, lima.StatusRunning)
	res, it := w.deliver(t, 3)
	if res.Outcome.Status != steps.StatusOK || it.State != StateSetAside || !strings.Contains(it.Reason, "this run didn't start it") {
		t.Errorf("#3 with the operator's VM = %+v, %s (%s); want it set aside, refused the VM", res.Outcome, it.State, it.Reason)
	}
	if got := w.vmStub.State(t); got != lima.StatusRunning {
		t.Errorf("the operator's VM is %q; want it left running", got)
	}
}

// TestChildCleanupFailureIsRetried (R1-2): a child whose driver couldn't
// stop its VM at exit keeps its records. The milestone run retries that
// cleanup before it records the child's outcome: while it fails, the step
// fails, the issue stays in delivery and no next child runs; once limactl
// works, the resume stops the VM, records the child's pull request, and the
// next child gets the VM.
func TestChildCleanupFailureIsRetried(t *testing.T) {
	w := newRuntimeWorld(t)
	f := w.f
	var used []string
	f.children.drive = w.useAndExit(t, &used, func(dir string) bool { return filepath.Base(dir) == "child-1" })

	res, it := w.deliver(t, 1)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "its run child-1, which delivers #1, started could not be stopped") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain resume m-1`") {
		t.Fatalf("#1 whose run left the VM running = %+v; want failed, naming the resume", res.Outcome)
	}
	if it.State != StateDelivering || it.PR != nil {
		t.Errorf("#1 = %s, pull request %v; want it still in delivery, its outcome not recorded yet", it.State, it.PR)
	}
	child := filepath.Join(runs.RunsDir(f.home), "demo", "child-1")
	if _, found, err := lima.ReadRecord(child); !found || err != nil {
		t.Errorf("child-1's runtime.json: %t, %v; want it kept, so the resume stops the VM", found, err)
	}
	if got := w.vmStub.State(t); got != lima.StatusRunning {
		t.Errorf("the VM is %q; want child-1's still running, as its cleanup failed", got)
	}

	w.breakLimactl(t, false)
	res, it, err := w.call(t, context.Background(), 1)
	if err != nil || res.Outcome.Status != steps.StatusOK || it.State != StateReady || it.PR == nil {
		t.Fatalf("#1 resumed = %+v, %s (%s), %v; want ok and ready with its pull request", res.Outcome, it.State, it.Reason, err)
	}
	if _, found, _ := lima.ReadRecord(child); found {
		t.Error("child-1's runtime.json is still there after the resume")
	}
	if got := w.vmStub.State(t); got != lima.StatusStopped {
		t.Errorf("the VM is %q after the resume; want it stopped", got)
	}
	if res, it := w.deliver(t, 2); res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#2 = %+v, %s (%s); want ok and ready: its run got the VM", res.Outcome, it.State, it.Reason)
	}
	if want := "child-1 child-2"; strings.Join(used, " ") != want {
		t.Errorf("the children that used the VM = %q, want %q", used, want)
	}
}

// TestStopDuringTheHandoff (R1-3): a Stop while the milestone run stops its
// VM before a child ends the step at once with the cancellation, whatever
// limactl still does, drives no child, and keeps the record, so the
// driver's exit cleanup stops the VM.
func TestStopDuringTheHandoff(t *testing.T) {
	w := newRuntimeWorld(t)
	f := w.f
	var used []string
	f.children.drive = w.useAndExit(t, &used, nil)
	slow := filepath.Join(filepath.Dir(w.limactl), "slow")
	write(t, slow, "")

	led := f.ledger(t)
	led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
	led.Items = append(led.Items, Item{Issue: 1, Title: "Issue 1", State: StateDelivering})
	f.setLedger(t, led)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Stop, once the handoff's limactl list hangs.
		listing := filepath.Join(filepath.Dir(w.limactl), "listing")
		for ctx.Err() == nil {
			if _, err := os.Stat(listing); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	start := time.Now()
	_, it, err := w.call(t, ctx, 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("deliver stopped in the handoff = %v; want the cancellation, so the run is stopped, not failed", err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("deliver took %s after the Stop; want it to end within Stop's wait", took)
	}
	if n := f.children.count(); n != 0 || len(used) != 0 {
		t.Errorf("the child was driven %d times; want none after the Stop", n)
	}
	if it.State != StateDelivering {
		t.Errorf("#1 = %s; want it still in delivery", it.State)
	}
	if _, found, err := lima.ReadRecord(f.dir); !found || err != nil {
		t.Fatalf("the milestone run's runtime.json: %t, %v; want it kept for the exit cleanup", found, err)
	}
	// The driver's exit cleanup stops what the interrupted one left.
	if err := os.Remove(slow); err != nil {
		t.Fatal(err)
	}
	if err := lima.Cleanup(context.Background(), f.dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := w.vmStub.State(t); got != lima.StatusStopped {
		t.Errorf("the VM is %q after the exit cleanup; want it stopped", got)
	}
}

// childHoldsTheVM makes issue's child run, which a run before this one
// started, hold the VM and the simulator, as its own, with status info: the
// milestone run's own are stopped first.
func (w *runtimeWorld) childHoldsTheVM(t *testing.T, issue int, info runs.Info) string {
	t.Helper()
	f := w.f
	if err := errors.Join(lima.Cleanup(context.Background(), f.dir, io.Discard), devices.Cleanup(context.Background(), f.dir, io.Discard)); err != nil {
		t.Fatal(err)
	}
	dir, err := f.children.Start(f.dir, issue)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.use(dir); err != nil {
		t.Fatalf("the child's checks: %v", err)
	}
	f.children.mu.Lock()
	info.ID = filepath.Base(dir)
	f.children.status[dir] = info
	f.children.mu.Unlock()
	return dir
}

// TestRecordedOutcomeCleansUpAfterTheChild (R1-2): an issue whose outcome
// is already recorded, as an earlier version recorded it with its child's
// VM still running, is finished only once that VM is stopped: while it
// can't be, the step fails with the resume; once limactl works, the resume
// stops it and finishes the issue.
func TestRecordedOutcomeCleansUpAfterTheChild(t *testing.T) {
	w := newRuntimeWorld(t)
	f := w.f
	dir := w.childHoldsTheVM(t, 1, runs.Info{Status: runs.Completed})
	led := f.ledger(t)
	led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
	led.Items = append(led.Items, Item{Issue: 1, Title: "Issue 1", State: StateReady, Child: "child-1"})
	f.setLedger(t, led)

	w.breakLimactl(t, true)
	res, it, err := w.call(t, context.Background(), 1)
	if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "its run child-1, which delivers #1, started could not be stopped") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain resume m-1`") {
		t.Fatalf("#1, recorded ready with its run's VM running = %+v, %v; want failed, naming the resume", res.Outcome, err)
	}
	if it.Left {
		t.Error("#1 left the worktree while its run's VM ran; want nothing done before it is stopped")
	}
	if got := w.vmStub.State(t); got != lima.StatusRunning {
		t.Errorf("the VM is %q; want child-1's still running, as its cleanup failed", got)
	}

	w.breakLimactl(t, false)
	res, it, err = w.call(t, context.Background(), 1)
	if err != nil || res.Outcome.Status != steps.StatusOK || it.State != StateReady || !it.Left {
		t.Fatalf("#1 resumed = %+v, %s, left %t, %v; want ok and ready, the worktree left", res.Outcome, it.State, it.Left, err)
	}
	if got := w.vmStub.State(t); got != lima.StatusStopped {
		t.Errorf("the VM is %q after the resume; want it stopped", got)
	}
	for _, name := range []string{lima.RecordFile, devices.RecordFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("child-1's %s: %v; want it gone, with what it recorded stopped", name, err)
		}
	}
}

// TestAChildItsDriverRunsIsLeftAlone (R2-2): while a driver of the child
// holds its run lock, as a resume of the child on its own does, the step
// refuses with its next action, and neither reads the child as idle nor
// stops what it runs; once that driver ends, the step stops what the child
// left and drives it.
func TestAChildItsDriverRunsIsLeftAlone(t *testing.T) {
	w := newRuntimeWorld(t)
	f := w.f
	dir := w.childHoldsTheVM(t, 1, runs.Info{Status: runs.Interrupted})
	led := f.ledger(t)
	led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
	led.Items = append(led.Items, Item{Issue: 1, Title: "Issue 1", State: StateDelivering, Child: "child-1"})
	f.setLedger(t, led)
	var used []string
	f.children.drive = w.useAndExit(t, &used, nil)

	if active, err := runlock.Acquire(dir); err != nil || active != 0 {
		t.Fatalf("hold child-1's run lock: %d, %v", active, err)
	}
	res, it, err := w.call(t, context.Background(), 1)
	if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "runs in its own driver") {
		t.Fatalf("#1 while its run's driver holds it = %+v, %v; want failed: it runs in its own driver", res.Outcome, err)
	}
	if got := w.vmStub.State(t); got != lima.StatusRunning {
		t.Errorf("the VM is %q; want the running child's left running", got)
	}
	if _, found, err := lima.ReadRecord(dir); !found || err != nil {
		t.Errorf("child-1's runtime.json: %t, %v; want it untouched", found, err)
	}
	if n := f.children.count(); n != 0 || it.State != StateDelivering {
		t.Errorf("the child was driven %d times, #1 %s; want none, still in delivery", n, it.State)
	}

	runlock.Delete(dir) // its driver ends
	res, it, err = w.call(t, context.Background(), 1)
	if err != nil || res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#1 once its driver ended = %+v, %s (%s), %v; want ok and ready", res.Outcome, it.State, it.Reason, err)
	}
	if want := "child-1"; strings.Join(used, " ") != want {
		t.Errorf("the children that used the VM = %q, want %q: child-1 got it again once what it left was stopped", used, want)
	}
}

// TestAnEarlierChildsLeftoversAreStoppedFirst (R1-2): an issue recorded
// ready while its child still records the VM it started, as when that
// child's cleanup failed after its outcome was recorded, doesn't leave the VM
// to the next issue: while it can't be stopped, the next issue's step fails
// with the resume, naming that child, and drives nothing; once limactl
// works, the resume stops it and the next child gets the VM.
func TestAnEarlierChildsLeftoversAreStoppedFirst(t *testing.T) {
	w := newRuntimeWorld(t)
	f := w.f
	dir := w.childHoldsTheVM(t, 1, runs.Info{Status: runs.Completed})
	led := f.ledger(t)
	led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
	led.Items = append(led.Items, Item{Issue: 1, Title: "Issue 1", State: StateReady, Child: "child-1", Left: true})
	f.setLedger(t, led)
	var used []string
	f.children.drive = w.useAndExit(t, &used, nil)

	w.breakLimactl(t, true)
	res, it := w.deliver(t, 2)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "its run child-1, which delivers #1, started could not be stopped") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain resume m-1`") {
		t.Fatalf("#2 while #1's run still holds the VM = %+v; want failed, naming child-1 and the resume", res.Outcome)
	}
	if n := f.children.count(); n != 0 || it.State != StateDelivering {
		t.Errorf("#2's child was driven %d times, #2 %s; want none, still in delivery", n, it.State)
	}
	if got := w.vmStub.State(t); got != lima.StatusRunning {
		t.Errorf("the VM is %q; want child-1's still running, as it couldn't be stopped", got)
	}
	if _, found, err := lima.ReadRecord(dir); !found || err != nil {
		t.Errorf("child-1's runtime.json: %t, %v; want it kept, so the resume stops the VM", found, err)
	}

	w.breakLimactl(t, false)
	res, it, err := w.call(t, context.Background(), 2)
	if err != nil || res.Outcome.Status != steps.StatusOK || it.State != StateReady {
		t.Fatalf("#2 resumed = %+v, %s (%s), %v; want ok and ready: its run got the VM", res.Outcome, it.State, it.Reason, err)
	}
	if want := "child-2"; strings.Join(used, " ") != want {
		t.Errorf("the children that used the VM = %q, want %q", used, want)
	}
	for _, name := range []string{lima.RecordFile, devices.RecordFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("child-1's %s: %v; want it gone, with what it recorded stopped", name, err)
		}
	}
}
