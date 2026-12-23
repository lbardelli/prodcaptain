package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// SelectionRecord is where project-intake --greenfield records the operator's
// greenfield decision, relative to the worktree root.
const SelectionRecord = ".factory/inception/selection.json"

// GreenfieldRefusal is a refused greenfield guard: the stop message for the
// profile, and why.
type GreenfieldRefusal struct {
	ProfileID string
	Reason    string
}

// Error is the stop message the skills show.
func (e *GreenfieldRefusal) Error() string {
	id := e.ProfileID
	if id == "" {
		id = "<unknown>"
	}
	return fmt.Sprintf("no greenfield selection for %s: run /project-intake --greenfield for a new project, or /onboard-project for an existing one", id)
}

var fullCommitID = regexp.MustCompile(`\A([0-9a-f]{40}|[0-9a-f]{64})\z`)

// selectionFields are the fields of a selection record, each a string with
// something besides white space.
var selectionFields = []string{"profile_id", "worktree", "starting_commit", "mode", "approver", "decided_at"}

// Greenfield is the greenfield guard of the inception skills: the port of
// project-intake's greenfield-guard.sh, behind `prodcaptain guard greenfield`.
// Run in the worktree root dir with the profile's path, it passes only when
// the selection record there records a greenfield decision for this profile
// and worktree whose starting commit is an ancestor of HEAD. Anything else is
// a *GreenfieldRefusal.
func Greenfield(ctx context.Context, dir, profilePath string) error {
	id := profileID(profilePath)
	stop := func(format string, args ...any) error {
		return &GreenfieldRefusal{ProfileID: id, Reason: fmt.Sprintf(format, args...)}
	}
	if info, err := os.Stat(profilePath); profilePath == "" || err != nil || !info.Mode().IsRegular() {
		return stop("no profile file given")
	}
	data, err := os.ReadFile(filepath.Join(dir, SelectionRecord))
	if err != nil {
		return stop("no %s", SelectionRecord)
	}
	record, ok := selection(data)
	if !ok {
		return stop("%s is not a record with every field", SelectionRecord)
	}
	if record["mode"] != "greenfield" {
		return stop("mode is not greenfield")
	}
	if record["profile_id"] != declaredID(profilePath) {
		return stop("the record is for another profile")
	}
	top, err := gitIn(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return stop("not in a git worktree")
	}
	if record["worktree"] != top {
		return stop("the record is for another worktree")
	}
	// A full object ID only: a name such as HEAD would move with the branch.
	start := record["starting_commit"]
	if !fullCommitID.MatchString(start) {
		return stop("starting_commit is not a full commit ID")
	}
	if _, err := gitIn(ctx, dir, "merge-base", "--is-ancestor", start, "HEAD"); err != nil {
		return stop("starting commit is not an ancestor of HEAD")
	}
	return nil
}

// selection reads a record that is one JSON object whose every field is a
// string with something besides white space.
func selection(data []byte) (map[string]string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false // more than one document
	}
	out := map[string]string{}
	for _, k := range selectionFields {
		s, ok := raw[k].(string)
		if !ok || strings.TrimFunc(s, unicode.IsSpace) == "" {
			return nil, false
		}
		out[k] = s
	}
	return out, true
}

// declaredID is the profile's id, or "" when it has none.
func declaredID(profilePath string) string {
	var p struct {
		ID any `json:"id"`
	}
	data, err := os.ReadFile(profilePath)
	if err != nil || json.Unmarshal(data, &p) != nil {
		return ""
	}
	if s, ok := p.ID.(string); ok {
		return s
	}
	return ""
}

// profileID names the profile in the stop message: its id, else its file
// name without .json.
func profileID(profilePath string) string {
	if profilePath == "" {
		return ""
	}
	if id := declaredID(profilePath); id != "" {
		return id
	}
	return strings.TrimSuffix(filepath.Base(profilePath), ".json")
}

// gitIn runs git in dir and returns its stdout without the final newline.
func gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- git with fixed options.
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}
