package model

import "context"

// AgentLaunchFunc decides whether an agent CLI may start (ExecutionContext.
// AgentLaunch). It returns the environment variable names to remove from the
// agent's environment, or an error that refuses the launch.
type AgentLaunchFunc func(ctx context.Context, cli string) (drop []string, err error)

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
