package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/mattn/go-isatty"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/control"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/session"
	"prodcaptain/internal/engine/textfmt"
)

var interactiveRunnerFn = runDirectInteractive

// agentAdapter looks up a CLI's adapter; a test seam.
var agentAdapter = agentcli.Get

var osExecutableFn = os.Executable

type directRunOptions struct {
	context    context.Context
	workdir    string
	invocation *directInvocation
}

type directInvocation struct {
	usageCollector agentcli.InteractiveUsageCollector
	usagePlan      agentcli.InteractiveUsagePlan
	ctx            *model.ExecutionContext
	stepID         string
	cliName        string
	sessionID      string
	probe          agentcli.TurnDurabilityProbe
	spawnEnv       []string
	dropEnv        []string
	// resolveSessionID discovers the session in the sign-in folder of a child
	// started with env.
	resolveSessionID func(env []string) string
	onStarted        func()
}

type intakeHandoffDelivery struct {
	ctx     *model.ExecutionContext
	claimed bool
	started atomic.Bool
}

var isStdinTerminal = func() bool {
	return isatty.IsTerminal(os.Stdin.Fd())
}

// autonomyPreamble is prepended to autonomous prompts to reinforce autonomous behavior.
const autonomyPreamble = "You are running autonomously with no human in the loop. " +
	"Do not stop to ask for confirmation or clarification. " +
	"Do not say things like \"let me know\", \"ready when you are\", or \"shall I proceed\". " +
	"Make decisions and complete the entire task.\n\n"

// stepProfileName returns the agent profile name associated with the step's
// session strategy: the step's Agent for session:new, the declared agent for
// a named session, or the session-originating step's profile for resume/inherit.
// Returns empty when the profile cannot be determined (e.g. no prior session).
func stepProfileName(step *model.Step, ctx *model.ExecutionContext) string {
	if ctx.StepRole != "" {
		return ctx.StepRole // resume --role (J5.3)
	}
	switch {
	case step.Session == model.SessionNew:
		return step.Agent
	case model.IsNamedSession(step.Session):
		return ctx.NamedSessionDecls[string(step.Session)]
	default: // resume / inherit
		if ctx.LastSessionStepID == "" {
			return ""
		}
		return ctx.SessionProfiles[ctx.LastSessionStepID]
	}
}

// resolveStepProfile resolves the agent profile for the given step.
// For session:new steps, it resolves from step.Agent. For resume/inherit, it
// looks up the profile name from the session-originating step.
// The step's Mode is applied on top of the profile. Its CLI and Model are not:
// the run's pins record which provider and model each role runs on.
func resolveStepProfile(step *model.Step, ctx *model.ExecutionContext) (*config.ResolvedAgent, error) {
	cfg, _ := ctx.ProfileStore.(*config.Config)
	var resolved *config.ResolvedAgent
	if cfg == nil {
		// No profile store — return a minimal profile using step-level values.
		resolved = &config.ResolvedAgent{
			DefaultMode: string(step.Mode),
			CLI:         step.CLI,
			Model:       step.Model,
		}
	} else {
		profileName := stepProfileName(step, ctx)
		if profileName == "" {
			if model.IsNamedSession(step.Session) {
				return nil, fmt.Errorf("no declaration found for named session %q", step.Session)
			}
			return nil, fmt.Errorf("no profile found for session-originating step %q", ctx.LastSessionStepID)
		}

		var err error
		resolved, err = cfg.Resolve(profileName)
		if err != nil {
			return nil, fmt.Errorf("resolving profile %q: %w", profileName, err)
		}
	}

	if step.Mode != "" {
		resolved.DefaultMode = string(step.Mode)
	}
	if override := ctx.AgentOverride; override != nil {
		if override.Model != "" {
			resolved.Model = override.Model
		}
		if override.CLI != "" {
			resolved.CLI = override.CLI
		}
	}

	return resolved, nil
}

// failAgentStepForControlError records a runner-control setup failure as an
// agent crash, since the session could not run, and emits the step end.
func failAgentStepForControlError(ctx *model.ExecutionContext, step *model.Step, prefix string, startTime time.Time, cliName, sessionID string, invocationContext agentcli.InvocationContext, isResume bool, controlErr error) (StepOutcome, error) {
	identity := executionIdentity(ctx, step, "step", 0, false, cliName, sessionID)
	recordAgentCrash(ctx, step, prefix, attemptForIdentity(ctx, &identity), nil, controlErr)
	extraction := agentcli.UsageExtraction{Usage: defaultAgentUsage(cliName, invocationContext.IsHeadless())}
	emitAgentEnd(ctx, prefix, startTime, step, cliName, sessionID, invocationContext, isResume, false, "", OutcomeFailed, "", controlErr.Error(), nil, controlErr, &extraction, nil)
	return OutcomeFailed, controlErr
}

// ExecuteAgentStep runs an agent step using the resolved CLI adapter.
func ExecuteAgentStep(
	step *model.Step,
	ctx *model.ExecutionContext,
	runner ProcessRunner,
	log Logger,
) (StepOutcome, error) {
	return executeAgentStep(step, ctx, runner, log, false)
}

// executeAgentStep is ExecuteAgentStep. With fresh, the step starts a new
// session whatever its session setting: it runs again on another account
// after a usage limit (ADR-008).
func executeAgentStep(step *model.Step, ctx *model.ExecutionContext, runner ProcessRunner, log Logger, fresh bool) (StepOutcome, error) {
	if step.Prompt == "" {
		return OutcomeFailed, nil
	}
	// The step as the workflow gives it, for a run on another account.
	given := *step
	// The step resume --role named, and only it, runs as that role, once.
	if ctx.ResumeRole != "" && stepPathString(ctx, step) == ctx.ResumeRolePath {
		ctx.StepRole = ctx.ResumeRole
		defer func() { ctx.StepRole = "" }()
		for c := ctx; c != nil; c = c.ParentContext {
			c.ResumeRole = ""
		}
	}
	// Resolved once for the launch and for the session lookups, as a CLI files
	// its sessions under the folder it runs in.
	resolved := *step
	resolved.Workdir = workdir(step, ctx)
	step = &resolved
	ctx.Crashes.PruneReexecuted(stepPath(ctx, step), ctx.ExecutionSessionID)

	prefix := audit.BuildPrefix(nestingToAudit(ctx), step.ID)
	startTime := time.Now()
	// A read-only step's paths are resolved, and an answer an earlier attempt
	// left removed, before anything can fail: a step that fails before its
	// session starts, as when its CLI is missing, must not leave that answer
	// for a later step to take as this attempt's (#68).
	if step.ReadOnly != nil {
		readOnly, err := resolveReadOnly(step, ctx)
		if err != nil {
			emitAgentFailure(ctx, prefix, startTime, "", step, err.Error(), log)
			return OutcomeFailed, nil
		}
		resolved.ReadOnly = readOnly
		if err := removeAnswers(step); err != nil {
			emitAgentFailure(ctx, prefix, startTime, "", step, err.Error(), log)
			return OutcomeFailed, nil
		}
	}
	profile, profileErr := resolveStepProfile(step, ctx)
	if profileErr != nil {
		emitAgentFailure(ctx, prefix, startTime, "", step, profileErr.Error(), log)
		return OutcomeFailed, nil
	}

	mode := resolveModeFromProfile(step, profile)
	// A step the operator accepted in the box is complete, however it is
	// taken up now (ADR-019).
	if mode == model.ModeInteractive {
		if outcome, handled := acceptedStep(ctx, step, prefix, startTime, log); handled {
			return outcome, nil
		}
	}
	// The driver has no terminal: an interactive step parks the run for
	// resume --attach, or runs headless, asking in the box (ADR-019).
	box := mode == model.ModeInteractive && ctx.ParkInteractive && ctx.AskInBox
	if mode == model.ModeInteractive && ctx.ParkInteractive && !box {
		return parkInteractive(ctx, step, prefix, startTime, log), nil
	}
	var turn *boxTurn
	if box {
		var outcome StepOutcome
		var handled bool
		if turn, outcome, handled = beginBox(ctx, step, prefix, startTime, log); handled {
			return outcome, nil
		}
	}

	intakeDelivery := newIntakeHandoffDelivery(ctx)
	defer intakeDelivery.Finish()
	prompt, err := buildAgentPrompt(step, ctx, intakeDelivery.claimed)
	if err != nil {
		emitAgentFailure(ctx, prefix, startTime, string(mode), step, err.Error(), log)
		return OutcomeFailed, nil
	}

	// The launch check runs before the session is resolved: the variables it
	// drops and the account it runs on decide the sign-in folder that holds
	// the step's sessions (E5, ADR-008).
	var launch model.AgentLaunch
	if ctx.AgentLaunch != nil {
		var launchErr error
		launchCtx := ctx.Context()
		if turn.goesOn() {
			launchCtx = model.StepGoesOn(launchCtx)
		}
		launch, launchErr = ctx.AgentLaunch(launchCtx, resolveCLIName(profile))
		if launchErr != nil {
			emitAgentPreStartFailure(ctx, prefix, startTime, step, launchErr.Error(), log)
			return OutcomeFailed, nil
		}
	}

	adapter, cliName, sessionID, isResume, err := resolveAdapterAndSession(step, ctx, profile, launch, fresh)
	if err != nil {
		emitAgentFailure(ctx, prefix, startTime, string(mode), step, err.Error(), log)
		return OutcomeFailed, nil
	}

	invocationContext, contextErr := resolveInvocationContext(step, mode, ctx, cliName, log)
	if contextErr != nil {
		emitAgentFailure(ctx, prefix, startTime, string(mode), step, contextErr.Error(), log)
		return OutcomeFailed, nil
	}

	// A step that asks in the box runs headless, in the session its record
	// names when the operator replied to it; one in a terminal is told the
	// answers given so far, and records those it gets (ADR-019).
	asking := questionMode{}
	if turn != nil {
		invocationContext = agentcli.ContextAutonomousHeadless
		sessionID, isResume = turn.session(cliName, launch.Account, fresh)
		prompt = turn.prompt(prompt, cliName)
		asking.box = true
		if asking.hooks, err = turn.questions(cliName); err != nil {
			emitAgentPreStartFailure(ctx, prefix, startTime, step, err.Error(), log)
			return OutcomeFailed, nil
		}
	} else if mode == model.ModeInteractive && !invocationContext.IsAutonomous() {
		var carried string
		if carried, asking.hooks, err = terminalQuestions(ctx, step, cliName); err != nil {
			emitAgentPreStartFailure(ctx, prefix, startTime, step, err.Error(), log)
			return OutcomeFailed, nil
		}
		prompt += carried
	}

	if modeErr := interactiveModeError(adapter, invocationContext); modeErr != nil {
		emitAgentFailure(ctx, prefix, startTime, string(mode), step, modeErr.Error(), log)
		return OutcomeFailed, nil
	}

	// An edit step with the check tool runs its checks, tasks and exec
	// commands through the run's check service, with a token of its own that
	// ends with it (ADR-024).
	if step.HasTool(model.RunnerToolCheck) && step.ReadOnly == nil && ctx.CheckService != nil {
		access, err := ctx.CheckService(ctx.Context(), stepPathString(ctx, step), cliName)
		if err != nil {
			emitAgentPreStartFailure(ctx, prefix, startTime, step, err.Error(), log)
			return OutcomeFailed, nil
		}
		if access.End != nil {
			defer access.End()
		}
		if access.Socket != "" {
			asking.checks = &access
		}
	}

	args, spawnEnv, resolvedModel, argsErr := buildStepInvocationAsking(step, ctx, profile, adapter, prompt, sessionID, isResume, invocationContext, asking)
	if argsErr != nil {
		emitAgentPreStartFailure(ctx, prefix, startTime, step, argsErr.Error(), log)
		return OutcomeFailed, nil
	}
	// The agent, and any probe of its account, runs on the launch's account.
	spawnEnv = append(spawnEnv, launch.Env...)
	if asking.checks != nil {
		spawnEnv = append(spawnEnv, asking.checks.Env...)
	}
	owner := sessionOwner(cliName, launch.Account)

	var before readOnlyStart
	if step.ReadOnly != nil {
		if before, err = prepareReadOnly(ctx.Context(), step, ctx.ClaimedByOther); err != nil {
			emitAgentPreStartFailure(ctx, prefix, startTime, step, err.Error(), log)
			return OutcomeFailed, nil
		}
	}

	emitAgentStart(ctx, prefix, startTime, prompt, mode, step, sessionID, cliName, resolvedModel)

	// Bind the run-scoped endpoint before releasing the terminal lease.
	if controlErr := ensureRunnerControl(ctx, invocationContext); controlErr != nil {
		return failAgentStepForControlError(ctx, step, prefix, startTime, cliName, sessionID, invocationContext, isResume, controlErr)
	}

	// Persist knowable session IDs before spawn so interruption cannot orphan
	// the native session. CLI-assigned IDs are stored after discovery instead.
	recordSessionOnSpawn(step, ctx, sessionID, owner, isResume)

	agentInvocation := buildWorkflowAgentInvocation(
		step, ctx, adapter, args, spawnEnv, prefix, invocationContext, cliName, resolvedModel, profile.Effort, sessionID, isResume, log,
		buildWorkflowDirectInvocation(step, ctx, adapter, cliName, sessionID, spawnEnv),
		thenCall(intakeDelivery.Started, agentStarted(ctx, step, cliName, resolvedModel)),
	)
	// InvokeAgent passes DropEnv to both the headless and the direct spawn.
	agentInvocation.DropEnv = append(append([]string(nil), agentInvocation.DropEnv...), launch.Drop...)
	// No agent inherits another step's access to the check service.
	agentInvocation.DropEnv = append(agentInvocation.DropEnv, model.CheckServiceEnv...)
	if turn != nil {
		if err := turn.start(); err != nil {
			emitAgentFailure(ctx, prefix, startTime, string(mode), step, err.Error(), log)
			return OutcomeFailed, nil
		}
		defer turn.watchActivity(agentInvocation, adapter)()
	}
	invocation, runErr := InvokeAgent(agentInvocation, runner, log)
	if turn != nil {
		parked, err := turn.end(cliName, sessionID, &invocation, runErr)
		switch {
		case err != nil:
			invocation.Outcome = OutcomeFailed
			invocation.Stderr = strings.TrimSpace(invocation.Stderr + "\n" + err.Error())
			RecordPreStartFailure(ctx, step, prefix, err)
		case parked:
			// The turn ended with a question, or a proposal to finish: the
			// run waits for the operator's reply, and the step stays
			// incomplete.
			park := BoxPark(filepath.Base(ctx.SessionDir), &turn.rec)
			ctx.Halt.SetPark(park)
			log.Printf("  agent step %s parked the run (%s): %s\n", step.ID, park.Kind, park.Reason)
			invocation.Outcome = OutcomeAborted
		}
	}
	if step.ReadOnly != nil {
		if runErr == nil {
			if err := finishReadOnly(ctx.Context(), step, adapter, before, ctx.ClaimedByOther, &invocation, log); err != nil {
				// A step that broke its read-only check fails on that, never
				// as quota: the run must not park and resume past the write.
				invocation.Quota = nil
				invocation.Violation = agentcli.IsPermissionViolation(err) || errors.Is(err, errWriteUnchecked)
				invocation.Outcome = OutcomeFailed
				invocation.Stderr = strings.TrimSpace(invocation.Stderr + "\n" + err.Error())
				RecordPreStartFailure(ctx, step, prefix, err)
			}
		}
		// Whatever the outcome: only the checked answer is kept.
		removeStagedAnswer(step)
	}
	switched := switchAccount(ctx, &launch, &invocation, runErr, log)
	if runErr == nil && invocation.Outcome != OutcomeAborted {
		if step.Capture != "" {
			captureAgentResponse(step, ctx, invocation.Response)
		}
		// A read-only session is never persisted, so no later step can
		// continue it.
		if (step.Session == model.SessionNew || model.IsNamedSession(step.Session)) && step.ReadOnly == nil {
			ctx.LastSessionStepID = step.ID
			if profile := stepProfileName(step, ctx); profile != "" {
				ctx.SessionProfiles[step.ID] = profile
			}
		}
	}
	outcome, err := finishAgentStep(ctx, prefix, startTime, step, cliName, owner, sessionID, invocationContext, isResume, &invocation, runErr, log)
	if turn == nil && mode == model.ModeInteractive && outcome == OutcomeSuccess && err == nil {
		if doneErr := finishTerminalQuestions(ctx, step); doneErr != nil {
			log.Printf("  agent step %s: warning: %v\n", step.ID, doneErr)
		}
	}
	if switched == nil {
		return outcome, err
	}
	// The step runs again on the next account, in a new session: no account
	// continues a session another started (ADR-008).
	emitAudit(ctx, audit.Event{
		Timestamp: formatAuditTimestamp(time.Now()), Prefix: prefix, Type: audit.EventAccountSwitched,
		Data: map[string]any{"provider": cliName, "from": switched.From, "to": switched.To, "reason": switched.Reason},
	})
	log.Printf("%s: %s\n", prefix, switched.Reason)
	ctx.StepFailure = model.StepFailure{}
	again := given
	if again.ReadOnly == nil {
		// An edit step continues from the edits the earlier attempt left. It
		// is told of the last switch only.
		again.Prompt, _, _ = strings.Cut(again.Prompt, switchNoteStart)
		again.Prompt += fmt.Sprintf(switchNoteStart+switchNote, cliName, switched.From, switched.To)
	}
	return executeAgentStep(&again, ctx, runner, log, true)
}

// parkInteractive parks the run at the interactive agent step of a run that
// asks in a terminal: the driver has no terminal to run it in, so it ends
// aborted and stays incomplete, and `prodcaptain resume <run> --attach` runs it
// in a terminal (ADR-009). A run that asks in the box runs the step headless
// instead (beginBox, ADR-019).
func parkInteractive(ctx *model.ExecutionContext, step *model.Step, prefix string, startTime time.Time, log Logger) StepOutcome {
	path := stepPathString(ctx, step)
	park := model.Park{
		Kind: model.ParkTerminal, Step: path,
		Reason: "step " + path + " is interactive: it runs in a terminal",
		Next:   "prodcaptain resume " + filepath.Base(ctx.SessionDir) + " --attach",
	}
	ctx.Halt.SetPark(park)
	emitStepStart(ctx, prefix, startTime, map[string]any{"mode": string(model.ModeInteractive)})
	log.Printf("  agent step %s parked the run (%s): %s\n", step.ID, park.Kind, park.Reason)
	emitStepEnd(ctx, prefix, startTime, string(OutcomeAborted), map[string]any{"park": string(park.Kind)}, step)
	return OutcomeAborted
}

// switchNoteStart and switchNote are what an edit step that runs again on
// another account is told: the provider and the two accounts.
const (
	switchNoteStart = "\n\nNote: an earlier attempt at this step, on "
	switchNote      = "%s account %d, was interrupted when the account hit its usage limit. " +
		"It may have left partial edits in the worktree. This attempt runs on account %d, in a new session: check what is there, and continue from it.\n"
)

// switchAccount asks the launch's account whether the step runs again on
// another account, when its agent stopped on a usage limit, and returns the
// switch it recorded; nil when there is none. With no account left, the
// quota names the earliest reset of the accounts the run may use, when one
// is known. A switch that fails is logged, and the step fails as quota.
func switchAccount(ctx *model.ExecutionContext, launch *model.AgentLaunch, invocation *AgentInvocationResult, runErr error, log Logger) *model.AccountSwitch {
	if runErr != nil || invocation.Quota == nil || launch.Switch == nil {
		return nil
	}
	switched, err := launch.Switch(ctx.Context(), *invocation.Quota)
	if err != nil {
		log.Errorf("the account switch after a usage limit failed, so the run stops on it: %v", err)
		return nil
	}
	if switched.To > 0 {
		return &switched
	}
	// With no account left, the park names the reset the switch named, none
	// when it named none: a reset the CLI gave that has already passed is
	// never named.
	if invocation.Quota.Structured {
		q := *invocation.Quota
		q.ResetsAt = switched.ResetsAt
		invocation.Quota = &q
	}
	return nil
}

// sessionOwner is who a session belongs to: its CLI, and its account when
// that is not account 1. Only the same owner continues a session.
func sessionOwner(cli string, account int) string {
	if account <= 1 {
		return cli
	}
	return fmt.Sprintf("%s@%d", cli, account)
}

func finishAgentStep(
	ctx *model.ExecutionContext,
	prefix string,
	startTime time.Time,
	step *model.Step,
	cliName, owner, sessionID string,
	invocationContext agentcli.InvocationContext,
	isResume bool,
	invocation *AgentInvocationResult,
	runErr error,
	log Logger,
) (StepOutcome, error) {
	discoveredID := storeDiscoveredSession(step, ctx, invocation.DiscoveredSessionID, owner, isResume, log)
	if runErr == nil && (invocation.Outcome == OutcomeSuccess || (invocation.Quota == nil && ToleratedFailure(ctx, step, invocation.Outcome))) {
		// The step completed, a tolerated failure included, as the runner
		// counts it: later steps and loop iterations may continue its session.
		delete(ctx.StartedSessions, stepPathString(ctx, step))
	}
	resolvedSessionID := discoveredID
	if resolvedSessionID == "" {
		resolvedSessionID = sessionID
	}
	identity := executionIdentity(ctx, step, "step", 0, invocation.CLILaunched, cliName, resolvedSessionID)
	attempt := attemptForIdentity(ctx, &identity)
	extraction := agentcli.UsageExtraction{Usage: invocation.Usage, EstimatedCostUSD: invocation.EstimatedCostUSD, CostUnavailableReason: invocation.CostUnavailableReason, CostReportError: invocation.CostReportError}
	if invocation.Crashed {
		recordAgentCrash(ctx, step, prefix, attempt, invocation, runErr)
	}
	if invocation.Violation {
		ctx.StepFailure = model.StepFailure{Kind: model.FailurePermission}
	}
	emitAgentEnd(ctx, prefix, startTime, step, cliName, sessionID, invocationContext, isResume, invocation.CLILaunched, discoveredID, invocation.Outcome, invocation.Response, invocation.Stderr, &invocation.ExitCode, runErr, &extraction, invocation.UsageError)
	if runErr == nil {
		publishLastAgentExecution(ctx, prefix, attempt, invocation.Response)
	}
	if errors.Is(runErr, context.DeadlineExceeded) && !replayOpen(ctx) {
		// Names the timeout as the run's failure reason.
		RecordPreStartFailure(ctx, step, prefix, runErr)
	}
	// An interrupted run stops cleanly; returning the error would fail it.
	if errors.Is(runErr, ErrRunInterrupted) {
		return invocation.Outcome, nil
	}
	// A CLI that passed its launch check but whose process never started ran
	// no session, as a missing CLI runs none: the step fails, and its own
	// flow control, such as warn_on_failure, decides whether the run goes on
	// (#68). A canceled or timed-out session stays an error.
	if runErr != nil && !invocation.CLILaunched && invocation.Outcome == OutcomeFailed &&
		!errors.Is(runErr, context.Canceled) && !errors.Is(runErr, context.DeadlineExceeded) && ToleratedFailure(ctx, step, OutcomeFailed) {
		return OutcomeFailed, nil
	}
	return invocation.Outcome, runErr
}

// attemptForIdentity reports the attempt number the audit pipeline will
// stamp on identity's step_end. Falls back to identity.Attempt (0 in tests
// without a real metrics collector) when the configured audit logger does
// not expose attempt prediction.
func attemptForIdentity(ctx *model.ExecutionContext, identity *model.ExecutionIdentity) int {
	if provider, ok := ctx.AuditLogger.(interface {
		AttemptFor(*model.ExecutionIdentity) int
	}); ok {
		return provider.AttemptFor(identity)
	}
	return identity.Attempt
}

// publishLastAgentExecution records the just-completed agent step as the
// guarded execution for later checks in this scope.
func publishLastAgentExecution(ctx *model.ExecutionContext, prefix string, attempt int, response string) {
	ctx.LastAgentExecution = &model.AgentExecutionRecord{
		Ref:      model.ExecutionRef{Prefix: prefix, Attempt: attempt},
		Response: response,
	}
}

func captureAgentResponse(step *model.Step, ctx *model.ExecutionContext, response string) {
	captured := strings.TrimSuffix(response, "\r\n")
	captured = strings.TrimSuffix(captured, "\n")
	value := model.NewCapturedString(captured)
	ctx.CapturedVariables[step.Capture] = value
	recordPullRequestCapture(ctx, step.ID, step.Capture, value)
}

func buildWorkflowAgentInvocation(
	step *model.Step,
	ctx *model.ExecutionContext,
	adapter agentcli.Adapter,
	args, spawnEnv []string,
	prefix string,
	invocationContext agentcli.InvocationContext,
	cliName, resolvedModel, resolvedEffort, sessionID string,
	isResume bool,
	log Logger,
	direct *directInvocation,
	onStarted func(),
) *AgentInvocation {
	return &AgentInvocation{
		Context: ctx.Context(), Adapter: adapter, Args: args,
		Env: spawnEnv, DropEnv: agentcli.DropSpawnEnvVars(adapter),
		Workdir: step.Workdir, Prefix: prefix,
		InvocationContext: invocationContext, CLI: cliName, Model: resolvedModel,
		Effort:    resolvedEffort,
		SessionID: sessionID, SessionResumed: isResume,
		Log: log, SuspendHook: ctx.SuspendHook, ResumeHook: ctx.ResumeHook,
		OnStarted: onStarted, direct: direct,
	}
}

func buildWorkflowDirectInvocation(
	step *model.Step,
	ctx *model.ExecutionContext,
	adapter agentcli.Adapter,
	cliName, sessionID string,
	spawnEnv []string,
) *directInvocation {
	spawnTime := time.Now()
	probe, _ := adapter.(agentcli.TurnDurabilityProbe)
	invocation := &directInvocation{
		ctx: ctx, stepID: step.ID, cliName: cliName, sessionID: sessionID, probe: probe,
		spawnEnv: spawnEnv, dropEnv: agentcli.DropSpawnEnvVars(adapter),
		resolveSessionID: func(env []string) string {
			return adapter.DiscoverSessionID(&agentcli.DiscoverOptions{SpawnTime: spawnTime, Workdir: step.Workdir, Env: env})
		},
	}
	return invocation
}

func interactiveModeError(adapter agentcli.Adapter, invocationContext agentcli.InvocationContext) error {
	if invocationContext.IsHeadless() {
		return nil
	}
	rejector, ok := adapter.(agentcli.InteractiveRejector)
	if !ok {
		return nil
	}
	return rejector.InteractiveModeError()
}

func resolveInvocationContext(step *model.Step, mode model.StepMode, ctx *model.ExecutionContext, cliName string, log Logger) (agentcli.InvocationContext, error) {
	if mode != model.ModeAutonomous {
		if step.AutonomousBackend != "" {
			return agentcli.ContextAutonomousHeadless, fmt.Errorf(`"autonomous_backend" requires autonomous mode (step resolved to %s)`, mode)
		}
		return agentcli.ContextInteractive, nil
	}
	backend := step.AutonomousBackend
	stepRequired := backend != ""
	if !stepRequired {
		backend = ctx.AutonomousBackend
	}
	wantsInteractive := backend == string(model.BackendInteractive) || backend == string(model.BackendInteractiveClaude) && cliName == "claude"
	if !wantsInteractive {
		return agentcli.ContextAutonomousHeadless, nil
	}
	if stepRequired {
		switch {
		case step.Capture != "":
			return agentcli.ContextAutonomousHeadless, fmt.Errorf("autonomous_backend %q requires the autonomous-interactive backend, which cannot be combined with capture", backend)
		}
	} else if step.Capture != "" {
		// Inherited preferences fall back to headless. Capture requires a clean
		// stdout pipe, which direct terminal invocation cannot supply.
		return agentcli.ContextAutonomousHeadless, nil
	}
	if isStdinTerminal() {
		return agentcli.ContextAutonomousInteractive, nil
	}
	if stepRequired {
		return agentcli.ContextAutonomousHeadless, fmt.Errorf("autonomous_backend %q requires the autonomous-interactive backend, which needs a TTY (stdin is not a terminal)", backend)
	}
	if log != nil {
		log.Errorf("  autonomous backend requested interactive mode for %s, but stdin is not a TTY; falling back to headless\n", cliName)
	}
	return agentcli.ContextAutonomousHeadless, nil
}

// ResolveAgentInvocationContext returns the effective adapter invocation context
// for an agent step after profile and backend settings are applied.
func ResolveAgentInvocationContext(step *model.Step, ctx *model.ExecutionContext) agentcli.InvocationContext {
	profile, err := resolveStepProfile(step, ctx)
	if err != nil {
		if step.Mode == model.ModeAutonomous {
			return agentcli.ContextAutonomousHeadless
		}
		return agentcli.ContextInteractive
	}
	mode := resolveModeFromProfile(step, profile)
	cliName := resolveCLIName(profile)
	invocationContext, err := resolveInvocationContext(step, mode, ctx, cliName, nil)
	if err != nil {
		return agentcli.ContextAutonomousHeadless
	}
	return invocationContext
}

func resolveCLIName(profile *config.ResolvedAgent) string {
	if profile != nil && profile.CLI != "" {
		return profile.CLI
	}
	return "claude"
}

func resolveModeFromProfile(step *model.Step, profile *config.ResolvedAgent) model.StepMode {
	if step.Mode != "" {
		return step.Mode
	}
	if profile != nil && profile.DefaultMode != "" {
		return model.StepMode(profile.DefaultMode)
	}
	return model.ModeInteractive
}

// resolveAdapterAndSession returns the CLI adapter, name, session ID, and
// whether the session is a resume (vs. fresh). For fresh Claude sessions, a
// new UUID is generated so the runner knows the session ID deterministically.
// With fresh, the step continues no session: neither the one its session
// setting names nor one its earlier attempt started (ADR-008).
func resolveAdapterAndSession(
	step *model.Step, ctx *model.ExecutionContext, profile *config.ResolvedAgent, launch model.AgentLaunch, fresh bool,
) (adapter agentcli.Adapter, cliName, sessionID string, isResume bool, err error) {
	cliName = resolveCLIName(profile)
	adapter, err = agentAdapter(cliName)
	if err != nil {
		return nil, cliName, "", false, err
	}
	if fresh {
		if cliName == "claude" {
			sessionID = uuid.New().String()
		}
		return adapter, cliName, sessionID, false, nil
	}
	// The child's environment as far as it is known before the invocation is
	// built: the spawn additions depend on the session, and none of them
	// names a sign-in folder.
	sessionEnv := agentChildEnvironment(slices.Concat(agentcli.DropSpawnEnvVars(adapter), launch.Drop), launch.Env)
	owner := sessionOwner(cliName, launch.Account)

	sessionID, resolveErr := resolveSessionID(step, ctx)
	if resolveErr != nil {
		return nil, cliName, "", false, resolveErr
	}
	isResume = sessionID != ""
	if isResume && ctx.WorkflowResumed && ctx.NewSessionOnResume && dropStartedSession(step, ctx, sessionID) {
		sessionID, isResume = "", false
	}
	// A session another CLI, or another account, created is not continued:
	// the step starts a new one on its own (J5.3, ADR-008). The records of
	// the steps that made it stay.
	if isResume && !sessionOnCLI(step, ctx, sessionID, owner, launch.Account) {
		sessionID, isResume = "", false
	}

	// Re-entering a session:new step on workflow resume: the session ID was
	// persisted by recordSessionOnSpawn before the prior run aborted. Reuse
	// the persisted ID (instead of generating a fresh UUID and orphaning the
	// original) — but only for adapters that can confirm whether the session
	// actually got established on disk. When it did, attach via --resume;
	// when it didn't (pre-spawn crash), re-pass the same deterministic ID as
	// a preset so the CLI creates the session with that ID on this attempt.
	// Adapters without agentcli.SessionStore retain the original fresh-session
	// behavior to avoid resuming sessions whose existence can't be verified.
	// A run that starts a new session on resume (J5.3) skips this for the
	// step the resume re-enters.
	if !isResume && step.Session == model.SessionNew && (!ctx.WorkflowResumed || !ctx.NewSessionOnResume) {
		if persisted := ctx.SessionIDs[step.ID]; persisted != "" && sessionOnCLI(step, ctx, persisted, owner, launch.Account) {
			if store, ok := adapter.(agentcli.SessionStore); ok {
				sessionID = persisted
				isResume = store.SessionExists(persisted, step.Workdir, sessionEnv)
			}
		}
	}

	// Named sessions can hit the same pre-spawn abort case as session:new:
	// recordSessionOnSpawn flushes NamedSessions before the CLI has necessarily
	// created its transcript. If we are re-entering that same step and the
	// adapter can prove the transcript is absent, pass the persisted ID as a
	// fresh session ID instead of resuming a conversation that does not exist.
	if isResume && model.IsNamedSession(step.Session) {
		if persisted := ctx.SessionIDs[step.ID]; persisted != "" && persisted == sessionID {
			if store, ok := adapter.(agentcli.SessionStore); ok && !store.SessionExists(persisted, step.Workdir, sessionEnv) {
				isResume = false
			}
		}
	}

	// For fresh Claude sessions, generate a UUID upfront so the adapter can
	// pass it via --session-id and DiscoverSessionID can return it. Skip
	// generation when sessionID is already populated — e.g. a persisted
	// session:new ID we're re-establishing after a pre-spawn crash.
	if !isResume && sessionID == "" && cliName == "claude" {
		sessionID = uuid.New().String()
	}

	return adapter, cliName, sessionID, isResume, nil
}

// agentStarted is the call that reports step's agent started, with the role
// it runs as and the CLI and model it runs on (AgentStarted); nil when
// nothing listens.
func agentStarted(ctx *model.ExecutionContext, step *model.Step, cli, agentModel string) func() {
	if ctx.AgentStarted == nil {
		return nil
	}
	path, started := stepPathString(ctx, step), ctx.AgentStarted
	run := model.AgentRun{Role: stepProfileName(step, ctx), CLI: cli, Model: agentModel}
	return func() { started(path, run) }
}

// thenCall is a function that calls first, then next; either may be nil.
func thenCall(first, next func()) func() {
	if next == nil {
		return first
	}
	return func() {
		if first != nil {
			first()
		}
		next()
	}
}

// sessionOnCLI reports whether owner, a CLI on an account (sessionOwner),
// may be given the session sessionID: the owner recorded as its creator is
// owner or, when none is recorded, the step runs on account 1 and the pins
// have not changed the provider of the role it runs as. A session recorded
// before accounts were recorded was started on account 1.
func sessionOnCLI(step *model.Step, ctx *model.ExecutionContext, sessionID, owner string, account int) bool {
	if created, ok := ctx.SessionCLIs[sessionID]; ok {
		return created == owner
	}
	return account <= 1 && !ctx.ProviderChanged[stepProfileName(step, ctx)]
}

// recordSessionCLI records cliName, the CLI and account (sessionOwner), as
// the creator of the session sessionID, once: a session continued keeps the
// owner that created it.
func recordSessionCLI(ctx *model.ExecutionContext, sessionID, cliName string) {
	if sessionID == "" || cliName == "" {
		return
	}
	if ctx.SessionCLIs == nil {
		ctx.SessionCLIs = make(map[string]string)
	}
	if _, ok := ctx.SessionCLIs[sessionID]; !ok {
		ctx.SessionCLIs[sessionID] = cliName
	}
}

// buildStepInvocation constructs the CLI invocation args, the adapter's
// process-local spawn environment, and the resolved model for an agent step.
// Construction failures (e.g. a required completion integration that cannot
// be materialized) surface before the CLI is spawned.
func buildStepInvocation(
	step *model.Step,
	ctx *model.ExecutionContext,
	profile *config.ResolvedAgent,
	adapter agentcli.Adapter,
	prompt, sessionID string,
	isResume bool,
	invocationContext agentcli.InvocationContext,
) (args, spawnEnv []string, resolvedModel string, err error) {
	return buildStepInvocationAsking(step, ctx, profile, adapter, prompt, sessionID, isResume, invocationContext, questionMode{})
}

// questionMode is how an interactive step asks the operator (ADR-019): box
// when it runs headless and asks in the box, with the hooks of its question
// tool.
type questionMode struct {
	box   bool
	hooks *agentcli.Questions
	// checks is the step's access to the run's check service, nil for none.
	checks *model.CheckAccess
}

// buildStepInvocationAsking is buildStepInvocation for a step that asks as
// asking says.
func buildStepInvocationAsking(
	step *model.Step,
	ctx *model.ExecutionContext,
	profile *config.ResolvedAgent,
	adapter agentcli.Adapter,
	prompt, sessionID string,
	isResume bool,
	invocationContext agentcli.InvocationContext,
	asking questionMode,
) (args, spawnEnv []string, resolvedModel string, err error) {
	completionExecutable, err := completionExecutableForContext(invocationContext)
	if err != nil {
		return nil, nil, "", fmt.Errorf("resolve completion executable: %w", err)
	}
	input := buildAdapterInput(step, ctx, profile, adapter, prompt, sessionID, isResume, invocationContext, completionExecutable)
	if asking.box {
		// A step that asks in the box is not autonomous: it is told how
		// to ask instead of to go on alone, and keeps its question tool. A
		// Claude turn that gives answers sends no prompt: the call the
		// answers are for runs first.
		input.Prompt = prompt
		if prompt != "" && !isResume && profile.SystemPrompt != "" {
			input.Prompt = profile.SystemPrompt + "\n\n" + prompt
		}
		input.DisallowedTools = slices.DeleteFunc(input.DisallowedTools, func(t string) bool { return t == agentcli.AskTool })
	}
	input.Questions = asking.hooks
	if err := validateCompletionIntegration(&input); err != nil {
		return nil, nil, "", err
	}
	if step.HasTool(model.RunnerToolCheck) {
		executable, err := ProdCaptainExecutable()
		if err != nil {
			return nil, nil, "", fmt.Errorf("resolve the check command's executable: %w", err)
		}
		input.RunnerCommands = append(input.RunnerCommands, agentcli.RunnerCommand{Kind: agentcli.RunnerCommandCheck, Executable: executable})
		// Tasks and exec commands run only through the check service.
		if asking.checks != nil {
			input.CheckSocket = asking.checks.Socket
			input.RunnerCommands = append(input.RunnerCommands,
				agentcli.RunnerCommand{Kind: agentcli.RunnerCommandTask, Executable: executable},
				agentcli.RunnerCommand{Kind: agentcli.RunnerCommandExec, Executable: executable},
				agentcli.RunnerCommand{Kind: agentcli.RunnerCommandDevice, Executable: executable})
		}
	}
	// An edit role writes a handoff, which its prompt tells it to check with
	// `prodcaptain handoff validate` before it ends (#175): prompt.compose names
	// the command from the same executable, and fails the run before this
	// when there is none. An edit role that writes a plan checks it with
	// `prodcaptain plan check` before the operator accepts it (#260), as
	// design.plan_input's arguments say; the command only reads. A read-only
	// role answers instead, and runs no command.
	if step.ReadOnly == nil {
		if executable, err := ProdCaptainExecutable(); err == nil {
			input.RunnerCommands = append(input.RunnerCommands,
				agentcli.RunnerCommand{Kind: agentcli.RunnerCommandHandoffValidate, Executable: executable},
				agentcli.RunnerCommand{Kind: agentcli.RunnerCommandPlanCheck, Executable: executable})
		}
	}
	args, err = agentcli.BuildInvocationArgs(adapter, &input)
	if err != nil {
		return nil, nil, "", err
	}
	if len(args) > 0 {
		if args[0], err = launchExecutable(ctx, args[0]); err != nil {
			return nil, nil, "", err
		}
	}
	spawnEnv, err = agentcli.SpawnEnvForInvocation(adapter, &input)
	if err != nil {
		return nil, nil, "", err
	}
	if len(args) > 0 {
		spawnEnv = append(spawnEnv, agentcli.CopyEnv(args[0], os.Getenv("PATH"))...)
	}
	resolvedModel = input.Model
	if resolvedModel == "" && profile != nil {
		resolvedModel = profile.Model
	}
	return args, spawnEnv, resolvedModel, nil
}

// launchExecutable is the program an agent launch of the CLI called name
// runs: in a run, the one its pins recorded (agentcli.Resolve at run start),
// and a CLI they don't record is refused; outside a run, the one
// agentcli.Executable finds.
func launchExecutable(ctx *model.ExecutionContext, name string) (string, error) {
	cfg, _ := ctx.ProfileStore.(*config.Config)
	path, inRun := cfg.Executable(name)
	switch {
	case !inRun:
		return agentcli.Executable(name, os.Getenv), nil
	case path == "":
		return "", agentcli.UnrecordedError(name)
	}
	return path, nil
}

func buildAdapterInput(
	step *model.Step,
	ctx *model.ExecutionContext,
	profile *config.ResolvedAgent,
	adapter agentcli.Adapter,
	prompt, sessionID string,
	isResume bool,
	invocationContext agentcli.InvocationContext,
	completionExecutable string,
) agentcli.BuildArgsInput {
	// Build the full prompt: [system_prompt] [step prompt]
	fullPrompt := prompt
	if profile.SystemPrompt != "" {
		fullPrompt = profile.SystemPrompt + "\n\n" + fullPrompt
	}
	if invocationContext.IsAutonomous() {
		if !isResume {
			fullPrompt = autonomyPreamble + fullPrompt
		}
		if invocationContext == agentcli.ContextAutonomousInteractive {
			fullPrompt += completionInstruction(completionExecutable)
		}
	} else {
		prefix := buildStepPrefix(step.ID, ctx, ctx.WorkflowResumed, isResume)
		fullPrompt = prefix + fullPrompt + completionInstruction(completionExecutable)
	}

	input := agentcli.BuildArgsInput{
		SessionID:      sessionID,
		Resume:         isResume,
		Model:          profile.Model,
		Effort:         profile.Effort,
		Context:        invocationContext,
		PermissionMode: model.AutonomousPermissionMode(ctx.AutonomousPermissionMode),
		Workdir:        step.Workdir,
		CredentialDeny: ctx.ReadOnlyDeny,
	}
	if ctx.SessionDir != "" {
		input.RunID = filepath.Base(filepath.Clean(ctx.SessionDir))
	}
	if step.ReadOnly != nil {
		input.OutputSchema = step.ReadOnly.Schema
		input.ReadOnly = &agentcli.ReadOnly{Output: stagedAnswer(step.ReadOnly.Answer), Deny: ctx.ReadOnlyDeny}
	}

	// Block AskUserQuestion in autonomous mode so the agent cannot stall
	// waiting for input. Applies to fresh and resumed autonomous sessions alike.
	if invocationContext.IsAutonomous() {
		input.DisallowedTools = []string{"AskUserQuestion"}
	}
	if completionExecutable != "" {
		input.CompletionCommand = &agentcli.CompletionCommand{Executable: completionExecutable, Args: []string{"step", "complete"}}
		input.RunnerCommands = []agentcli.RunnerCommand{{Kind: agentcli.RunnerCommandCompleteStep, Executable: completionExecutable}}
	}

	switch {
	case invocationContext.IsHeadless():
		input.Prompt = fullPrompt
	// Since Claude Code 2.1.267, --system-prompt-snapshot defaults to on and
	// records the system prompt only on the first request. Resumed sessions
	// need current step instructions in the user message. Turning the snapshot
	// off breaks prompt caching, and older Claude versions reject the flag.
	case adapter.SupportsSystemPrompt() && !isResume:
		input.SystemPrompt = fullPrompt
		switch {
		case ctx.WorkflowResumed:
			input.Prompt = fmt.Sprintf("Resume the %s step.", step.ID)
		default:
			input.Prompt = fmt.Sprintf("Let's start the %s step", step.ID)
		}
		if continueMarkerPromptNeedsRefresh(ctx.WorkflowResumed, isResume, invocationContext) {
			input.Prompt += completionInstruction(completionExecutable)
		}
	case profile.SystemPrompt != "":
		input.Prompt = "<system>\n" + fullPrompt + "\n</system>"
	default:
		input.Prompt = fullPrompt
	}

	// Clear the one-shot flag after the first agent step consumes it.
	// Walk up the parent chain so child contexts (loop iterations,
	// sub-workflows) that copied the flag at creation don't re-present it
	// on subsequent iterations via a fresh child context.
	for c := ctx; c != nil; c = c.ParentContext {
		c.WorkflowResumed = false
	}

	return input
}

func continueMarkerPromptNeedsRefresh(workflowResumed, isResume bool, invocationContext agentcli.InvocationContext) bool {
	return !invocationContext.IsHeadless() && (workflowResumed || isResume)
}

func completionExecutableForContext(invocationContext agentcli.InvocationContext) (string, error) {
	if invocationContext.IsHeadless() {
		return "", nil
	}
	executable, err := prodcaptainExecutable()
	if err != nil {
		return "", err
	}
	if executable == "" {
		return "", errors.New("resolved executable path is empty")
	}
	return executable, nil
}

// ProdCaptainExecutable is the absolute path of the prodcaptain executable that
// runner commands name: PRODCAPTAIN_EXECUTABLE, else this process's own.
func ProdCaptainExecutable() (string, error) {
	return prodcaptainExecutable()
}

func prodcaptainExecutable() (string, error) {
	if executable := os.Getenv("PRODCAPTAIN_EXECUTABLE"); filepath.IsAbs(executable) && isExecutableFile(executable) {
		return executable, nil
	}
	executable, err := osExecutableFn()
	if err != nil {
		return "", err
	}
	if executable == "" {
		return "", errors.New("current executable path is empty")
	}
	absolute, err := filepath.Abs(executable)
	if err != nil {
		return "", fmt.Errorf("resolve absolute executable path: %w", err)
	}
	if !isExecutableFile(absolute) {
		return "", fmt.Errorf("current executable %q is not an executable file", absolute)
	}
	return absolute, nil
}

// isExecutableFile reports whether path is an existing, executable regular
// file. A stale or bogus inherited override would otherwise silently break
// both the completion client instruction and the watchdog executable.
func isExecutableFile(path string) bool {
	info, err := os.Stat(path) // #nosec G703 -- the override is an operator-provided absolute path; this stat IS the validation gate before it is trusted.
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func completionInstruction(executable string) string {
	command := agentcli.CompletionCommand{Executable: executable, Args: []string{"step", "complete"}}.ShellCommand()
	if command == "" {
		return ""
	}
	return "\n\nWhen you or the user determine this step is complete, signal it through the ProdCaptain control channel. You MUST run the absolute path command `" + command + "` with your shell tool. The executable path and `step complete` are separate shell words; do not quote the entire command as one word. Run that exact command with no extra arguments as the final action before finishing the current response. Do not merely say that the step is complete."
}

func validateCompletionIntegration(input *agentcli.BuildArgsInput) error {
	if input.Context.IsHeadless() {
		if input.CompletionCommand != nil {
			return errors.New("headless invocation unexpectedly includes a completion command")
		}
		return nil
	}
	if input.CompletionCommand == nil || input.CompletionCommand.Executable == "" {
		return errors.New("interactive invocation is missing its completion command")
	}
	command := input.CompletionCommand.ShellCommand()
	if !strings.Contains(input.Prompt, command) && !strings.Contains(input.SystemPrompt, command) {
		return errors.New("interactive prompt does not include its completion command")
	}
	return nil
}

func runDirectInteractive(args []string, options directRunOptions) (interactive.DirectResult, error) {
	invocation := options.invocation
	if invocation == nil || invocation.ctx == nil {
		return interactive.DirectResult{}, errors.New("direct interactive runner: execution context is unavailable")
	}
	server, err := controlServerForContext(invocation.ctx)
	if err != nil {
		return interactive.DirectResult{}, err
	}
	executable, err := prodcaptainExecutable()
	if err != nil {
		return interactive.DirectResult{}, fmt.Errorf("resolve watchdog executable: %w", err)
	}
	childEnv := agentChildEnvironment(invocation.dropEnv, invocation.spawnEnv)
	var probe agentcli.TurnDurabilityProbe
	if invocation.probe != nil {
		probe = agentcli.DurabilityProbeForEnvironment(invocation.probe, childEnv)
	}
	var resolveSessionID func() string
	if invocation.resolveSessionID != nil {
		resolveSessionID = func() string { return invocation.resolveSessionID(childEnv) }
	}
	direct := interactive.NewDirectRunner(&interactive.DirectOptions{
		UsageCollector: invocation.usageCollector, UsagePlan: invocation.usagePlan,
		Args: args, Workdir: options.workdir, StepID: invocation.stepID,
		SessionID: invocation.sessionID, CLI: invocation.cliName,
		Env: invocation.spawnEnv, DropEnv: invocation.dropEnv,
		Control: server, Probe: probe, ResolveSessionID: resolveSessionID, Foreground: true,
		WatchdogExecutable: executable, Logger: invocation.ctx.AuditLogger,
		Prefix: audit.BuildPrefix(nestingToAudit(invocation.ctx), invocation.stepID),
		Persist: func(metadata *interactive.ProcessMetadata) {
			if invocation.onStarted != nil {
				invocation.onStarted()
			}
			setInteractiveAttempt(invocation.ctx, metadata)
			if invocation.ctx.FlushState != nil {
				invocation.ctx.FlushState()
			}
		},
	})
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	return direct.Run(ctx)
}

func controlServerForContext(ctx *model.ExecutionContext) (*control.ControlServer, error) {
	root := ctx
	for root.ParentContext != nil {
		root = root.ParentContext
	}
	if server, ok := root.Control.(*control.ControlServer); ok && server != nil {
		ctx.Control = server
		return server, nil
	}
	if root.SessionDir == "" {
		return nil, errors.New("create interactive control endpoint: session directory is unavailable")
	}
	proof, err := runlock.ProveHeld(root.SessionDir)
	if err != nil {
		return nil, err
	}
	server, err := control.NewControlServer(&control.ControlConfig{
		RunID: filepath.Base(root.SessionDir), RunDir: root.SessionDir,
		// Not os.TempDir: a long TMPDIR would exceed the socket path limit (E10).
		TempDir:   "/tmp",
		LockProof: proof, Logger: root.AuditLogger,
	})
	if err != nil {
		return nil, err
	}
	root.Control = server
	ctx.Control = server
	return server, nil
}

func ensureRunnerControl(ctx *model.ExecutionContext, invocationContext agentcli.InvocationContext) error {
	if invocationContext.IsHeadless() || ctx.SessionDir == "" {
		return nil
	}
	_, err := controlServerForContext(ctx)
	return err
}

func setInteractiveAttempt(ctx *model.ExecutionContext, metadata *interactive.ProcessMetadata) {
	root := ctx
	for root.ParentContext != nil {
		root = root.ParentContext
	}
	var stored *model.InteractiveAttemptMetadata
	if metadata != nil {
		stored = &model.InteractiveAttemptMetadata{
			ChildPID: metadata.ChildPID, PGID: metadata.PGID,
			StartTime: metadata.StartTime, Socket: metadata.Socket,
		}
	}
	ctx.InteractiveAttempt = stored
	root.InteractiveAttempt = stored
}

func runAgentProcess(runner ProcessRunner, adapter agentcli.Adapter, options *AgentProcessOptions, invocationContext agentcli.InvocationContext, log Logger, suspendHook, resumeHook func() error, direct *directInvocation) (processOutcome StepOutcome, processResult ProcessResult, launched, crashed bool, processErr error) {
	if invocationContext.IsHeadless() {
		return runHeadlessAgentProcess(runner, adapter, options, log)
	}

	// Interactive: release the terminal if a hook is set, then hand it directly to the CLI.
	if suspendHook != nil {
		if err := suspendHook(); err != nil {
			return OutcomeFailed, ProcessResult{}, false, true, err
		}
	}
	directResult, err := interactiveRunnerFn(options.Args, directRunOptions{context: options.Context, workdir: options.Workdir, invocation: direct})
	if resumeHook != nil {
		if resumeErr := resumeHook(); err == nil && resumeErr != nil {
			err = resumeErr
		}
	}
	result := ProcessResult{ExitCode: directResult.ExitCode}
	if directResult.DurabilityFailed && err == nil {
		err = directResult.DurabilityError
	}
	// The cancellation can also end the wait for a finished turn to be durable.
	canceled := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	if canceled && !directResult.Completed && options.Context.Err() != nil {
		return OutcomeAborted, result, directResult.Started, false, errors.Join(ErrRunInterrupted, err)
	}
	if directResult.DurabilityFailed {
		return OutcomeFailed, result, directResult.Started, true, err
	}
	if directResult.Completed {
		if err != nil {
			log.Printf("  warning: interactive turn completed but cleanup failed: %v\n", err)
		}
		return OutcomeSuccess, result, true, false, nil
	}

	if err != nil {
		return OutcomeFailed, result, directResult.Started, !canceled, err
	}

	// CLI exited without a continue trigger.
	log.Printf("\n  CLI session exited. To resume this workflow, run:\n    prodcaptain resume\n\n")
	return OutcomeAborted, result, true, false, nil
}

func runHeadlessAgentProcess(runner ProcessRunner, adapter agentcli.Adapter, options *AgentProcessOptions, log Logger) (processOutcome StepOutcome, processResult ProcessResult, launched, crashed bool, processErr error) {
	// Capture stdout so adapters can parse session IDs from process output.
	result, runErr := runner.RunAgent(options)
	if errors.Is(runErr, ErrAgentGroupSurvived) {
		log.Errorf("  %v\n", runErr)
	}
	if errors.Is(runErr, ErrRunInterrupted) {
		return OutcomeAborted, result, result.Started, false, runErr
	}
	if runErr != nil {
		canceled := errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded)
		return OutcomeFailed, result, result.Started, !canceled, runErr
	}
	if f, ok := adapter.(agentcli.HeadlessResultFilter); ok {
		result.ExitCode, result.Stderr = f.FilterHeadlessResult(result.ExitCode, result.Stdout, result.Stderr)
	}
	if result.ExitCode != 0 {
		return OutcomeFailed, result, true, true, nil
	}
	// Only stderr conveys blocked tool calls; stdout can mention the tool in prose.
	for _, line := range strings.Split(strings.ToLower(result.Stderr), "\n") {
		if strings.Contains(line, "askuserquestion") && isToolDisallowedLine(line) {
			log.Errorf("  autonomous session attempted interactive prompt (AskUserQuestion); treating as failure\n")
			return OutcomeFailed, result, true, false, nil
		}
	}
	return OutcomeSuccess, result, true, false, nil
}

// isToolDisallowedLine returns true if a lowercased output line matches a
// pattern indicating the CLI blocked AskUserQuestion (e.g. "not allowed",
// "not available", "disallowed", "not permitted").
func isToolDisallowedLine(line string) bool {
	return strings.Contains(line, "not allowed") ||
		strings.Contains(line, "not available") ||
		strings.Contains(line, "not supported") ||
		strings.Contains(line, "disallowed") ||
		strings.Contains(line, "not permitted")
}

// recordSessionOnSpawn writes session bookkeeping to ctx and flushes state
// before the agent process runs, so a kill mid-step does not orphan the
// session. It is a no-op when sessionID is empty (Codex fresh sessions discover
// the ID post-hoc).
func recordSessionOnSpawn(step *model.Step, ctx *model.ExecutionContext, sessionID, cliName string, isResume bool) {
	if sessionID == "" {
		return
	}
	recordStartedSession(step, ctx, sessionID, isResume)
	recordSessionCLI(ctx, sessionID, cliName)
	ctx.SessionIDs[step.ID] = sessionID
	if profile := stepProfileName(step, ctx); profile != "" {
		ctx.SessionProfiles[step.ID] = profile
	}
	if model.IsNamedSession(step.Session) {
		ctx.NamedSessions[string(step.Session)] = sessionID
	}
	// A read-only session is never persisted: no later step continues it.
	if step.ReadOnly == nil {
		ctx.LastSessionStepID = step.ID
	}
	if ctx.FlushState != nil {
		ctx.FlushState()
	}
}

func storeDiscoveredSession(
	step *model.Step,
	ctx *model.ExecutionContext,
	discoveredID, cliName string,
	isResume bool,
	log Logger,
) string {
	if discoveredID != "" {
		recordStartedSession(step, ctx, discoveredID, isResume)
		recordSessionCLI(ctx, discoveredID, cliName)
		ctx.SessionIDs[step.ID] = discoveredID
		// stepProfileName reads from the pre-advance LastSessionStepID, so call
		// it before advancing below. Propagates the profile so resume after
		// workflow restart can resolve it for this step.
		if profile := stepProfileName(step, ctx); profile != "" {
			ctx.SessionProfiles[step.ID] = profile
		}
		if model.IsNamedSession(step.Session) {
			ctx.NamedSessions[string(step.Session)] = discoveredID
		}
		if step.ReadOnly == nil {
			ctx.LastSessionStepID = step.ID
		}
		log.Printf("  session: %s\n", discoveredID)
	}
	return discoveredID
}

// recordStartedSession notes, before the step's session records change,
// whether this attempt started the session or continued an earlier one.
func recordStartedSession(step *model.Step, ctx *model.ExecutionContext, sessionID string, isResume bool) {
	key := stepPathString(ctx, step)
	if isResume {
		delete(ctx.StartedSessions, key)
		return
	}
	if ctx.StartedSessions == nil {
		ctx.StartedSessions = make(map[string]string)
	}
	ctx.StartedSessions[key] = sessionID
}

// dropStartedSession reports whether sessionID is the session an unfinished
// attempt of this step started. If it is, it removes the records that point
// the step at it, so the step starts a new session (J5.3). The session a step
// continues from completed steps, and their records, stay.
func dropStartedSession(step *model.Step, ctx *model.ExecutionContext, sessionID string) bool {
	key := stepPathString(ctx, step)
	if started, ok := ctx.StartedSessions[key]; !ok || started != sessionID {
		return false
	}
	delete(ctx.StartedSessions, key)
	if ctx.SessionIDs[step.ID] == sessionID {
		delete(ctx.SessionIDs, step.ID)
	}
	if name := string(step.Session); model.IsNamedSession(step.Session) && ctx.NamedSessions[name] == sessionID {
		delete(ctx.NamedSessions, name)
	}
	return true
}

func emitAgentStart(
	ctx *model.ExecutionContext,
	prefix string,
	startTime time.Time,
	prompt string,
	mode model.StepMode,
	step *model.Step,
	sessionID, cliName, resolvedModel string,
) {
	emitStepStart(ctx, prefix, startTime, map[string]any{
		"prompt":              prompt,
		"mode":                string(mode),
		"session_strategy":    string(step.Session),
		"resolved_session_id": sessionID,
		"model":               resolvedModel,
		"cli":                 cliName,
	})
}

func emitAgentEnd(
	ctx *model.ExecutionContext,
	prefix string,
	startTime time.Time,
	step *model.Step,
	cliName, sessionID string,
	invocationContext agentcli.InvocationContext,
	sessionResumed bool,
	agentInvoked bool,
	discoveredID string,
	outcome StepOutcome,
	stdout, stderr string,
	exitCode *int,
	runErr error,
	extraction *agentcli.UsageExtraction,
	usageErr error,
) {
	resolvedSessionID := discoveredID
	if resolvedSessionID == "" {
		resolvedSessionID = sessionID
	}
	identity := executionIdentity(ctx, step, "step", 0, agentInvoked, cliName, resolvedSessionID)
	identity.SessionResumed = sessionResumed
	data := map[string]any{
		"discovered_session_id":  discoveredID,
		"identity":               identity,
		"usage":                  extraction.Usage,
		"estimated_api_cost_usd": extraction.EstimatedCostUSD,
	}
	if extraction.CostUnavailableReason != "" {
		data["cost_unavailable_reason"] = extraction.CostUnavailableReason
	}
	if extraction.CostReportError != "" {
		data["cost_report_error"] = extraction.CostReportError
	}
	if stdout != "" {
		data["stdout"] = stdout
	}
	if stderr != "" {
		data["stderr"] = stderr
	}
	if exitCode != nil {
		data["exit_code"] = *exitCode
	}
	if runErr != nil {
		data["error"] = runErr.Error()
	}
	if usageErr != nil {
		data["usage_error"] = usageErr.Error()
	}
	emitStepEnd(ctx, prefix, startTime, string(outcome), data, step)
}

//nolint:gocritic // UsageContext is an immutable value shared by adapter capability interfaces.
func extractAgentUsage(adapter agentcli.Adapter, cliName string, invocationContext agentcli.InvocationContext, rawStdout string, usageContext agentcli.UsageContext) (agentcli.UsageExtraction, error) {
	if !invocationContext.IsHeadless() {
		// A session of the direct interactive runner, interactive or
		// autonomous: its collector reads the session's transcript and, for
		// Claude, the status line's reports (E13).
		if collector, ok := adapter.(agentcli.InteractiveUsageCollector); ok {
			plan := agentcli.InteractiveUsagePlan{PrepareErr: model.UnavailableTranscriptSpanUnavailable}
			if usageContext.InteractivePlan != nil {
				plan = *usageContext.InteractivePlan
			}
			return collector.ExtractInteractiveUsage(plan, usageContext), nil
		}
		u := defaultAgentUsage(cliName, false)
		u.Context = &model.ContextMeasurement{Status: model.ContextUnavailable, Reason: u.Reason, Source: "prodcaptain"}
		if invocationContext == agentcli.ContextAutonomousInteractive {
			u.Context.Reason = model.UnavailableContextUnsupported
		}
		return agentcli.UsageExtraction{Usage: u}, nil
	}
	extractor, ok := adapter.(agentcli.UsageExtractor)
	if !ok {
		u := defaultAgentUsage(cliName, true)
		u.Context = &model.ContextMeasurement{Status: model.ContextUnavailable, Reason: model.UnavailableContextUnsupported, Source: "prodcaptain"}
		return agentcli.UsageExtraction{Usage: u}, nil
	}
	var extraction agentcli.UsageExtraction
	var err error
	if contextual, ok := adapter.(agentcli.ContextualUsageExtractor); ok {
		extraction, err = contextual.ExtractUsageWithContext(rawStdout, usageContext)
	} else {
		extraction, err = extractor.ExtractUsage(rawStdout)
	}
	if err != nil {
		return agentcli.UsageExtraction{Usage: model.UsageRecord{
			Context: &model.ContextMeasurement{Status: model.ContextUnavailable, Reason: model.UnavailableParseFailure, Source: "prodcaptain"},
			Status:  model.UsageUnavailable, Reason: model.UnavailableParseFailure,
			CLI: cliName, Source: "prodcaptain",
		}}, fmt.Errorf("%s usage extraction: %w", cliName, err)
	}
	return extraction, nil
}

func defaultAgentUsage(cliName string, headless bool) model.UsageRecord {
	reason := model.UnavailableUnsupportedAdapter
	if !headless {
		reason = model.UnavailableInteractiveContext
	}
	return model.UsageRecord{
		Status: model.UsageUnavailable, Reason: reason, CLI: cliName, Source: "prodcaptain",
	}
}

// buildStepPrefix returns a preamble for interactive prompts that orients the
// agent: which step is starting and (for fresh sessions) which workflow it
// belongs to. workflowResumed is true only on the first step after a --resume
// invocation. isSessionReuse is true when the step reuses a CLI session
// (session: resume) — in that case the workflow description is omitted since
// the agent already received it.
func buildStepPrefix(stepID string, ctx *model.ExecutionContext, workflowResumed, isSessionReuse bool) string {
	var sb strings.Builder

	switch {
	case workflowResumed:
		fmt.Fprintf(&sb, "Resuming step: %q. If you already started on this step, resume from where you left off.\n\n", stepID)
	case isSessionReuse:
		fmt.Fprintf(&sb, "Continuing to step %q.\n\n", stepID)
	case ctx.WorkflowName != "":
		fmt.Fprintf(&sb, "You are running in the %q workflow", ctx.WorkflowName)
		if ctx.WorkflowDescription != "" {
			fmt.Fprintf(&sb, ": %s", ctx.WorkflowDescription)
		}
		fmt.Fprintf(&sb, "\n\nThe current step is %q.\n\n", stepID)
	default:
		fmt.Fprintf(&sb, "The current step is %q.\n\n", stepID)
	}

	sb.WriteString("Before doing anything else, announce that you are starting this step.\n\n")
	return sb.String()
}

func buildAgentPrompt(step *model.Step, ctx *model.ExecutionContext, includeIntakeHandoff bool) (prompt string, err error) {
	prompt, err = textfmt.InterpolateTyped(step.Prompt, ctx.Params, ctx.CapturedVariables, ctx.BuiltinVarsForStep(step.ID))
	if err != nil {
		return "", err
	}
	if includeIntakeHandoff && !strings.Contains(prompt, ctx.IntakeHandoffContents) {
		prompt = "Context from the intake conversation (already provided by the user; do not ask them to repeat it):\n\n" + ctx.IntakeHandoffContents + "\n\n---\n\n" + prompt
	}

	if frame := ctx.RepairFrame; frame != nil && frame.Form == string(model.RepairRerun) && step.ID == frame.Target && ctx.LastFailure != nil {
		evidence := buildRepairEvidenceBlock(ctx.LastFailure.Stdout, ctx.LastFailure.Stderr, guardedResponse(ctx.LastFailure))
		prompt = evidence + "\n\n" + prompt
	}

	return prompt, nil
}

func newIntakeHandoffDelivery(ctx *model.ExecutionContext) *intakeHandoffDelivery {
	return &intakeHandoffDelivery{ctx: ctx, claimed: ctx.ClaimIntakeHandoff()}
}

func (d *intakeHandoffDelivery) Started() {
	if d.claimed && d.started.CompareAndSwap(false, true) {
		d.ctx.CompleteIntakeHandoff(true)
		if d.ctx.FlushState != nil {
			d.ctx.FlushState()
		}
	}
}

func (d *intakeHandoffDelivery) Finish() {
	if d.claimed && !d.started.Load() {
		d.ctx.CompleteIntakeHandoff(false)
	}
}

func resolveSessionID(step *model.Step, ctx *model.ExecutionContext) (string, error) {
	if step.Session == model.SessionResume {
		id, err := session.ResolveResumeSession(ctx)
		if err != nil {
			return "", err
		}
		return id, nil
	}
	if step.Session == model.SessionInherit {
		id, err := session.ResolveInheritSession(ctx)
		if err != nil {
			return "", err
		}
		return id, nil
	}
	if model.IsNamedSession(step.Session) {
		// Returns empty string when the session hasn't been created yet (first use).
		return session.ResolveNamedSession(string(step.Session), ctx), nil
	}
	return "", nil
}

// emitAgentFailure records a pre-spawn agent step failure in the event log and
// surfaces the reason on the step logger — without the latter, the console only
// shows "step failed" while the actual cause is buried in events.jsonl.
func emitAgentFailure(ctx *model.ExecutionContext, prefix string, startTime time.Time, mode string, step *model.Step, errMsg string, log Logger) {
	if log != nil {
		log.Errorf("prodcaptain: step %q: %s\n", step.ID, errMsg)
	}
	emitStepStart(ctx, prefix, startTime, map[string]any{
		"mode":             mode,
		"session_strategy": string(step.Session),
	})
	emitAgentFailureEnd(ctx, prefix, startTime, step, errMsg)
}

// emitAgentPreStartFailure records an invocation-construction failure without
// claiming that the step started. Resolution and adapter construction happen
// before emitAgentStart, so the terminal record is sufficient for diagnostics
// and correctly reports that no agent process was invoked.
func emitAgentPreStartFailure(ctx *model.ExecutionContext, prefix string, startTime time.Time, step *model.Step, errMsg string, log Logger) {
	if log != nil {
		log.Errorf("prodcaptain: step %q: %s\n", step.ID, errMsg)
	}
	emitAgentFailureEnd(ctx, prefix, startTime, step, errMsg)
}

func emitAgentFailureEnd(ctx *model.ExecutionContext, prefix string, startTime time.Time, step *model.Step, errMsg string) {
	// A replay absorbs this failure, and the owning check's evidence must survive it.
	if !replayOpen(ctx) {
		RecordPreStartFailure(ctx, step, prefix, errors.New(errMsg))
	}
	cliName := step.CLI
	if cliName == "" {
		cliName = "claude"
	}
	emitStepEnd(ctx, prefix, startTime, "failed", map[string]any{
		"error":                  errMsg,
		"identity":               executionIdentity(ctx, step, "step", 0, false, cliName, ""),
		"usage":                  model.UsageRecord{Status: model.UsageUnavailable, Reason: model.UnavailableNotInvoked, CLI: cliName, Source: "prodcaptain"},
		"estimated_api_cost_usd": (*float64)(nil),
	}, step)
}
