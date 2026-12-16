// Package ghx runs gh for every GitHub read and write ProdCaptain makes. Writes
// go one at a time, at least 1 s apart; a rate limit waits and retries; any
// other 403 fails at once as a permission error with a next action (plan,
// Phase 2 §1; architecture, External constraints: GitHub).
package ghx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnvGH names the program to run in place of gh, so a test can stand in the
// recording stub (architecture, Processes and environment: test overrides).
const EnvGH = "PRODCAPTAIN_GH"

// Executable is the gh to run: the one EnvGH names, else gh on PATH.
func Executable(getenv func(string) string) string {
	if path := getenv(EnvGH); path != "" {
		return path
	}
	return "gh"
}

const (
	// WriteGap is the least time between the end of one write and the start
	// of the next.
	WriteGap = time.Second
	// FirstWait is the wait after a rate limit that names no retry-after; each
	// further one doubles it.
	FirstWait = 60 * time.Second
	// MaxWait is the most a request waits on rate limits in all. A limit that
	// would take it past this fails the step, and resume continues it.
	MaxWait = 15 * time.Minute
)

// Clock tells the time and waits. Tests use a fake one, so no test sleeps.
type Clock interface {
	Now() time.Time
	// Sleep waits d, or returns ctx's error when ctx ends first.
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RealClock is the wall clock.
var RealClock Clock = realClock{}

// Pacer runs writes one at a time, at least Gap apart. The gh and git
// wrappers of one process share Writes.
type Pacer struct {
	Gap   time.Duration
	Clock Clock // nil is RealClock

	mu   sync.Mutex
	last time.Time // when the last write ended; zero before the first
}

// Writes is the pacer every write in this process goes through.
var Writes = &Pacer{Gap: WriteGap, Clock: RealClock}

// Do runs write once no other write is running and Gap has passed since the
// last one ended. It returns ctx's error, without running write, when ctx
// ends while it waits.
func (p *Pacer) Do(ctx context.Context, write func() error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	clock := p.Clock
	if clock == nil {
		clock = RealClock
	}
	if !p.last.IsZero() {
		if err := clock.Sleep(ctx, p.last.Add(p.Gap).Sub(clock.Now())); err != nil {
			return err
		}
	} else if err := ctx.Err(); err != nil {
		return err
	}
	defer func() { p.last = clock.Now() }()
	return write()
}

// Client runs gh in Dir with Env (nil: this process's environment).
type Client struct {
	Path  string // the gh to run; "" is Executable, reading Env
	Dir   string
	Env   []string
	Clock Clock  // nil is RealClock
	Pacer *Pacer // nil is Writes
}

// Request is one gh command. Stdin, when set, is the command's input, given
// again on each retry.
type Request struct {
	Args  []string
	Stdin []byte
	Write bool // paced: one at a time, at least WriteGap apart
}

// Read runs a gh command that changes nothing, and returns its stdout.
func (c *Client) Read(ctx context.Context, args ...string) ([]byte, error) {
	return c.Do(ctx, Request{Args: args})
}

// Write runs a gh command that changes something on GitHub, and returns its
// stdout.
func (c *Client) Write(ctx context.Context, args ...string) ([]byte, error) {
	return c.Do(ctx, Request{Args: args, Write: true})
}

// Do runs r and returns its stdout. A rate limit waits for its retry-after,
// else FirstWait doubling on each limit, and tries again; past MaxWait in all
// it returns a *RateLimitError. Any other 403 returns a *PermissionError at
// once. Any other failure returns a *CommandError.
func (c *Client) Do(ctx context.Context, r Request) ([]byte, error) {
	clock := c.Clock
	if clock == nil {
		clock = RealClock
	}
	var waited time.Duration
	backoff := FirstWait
	for {
		out, err := c.try(ctx, r)
		var ce *CommandError
		if !errors.As(err, &ce) {
			return out, err
		}
		kind, retryAfter := classify(ce.Output(), clock.Now())
		switch kind {
		case permission:
			return nil, &PermissionError{Args: r.Args, Message: ce.Message(), Next: permissionNext(r.Args, ce.Output())}
		case rateLimited:
			wait := retryAfter
			if wait <= 0 {
				wait, backoff = backoff, backoff*2
			}
			if waited+wait > MaxWait {
				return nil, &RateLimitError{Args: r.Args, Waited: waited, Message: ce.Message()}
			}
			if err := clock.Sleep(ctx, wait); err != nil {
				return nil, err
			}
			waited += wait
		default:
			return nil, ce
		}
	}
}

// try runs r once, paced when it writes.
func (c *Client) try(ctx context.Context, r Request) ([]byte, error) {
	if !r.Write {
		return c.run(ctx, r)
	}
	pacer := c.Pacer
	if pacer == nil {
		pacer = Writes
	}
	var out []byte
	err := pacer.Do(ctx, func() error {
		var err error
		out, err = c.run(ctx, r)
		return err
	})
	return out, err
}

func (c *Client) run(ctx context.Context, r Request) ([]byte, error) {
	path := c.Path
	if path == "" {
		path = Executable(c.getenv)
	}
	cmd := exec.CommandContext(ctx, path, r.Args...) // #nosec G204 -- gh, or the stub a test names, with the caller's arguments and no shell.
	cmd.Dir, cmd.Env = c.Dir, c.Env
	if r.Stdin != nil {
		cmd.Stdin = bytes.NewReader(r.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &CommandError{Args: r.Args, Err: err, Stdout: stdout.String(), Stderr: stderr.String()}
	}
	return stdout.Bytes(), nil
}

// getenv reads the environment gh runs with.
func (c *Client) getenv(key string) string {
	if c.Env == nil {
		return os.Getenv(key)
	}
	v := ""
	for _, kv := range c.Env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val // the last one wins, as exec does
		}
	}
	return v
}

// CommandError is a gh command that failed for a reason other than a rate
// limit or a permission.
type CommandError struct {
	Args           []string
	Err            error
	Stdout, Stderr string
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("gh %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Message())
}

func (e *CommandError) Unwrap() error { return e.Err }

// Output is the command's stdout and stderr, where gh prints the response
// headers (gh api --include) and the error.
func (e *CommandError) Output() string { return e.Stdout + "\n" + e.Stderr }

// Message is what gh printed on stderr, else stdout, trimmed.
func (e *CommandError) Message() string {
	if m := strings.TrimSpace(e.Stderr); m != "" {
		return m
	}
	return strings.TrimSpace(e.Stdout)
}

// RateLimitError is a request still rate limited after MaxWait of waiting.
// The step fails; resume continues it.
type RateLimitError struct {
	Args    []string
	Waited  time.Duration
	Message string
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("gh %s: GitHub rate limit after waiting %s: %s", strings.Join(e.Args, " "), e.Waited, e.Message)
}

// Next is the operator's next action.
func (e *RateLimitError) Next() string {
	return "wait for GitHub's rate limit to reset, then resume the run"
}

// PermissionError is a 403 that is not a rate limit. It fails at once.
type PermissionError struct {
	Args    []string
	Message string
	Next    string // the operator's next action
}

func (e *PermissionError) Error() string {
	return fmt.Sprintf("gh %s: permission denied: %s; %s", strings.Join(e.Args, " "), e.Message, e.Next)
}

type limit int

const (
	other limit = iota
	rateLimited
	permission
)

var (
	statusRE     = regexp.MustCompile(`\bHTTP(?:/[0-9.]+)? (\d{3})\b`)
	retryAfterRE = regexp.MustCompile(`(?im)^retry-after:[ \t]*(.+?)[ \t\r]*$`)
	remainingRE  = regexp.MustCompile(`(?im)^x-ratelimit-remaining:[ \t]*0[ \t\r]*$`)
	scopesRE     = regexp.MustCompile(`(?i)missing required scopes? \[([^\]]+)\]|requires one of the following scopes: \[([^\]]+)\]`)
)

// classify reads a failed command's output. A 429, or a 403 with a
// retry-after, x-ratelimit-remaining: 0 or the "secondary rate limit"
// message, is a rate limit, waiting retryAfter when one is given. Any other
// 403 is a permission error.
func classify(output string, now time.Time) (l limit, retryAfter time.Duration) {
	var is403, is429 bool
	for _, m := range statusRE.FindAllStringSubmatch(output, -1) {
		is403 = is403 || m[1] == "403"
		is429 = is429 || m[1] == "429"
	}
	m := retryAfterRE.FindStringSubmatch(output)
	if m != nil {
		retryAfter = parseRetryAfter(m[1], now)
	}
	switch {
	case is429:
		return rateLimited, retryAfter
	case !is403:
		return other, 0
	case m != nil, remainingRE.MatchString(output), strings.Contains(strings.ToLower(output), "secondary rate limit"):
		return rateLimited, retryAfter
	default:
		return permission, 0
	}
}

// parseRetryAfter reads seconds or an HTTP date; 0 when it is neither or has
// passed.
func parseRetryAfter(v string, now time.Time) time.Duration {
	if s, err := strconv.Atoi(v); err == nil {
		return time.Duration(max(s, 0)) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// permissionNext names the scope to add when gh or the command names one.
func permissionNext(args []string, output string) string {
	scope := ""
	if m := scopesRE.FindStringSubmatch(output); m != nil {
		scopes := strings.FieldsFunc(m[1]+m[2], func(r rune) bool { return r == ',' || r == ' ' || r == '\'' || r == '"' })
		scope = strings.Join(scopes, ",")
	} else if len(args) > 0 && args[0] == "project" {
		scope = "project"
	}
	if scope != "" {
		return fmt.Sprintf("add the `%s` scope with `gh auth refresh -s %s`, then resume the run", scope, scope)
	}
	return "check that the gh account can write to the repository with `gh auth status`, add any missing scope with `gh auth refresh -s <scope>`, then resume the run"
}
