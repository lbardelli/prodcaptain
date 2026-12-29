package runs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/engine/stateio"
)

// TargetFile is the branch a run delivers to when it isn't the profile's
// github.base_branch, in its run folder: a milestone run's release-candidate
// branch, which the milestone run and each of its children target (J3b.9,
// ADR-028).
const TargetFile = "target.json"

// Target is TargetFile: the branch, and the milestone run that chose it.
type Target struct {
	Branch string `json:"branch"`
	By     string `json:"by"`
}

// recordTarget writes target, unless it is nil, into the folder of the run
// being built in dir.
func recordTarget(dir string, target *Target) error {
	if target == nil {
		return nil
	}
	return WriteTarget(dir, target.Branch, target.By)
}

// ReadTarget reads the TargetFile of the run in runDir; nil when it has none.
func ReadTarget(runDir string) (*Target, error) {
	data, err := os.ReadFile(filepath.Join(runDir, TargetFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t Target
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(runDir, TargetFile), err)
	}
	if strings.TrimSpace(t.Branch) == "" {
		return nil, fmt.Errorf("%s names no branch", filepath.Join(runDir, TargetFile))
	}
	return &t, nil
}

// WriteTarget records branch as the run in runDir's target, chosen by the
// milestone run by.
func WriteTarget(runDir, branch, by string) error {
	if strings.TrimSpace(branch) == "" {
		return errors.New("a run's target branch can't be blank")
	}
	return stateio.WriteJSONDurable(filepath.Join(runDir, TargetFile), Target{Branch: branch, By: by})
}

// TargetBranch is the branch the run in runDir delivers to: its TargetFile's,
// else base, the profile's github.base_branch.
func TargetBranch(runDir, base string) (string, error) {
	t, err := ReadTarget(runDir)
	if err != nil || t == nil {
		return base, err
	}
	return t.Branch, nil
}

// The records that name the pull request a run opened or delivered: the
// delivery ledger of the run that opened it, and the issues of a milestone
// run's ledger (deliver.LedgerFile and milestone.LedgerFile, which import
// this package).
const (
	deliveryLedger  = "delivery.json"
	milestoneLedger = "milestone.json"
)

// PRTarget is the branch pull request pr of project must merge into: the one
// the latest run that records it as its own delivers to, whatever base
// GitHub shows for it now; base, the profile's github.base_branch, when no
// run records it. While no run that can be read records it, a record that
// can't be read is an error: it may be the one that does.
func PRTarget(home, project string, pr int, base string) (string, error) {
	all, err := List(home)
	if err != nil {
		return "", err
	}
	var owner *Info
	var unread error
	for i, r := range all {
		if r.Project != project {
			continue
		}
		owns, err := recordsPR(r.Dir, pr)
		if err != nil {
			unread = errors.Join(unread, err)
			continue
		}
		if owns && (owner == nil || r.CreatedAt.After(owner.CreatedAt)) {
			owner = &all[i]
		}
	}
	switch {
	case owner != nil:
		return TargetBranch(owner.Dir, base)
	case unread != nil:
		return "", fmt.Errorf("which run opened pull request #%d can't be told: %w", pr, unread)
	}
	return base, nil
}

// recordsPR tells whether the run in dir records pr as a pull request it
// opened, or as one of its milestone's issues.
func recordsPR(dir string, pr int) (bool, error) {
	type numbered struct {
		Number int `json:"number"`
	}
	for _, name := range []string{deliveryLedger, milestoneLedger} {
		data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the run's own folder
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		var led struct {
			PR    *numbered `json:"pr"`
			Items []struct {
				PR *numbered `json:"pr"`
			} `json:"items"`
		}
		if err := json.Unmarshal(data, &led); err != nil {
			return false, fmt.Errorf("%s: %w", filepath.Join(dir, name), err)
		}
		if led.PR != nil && led.PR.Number == pr {
			return true, nil
		}
		for _, it := range led.Items {
			if it.PR != nil && it.PR.Number == pr {
				return true, nil
			}
		}
	}
	return false, nil
}
