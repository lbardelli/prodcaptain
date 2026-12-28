package runs

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/steps"
)

// ErrSnapshotUnsupported refuses to resume a run whose snapshot this binary
// can't run: a workflow the run runs names a built-in this release no longer
// registers, as a release that drops a snapshot from the support window does
// (ADR-003, J5.3). Nothing is changed, so the version that started the run
// can still resume it.
var ErrSnapshotUnsupported = errors.New("the run's snapshot is no longer supported")

// errUnknownBuiltin is a problem Prevalidate finds: a step names a built-in
// the registry doesn't have.
var errUnknownBuiltin = errors.New("unknown builtin")

// Prevalidate checks the workflow at path, and each sub-workflow it runs, as
// a run loads them from its snapshot (loader.LoadWorkflow), and checks that
// every built-in they name is in this binary's registry. It returns each
// problem found: a workflow that doesn't load, and each step whose built-in
// the registry doesn't have.
func Prevalidate(path string) []error {
	return prevalidate(path, false, map[string]bool{})
}

func prevalidate(path string, sub bool, seen map[string]bool) []error {
	if seen[path] {
		return nil
	}
	seen[path] = true
	w, err := loader.LoadWorkflow(path, loader.Options{IsSubWorkflow: sub})
	if err != nil {
		return []error{fmt.Errorf("%s: %w", filepath.Base(path), err)}
	}
	var errs []error
	var walk func([]model.Step)
	walk = func(list []model.Step) {
		for i := range list {
			s := &list[i]
			if s.Builtin != "" {
				if _, ok := steps.Lookup(s.Builtin); !ok {
					errs = append(errs, fmt.Errorf("%s: step %s: %w %s", filepath.Base(path), s.ID, errUnknownBuiltin, s.Builtin))
				}
			}
			if s.Workflow != "" {
				errs = append(errs, prevalidate(loader.ResolveRelativeWorkflowPath(path, s.Workflow), true, seen)...)
			}
			walk(s.Steps)
		}
	}
	walk(w.Steps)
	return errs
}

// checkSnapshot refuses, with ErrSnapshotUnsupported, to resume the run info
// observed when its snapshot names a built-in this binary doesn't register.
// It reads the run's folder and writes nothing, so a resume checks it before
// it changes anything (J5.3). The refusal names the version that started the
// run, from its run.json, and abandon as the other way out. A run that is
// running, completed or abandoned is left to its own refusal. A workflow that
// doesn't load is left to the engine, which reports it as before.
func checkSnapshot(info Info) error {
	switch info.Status {
	case Running, Completed, Abandoned:
		return nil
	}
	run, err := ReadRun(info.Dir)
	if err != nil {
		return err
	}
	var unknown []string
	for _, problem := range Prevalidate(filepath.Join(info.Dir, stateio.SnapshotDir, filepath.FromSlash(run.WorkflowFile))) {
		if errors.Is(problem, errUnknownBuiltin) {
			unknown = append(unknown, problem.Error())
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	return fmt.Errorf("%w: run %s: this run needs prodcaptain ≤ %s; finish it with that version or abandon it with `prodcaptain abandon %s` (this binary does not have %s)",
		ErrSnapshotUnsupported, run.ID, startedBy(run.Version), run.ID, strings.Join(unknown, "; "))
}

// startedBy is the release run.json records as the run's, as a tag.
func startedBy(version string) string {
	switch {
	case version == "":
		return "the version that started it"
	case version[0] >= '0' && version[0] <= '9':
		return "v" + version
	}
	return version
}
