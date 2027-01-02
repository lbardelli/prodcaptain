package runs

import (
	"errors"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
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
