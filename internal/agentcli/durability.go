package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const durabilityPollInterval = 20 * time.Millisecond

// claudeSessionStore finds Claude transcripts in the sign-in folder of a
// child started with env (E5).
type claudeSessionStore struct{ env []string }

// codexSessionStore finds Codex rollouts in the sign-in folder of a child
// started with env (E5).
type codexSessionStore struct{ env []string }

// ForEnvironment implements SignInFolderProbe.
func (a *ClaudeAdapter) ForEnvironment(env []string) TurnDurabilityProbe {
	return claudeSessionStore{env: env}
}

// ForEnvironment implements SignInFolderProbe.
func (a *CodexAdapter) ForEnvironment(env []string) TurnDurabilityProbe {
	return codexSessionStore{env: env}
}

// Checkpoint looks in the sign-in folder the driver's own environment
// selects; a step binds the probe to its child's with ForEnvironment.
func (a *ClaudeAdapter) Checkpoint(ctx context.Context, sessionID string) (Checkpoint, error) {
	return claudeSessionStore{env: os.Environ()}.Checkpoint(ctx, sessionID)
}

func (a *ClaudeAdapter) WaitForCommittedTurn(ctx context.Context, sessionID string, after Checkpoint) error {
	return claudeSessionStore{env: os.Environ()}.WaitForCommittedTurn(ctx, sessionID, after)
}

// Checkpoint looks in the sign-in folder the driver's own environment
// selects; a step binds the probe to its child's with ForEnvironment.
func (a *CodexAdapter) Checkpoint(ctx context.Context, sessionID string) (Checkpoint, error) {
	return codexSessionStore{env: os.Environ()}.Checkpoint(ctx, sessionID)
}

func (a *CodexAdapter) WaitForCommittedTurn(ctx context.Context, sessionID string, after Checkpoint) error {
	return codexSessionStore{env: os.Environ()}.WaitForCommittedTurn(ctx, sessionID, after)
}

func (s claudeSessionStore) Checkpoint(_ context.Context, sessionID string) (Checkpoint, error) {
	path, err := claudeSessionPath(s.env, sessionID)
	if err != nil {
		return Checkpoint{}, err
	}
	return fileCheckpoint(path)
}

func (s claudeSessionStore) WaitForCommittedTurn(ctx context.Context, sessionID string, after Checkpoint) error {
	path, err := claudeSessionPath(s.env, sessionID)
	if err != nil {
		return err
	}
	return waitForSemanticRecord(ctx, after, path, func(line []byte) bool {
		var record struct {
			Type    string `json:"type"`
			Message struct {
				Role       string `json:"role"`
				StopReason string `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &record) != nil {
			return false
		}
		return record.Type == "assistant" && record.Message.Role == "assistant" &&
			record.Message.StopReason != "" && record.Message.StopReason != "tool_use" &&
			record.Message.StopReason != "pause_turn"
	})
}

func (s codexSessionStore) Checkpoint(_ context.Context, sessionID string) (Checkpoint, error) {
	path, err := codexSessionPath(s.env, sessionID)
	if err != nil {
		return Checkpoint{}, err
	}
	return fileCheckpoint(path)
}

func (s codexSessionStore) WaitForCommittedTurn(ctx context.Context, sessionID string, after Checkpoint) error {
	path, err := codexSessionPath(s.env, sessionID)
	if err != nil {
		return err
	}
	return waitForSemanticRecord(ctx, after, path, func(line []byte) bool {
		var record struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
			} `json:"payload"`
		}
		return json.Unmarshal(line, &record) == nil && record.Type == "event_msg" && record.Payload.Type == "task_complete"
	})
}

func claudeSessionPath(env []string, sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	config, root, err := claudeSignInPath(env, "projects")
	if err != nil {
		return "", err
	}
	if err := checkSignInStore(env, root); err != nil {
		return "", err
	}
	projects, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	var paths []string
	for _, project := range projects {
		path := filepath.Join(root, project.Name(), sessionID+".jsonl")
		if _, statErr := os.Lstat(path); statErr == nil {
			if guardErr := checkSignInRead(env, "claude", config, path); guardErr != nil {
				return "", guardErr
			}
			paths = append(paths, path)
		}
	}
	return exactlyOneSessionPath("Claude", sessionID, paths, err)
}

func codexSessionPath(env []string, sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	home, root, err := codexSignInPath(env, "sessions")
	if err != nil {
		return "", err
	}
	if err := checkSignInStore(env, root); err != nil {
		return "", err
	}
	var paths []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		if err := checkSignInRead(env, "codex", home, path); err != nil {
			return err
		}
		if normalizeCodexSessionID(strings.TrimSuffix(entry.Name(), ".jsonl")) == sessionID || codexSessionID(path) == sessionID {
			paths = append(paths, path)
		}
		return nil
	})
	return exactlyOneSessionPath("Codex", sessionID, paths, err)
}

func exactlyOneSessionPath(cliName, sessionID string, paths []string, err error) (string, error) {
	if err != nil {
		return "", fmt.Errorf("locate %s session %q: %w", cliName, sessionID, err)
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("locate %s session %q: native session store not found: %w", cliName, sessionID, fs.ErrNotExist)
	}
	if len(paths) > 1 {
		return "", fmt.Errorf("locate %s session %q: %d native session stores found", cliName, sessionID, len(paths))
	}
	return paths[0], nil
}

func validateSessionID(sessionID string) error {
	if sessionID == "" {
		return fmt.Errorf("session ID is required for durability confirmation")
	}
	if filepath.Base(sessionID) != sessionID || sessionID == "." || sessionID == ".." {
		return fmt.Errorf("invalid session ID %q", sessionID)
	}
	return nil
}

func fileCheckpoint(path string) (Checkpoint, error) {
	file, err := os.Open(path) // #nosec G304 -- adapter resolved the native session path
	if err != nil {
		return Checkpoint{}, fmt.Errorf("checkpoint native session store %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return Checkpoint{}, fmt.Errorf("checkpoint native session store %s: %w", path, err)
	}
	if info.IsDir() {
		return Checkpoint{}, fmt.Errorf("checkpoint native session store %s: is a directory", path)
	}
	offset, err := jsonlCheckpointOffset(file, info.Size())
	if err != nil {
		return Checkpoint{}, fmt.Errorf("checkpoint native session store %s: %w", path, err)
	}
	return Checkpoint{Artifact: path, Offset: offset}, nil
}

func jsonlCheckpointOffset(file *os.File, size int64) (int64, error) {
	const chunkSize int64 = 64 * 1024
	for end := size; end > 0; {
		start := max(end-chunkSize, 0)
		chunk := make([]byte, end-start)
		if _, err := file.ReadAt(chunk, start); err != nil && err != io.EOF {
			return 0, err
		}
		if index := bytes.LastIndexByte(chunk, '\n'); index >= 0 {
			return start + int64(index) + 1, nil
		}
		end = start
	}
	return 0, nil
}

func waitForSemanticRecord(ctx context.Context, after Checkpoint, path string, semantic func([]byte) bool) error {
	if err := validateCheckpoint(after, path); err != nil {
		return err
	}
	return pollForCommittedTurn(ctx, path, func() (bool, error) {
		file, err := os.Open(path) // #nosec G304 -- adapter resolved the native session path
		if err != nil {
			return false, err
		}
		defer func() { _ = file.Close() }()
		if _, err := file.Seek(after.Offset, io.SeekStart); err != nil {
			return false, err
		}
		decoder := json.NewDecoder(file)
		for {
			var record json.RawMessage
			if err := decoder.Decode(&record); err != nil {
				if err == io.EOF || err == io.ErrUnexpectedEOF {
					return false, nil
				}
				return false, err
			}
			if semantic(record) {
				return true, nil
			}
		}
	})
}

func validateCheckpoint(after Checkpoint, artifact string) error {
	if after.Artifact == "" {
		return fmt.Errorf("durability checkpoint has no inspected artifact")
	}
	if after.Artifact != artifact {
		return fmt.Errorf("durability checkpoint artifact changed from %q to %q", after.Artifact, artifact)
	}
	return nil
}

func pollForCommittedTurn(ctx context.Context, artifact string, inspect func() (bool, error)) error {
	return pollForCommittedTurnWithBackoff(ctx, artifact, durabilityPollInterval, durabilityPollInterval, inspect)
}

func pollForCommittedTurnWithBackoff(
	ctx context.Context,
	artifact string,
	initialDelay time.Duration,
	maxDelay time.Duration,
	inspect func() (bool, error),
) error {
	delay := initialDelay
	var lastErr error
	for {
		committed, err := inspect()
		if err != nil && errors.Is(err, exec.ErrNotFound) {
			// A missing inspection binary (e.g. sqlite3) cannot resolve by
			// waiting; fail fast instead of polling until the deadline.
			return fmt.Errorf("wait for committed turn in %s: %w", artifact, err)
		}
		lastErr = err
		if committed {
			return nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			if lastErr != nil {
				return fmt.Errorf("wait for committed turn in %s after inspection error %v: %w", artifact, lastErr, ctx.Err())
			}
			return fmt.Errorf("wait for committed turn in %s: %w", artifact, ctx.Err())
		case <-timer.C:
		}
		delay = min(delay*2, maxDelay)
	}
}
