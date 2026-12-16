// Package gitx runs git for ProdCaptain. Writes (a commit, a push, a tag) go
// through the same pacer as gh writes: one at a time, at least 1 s apart
// (plan, Phase 2 §1).
package gitx

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"prodcaptain/internal/ghx"
)

// Repo runs git in Dir with Env (nil: this process's environment).
type Repo struct {
	Dir   string
	Env   []string
	Pacer *ghx.Pacer // nil is ghx.Writes
}

// Run runs a git command that changes nothing, and returns its stdout.
func (r Repo) Run(ctx context.Context, args ...string) (string, error) {
	return r.run(ctx, args)
}

// Write runs a git command that changes the repository or its remote, paced
// with every other write, and returns its stdout.
func (r Repo) Write(ctx context.Context, args ...string) (string, error) {
	pacer := r.Pacer
	if pacer == nil {
		pacer = ghx.Writes
	}
	var out string
	err := pacer.Do(ctx, func() error {
		var err error
		out, err = r.run(ctx, args)
		return err
	})
	return out, err
}

func (r Repo) run(ctx context.Context, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- git with the caller's arguments and no shell.
	cmd.Dir, cmd.Env = r.Dir, r.Env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &Error{Args: args, Err: err, Stderr: strings.TrimSpace(stderr.String())}
	}
	return stdout.String(), nil
}

// Error is a git command that failed.
type Error struct {
	Args   []string
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Stderr)
}

func (e *Error) Unwrap() error { return e.Err }
