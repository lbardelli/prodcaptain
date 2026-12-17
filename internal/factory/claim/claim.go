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
	"strings"
	"time"

	"github.com/rogpeppe/go-internal/lockedfile"
)

// Owner is a claim's owner.json: the run that holds the worktree. Fields
// another factory wrote and this one doesn't know are ignored.
type Owner struct {
	RunID   string    `json:"run_id"`
	TakenAt time.Time `json:"taken_at,omitzero"`
}

// HeldError is a claim another run holds.
type HeldError struct {
	Owner Owner
	Dir   string
}

func (e *HeldError) Error() string {
	return fmt.Sprintf("the worktree is claimed by run %s (%s)", e.Owner.RunID, e.Dir)
}

// Take claims the worktree whose git folder is gitDir for runID. A claim the
// same run holds already is kept, so taking again is not an error; one another
// run holds is a *HeldError naming that run.
func Take(gitDir, runID string) error {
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
	case err == nil && owner.RunID == runID:
		return nil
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
	data, err := json.Marshal(Owner{RunID: runID, TakenAt: time.Now().UTC()})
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
	// Renamed away first, so the claim disappears at once and never exists
	// without its owner.
	gone := Dir(gitDir) + ".released-" + runID
	if err := os.Rename(Dir(gitDir), gone); err != nil {
		return false, fmt.Errorf("release the worktree claim: %w", err)
	}
	return true, os.RemoveAll(gone)
}
