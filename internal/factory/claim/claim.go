// Package claim holds the worktree claim: the folder <git-dir>/factory-claim/
// with owner.json, which one run that edits files holds on a worktree. The
// folder is shared with the earlier factory on purpose (architecture, Storage
// and file layout).
//
// Every change is made under the flock <git-dir>/factory-claim.lock, and the
// folder appears and disappears whole, by rename, so a claim never exists
// without its owner.json.
package claim

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rogpeppe/go-internal/lockedfile"

	"prodcaptain/internal/engine/interactive"
)

// Owner is a claim's owner.json: the run that holds the worktree. Fields
// another factory wrote and this one doesn't know are ignored.
type Owner struct {
	RunID   string    `json:"run_id"`
	TakenAt time.Time `json:"taken_at,omitzero"`
	// Processes are the processes that may still edit the worktree, of the
	// run and of the run it lent the claim to: each driver, and each step
	// process group's leader, while it runs. They are kept here, outside the
	// run folder, so a claim whose run folder is lost is released only once
	// they have ended.
	Processes []Process `json:"processes,omitempty"`
	// Child is the run the holder runs under its claim (Lend), as a milestone
	// run runs each child develop-issue run (J3b): the child works in the
	// worktree as the holder would. "" when there is none.
	Child string `json:"child,omitempty"`
}

// Works reports whether runID may work in the worktree under the claim: it
// holds the claim, or the holder lent it to runID (Lend).
func (o Owner) Works(runID string) bool {
	return runID != "" && (o.RunID == runID || o.Child == runID)
}

// Running reports whether the claim's run may still be editing the worktree:
// one of its recorded processes runs, or it recorded none (then it is taken
// to run).
func (o Owner) Running() bool {
	if len(o.Processes) == 0 {
		return true
	}
	for _, p := range o.Processes {
		if p.alive() {
			return true
		}
	}
	return false
}

// Process names one process across PID reuse: its PID and its start time, as
// interactive.ReadProcessIdentity reads it. In a claim, it also names the run
// that recorded it.
type Process struct {
	PID       int    `json:"pid"`
	StartTime string `json:"start_time"`
	// Run is the run that recorded the process (Take, Track): one process
	// may run both the holder and the child it lent the claim to, as a
	// milestone run's driver does, and each removes only its own record. ""
	// in a claim an older build wrote, where it is the holder's.
	Run string `json:"run,omitempty"`
}

// Self is the calling process.
func Self() Process {
	started, _ := interactive.ReadProcessIdentity(os.Getpid())
	return Process{PID: os.Getpid(), StartTime: started}
}

// alive reports whether p, or a process of the group it leads, is still
// running: its PID names a process with its start time, or, once it has
// exited, its process group still has a member, which may still edit the
// worktree. It decides as stop and resume do (interactive.CleanupProcess): a
// PID that names another process now was free to be reused, which it is only
// once the group has no member left. One whose start time was not read is
// taken to run while its PID does.
func (p Process) alive() bool {
	if p.PID <= 0 {
		return false
	}
	if p.StartTime == "" {
		return syscall.Kill(p.PID, 0) == nil
	}
	if interactive.ProcessIdentityMatches(p.PID, p.StartTime) {
		return true
	}
	if started, err := interactive.ReadProcessIdentity(p.PID); err == nil && started != p.StartTime {
		return false
	}
	return !errors.Is(syscall.Kill(-p.PID, 0), syscall.ESRCH)
}

// ErrAlive refuses to release a claim while a process its run recorded still
// runs: it may still edit the worktree.
var ErrAlive = errors.New("a process of the run that holds the worktree claim is still running")

// HeldError is a claim another run holds.
type HeldError struct {
	Owner Owner
	Dir   string
}

func (e *HeldError) Error() string {
	return fmt.Sprintf("the worktree is claimed by run %s (%s)", e.Owner.RunID, e.Dir)
}

// Take claims the worktree whose git folder is gitDir for runID, with holders
// among its processes (Track). A claim the same run holds already is kept, so
// taking again is not an error, and holders are added to it; so is one its
// holder lent runID (Lend). One another run holds is a *HeldError naming that
// run.
func Take(gitDir, runID string, holders ...Process) error {
	if runID == "" {
		return errors.New("take the worktree claim: no run ID")
	}
	unlock, err := lockedfile.MutexAt(lockPath(gitDir)).Lock()
	if err != nil {
		return fmt.Errorf("lock the worktree claim: %w", err)
	}
	defer unlock()
	owner, err := readOwner(gitDir)
	switch {
	case err == nil && owner.Works(runID):
		for _, p := range holders {
			owner.Processes = owner.withProcess(runID, p, true)
		}
		if len(holders) == 0 {
			return nil
		}
		return writeOwner(gitDir, owner)
	case err == nil:
		return &HeldError{Owner: owner, Dir: Dir(gitDir)}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	// Built beside the claim and renamed into place, so the claim appears
	// with its owner.json.
	building := Dir(gitDir) + ".taking-" + runID
	if err := os.RemoveAll(building); err != nil {
		return fmt.Errorf("take the worktree claim: %w", err)
	}
	if err := os.Mkdir(building, 0o700); err != nil {
		return fmt.Errorf("take the worktree claim: %w", err)
	}
	taken := Owner{RunID: runID, TakenAt: time.Now().UTC()}
	for _, p := range holders {
		taken.Processes = taken.withProcess(runID, p, true)
	}
	data, err := json.Marshal(taken)
	if err == nil {
		err = os.WriteFile(filepath.Join(building, "owner.json"), append(data, '\n'), 0o600)
	}
	if err == nil {
		err = os.Rename(building, Dir(gitDir))
	}
	if err != nil {
		_ = os.RemoveAll(building)
		return fmt.Errorf("take the worktree claim: %w", err)
	}
	return nil
}

// Track records p among the processes of the run runID while running, and
// removes runID's record of it once it has ended, when runID holds the claim
// of the worktree whose git folder is gitDir, or works under it (Lend).
// Otherwise it changes nothing. Another run's record of the same process is
// kept.
func Track(gitDir, runID string, p Process, running bool) error {
	unlock, err := lockedfile.MutexAt(lockPath(gitDir)).Lock()
	if err != nil {
		return fmt.Errorf("lock the worktree claim: %w", err)
	}
	defer unlock()
	owner, err := readOwner(gitDir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !owner.Works(runID)) {
		return nil
	}
	if err != nil {
		return err
	}
	owner.Processes = owner.withProcess(runID, p, running)
	return writeOwner(gitDir, owner)
}

// ErrNotHolder refuses to lend a claim the run doesn't hold.
var ErrNotHolder = errors.New("the run does not hold the worktree claim")

// Lend lets the run child work under the claim runID holds on the worktree
// whose git folder is gitDir, in place of any run it lent it before: child's
// own claim.take then keeps the claim as it is, and child's processes are
// recorded in it. runID keeps the claim, which child never releases. A claim
// runID doesn't hold is ErrNotHolder.
func Lend(gitDir, runID, child string) error {
	unlock, err := lockedfile.MutexAt(lockPath(gitDir)).Lock()
	if err != nil {
		return fmt.Errorf("lock the worktree claim: %w", err)
	}
	defer unlock()
	owner, err := readOwner(gitDir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && owner.RunID != runID) {
		return fmt.Errorf("%w: %s", ErrNotHolder, runID)
	}
	if err != nil {
		return err
	}
	if owner.Child == child {
		return nil
	}
	owner.Child = child
	return writeOwner(gitDir, owner)
}

// withProcess is the claim's processes with runID's record of p, or without
// it, once by PID for each run; another run's records are kept.
func (o Owner) withProcess(runID string, p Process, with bool) []Process {
	out := slices.DeleteFunc(slices.Clone(o.Processes), func(x Process) bool {
		return x.PID == p.PID && (x.Run == runID || (x.Run == "" && runID == o.RunID))
	})
	if with {
		p.Run = runID
		out = append(out, p)
	}
	return out
}

// writeOwner replaces the claim's owner.json, by rename, so it is never seen
// half written. The caller holds the claim's lock.
func writeOwner(gitDir string, owner Owner) error {
	data, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	path := filepath.Join(Dir(gitDir), "owner.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("update the worktree claim: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("update the worktree claim: %w", err)
	}
	return nil
}

// readOwner reads the claim's owner.json; no claim is an fs.ErrNotExist.
func readOwner(gitDir string) (Owner, error) {
	var owner Owner
	data, err := os.ReadFile(filepath.Join(Dir(gitDir), "owner.json"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return owner, err
		}
		return owner, fmt.Errorf("read the worktree claim: %w", err)
	}
	if err := json.Unmarshal(data, &owner); err != nil {
		return owner, fmt.Errorf("read the worktree claim %s: %w", Dir(gitDir), err)
	}
	if owner.RunID == "" {
		return owner, fmt.Errorf("read the worktree claim %s: owner.json names no run", Dir(gitDir))
	}
	return owner, nil
}

// Holder is the owner of the claim of the worktree whose git folder is
// gitDir; no claim is an fs.ErrNotExist.
func Holder(gitDir string) (Owner, error) { return readOwner(gitDir) }

// Dir is the claim folder of the worktree whose git folder is gitDir.
func Dir(gitDir string) string { return filepath.Join(gitDir, "factory-claim") }

// lockPath is the flock every claim change is made under.
func lockPath(gitDir string) string { return filepath.Join(gitDir, "factory-claim.lock") }

// ErrNoCheckout is a worktree folder that no longer exists, or that git says
// is not a repository: it holds no claim.
var ErrNoCheckout = errors.New("no git checkout")

// GitDir is the git folder of the worktree at dir. Any failure other than
// ErrNoCheckout leaves open whether the worktree holds a claim.
func GitDir(dir string) (string, error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s is gone", ErrNoCheckout, dir)
	}
	cmd := exec.Command("git", "rev-parse", "--absolute-git-dir")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C") // git's message, read below, in English
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return "", fmt.Errorf("%w: %s", ErrNoCheckout, dir)
		}
		return "", fmt.Errorf("find the git folder of %s: %w: %s", dir, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// Release removes the claim of the worktree at gitDir when runID holds it. A
// claim another run holds stays, and no claim at all is not an error. It
// reports whether it removed one.
func Release(gitDir, runID string) (released bool, err error) {
	return releaseClaim(gitDir, runID, false)
}

// ReleaseEnded is Release once every process the claim records for runID has
// ended. While one runs it refuses with ErrAlive, naming them, and keeps the
// claim. It is for a run whose folder is lost, which no longer records its
// processes.
func ReleaseEnded(gitDir, runID string) (released bool, err error) {
	return releaseClaim(gitDir, runID, true)
}

func releaseClaim(gitDir, runID string, ended bool) (released bool, err error) {
	unlock, err := lockedfile.MutexAt(lockPath(gitDir)).Lock()
	if err != nil {
		return false, fmt.Errorf("lock the worktree claim: %w", err)
	}
	defer unlock()
	owner, err := readOwner(gitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if owner.RunID != runID {
		return false, nil
	}
	if ended {
		var running []string
		for _, p := range owner.Processes {
			if p.alive() {
				running = append(running, strconv.Itoa(p.PID))
			}
		}
		if len(running) > 0 {
			return false, fmt.Errorf("%w: PID %s, or its process group (pgrep -lg <PID> lists the group)", ErrAlive, strings.Join(running, ", "))
		}
	}
	// Renamed away first, so the claim disappears at once and never exists
	// without its owner.
	gone := Dir(gitDir) + ".released-" + runID
	if err := os.Rename(Dir(gitDir), gone); err != nil {
		return false, fmt.Errorf("release the worktree claim: %w", err)
	}
	return true, os.RemoveAll(gone)
}
