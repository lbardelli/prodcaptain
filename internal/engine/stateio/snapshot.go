package stateio

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// SnapshotDir is the folder in a run folder that holds the workflows, skills
// and schemas the run uses (ADR-003).
const SnapshotDir = "snapshot"

// WorkflowHash identifies the workflows a run executes (change E9). With a
// snapshot in the run folder it covers every file of the snapshot, because
// sub-workflows, skills and schemas steer the run as much as the root
// workflow does. Without one, it covers the workflow file only.
func WorkflowHash(runDir, workflowFile string) (string, error) {
	if workflowFile == "" {
		return "", nil
	}
	snapshot, err := openSnapshot(runDir)
	if err != nil {
		return "", err
	}
	if snapshot == "" {
		data, err := os.ReadFile(workflowFile) // #nosec G304 -- the run's workflow file
		if err != nil {
			return "", fmt.Errorf("hash workflow: %w", err)
		}
		return ComputeWorkflowHash(string(data)), nil
	}
	return hashTree(snapshot)
}

// CheckInSnapshot refuses a workflow file outside the run's snapshot, so a run
// never executes a workflow its hash does not cover. Links are resolved first.
// A run folder without a snapshot accepts any file, and none at all.
func CheckInSnapshot(runDir, workflowFile string) error {
	snapshot, err := openSnapshot(runDir)
	if err != nil || snapshot == "" {
		return err
	}
	if workflowFile == "" {
		return fmt.Errorf("the run names no workflow file in its snapshot %s", snapshot)
	}
	resolved, err := filepath.Abs(workflowFile)
	if err == nil {
		resolved, err = filepath.EvalSymlinks(resolved)
	}
	if err != nil {
		return fmt.Errorf("find workflow in the run snapshot: %w", err)
	}
	relative, err := filepath.Rel(snapshot, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return fmt.Errorf("workflow %s is outside the run snapshot %s", workflowFile, snapshot)
	}
	return nil
}

// HasSnapshot reports whether the run folder has a snapshot.
func HasSnapshot(runDir string) (bool, error) {
	snapshot, err := openSnapshot(runDir)
	return snapshot != "", err
}

// openSnapshot returns the resolved path of the run's snapshot, or "" when the
// run has none.
func openSnapshot(runDir string) (string, error) {
	if runDir == "" {
		return "", nil
	}
	path := filepath.Join(runDir, SnapshotDir)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open run snapshot: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("run snapshot %s is not a folder", path)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

// hashTree hashes the name and content of every file under root, in lexical
// order. A snapshot holds regular files only, so anything else is refused.
func hashTree(root string) (string, error) {
	total := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		content, err := hashFile(path)
		if err != nil {
			return err
		}
		// %q keeps a name with a line break from looking like two files.
		_, err = fmt.Fprintf(total, "%q %x\n", filepath.ToSlash(name), content)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("hash run snapshot: %w", err)
	}
	return fmt.Sprintf("%x", total.Sum(nil)), nil
}

func hashFile(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- a file of the run's snapshot
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return nil, err
	}
	return sum.Sum(nil), nil
}
