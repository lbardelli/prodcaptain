package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/stateio"
)

// Work in progress (#350; J1.7): while `prodcaptain setup --diagnose` or
// `--fix` works for a project, it says so in ~/.prodcaptain/setup/working/
// <project>.json: which form, the check it is on, and the process, so the
// setup view shows which check it is on and `setup --stop` can stop it. One
// diagnosis or fix works for a project at a time. A record whose process
// has ended, as after a crash, is no work in progress.

// The forms that work.
const (
	FormDiagnose = "diagnose"
	FormFix      = "fix"
)

// Work is a diagnosis or fix at work for a project.
type Work struct {
	Form string `json:"form"`
	// For is the blocked run whose own files it works on, or "".
	For string `json:"for,omitempty"`
	// Check is the check it is on, the N-th of Of; "" before the first.
	Check string `json:"check,omitempty"`
	N     int    `json:"n,omitempty"`
	Of    int    `json:"of,omitempty"`
	// WaitingFor is the run in progress a fix waits for, before it starts.
	WaitingFor string    `json:"waiting_for,omitempty"`
	Since      time.Time `json:"since"`
	PID        int       `json:"pid"`
	// Started is the process's start time, so a reused PID is never taken
	// for it.
	Started string `json:"started"`
}

// WorkPath is the work record of a project.
func WorkPath(home, project string) string {
	return filepath.Join(home, "setup", "working", project+".json")
}

// ErrWorking refuses a second diagnosis or fix while one works.
var ErrWorking = errors.New("a diagnosis or fix already works for this project")

// Worker is the work this process records.
type Worker struct {
	path string
	lock *os.File
	work Work
}

// StartWork records that this process starts form for the project, or
// refuses with ErrWorking, naming the form at work, when one already does.
func StartWork(home, project, form, forRun string) (*Worker, error) {
	path := WorkPath(home, project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- ProdCaptain's own home
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { // #nosec G115 -- live file descriptor
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if w, _ := ReadWork(home, project); w != nil {
				return nil, fmt.Errorf("%w: %s", ErrWorking, w.Form)
			}
			return nil, ErrWorking
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	pid := os.Getpid()
	started, err := interactive.ReadProcessIdentity(pid)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	w := &Worker{path: path, lock: lock, work: Work{Form: form, For: forRun, Since: time.Now().UTC(), PID: pid, Started: started}}
	if err := w.write(); err != nil {
		w.Done()
		return nil, err
	}
	return w, nil
}

func (w *Worker) write() error {
	return stateio.WriteJSONAtomic(w.path, w.work)
}

// Progress records the check it is on, the n-th of of. A record that can't
// be written only leaves the view one check behind.
func (w *Worker) Progress(check string, n, of int) {
	if w == nil || w.lock == nil {
		return
	}
	w.work.Check, w.work.N, w.work.Of, w.work.WaitingFor = check, n, of, ""
	_ = w.write()
}

// Waiting records the run in progress a fix waits for.
func (w *Worker) Waiting(run string) {
	if w == nil || w.lock == nil {
		return
	}
	w.work.WaitingFor = run
	_ = w.write()
}

// Done removes the record and lets the next diagnosis or fix start.
// It may be called more than once.
func (w *Worker) Done() {
	if w == nil || w.lock == nil {
		return
	}
	_ = os.Remove(w.path)
	// Unlocked before it is closed: a child forked meanwhile holds the same
	// open file until it execs, and closing alone would keep it locked.
	_ = syscall.Flock(int(w.lock.Fd()), syscall.LOCK_UN) // #nosec G115 -- live file descriptor
	_ = w.lock.Close()
	w.lock = nil
}

// ReadWork is the diagnosis or fix at work for the project, nil when none
// is: no record, or one whose process has ended.
func ReadWork(home, project string) (*Work, error) {
	data, err := os.ReadFile(WorkPath(home, project)) // #nosec G304 -- ProdCaptain's own home
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var w Work
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("read %s: %w", WorkPath(home, project), err)
	}
	if w.PID <= 0 || !interactive.ProcessIdentityMatches(w.PID, w.Started) {
		return nil, nil
	}
	return &w, nil
}

// StopWork stops the diagnosis or fix at work for the project, and returns
// it; nil when none works. It ends the process, which stops its
// checks, removes its copy and keeps the last known results as they were.
func StopWork(home, project string) (*Work, error) {
	w, err := ReadWork(home, project)
	if err != nil || w == nil {
		return nil, err
	}
	// Not SIGINT, which a process started in a script's background ignores.
	if err := syscall.Kill(w.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return nil, fmt.Errorf("stop the %s of process %d: %w", w.Form, w.PID, err)
	}
	return w, nil
}
