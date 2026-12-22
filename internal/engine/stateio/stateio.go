// Package stateio handles reading and writing workflow execution state files.
package stateio

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"prodcaptain/internal/engine/model"
)

const stateFileName = "state.json"

var syncJSONDirectory = SyncDirectory

// stateMu serializes this process's writes of state files. The engine and the
// run driver both write a run's state.json, each its own part, from different
// goroutines; each write reads the other part back first.
var stateMu sync.Mutex

// WriteState writes the engine's part of the run state to state.json in the
// given directory. The lifecycle part is kept as the file holds it, whatever
// state carries: only UpdateLifecycle changes it. A file that can't be read
// has no lifecycle to keep, and is replaced.
func WriteState(state *model.RunState, dir string) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	path := filepath.Join(dir, stateFileName)
	old, _ := readStateFile(path)
	out := *state
	out.Lifecycle = old.Lifecycle
	if err := WriteJSONAtomic(path, &out); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	return nil
}

// UpdateLifecycle changes the lifecycle part of state.json in the given
// directory and keeps the engine's part. With no file, it writes one that
// holds only the lifecycle.
func UpdateLifecycle(dir string, change func(*model.Lifecycle)) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	path := filepath.Join(dir, stateFileName)
	state, err := readStateFile(path)
	if err != nil {
		return fmt.Errorf("update run status: %w", err)
	}
	change(&state.Lifecycle)
	if err := WriteJSONAtomic(path, &state); err != nil {
		return fmt.Errorf("update run status: %w", err)
	}
	return nil
}

// UpdateState changes both parts of state.json in the given directory, the
// engine's and the lifecycle, in one replacement of the file: a reader sees
// both changes or neither. A file that can't be read is an error.
func UpdateState(dir string, change func(*model.RunState)) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	path := filepath.Join(dir, stateFileName)
	state, err := readStateFile(path)
	if err != nil {
		return fmt.Errorf("update state: %w", err)
	}
	change(&state)
	if err := WriteJSONAtomic(path, &state); err != nil {
		return fmt.Errorf("update state: %w", err)
	}
	return nil
}

// ReadLifecycle is the lifecycle part of state.json in dir; with no file, an
// empty one.
func ReadLifecycle(dir string) (model.Lifecycle, error) {
	stateMu.Lock()
	defer stateMu.Unlock()
	state, err := readStateFile(filepath.Join(dir, stateFileName))
	return state.Lifecycle, err
}

// readStateFile reads a state file to rewrite it: none is an empty state, and
// one that can't be parsed is an error, so no write loses its content.
func readStateFile(path string) (model.RunState, error) {
	var state model.RunState
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own state file
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("invalid state file (malformed JSON): %s", path)
	}
	return state, nil
}

// WriteJSONAtomic marshals v as indented JSON and atomically replaces path.
// Readers therefore observe either the prior complete document or the new one.
func WriteJSONAtomic(path string, v any) error {
	return writeJSON(path, v, false)
}

// WriteJSONDurable atomically publishes JSON and syncs both the replacement
// file and containing directory. It is used for evidence that may authorize an
// external acknowledgment, where a rename alone is not a sufficient boundary.
func WriteJSONDurable(path string, v any) error {
	return writeJSON(path, v, true)
}

func writeJSON(path string, v any, durable bool) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal JSON: %w", err)
	}
	return writeFileAtomic(path, append(data, '\n'), durable)
}

// WriteFileDurable is WriteJSONDurable for a document already encoded.
func WriteFileDurable(path string, data []byte) error {
	return writeFileAtomic(path, data, true)
}

func writeFileAtomic(path string, data []byte, durable bool) error {
	dir := filepath.Dir(path)
	directories := []string{dir}
	if durable {
		for current := dir; ; current = filepath.Dir(current) {
			if _, err := os.Stat(current); err == nil {
				break
			} else if !os.IsNotExist(err) {
				return fmt.Errorf("inspect JSON directory: %w", err)
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			directories = append(directories, parent)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create JSON dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp JSON file: %w", err)
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("write temp JSON file: %w", err)
	}
	if durable {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return fmt.Errorf("sync temp JSON file: %w", err)
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp JSON file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename JSON file: %w", err)
	}
	if durable {
		// Flush the leaf and the parents of newly created directory entries.
		// The nearest pre-existing ancestor closes the creation boundary.
		for _, directory := range directories {
			if err := syncJSONDirectory(directory); err != nil {
				return fmt.Errorf("sync JSON directory: %w", err)
			}
		}
	}
	return nil
}

// ReadState reads a run state from a JSON file.
func ReadState(filePath string) (model.RunState, error) {
	data, err := os.ReadFile(filePath) // #nosec G304 -- state file path is from internal state tracking
	if err != nil {
		if os.IsNotExist(err) {
			return model.RunState{}, fmt.Errorf("state file not found: %s", filePath)
		}
		return model.RunState{}, fmt.Errorf("read state: %w", err)
	}
	var state model.RunState
	if err := json.Unmarshal(data, &state); err != nil {
		return model.RunState{}, fmt.Errorf("invalid state file (malformed JSON): %s", filePath)
	}
	return state, nil
}

// DeleteState removes the state file from the given directory.
func DeleteState(dir string) {
	_ = os.Remove(filepath.Join(dir, stateFileName))
}

// ComputeWorkflowHash returns a hex-encoded SHA-256 hash of the content.
func ComputeWorkflowHash(content string) string {
	h := sha256.Sum256([]byte(content))
	return fmt.Sprintf("%x", h[:])
}
