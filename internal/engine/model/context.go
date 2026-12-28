// Package model defines the core types for workflow execution.
package model

import (
	"context"
	"maps"
	"strconv"
	"sync"

	"prodcaptain/internal/engine/audit"
)

// NestingSegment records one level of nesting in the execution path.
type NestingSegment struct {
	StepID          string            `json:"stepId"`
	Iteration       *int              `json:"iteration,omitempty"`
	LoopVar         map[string]string `json:"loopVar,omitempty"`
	SubWorkflowName string            `json:"subWorkflowName,omitempty"`
	// RepairAttempt, when set, renders an "attempt:N" token in the audit
	// prefix for a replayed rerun target or an inline repair agent.
	RepairAttempt *int `json:"repairAttempt,omitempty"`
	// Budget is the iteration count of the loop this segment iterates. It is
	// saved with the loop's position, never in audit records.
	Budget *int `json:"-"`
}

// WarningState records explicit terminal warning origins for one workflow run.
// It is shared by nested contexts, including concurrently dispatched steps.
type WarningState struct {
	mu      sync.Mutex
	origins map[string]struct{}
}

// IntakeHandoffState coordinates the one-time automatic intake delivery for a
// complete workflow run. Every nested execution context shares one instance.
type IntakeHandoffState struct {
	mu        sync.Mutex
	cond      *sync.Cond
	claimed   bool
	delivered bool
}

// AgentOverride is a run-scoped CLI and model selection that takes precedence
// over both the workflow step and its resolved agent profile.
type AgentOverride struct {
	CLI   string `json:"cli,omitempty"`
	Model string `json:"model,omitempty"`
}

// NewWarningState creates an empty run-scoped warning origin registry.
func NewWarningState() *WarningState {
	return &WarningState{origins: make(map[string]struct{})}
}

// Add records a warning origin by its complete audit prefix.
func (s *WarningState) Add(prefix string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.origins[prefix] = struct{}{}
}

// Count returns the number of distinct warning origins recorded for the run.
func (s *WarningState) Count() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.origins)
}

// NewIntakeHandoffState creates run-scoped intake delivery state.
func NewIntakeHandoffState(delivered bool) *IntakeHandoffState {
	state := &IntakeHandoffState{delivered: delivered}
	state.cond = sync.NewCond(&state.mu)
	return state
}

// Claim reserves automatic delivery for one agent invocation. A competing
// invocation waits until the pending claim either launches or is released.
func (s *IntakeHandoffState) Claim() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.claimed && !s.delivered {
		s.cond.Wait()
	}
	if s.delivered {
		return false
	}
	s.claimed = true
	return true
}

// Complete records whether the claimed invocation actually launched.
func (s *IntakeHandoffState) Complete(launched bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if launched {
		s.delivered = true
	}
	s.claimed = false
	s.cond.Broadcast()
}

// Delivered reports whether an agent has received the automatic handoff.
func (s *IntakeHandoffState) Delivered() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivered
}

// PullRequestCaptureState tracks the most recently observed pull-request URL
// for one workflow run. All nested execution contexts share this state.
type PullRequestCaptureState struct {
	mu      sync.Mutex
	lastURL string
}

// NewPullRequestCaptureState creates empty run-scoped PR capture state.
func NewPullRequestCaptureState() *PullRequestCaptureState {
	return &PullRequestCaptureState{}
}

// Mark records url and reports whether it differs from the last observation.
func (s *PullRequestCaptureState) Mark(url string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if url == s.lastURL {
		return false
	}
	s.lastURL = url
	return true
}

// ExecutionContext carries state through workflow execution.
type ExecutionContext struct {
	// ExecutionSessionID identifies this one ProdCaptain invocation. It is
	// deliberately distinct from SessionIDs, which are agent CLI sessions.
	ExecutionSessionID string
	Params             map[string]string
	SessionIDs         map[string]string
	SessionProfiles    map[string]string // maps session-originating step ID → profile name
	CapturedVariables  map[string]CapturedValue
	PreviousStep       *PreviousStepRecord
	StepFailure        StepFailure
	Crashes            *CrashLedger
	// PullRequestCaptureState suppresses duplicate PR audit observations for
	// the complete run. It is intentionally transient; captured variables
	// remain the durable resume mechanism.
	PullRequestCaptureState *PullRequestCaptureState

	// LastSessionStepID tracks the most recently stored session key
	// (Go maps are unordered, so we can't rely on insertion order).
	LastSessionStepID string

	// NamedSessions maps role name → session ID for named session references.
	// Shared by reference across all contexts in the execution tree so writes
	// from any child are immediately visible to parents and siblings.
	NamedSessions map[string]string
	// NamedSessionDecls maps role name → agent profile name, populated from
	// workflow sessions: declarations. Also shared by reference. On fresh runs
	// it is built from declarations; on --resume it is restored from persistence
	// (preserving the original agent for drift detection).
	NamedSessionDecls map[string]string
	// StartedSessions maps a step's path to the session its unfinished attempt
	// started, rather than continued. A resume never reattaches the step to it
	// (J5.3). Shared by reference, like NamedSessions.
	StartedSessions map[string]string
	// SessionCLIs maps an agent session ID to the CLI that created it, so a
	// step whose role now runs on another CLI never continues it (J5.3).
	// Shared by reference, like NamedSessions.
	SessionCLIs map[string]string
	// ProviderChanged names the roles whose provider the run's pins changed.
	// Such a role continues no session whose CLI is not recorded. Shared by
	// reference, like NamedSessions.
	ProviderChanged map[string]bool

	NestingPath   []NestingSegment
	ParentContext *ExecutionContext

	WorkflowFile        string
	WorkflowName        string
	WorkflowDescription string
	// ProjectRoot is the canonical repository/worktree boundary established
	// when the run starts. WorkingDir is the canonical launch directory used
	// to resolve relative step workdirs.
	ProjectRoot              string
	WorkingDir               string
	AutonomousBackend        string
	AutonomousPermissionMode string
	// ReadOnlyDeny are the absolute paths a read-only agent step may not
	// read: credentials and sign-in folders (agentcli.CredentialPaths).
	ReadOnlyDeny []string
	// ClaimedByOther returns the ID of another run that holds the worktree's
	// claim, or "": a read-only step's worktree may change under that run,
	// which is not the step's write. Nil when no run can hold it.
	ClaimedByOther func() string
	// ParkInteractive parks the run at an interactive agent step instead of
	// running it: the detached driver has no terminal, so the step runs in
	// one through resume --attach (ADR-009).
	ParkInteractive bool
	// AskInBox runs an interactive agent step in the driver instead of
	// parking it, when ParkInteractive is set: headless, its questions
	// parking the run for the operator to answer in the box (ADR-019).
	AskInBox bool

	// SessionDir is the absolute path of the run's session directory
	// (e.g. ~/.prodcaptain/projects/<encoded-cwd>/runs/<run-id>). Exposed to
	// templates as {{session_dir}} via BuiltinVars so workflows can point
	// agents at per-run output files.
	SessionDir string

	// AgentLaunch, when set, is called before every agent process starts,
	// with the step's CLI. An error refuses the launch: the step fails without
	// starting the CLI. The names it returns are removed from the agent's
	// environment (the billing check and environment cleanup).
	AgentLaunch AgentLaunchFunc

	// CheckService, when set, gives an edit step with the check tool its
	// access to the run's check service, before its agent starts (ADR-024).
	CheckService CheckServiceFunc

	// IntakeHandoffContents is the handoff text interpolated into prompts as
	// {{intake_handoff}} and automatically delivered to the first agent prompt.
	// It is sealed in the route request and persisted across resume.
	IntakeHandoffContents string
	intakeHandoffState    *IntakeHandoffState
	// IntakeParentRunID identifies the intake run that launched this run. It is
	// empty for direct runs.
	IntakeParentRunID string
	// AgentOverride applies only within this workflow run. It is intentionally
	// not represented as a workflow parameter so independently launched runs do
	// not inherit it.
	AgentOverride *AgentOverride

	// RunContext is canceled when the whole run must stop, for example on a
	// shutdown signal to the driver. Nil means never; read it with Context.
	RunContext context.Context

	// ProfileStore holds the run's pinned agent roles (*config.Config).
	// Stored as interface{} to avoid circular imports.
	ProfileStore interface{}

	// AuditLogger writes structured audit events (audit.EventLogger).
	AuditLogger audit.EventLogger
	// WarningOrigins is shared by child contexts and records explicitly
	// designated terminal warnings by their complete audit prefix.
	WarningOrigins *WarningState
	// Halt is shared by child contexts: the park a step recorded and the
	// nested leaf after which the run stops.
	Halt *HaltState

	// Control is the lazily-created run-scoped control server. It is
	// intentionally opaque here to keep core model types independent of runtime
	// packages.
	Control            any
	InteractiveAttempt *InteractiveAttemptMetadata

	LastSubWorkflowChild *NestedStepState
	ResumeChildState     *NestedStepState
	FlushState           func()

	// WorkflowResumed is true when the workflow was started via --resume.
	// It is consumed (cleared) after the first agent step uses it.
	WorkflowResumed bool
	// NewSessionOnResume makes the session: new step that consumes
	// WorkflowResumed start a new session, instead of attaching to the one
	// its interrupted attempt started.
	NewSessionOnResume bool
	// ResumeRole, when set, is the pinned role the agent step at
	// ResumeRolePath, its step IDs from the top (StepIDPath), runs as in place
	// of its own, once (J5.3). That step clears it.
	ResumeRole, ResumeRolePath string
	// AgentStarted, when set, is called once each agent step's agent has
	// started, with the step's path (StepIDPath) and the role, CLI and model
	// it runs as and on.
	AgentStarted func(path string, run AgentRun)
	// StepRole is the role the agent step running in this context runs as,
	// in place of its own, while it runs; "" for its own.
	StepRole string

	// SuspendHook is called just before an interactive step takes over the
	// terminal. Nil in non-TUI callers (tests, library use).
	SuspendHook func() error
	// ResumeHook is called immediately after an interactive step exits.
	// Nil in non-TUI callers.
	ResumeHook func() error

	// PrepareStepHook is called before each leaf step begins. The boolean
	// argument is true when the step will be interactive. Used by the TUI
	// coordinator to defer or suppress terminal restore between consecutive
	// interactive steps.
	PrepareStepHook func(interactive bool)

	UIStepHandler func(*UIStepRequest) (UIStepResult, error)

	// LastAgentExecution identifies the most recent completed agent step in
	// this sequential scope, published once when that step completes and
	// left in place across later shell, script, sub-workflow, and skipped
	// steps. Sub-workflow and loop-iteration contexts start with this nil;
	// groups share the parent context and save/restore it around the body.
	LastAgentExecution *AgentExecutionRecord
	// LastFailure is the most recent failure record produced by a failed
	// step in this scope, including pre-start errors. Nested scopes copy their
	// failing step's record onto every parent context when a failure stops the
	// scope and propagates upward as blocking, and clear it when the
	// failure is absorbed instead.
	LastFailure *FailureRecord
	// RepairFrame carries the in-progress repair lifecycle for the check
	// currently being repaired, when one is open.
	RepairFrame *RepairFrame
	// PendingRewind asks the sequencer to resume execution from an earlier
	// step on behalf of a check's rerun-form repair attempt.
	PendingRewind *RewindRequest
}

// RootContextOptions configures a new root execution context.
type RootContextOptions struct {
	// StopAfter is the path of step IDs of the leaf after which the run stops
	// (--until naming a nested step); nil for none.
	StopAfter                []string
	ExecutionSessionID       string
	Params                   map[string]string
	WorkflowFile             string
	WorkflowName             string
	WorkflowDescription      string
	ProjectRoot              string
	WorkingDir               string
	AutonomousBackend        string
	AutonomousPermissionMode string
	ReadOnlyDeny             []string
	ClaimedByOther           func() string
	ParkInteractive          bool
	AskInBox                 bool
	SessionDir               string
	AgentLaunch              AgentLaunchFunc
	CheckService             CheckServiceFunc
	IntakeHandoffContents    string
	IntakeHandoffDelivered   bool
	IntakeParentRunID        string
	AgentOverride            *AgentOverride
	ProfileStore             interface{} // *config.Config
	RunContext               context.Context
	SessionIDs               map[string]string
	SessionProfiles          map[string]string
	CapturedVariables        map[string]CapturedValue
	AuditLogger              audit.EventLogger
	NamedSessions            map[string]string
	NamedSessionDecls        map[string]string
	StartedSessions          map[string]string
	SessionCLIs              map[string]string
	ProviderChanged          map[string]bool
	UIStepHandler            func(*UIStepRequest) (UIStepResult, error)
}

// NewRootContext creates a top-level execution context.
func NewRootContext(opts *RootContextOptions) *ExecutionContext {
	params := make(map[string]string)
	for k, v := range opts.Params {
		params[k] = v
	}

	sessionIDs := make(map[string]string)
	for k, v := range opts.SessionIDs {
		sessionIDs[k] = v
	}

	capturedVars := make(map[string]CapturedValue)
	for k, v := range opts.CapturedVariables {
		capturedVars[k] = v
	}

	sessionProfiles := make(map[string]string)
	for k, v := range opts.SessionProfiles {
		sessionProfiles[k] = v
	}

	namedSessions := make(map[string]string)
	for k, v := range opts.NamedSessions {
		namedSessions[k] = v
	}

	namedSessionDecls := make(map[string]string)
	for k, v := range opts.NamedSessionDecls {
		namedSessionDecls[k] = v
	}

	startedSessions := make(map[string]string)
	for k, v := range opts.StartedSessions {
		startedSessions[k] = v
	}

	sessionCLIs := make(map[string]string)
	for k, v := range opts.SessionCLIs {
		sessionCLIs[k] = v
	}

	return &ExecutionContext{
		ExecutionSessionID:       opts.ExecutionSessionID,
		Params:                   params,
		SessionIDs:               sessionIDs,
		SessionProfiles:          sessionProfiles,
		CapturedVariables:        capturedVars,
		NestingPath:              []NestingSegment{},
		ParentContext:            nil,
		WorkflowFile:             opts.WorkflowFile,
		WorkflowName:             opts.WorkflowName,
		WorkflowDescription:      opts.WorkflowDescription,
		ProjectRoot:              opts.ProjectRoot,
		WorkingDir:               opts.WorkingDir,
		AutonomousBackend:        opts.AutonomousBackend,
		AutonomousPermissionMode: opts.AutonomousPermissionMode,
		ReadOnlyDeny:             opts.ReadOnlyDeny,
		ClaimedByOther:           opts.ClaimedByOther,
		ParkInteractive:          opts.ParkInteractive,
		AskInBox:                 opts.AskInBox,
		SessionDir:               opts.SessionDir,
		AgentLaunch:              opts.AgentLaunch,
		CheckService:             opts.CheckService,
		IntakeHandoffContents:    opts.IntakeHandoffContents,
		intakeHandoffState:       NewIntakeHandoffState(opts.IntakeHandoffDelivered),
		IntakeParentRunID:        opts.IntakeParentRunID,
		AgentOverride:            opts.AgentOverride,
		ProfileStore:             opts.ProfileStore,
		AuditLogger:              opts.AuditLogger,
		RunContext:               opts.RunContext,
		WarningOrigins:           NewWarningState(),
		Halt:                     NewHaltState(opts.StopAfter),
		Crashes:                  NewCrashLedger(),
		PullRequestCaptureState:  NewPullRequestCaptureState(),
		NamedSessions:            namedSessions,
		NamedSessionDecls:        namedSessionDecls,
		StartedSessions:          startedSessions,
		SessionCLIs:              sessionCLIs,
		ProviderChanged:          opts.ProviderChanged,
		UIStepHandler:            opts.UIStepHandler,
	}
}

// Context returns the run's context, which every process and built-in of the
// run is started with.
func (c *ExecutionContext) Context() context.Context {
	if c == nil || c.RunContext == nil {
		return context.Background()
	}
	return c.RunContext
}

// Interrupted reports whether the run was told to stop. No further step starts.
func (c *ExecutionContext) Interrupted() bool { return c.Context().Err() != nil }

// ClaimIntakeHandoff reserves the automatic handoff for this invocation.
func (c *ExecutionContext) ClaimIntakeHandoff() bool {
	return c != nil && c.IntakeHandoffContents != "" && c.intakeHandoffState != nil && c.intakeHandoffState.Claim()
}

// CompleteIntakeHandoff records whether the claiming invocation launched.
func (c *ExecutionContext) CompleteIntakeHandoff(launched bool) {
	if c != nil && c.intakeHandoffState != nil {
		c.intakeHandoffState.Complete(launched)
	}
}

// IntakeHandoffDelivered reports whether an agent received the automatic handoff.
func (c *ExecutionContext) IntakeHandoffDelivered() bool {
	return c != nil && c.intakeHandoffState != nil && c.intakeHandoffState.Delivered()
}

// BuiltinVars returns the map of runner-provided template variables that are
// available in every interpolated string (prompts, commands, sub-workflow
// params, loop patterns). Only non-empty values are included so tests that
// construct contexts without a session dir do not accidentally expose an
// empty {{session_dir}}.
func (c *ExecutionContext) BuiltinVars() map[string]string {
	return c.BuiltinVarsForStep("")
}

// BuiltinVarsForStep returns the builtin template variables for the given step.
// Extends BuiltinVars with {{step_id}} set to the provided step ID.
func (c *ExecutionContext) BuiltinVarsForStep(stepID string) map[string]string {
	m := make(map[string]string)
	if c.SessionDir != "" {
		m["session_dir"] = c.SessionDir
	}
	if stepID != "" {
		m["step_id"] = stepID
	}
	// Unlike the surrounding built-ins, this must be present even when empty:
	// direct runs must resolve {{intake_handoff}} rather than fail interpolation.
	// It carries the handoff text, not its path, so a consumer workflow receives
	// the context in its prompt instead of having to elect to read a file.
	m[IntakeHandoffVar] = c.IntakeHandoffContents
	m["last_step_failure_kind"] = ""
	m["last_step_crash_observed"] = "false"
	if c.PreviousStep != nil {
		m["last_step_failure_kind"] = string(c.PreviousStep.FailureKind)
		m["last_step_crash_observed"] = strconv.FormatBool(c.PreviousStep.CrashObserved)
	}
	c.addRepairVars(m)
	return m
}

func (c *ExecutionContext) RestorePreviousStep(record *PreviousStepRecord) {
	c.PreviousStep = record
}

// addRepairVars exposes repair.attempt, repair.check_output,
// repair.check_stderr, and repair.action_response when the context carries
// an open repair frame with evidence to draw them from.
func (c *ExecutionContext) addRepairVars(m map[string]string) {
	if c.RepairFrame == nil {
		return
	}
	m["repair.attempt"] = strconv.Itoa(c.RepairFrame.Attempts)
	if c.LastFailure == nil {
		return
	}
	m["repair.check_output"] = c.LastFailure.Stdout
	m["repair.check_stderr"] = c.LastFailure.Stderr
	if c.LastFailure.Guarded != nil {
		m["repair.action_response"] = c.LastFailure.Guarded.Response
	}
}

// LoopIterationOptions configures a new loop iteration context.
type LoopIterationOptions struct {
	StepID    string
	Iteration int
	LoopVar   map[string]string
	// Budget is the number of iterations the loop runs with.
	Budget int
}

// NewLoopIterationContext creates a child context for a loop iteration.
func NewLoopIterationContext(parent *ExecutionContext, opts LoopIterationOptions) *ExecutionContext {
	segment := NestingSegment{
		StepID:    opts.StepID,
		Iteration: &opts.Iteration,
		LoopVar:   opts.LoopVar,
		Budget:    &opts.Budget,
	}

	params := make(map[string]string)
	for k, v := range parent.Params {
		params[k] = v
	}
	for k, v := range opts.LoopVar {
		params[k] = v
	}

	// The sessions started before the loop, which LastSessionStepID may name,
	// so a session: resume step in the body continues the parent's session
	// rather than silently starting a new one. An iteration's own sessions
	// stay in its context: the next iteration starts again from the parent's.
	sessionIDs := maps.Clone(parent.SessionIDs)
	if sessionIDs == nil {
		sessionIDs = make(map[string]string)
	}

	nestingPath := make([]NestingSegment, len(parent.NestingPath)+1)
	copy(nestingPath, parent.NestingPath)
	nestingPath[len(parent.NestingPath)] = segment

	sessionProfiles := make(map[string]string)
	for k, v := range parent.SessionProfiles {
		sessionProfiles[k] = v
	}

	capturedVars := make(map[string]CapturedValue)
	for k, v := range parent.CapturedVariables {
		capturedVars[k] = v
	}

	return &ExecutionContext{
		ExecutionSessionID:       parent.ExecutionSessionID,
		Params:                   params,
		SessionIDs:               sessionIDs,
		SessionProfiles:          sessionProfiles,
		CapturedVariables:        capturedVars,
		LastSessionStepID:        parent.LastSessionStepID,
		NestingPath:              nestingPath,
		ParentContext:            parent,
		WorkflowFile:             parent.WorkflowFile,
		WorkflowName:             parent.WorkflowName,
		WorkflowDescription:      parent.WorkflowDescription,
		ProjectRoot:              parent.ProjectRoot,
		WorkingDir:               parent.WorkingDir,
		AutonomousBackend:        parent.AutonomousBackend,
		AutonomousPermissionMode: parent.AutonomousPermissionMode,
		ReadOnlyDeny:             parent.ReadOnlyDeny,
		ClaimedByOther:           parent.ClaimedByOther,
		ParkInteractive:          parent.ParkInteractive,
		AskInBox:                 parent.AskInBox,
		SessionDir:               parent.SessionDir,
		AgentLaunch:              parent.AgentLaunch,
		CheckService:             parent.CheckService,
		IntakeHandoffContents:    parent.IntakeHandoffContents,
		intakeHandoffState:       parent.intakeHandoffState,
		IntakeParentRunID:        parent.IntakeParentRunID,
		AgentOverride:            parent.AgentOverride,
		ProfileStore:             parent.ProfileStore,
		AuditLogger:              parent.AuditLogger,
		RunContext:               parent.RunContext,
		WarningOrigins:           parent.WarningOrigins,
		Halt:                     parent.Halt,
		Crashes:                  parent.Crashes,
		PullRequestCaptureState:  parent.PullRequestCaptureState,
		Control:                  parent.Control,
		InteractiveAttempt:       parent.InteractiveAttempt,
		WorkflowResumed:          parent.WorkflowResumed,
		NewSessionOnResume:       parent.NewSessionOnResume,
		ResumeRole:               parent.ResumeRole,
		ResumeRolePath:           parent.ResumeRolePath,
		AgentStarted:             parent.AgentStarted,
		FlushState:               parent.FlushState,
		SuspendHook:              parent.SuspendHook,
		ResumeHook:               parent.ResumeHook,
		PrepareStepHook:          parent.PrepareStepHook,
		UIStepHandler:            parent.UIStepHandler,
		// Named session maps are shared by reference so writes from any child
		// are immediately visible to parents and sibling sub-workflows.
		NamedSessions:     parent.NamedSessions,
		NamedSessionDecls: parent.NamedSessionDecls,
		StartedSessions:   parent.StartedSessions,
		SessionCLIs:       parent.SessionCLIs,
		ProviderChanged:   parent.ProviderChanged,
	}
}

// NewRepairAttemptContext creates a child context for one repair attempt
// (an inline repair agent step, or the replay of the rerun target and the
// steps through the check) nested under checkID's owning scope. Unlike loop
// and sub-workflow contexts, it shares SessionIDs, SessionProfiles,
// LastSessionStepID, NamedSessions, NamedSessionDecls, and CapturedVariables
// by reference with owner, so "session: resume" resolves to the scope's most
// recent session and a session an attempt creates is visible to the scope
// afterward. It starts with a nil LastAgentExecution so the attempt's own
// agent response never overwrites the scope's guarded execution.
func NewRepairAttemptContext(owner *ExecutionContext, checkID string, attempt int) *ExecutionContext {
	segment := NestingSegment{StepID: checkID, RepairAttempt: &attempt}
	nestingPath := make([]NestingSegment, len(owner.NestingPath)+1)
	copy(nestingPath, owner.NestingPath)
	nestingPath[len(owner.NestingPath)] = segment

	return &ExecutionContext{
		ExecutionSessionID:       owner.ExecutionSessionID,
		Params:                   owner.Params,
		SessionIDs:               owner.SessionIDs,
		SessionProfiles:          owner.SessionProfiles,
		CapturedVariables:        owner.CapturedVariables,
		LastSessionStepID:        owner.LastSessionStepID,
		NestingPath:              nestingPath,
		ParentContext:            owner,
		WorkflowFile:             owner.WorkflowFile,
		WorkflowName:             owner.WorkflowName,
		WorkflowDescription:      owner.WorkflowDescription,
		ProjectRoot:              owner.ProjectRoot,
		WorkingDir:               owner.WorkingDir,
		AutonomousBackend:        owner.AutonomousBackend,
		AutonomousPermissionMode: owner.AutonomousPermissionMode,
		ReadOnlyDeny:             owner.ReadOnlyDeny,
		ClaimedByOther:           owner.ClaimedByOther,
		ParkInteractive:          owner.ParkInteractive,
		AskInBox:                 owner.AskInBox,
		SessionDir:               owner.SessionDir,
		AgentLaunch:              owner.AgentLaunch,
		CheckService:             owner.CheckService,
		IntakeHandoffContents:    owner.IntakeHandoffContents,
		intakeHandoffState:       owner.intakeHandoffState,
		IntakeParentRunID:        owner.IntakeParentRunID,
		AgentOverride:            owner.AgentOverride,
		ProfileStore:             owner.ProfileStore,
		AuditLogger:              owner.AuditLogger,
		RunContext:               owner.RunContext,
		WarningOrigins:           owner.WarningOrigins,
		Halt:                     owner.Halt,
		Crashes:                  owner.Crashes,
		PullRequestCaptureState:  owner.PullRequestCaptureState,
		Control:                  owner.Control,
		InteractiveAttempt:       owner.InteractiveAttempt,
		WorkflowResumed:          owner.WorkflowResumed,
		NewSessionOnResume:       owner.NewSessionOnResume,
		ResumeRole:               owner.ResumeRole,
		ResumeRolePath:           owner.ResumeRolePath,
		AgentStarted:             owner.AgentStarted,
		FlushState:               owner.FlushState,
		SuspendHook:              owner.SuspendHook,
		ResumeHook:               owner.ResumeHook,
		PrepareStepHook:          owner.PrepareStepHook,
		UIStepHandler:            owner.UIStepHandler,
		NamedSessions:            owner.NamedSessions,
		NamedSessionDecls:        owner.NamedSessionDecls,
		StartedSessions:          owner.StartedSessions,
		SessionCLIs:              owner.SessionCLIs,
		ProviderChanged:          owner.ProviderChanged,
	}
}

// SubWorkflowContextOptions configures a new sub-workflow context.
type SubWorkflowContextOptions struct {
	StepID          string
	Params          map[string]string
	WorkflowFile    string
	SubWorkflowName string
}

// NewSubWorkflowContext creates a child context for a sub-workflow.
func NewSubWorkflowContext(parent *ExecutionContext, opts *SubWorkflowContextOptions) *ExecutionContext {
	segment := NestingSegment{
		StepID:          opts.StepID,
		SubWorkflowName: opts.SubWorkflowName,
	}

	params := make(map[string]string)
	for k, v := range opts.Params {
		params[k] = v
	}

	sessionIDs := make(map[string]string)
	if seed, ok := parent.SessionIDs["_seed"]; ok {
		sessionIDs["_seed"] = seed
	}

	nestingPath := make([]NestingSegment, len(parent.NestingPath)+1)
	copy(nestingPath, parent.NestingPath)
	nestingPath[len(parent.NestingPath)] = segment

	sessionProfiles := make(map[string]string)
	for k, v := range parent.SessionProfiles {
		sessionProfiles[k] = v
	}

	capturedVars := make(map[string]CapturedValue)
	for k, v := range parent.CapturedVariables {
		capturedVars[k] = v
	}

	return &ExecutionContext{
		ExecutionSessionID:       parent.ExecutionSessionID,
		Params:                   params,
		SessionIDs:               sessionIDs,
		SessionProfiles:          sessionProfiles,
		CapturedVariables:        capturedVars,
		LastSessionStepID:        parent.LastSessionStepID,
		NestingPath:              nestingPath,
		ParentContext:            parent,
		WorkflowFile:             opts.WorkflowFile,
		WorkflowName:             parent.WorkflowName,
		WorkflowDescription:      parent.WorkflowDescription,
		ProjectRoot:              parent.ProjectRoot,
		WorkingDir:               parent.WorkingDir,
		AutonomousBackend:        parent.AutonomousBackend,
		AutonomousPermissionMode: parent.AutonomousPermissionMode,
		ReadOnlyDeny:             parent.ReadOnlyDeny,
		ClaimedByOther:           parent.ClaimedByOther,
		ParkInteractive:          parent.ParkInteractive,
		AskInBox:                 parent.AskInBox,
		SessionDir:               parent.SessionDir,
		AgentLaunch:              parent.AgentLaunch,
		CheckService:             parent.CheckService,
		IntakeHandoffContents:    parent.IntakeHandoffContents,
		intakeHandoffState:       parent.intakeHandoffState,
		IntakeParentRunID:        parent.IntakeParentRunID,
		AgentOverride:            parent.AgentOverride,
		ProfileStore:             parent.ProfileStore,
		AuditLogger:              parent.AuditLogger,
		RunContext:               parent.RunContext,
		WarningOrigins:           parent.WarningOrigins,
		Halt:                     parent.Halt,
		Crashes:                  parent.Crashes,
		PullRequestCaptureState:  parent.PullRequestCaptureState,
		Control:                  parent.Control,
		InteractiveAttempt:       parent.InteractiveAttempt,
		WorkflowResumed:          parent.WorkflowResumed,
		NewSessionOnResume:       parent.NewSessionOnResume,
		ResumeRole:               parent.ResumeRole,
		ResumeRolePath:           parent.ResumeRolePath,
		AgentStarted:             parent.AgentStarted,
		FlushState:               parent.FlushState,
		SuspendHook:              parent.SuspendHook,
		ResumeHook:               parent.ResumeHook,
		PrepareStepHook:          parent.PrepareStepHook,
		UIStepHandler:            parent.UIStepHandler,
		// Named session maps are shared by reference so writes from a child
		// sub-workflow are immediately visible to the parent and later siblings.
		NamedSessions:     parent.NamedSessions,
		NamedSessionDecls: parent.NamedSessionDecls,
		StartedSessions:   parent.StartedSessions,
		SessionCLIs:       parent.SessionCLIs,
		ProviderChanged:   parent.ProviderChanged,
	}
}
