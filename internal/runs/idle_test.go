package runs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/lima/limatest"
)

// Idle (#82): a run no driver holds is read under its lock, with the status
// Status gives it, and do runs before the lock goes, so no driver starts
// meanwhile; a run whose lock a driver holds is Running, and do never runs.
func TestIdleHoldsTheRunLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))

	// A driver holds the lock.
	if active, err := runlock.Acquire(dir); err != nil || active != 0 {
		t.Fatalf("hold the run lock: %d, %v", active, err)
	}
	called := false
	info, err = Idle(dir, func(Info) error { called = true; return nil })
	if err != nil || info.Status != Running || called {
		t.Errorf("Idle with the lock held = %q, %v, do called %t; want running, and do not called", info.Status, err, called)
	}
	runlock.Delete(dir)

	// No driver: do sees the status, while the run's lock is held.
	var during Info
	var driverStarts int
	boom := errors.New("boom")
	info, err = Idle(dir, func(in Info) error {
		during = in
		if active, _ := runlock.Acquire(dir); active > 0 {
			driverStarts++ // refused: Idle holds the lock
		} else {
			runlock.Delete(dir)
		}
		return boom
	})
	if !errors.Is(err, boom) || info.Status != string(model.ParkBlocked) || during.Status != string(model.ParkBlocked) {
		t.Errorf("Idle = %q, %v, do saw %q; want %q, with do's error", info.Status, err, during.Status, model.ParkBlocked)
	}
	if driverStarts != 1 {
		t.Error("a driver could take the run's lock while do ran; want it held by Idle")
	}
	// The lock goes with Idle: the run is not running, and a driver may
	// start it.
	after, err := Status(dir)
	wantStatus(t, after, err, string(model.ParkBlocked))
	if active, err := runlock.Acquire(dir); err != nil || active != 0 {
		t.Errorf("a driver's lock after Idle: %d, %v; want it free", active, err)
	}
	runlock.Delete(dir)
}

// slowTeardown is a run whose step starts the project's VM, as a check does,
// behind a limactl whose list waits while slow is beside it: its driver's exit
// cleanup waits there, once listing is there too. A held step then waits
// until its driver stops it, once started says it has recorded the VM.
type slowTeardown struct {
	dir, slow, listing, started string
	vm                          *limatest.Stub
}

func newSlowTeardown(t *testing.T, f fixture, held bool) slowTeardown {
	t.Helper()
	script := filepath.Join(t.TempDir(), "start-vm.sh")
	dir := f.create(t, "name: flow\nparams:\n  - name: script\nsteps:\n  - id: vm\n    command: \"sh {{script}}\"\n",
		map[string]string{"script": script})
	vm := limatest.New(t, "prodcaptain-sample")
	vm.SetState(t, "Running")
	tools := t.TempDir()
	s := slowTeardown{dir: dir, slow: filepath.Join(tools, "slow"), listing: filepath.Join(tools, "listing"), started: filepath.Join(tools, "started"), vm: vm}
	limactl := filepath.Join(tools, "limactl")
	write(t, limactl, "#!/bin/sh\nif [ \"$1\" = list ]; then : > '"+s.listing+"'; while [ -e '"+s.slow+"' ]; do sleep 0.05; done; fi\nexec '"+vm.Path+"' \"$@\"\n")
	if err := os.Chmod(limactl, 0o700); err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(lima.Record{V: 1, Limactl: limactl, LimaHome: t.TempDir(), Instance: "prodcaptain-sample", Started: true})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tools, "runtime.json"), string(rec))
	step := "cp '" + filepath.Join(tools, "runtime.json") + "' '" + filepath.Join(dir, lima.RecordFile) + "'\n"
	if held {
		step += ": > '" + s.started + "'\nexec sleep 600\n"
	}
	write(t, script, step)
	write(t, s.slow, "")
	t.Cleanup(func() { _ = os.Remove(s.slow) })
	return s
}

// tearingDown waits until the run's driver has recorded how the run ended
// and waits in its exit cleanup.
func (s slowTeardown) tearingDown(t *testing.T) {
	t.Helper()
	waitFor(t, "the driver to stop the VM its run started", func() bool {
		_, err := os.Stat(s.listing)
		return err == nil
	})
}

// stopped checks that the driver stopped the VM its run started.
func (s slowTeardown) stopped(t *testing.T) {
	t.Helper()
	if got := s.vm.State(t); got != "Stopped" {
		log, _ := os.ReadFile(filepath.Join(s.dir, DriverLog))
		t.Errorf("the VM the run started is %q after its driver ended; want Stopped\nlimactl calls: %q\ndriver.log:\n%s", got, s.vm.Calls(t), log)
	}
	if _, err := os.Stat(filepath.Join(s.dir, lima.RecordFile)); !os.IsNotExist(err) {
		t.Errorf("the run's runtime.json after its driver stopped the VM: %v; want it gone", err)
	}
}

// A driver holds its run's lock until it has stopped what the run started,
// after the run's end is recorded (#82): Idle meanwhile finds the run
// Running and leaves its records to the driver, and once the driver has
// stopped them, Idle goes on.
func TestIdleWaitsForTheDriversTeardown(t *testing.T) {
	t.Parallel()
	s := newSlowTeardown(t, newFixture(t), false)
	info, err := Launch(s.dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	s.tearingDown(t)

	// The run's end is recorded, and its driver is stopping the VM.
	called := false
	info, err = Idle(s.dir, func(Info) error { called = true; return nil })
	if err != nil || info.Status != Running || called {
		t.Errorf("Idle during the driver's teardown = %q, %v, do called %t; want running, and do not called", info.Status, err, called)
	}
	if _, err := os.Stat(filepath.Join(s.dir, lima.RecordFile)); err != nil {
		t.Errorf("the run's runtime.json during the driver's teardown: %v; want it kept for the driver", err)
	}

	if err := os.Remove(s.slow); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the driver to let the run go", func() bool {
		info, err := Status(s.dir)
		return err == nil && info.Status != Running
	})
	s.stopped(t)
	info, err = Idle(s.dir, func(Info) error { called = true; return nil })
	if err != nil || info.Status != Completed || !called {
		t.Errorf("Idle once the driver ended = %q, %v, do called %t; want completed, and do called", info.Status, err, called)
	}
}

// R4-1 (#82): while a driver that has recorded how its run ended stops what
// the run started, Stop neither signals it nor fails on the driver's wait:
// it waits for the driver under a wait of its own, and reports the run as it
// ended. When that wait runs out, it says so, and the driver goes on.
func TestStopWaitsForTheDriversTeardown(t *testing.T) {
	// Not parallel: it shortens stop's waits.
	oldStop, oldTeardown, oldHook := stopWait, teardownWait, awaitingTeardown
	t.Cleanup(func() { stopWait, teardownWait, awaitingTeardown = oldStop, oldTeardown, oldHook })
	stopWait = time.Second
	f := newFixture(t)

	// The run completed before the stop, and its driver is stopping the VM.
	done := newSlowTeardown(t, f, false)
	info, err := Launch(done.dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	done.tearingDown(t)
	teardownWait = 200 * time.Millisecond
	info, err = Stop(done.dir)
	if err == nil || !strings.Contains(err.Error(), "is still stopping what it started") || info.Status != Running {
		t.Errorf("Stop once its wait for the driver's teardown ran out = %q, %v; want running, with an error saying the driver is still stopping what the run started", info.Status, err)
	}
	if _, err := os.Stat(filepath.Join(done.dir, lima.RecordFile)); err != nil {
		t.Errorf("the run's runtime.json after that stop: %v; want it kept for the driver", err)
	}
	teardownWait = time.Minute
	awaitingTeardown = func() { _ = os.Remove(done.slow) } // the teardown ends while stop waits
	info, err = Stop(done.dir)
	wantStatus(t, info, err, Completed)
	done.stopped(t)

	// Stopped while its step runs: the driver records the stop, then takes
	// longer than stopWait to stop the VM.
	held := newSlowTeardown(t, f, true)
	info, err = Launch(held.dir, LaunchOptions{})
	wantStatus(t, info, err, Running)
	waitFor(t, "the step to start the VM", func() bool {
		_, err := os.Stat(held.started)
		return err == nil
	})
	waited := false
	awaitingTeardown = func() {
		waited = true
		time.Sleep(2 * stopWait) // past the driver's own wait
		_ = os.Remove(held.slow)
	}
	info, err = Stop(held.dir)
	wantStatus(t, info, err, Stopped)
	if !waited {
		t.Error("Stop did not wait for the driver's teardown")
	}
	held.stopped(t)
}
