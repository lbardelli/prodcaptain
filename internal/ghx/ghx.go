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
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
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
	// MinWait is the least wait after a rate limit, so that a retry-after of 0
	// or of a time gone by still ends within MaxWait.
	MinWait = time.Second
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

// Pacer runs writes one at a time, each starting at least Gap after the last
// one ended. With Lock set, that holds across processes too: the pacer holds
// an flock on Lock across the gap and the write, and keeps in it when the
// last write ended. The gh and git wrappers share Writes.
type Pacer struct {
	Gap   time.Duration
	Clock Clock  // nil is RealClock
	Lock  string // the lock file every process shares; "" paces this process only

	once sync.Once
	sem  chan struct{} // held by this process's running write
	last time.Time     // when this process's last write ended; zero before the first
}

// Writes is the pacer every GitHub write goes through, paced across every
// ProdCaptain process by WritesLock.
var Writes = &Pacer{Gap: WriteGap, Clock: RealClock, Lock: WritesLock(os.Getenv)}

// WritesLock is the lock file that paces GitHub writes across processes:
// $PRODCAPTAIN_HOME/locks/writes.lock, else ~/.prodcaptain/locks/writes.lock. With
// neither PRODCAPTAIN_HOME nor HOME set it is "", and writes are paced in this
// process only.
func WritesLock(getenv func(string) string) string {
	home := getenv("PRODCAPTAIN_HOME")
	if home == "" {
		if h := getenv("HOME"); h != "" {
			home = filepath.Join(h, ".prodcaptain")
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, "locks", "writes.lock")
}

// lockPoll is how often a write waiting for another process's write tries the
// lock again.
const lockPoll = 10 * time.Millisecond

// Do runs write once no other write is running and Gap has passed since the
// last one ended. It returns ctx's error, without running write, as soon as
// ctx ends while it waits for another write or for the gap.
func (p *Pacer) Do(ctx context.Context, write func() error) error {
	p.once.Do(func() { p.sem = make(chan struct{}, 1) })
	select {
	case p.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.sem }()
	clock := p.Clock
	if clock == nil {
		clock = RealClock
	}
	last := p.last
	var lock *os.File
	if p.Lock != "" {
		f, err := lockFile(ctx, p.Lock)
		if err != nil {
			return err
		}
		defer unlockFile(f)
		lock, last = f, readLast(f)
	}
	if !last.IsZero() {
		if err := clock.Sleep(ctx, last.Add(p.Gap).Sub(clock.Now())); err != nil {
			return err
		}
	} else if err := ctx.Err(); err != nil {
		return err
	}
	err := write()
	p.last = clock.Now()
	if lock != nil {
		// A write that ran is never reported as failed because its end could
		// not be kept: the caller could run it again.
		_ = writeLast(lock, p.last)
	}
	return err
}

// lockFile opens path and takes its flock, trying again every lockPoll until
// it has it or ctx ends.
func lockFile(ctx context.Context, path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("pace GitHub writes: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) // #nosec G304 -- ProdCaptain's own lock file.
	if err != nil {
		return nil, fmt.Errorf("pace GitHub writes: %w", err)
	}
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) // #nosec G115 -- live file descriptor
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("pace GitHub writes: lock %s: %w", path, err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func unlockFile(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) // #nosec G115 -- live file descriptor
	_ = f.Close()
}

// readLast is when the last write ended, as the lock file keeps it in Unix
// nanoseconds; zero when it keeps none.
func readLast(f *os.File) time.Time {
	data, err := io.ReadAll(io.NewSectionReader(f, 0, 64))
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(0, n)
}

func writeLast(f *os.File, end time.Time) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt([]byte(strconv.FormatInt(end.UnixNano(), 10)+"\n"), 0)
	return err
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

// Do runs r and returns its stdout. A rate limit waits for its retry-after
// (at least MinWait), else FirstWait doubling on each limit, and tries again;
// past MaxWait in all it returns a *RateLimitError. Any other 403 returns a
// *PermissionError at once. Any other failure returns a *CommandError.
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
		kind, retryAfter, given := classify(ce.header, ce.Stderr, clock.Now())
		switch kind {
		case permission:
			return nil, &PermissionError{Args: r.Args, Message: ce.Message(), Next: permissionNext(r.Args, ce.Output())}
		case rateLimited:
			wait := max(retryAfter, MinWait)
			if !given {
				wait, backoff = backoff, backoff*2
			}
			if wait > MaxWait-waited {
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
	args, strip, silent := apiArgs(r.Args)
	cmd := exec.CommandContext(ctx, path, args...) // #nosec G204 -- gh, or the stub a test names, with the caller's arguments and no shell.
	cmd.Dir, cmd.Env = c.Dir, c.Env
	if r.Stdin != nil {
		cmd.Stdin = bytes.NewReader(r.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	out, header := stdout.Bytes(), ""
	if len(args) > 0 && args[0] == "api" { // only gh api prints headers; any other stdout is payload
		var body []byte
		header, body = splitHeaders(out, slices.Contains(args, "--paginate"))
		if strip {
			out = body
		}
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &CommandError{Args: r.Args, Err: runErr, Stdout: string(out), Stderr: stderr.String(), header: header}
	}
	if silent {
		return nil, nil
	}
	return out, nil
}

// apiArgs is what run passes gh for args. A gh api call gets --include when
// it lacks it, so that a failure is classified from its status and headers;
// strip tells run to take them out of stdout again. --silent comes out, as gh
// then prints no headers either; silent tells run to return no stdout.
func apiArgs(args []string) (sent []string, strip, silent bool) {
	if len(args) == 0 || args[0] != "api" {
		return args, false, false
	}
	include := false
	rest := make([]string, 0, len(args))
	for i, a := range args[1:] {
		if a == "--" {
			rest = append(rest, args[1+i:]...)
			break
		}
		switch a {
		case "-i", "--include", "--include=true":
			include = true
		case "--silent", "--silent=true":
			silent = true
			continue
		}
		rest = append(rest, a)
	}
	if !include {
		rest = append([]string{"--include"}, rest...)
	}
	return append([]string{"api"}, rest...), !include, silent
}

// headerRE is one response's status line and headers exactly as gh api
// --include prints them: the status line, each header ending in CRLF, then
// an empty CRLF line. A JSON body can hold no raw CR, so none matches inside
// one.
var headerRE = regexp.MustCompile(`HTTP/[0-9.]+ [0-9]{3}[^\r\n]*\n(?:[^\s:]+:[^\r\n]*\r\n)*\r\n`)

// splitHeaders takes the response headers gh printed out of stdout. It
// returns the last response's (the one that failed, when one did) and stdout
// without any. A single response's are at the start of stdout; with
// --paginate each page's come before its body.
func splitHeaders(stdout []byte, paginate bool) (header string, body []byte) {
	if !paginate {
		if m := headerRE.FindIndex(stdout); m != nil && m[0] == 0 {
			return string(stdout[:m[1]]), stdout[m[1]:]
		}
		return "", stdout
	}
	ms := headerRE.FindAllIndex(stdout, -1)
	if ms == nil {
		return "", stdout
	}
	body = make([]byte, 0, len(stdout))
	at := 0
	for _, m := range ms {
		body = append(body, stdout[at:m[0]]...)
		at = m[1]
	}
	last := ms[len(ms)-1]
	return string(stdout[last[0]:last[1]]), append(body, stdout[at:]...)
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
	Stdout, Stderr string // Stdout as the caller would have had it

	header string // the failed response's status line and headers, when gh printed them
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("gh %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Message())
}

func (e *CommandError) Unwrap() error { return e.Err }

// Output is the command's stdout and stderr.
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
	headerStatusRE = regexp.MustCompile(`^HTTP/[0-9.]+ ([0-9]{3})`)
	diagnosticRE   = regexp.MustCompile(`(?m)^HTTP ([0-9]{3}): |\(HTTP ([0-9]{3})\)\r?$`)
	retryAfterRE   = regexp.MustCompile(`(?im)^retry-after:[ \t]*(.+?)[ \t\r]*$`)
	remainingRE    = regexp.MustCompile(`(?im)^x-ratelimit-remaining:[ \t]*0[ \t\r]*$`)
	scopesRE       = regexp.MustCompile(`(?i)missing required scopes? \[([^\]]+)\]|requires one of the following scopes: \[([^\]]+)\]`)
)

// classify reads a failed command's response headers, when gh printed them,
// and gh's error on stderr; never a response body. The status is the
// headers', else the last one gh's error line names ("HTTP 403: …" at a
// line's start, or "… (HTTP 403)" at its end). A 429, or a 403 with a
// retry-after, x-ratelimit-remaining: 0 or gh's "secondary rate limit"
// error, is a rate limit, waiting retryAfter when given says one was. Any
// other 403 is a permission error.
func classify(header, stderr string, now time.Time) (l limit, retryAfter time.Duration, given bool) {
	status := ""
	if m := headerStatusRE.FindStringSubmatch(header); m != nil {
		status = m[1]
	} else if ms := diagnosticRE.FindAllStringSubmatch(stderr, -1); ms != nil {
		last := ms[len(ms)-1]
		status = last[1] + last[2]
	}
	m := retryAfterRE.FindStringSubmatch(header)
	if m != nil {
		retryAfter, given = parseRetryAfter(m[1], now)
	}
	switch {
	case status == "429":
		return rateLimited, retryAfter, given
	case status != "403":
		return other, 0, false
	case m != nil, remainingRE.MatchString(header), strings.Contains(strings.ToLower(stderr), "secondary rate limit"):
		return rateLimited, retryAfter, given
	default:
		return permission, 0, false
	}
}

// parseRetryAfter reads seconds or an HTTP date, 0 when the date has passed,
// and says whether it was either. It is never more than MaxWait+1s, so no
// value can overflow the wait.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	ceiling := MaxWait + time.Second
	if s, err := strconv.ParseUint(v, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		if s > uint64(ceiling/time.Second) {
			return ceiling, true
		}
		return time.Duration(s) * time.Second, true // #nosec G115 -- s is at most ceiling's seconds
	}
	if t, err := http.ParseTime(v); err == nil {
		switch {
		case !t.After(now):
			return 0, true
		case t.After(now.Add(ceiling)):
			return ceiling, true
		}
		return t.Sub(now), true
	}
	return 0, false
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
