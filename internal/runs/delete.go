package runs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/factory/claim"
)

// ActionDelete removes a closed run's folder: an abandoned or completed run,
// which nothing resumes any more.
const ActionDelete = "delete"

// ErrProcessesLeft refuses to delete a run that still records process groups
// a crashed driver left: one may still run. Stop ends them.
var ErrProcessesLeft = errors.New("the run still records process groups that may run; stop it first")

// ErrNotClosed refuses to delete a run that isn't closed: one that may still
// be resumed. Abandon closes it.
var ErrNotClosed = errors.New("only an abandoned or completed run is deleted; abandon it first")

// ErrClaimHeld refuses to delete a run whose worktree's claim can't be
// released: a process it records may still edit the worktree.
var ErrClaimHeld = errors.New("the run still holds its worktree's claim")

// Delete removes the folder of the run with the given ID, in any project, and
// returns what the run showed just before. Only a closed run is deleted,
// abandoned or completed, and only while no process holds its run lock, it
// records no process group: any other run is refused with the reason, and
// nothing is removed. A worktree claim the run still holds is released first,
// as abandon does, once every process it records has ended.
//
// Besides that claim, it removes that one folder and nothing else: never
// git, GitHub, the worktree, an approval under the approvals folder or
// another run's folder. A sub-workflow's steps run inside their run's own
// state, in its folder, so they go with it. A re-run is a run of its own,
// whose run.json names this run as its parent: it stays, and still names it.
// Git and GitHub keep what the run delivered, so a new run of the same
// workflow finds and reuses it (J5.5).
//
// The ID is resolved through Find, which accepts one plain path element, so
// no ID names a folder outside home's runs folder. run.json goes first, so a
// removal that fails half-way leaves no folder that lists as a run.
func Delete(home, id string) (Info, error) {
	dir, err := Find(home, id)
	if err != nil {
		return Info{}, err
	}
	if rel, err := filepath.Rel(RunsDir(home), dir); err != nil || !filepath.IsLocal(rel) || filepath.Base(dir) != id {
		return Info{}, fmt.Errorf("%w: %s is not a run folder of %s", ErrNotFound, dir, RunsDir(home))
	}
	info, err := Status(dir)
	if err != nil {
		return info, err
	}
	if err := deletable(info); err != nil {
		return info, err
	}
	// Under the run lock, so no driver starts meanwhile, the run must still
	// be closed and record no process group.
	active, err := runlock.Acquire(dir)
	if err != nil {
		return info, fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return info, fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(dir)
	s, err := readSnapshot(dir)
	if err != nil {
		return info, err
	}
	run, err := ReadRun(dir)
	if err != nil {
		return info, err
	}
	info = describe(run, dir, s)
	if err := deletable(info); err != nil {
		return info, err
	}
	if len(s.state.Groups) > 0 {
		return info, fmt.Errorf("%w: %s", ErrProcessesLeft, id)
	}
	// A claim the run still holds is released, as abandon releases it, but
	// only once every process the claim records for the run has ended.
	switch gitDir, err := claim.GitDir(info.Worktree); {
	case err == nil:
		if _, err := claim.ReleaseEnded(gitDir, id); err != nil {
			return info, fmt.Errorf("%w: %s, of %s: %w", ErrClaimHeld, id, info.Worktree, err)
		}
	case errors.Is(err, claim.ErrNoCheckout): // a worktree that is gone holds no claim
	default:
		return info, err
	}
	if err := os.Remove(filepath.Join(dir, RunFile)); err != nil {
		return info, fmt.Errorf("delete run %s: %w", id, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return info, fmt.Errorf("delete run %s: its run.json is gone, but %s is left: %w", id, dir, err)
	}
	return info, nil
}

// deletable refuses a run whose status doesn't allow delete: a running run
// is stopped first, any other one abandoned.
func deletable(info Info) error {
	switch {
	case slices.Contains(info.Actions, ActionDelete):
		return nil
	case info.Status == Running:
		return fmt.Errorf("%w: %s", ErrRunning, info.ID)
	default:
		return fmt.Errorf("%w: %s is %s", ErrNotClosed, info.ID, info.Status)
	}
}

// Statuses are every status a run shows (journey J5.1): running, each park
// kind, stopped, interrupted, failed, completed and abandoned.
func Statuses() []string {
	return []string{Running, string(model.ParkApproval), string(model.ParkForm), string(model.ParkTerminal), string(model.ParkBlocked), string(model.ParkQuota),
		Stopped, Interrupted, Failed, Completed, Abandoned}
}
