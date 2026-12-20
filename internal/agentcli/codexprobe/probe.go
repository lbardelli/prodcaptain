// Package codexprobe asks Codex for an account's usage limits, to confirm a
// quota that a failed codex exec turn reported only as text (ADR-008). It
// starts codex app-server on stdio under the failing account's environment,
// sends initialize, then account/rateLimits/read, and closes the server. The
// read only reads the limits, so it uses no quota; Codex reads its own
// sign-in, and the probe never touches it.
package codexprobe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Timeout bounds one probe, from the server's start to its end.
const Timeout = 30 * time.Second

// maxLine bounds one message from the server.
const maxLine = 4 << 20

// The request IDs the probe sends.
const (
	initializeID = 1
	rateLimitsID = 2
)

// Run runs args, the server's command line, as the caller supervises an
// agent CLI child: under the failing turn's environment, in a process group
// it records and ends when ctx ends. stdin, stdout and stderr are the
// child's. It returns once the child and its group have ended.
type Run func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error

// Result is what the account's limits say about a quota.
type Result struct {
	// Confirmed is true when the account reports its ordinary usage used up:
	// ordinaryUsageAllowed is false, or rateLimits.rateLimitReachedType is
	// set.
	Confirmed bool
	// ResetsAt is the latest resetsAt, in Unix seconds, among the windows at
	// or above 100 %, or 0 when none has one.
	ResetsAt int64
	// Detail names the field that decided, for the failure message.
	Detail string
}

// Probe runs executable with args, then app-server, through run, and reads
// the account's limits. args are the settings every Codex child gets, such as
// the update-disabling one. Once it has its answer, it closes the server's
// input and ends it. An error is a probe that could not read the limits: the
// server did not start, answered with an error, or did not answer within
// Timeout or before ctx ended.
func Probe(ctx context.Context, run Run, executable string, args []string) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	// The child gets the pipes' files themselves, so no copy waits on either
	// side: the run returns once the child and its group have ended, however
	// the probe is doing, and closing the write end then ends the reads.
	inR, inW, err := os.Pipe()
	if err != nil {
		return Result{}, fmt.Errorf("codex app-server: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_, _ = inR.Close(), inW.Close()
		return Result{}, fmt.Errorf("codex app-server: %w", err)
	}
	defer outR.Close()
	// When the probe ends, the server's input closes.
	stop := context.AfterFunc(ctx, func() { _ = inW.Close() })
	defer stop()
	stderr := &limitedBuffer{n: 4096}
	done := make(chan error, 1)
	go func() {
		err := run(ctx, append(append([]string{executable}, args...), "app-server"), inR, outW, stderr)
		_, _ = outW.Close(), inR.Close()
		done <- err
	}()
	raw, err := converse(inW, outR)
	// Whether the probe's time ran out, or the run was stopped, is read before
	// the probe ends the server itself, which would end its context too.
	ended := context.Cause(ctx)
	_ = inW.Close()
	// A server that closed its output has ended, or is ending, on its own: how
	// it ended explains the failure. Otherwise the probe ends it now, and its
	// end says only that.
	var runErr error
	if errors.Is(err, errServerClosed) {
		runErr = <-done
	}
	cancel() // the answer is in, or never will be: end the server
	if !errors.Is(err, errServerClosed) {
		<-done
	}
	if err != nil {
		if ended != nil {
			err = fmt.Errorf("%w (%w)", err, ended)
		}
		if text := strings.TrimSpace(stderr.String()); text != "" {
			err = fmt.Errorf("%w; stderr: %s", err, firstLine(text))
		} else if runErr != nil && ended == nil {
			err = fmt.Errorf("%w; %w", err, runErr)
		}
		return Result{}, fmt.Errorf("codex app-server: %w", err)
	}
	return Decide(raw)
}

// converse sends initialize, initialized and account/rateLimits/read, and
// returns the read's result.
func converse(w io.Writer, r io.Reader) (json.RawMessage, error) {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 0, 64*1024), maxLine)
	enc := json.NewEncoder(w)
	if err := enc.Encode(map[string]any{
		"id": initializeID, "method": "initialize",
		"params": map[string]any{"clientInfo": map[string]string{"name": "prodcaptain", "version": "1"}},
	}); err != nil {
		return nil, err
	}
	if _, err := response(lines, initializeID, "initialize"); err != nil {
		return nil, err
	}
	if err := enc.Encode(map[string]any{"method": "initialized"}); err != nil {
		return nil, err
	}
	if err := enc.Encode(map[string]any{
		"id": rateLimitsID, "method": "account/rateLimits/read",
		"params": map[string]any{"excludeResetCreditDetails": true},
	}); err != nil {
		return nil, err
	}
	return response(lines, rateLimitsID, "account/rateLimits/read")
}

// response reads messages until the response to the request id, and returns
// its result. The server's notifications and requests are skipped.
func response(lines *bufio.Scanner, id int, method string) (json.RawMessage, error) {
	for lines.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(lines.Bytes(), &m) != nil || m.Method != "" || string(m.ID) != fmt.Sprint(id) {
			continue
		}
		if m.Error != nil {
			return nil, fmt.Errorf("%s: error %d: %s", method, m.Error.Code, m.Error.Message)
		}
		if len(m.Result) == 0 || string(m.Result) == "null" {
			return nil, fmt.Errorf("%s: no result", method)
		}
		return m.Result, nil
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	return nil, fmt.Errorf("%s: %w", method, errServerClosed)
}

// errServerClosed is a server that closed its output before it answered.
var errServerClosed = errors.New("the server closed its output before it answered")

// window is one rate-limit window.
type window struct {
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    *int64  `json:"resetsAt"`
}

// Decide reads an account/rateLimits/read result. A result without
// rateLimits is an error; one whose ordinaryUsageAllowed is null and whose
// rateLimitReachedType is unset confirms nothing.
func Decide(raw json.RawMessage) (Result, error) {
	var r struct {
		OrdinaryUsageAllowed *bool `json:"ordinaryUsageAllowed"`
		RateLimits           *struct {
			RateLimitReachedType *string `json:"rateLimitReachedType"`
			Primary              *window `json:"primary"`
			Secondary            *window `json:"secondary"`
		} `json:"rateLimits"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Result{}, fmt.Errorf("account/rateLimits/read: %w", err)
	}
	if r.RateLimits == nil {
		return Result{}, errors.New("account/rateLimits/read: no rateLimits")
	}
	var res Result
	switch {
	case r.OrdinaryUsageAllowed != nil && !*r.OrdinaryUsageAllowed:
		res.Confirmed, res.Detail = true, "ordinaryUsageAllowed is false"
	case r.RateLimits.RateLimitReachedType != nil && *r.RateLimits.RateLimitReachedType != "":
		res.Confirmed, res.Detail = true, "rateLimitReachedType is "+*r.RateLimits.RateLimitReachedType
	case r.OrdinaryUsageAllowed == nil:
		res.Detail = "ordinaryUsageAllowed is null"
	default:
		res.Detail = "ordinaryUsageAllowed is true"
	}
	for _, w := range []*window{r.RateLimits.Primary, r.RateLimits.Secondary} {
		if w != nil && w.UsedPercent >= 100 && w.ResetsAt != nil && *w.ResetsAt > res.ResetsAt {
			res.ResetsAt = *w.ResetsAt
		}
	}
	return res, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

// limitedBuffer keeps the first n bytes written to it, and drops the rest.
// It is safe for the child's writer and the probe's reader at once.
type limitedBuffer struct {
	mu  sync.Mutex
	buf []byte
	n   int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if k := min(len(p), l.n-len(l.buf)); k > 0 {
		l.buf = append(l.buf, p[:k]...)
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf)
}
