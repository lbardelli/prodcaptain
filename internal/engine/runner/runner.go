package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/control"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/metrics"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
)

// WorkflowResult represents the final result of a workflow run.
type WorkflowResult string

// Workflow result constants.
const (
	ResultSuccess WorkflowResult = "success"
	ResultFailed  WorkflowResult = "failed"
	ResultStopped WorkflowResult = "stopped"
)

// Options configures a workflow run.
type Options struct {
	From  string
	Until string
	// untilLoops is the part of a resume's nested --until check that the
	// for-each loops on the leaf's path finish when the run re-enters them.
	untilLoops   model.UntilLoopCheck
	WorkflowFile string
	// IntakeHandoffContents carries the sealed intake handoff into a fresh run or
	// restores it on resume. It is internal provenance, not a user parameter.
	IntakeHandoffContents  string
	IntakeHandoffDelivered bool
	IntakeParentRunID      string
	AgentOverride          *model.AgentOverride
	// ProjectRoot and WorkingDir may be supplied by embedding callers. When
	// empty, PrepareRun discovers and canonicalizes them once for the run.
	ProjectRoot      string
	WorkingDir       string
	SessionDir       string // Override session directory (for testing); computed automatically if empty.
	Resume           bool
	BeforeResumeLock func() // test seam after initial state read, before the lock
	ResumeSnapshot   []byte
	// CheckLocked, when set, is called once the run lock is held, before the
	// run's state is read or written. An error refuses the run, which then
	// writes nothing and releases the lock.
	CheckLocked func() error
	// NewSessionOnResume makes the first agent step a resume re-enters start
	// a new session when it is session: new, instead of attaching to the one
	// its interrupted attempt started. Completed steps keep their sessions.
	NewSessionOnResume bool
	// ResumeRole, when set, is the pinned role the agent step at
	// ResumeRolePath runs as on a resume, in place of its own, once (J5.3).
	ResumeRole, ResumeRolePath string
	// AgentStarted is called once each agent step's agent has started, with
	// the step's path and the role, CLI and model it runs as and on.
	AgentStarted func(path string, run model.AgentRun)
	// KeepLock leaves the run lock held when the run ends: the caller
	// releases it (runlock.Delete) once it has finished with the run, as a
	// driver does after it has stopped what the run started.
	KeepLock bool
	// preparedHash is the hash of the workflows a resume was prepared from.
	preparedHash string
	// Context is the run's context. Canceling it stops the run: the running
	// step's processes are terminated, no further step starts, and the run
	// ends as stopped, so it can be resumed. Nil never cancels.
	Context context.Context
	// ProfileStore holds the agent roles built from the run's pins
	// (config.FromPins). It is the only source of role settings, on resume
	// too. Nil pins no role, so a step that names an agent fails.
	ProfileStore *config.Config
	// AutonomousBackend and AutonomousPermissionMode come from the run's pins.
	// They replace AR's user settings file.
	AutonomousBackend        model.AutonomousBackend
	AutonomousPermissionMode model.AutonomousPermissionMode
	// ReadOnlyDeny are the paths a read-only agent step may not read.
	ReadOnlyDeny []string
	// ClaimedByOther names another run holding the worktree's claim, or "".
	ClaimedByOther func() string
	// ParkInteractive parks the run at an interactive agent step, which then
	// runs in a terminal through resume --attach (ADR-009): the detached
	// driver sets it, as it has no terminal.
	ParkInteractive bool
	// AskInBox runs an interactive agent step headless in the driver,
	// its questions parking the run for the box (ADR-019).
	AskInBox          bool
	SessionIDs        map[string]string
	SessionProfiles   map[string]string
	CapturedVariables map[string]model.CapturedValue
	LastSessionStepID string
	// StartedSessions restores the sessions unfinished attempts started, so
	// a resume does not reattach a step to its own (J5.3).
	StartedSessions map[string]string
	// SessionCLIs restores the CLI each agent session was created by, so a
	// role that now runs on another CLI does not continue it (J5.3).
	SessionCLIs map[string]string
	// ProviderChanged names the roles whose provider the run's pins changed;
	// they continue no session whose CLI is not recorded.
	ProviderChanged map[string]bool
	// AgentLaunch is called before every agent process starts: the billing
	// check and environment cleanup. Nil launches every agent as it is.
	AgentLaunch model.AgentLaunchFunc
	// CheckService gives an edit step with the check tool its access to the
	// run's check service (ADR-024). Nil gives none.
	CheckService model.CheckServiceFunc
	// LastAgent restores the top-level scope's guarded execution reference on
	// --resume; the full response is rebuilt from audit on demand.
	LastAgent *model.ExecutionRef
	// RepairFrame restores an open repair frame owned by the top-level scope
	// on --resume. ResolveResumeStep has already applied any budget reset for
	// a resumed terminal failure before this is set.
	RepairFrame        *model.RepairFrame
	ChildState         *model.NestedStepState
	PreviousStep       *model.PreviousStepRecord
	Crashes            []model.CrashRecord
	InteractiveAttempt *model.InteractiveAttemptMetadata
	// NamedSessions and NamedSessionDecls are restored from state on --resume.
	NamedSessions     map[string]string
	NamedSessionDecls map[string]string
	ProcessRunner     exec.ProcessRunner
	GlobExpander      exec.GlobExpander
	Log               exec.Logger

	// SuspendHook is called just before an interactive step takes over the
	// terminal (e.g. p.ReleaseTerminal in TUI mode). Nil = no-op.
	SuspendHook func() error
	// ResumeHook is called immediately after an interactive step exits (e.g.
	// p.RestoreTerminal in TUI mode). Nil = no-op.
	ResumeHook func() error

	// PrepareStepHook is called before each leaf step begins. The boolean
	// argument is true when the step will be interactive. Used by the TUI
	// coordinator to manage terminal state transitions without flicker.
	PrepareStepHook func(interactive bool)

	UIStepHandler func(*model.UIStepRequest) (model.UIStepResult, error)

	// PostFinalizationHook observes a top-level terminal run after its state,
	// metrics, checkpoints, and audit events have been flushed. The hook runs
	// while this invocation still owns the run lock, so it can atomically create
	// derived artifacts before a resume can begin. Hook failures are warnings
	// and never alter the workflow result.
	PostFinalizationHook PostFinalizationHook
}

// PostFinalizationSummary is the immutable, audit-agnostic description passed
// to a post-finalization hook. It intentionally contains only terminal run
// facts and paths; concrete integrations own any derived lifecycle state.
type PostFinalizationSummary struct {
	RunID              string
	ExecutionSessionID string
	SessionDir         string
	ProjectRoot        string
	WorkingDir         string
	WorkflowName       string
	WorkflowFile       string
	Result             WorkflowResult
	TopLevel           bool
	// Park is the typed park of a run a step parked, or nil.
	Park *model.Park
	// Failure is the failure that ended a failed run; zero otherwise.
	Failure model.StepFailure
	// UntilRan is true when the run had an --until step, and that step ran
	// and succeeded: a skipped one, or one a loop never reached, did not.
	UntilRan bool
	// UntilRemaining is true when the run stopped after its --until step
	// with steps left to run, so it has not completed.
	UntilRemaining bool
}

// PostFinalizationHook is invoked after durable terminal evidence is flushed
// and before the source lock is released.
type PostFinalizationHook func(PostFinalizationSummary) error

// RunHandle is returned by PrepareRun and PrepareResume. It holds all state
// needed to call ExecuteFromHandle and exposes the session directory so callers
// can construct the TUI before execution starts.
type RunHandle struct {
	rs         *runState
	startIndex int

	// SessionDir is the run's session directory (e.g. ~/.prodcaptain/projects/.../runs/<id>).
	SessionDir string
	// ProjectDir is the parent of the runs/ directory.
	ProjectDir string
}

// ValidateParams checks params against the workflow's parameters, as a run of
// it does, without changing params.
func ValidateParams(workflow *model.Workflow, params map[string]string) error {
	checked := maps.Clone(params)
	if checked == nil {
		checked = map[string]string{}
	}
	return validateParams(workflow, checked)
}

func validateParams(workflow *model.Workflow, params map[string]string) error {
	for _, param := range workflow.Params {
		if _, ok := params[param.Name]; ok {
			continue
		}
		if param.Default != "" {
			params[param.Name] = param.Default
			continue
		}
		if !param.IsRequired() {
			params[param.Name] = ""
			continue
		}
		return fmt.Errorf("missing required parameter: %s", param.Name)
	}
	return nil
}

func resolveStartIndex(workflow *model.Workflow, from string) (int, error) {
	if from == "" {
		return 0, nil
	}
	for i := range workflow.Steps {
		if workflow.Steps[i].ID == from {
			return i, nil
		}
	}
	return 0, fmt.Errorf("step %q not found in workflow", from)
}

func resolveExecutionRoots(opts *Options) (workingDir, projectRoot string, err error) {
	workingDir = opts.WorkingDir
	if workingDir == "" {
		workingDir, err = os.Getwd()
		if err != nil {
			return "", "", fmt.Errorf("cannot determine working directory: %w", err)
		}
	}
	workingDir, err = canonicalDirectory(workingDir)
	if err != nil {
		return "", "", fmt.Errorf("resolve working directory: %w", err)
	}
	if opts.ProjectRoot != "" {
		projectRoot, err = canonicalDirectory(opts.ProjectRoot)
		if err != nil {
			return "", "", fmt.Errorf("resolve project root: %w", err)
		}
		return workingDir, projectRoot, nil
	}
	projectRoot, err = discoverProjectRoot(opts.WorkflowFile, workingDir)
	if err != nil {
		return "", "", err
	}
	return workingDir, projectRoot, nil
}

func discoverProjectRoot(workflowFile, workingDir string) (string, error) {
	workingDir, err := canonicalDirectory(workingDir)
	if err != nil {
		return "", fmt.Errorf("resolve project working directory: %w", err)
	}
	if root, ok := findRepositoryRoot(workingDir); ok {
		return root, nil
	}
	if workflowFile != "" {
		workflowPath := workflowFile
		if !filepath.IsAbs(workflowPath) {
			workflowPath = filepath.Join(workingDir, workflowPath)
		}
		if root, ok := findRepositoryRoot(filepath.Dir(filepath.Clean(workflowPath))); ok {
			return root, nil
		}
	}
	return workingDir, nil
}

func findRepositoryRoot(start string) (string, bool) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", false
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil { // #nosec G703 -- fixed marker beneath a canonical directory.
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func canonicalDirectory(dirPath string) (string, error) {
	absolute, err := filepath.Abs(dirPath)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(canonical) // #nosec G703 -- callers provide trusted run configuration paths.
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dirPath)
	}
	return canonical, nil
}

// loadCheckedWorkflow loads a workflow file the run may execute: with a
// snapshot in the run folder, only one inside it.
func loadCheckedWorkflow(runDir, workflowFile string, opts loader.Options) (model.Workflow, error) {
	if err := stateio.CheckInSnapshot(runDir, workflowFile); err != nil {
		return model.Workflow{}, err
	}
	return loader.LoadWorkflow(workflowFile, opts)
}

// ErrWorkflowsChanged refuses a run whose workflows changed while it was being
// prepared. Preparing it again uses the changed ones.
var ErrWorkflowsChanged = errors.New("the run's workflows changed while it was being prepared; retry")

// lockedWorkflow returns the workflow the run executes and the hash that covers
// it. The caller holds the run lock. With a snapshot in the run folder, the
// workflow is loaded from it. The hash is the same before and after the load,
// and the one a resume was prepared from.
func lockedWorkflow(workflow *model.Workflow, params map[string]string, runDir string, opts *Options) (*model.Workflow, string, error) {
	hasSnapshot, err := stateio.HasSnapshot(runDir)
	if err != nil {
		return nil, "", err
	}
	before := opts.preparedHash
	if hasSnapshot {
		if before == "" {
			if before, err = workflowHash(runDir, opts.WorkflowFile); err != nil {
				return nil, "", err
			}
		}
		loaded, err := loadCheckedWorkflow(runDir, opts.WorkflowFile, loader.Options{})
		if err != nil {
			return nil, "", err
		}
		workflow = &loaded
		if err := validateRun(workflow, params, opts); err != nil {
			return nil, "", err
		}
	}
	hash, err := workflowHash(runDir, opts.WorkflowFile)
	if err != nil {
		return nil, "", err
	}
	if before != "" && hash != before {
		return nil, "", ErrWorkflowsChanged
	}
	return workflow, hash, nil
}

// validateRun checks the run's options against the workflow it executes.
func validateRun(workflow *model.Workflow, params map[string]string, opts *Options) error {
	if err := validateUntilStep(workflow, opts.SessionDir, opts.WorkflowFile, opts.Until); err != nil {
		return err
	}
	return validateParams(workflow, params)
}

// workflowHash checks that the run's workflow may be executed and hashes it.
// Without a snapshot, a workflow file that cannot be read has no hash: the
// caller already holds the parsed workflow.
func workflowHash(sessionDir, workflowFile string) (string, error) {
	if err := stateio.CheckInSnapshot(sessionDir, workflowFile); err != nil {
		return "", err
	}
	hash, err := stateio.WorkflowHash(sessionDir, workflowFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return hash, err
}

func nestingToAuditInfo(ctx *model.ExecutionContext) []audit.NestingInfo {
	result := make([]audit.NestingInfo, len(ctx.NestingPath))
	for i, seg := range ctx.NestingPath {
		result[i] = audit.NestingInfo{
			StepID:          seg.StepID,
			Iteration:       seg.Iteration,
			SubWorkflowName: seg.SubWorkflowName,
		}
	}
	return result
}

func emitAudit(ctx *model.ExecutionContext, event audit.Event) {
	if ctx.AuditLogger != nil {
		ctx.AuditLogger.Emit(event)
	}
}

// runState holds the internal state needed during workflow execution.
type runState struct {
	workflow             model.Workflow
	ctx                  *model.ExecutionContext
	until                string
	untilLeavesRemaining bool
	sessionDir           string
	sessionID            string
	workflowHash         string
	auditLogger          *audit.Logger
	metricsCollector     *metrics.Collector
	runStartTime         time.Time
	log                  exec.Logger
	runner               exec.ProcessRunner
	glob                 exec.GlobExpander
	postFinalizationHook PostFinalizationHook
	// keepLock leaves the run lock to the caller (Options.KeepLock).
	keepLock bool
}

//nolint:gocognit,funlen // Setup validates, locks, and initializes one run in order.
func initRunState(workflow *model.Workflow, params map[string]string, opts *Options) (*runState, error) {
	if opts.ProfileStore == nil {
		opts.ProfileStore = &config.Config{}
	}

	workingDir, projectRoot, rootErr := resolveExecutionRoots(opts)
	if rootErr != nil {
		return nil, rootErr
	}
	opts.WorkingDir = workingDir
	opts.ProjectRoot = projectRoot

	sessionDir, sessionID, now, err := freshSessionLocation(workflow.Name, workingDir, opts)
	if err != nil {
		return nil, err
	}

	if !opts.Resume {
		if err := os.MkdirAll(sessionDir, 0o750); err != nil {
			return nil, fmt.Errorf("create session dir: %w", err)
		}
	}
	cleanupSession := newRunSessionCleanup(sessionDir, opts)
	if opts.Resume && opts.BeforeResumeLock != nil {
		opts.BeforeResumeLock()
	}
	activePID, lockErr := runlock.Acquire(sessionDir)
	switch {
	case lockErr != nil:
		// Genuine I/O error inspecting or writing the lock — refuse rather
		// than risk a second runner racing the same state file.
		if opts.Resume && errors.Is(lockErr, fs.ErrNotExist) {
			// A tool closing the run may hold the lock longer than Acquire waits.
			if err := refuseClosedRun(sessionDir); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
		}
		return nil, fmt.Errorf("acquire run lock in %s: %w", sessionDir, lockErr)
	case activePID > 0:
		return nil, fmt.Errorf("run already in progress (PID %d) in %s; wait for it to finish or kill the process before resuming", activePID, sessionDir)
	}
	if opts.CheckLocked != nil {
		if err := opts.CheckLocked(); err != nil {
			cleanupSession(nil)
			return nil, err
		}
	}
	if opts.Resume {
		statePath := filepath.Join(sessionDir, "state.json")
		if _, err := os.Stat(statePath); errors.Is(err, fs.ErrNotExist) {
			cleanupSession(nil)
			return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
		}
		state, err := stateio.ReadState(statePath)
		if err != nil {
			cleanupSession(nil)
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
			}
			return nil, err
		}
		if resumeAlreadyCompleted(statePath, &state) {
			cleanupSession(nil)
			return nil, ErrAlreadyCompleted
		}
		// Re-check under the lock: the run may have been closed while this
		// resume was waiting for it.
		if err := RefuseClosedResume(statePath); err != nil {
			cleanupSession(nil)
			return nil, err
		}
		if len(opts.ResumeSnapshot) != 0 {
			current, err := json.Marshal(state)
			if err != nil || !bytes.Equal(current, opts.ResumeSnapshot) {
				cleanupSession(nil)
				return nil, ErrResumeStateChanged
			}
		}
	}
	workflow, hash, err := lockedWorkflow(workflow, params, sessionDir, opts)
	if err != nil {
		cleanupSession(nil)
		return nil, err
	}
	if err := cleanupCrashedInteractiveAttempt(sessionDir, opts); err != nil {
		cleanupSession(nil)
		return nil, err
	}

	if opts.SessionDir == "" {
		projectDir := filepath.Dir(filepath.Dir(sessionDir)) // parent of runs/
		writeMetaJSON(projectDir, workingDir)
	}

	auditLogger, metricsCollector, ctx, err := buildExecutionContext(workflow, params, opts, sessionDir, sessionID, now)
	if err != nil {
		cleanupSession(auditLogger)
		return nil, err
	}

	log := opts.Log
	if log == nil {
		log = &defaultLogger{}
	}

	// Merge the root workflow's session declarations into NamedSessionDecls.
	// On fresh runs this populates the map from scratch. On resume, previously
	// persisted entries are already present; mergeSessionDecls handles drift.
	if err := exec.MergeSessionDecls(ctx, workflow.Sessions, log); err != nil {
		cleanupSession(auditLogger)
		return nil, err
	}

	postHook := opts.PostFinalizationHook
	if postHook == nil {
		postHook = defaultPostFinalizationHook()
	}

	return &runState{
		workflow:             *workflow,
		ctx:                  ctx,
		until:                opts.Until,
		sessionDir:           sessionDir,
		sessionID:            sessionID,
		workflowHash:         hash,
		auditLogger:          auditLogger,
		metricsCollector:     metricsCollector,
		runStartTime:         now,
		log:                  log,
		runner:               opts.ProcessRunner,
		glob:                 opts.GlobExpander,
		postFinalizationHook: postHook,
	}, nil
}

func freshSessionLocation(workflowName, workingDir string, opts *Options) (sessionDir, sessionID string, now time.Time, err error) {
	now = time.Now()
	safeName := audit.SanitizeWorkflowName(workflowName)
	timestamp := strings.NewReplacer(":", "-", ".", "-").Replace(now.UTC().Format(time.RFC3339Nano))
	sessionID = safeName + "-" + timestamp
	sessionDir = opts.SessionDir
	if sessionDir != "" {
		return sessionDir, filepath.Base(sessionDir), now, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".prodcaptain", "projects", audit.EncodePath(workingDir), "runs", sessionID), sessionID, now, nil
}

func newRunSessionCleanup(sessionDir string, opts *Options) func(*audit.Logger) {
	return func(auditLogger *audit.Logger) {
		runlock.Delete(sessionDir)
		if auditLogger != nil {
			auditLogger.Close()
		}
		// A caller-provided session directory may contain pre-existing state (for
		// example a test fixture or a resume-adjacent embedding), so only remove a
		// directory that this fresh run allocated itself.
		if opts.SessionDir == "" {
			_ = os.RemoveAll(sessionDir)
		}
	}
}

func cleanupCrashedInteractiveAttempt(sessionDir string, opts *Options) error {
	if opts.InteractiveAttempt == nil {
		return nil
	}
	metadata := interactive.ProcessMetadata{
		ChildPID: opts.InteractiveAttempt.ChildPID, PGID: opts.InteractiveAttempt.PGID,
		StartTime: opts.InteractiveAttempt.StartTime, Socket: opts.InteractiveAttempt.Socket,
	}
	if err := interactive.CleanupProcess(metadata, interactive.DefaultTerminationGrace); err != nil {
		return fmt.Errorf("clean up crashed interactive attempt: %w", err)
	}
	if metadata.Socket != "" {
		_ = os.Remove(metadata.Socket)
	}
	_ = os.Remove(filepath.Join(sessionDir, control.ControlSocketPointerFile))
	opts.InteractiveAttempt = nil
	return nil
}

func buildExecutionContext(
	workflow *model.Workflow,
	params map[string]string,
	opts *Options,
	sessionDir, sessionID string,
	runStart time.Time,
) (*audit.Logger, *metrics.Collector, *model.ExecutionContext, error) {
	auditLogger, auditErr := audit.NewLogger(filepath.Join(sessionDir, audit.EventsFile))
	var auditSink audit.EventLogger
	if auditErr == nil {
		auditSink = auditLogger
	} else {
		log := opts.Log
		if log == nil {
			log = &defaultLogger{}
		}
		log.Printf("prodcaptain: warning: audit trail unavailable: %v\n", auditErr)
	}
	metricsCollector := metrics.NewCollector(sessionDir, sessionID, workflow.Name, runStart)
	executionSessionID := uuid.NewString()
	auditEventLogger := metrics.NewExecutionPipeline(metricsCollector, auditSink, opts.ProjectRoot, executionSessionID, sessionDir)

	ctx := model.NewRootContext(&model.RootContextOptions{
		StopAfter:                nestedUntil(opts.Until),
		ExecutionSessionID:       executionSessionID,
		Params:                   params,
		WorkflowFile:             opts.WorkflowFile,
		WorkflowName:             workflow.Name,
		WorkflowDescription:      workflow.Description,
		ProjectRoot:              opts.ProjectRoot,
		WorkingDir:               opts.WorkingDir,
		AutonomousBackend:        string(opts.AutonomousBackend),
		AutonomousPermissionMode: string(model.EffectiveAutonomousPermissionMode(opts.AutonomousPermissionMode)),
		ReadOnlyDeny:             opts.ReadOnlyDeny,
		ClaimedByOther:           opts.ClaimedByOther,
		ParkInteractive:          opts.ParkInteractive,
		AskInBox:                 opts.AskInBox,
		SessionDir:               sessionDir,
		AgentLaunch:              opts.AgentLaunch,
		CheckService:             opts.CheckService,
		IntakeHandoffContents:    opts.IntakeHandoffContents,
		IntakeHandoffDelivered:   opts.IntakeHandoffDelivered,
		IntakeParentRunID:        opts.IntakeParentRunID,
		AgentOverride:            opts.AgentOverride,
		ProfileStore:             opts.ProfileStore,
		RunContext:               opts.Context,
		SessionIDs:               opts.SessionIDs,
		SessionProfiles:          opts.SessionProfiles,
		CapturedVariables:        opts.CapturedVariables,
		AuditLogger:              auditEventLogger,
		NamedSessions:            opts.NamedSessions,
		NamedSessionDecls:        opts.NamedSessionDecls,
		StartedSessions:          opts.StartedSessions,
		SessionCLIs:              opts.SessionCLIs,
		ProviderChanged:          opts.ProviderChanged,
		UIStepHandler:            opts.UIStepHandler,
	})
	if opts.ChildState != nil {
		ctx.ResumeChildState = opts.ChildState
	}
	ctx.Halt.DeferUntilCheck(opts.untilLoops)
	if opts.Until != "" {
		ctx.Halt.WatchUntil(strings.Split(opts.Until, untilPathSeparator))
	}
	ctx.RestorePreviousStep(opts.PreviousStep)
	ctx.Crashes.Restore(opts.Crashes)
	if opts.LastSessionStepID != "" {
		ctx.LastSessionStepID = opts.LastSessionStepID
	}
	if opts.LastAgent != nil {
		ctx.LastAgentExecution = &model.AgentExecutionRecord{Ref: *opts.LastAgent}
	}
	if opts.RepairFrame != nil {
		ctx.RepairFrame = opts.RepairFrame
	}
	ctx.InteractiveAttempt = opts.InteractiveAttempt
	if opts.From != "" {
		ctx.WorkflowResumed = true
		ctx.NewSessionOnResume = opts.NewSessionOnResume
		ctx.ResumeRole, ctx.ResumeRolePath = opts.ResumeRole, opts.ResumeRolePath
	}
	ctx.AgentStarted = opts.AgentStarted
	return auditLogger, metricsCollector, ctx, nil
}

func emitRunStart(rs *runState, opts *Options) {
	auditData := map[string]any{
		"workflow_file": opts.WorkflowFile,
		"workflow_name": rs.workflow.Name,
		"workflow_hash": rs.workflowHash,
		"context": map[string]any{
			"params":            rs.ctx.Params,
			"capturedVariables": capturedAuditMap(rs.ctx.CapturedVariables),
			"sessionIds":        rs.ctx.SessionIDs,
		},
	}
	if opts.From != "" {
		auditData["resumed"] = true
		auditData["resume_from"] = opts.From
	}
	emitAudit(rs.ctx, audit.Event{
		Timestamp: rs.runStartTime.UTC().Format(time.RFC3339Nano),
		Type:      audit.EventRunStart,
		Data:      auditData,
	})
}

func executeSteps(rs *runState, startIndex int) WorkflowResult {
	steps := rs.workflow.Steps
	basePath := rs.ctx.NestingPath
	if err := exec.PrimeReplayResume(rs.ctx, basePath); err != nil {
		rs.ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		rs.log.Printf("\nprodcaptain: %v\n", err)
		return ResultFailed
	}
	for i := startIndex; i < len(steps); i++ {
		if rs.ctx.Interrupted() {
			rs.log.Println("\nprodcaptain: workflow stopped.")
			return ResultStopped
		}
		step := &steps[i]
		result, terminal, rewound, nextIndex := executeTopLevelStep(rs, step, i, steps, basePath)
		if rewound {
			i = nextIndex - 1
			continue
		}
		if terminal {
			return result
		}
	}

	return ResultSuccess
}

func executeTopLevelStep(rs *runState, step *model.Step, index int, steps []model.Step, basePath []model.NestingSegment) (result WorkflowResult, terminal, rewound bool, nextIndex int) {
	skip, err := exec.ShouldSkipStep(step.SkipIf, rs.ctx, step.ID)
	if err != nil {
		rs.ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		exec.RecordPreStartFailure(rs.ctx, step, audit.BuildPrefix(nestingToAuditInfo(rs.ctx), step.ID), err)
		rs.log.Printf("\nprodcaptain: step %q skip_if evaluation failed: %v\n", step.ID, err)
		return ResultFailed, true, false, 0
	}
	if skip {
		emitSkippedStep(rs, step, index)
		if step.ID == rs.until {
			writeStepState(step, rs.ctx, &rs.workflow, rs.workflowHash, rs.sessionDir, nil, true)
		}
		return ResultSuccess, stopAfterUntil(rs, step.ID, index), false, 0
	}

	outcome, err := runAndPersistTopLevelStep(rs, step)
	if err != nil {
		if rs.ctx.StepFailure.Kind == "" {
			rs.ctx.StepFailure = model.StepFailure{Kind: model.FailureStep}
		}
		rs.log.Printf("\nprodcaptain: step %q error: %v\n", step.ID, err)
		return ResultFailed, true, false, 0
	}

	rw, absorbed := exec.AfterStepDispatch(rs.ctx, steps, index, basePath, outcome)
	if rw.Stopped {
		// Replay bookkeeping can fail the owning check after the dispatched
		// step has already persisted its state and cleared FlushState.
		if err := updateState(rs.sessionDir, func(state *model.RunState) {
			if state.CurrentStep.Nested != nil {
				state.CurrentStep.Nested.Repair = rs.ctx.RepairFrame
			}
		}); err != nil {
			rs.log.Printf("prodcaptain: warning: could not persist terminal repair state: %v\n", err)
		}
		rs.log.Printf("\nprodcaptain: step %q failed. Stopping.\n", step.ID)
		return ResultFailed, true, false, 0
	}
	if rw.Rewound {
		return ResultSuccess, false, true, rw.NextIndex
	}
	if absorbed {
		return ResultSuccess, false, false, 0
	}

	if outcome == exec.OutcomeAborted {
		if rs.ctx.Halt.UntilRefused() {
			// A resumed for-each loop found the nested --until leaf already
			// passed under its current matches and started nothing. Its saved
			// position stays, so a resume without --until continues there.
			rs.log.Printf("\nprodcaptain: %v; no step ran.\n", errUntilPassed(rs.until))
			return ResultFailed, true, false, 0
		}
		if park := rs.ctx.Halt.Park(); park != nil {
			rs.log.Printf("\nprodcaptain: run parked (%s) at step %q: %s\n", park.Kind, park.Step, park.Reason)
			if park.Next != "" {
				rs.log.Printf("next: %s\n", park.Next)
			}
			return ResultStopped, true, false, 0
		}
		if rs.ctx.Halt.StopReached() {
			// The nested --until leaf completed inside this step, which stays
			// incomplete so resume continues after the leaf.
			rs.untilLeavesRemaining = true
			rs.log.Printf("prodcaptain: stopped after step %q (--until).\n", rs.until)
			return ResultSuccess, true, false, 0
		}
		rs.log.Println("\nprodcaptain: workflow stopped.")
		return ResultStopped, true, false, 0
	}
	if outcome == exec.OutcomeFailed {
		result, terminal = handleFailedTopLevelStep(rs, step, index)
		return result, terminal, false, 0
	}

	exec.RecordPreviousStep(rs.ctx, step, exec.OutcomeSuccess)
	persistPreviousStep(rs)
	return ResultSuccess, stopAfterUntil(rs, step.ID, index), false, 0
}

func runAndPersistTopLevelStep(rs *runState, step *model.Step) (exec.StepOutcome, error) {
	// Fresh chain for each top-level step; writeStepState intentionally does
	// not clear it so the mid-step and post-step writes can share.
	resumeChild := rs.ctx.ResumeChildState
	rs.ctx.LastSubWorkflowChild = nil
	stepRef := step
	rs.ctx.FlushState = func() {
		writeStepState(stepRef, rs.ctx, &rs.workflow, rs.workflowHash, rs.sessionDir, nil, false)
	}

	outcome, loopResult, err := runStep(step, rs)
	rs.ctx.FlushState = nil
	// A quota failure is never tolerated, so its step stays incomplete and
	// resume runs it again (ADR-008).
	tolerated := exec.ToleratedFailure(rs.ctx, step, outcome)
	if err == nil {
		exec.ClearToleratedFailure(rs.ctx, step, outcome)
	}
	completed := err == nil && outcome != exec.OutcomeAborted && (outcome != exec.OutcomeFailed || tolerated)
	if !completed && rs.ctx.LastSubWorkflowChild == nil && resumeChild != nil {
		// A resume can fail before any child step starts, for example when the
		// persisted child ID no longer exists in a sub-workflow. Keep the prior
		// chain so this failed attempt does not erase the recovery position.
		rs.ctx.LastSubWorkflowChild = resumeChild
	}
	writeStepState(step, rs.ctx, &rs.workflow, rs.workflowHash, rs.sessionDir, loopResult, completed)
	return outcome, err
}

func handleFailedTopLevelStep(rs *runState, step *model.Step, index int) (WorkflowResult, bool) {
	exec.RecordPreviousStep(rs.ctx, step, exec.OutcomeFailed)
	persistPreviousStep(rs)
	if !exec.ToleratedFailure(rs.ctx, step, exec.OutcomeFailed) {
		rs.log.Printf("\nprodcaptain: step %q failed. Stopping.\n", step.ID)
		return ResultFailed, true
	}
	if exec.IsWarningOutcome(step, exec.OutcomeFailed) {
		rs.log.Printf("--- step %q failed (warning; workflow continued) ---\n\n", step.ID)
		return ResultSuccess, stopAfterUntil(rs, step.ID, index)
	}
	rs.log.Printf("--- step %q failed (continue_on_failure) ---\n\n", step.ID)
	return ResultSuccess, stopAfterUntil(rs, step.ID, index)
}

func persistPreviousStep(rs *runState) {
	if err := updateState(rs.sessionDir, func(state *model.RunState) {
		if state.CurrentStep.Nested != nil {
			state.CurrentStep.Nested.PreviousStep = rs.ctx.PreviousStep
		}
		state.Crashes = rs.ctx.Crashes.Records()
		state.CrashObserved = len(state.Crashes) > 0
	}); err != nil {
		rs.log.Printf("prodcaptain: warning: could not persist previous-step state: %v\n", err)
	}
}

func stopAfterUntil(rs *runState, stepID string, stepIndex int) bool {
	if rs.until == "" {
		return false
	}
	reached := stepID == rs.until || rs.ctx.Halt.StopReached()
	// A step that holds a nested --until leaf ends the run even when the leaf
	// never ran (a loop that ended first), so no later step starts.
	if !reached && stepID != untilTopLevelID(rs.until) {
		return false
	}
	rs.untilLeavesRemaining = stepIndex < len(rs.workflow.Steps)-1
	if reached {
		rs.log.Printf("prodcaptain: stopped after step %q (--until).\n", stepID)
	} else {
		rs.log.Printf("prodcaptain: stopped after step %q: it ended without reaching --until step %q.\n", stepID, rs.until)
	}
	return true
}

func emitSkippedStep(rs *runState, step *model.Step, index int) {
	prefix := audit.BuildPrefix(nestingToAuditInfo(rs.ctx), step.ID)
	emitAudit(rs.ctx, audit.Event{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Prefix:    prefix,
		Type:      audit.EventStepStart,
		Data:      map[string]any{"context": contextSnapshot(rs.ctx)},
	})
	emitAudit(rs.ctx, audit.Event{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Prefix:    prefix,
		Type:      audit.EventStepEnd,
		Data: map[string]any{
			"outcome": "skipped", "skip_if": step.SkipIf, "duration_ms": int64(0),
			metrics.DataIdentity: model.ExecutionIdentity{
				ExecutionSessionID: rs.ctx.ExecutionSessionID,
				StepID:             step.ID, Prefix: metricsIdentityPrefix(rs.ctx), StepType: step.StepType(), Kind: "step", CLI: step.CLI,
				SessionStrategy: string(step.Session), AgentInvoked: false,
			},
			metrics.DataUsage:               skippedStepUsage(step),
			metrics.DataEstimatedAPICostUSD: (*float64)(nil),
		},
	})
}

func metricsIdentityPrefix(ctx *model.ExecutionContext) string {
	parts := make([]string, 0, len(ctx.NestingPath)*2)
	for _, segment := range ctx.NestingPath {
		stepID := segment.StepID
		if segment.Iteration != nil {
			stepID = fmt.Sprintf("%s:%d", stepID, *segment.Iteration)
		}
		if stepID != "" {
			parts = append(parts, stepID)
		}
		if segment.SubWorkflowName != "" {
			parts = append(parts, "sub:"+segment.SubWorkflowName)
		}
	}
	return strings.Join(parts, "/")
}

func skippedStepUsage(step *model.Step) model.UsageRecord {
	if step.StepType() == "agent" {
		return model.UsageRecord{
			Status: model.UsageUnavailable, Reason: model.UnavailableNotInvoked, CLI: step.CLI, Source: "prodcaptain",
		}
	}
	return model.UsageRecord{
		Status: model.UsageCollected, Tokens: model.TokenCounts{}, Source: "prodcaptain", Completeness: model.CompletenessComplete,
	}
}

func runStep(step *model.Step, rs *runState) (exec.StepOutcome, *exec.LoopResult, error) {
	if step.Loop != nil && len(step.Steps) > 0 {
		var lr exec.LoopResult
		outcome, err := exec.RunClassified(rs.ctx, func() (exec.StepOutcome, error) {
			var loopErr error
			lr, loopErr = exec.ExecuteLoopStep(step, rs.ctx, rs.runner, rs.glob, rs.log, exec.LoopExecuteOptions{})
			return exec.MapLoopOutcomeForRunner(step, lr.Outcome), loopErr
		})
		return outcome, &lr, err
	}
	outcome, err := exec.DispatchStep(step, rs.ctx, rs.runner, rs.glob, rs.log)
	return outcome, nil, err
}

func finalizeRun(rs *runState, result WorkflowResult) {
	if closer, ok := rs.ctx.Control.(interface{ Close() error }); ok && closer != nil {
		if err := closer.Close(); err != nil {
			rs.log.Printf("prodcaptain: warning: close control endpoint: %v\n", err)
		}
	}
	failureReason, failureNext := "", ""
	if result == ResultFailed {
		failureReason, failureNext = classifyRunFailure(rs)
	}
	switch result {
	case ResultSuccess:
		if !rs.untilLeavesRemaining {
			if err := markStateCompleted(rs.sessionDir, rs.ctx.WarningOrigins.Count()); err != nil {
				rs.log.Printf("prodcaptain: warning: could not mark state completed: %v\n", err)
			}
		}
	case ResultFailed:
		if err := updateState(rs.sessionDir, func(state *model.RunState) {
			state.FailureKind = rs.ctx.StepFailure.Kind
			if state.FailureKind == "" {
				state.FailureKind = model.FailureStep
			}
			state.Crashes = rs.ctx.Crashes.Records()
			state.CrashObserved = len(state.Crashes) > 0
		}); err != nil {
			rs.log.Printf("prodcaptain: warning: could not persist failed-run state: %v\n", err)
		}
		if failureReason != "" {
			if err := writeStateFailureReason(rs.sessionDir, failureReason, failureNext); err != nil {
				rs.log.Printf("prodcaptain: warning: could not record failure reason: %v\n", err)
			}
			rs.log.Printf("\n%s\n", failureReason)
		}
		if failureNext != "" && rs.ctx.StepFailure.Kind == model.FailureModel {
			// Resuming on the same model would fail the same way (#93).
			rs.log.Printf("\nto resume on another model: %s\n", failureNext)
		} else {
			rs.log.Printf("\nto resume: prodcaptain resume %s\n", rs.sessionID)
		}
	}

	if rs.ctx.AuditLogger != nil {
		totals := rs.metricsCollector.Totals()
		emitAudit(rs.ctx, audit.Event{
			Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
			Type:      audit.EventRunEnd,
			Data:      runEndData(rs, result, &totals, failureReason),
		})
		for _, metricsErr := range rs.metricsCollector.Errors() {
			rs.log.Printf("prodcaptain: warning: metrics: %v\n", metricsErr)
		}
	}
	if rs.auditLogger != nil {
		rs.auditLogger.Close()
	}

	if rs.postFinalizationHook != nil {
		summary := PostFinalizationSummary{
			RunID:              rs.sessionID,
			ExecutionSessionID: rs.ctx.ExecutionSessionID,
			SessionDir:         rs.sessionDir,
			ProjectRoot:        rs.ctx.ProjectRoot,
			WorkingDir:         rs.ctx.WorkingDir,
			WorkflowName:       rs.workflow.Name,
			WorkflowFile:       rs.ctx.WorkflowFile,
			Result:             result,
			TopLevel:           len(rs.ctx.NestingPath) == 0,
			Park:               rs.ctx.Halt.Park(),
			UntilRan:           rs.ctx.Halt.UntilRan(),
			UntilRemaining:     result == ResultSuccess && rs.untilLeavesRemaining,
		}
		if result == ResultFailed {
			summary.Failure = rs.ctx.StepFailure
		}
		if err := rs.postFinalizationHook(summary); err != nil {
			rs.log.Printf("prodcaptain: warning: post-finalization hook: %v\n", err)
		}
	}

	if !rs.keepLock {
		runlock.Delete(rs.sessionDir)
	}
}

// classifyRunFailure uses the terminating crash origin for infrastructure
// failures and the failing check's record for ordinary step failures, with
// the next action that record has.
func classifyRunFailure(rs *runState) (reason, next string) {
	if rs.ctx.StepFailure.Kind.FromCrash() && rs.ctx.StepFailure.Origin != nil {
		attempts := 0
		if rs.ctx.RepairFrame != nil && rs.ctx.RepairFrame.LastAttemptCrashed {
			attempts = rs.ctx.RepairFrame.Attempts
		}
		if attempts == 0 {
			for _, segment := range rs.ctx.StepFailure.Origin.Path {
				if segment.RepairAttempt != nil {
					attempts = *segment.RepairAttempt
				}
			}
		}
		origin := rs.ctx.StepFailure.Origin
		return exec.ClassifyCrash(origin, attempts), exec.ModelRefusalNext(rs.sessionID, origin.ModelRefused)
	}
	if rs.ctx.LastFailure == nil {
		return "", ""
	}
	return exec.ClassifyFailure(rs.ctx.LastFailure), rs.ctx.LastFailure.Next
}

// writeStateFailureReason reads the run's state.json and rewrites it with
// the classified failure reason, and its next action, for a failed run.
func writeStateFailureReason(sessionDir, reason, next string) error {
	return updateState(sessionDir, func(state *model.RunState) { state.FailureReason, state.FailureNext = reason, next })
}

// updateState reads the run's state.json, applies mutate, and rewrites it.
func updateState(sessionDir string, mutate func(*model.RunState)) error {
	state, err := stateio.ReadState(filepath.Join(sessionDir, "state.json"))
	if err != nil {
		return err
	}
	mutate(&state)
	return stateio.WriteState(&state, sessionDir)
}

// runEndData builds the run_end audit event's data, including the classified
// failure_reason for a failed run.
func runEndData(rs *runState, result WorkflowResult, totals *model.RunTotals, failureReason string) map[string]any {
	data := map[string]any{
		"outcome":                 string(result),
		"completed":               result == ResultSuccess && !rs.untilLeavesRemaining,
		"completed_with_warnings": result == ResultSuccess && rs.ctx.WarningOrigins.Count() > 0,
		"warning_count":           rs.ctx.WarningOrigins.Count(),
		"duration_ms":             time.Since(rs.runStartTime).Milliseconds(),
		metrics.DataTotals:        *totals,
		"crash_observed":          rs.ctx.Crashes.ObservedUnder(nil),
	}
	if result == ResultFailed {
		kind := rs.ctx.StepFailure.Kind
		if kind == "" {
			kind = model.FailureStep
		}
		data["failure_kind"] = kind
		if kind.FromCrash() && rs.ctx.StepFailure.Origin != nil {
			data["failure_origin"] = rs.ctx.StepFailure.Origin
		}
	}
	if result == ResultFailed && failureReason != "" {
		data["failure_reason"] = failureReason
	}
	if park := rs.ctx.Halt.Park(); park != nil {
		data["park"] = park
	}
	return data
}

// markStateCompleted reads the run's state.json, sets Completed=true, and
// rewrites it so the TUI can continue to display the run's metadata after it
// finishes. The state file is intentionally preserved rather than deleted.
func markStateCompleted(sessionDir string, warningCount int) error {
	return updateState(sessionDir, func(state *model.RunState) {
		state.Completed = true
		state.WarningCount = warningCount
		state.FailureKind = ""
		state.FailureReason, state.FailureNext = "", ""
	})
}

// PrepareRun initializes the session directory, writes the lock file, opens
// the audit logger, and emits run_start. Returns a RunHandle with SessionDir
// exposed so callers can construct the TUI before execution starts.
//
// When the run folder has a snapshot, the workflow is loaded from
// opts.WorkflowFile in it and the one given is ignored, so the run executes
// what its hash covers.
func PrepareRun(workflow *model.Workflow, params map[string]string, opts *Options) (*RunHandle, error) {
	if params == nil {
		params = map[string]string{}
	}
	hasSnapshot, err := stateio.HasSnapshot(opts.SessionDir)
	if err != nil {
		return nil, err
	}
	if !hasSnapshot {
		// Refuse before anything is written. A snapshot's workflow is loaded,
		// and checked, under the run lock.
		if err := validateRun(workflow, params, opts); err != nil {
			return nil, err
		}
	}

	rs, err := initRunState(workflow, params, opts)
	if err != nil {
		return nil, err
	}
	workflow = &rs.workflow
	startIndex, err := resolveStartIndex(workflow, opts.From)
	if err != nil {
		// initRunState already created the session dir, lock file, and audit
		// logger — release them so a failed prepare doesn't leave a ghost run.
		newRunSessionCleanup(rs.sessionDir, opts)(rs.auditLogger)
		return nil, err
	}

	// Seed state.json before execution starts so callers that read the run's
	// state concurrently (live run TUI, --inspect on a freshly-started run)
	// can resolve the workflow file immediately instead of falling back to
	// name-based discovery that does not know about .prodcaptain/workflows/.
	if err := stateio.WriteState(initialRunState(workflow, rs, opts), rs.sessionDir); err != nil {
		newRunSessionCleanup(rs.sessionDir, opts)(rs.auditLogger)
		return nil, fmt.Errorf("seed initial state: %w", err)
	}

	emitRunStart(rs, opts)
	rs.log.Printf("\nprodcaptain: running workflow %q\n\n", workflow.Name)

	projectDir := filepath.Dir(filepath.Dir(rs.sessionDir)) // parent of runs/
	return &RunHandle{
		rs:         rs,
		startIndex: startIndex,
		SessionDir: rs.sessionDir,
		ProjectDir: projectDir,
	}, nil
}

func initialRunState(workflow *model.Workflow, rs *runState, opts *Options) *model.RunState {
	stepID := strings.TrimSpace(opts.From)
	if stepID == "" && len(workflow.Steps) > 0 {
		stepID = workflow.Steps[0].ID
	}

	state := &model.RunState{
		RunID:                  rs.sessionID,
		WorkflowFile:           opts.WorkflowFile,
		WorkflowName:           workflow.Name,
		Params:                 rs.ctx.Params,
		WorkflowHash:           rs.workflowHash,
		IntakeHandoffContents:  rs.ctx.IntakeHandoffContents,
		IntakeHandoffDelivered: rs.ctx.IntakeHandoffDelivered(),
		IntakeParentRunID:      rs.ctx.IntakeParentRunID,
		AgentOverride:          rs.ctx.AgentOverride,
	}
	if stepID == "" {
		return state
	}

	state.CurrentStep = model.CurrentStep{
		Nested: &model.NestedStepState{
			StepID:             stepID,
			SessionIDs:         copyMap(rs.ctx.SessionIDs),
			SessionProfiles:    copyMap(rs.ctx.SessionProfiles),
			CapturedVariables:  copyCapturedMap(rs.ctx.CapturedVariables),
			LastSessionStepID:  rs.ctx.LastSessionStepID,
			NamedSessions:      copyMap(rs.ctx.NamedSessions),
			NamedSessionDecls:  copyMap(rs.ctx.NamedSessionDecls),
			StartedSessions:    copyMap(rs.ctx.StartedSessions),
			SessionCLIs:        copyMap(rs.ctx.SessionCLIs),
			Child:              opts.ChildState,
			InteractiveAttempt: opts.InteractiveAttempt,
		},
	}
	return state
}

// ExecuteFromHandle runs executeSteps + finalizeRun on an already-prepared handle.
// opts may override the process runner, logger, and suspend/resume hooks (e.g.
// to inject TUI-aware implementations without touching PrepareRun's session setup).
// Safe to call from a background goroutine.
func ExecuteFromHandle(h *RunHandle, opts *Options) WorkflowResult {
	if opts != nil {
		if opts.ProcessRunner != nil {
			h.rs.runner = opts.ProcessRunner
		}
		if opts.GlobExpander != nil {
			h.rs.glob = opts.GlobExpander
		}
		if opts.Log != nil {
			h.rs.log = opts.Log
		}
		if opts.SuspendHook != nil {
			h.rs.ctx.SuspendHook = opts.SuspendHook
		}
		if opts.ResumeHook != nil {
			h.rs.ctx.ResumeHook = opts.ResumeHook
		}
		if opts.PrepareStepHook != nil {
			h.rs.ctx.PrepareStepHook = opts.PrepareStepHook
		}
		if opts.UIStepHandler != nil {
			h.rs.ctx.UIStepHandler = opts.UIStepHandler
		}
		h.rs.keepLock = opts.KeepLock
	}
	result := executeSteps(h.rs, h.startIndex)
	finalizeRun(h.rs, result)
	return result
}

// RunWorkflow executes a workflow with the given parameters.
// This is a thin wrapper around PrepareRun + ExecuteFromHandle; existing tests
// and non-TUI callers use this unchanged signature.
func RunWorkflow(
	workflow *model.Workflow,
	params map[string]string,
	opts *Options,
) (WorkflowResult, error) {
	h, err := PrepareRun(workflow, params, opts)
	if err != nil {
		return ResultFailed, err
	}
	return ExecuteFromHandle(h, opts), nil
}

func writeStepState(step *model.Step, ctx *model.ExecutionContext, workflow *model.Workflow, workflowHash, stateDir string, loopResult *exec.LoopResult, completed bool) {
	var child *model.NestedStepState
	var iteration, budget *int
	var loopVar map[string]string

	// When the loop executor wrote iteration metadata onto ctx.LastSubWorkflowChild
	// (top-level loop case), promote Iteration onto the top-level NestedStepState
	// instead of wrapping in a duplicated child entry. Only do this for the
	// step's own loop entry (exec.OwnLoopEntry): any other entry is genuinely a
	// nested step whose ID may happen to match its parent.
	//
	// Note: we intentionally do not clear ctx.LastSubWorkflowChild here. The
	// mid-step FlushState callback and the post-step write both read it, and
	// clearing would make the post-step write see an empty chain after the
	// mid-step flush consumed it. executeSteps resets the chain at the top of
	// the next iteration.
	switch {
	case exec.OwnLoopEntry(step, ctx.LastSubWorkflowChild):
		iteration = ctx.LastSubWorkflowChild.Iteration
		loopVar = ctx.LastSubWorkflowChild.LoopVar
		budget = ctx.LastSubWorkflowChild.Budget
		child = ctx.LastSubWorkflowChild.Child
	case ctx.LastSubWorkflowChild != nil:
		child = ctx.LastSubWorkflowChild
	case loopResult != nil && loopResult.LastIteration >= 0:
		// Fallback: a loop step finished without writing iteration metadata
		// through the new channel (e.g. the mechanism was skipped because the
		// loop ran to exhaustion without any iteration). Record the last
		// completed iteration index so resume can start from the next one.
		next := loopResult.LastIteration + 1
		iteration = &next
	}

	nested := &model.NestedStepState{
		StepID:             step.ID,
		SessionIDs:         copyMap(ctx.SessionIDs),
		SessionProfiles:    copyMap(ctx.SessionProfiles),
		CapturedVariables:  copyCapturedMap(ctx.CapturedVariables),
		LastSessionStepID:  ctx.LastSessionStepID,
		NamedSessions:      copyMap(ctx.NamedSessions),
		NamedSessionDecls:  copyMap(ctx.NamedSessionDecls),
		StartedSessions:    copyMap(ctx.StartedSessions),
		SessionCLIs:        copyMap(ctx.SessionCLIs),
		Completed:          completed,
		Iteration:          iteration,
		LoopVar:            loopVar,
		Budget:             budget,
		Child:              child,
		InteractiveAttempt: ctx.InteractiveAttempt,
		LastAgent:          ctx.LastAgentRef(),
		PreviousStep:       ctx.PreviousStep,
		Repair:             ctx.RepairFrame,
	}

	state := model.RunState{
		RunID:                  filepath.Base(stateDir),
		WorkflowFile:           ctx.WorkflowFile,
		WorkflowName:           workflow.Name,
		CurrentStep:            model.CurrentStep{Nested: nested},
		Params:                 ctx.Params,
		WorkflowHash:           workflowHash,
		IntakeHandoffContents:  ctx.IntakeHandoffContents,
		IntakeHandoffDelivered: ctx.IntakeHandoffDelivered(),
		IntakeParentRunID:      ctx.IntakeParentRunID,
		AgentOverride:          ctx.AgentOverride,
		Crashes:                ctx.Crashes.Records(),
		CrashObserved:          ctx.Crashes.ObservedUnder(nil),
	}
	_ = stateio.WriteState(&state, stateDir)
}

func contextSnapshot(ctx *model.ExecutionContext) map[string]any {
	params := make(map[string]any)
	for k, v := range ctx.Params {
		params[k] = v
	}
	captured := make(map[string]any)
	for k, v := range ctx.CapturedVariables {
		captured[k] = v.AuditValue()
	}
	return map[string]any{
		"params":            params,
		"capturedVariables": captured,
	}
}

func copyMap(m map[string]string) map[string]string {
	result := make(map[string]string, len(m))
	for k, v := range m {
		result[k] = v
	}
	return result
}

func copyCapturedMap(m map[string]model.CapturedValue) map[string]model.CapturedValue {
	result := make(map[string]model.CapturedValue, len(m))
	for k, v := range m {
		result[k] = v
	}
	return result
}

func capturedAuditMap(m map[string]model.CapturedValue) map[string]any {
	result := make(map[string]any, len(m))
	for k, v := range m {
		result[k] = v.AuditValue()
	}
	return result
}

type defaultLogger struct{}

func (l *defaultLogger) Println(args ...any)               { fmt.Println(args...) }
func (l *defaultLogger) Printf(format string, args ...any) { fmt.Printf(format, args...) }
func (l *defaultLogger) Errorf(format string, args ...any) { fmt.Fprintf(os.Stderr, format, args...) }

// DiscardLogger drops all log output. Used in TUI mode where the TUI surfaces
// workflow status instead of stdout.
type DiscardLogger struct{}

func (l *DiscardLogger) Println(_ ...any)          {}
func (l *DiscardLogger) Printf(_ string, _ ...any) {}
func (l *DiscardLogger) Errorf(_ string, _ ...any) {}

// writeMetaJSON writes a meta.json file to projectDir if it does not already exist.
// Non-fatal: errors are silently ignored.
func writeMetaJSON(projectDir, cwd string) {
	metaPath := filepath.Join(projectDir, "meta.json")
	if _, err := os.Stat(metaPath); err == nil {
		return // already exists
	}
	data, err := json.Marshal(map[string]string{"path": cwd})
	if err != nil {
		return
	}
	_ = os.WriteFile(metaPath, data, 0o600)
}
