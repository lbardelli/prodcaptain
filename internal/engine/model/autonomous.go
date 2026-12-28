package model

import "context"

// AgentLaunchFunc decides whether an agent CLI may start (ExecutionContext.
// AgentLaunch), and on which account. It returns what the launch runs with,
// or an error that refuses the launch.
type AgentLaunchFunc func(ctx context.Context, cli string) (AgentLaunch, error)

// stepGoesOnKey marks a launch context whose agent goes on with a step an
// earlier launch began.
type stepGoesOnKey struct{}

// StepGoesOn marks ctx as the launch context of an agent that goes on with
// a step an earlier launch began: a turn of an interactive step in the box
// after the operator replied to its question (ADR-019). What the earlier
// turns wrote, its handoff included, is the step's own, and the launch keeps
// it.
func StepGoesOn(ctx context.Context) context.Context {
	return context.WithValue(ctx, stepGoesOnKey{}, true)
}

// GoesOn reports whether ctx is the launch context of an agent that goes on
// with a step (StepGoesOn).
func GoesOn(ctx context.Context) bool {
	on, _ := ctx.Value(stepGoesOnKey{}).(bool)
	return on
}

// AgentLaunch is what an allowed agent launch runs with (ADR-008).
type AgentLaunch struct {
	// Drop are the environment variable names to remove from the agent's
	// environment.
	Drop []string
	// Env are the variables to add to it: the account's sign-in folder
	// variable, none for account 1, the CLI's default sign-in.
	Env []string
	// Account is the number of the account the agent runs on; 0 is account
	// 1. A session belongs to the account that started it: no other account
	// continues it.
	Account int
	// Switch, when set, is called when the agent stopped on its account's
	// usage limit. It decides whether the step runs again on another account
	// of the same provider, and records that switch; with none left, it may
	// name the earliest reset of the accounts the run may use.
	Switch func(ctx context.Context, q Quota) (AccountSwitch, error)
}

// The environment of an edit step's access to the run's check service
// (ADR-024): the socket, the run, the step and the token the service checks.
// They are removed from every agent's inherited environment and set only on
// the step the service gave them.
const (
	EnvCheckSocket = "PRODCAPTAIN_CHECK_SOCKET"
	EnvCheckRun    = "PRODCAPTAIN_CHECK_RUN"
	EnvCheckStep   = "PRODCAPTAIN_CHECK_STEP"
	EnvCheckToken  = "PRODCAPTAIN_CHECK_TOKEN"
)

// CheckServiceEnv are the check service's variables.
var CheckServiceEnv = []string{EnvCheckSocket, EnvCheckRun, EnvCheckStep, EnvCheckToken}

// CheckServiceFunc gives the edit step at path, which runs on the CLI cli,
// its access to the run's check service (ExecutionContext.CheckService). An
// error refuses the step: it fails before its CLI starts.
type CheckServiceFunc func(ctx context.Context, path, cli string) (CheckAccess, error)

// CheckAccess is one edit step's access to the run's check service, through
// which its agent runs `prodcaptain check`, `task` and `exec`.
type CheckAccess struct {
	// Env are the variables the agent gets: EnvCheckSocket and the others.
	Env []string
	// Socket is the service's socket, resolved, which a Codex step's
	// permission profile allows and no other.
	Socket string
	// End revokes the access, once the step's agent has exited: a request
	// after it is refused.
	End func()
}

// AccountSwitch is what AgentLaunch.Switch decided.
type AccountSwitch struct {
	// From is the account that hit its limit, To the account the step runs
	// on next; To is 0 when no account is left, and the step fails as quota.
	From, To int
	// ResetsAt, when no account is left, is the earliest reset among the
	// accounts the run may use, in Unix seconds; 0 when none is known.
	ResetsAt int64
	// Reason says why, for the run's events.
	Reason string
}

// AutonomousBackend selects how an autonomous agent step runs. The value comes
// from the run's pins (runner.Options), not from a user settings file.
type AutonomousBackend string

// Autonomous backend constants; AutonomousBackendValues lists them.
const (
	BackendHeadless          AutonomousBackend = "headless"
	BackendInteractive       AutonomousBackend = "interactive"
	BackendInteractiveClaude AutonomousBackend = "interactive-claude"
)

// AutonomousPermissionMode selects how much an autonomous agent may do without
// asking. The value comes from the run's pins (runner.Options).
type AutonomousPermissionMode string

// Autonomous permission mode constants.
const (
	PermissionModeConservative AutonomousPermissionMode = "conservative"
	PermissionModeYOLO         AutonomousPermissionMode = "yolo"
)

// EffectiveAutonomousPermissionMode returns mode when it is yolo and
// conservative for every other value, the empty one included.
func EffectiveAutonomousPermissionMode(mode AutonomousPermissionMode) AutonomousPermissionMode {
	if mode == PermissionModeYOLO {
		return PermissionModeYOLO
	}
	return PermissionModeConservative
}
