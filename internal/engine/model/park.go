package model

import (
	"slices"
	"sync"
)

// ParkKind says what a parked run waits for.
type ParkKind string

// The park kinds (SA, Runtime model rule 3).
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
}

// NewHaltState returns the halt state of a run that stops after the leaf at
// stopAfter, a path of step IDs; nil or empty means no nested stop.
func NewHaltState(stopAfter []string) *HaltState {
	return &HaltState{stopAfter: slices.Clone(stopAfter)}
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
