// Package claim holds the worktree claim: the folder <git-dir>/factory-claim/
// with owner.json, which one run that edits files holds on a worktree. The
// folder is shared with the earlier factory on purpose (architecture, Storage
// and file layout).
//
// So far it releases a claim, which abandoning a run needs. Taking one comes
// with the claim.take built-in.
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

	"github.com/rogpeppe/go-internal/lockedfile"
)

// Owner is a claim's owner.json: the run that holds the worktree.
type Owner struct {
	RunID string `json:"run_id"`
}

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
	data, err := os.ReadFile(filepath.Join(Dir(gitDir), "owner.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the worktree claim: %w", err)
	}
	var owner Owner
	if err := json.Unmarshal(data, &owner); err != nil {
		return false, fmt.Errorf("read the worktree claim %s: %w", Dir(gitDir), err)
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
