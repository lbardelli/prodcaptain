package selection

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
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

// RunStatusWith is RunStatus running, for each CLI paths names, that program:
// the one the run's pins recorded for its agents.
func RunStatusWith(paths map[string]string) Status {
	return func(ctx context.Context, env []string, name string, args ...string) (int, string, string, error) {
		path := paths[name]
		if path == "" {
			path = agentcli.Executable(name, os.Getenv)
		}
		return runStatus(ctx, env, path, args...)
	}
}

func runStatus(ctx context.Context, env []string, path string, args ...string) (exit int, stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...) // #nosec G204 -- claude or codex
	cmd.Env = append(env, agentcli.CopyEnv(path, envValue(env, "PATH"))...)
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

// Launch is the engine's check before every agent launch
// (runner.Options.AgentLaunch): the billing check against the environment
// the driver gives its agents, and the names to drop from it. environ is that
// environment (os.Environ when nil), and status runs the sign-in status
// commands (RunStatus when nil).
func Launch(allowAPIBilling bool, environ func() []string, status Status) model.AgentLaunchFunc {
	if environ == nil {
		environ = os.Environ
	}
	if status == nil {
		status = RunStatus
	}
	return func(ctx context.Context, cli string) ([]string, error) {
		return CheckBilling(ctx, cli, environ(), allowAPIBilling, status)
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
