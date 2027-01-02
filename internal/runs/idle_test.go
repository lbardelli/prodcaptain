package runs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

// A driver holds its run's lock until it has stopped what the run started,
// after the run's end is recorded (#82): Idle meanwhile finds the run
// Running and leaves its records to the driver, and once the driver has
// stopped them, Idle goes on.
func TestIdleWaitsForTheDriversTeardown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	script := filepath.Join(t.TempDir(), "start-vm.sh")
	dir := f.create(t, "name: flow\nparams:\n  - name: script\nsteps:\n  - id: vm\n    command: \"sh {{script}}\"\n",
		map[string]string{"script": script})

	// The run's step starts the project's VM, as a check does, behind a
	// limactl whose list waits while slow is beside it, so the driver's
	// exit cleanup waits there.
	vm := limatest.New(t, "prodcaptain-sample")
	vm.SetState(t, "Running")
	tools := t.TempDir()
	slow, listing := filepath.Join(tools, "slow"), filepath.Join(tools, "listing")
	limactl := filepath.Join(tools, "limactl")
	write(t, limactl, "#!/bin/sh\nif [ \"$1\" = list ]; then : > '"+listing+"'; while [ -e '"+slow+"' ]; do sleep 0.05; done; fi\nexec '"+vm.Path+"' \"$@\"\n")
	if err := os.Chmod(limactl, 0o700); err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(lima.Record{V: 1, Limactl: limactl, LimaHome: t.TempDir(), Instance: "prodcaptain-sample", Started: true})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tools, "runtime.json"), string(rec))
	write(t, script, "cp '"+filepath.Join(tools, "runtime.json")+"' '"+filepath.Join(dir, lima.RecordFile)+"'\n")
	write(t, slow, "")
	t.Cleanup(func() { _ = os.Remove(slow) })

	type ended struct {
		info Info
		err  error
	}
	driven := make(chan ended, 1)
	go func() { info, err := Launch(dir, LaunchOptions{Wait: true}); driven <- ended{info, err} }()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(listing); err == nil {
			break
		}
		select {
		case e := <-driven:
			t.Fatalf("the driver ended (%q, %v) before it stopped the VM; want it to stop the VM its run started", e.info.Status, e.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the driver did not stop the VM its run started")
		}
	}

	// The run's end is recorded, and its driver is stopping the VM.
	called := false
	info, err := Idle(dir, func(Info) error { called = true; return nil })
	if err != nil || info.Status != Running || called {
		t.Errorf("Idle during the driver's teardown = %q, %v, do called %t; want running, and do not called", info.Status, err, called)
	}
	if _, err := os.Stat(filepath.Join(dir, lima.RecordFile)); err != nil {
		t.Errorf("the run's runtime.json during the driver's teardown: %v; want it kept for the driver", err)
	}

	if err := os.Remove(slow); err != nil {
		t.Fatal(err)
	}
	e := <-driven
	wantStatus(t, e.info, e.err, Completed)
	if got := vm.State(t); got != "Stopped" {
		t.Errorf("the VM the run started is %q after its driver ended; want Stopped", got)
	}
	info, err = Idle(dir, func(Info) error { called = true; return nil })
	if err != nil || info.Status != Completed || !called {
		t.Errorf("Idle once the driver ended = %q, %v, do called %t; want completed, and do called", info.Status, err, called)
	}
	if _, err := os.Stat(filepath.Join(dir, lima.RecordFile)); !os.IsNotExist(err) {
		t.Errorf("the run's runtime.json after its driver stopped the VM: %v; want it gone", err)
	}
}
