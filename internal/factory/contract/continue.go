package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// ContinueName is the built-in that continues the run an approval unblocked.
const ContinueName = "contract.continue"

// ContinueFile is what contract.continue records in the run folder: the run
// it was to continue, whether it did, and why.
const ContinueFile = "contract-continue.json"

// Continued is ContinueFile.
type Continued struct {
	For       string `json:"for"`
	Continued bool   `json:"continued"`
	Status    string `json:"status,omitempty"`
	Line      string `json:"line"`
}

// ReadContinued reads what contract.continue recorded in the run folder dir;
// ok is false when it hasn't run.
func ReadContinued(dir string) (Continued, bool, error) {
	var c Continued
	data, err := os.ReadFile(filepath.Join(dir, ContinueFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	return c, true, json.Unmarshal(data, &c)
}

// continueRun is contract.continue, after the contracts gate of an
// approve-contracts run with for=<run> (J11.3): it resumes that run, which
// runs its contract check again. The approval is already recorded, so it
// stays when the run can't continue. It does nothing when with.for is empty,
// or the run is no longer blocked on contract approvals, and says so. A
// resume that fails fails the step, with why and the run's own next action.
//
// It writes <run>/contract-continue.json (Continued). Captures: continued
// (true or false).
func (r *run) continueRun(_ context.Context) (steps.Result, error) {
	id := strings.TrimSpace(r.in.With["for"])
	c := Continued{For: id}
	done := func() (steps.Result, error) {
		if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, ContinueFile), c); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.OK(), Output: c, Captures: map[string]string{"continued": fmt.Sprint(c.Continued)}}, nil
	}
	if id == "" {
		c.Line = "The documents are approved. No run was waiting for them."
		return done()
	}
	dir, err := runs.Find(r.home, id)
	if err != nil {
		c.Line = fmt.Sprintf("The documents are approved, but run %s can't be found, so nothing continued: %v.", id, err)
		return done()
	}
	info, err := runs.Status(dir)
	if err != nil {
		return steps.Result{}, err
	}
	c.Status = info.Status
	if info.Status != string(model.ParkBlocked) || len(Approvable(info.Park)) == 0 && len(Linked(info.Park)) == 0 {
		c.Line = fmt.Sprintf("The documents are approved. Run %s is %s, no longer blocked on contract approvals, so nothing more was needed.", id, info.Status)
		return done()
	}
	// The run's driver starts detached, as `prodcaptain resume` starts it.
	after, err := runs.Resume(dir, runs.LaunchOptions{})
	if err != nil {
		c.Line = fmt.Sprintf("The documents are approved, but run %s could not continue: %v.", id, err)
		if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, ContinueFile), c); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.Failed(c.Line, "check it with `prodcaptain status "+id+"`, then resume it with `prodcaptain resume "+id+"`"), Output: c}, nil
	}
	c.Continued, c.Status = true, after.Status
	c.Line = fmt.Sprintf("The documents are approved, and run %s continues: it checks its contracts again.", id)
	return done()
}

// RunApproved are the documents the run in dir approved at its contracts
// gate (#190): the ones its manifest lists, the copy in the run folder at
// the sha256 the run's approval names. ok is false when the run approved
// nothing, or its manifest is no longer the one it approved.
func RunApproved(dir string) (docs []ManifestDoc, a Approval, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(dir, RunApproval)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, a, false, nil
	}
	if err != nil {
		return nil, a, false, err
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, a, false, fmt.Errorf("%s: %w", filepath.Join(dir, RunApproval), err)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, ManifestFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, a, false, nil
	}
	if err != nil {
		return nil, a, false, err
	}
	if a.Gate != Gate || a.Decision != "approve" || SHA256(manifest) != a.SHA256 {
		return nil, a, false, nil
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, a, false, fmt.Errorf("%s: %w", filepath.Join(dir, ManifestFile), err)
	}
	return m.Docs, a, true, nil
}
