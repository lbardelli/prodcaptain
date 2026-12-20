// Package codexprobe asks Codex for an account's usage limits, to confirm a
// quota that a failed codex exec turn reported only as text (ADR-008). It
// starts codex app-server on stdio under the failing account's environment,
// sends initialize, then account/rateLimits/read, and closes the server. The
// read only reads the limits, so it uses no quota; Codex reads its own
// sign-in, and the probe never touches it.
package codexprobe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Timeout bounds one probe, from the server's start to its exit.
const Timeout = 30 * time.Second

// maxLine bounds one message from the server.
const maxLine = 4 << 20

// The request IDs the probe sends.
const (
	initializeID = 1
	rateLimitsID = 2
)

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

// Probe runs executable with args, then app-server, under env, and reads the
// account's limits. args are the settings every Codex child gets, such as
// the update-disabling one. An error is a probe that could not read the
// limits: the server did not start, answered with an error, or did not answer
// within Timeout.
func Probe(ctx context.Context, executable string, args, env []string) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, append(append([]string(nil), args...), "app-server")...) // #nosec G204 -- the pinned Codex the turn ran
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderr, n: 4096}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, fmt.Errorf("codex app-server: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("codex app-server: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("codex app-server: %w", err)
	}
	raw, err := converse(stdin, stdout)
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%w (%w)", err, ctx.Err())
		}
		if text := strings.TrimSpace(stderr.String()); text != "" {
			err = fmt.Errorf("%w; stderr: %s", err, firstLine(text))
		} else if waitErr != nil {
			err = fmt.Errorf("%w; %w", err, waitErr)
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
	return nil, fmt.Errorf("%s: the server closed its output before it answered", method)
}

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

// limitedWriter keeps the first n bytes written to it, and drops the rest.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
