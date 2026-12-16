package ghx_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
)

// client runs the stub with a fake clock and a pacer of its own, so tests
// never sleep and never share pacing.
func client(stub *ghtest.Stub, clock *ghtest.Clock) *ghx.Client {
	return &ghx.Client{Path: stub.Path, Clock: clock, Pacer: &ghx.Pacer{Gap: ghx.WriteGap, Clock: clock}}
}

const (
	issueURL  = "https://github.com/o/r/issues/1\n"
	secondary = "gh: You have exceeded a secondary rate limit. Please wait a few minutes before you try again. (HTTP 403)\n"
)

func wantSlept(t *testing.T, clock *ghtest.Clock, want ...time.Duration) {
	t.Helper()
	if got := clock.Slept(); !slices.Equal(got, want) {
		t.Errorf("waited %v, want %v", got, want)
	}
}

func wantCalls(t *testing.T, stub *ghtest.Stub, n int, args ...string) []ghtest.Call {
	t.Helper()
	calls := stub.Calls(t)
	if len(calls) != n {
		t.Fatalf("gh ran %d times, want %d: %+v", len(calls), n, calls)
	}
	for i, c := range calls {
		if !slices.Equal(c.Args, args) {
			t.Errorf("run %d: gh %q, want gh %q", i+1, c.Args, args)
		}
	}
	return calls
}

// A 429, or a 403 with a retry-after, x-ratelimit-remaining: 0 or the
// secondary rate limit message, waits and tries again: retry-after when given,
// else 60 s doubling, up to 15 minutes in all; then the step fails.
func TestSecondaryRateLimitWaits(t *testing.T) {
	t.Parallel()
	create := []string{"issue", "create", "--title", "T"}
	api := []string{"api", "-i", "repos/o/r/issues", "-f", "title=T"}

	for _, tc := range []struct {
		name    string
		args    []string
		limited []ghtest.Reply // the replies before the success
		waits   []time.Duration
	}{
		{"secondary limit message, backing off from 60 s", create,
			[]ghtest.Reply{{Stderr: secondary, Code: 1}, {Stderr: secondary, Code: 1}},
			[]time.Duration{time.Minute, 2 * time.Minute}},
		{"retry-after in seconds", api,
			[]ghtest.Reply{{Stdout: "HTTP/2.0 403 Forbidden\nRetry-After: 30\n\n{}", Stderr: "gh: Forbidden (HTTP 403)\n", Code: 1}},
			[]time.Duration{30 * time.Second}},
		{"retry-after as an HTTP date", api,
			[]ghtest.Reply{{Stdout: "HTTP/2.0 429 Too Many Requests\nRetry-After: Wed, 16 Dec 2026 12:00:45 GMT\n\n{}", Code: 1}},
			[]time.Duration{45 * time.Second}},
		{"429 with no retry-after", create,
			[]ghtest.Reply{{Stderr: "HTTP 429: Too Many Requests (https://api.github.com/graphql)\n", Code: 1}},
			[]time.Duration{time.Minute}},
		{"x-ratelimit-remaining: 0", api,
			[]ghtest.Reply{{Stdout: "HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 0\n\n{}", Stderr: "gh: API rate limit exceeded for user. (HTTP 403)\n", Code: 1}},
			[]time.Duration{time.Minute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			for _, r := range tc.limited {
				stub.Once(t, tc.args[0], r)
			}
			stub.On(t, tc.args[0], ghtest.Reply{Stdout: issueURL})

			out, err := client(stub, clock).Write(context.Background(), tc.args...)
			if err != nil || string(out) != issueURL {
				t.Fatalf("Write = %q, %v; want %q after the limit", out, err, issueURL)
			}
			wantSlept(t, clock, tc.waits...)
			wantCalls(t, stub, len(tc.limited)+1, tc.args...)
		})
	}

	t.Run("fails after 15 minutes of waiting", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		stub.On(t, "issue", ghtest.Reply{Stderr: secondary, Code: 1})

		_, err := client(stub, clock).Write(context.Background(), create...)
		var rl *ghx.RateLimitError
		if !errors.As(err, &rl) || rl.Waited != ghx.MaxWait || !strings.Contains(rl.Next(), "resume the run") {
			t.Fatalf("err = %v, want a rate limit error after waiting %s, with resume as the next action", err, ghx.MaxWait)
		}
		wantSlept(t, clock, time.Minute, 2*time.Minute, 4*time.Minute, 8*time.Minute)
		wantCalls(t, stub, 5, create...)
	})

	t.Run("a retry-after past the ceiling fails without waiting", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		stub.On(t, "api", ghtest.Reply{Stdout: "HTTP/2.0 429 Too Many Requests\nRetry-After: 3600\n", Code: 1})

		_, err := client(stub, clock).Write(context.Background(), api...)
		if rl := (*ghx.RateLimitError)(nil); !errors.As(err, &rl) || rl.Waited != 0 {
			t.Fatalf("err = %v, want a rate limit error with no wait", err)
		}
		wantSlept(t, clock)
		wantCalls(t, stub, 1, api...)
	})

	t.Run("each try reads the same stdin", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		stub.Once(t, "issue", ghtest.Reply{Stderr: secondary, Code: 1})
		args := []string{"issue", "create", "--body-file", "-"}

		if _, err := client(stub, clock).Do(context.Background(), ghx.Request{Args: args, Stdin: []byte("the body\n"), Write: true}); err != nil {
			t.Fatal(err)
		}
		for i, c := range wantCalls(t, stub, 2, args...) {
			if c.Stdin != "the body\n" {
				t.Errorf("run %d read %q on stdin, want the body", i+1, c.Stdin)
			}
		}
	})
}

// Any other 403 fails at once, with no wait and no retry, as a permission
// error whose next action names the scope to add when one is known.
func TestPermission403FailsFast(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		args   []string
		stderr string
		next   string
	}{
		{"no scope named", []string{"pr", "create", "--fill"},
			"pull request create failed: GraphQL: Resource not accessible by personal access token (HTTP 403)\n",
			"gh auth status"},
		{"a project command", []string{"project", "item-add", "1", "--owner", "o", "--url", "u"},
			"HTTP 403: Forbidden (https://api.github.com/graphql)\n",
			"gh auth refresh -s project"},
		{"gh names the missing scopes", []string{"api", "-X", "POST", "orgs/o/projects"},
			"gh: Your token is missing required scopes [read:project project] (HTTP 403)\n",
			"gh auth refresh -s read:project,project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			stub.On(t, tc.args[0], ghtest.Reply{Stderr: tc.stderr, Code: 1})

			_, err := client(stub, clock).Write(context.Background(), tc.args...)
			var pe *ghx.PermissionError
			if !errors.As(err, &pe) || !strings.Contains(pe.Next, tc.next) || !strings.Contains(err.Error(), strings.TrimSpace(tc.stderr)) {
				t.Fatalf("err = %v, want a permission error with gh's message and a next action with %q", err, tc.next)
			}
			wantSlept(t, clock)
			wantCalls(t, stub, 1, tc.args...)
		})
	}
}

// Failures that are neither a rate limit nor a 403 come back at once, with
// what gh printed.
func TestOtherFailuresAreNotRetried(t *testing.T) {
	t.Parallel()
	stub, clock := ghtest.New(t), ghtest.NewClock()
	stub.On(t, "issue", ghtest.Reply{Stderr: "HTTP 404: Not Found (https://api.github.com/repos/o/r)\n", Code: 1})

	_, err := client(stub, clock).Read(context.Background(), "issue", "view", "7")
	var ce *ghx.CommandError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "HTTP 404: Not Found") {
		t.Fatalf("err = %v, want a command error with gh's message", err)
	}
	wantSlept(t, clock)
	wantCalls(t, stub, 1, "issue", "view", "7")
}

// Writes are at least 1 s apart; reads are not paced.
func TestWritesArePaced(t *testing.T) {
	t.Parallel()
	stub, clock := ghtest.New(t), ghtest.NewClock()
	c := client(stub, clock)
	ctx := context.Background()
	mustRun := func(_ []byte, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	mustRun(c.Write(ctx, "issue", "create"))
	mustRun(c.Write(ctx, "issue", "create"))
	wantSlept(t, clock, time.Second)

	clock.Advance(400 * time.Millisecond)
	mustRun(c.Write(ctx, "issue", "create"))
	wantSlept(t, clock, time.Second, 600*time.Millisecond)

	clock.Advance(5 * time.Second)
	mustRun(c.Write(ctx, "issue", "create"))
	mustRun(c.Read(ctx, "issue", "list"))
	mustRun(c.Read(ctx, "issue", "list"))
	wantSlept(t, clock, time.Second, 600*time.Millisecond)
}

// Writes run one at a time, however many goroutines start them.
func TestPacerRunsOneWriteAtATime(t *testing.T) {
	t.Parallel()
	clock := ghtest.NewClock()
	p := &ghx.Pacer{Gap: ghx.WriteGap, Clock: clock}
	var running, most atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			err := p.Do(context.Background(), func() error {
				n := running.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				time.Sleep(time.Millisecond) // let any overlap show
				running.Add(-1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Errorf("%d writes ran at once, want 1", most.Load())
	}
	if got := len(clock.Slept()); got != 7 {
		t.Errorf("waited %d times, want 7: once before each write after the first", got)
	}
}

// PRODCAPTAIN_GH in the client's environment names the gh to run.
func TestEnvGHOverridesThePath(t *testing.T) {
	t.Parallel()
	stub := ghtest.New(t)
	stub.On(t, "auth status", ghtest.Reply{Stdout: "logged in\n"})
	c := &ghx.Client{Env: []string{"PATH=" + os.Getenv("PATH"), stub.Env()}, Clock: ghtest.NewClock()}

	out, err := c.Read(context.Background(), "auth", "status")
	if err != nil || string(out) != "logged in\n" {
		t.Fatalf("Read = %q, %v; want the stub's reply", out, err)
	}
	wantCalls(t, stub, 1, "auth", "status")

	if got := ghx.Executable(func(string) string { return "" }); got != "gh" {
		t.Errorf("Executable with no override = %q, want gh", got)
	}
}
