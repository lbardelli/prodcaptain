package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"prodcaptain/internal/engine/model"
)

// RetryFile is the run folder's record of an invalid handoff that goes back
// to the agent step that wrote it (#175): handoff.validate writes it, the
// resume that sends the handoff back counts it, prompt.compose shows it to
// the agent, and a valid handoff removes it.
const RetryFile = "handoff-retry.json"

// maxShown is how much of an invalid handoff the record keeps to show the
// agent again: a handoff is a few kilobytes.
const maxShown = 64 << 10

// Retry is an invalid handoff waiting for its agent step.
type Retry struct {
	// Agent is the agent step that wrote it, by its step IDs from the top of
	// the workflow, as the run's status names a step.
	Agent string `json:"agent"`
	// Path is where the agent writes its handoff, relative to the worktree.
	Path string `json:"path"`
	// Errors is what is wrong with it; Handoff, what it held, "" when the
	// agent wrote none.
	Errors  string `json:"errors"`
	Handoff string `json:"handoff"`
	// Sent is how many times it has gone back to the agent step. Only the
	// first invalid handoff goes back on its own; after that, a person sends
	// it (resume --fix-handoff).
	Sent int `json:"sent"`
}

// Park is what handoff.validate's blocked outcome records for an invalid
// handoff, as the run's park data.
type Park struct {
	InvalidHandoff *Retry `json:"invalid_handoff"`
}

// Rerun is a valid handoff with status blocked whose agent step runs again on
// resume (#182): the blocker, such as a profile that maps no contract roles,
// is fixed outside the run, and the agent's step then starts over from the
// steps that compose its prompt, with the project's current profile, as
// resume --fix-handoff sends an invalid handoff back (#175). The run keeps
// every step before them.
type Rerun struct {
	// Agent is the agent step, by its step IDs from the top of the workflow;
	// Reason is the agent's.
	Agent  string `json:"agent"`
	Reason string `json:"reason"`
}

// BlockedPark is what handoff.validate's blocked outcome records for a valid
// handoff with status blocked, as the run's park data: the handoff, and its
// Rerun when its agent step runs again on resume.
type BlockedPark struct {
	Handoff
	Rerun *Rerun `json:"rerun,omitempty"`
}

// RerunOf is the rerun the park p records, if it is a blocked handoff whose
// agent step runs again on resume.
func RerunOf(p *model.Park) (Rerun, bool) {
	if p == nil || p.Kind != model.ParkBlocked || p.Data == nil {
		return Rerun{}, false
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return Rerun{}, false
	}
	var park struct {
		Rerun *Rerun `json:"rerun"`
	}
	if json.Unmarshal(data, &park) != nil || park.Rerun == nil || park.Rerun.Agent == "" {
		return Rerun{}, false
	}
	return *park.Rerun, true
}

// Pending is the invalid handoff the park p records, if it is one.
func Pending(p *model.Park) (Retry, bool) {
	if p == nil || p.Kind != model.ParkBlocked || p.Data == nil {
		return Retry{}, false
	}
	// The park's data comes back from state.json as a map.
	data, err := json.Marshal(p.Data)
	if err != nil {
		return Retry{}, false
	}
	var park Park
	if json.Unmarshal(data, &park) != nil || park.InvalidHandoff == nil || park.InvalidHandoff.Agent == "" {
		return Retry{}, false
	}
	return *park.InvalidHandoff, true
}

// ReadRetry reads the run folder's record of an invalid handoff; ok is false
// when there is none.
func ReadRetry(runDir string) (r Retry, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, RetryFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, false, fmt.Errorf("%s: %w", filepath.Join(runDir, RetryFile), err)
	}
	return r, true, nil
}

// SendBack counts one more sending of the run's invalid handoff back to the
// agent step that wrote it, and returns the record. With none, it is an
// error: there is nothing to send.
func SendBack(runDir string) (Retry, error) {
	r, ok, err := ReadRetry(runDir)
	if err != nil {
		return r, err
	}
	if !ok {
		return r, errors.New("the run records no invalid handoff to send back to its agent")
	}
	r.Sent++
	return r, writeRetry(runDir, r)
}

// ClearRetry removes the run folder's record of an invalid handoff, if there
// is one.
func ClearRetry(runDir string) error {
	if err := os.Remove(filepath.Join(runDir, RetryFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func writeRetry(runDir string, r Retry) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(runDir, RetryFile), data)
}

// agentPath is the full path of the agent step id, a sibling of the step at
// stepPath.
func agentPath(stepPath, id string) string {
	if dir := path.Dir(stepPath); stepPath != "" && dir != "." {
		return path.Join(dir, id)
	}
	return id
}

// shown is what of an invalid handoff the record keeps.
func shown(data []byte) string {
	if len(data) > maxShown {
		return string(data[:maxShown]) + "\n[cut at 64 KiB]"
	}
	return string(data)
}

// Note is what the prompt of an agent step whose handoff was invalid adds,
// so its new session knows what to fix. A read-only role answers with its
// handoff; an edit role writes it again, and checks it.
func (r Retry) Note(readOnly bool) string {
	text := "Your handoff from this step's earlier session was invalid:\n" + r.Errors + "\n\n"
	if r.Handoff == "" {
		text += "That session wrote no handoff.\n\n"
	} else {
		text += "It held:\n\n```\n" + r.Handoff + "\n```\n\n"
	}
	if readOnly {
		return text + "Answer again with a valid handoff, per the handoff schema above."
	}
	return text + "ProdCaptain removed it before this session. The worktree keeps that session's other\n" +
		"files: don't redo work they already hold. Write the handoff again at " + r.Path + ",\n" +
		"per the handoff schema above, and check it as the output rules say before you end."
}
