package model

import "sync"

type FailureKind string

const (
	FailureInfrastructure FailureKind = "infrastructure"
	FailureStep           FailureKind = "step"
	// FailureQuota is an agent that stopped on its account's usage limit
	// (E4). Like an infrastructure failure, its crash record is the origin.
	FailureQuota FailureKind = "quota"
	// FailurePermission is a read-only step that wrote to the worktree, or
	// ran with tools able to (P7). No continue_on_failure, warn_on_failure or
	// warn_on_quota tolerates it: the run never goes on past the write.
	FailurePermission FailureKind = "permission_violation"
	// FailureModel is an agent whose CLI refused the model its role is pinned
	// to (#93). Like an infrastructure failure, its crash record is the
	// origin. No flow control tolerates it, and no loop, replay or repair
	// runs the step again on that model: the run fails, with the resume that
	// pins the role to another model (J5.3).
	FailureModel FailureKind = "model_refused"
)

type StepFailure struct {
	Kind   FailureKind
	Origin *CrashRecord
}

// CrashFailure is the failure an agent crash leaves: quota when its adapter
// classified it as quota, a refused model when it classified it so,
// otherwise infrastructure.
func CrashFailure(origin *CrashRecord) StepFailure {
	switch {
	case origin != nil && origin.Quota != nil:
		return StepFailure{Kind: FailureQuota, Origin: origin}
	case origin != nil && origin.ModelRefused != nil:
		return StepFailure{Kind: FailureModel, Origin: origin}
	}
	return StepFailure{Kind: FailureInfrastructure, Origin: origin}
}

// FromCrash reports whether the failure came from an agent crash, so its
// origin is a crash record.
func (k FailureKind) FromCrash() bool {
	return k == FailureInfrastructure || k == FailureQuota || k == FailureModel
}

// ModelRefusal is what an adapter found in a failed agent turn whose CLI
// refused the model it was given (#93): the role the step ran as, the model
// and the CLI's own words.
type ModelRefusal struct {
	Role     string `json:"role,omitempty"`
	Model    string `json:"model"`
	Evidence string `json:"evidence,omitempty"`
}

// Quota is what an adapter's quota classifier found in a failed agent turn
// (E4).
type Quota struct {
	// Structured is true when the CLI reported the limit in a structured
	// field. Only a structured signal may switch accounts; a text-only match
	// stops the run (ADR-008).
	Structured bool `json:"structured"`
	// ResetsAt is when the limit resets, in Unix seconds, or 0 when unknown.
	ResetsAt int64 `json:"resetsAt,omitempty"`
	// Evidence names the signal, for the failure message.
	Evidence string `json:"evidence,omitempty"`
}

type PreviousStepRecord struct {
	Outcome       string      `json:"outcome"`
	FailureKind   FailureKind `json:"failureKind,omitempty"`
	CrashObserved bool        `json:"crashObserved,omitempty"`
}

type CrashRecord struct {
	StepID   string           `json:"stepId"`
	Prefix   string           `json:"prefix"`
	Path     []NestingSegment `json:"path"`
	Attempt  int              `json:"attempt"`
	ExitCode *int             `json:"exitCode,omitempty"`
	Error    string           `json:"error,omitempty"`
	Stderr   string           `json:"stderr,omitempty"`
	// ExecutionSessionID is the ProdCaptain execution (one per start or resume),
	// not the agent CLI session; AgentSessionID carries that when known.
	ExecutionSessionID string `json:"executionSessionId"`
	AgentSessionID     string `json:"agentSessionId,omitempty"`
	// Quota is set when the adapter classified the failure as quota.
	Quota *Quota `json:"quota,omitempty"`
	// ModelRefused is set when the adapter classified the failure as the
	// CLI refusing the step's model.
	ModelRefused *ModelRefusal `json:"modelRefused,omitempty"`
}

type CrashLedger struct {
	mu      sync.Mutex
	records []CrashRecord
}

func NewCrashLedger() *CrashLedger { return &CrashLedger{} }

func (l *CrashLedger) Add(record *CrashRecord) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, *record)
}

func (l *CrashLedger) Restore(records []CrashRecord) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append([]CrashRecord(nil), records...)
}

func (l *CrashLedger) Records() []CrashRecord {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]CrashRecord(nil), l.records...)
}

func (l *CrashLedger) ObservedUnder(path []NestingSegment) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.records {
		if crashPathMatches(l.records[i].Path, path) {
			return true
		}
	}
	return false
}

func (l *CrashLedger) PruneReexecuted(path []NestingSegment, sessionID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.records[:0]
	for i := range l.records {
		if l.records[i].ExecutionSessionID == sessionID || !crashPathMatches(l.records[i].Path, path) {
			kept = append(kept, l.records[i])
		}
	}
	l.records = kept
}

func (l *CrashLedger) FindPrefix(prefix string) *CrashRecord {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.records) - 1; i >= 0; i-- {
		if l.records[i].Prefix == prefix {
			record := l.records[i]
			return &record
		}
	}
	return nil
}

func crashPathMatches(recordPath, query []NestingSegment) bool {
	if len(recordPath) < len(query) {
		return false
	}
	for i, want := range query {
		got := recordPath[i]
		if got.StepID != want.StepID {
			return false
		}
		if want.Iteration != nil && (got.Iteration == nil || *got.Iteration != *want.Iteration) {
			return false
		}
		if want.RepairAttempt != nil && (got.RepairAttempt == nil || *got.RepairAttempt != *want.RepairAttempt) {
			return false
		}
		if want.SubWorkflowName != "" && got.SubWorkflowName != want.SubWorkflowName {
			return false
		}
	}
	return true
}
