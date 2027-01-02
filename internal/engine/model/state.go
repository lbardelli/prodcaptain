package model

import (
	"encoding/json"
	"fmt"
	"time"
)

// NestedStepState tracks execution position within nested workflows/loops.
//
// For a loop step, Iteration is the next iteration index to execute on resume.
// At iteration N start it is set to N; when iteration N completes it advances
// to N+1. When the loop finishes, Iteration equals the total count and
// Completed is true.
type NestedStepState struct {
	StepID            string                   `json:"stepId"`
	SessionIDs        map[string]string        `json:"sessionIds"`
	SessionProfiles   map[string]string        `json:"sessionProfiles,omitempty"`
	CapturedVariables map[string]CapturedValue `json:"capturedVariables"`
	LastSessionStepID string                   `json:"lastSessionStepId,omitempty"`
	// NamedSessions and NamedSessionDecls are only meaningful at the root
	// NestedStepState level (written by runner.writeStepState). Nested entries
	// produced by sub-workflow and loop progress records leave these nil.
	NamedSessions     map[string]string `json:"namedSessions,omitempty"`
	NamedSessionDecls map[string]string `json:"namedSessionDecls,omitempty"`
	// StartedSessions is root-level too: see ExecutionContext.StartedSessions.
	StartedSessions map[string]string `json:"startedSessions,omitempty"`
	// SessionCLIs is root-level too: see ExecutionContext.SessionCLIs.
	SessionCLIs map[string]string `json:"sessionClis,omitempty"`
	Completed   bool              `json:"completed,omitempty"`
	Iteration   *int              `json:"iteration,omitempty"`
	// LoopVar is the binding for the iteration named by Iteration.
	LoopVar            map[string]string           `json:"loopVar,omitempty"`
	Child              *NestedStepState            `json:"child"`
	InteractiveAttempt *InteractiveAttemptMetadata `json:"interactiveAttempt,omitempty"`
	// LastAgent identifies the most recent completed agent execution in this
	// scope by audit prefix and attempt, so it can be rebuilt from the audit
	// log after an interruption between the agent step and a later check.
	LastAgent    *ExecutionRef       `json:"lastAgent,omitempty"`
	PreviousStep *PreviousStepRecord `json:"previousStep,omitempty"`
	// Repair carries the in-progress repair frame for a check in this scope.
	Repair *RepairFrame `json:"repair,omitempty"`
	// Budget is the number of iterations a loop runs with: its max, its
	// max_param value or a for-each loop's match count. Resume reads it to
	// know whether an iteration is left.
	Budget *int `json:"budget,omitempty"`
}

// Repair phase constants, mirroring RepairFrame.Phase.
const (
	RepairPhaseChecking  = "checking"
	RepairPhaseRepairing = "repairing"
	RepairPhaseReplaying = "replaying"
	RepairPhaseFailed    = "failed"
)

// RepairFrame tracks one check's repair lifecycle: which form applies, how
// many attempts have run against its budget, and (for a rerun form) the
// range of captures that must be replayed alongside the target step.
type RepairFrame struct {
	CheckID string `json:"checkId"`
	// OwnerPrefix is the owning check's audit prefix: its scope and its ID.
	// It tells the scope that owns the cycle from a nested scope holding a
	// step with the same ID. A frame saved before it existed lacks it.
	OwnerPrefix string `json:"ownerPrefix,omitempty"`
	// Form is "inline" or "rerun", mirroring model.RepairForm.
	Form   string `json:"form"`
	Target string `json:"target,omitempty"`
	// Phase is one of "checking", "repairing", "replaying", or "failed".
	Phase         string        `json:"phase"`
	Attempts      int           `json:"attempts"`
	Budget        int           `json:"budget"`
	Guarded       *ExecutionRef `json:"guarded,omitempty"`
	RangeCaptures []string      `json:"rangeCaptures,omitempty"`
	// StartedAt is when the owning check's step_start was emitted, so a
	// terminal step_end emitted outside the check's own call (a replay that
	// stops before the check reruns) reports the check's full duration.
	StartedAt             time.Time `json:"startedAt,omitempty"`
	LastAttemptCrashed    bool      `json:"lastAttemptCrashed,omitempty"`
	LastCrashPrefix       string    `json:"lastCrashPrefix,omitempty"`
	CheckBeforeLastRepair bool      `json:"checkBeforeLastRepair,omitempty"`
}

// RewindRequest asks the sequencer to resume execution from an earlier step
// (the rerun target) on behalf of a check's repair attempt.
type RewindRequest struct {
	Target  string `json:"target"`
	CheckID string `json:"checkId"`
}

type InteractiveAttemptMetadata struct {
	ChildPID  int    `json:"child_pid"`
	PGID      int    `json:"pgid"`
	StartTime string `json:"start_time"`
	Socket    string `json:"socket_path"`
}

// CurrentStep can be either a plain string (legacy) or a NestedStepState.
type CurrentStep struct {
	StepID string           // Set when the value is a plain string.
	Nested *NestedStepState // Set when the value is an object.
}

// MarshalJSON encodes CurrentStep as either a string or an object.
func (cs CurrentStep) MarshalJSON() ([]byte, error) {
	if cs.Nested != nil {
		return json.Marshal(cs.Nested)
	}
	return json.Marshal(cs.StepID)
}

// UnmarshalJSON decodes CurrentStep from either a string or an object.
func (cs *CurrentStep) UnmarshalJSON(data []byte) error {
	// Try string first.
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		cs.StepID = s
		cs.Nested = nil
		return nil
	}

	// Try object.
	var ns NestedStepState
	if err := json.Unmarshal(data, &ns); err != nil {
		return err
	}
	cs.Nested = &ns
	cs.StepID = ""
	return nil
}

// RunState is the serialized workflow execution state.
type RunState struct {
	RunID        string            `json:"runId,omitempty"`
	WorkflowFile string            `json:"workflowFile"`
	WorkflowName string            `json:"workflowName"`
	CurrentStep  CurrentStep       `json:"currentStep"`
	Params       map[string]string `json:"params"`
	WorkflowHash string            `json:"workflowHash"`
	// IntakeHandoffContents and IntakeParentRunID are immutable provenance seeded
	// from a frozen intake route and restored unchanged on resume.
	IntakeHandoffContents  string         `json:"intakeHandoffContents,omitempty"`
	IntakeHandoffDelivered bool           `json:"intakeHandoffDelivered,omitempty"`
	IntakeParentRunID      string         `json:"intakeParentRunId,omitempty"`
	AgentOverride          *AgentOverride `json:"agentOverride,omitempty"`
	// Completed is set to true when the workflow has finished successfully.
	// The state file is preserved (not deleted) so the TUI can still display
	// the run's metadata after completion.
	Completed bool `json:"completed,omitempty"`
	// WarningCount is the number of explicit terminal warning origins recorded
	// by a successfully completed workflow.
	WarningCount int `json:"warningCount,omitempty"`
	// RunKind identifies special persisted runs without changing how ordinary
	// callers load them. Empty means an ordinary workflow execution.
	RunKind string `json:"runKind,omitempty"`
	// FailureReason is the classified root failure reason for a failed run.
	FailureReason string `json:"failureReason,omitempty"`
	// FailureNext is the action that resolves that failure, when it is known.
	FailureNext   string        `json:"failureNext,omitempty"`
	FailureKind   FailureKind   `json:"failureKind,omitempty"`
	CrashObserved bool          `json:"crashObserved,omitempty"`
	Crashes       []CrashRecord `json:"crashes,omitempty"`
	// Audit records reciprocal audit linkage. It is intentionally data-only so
	// untagged binaries can safely list and inspect development audit history.
	Audit *AuditMetadata `json:"audit,omitempty"`
	// Lifecycle is ProdCaptain's part of the file. The engine never writes it:
	// stateio.WriteState keeps it as the file holds it, and only
	// stateio.UpdateLifecycle changes it.
	Lifecycle
}

// RunStatus is the status a run's driver records in state.json. A reader
// tells a running run from an interrupted one by the run lock: running with
// no lock held means the driver died.
type RunStatus string

// The recorded statuses.
const (
	StatusRunning   RunStatus = "running"
	StatusParked    RunStatus = "parked" // waiting for a person; Park says why
	StatusStopped   RunStatus = "stopped"
	StatusFailed    RunStatus = "failed"
	StatusCompleted RunStatus = "completed"
	StatusAbandoned RunStatus = "abandoned"
)

// Lifecycle is what the run driver and the run commands record about a run
// around the engine (ADR-002): its status, the park record of a parked run,
// the driver that holds it and the step process groups the driver started.
type Lifecycle struct {
	Status RunStatus `json:"status,omitempty"`
	// StatusReason says why the run failed or stopped, when the engine has no
	// failure reason of its own, such as a driver that could not start.
	StatusReason string `json:"status_reason,omitempty"`
	Park         *Park  `json:"park,omitempty"`
	// Driver is the process that holds the run lock while the run is running.
	Driver *ProcessIdentity `json:"driver,omitempty"`
	// Ending is the driver that has recorded how the run ended and, holding
	// the run lock still, ends the check service and stops what the run
	// started in the project's VM and on its test devices. Stop waits for it
	// rather than signal it.
	Ending *ProcessIdentity `json:"ending,omitempty"`
	// Groups are the step process groups the driver started and has not seen
	// end. After a crash they are the orphans that stop and resume end, each
	// only while its leader's start time still matches.
	Groups []ProcessGroup `json:"groups,omitempty"`
	// PinChangesApplied is how many of the run's pin changes were recorded
	// when the agent of the step that `prodcaptain resume --role` named last
	// started as its role. A step role recorded after them is pending: the
	// step it names runs as it when the run resumes (J5.3). pins.json is its
	// only record, so neither a resume that failed once it had recorded it
	// nor a launch refused before the agent started loses it.
	PinChangesApplied int `json:"pin_changes_applied,omitempty"`
	// AgentRuns is the agent each agent step last started, by its step path:
	// the role it ran as, and the provider and model it ran on. It is what
	// produced the step's current output, which a later pin change does not
	// change until the step runs again (J3.8).
	AgentRuns map[string]AgentRun `json:"agent_runs,omitempty"`
}

// AgentRun is the agent an agent step started: the role it ran as, its CLI,
// and its model, empty when the CLI chose it.
type AgentRun struct {
	Role  string `json:"role"`
	CLI   string `json:"cli"`
	Model string `json:"model,omitempty"`
}

// ProcessIdentity names one process across PID reuse: its PID and its start
// time, as interactive.ReadProcessIdentity reads it.
type ProcessIdentity struct {
	PID       int    `json:"pid"`
	StartTime string `json:"start_time"`
}

// ProcessGroup is one step process group: its leader's identity and the
// group's ID.
type ProcessGroup struct {
	ProcessIdentity
	PGID int `json:"pgid"`
}

// AuditMetadata is the persisted, append-only linkage between a source run
// execution session and its separately-owned audit run.
type AuditMetadata struct {
	SourceRunID     string      `json:"sourceRunId,omitempty"`
	SourceSessionID string      `json:"sourceExecutionSessionId,omitempty"`
	Trigger         string      `json:"trigger,omitempty"`
	Links           []AuditLink `json:"links,omitempty"`
	LifecycleState  string      `json:"lifecycleState,omitempty"`
	Warning         string      `json:"warning,omitempty"`
}

// AuditLink is a source-side reservation or a reciprocal audit-side link.
type AuditLink struct {
	AuditRunID         string `json:"auditRunId"`
	ExecutionSessionID string `json:"executionSessionId"`
	Trigger            string `json:"trigger"`
	State              string `json:"state"`
	SnapshotPath       string `json:"snapshotPath,omitempty"`
	RequestedAt        string `json:"requestedAt,omitempty"`
	StartedAt          string `json:"startedAt,omitempty"`
	FailedAt           string `json:"failedAt,omitempty"`
	Warning            string `json:"warning,omitempty"`
}

// ResolveResumeStepResult holds the outcome of resolving which step to resume from.
type ResolveResumeStepResult struct {
	StepID  string // The step ID to resume from (empty if all steps completed).
	AllDone bool   // True when the recorded step was the last step and it completed.
}

// ResolveResumeStep determines which step to actually start executing on resume.
// If the recorded step completed successfully, it advances to the next step.
// If the recorded step did not complete, it returns that step (to re-run it).
//
// frame is the open repair frame restored at this scope, or nil when none is
// open. A frame in phase checking, repairing, or replaying does not change
// the resolution: the recorded step (the check, or a step inside its replay
// range) is resumed as usual and its budget is kept. A frame in phase failed
// re-enters the cycle with a fresh budget instead: at frame.Target for the
// rerun form (frame is kept open, moved to phase replaying), or at the
// recorded step for the inline form. frame is mutated in place to reflect
// the reset.
func ResolveResumeStep(steps []Step, recordedStepID string, completed bool, frame *RepairFrame) (ResolveResumeStepResult, error) {
	if frame != nil && frame.Phase == RepairPhaseFailed {
		resumeAt := recordedStepID
		rerun := frame.Form == string(RepairRerun)
		// A replay may stop at the target or an intermediate step before the
		// check reruns. Re-enter at the target whenever this scope owns the
		// check. Group-owned frames instead restart their enclosing step;
		// their target belongs to the group's children, not this step list.
		if rerun && (frame.CheckID == recordedStepID || (stepExists(steps, frame.CheckID) && stepExists(steps, frame.Target))) {
			resumeAt = frame.Target
		}
		if !stepExists(steps, resumeAt) {
			return ResolveResumeStepResult{}, fmt.Errorf("step %q not found", resumeAt)
		}
		frame.Attempts = 0
		if rerun {
			frame.Phase = RepairPhaseReplaying
		}
		return ResolveResumeStepResult{StepID: resumeAt}, nil
	}

	for i := range steps {
		if steps[i].ID == recordedStepID {
			if completed {
				if i+1 < len(steps) {
					return ResolveResumeStepResult{StepID: steps[i+1].ID}, nil
				}
				return ResolveResumeStepResult{AllDone: true}, nil
			}
			return ResolveResumeStepResult{StepID: recordedStepID}, nil
		}
	}
	return ResolveResumeStepResult{}, fmt.Errorf("step %q not found", recordedStepID)
}

func stepExists(steps []Step, id string) bool {
	for i := range steps {
		if steps[i].ID == id {
			return true
		}
	}
	return false
}
