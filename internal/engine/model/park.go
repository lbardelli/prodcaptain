package model

import (
	"slices"
	"sync"
)

// ParkKind says what a parked run waits for.
type ParkKind string

// The park kinds (architecture, Runtime model).
const (
	ParkApproval ParkKind = "approval"
	ParkForm     ParkKind = "form"
	ParkTerminal ParkKind = "terminal"
	ParkBlocked  ParkKind = "blocked"
	ParkQuota    ParkKind = "quota"
)

// Park is a typed park: the step that parked the run, why, and what a person
// should do next. A parking step ends as aborted, so it stays incomplete and
// resume re-runs it.
type Park struct {
	Kind   ParkKind `json:"kind"`
	Step   string   `json:"step"`
	Reason string   `json:"reason,omitempty"`
	Next   string   `json:"next,omitempty"`
	Data   any      `json:"data,omitempty"`
}

// HaltState is shared by every context of one run. It holds the park a step
// recorded, and the nested leaf after which the run stops (change E3).
type HaltState struct {
	mu          sync.Mutex
	park        *Park
	stopAfter   []string
	stopReached bool
	// untilLoops is the part of a resume's nested --until check that waits for
	// the for-each loops on the leaf's path to match their files again.
	untilLoops   UntilLoopCheck
	untilRefused bool
	// until is the path of the --until step, top-level or nested, and
	// untilRan whether it ran and succeeded in this invocation: a skipped
	// leaf, or one a loop never reached, reaches the stop without running.
	until    []string
	untilRan bool
}

// UntilLoopCheck is a resume's nested --until check that only the run can
// finish. A for-each loop matches its files again when resume re-enters it, so
// the saved position alone can't say whether the leaf is still reachable.
type UntilLoopCheck struct {
	// Loops are the depths, in the --until path, of the resumed for-each loops
	// on the path, outermost first.
	Loops []int
	// Passed is true when the saved position is past the leaf in the saved
	// iteration of every loop on the path.
	Passed bool
}

// LoopReach says what a resumed for-each loop's current matches leave of the
// iteration it saved.
type LoopReach int

// The reaches of a resumed for-each loop.
const (
	// LoopReachSame: the saved iteration continues and is the loop's last.
	LoopReachSame LoopReach = iota
	// LoopReachMore: the saved iteration restarts (its file changed) or a
	// later iteration runs, so the loop reaches the leaf again.
	LoopReachMore
	// LoopReachGone: the saved iteration no longer exists, so none runs.
	LoopReachGone
)

// NewHaltState returns the halt state of a run that stops after the leaf at
// stopAfter, a path of step IDs; nil or empty means no nested stop.
func NewHaltState(stopAfter []string) *HaltState {
	return &HaltState{stopAfter: slices.Clone(stopAfter)}
}

// DeferUntilCheck hands the run the for-each loops that decide a resume's
// nested --until check.
func (h *HaltState) DeferUntilCheck(check UntilLoopCheck) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.untilLoops = UntilLoopCheck{Loops: slices.Clone(check.Loops), Passed: check.Passed}
}

// ResolveResumedLoop applies the reach of the resumed for-each loop at path
// to a deferred --until check. It returns true when the leaf can no longer be
// reached, so the loop must start nothing and the run refuses the --until.
func (h *HaltState) ResolveResumedLoop(path []string, reach LoopReach) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	loops := h.untilLoops.Loops
	if len(loops) == 0 || len(path) != loops[0]+1 || len(path) > len(h.stopAfter) || !slices.Equal(path, h.stopAfter[:len(path)]) {
		return false
	}
	switch reach {
	case LoopReachMore:
		h.untilLoops.Loops = nil
	case LoopReachGone:
		h.untilLoops.Loops = nil
		h.untilRefused = true
	default:
		h.untilLoops.Loops = loops[1:]
		h.untilRefused = len(h.untilLoops.Loops) == 0 && h.untilLoops.Passed
	}
	return h.untilRefused
}

// UntilRefused reports whether a resumed for-each loop found the --until leaf
// already passed and the run stopped before starting any step.
func (h *HaltState) UntilRefused() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.untilRefused
}

// SetPark records the park of the step that is parking the run.
func (h *HaltState) SetPark(p Park) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.park = &p
}

// Park returns the recorded park, or nil when the run did not park.
func (h *HaltState) Park() *Park {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.park == nil {
		return nil
	}
	p := *h.park
	return &p
}

// LeafCompleted marks the stop as reached when path is the stop-after leaf.
func (h *HaltState) LeafCompleted(path []string) {
	if h == nil || len(h.stopAfter) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.Equal(path, h.stopAfter) {
		h.stopReached = true
	}
}

// WatchUntil names the --until step, as a path of step IDs, whose run
// UntilRan reports.
func (h *HaltState) WatchUntil(path []string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.until = slices.Clone(path)
}

// LeafSucceeded records that the leaf step at path ran and succeeded.
func (h *HaltState) LeafSucceeded(path []string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.until) > 0 && slices.Equal(path, h.until) {
		h.untilRan = true
	}
}

// UntilRan reports whether the --until step ran and succeeded, rather than
// being skipped or never reached.
func (h *HaltState) UntilRan() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.untilRan
}

// StopReached reports whether the stop-after leaf has completed, so no further
// step may start.
func (h *HaltState) StopReached() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopReached
}
