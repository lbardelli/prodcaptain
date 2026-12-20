package selection

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/model"
)

// statusTimeout bounds a sign-in status command.
const statusTimeout = 30 * time.Second

// RunStatus is the Status that runs the provider's CLI: the one the agent will
// run as (agentcli.Executable).
func RunStatus(ctx context.Context, env []string, name string, args ...string) (exit int, stdout, stderr string, err error) {
	return RunStatusWith(nil)(ctx, env, name, args...)
}

// RunStatusWith is RunStatus running the CLIs a run's pins recorded, paths.
// A run always passes a map, if only an empty one: a CLI it doesn't name is
// refused, as its agent launch is. With nil, a CLI runs as
// agentcli.Executable finds it.
func RunStatusWith(paths map[string]string) Status {
	return func(ctx context.Context, env []string, name string, args ...string) (int, string, string, error) {
		path := paths[name]
		switch {
		case paths == nil:
			path = agentcli.Executable(name, os.Getenv)
		case path == "":
			return -1, "", "", agentcli.UnrecordedError(name)
		}
		return runStatus(ctx, env, name, path, args...)
	}
}

// runStatus runs path, the CLI called name, with args, and with its
// update-disabling setting (agentcli.NoUpdate).
func runStatus(ctx context.Context, env []string, name, path string, args ...string) (exit int, stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	noUpdateEnv, noUpdateArgs := agentcli.NoUpdate(name)
	cmd := exec.CommandContext(ctx, path, append(noUpdateArgs, args...)...) // #nosec G204 -- claude or codex
	cmd.Env = slices.Concat(env, noUpdateEnv, agentcli.CopyEnv(path, envValue(env, "PATH")))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && ctx.Err() == nil {
		return exitErr.ExitCode(), out.String(), errOut.String(), nil
	}
	if err != nil {
		return -1, out.String(), errOut.String(), err
	}
	return 0, out.String(), errOut.String(), nil
}

// Account is the account an agent of a provider launches on, for Launch:
// the variables it adds to the agent's environment, its number, and its
// quota switch (model.AgentLaunch's Env, Account and Switch). An error
// refuses the launch.
type Account func(ctx context.Context, cli string) (model.AgentLaunch, error)

// Launch is the engine's check before every agent launch
// (runner.Options.AgentLaunch): the account the agent runs on, then the
// billing check against the environment the driver gives its agents, run on
// that account, and the names to drop from it. environ is that environment
// (os.Environ when nil), status runs the sign-in status commands (RunStatus
// when nil), and account picks the account (account 1, the CLI's default
// sign-in, when nil).
func Launch(allowAPIBilling bool, environ func() []string, status Status, account Account) model.AgentLaunchFunc {
	if environ == nil {
		environ = os.Environ
	}
	if status == nil {
		status = RunStatus
	}
	return func(ctx context.Context, cli string) (model.AgentLaunch, error) {
		var launch model.AgentLaunch
		if account != nil {
			var err error
			if launch, err = account(ctx, cli); err != nil {
				return model.AgentLaunch{}, err
			}
		}
		drop, err := CheckBillingOn(ctx, cli, environ(), launch.Env, allowAPIBilling, status)
		if err != nil {
			return model.AgentLaunch{}, err
		}
		launch.Drop = drop
		return launch, nil
	}
}

// envValue is key's value in env, the last one winning as exec takes it.
func envValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}
