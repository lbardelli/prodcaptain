// Package ghx runs gh for every GitHub read and write ProdCaptain makes. Writes
// go one at a time, at least 1 s apart; a rate limit waits and retries; any
// other 403 fails at once as a permission error with a next action
// (architecture, External constraints: GitHub).
package ghx

import (
	"bytes"
	"context"
	"encoding/json"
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

	once    sync.Once
	sem     chan struct{}                   // held by this process's running write
	last    time.Time                       // when this process's last write ended; zero before the first
	persist func(*os.File, time.Time) error // keeps the end in Lock; nil is writeLast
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
	}
	// A wait can end as ctx does and report the wait's end: the wall clock's
	// does when its timer and ctx end together.
	if err := ctx.Err(); err != nil {
		return err
	}
	err := write()
	p.last = clock.Now()
	if lock != nil {
		persist := p.persist
		if persist == nil {
			persist = writeLast
		}
		if persist(lock, p.last) != nil {
			// No other process can tell when this write ended: it keeps the
			// lock until the gap has passed, whatever ctx does, so the next
			// write still starts Gap after it. A write that ran is never
			// reported as failed because its end could not be kept: the
			// caller could run it again.
			_ = clock.Sleep(context.WithoutCancel(ctx), p.last.Add(p.Gap).Sub(clock.Now()))
		}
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

// writeLast keeps end in f as 20 digits and a newline, over what f kept
// before and never emptying it first: every record is as long as the longest
// one this or an earlier version wrote.
func writeLast(f *os.File, end time.Time) error {
	_, err := fmt.Fprintf(io.NewOffsetWriter(f, 0), "%020d\n", end.UnixNano())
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
// *PermissionError at once. Any other failure returns a *CommandError. A gh
// api call that pages through a filter does not run: see ErrFilteredPages.
func (c *Client) Do(ctx context.Context, r Request) ([]byte, error) {
	if apiArgs(r.Args).filteredPages {
		return nil, fmt.Errorf("gh %s: %w", strings.Join(r.Args, " "), ErrFilteredPages)
	}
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
			return nil, &PermissionError{Args: r.Args, Message: ce.Message(), Next: permissionNext(r.Args, ce.Output(), c.TokenVariable())}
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
	call := apiArgs(r.Args)
	cmd := exec.CommandContext(ctx, path, call.args...) // #nosec G204 -- gh, or the stub a test names, with the caller's arguments and no shell.
	cmd.Dir, cmd.Env = c.Dir, c.Env
	if r.Stdin != nil {
		cmd.Stdin = bytes.NewReader(r.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	out, header := stdout.Bytes(), ""
	if call.include { // only gh api --include prints headers; any other stdout is payload
		resps := splitResponses(out, call.paginate)
		header = failedHeader(resps, call.paginate, stderr.String())
		switch {
		case call.slurp:
			out = slurped(resps, call.strip)
		case call.strip:
			out = bodies(resps)
		}
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &CommandError{Args: r.Args, Err: runErr, Stdout: string(out), Stderr: stderr.String(), header: header}
	}
	if call.silent {
		return nil, nil
	}
	return out, nil
}

// ErrFilteredPages is a gh api call with --paginate and --jq or --template.
// gh prints each page's headers among the filter's output, which can hold any
// text, so neither a failed page's status and headers nor the caller's stdout
// could be told apart; Do runs no such call. Page through the JSON and filter
// it in Go instead (architecture, Constraints: no jq).
var ErrFilteredPages = errors.New("gh api --paginate with --jq or --template is not supported: page through the JSON and filter it in Go")

// apiCall is how run passes gh a caller's arguments.
type apiCall struct {
	args          []string
	include       bool // gh prints the response headers on stdout
	strip         bool // the caller did not ask for them: run takes them out again
	silent        bool // the caller asked for no stdout
	paginate      bool
	slurp         bool // --paginate --slurp: gh pages without --slurp, and run makes the pages one array
	filteredPages bool // paginated through --jq or --template: Do refuses it
}

// apiValueFlags are gh api's flags that take a value: the argument after one
// given without "=" is its value, never a flag.
var apiValueFlags = map[string]bool{
	"-F": true, "--field": true, "-f": true, "--raw-field": true, "-H": true, "--header": true,
	"-X": true, "--method": true, "-p": true, "--preview": true, "-q": true, "--jq": true,
	"-t": true, "--template": true, "--input": true, "--hostname": true, "--cache": true,
}

// apiArgs is what run passes gh for args. A gh api call gets one --include in
// place of the caller's -i, --include or --include=<bool>, so that a failure
// is classified from its status and headers whatever the caller asked; strip
// tells run to take them out of stdout again when the caller's last such flag
// did not turn them on. --silent comes out, as gh then prints no headers
// either; silent tells run to return no stdout. --slurp comes out of a
// paginated call too, as gh would print the pages' headers inside its array;
// slurp tells run to make the pages one array itself. Any other --slurp stays,
// for gh to refuse. filteredPages marks a paginated call whose pages go
// through --jq or --template: its output is not JSON pages, so its headers
// could not be told from its payload (ErrFilteredPages).
func apiArgs(args []string) apiCall {
	if len(args) == 0 || args[0] != "api" {
		return apiCall{args: args}
	}
	var c apiCall
	var include, filter, slurp bool
	in := slices.Clone(args[1:])
	rest := make([]string, 0, len(args)+1)
	for i := 0; i < len(in); i++ {
		a := in[i]
		if a == "--" {
			rest = append(rest, in[i:]...)
			break
		}
		if len(a) > 2 && a[0] == '-' && a[1] == 'i' && a[2] != '=' { // -i then more shorthands, as in -iX POST
			include, in[i] = true, "-"+a[2:]
			i--
			continue
		}
		name, value, hasValue := strings.Cut(a, "=")
		if len(a) > 2 && a[1] != '-' && apiValueFlags[a[:2]] { // a shorthand and its value, as in -XPOST
			name, value, hasValue = a[:2], strings.TrimPrefix(a[2:], "="), true
		}
		switch name {
		case "-i", "--include", "--silent", "--paginate", "--slurp":
			on := true
			if hasValue {
				b, err := strconv.ParseBool(value)
				if err != nil { // gh refuses it, and says why
					rest = append(rest, a)
					continue
				}
				on = b
			}
			switch name {
			case "--silent":
				c.silent = on
				continue
			case "--paginate":
				c.paginate = on
			case "--slurp":
				slurp = on
				continue
			default:
				include = on
				continue
			}
		}
		rest = append(rest, a)
		if !apiValueFlags[name] {
			continue
		}
		if !hasValue && i+1 < len(in) {
			i++
			value = in[i]
			rest = append(rest, value)
		}
		if name == "-q" || name == "--jq" || name == "-t" || name == "--template" {
			filter = value != ""
		}
	}
	c.include, c.strip = true, !include
	c.filteredPages = c.paginate && filter
	c.slurp = slurp && c.paginate && !filter
	c.args = []string{"api", "--include"}
	if slurp && !c.slurp { // gh refuses --slurp without --paginate or with a filter, and says why
		c.args = append(c.args, "--slurp")
	}
	c.args = append(c.args, rest...)
	return c
}

// headerPattern is one response's status line and headers exactly as gh api
// --include prints them: the status line, each header ending in CRLF, then an
// empty CRLF line. headerRE finds them at the start of its input,
// lineHeaderRE at the start of any line.
const headerPattern = `HTTP/[0-9.]+ [0-9]{3}[^\r\n]*\n(?:[^\s:]+:[^\r\n]*\r\n)*\r\n`

var (
	headerRE     = regexp.MustCompile(`\A` + headerPattern)
	lineHeaderRE = regexp.MustCompile(`(?m)^` + headerPattern)
)

// response is one response gh api --include printed: its status line and
// headers ("" when gh printed none) and its body.
type response struct {
	header string
	body   []byte
}

// splitResponses splits what gh api --include printed into its responses. A
// single response's headers are at the start of stdout and nowhere else.
// With --paginate each later page's come after the JSON body of a page that
// succeeded and a newline gh prints between them. gh stops at a page that
// failed, so that page's body, whatever it holds, runs to the end of stdout;
// so does a body that is not one JSON value, as no header-shaped text in it
// can be told from a later page's headers.
func splitResponses(stdout []byte, paginate bool) []response {
	m := headerRE.FindIndex(stdout)
	if m == nil {
		return []response{{body: stdout}}
	}
	r := response{header: string(stdout[:m[1]]), body: stdout[m[1]:]}
	var resps []response
	for paginate {
		end, next := nextPage(r.header, r.body)
		if next < 0 {
			break
		}
		resps = append(resps, response{header: r.header, body: r.body[:end]})
		rest := r.body[next:]
		m = headerRE.FindIndex(rest)
		r = response{header: string(rest[:m[1]]), body: rest[m[1]:]}
	}
	return append(resps, r)
}

// failedHeader is the status line and headers a failure is classified from:
// those of the last response gh printed, or "" when the last ones found can't
// be told to be that response's. Otherwise classify reads gh's error line
// alone.
//
// A response that did not succeed is the last one, as gh prints no page after
// it. The first response's headers are at the start of stdout, where nothing
// else can be. A later page's are told from the page before them only by that
// page's JSON, after which payload could fake them. They count only when gh's
// error line names their status, as gh names the status of every response
// that fails, and when no header-shaped text starts a line after them. gh
// prints the next page's headers at the start of a line, so a fake would be
// followed by the real ones. Their body may be anything else, JSON or not.
//
// A response that succeeded is the last one when no page can hide after it:
// the call did not page, or its body is nothing or one JSON value.
func failedHeader(resps []response, paginate bool, stderr string) string {
	last := resps[len(resps)-1]
	hs := headerStatusRE.FindStringSubmatch(last.header)
	switch {
	case hs == nil:
		return ""
	case hs[1][0] == '2':
		if !paginate || len(bytes.TrimSpace(last.body)) == 0 || json.Valid(last.body) {
			return last.header
		}
		return ""
	case len(resps) == 1:
		return last.header
	}
	if lineHeaderRE.Match(last.body) {
		return ""
	}
	if status, _ := diagnostic(stderr); status != hs[1] {
		return ""
	}
	return last.header
}

// bodies is stdout without the headers gh printed.
func bodies(resps []response) []byte {
	if len(resps) == 1 {
		return resps[0].body
	}
	var out []byte
	for _, r := range resps {
		out = append(out, r.body...)
	}
	return out
}

// slurped is what gh api --paginate --slurp prints: the pages' bodies as one
// JSON array, after the first page's headers when the caller asked for them.
// A page with an empty body adds nothing. With no headers gh printed no
// response, and stdout is as gh printed it.
func slurped(resps []response, strip bool) []byte {
	if resps[0].header == "" {
		return resps[0].body
	}
	var b bytes.Buffer
	if !strip {
		b.WriteString(resps[0].header)
	}
	b.WriteByte('[')
	n := 0
	for _, r := range resps {
		if len(bytes.TrimSpace(r.body)) == 0 {
			continue
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.Write(r.body)
		n++
	}
	b.WriteByte(']')
	return b.Bytes()
}

// nextPage is where the body of the page whose headers are header ends, and
// where the next page's headers start: past the body's one JSON value and
// whitespace, and before gh's newline between pages. next is -1 when no page
// follows: when this page did not succeed, as gh prints no page after a
// failed one, or when its body is anything but one JSON value followed by
// the next page's headers.
func nextPage(header string, body []byte) (end, next int) {
	if hs := headerStatusRE.FindStringSubmatch(header); hs == nil || hs[1][0] != '2' {
		return 0, -1
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	var v json.RawMessage
	if dec.Decode(&v) != nil {
		return 0, -1
	}
	at := int(dec.InputOffset())
	at = len(body) - len(bytes.TrimLeft(body[at:], " \t\r\n"))
	if at == len(body) || !headerRE.Match(body[at:]) {
		return 0, -1
	}
	end = at
	if body[end-1] == '\n' {
		end--
	}
	return end, at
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

	header string // the failed response's status line and headers, when gh printed them and they can be told from payload (failedHeader)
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

// diagnosticRE matches only gh's own error lines: gh api's "gh: <message>
// (HTTP 403)" and "gh: HTTP 403", and any other command's "HTTP 403:
// <message> (<url>)" and "HTTP 403 (<url>)". hintRE matches the hints gh
// prints after an error line: the scope to add, the SSO link, and gh auth
// login after a 401.
var (
	headerStatusRE = regexp.MustCompile(`^HTTP/[0-9.]+ ([0-9]{3})`)
	diagnosticRE   = regexp.MustCompile(`^gh: (?:.* \(HTTP ([0-9]{3})\)|HTTP ([0-9]{3}))\r?$|^HTTP ([0-9]{3})(?:: .*)? \(https?://[^\s()]*\)\r?$`)
	hintRE         = regexp.MustCompile(`^(?:gh: )?This API operation needs the .+ scopes?\. To request it, run: +gh auth refresh .+\r?$|^Authorize in your web browser: +\S+\r?$|^Try authenticating with: +gh auth login\r?$`)
	limitTextRE    = regexp.MustCompile(`(?i)secondary rate limit|api rate limit exceeded`)
	retryAfterRE   = regexp.MustCompile(`(?im)^retry-after:[ \t]*(.+?)[ \t\r]*$`)
	remainingRE    = regexp.MustCompile(`(?im)^x-ratelimit-remaining:[ \t]*0[ \t\r]*$`)
	scopesRE       = regexp.MustCompile(`(?i)missing required scopes? \[([^\]]+)\]|requires one of the following scopes: \[([^\]]+)\]`)
)

// classify reads a failed command's last response headers, when gh printed
// them (failedHeader), and gh's error line on stderr (diagnostic); never a
// response body or any other line. A last response that succeeded is no rate
// limit or permission error, whatever stderr says: gh failed some other way.
// Otherwise the status is the headers', else the one gh's error line names.
// A 429, or a 403 with a retry-after, x-ratelimit-remaining: 0, or an error
// line of that 403 that says "secondary rate limit" or "API rate limit
// exceeded", is a rate limit, waiting retryAfter when given says one was. Any
// other 403 is a permission error.
func classify(header, stderr string, now time.Time) (l limit, retryAfter time.Duration, given bool) {
	status, line := diagnostic(stderr)
	if hs := headerStatusRE.FindStringSubmatch(header); hs != nil {
		if hs[1][0] == '2' {
			return other, 0, false
		}
		if hs[1] != status {
			status, line = hs[1], ""
		}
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
	case m != nil, remainingRE.MatchString(header), limitTextRE.MatchString(line):
		return rateLimited, retryAfter, given
	default:
		return permission, 0, false
	}
}

// diagnostic is gh's own error line on stderr and the status it names. It is
// the one line stderr holds besides blank lines and gh's hints (hintRE), when
// that line is one of gh's error lines (diagnosticRE). gh prints a message of
// several lines, as a GraphQL error's or one listing a response's errors, with
// its status on a line that payload text comes before or after. So when
// stderr holds any other line, no line can be told to be gh's own, and none
// counts.
func diagnostic(stderr string) (status, line string) {
	n := 0
	for l := range strings.SplitSeq(stderr, "\n") {
		if strings.TrimSpace(l) == "" || hintRE.MatchString(l) {
			continue
		}
		n++
		line = l
	}
	m := diagnosticRE.FindStringSubmatch(line)
	if n != 1 || m == nil {
		return "", ""
	}
	return m[1] + m[2] + m[3], line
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

// TokenVariable is the environment variable whose token gh uses for the host
// in use, which overrides the credentials gh stores, or "" when none is set:
// GH_TOKEN and GITHUB_TOKEN for github.com, *.ghe.com and github.localhost,
// GH_ENTERPRISE_TOKEN and GITHUB_ENTERPRISE_TOKEN for any other host GH_HOST
// names. Refreshing the stored credentials changes nothing while one is set.
func TokenVariable(getenv func(string) string) string {
	names := []string{"GH_TOKEN", "GITHUB_TOKEN"}
	if host := strings.ToLower(getenv("GH_HOST")); host != "" && host != "github.com" && host != "github.localhost" &&
		!strings.HasSuffix(host, ".ghe.com") && !strings.HasSuffix(host, ".github.localhost") {
		names = []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
	}
	for _, n := range names {
		if getenv(n) != "" {
			return n
		}
	}
	return ""
}

// TokenVariable is the token variable of the environment this client runs gh
// with.
func (c *Client) TokenVariable() string { return TokenVariable(c.getenv) }

// permissionNext names the scope to add when gh or the command names one.
func permissionNext(args []string, output, tokenVar string) string {
	scope := ""
	if m := scopesRE.FindStringSubmatch(output); m != nil {
		scopes := strings.FieldsFunc(m[1]+m[2], func(r rune) bool { return r == ',' || r == ' ' || r == '\'' || r == '"' })
		scope = strings.Join(scopes, ",")
	} else if len(args) > 0 && args[0] == "project" {
		scope = "project"
	}
	if v := tokenVar; v != "" {
		if scope == "" {
			scope = "<scope>"
		}
		return fmt.Sprintf("%s overrides gh's stored credentials: replace it with a token that has the `%s` scope and can write to the repository, then resume the run", v, scope)
	}
	if scope != "" {
		return fmt.Sprintf("add the `%s` scope with `gh auth refresh -s %s`, then resume the run", scope, scope)
	}
	return "check that the gh account can write to the repository with `gh auth status`, add any missing scope with `gh auth refresh -s <scope>`, then resume the run"
}
