package checks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/engine/stateio"
)

// J1.7, #350: one diagnosis or fix works for a project at a time. Its record
// says which form, the check it is on or the run it waits for, and goes when
// it ends, so the next one can start; another project is not held by it.
func TestWorkIsRecordedOncePerProject(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	w, err := StartWork(home, "demo", FormDiagnose, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Done()
	if _, err := StartWork(home, "demo", FormFix, ""); !errors.Is(err, ErrWorking) || !strings.Contains(err.Error(), FormDiagnose) {
		t.Errorf("a second start = %v; want it refused, naming the diagnosis at work", err)
	}
	other, err := StartWork(home, "other", FormFix, "run-3")
	if err != nil {
		t.Fatalf("another project's fix = %v; want it to start", err)
	}
	other.Waiting("run-4")
	if got, err := ReadWork(home, "other"); err != nil || got == nil || got.Form != FormFix || got.For != "run-3" || got.WaitingFor != "run-4" {
		t.Errorf("other's work = %+v, %v; want the fix for run-3, waiting for run-4", got, err)
	}
	other.Done()

	w.Progress("unit", 2, 5)
	got, err := ReadWork(home, "demo")
	if err != nil || got == nil || got.Check != "unit" || got.N != 2 || got.Of != 5 || got.PID != os.Getpid() || got.Since.IsZero() {
		t.Fatalf("work = %+v, %v; want this process's diagnosis on unit, 2 of 5", got, err)
	}

	w.Done()
	w.Done() // a second Done changes nothing
	w.Progress("late", 3, 5)
	if got, err := ReadWork(home, "demo"); err != nil || got != nil {
		t.Errorf("work after Done = %+v, %v; want none, and no record written after it", got, err)
	}
	again, err := StartWork(home, "demo", FormFix, "")
	if err != nil {
		t.Fatalf("a start after Done = %v; want it to start", err)
	}
	again.Done()
}

// #350: a record whose process has ended, or whose PID another process has
// taken, is no work in progress: nothing shows, and Stop signals nobody.
func TestStaleWorkIsNoWork(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(WorkPath(home, "demo")), 0o700); err != nil {
		t.Fatal(err)
	}
	// This process's PID with another start time: a reused PID.
	if err := stateio.WriteJSONAtomic(WorkPath(home, "demo"), Work{Form: FormDiagnose, PID: os.Getpid(), Started: "1.000000", Since: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadWork(home, "demo"); err != nil || got != nil {
		t.Errorf("stale work = %+v, %v; want none", got, err)
	}
	if got, err := StopWork(home, "demo"); err != nil || got != nil {
		t.Errorf("stop of stale work = %+v, %v; want nothing stopped", got, err)
	}
	if got, err := ReadWork(home, "none"); err != nil || got != nil {
		t.Errorf("work of a project with no record = %+v, %v; want none", got, err)
	}
}
