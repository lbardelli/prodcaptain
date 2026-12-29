// Package steps holds the registry types for built-in steps: the Outcome a
// built-in returns, its Result, the Func signature and Register.
//
// Each built-in is registered by the package that owns its logic (mostly
// internal/factory/<concern>), and internal/app calls those packages'
// Register functions at start. This package imports none of them, so there is
// no import cycle.
package steps

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
)

// Status is the kind of outcome a built-in returns.
type Status string

// The three outcomes a built-in can return.
const (
	StatusOK      Status = "ok"
	StatusFailed  Status = "failed"
	StatusBlocked Status = "blocked"
)

// Park kinds a built-in may give a blocked outcome. A blocked outcome parks
// the run; ParkBlocked is the default, and a gate or form step names its own.
const (
	ParkBlocked  = "blocked"
	ParkApproval = "approval"
	ParkForm     = "form"
)

// Outcome is what a built-in decided. Failed and blocked outcomes carry a
// reason and the next action a person should take. An ok outcome may carry a
// reason too, a note of something the built-in did that the run's events and
// driver log should show, such as a branch it moved.
type Outcome struct {
	Status Status `json:"status"`
	Reason string `json:"reason,omitempty"`
	Next   string `json:"next,omitempty"`
	// ParkKind names the park of a blocked outcome: ParkBlocked (the default
	// when empty), ParkApproval for a gate or ParkForm for a question.
	ParkKind string `json:"park_kind,omitempty"`
}

// OK is the outcome of a built-in that did its work.
func OK() Outcome { return Outcome{Status: StatusOK} }

// Failed is the outcome of a built-in whose work failed.
func Failed(reason, next string) Outcome {
	return Outcome{Status: StatusFailed, Reason: reason, Next: next}
}

// Blocked is the outcome of a built-in that found a blocker: the run parks
// until a person fixes the cause and resumes, which re-runs the step.
func Blocked(reason, next string) Outcome {
	return Outcome{Status: StatusBlocked, Reason: reason, Next: next}
}

// Result is a built-in's typed result. Output is written as the step's JSON
// result. Captures are its scalar fields as a flat string map, which the
// workflow captures for conditions.
type Result struct {
	Outcome  Outcome
	Output   any
	Captures map[string]string
}

// Input is what the engine passes a built-in: its interpolated with: values
// and where the step runs. RunDir is the run folder, whose name is the run
// ID; it is empty outside a run.
type Input struct {
	StepID string
	// Path is the step's IDs from the top of the workflow, as the run's
	// status names its step (review/challenge): a step ID is unique only in
	// its own scope.
	Path        string
	With        map[string]string
	WorkingDir  string
	ProjectRoot string
	RunDir      string
}

// RunID is the ID of the run whose folder is RunDir, or "" outside a run.
func (in Input) RunID() string {
	if in.RunDir == "" {
		return ""
	}
	return filepath.Base(in.RunDir)
}

// AbandonThenRerun is the next action that starts the run's workflow again.
// The run may hold its worktree's claim, which would park a rerun behind it,
// so the run ends first, which releases the claim.
func (in Input) AbandonThenRerun() string {
	return "end the run with `prodcaptain abandon " + in.RunID() + "`, then run it again with `prodcaptain rerun " + in.RunID() + "`"
}

// Func is a built-in step. An error means the built-in could not decide an
// outcome; the step then fails.
type Func func(ctx context.Context, in Input) (Result, error)

// nameRe matches a versioned built-in name: a dotted family and name, with
// "@<n>" (n >= 2) for each later contract version, as in deliver.commit@2.
var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+(@([2-9]|[1-9][0-9]+))?$`)

var (
	mu       sync.RWMutex
	registry = map[string]Func{}
)

// ValidName reports whether name is a well-formed versioned built-in name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Register adds a built-in under its versioned name. It panics on a malformed
// name, a nil function or a name already registered: each is a programming
// error found at start.
func Register(name string, fn Func) {
	if !ValidName(name) {
		panic(fmt.Sprintf("steps: invalid built-in name %q", name))
	}
	if fn == nil {
		panic(fmt.Sprintf("steps: nil function for built-in %q", name))
	}
	mu.Lock()
	defer mu.Unlock()
	if _, exists := registry[name]; exists {
		panic(fmt.Sprintf("steps: built-in %q registered twice", name))
	}
	registry[name] = fn
}

// Lookup returns the built-in registered under name.
func Lookup(name string) (Func, bool) {
	mu.RLock()
	defer mu.RUnlock()
	fn, ok := registry[name]
	return fn, ok
}

// Names returns every registered built-in name, sorted.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
