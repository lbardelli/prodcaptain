package exec

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/control"
	"prodcaptain/internal/engine/model"
)

// AgentInvocation contains the resolved inputs for one agent CLI invocation.
// Workflow-step and agent-call wrappers resolve their own policy and lifecycle
// concerns before using this shared execution core.
type AgentInvocation struct {
	Context context.Context
	Adapter agentcli.Adapter
	Args    []string
	Env     []string
	DropEnv []string
	Workdir string
	Prefix  string
	// OutputCopySuffix keeps a separate raw-output copy for this invocation.
	OutputCopySuffix string

	StdoutWrapper func(io.Writer) io.Writer
	StderrWrapper func(io.Writer) io.Writer
	Supervision   AgentProcessSupervision

	InvocationContext agentcli.InvocationContext
	CLI               string
	Model             string
	Effort            string
	SessionID         string
	SessionResumed    bool

	Log         Logger
	SuspendHook func() error
	ResumeHook  func() error
	OnStarted   func()
	OnExited    func(int)
	direct      *directInvocation
	Now         func() time.Time
}

// AgentInvocationResult is reusable execution evidence. It deliberately does
// not contain workflow-step audit, capture, or state-transition semantics.
type AgentInvocationResult struct {
	Outcome    StepOutcome
	Response   string
	Stdout     string
	Stderr     string
	ExitCode   int
	Crashed    bool
	CrashError string
	// Quota is set when a crashed headless turn's adapter classified it as
	// quota (E4).
	Quota *model.Quota
	// ModelRefused is set when a crashed headless turn's adapter found that
	// its CLI refused the model, and the turn wasn't quota (#93).
	ModelRefused *model.ModelRefusal
	// Violation is set when a read-only step wrote to the worktree or ran
	// with tools able to (P7): its failure is never a warning.
	Violation bool

	CLI                 string
	Model               string
	SessionID           string
	DiscoveredSessionID string
	SessionResumed      bool

	Usage                 model.UsageRecord
	EstimatedCostUSD      *float64
	CostUnavailableReason model.UnavailableReason
	CostReportError       string
	UsageError            error

	StartedAt   time.Time
	FinishedAt  time.Time
	Duration    time.Duration
	CLILaunched bool
}

// InvokeAgent executes one resolved agent invocation and returns typed output,
// identity, session-discovery, usage, cost, timing, and launch evidence.
//
//nolint:funlen // Invocation assembles one process result and its usage evidence.
func InvokeAgent(input *AgentInvocation, runner ProcessRunner, fallbackLog Logger) (AgentInvocationResult, error) {
	now := input.Now
	if now == nil {
		now = time.Now
	}
	startedAt := now()
	ctx := input.Context
	if ctx == nil {
		ctx = context.Background()
	}
	log := input.Log
	if log == nil {
		log = fallbackLog
	}
	stdoutWrapper := input.StdoutWrapper
	if stdoutWrapper == nil {
		if wrapper, ok := input.Adapter.(agentcli.StdoutWrapper); ok {
			stdoutWrapper = wrapper.WrapStdout
		}
	}
	stderrWrapper := input.StderrWrapper
	if stderrWrapper == nil {
		if wrapper, ok := input.Adapter.(agentcli.StderrWrapper); ok {
			stderrWrapper = wrapper.WrapStderr
		}
	}
	supervision := input.Supervision
	if !supervision.ProcessGroup {
		supervision.ProcessGroup = true
	}
	dropEnv := append([]string(nil), input.DropEnv...)
	dropEnv = append(dropEnv, control.EnvironmentVariables()...)
	processOptions := AgentProcessOptions{
		Context: ctx, Args: input.Args, CaptureStdout: true,
		Env: input.Env, DropEnv: dropEnv, Workdir: input.Workdir,
		Prefix: input.Prefix, OutputCopySuffix: input.OutputCopySuffix, StdoutWrapper: stdoutWrapper,
		StderrWrapper: stderrWrapper, Supervision: supervision, OnStarted: input.OnStarted, startedOnce: &sync.Once{},
	}
	direct := input.direct
	if direct != nil {
		invocationCopy := *direct
		invocationCopy.spawnEnv = append([]string(nil), input.Env...)
		invocationCopy.dropEnv = append([]string(nil), dropEnv...)
		invocationCopy.onStarted = processOptions.NotifyStarted
		direct = &invocationCopy
	}
	usageContext := agentcli.UsageContext{Workdir: input.Workdir, Env: agentChildEnvironment(dropEnv, input.Env)}
	prepareInvocationUsage(input, &processOptions, direct, &usageContext)
	usageContext.StartedAt = time.Now()
	outcome, processResult, launched, crashed, runErr := runAgentProcess(
		runner, input.Adapter, &processOptions, input.InvocationContext, log,
		input.SuspendHook, input.ResumeHook, direct,
	)
	if launched && input.OnExited != nil {
		input.OnExited(processResult.ExitCode)
	}
	if launched {
		processOptions.NotifyStarted()
	}
	extraction, usageErr := extractAgentUsage(input.Adapter, input.CLI, input.InvocationContext, processResult.Stdout, usageContext)
	if !launched {
		extraction.Usage.Context = nil
	}
	attachInvocationIdentity(&extraction.Usage, input.CLI, input.Model, input.Effort)
	result := AgentInvocationResult{
		Outcome: outcome, Stdout: processResult.Stdout, Stderr: processResult.Stderr,
		Crashed:  crashed,
		ExitCode: processResult.ExitCode, CLI: input.CLI, Model: input.Model,
		SessionID: input.SessionID, SessionResumed: input.SessionResumed,
		Usage: extraction.Usage, EstimatedCostUSD: extraction.EstimatedCostUSD,
		CostUnavailableReason: extraction.CostUnavailableReason,
		CostReportError:       extraction.CostReportError,
		UsageError:            usageErr, StartedAt: startedAt, CLILaunched: launched,
	}
	if runErr != nil {
		result.CrashError = runErr.Error()
	}
	if crashed && runErr == nil && input.InvocationContext.IsHeadless() {
		if classifier, ok := input.Adapter.(agentcli.QuotaClassifier); ok {
			if quota, found := classifier.ClassifyQuota(processResult.ExitCode, processResult.Stdout, processResult.Stderr); found {
				if confirmer, ok := input.Adapter.(agentcli.QuotaConfirmer); ok && !quota.Structured && len(input.Args) > 0 {
					quota = confirmer.ConfirmQuota(ctx, AgentChildRun(runner, &processOptions), input.Args[0], quota)
				}
				if ctx.Err() != nil {
					// The run was stopped while the account was asked: it stops,
					// and never parks on a quota it could not confirm.
					runErr = ErrRunInterrupted
					result.Outcome, result.Crashed, result.CrashError = OutcomeAborted, false, runErr.Error()
				} else {
					result.Quota = &quota
				}
			}
		}
		if classifier, ok := input.Adapter.(agentcli.ModelRefusalClassifier); ok && result.Quota == nil && result.Crashed {
			if evidence, refused := classifier.ClassifyModelRefusal(processResult.ExitCode, processResult.Stdout, processResult.Stderr); refused {
				result.ModelRefused = &model.ModelRefusal{Model: input.Model, Evidence: evidence}
			}
		}
	}
	if runErr == nil {
		result.Response = processResult.Stdout
		if filter, ok := input.Adapter.(agentcli.OutputFilter); ok {
			result.Response = filter.FilterOutput(processResult.Stdout)
		}
	}
	if launched {
		result.DiscoveredSessionID = discoverInvocationSessionID(input, startedAt, processResult.Stdout, usageContext.Env)
	}
	result.FinishedAt = now()
	result.Duration = result.FinishedAt.Sub(result.StartedAt)
	return result, runErr
}

// AgentChildRun runs a further child of a turn, such as a quota probe, as
// runner runs the turn's own: with its environment, working folder and
// process-group supervision, its group recorded while it runs. Its output
// goes only to the writers given, never to the run's log.
func AgentChildRun(runner ProcessRunner, turn *AgentProcessOptions) agentcli.SupervisedRun {
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
		_, err := runner.RunAgent(&AgentProcessOptions{
			Context: ctx, Args: args, Env: turn.Env, DropEnv: turn.DropEnv, Workdir: turn.Workdir,
			Stdin:         stdin,
			StdoutWrapper: func(io.Writer) io.Writer { return stdout },
			StderrWrapper: func(io.Writer) io.Writer { return stderr },
			Supervision:   turn.Supervision,
		})
		return err
	}
}

// agentChildEnvironment is the environment an agent child starts with: the
// driver's own, without the dropped variables, plus the spawn additions.
// Sign-in folder lookups (E5) read it.
func agentChildEnvironment(drop, additions []string) []string {
	return BuildAgentEnvironment(os.Environ(), drop, additions)
}

func discoverInvocationSessionID(input *AgentInvocation, startedAt time.Time, stdout string, env []string) string {
	if input == nil || input.Adapter == nil {
		return ""
	}
	opts := &agentcli.DiscoverOptions{
		SpawnTime: startedAt, PresetID: input.SessionID,
		Headless:      input.InvocationContext.IsHeadless(),
		ProcessOutput: stdout, Workdir: input.Workdir, Env: env,
	}
	return input.Adapter.DiscoverSessionID(opts)
}

func attachInvocationIdentity(usage *model.UsageRecord, requestedCLI, requestedModel, requestedEffort string) {
	usage.Identity.RequestedCLI = requestedCLI
	usage.Identity.RequestedModel = requestedModel
	usage.Identity.RequestedEffort = requestedEffort
	usage.Identity.EffectiveCLI = usage.CLI
	if usage.Identity.EffectiveCLI == "" {
		usage.Identity.EffectiveCLI = requestedCLI
		usage.CLI = requestedCLI
	}
	if usage.Provider != "" {
		usage.Identity.EffectiveProvider = usage.Provider
		usage.Identity.ProviderSource = model.IdentitySourceAdapter
	} else if provider := invocationProvider(requestedCLI, requestedModel); provider != "" {
		usage.Provider = provider
		usage.Identity.EffectiveProvider = provider
		usage.Identity.ProviderSource = model.IdentitySourceInvocation
	}
	if usage.Model != "" {
		usage.Identity.EffectiveModel = usage.Model
		usage.Identity.ModelSource = model.IdentitySourceTelemetry
	} else if requestedModel != "" {
		usage.Model = requestedModel
		usage.Identity.EffectiveModel = requestedModel
		usage.Identity.ModelSource = model.IdentitySourceInvocation
	}
	if requestedEffort != "" {
		usage.Identity.EffectiveEffort = requestedEffort
		usage.Identity.EffortSource = model.IdentitySourceInvocation
	}
}

func invocationProvider(cliName, modelName string) string {
	switch cliName {
	case "claude":
		return "anthropic"
	case "codex":
		return "openai"
	}
	return ""
}

// prepareInvocationUsage prepares the usage collection of a session the
// direct interactive runner starts: an interactive step's, which runs in a
// terminal through resume --attach, or an autonomous one on the interactive
// backend. For Claude, the status line records the usage through
// `prodcaptain internal statusline-record` (E13).
func prepareInvocationUsage(input *AgentInvocation, processOptions *AgentProcessOptions, direct *directInvocation, usageContext *agentcli.UsageContext) {
	if input.InvocationContext.IsHeadless() {
		return
	}
	collector, ok := input.Adapter.(agentcli.InteractiveUsageCollector)
	if !ok {
		return
	}
	if direct != nil && direct.ctx != nil {
		usageContext.StateDir = direct.ctx.SessionDir
		if input.Prefix != "" {
			identity := executionIdentity(direct.ctx, &model.Step{ID: direct.stepID}, "step", 0, true, input.CLI, input.SessionID)
			prefix := strings.NewReplacer("/", "-", `\`, "-").Replace(input.Prefix)
			reportName := fmt.Sprintf("%s-%d.statusline.jsonl", prefix, max(1, attemptForIdentity(direct.ctx, &identity)))
			usageContext.ReportName = &reportName
		}
	}
	plan, err := collector.PrepareInteractiveUsage(input.SessionID, input.SessionResumed, *usageContext)
	if err != nil {
		plan.PrepareErr = model.UnavailableTranscriptSpanUnavailable
		plan.ReportEnabled = false
		plan.ReportError = err.Error()
	}
	usageContext.InteractivePlan = &plan
	if executable, err := prodcaptainExecutable(); err == nil {
		processOptions.Args = agentcli.MergeInteractiveUsageSettings(processOptions.Args, &plan, executable)
	} else {
		plan.ReportEnabled = false
		plan.ReportReason = model.UnavailableCostReportUnavailable
		if plan.ReportError == "" {
			plan.ReportError = err.Error()
		}
		if plan.ReportPath != "" {
			_ = os.Remove(plan.ReportPath) // #nosec G703 -- path is the invocation's freshly created report file.
		}
	}
	if direct != nil {
		direct.usageCollector = collector
		direct.usagePlan = plan
	}
}
