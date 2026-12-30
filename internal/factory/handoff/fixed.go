package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// FixedFile is the run folder's record of what `prodcaptain setup --fix
// --for=<run>` changed for a run blocked by its agent (#357): the agent
// step that runs again is told, in its prompt, what is different now.
const FixedFile = "setup-fixed.json"

// Fixed is what a setup fix changed for a blocked agent step.
type Fixed struct {
	// Agent is the agent step that runs again, by its step IDs from the top
	// of the workflow (Rerun.Agent): only that step's prompt shows the note.
	Agent string `json:"agent"`
	// Reason is what the agent said it couldn't run.
	Reason string `json:"reason"`
	// Changes are the repairs and answers that made it possible, one line each.
	Changes []string `json:"changes"`
}

// WriteFixed records what the fix changed, for the agent step's next prompt.
func WriteFixed(runDir string, f Fixed) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(runDir, FixedFile), append(data, '\n'), 0o600)
}

// ReadFixed reads the record; ok is false when there is none.
func ReadFixed(runDir string) (f Fixed, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, FixedFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return f, false, nil
	}
	if err != nil {
		return f, false, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return f, false, fmt.Errorf("%s: %w", filepath.Join(runDir, FixedFile), err)
	}
	return f, true, nil
}

// ClearFixed removes the record once a prompt told the agent.
func ClearFixed(runDir string) error {
	err := os.Remove(filepath.Join(runDir, FixedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// For reports whether the prompt step at stepPath is the one the record was
// written for: it sits in the same scope as the agent step that runs again.
func (f Fixed) For(stepPath string) bool {
	return f.Agent != "" && path.Dir(f.Agent) == path.Dir(stepPath)
}

// Note is what the agent step's new session is told: what it couldn't run,
// and what changed since.
func (f Fixed) Note() string {
	text := "Your earlier session stopped as blocked: " + f.Reason + "\n\nProdCaptain's setup fix has since changed:\n"
	for _, c := range f.Changes {
		text += "- " + c + "\n"
	}
	return text + "\nYour edits are kept in the worktree: don't redo them. Run again what you couldn't run, then finish the step."
}
