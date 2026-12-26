package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// PinVerifyName is the built-in that checks a run's pins and snapshot.
const PinVerifyName = "pin.verify"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(PinVerifyName, pinVerify)
	})
}

// pinVerify is pin.verify. The snapshot and the pins are written when the run
// is created (ADR-003); this checks that they are still what the run started
// from: the pins can be read, they hold every role, as every run starts with
// all of them pinned, and every pinned role builds an agent; and each
// snapshot file has the sha256 its manifest records, with none missing and
// none added. Any difference fails the step: a run can't be trusted to its
// end on content that changed under it.
func pinVerify(_ context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" {
		return steps.Result{}, errors.New("pin.verify needs a run folder")
	}
	var problems []string
	pins, err := profile.ReadPins(in.RunDir)
	effective := pins.Effective()
	if err != nil {
		problems = append(problems, "the pins: "+err.Error())
	} else {
		for _, role := range slices.Sorted(maps.Keys(profile.Defaults().Roles)) {
			if _, ok := effective.Roles[role]; !ok {
				problems = append(problems, "the pins: role "+role+" is missing")
			}
		}
		if _, err := config.FromPins(effective.Roles); err != nil {
			problems = append(problems, "the pins: "+err.Error())
		}
	}
	manifest, err := ReadManifest(in.RunDir)
	if err != nil {
		problems = append(problems, "the snapshot manifest: "+err.Error())
	} else {
		diffs, err := snapshotDiffs(filepath.Join(in.RunDir, stateio.SnapshotDir), manifest)
		if err != nil {
			return steps.Result{}, err
		}
		problems = append(problems, diffs...)
	}
	if len(problems) > 0 {
		return steps.Result{Outcome: steps.Failed("the run's pins or snapshot changed: "+strings.Join(problems, "; "),
			in.AbandonThenRerun())}, nil
	}

	captures := map[string]string{"files": strconv.Itoa(len(manifest.Files)), "profile_sha256": pins.ProfileSHA256}
	for _, role := range slices.Sorted(maps.Keys(effective.Roles)) {
		captures[role+".provider"] = effective.Roles[role].Provider
	}
	return steps.Result{
		Outcome:  steps.OK(),
		Output:   map[string]any{"roles": effective.Roles, "budgets": effective.Budgets, "profile_sha256": pins.ProfileSHA256, "files": len(manifest.Files)},
		Captures: captures,
	}, nil
}

// SnapshotDiffs lists how the snapshot of the run folder runDir differs from
// its manifest, as pin.verify finds it: a file added, changed, missing, or
// not a regular file.
func SnapshotDiffs(runDir string, m Manifest) ([]string, error) {
	return snapshotDiffs(filepath.Join(runDir, stateio.SnapshotDir), m)
}

// snapshotDiffs lists how the snapshot at dir differs from its manifest.
func snapshotDiffs(dir string, m Manifest) ([]string, error) {
	var diffs []string
	seen := map[string]bool{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if name == ManifestFile {
			return nil
		}
		want, listed := m.Files[name]
		if !listed {
			diffs = append(diffs, name+" was added")
			return nil
		}
		seen[name] = true
		if !e.Type().IsRegular() {
			diffs = append(diffs, name+" is not a regular file")
			return nil
		}
		got, err := fileSHA256(path)
		if err != nil {
			return err
		}
		if got != want {
			diffs = append(diffs, name+" changed")
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the run's snapshot: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Files)) {
		if !seen[name] {
			diffs = append(diffs, name+" is missing")
		}
	}
	return diffs, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- a file of the run's snapshot
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
