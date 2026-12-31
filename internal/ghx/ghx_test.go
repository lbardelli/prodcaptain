package ghx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
// secondary rate limit message, waits and tries again: retry-after when given
// (at least 1 s), else 60 s doubling, up to 15 minutes in all; then the step
// fails. A gh api call is classified from its response headers though the
// caller did not ask gh for them, and its stdout comes back without them.
func TestSecondaryRateLimitWaits(t *testing.T) {
	t.Parallel()
	create := []string{"issue", "create", "--title", "T"}
	api := []string{"api", "repos/o/r/issues", "-f", "title=T"}
	apiSent := []string{"api", "--include", "repos/o/r/issues", "-f", "title=T"}
	limit403 := func(header string) ghtest.Reply {
		return ghtest.Reply{Header: ghtest.Head("403 Forbidden", header), Stdout: `{"message":"Forbidden"}`, Stderr: "gh: Forbidden (HTTP 403)\n", Code: 1}
	}
	limit429 := func(retryAfter string) ghtest.Reply {
		return ghtest.Reply{Header: ghtest.Head("429 Too Many Requests", "Retry-After: "+retryAfter), Stdout: "{}", Stderr: "gh: Too Many Requests (HTTP 429)\n", Code: 1}
	}

	for _, tc := range []struct {
		name       string
		args, sent []string
		limited    []ghtest.Reply // the replies before the success
		waits      []time.Duration
	}{
		{"secondary limit message, backing off from 60 s", create, create,
			[]ghtest.Reply{{Stderr: secondary, Code: 1}, {Stderr: secondary, Code: 1}},
			[]time.Duration{time.Minute, 2 * time.Minute}},
		{"a 403's retry-after in seconds", api, apiSent,
			[]ghtest.Reply{limit403("Retry-After: 30")},
			[]time.Duration{30 * time.Second}},
		{"a 429's retry-after in seconds", api, apiSent,
			[]ghtest.Reply{limit429("30")},
			[]time.Duration{30 * time.Second}},
		{"retry-after as an HTTP date", api, apiSent,
			[]ghtest.Reply{limit429("Wed, 16 Dec 2026 12:00:45 GMT")},
			[]time.Duration{45 * time.Second}},
		{"a retry-after of 0 waits 1 s", api, apiSent,
			[]ghtest.Reply{limit429("0")},
			[]time.Duration{time.Second}},
		{"429 with no retry-after", create, create,
			[]ghtest.Reply{{Stderr: "HTTP 429: Too Many Requests (https://api.github.com/graphql)\n", Code: 1}},
			[]time.Duration{time.Minute}},
		{"x-ratelimit-remaining: 0", api, apiSent,
			[]ghtest.Reply{limit403("X-Ratelimit-Remaining: 0")},
			[]time.Duration{time.Minute}},
		{"a 403's retry-after though the caller passed --include=false",
			[]string{"api", "repos/o/r/issues", "--include=false", "-f", "title=T"}, apiSent,
			[]ghtest.Reply{limit403("Retry-After: 30")},
			[]time.Duration{30 * time.Second}},
		{"a 429's retry-after though the caller's last -i turned headers off",
			[]string{"api", "-i", "repos/o/r/issues", "-i=0", "-f", "title=T"}, apiSent,
			[]ghtest.Reply{limit429("30")},
			[]time.Duration{30 * time.Second}},
		{"a 403's x-ratelimit-remaining: 0 on a call through --jq",
			[]string{"api", "repos/o/r/issues", "-f", "title=T", "--jq", ".html_url"},
			[]string{"api", "--include", "repos/o/r/issues", "-f", "title=T", "--jq", ".html_url"},
			[]ghtest.Reply{limit403("X-Ratelimit-Remaining: 0")},
			[]time.Duration{time.Minute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			for _, r := range tc.limited {
				stub.Once(t, tc.args[0], r)
			}
			stub.On(t, tc.args[0], ghtest.Reply{Header: ghtest.Head("201 Created", "Location: x"), Stdout: issueURL})

			out, err := client(stub, clock).Write(context.Background(), tc.args...)
			if err != nil || string(out) != issueURL {
				t.Fatalf("Write = %q, %v; want %q after the limit", out, err, issueURL)
			}
			wantSlept(t, clock, tc.waits...)
			wantCalls(t, stub, len(tc.limited)+1, tc.sent...)
		})
	}

	t.Run("a caller's own --include keeps the headers in stdout", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		head := ghtest.Head("200 OK", "Etag: x")
		stub.On(t, "api", ghtest.Reply{Header: head, Stdout: "{}"})
		args := []string{"api", "--include", "repos/o/r"}

		out, err := client(stub, clock).Read(context.Background(), args...)
		if err != nil || string(out) != head+"{}" {
			t.Fatalf("Read = %q, %v; want the headers and the body", out, err)
		}
		wantCalls(t, stub, 1, args...)
	})

	t.Run("a --silent call still reads the headers and prints nothing", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		stub.Once(t, "api", limit403("X-Ratelimit-Remaining: 0"))
		stub.On(t, "api", ghtest.Reply{Header: ghtest.Head("204 No Content")})

		out, err := client(stub, clock).Write(context.Background(), "api", "--silent", "-X", "DELETE", "repos/o/r/labels/x")
		if err != nil || len(out) != 0 {
			t.Fatalf("Write = %q, %v; want no output after the limit", out, err)
		}
		wantSlept(t, clock, time.Minute)
		wantCalls(t, stub, 2, "api", "--include", "-X", "DELETE", "repos/o/r/labels/x")
	})

	// gh prints a newline between a page's body and the next page's headers;
	// a page's body that is not JSON prints "gh: HTTP <status>".
	for _, tc := range []struct {
		name, status, body, stderr string
	}{
		{"a later page's 403 limit is read from that page's headers", "403 Forbidden",
			`{"message":"Forbidden"}`, "gh: Forbidden (HTTP 403)\n"},
		{"a later page's 403 limit with a body that is not JSON", "403 Forbidden",
			"<html>\r\n<body>Forbidden</body>\r\n</html>\n", "gh: HTTP 403\n"},
		{"a later page's 429 with a body that is not JSON waits its retry-after", "429 Too Many Requests",
			"Too Many Requests\n", "gh: HTTP 429\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			stub.Once(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"),
				Stdout: "[1]\n" + ghtest.Head(tc.status, "Retry-After: 20") + tc.body,
				Stderr: tc.stderr, Code: 1})
			stub.On(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "[1]\n" + ghtest.Head("200 OK") + `[2]`})

			out, err := client(stub, clock).Read(context.Background(), "api", "--paginate", "repos/o/r/issues")
			if err != nil || string(out) != "[1][2]" {
				t.Fatalf("Read = %q, %v; want both pages without headers after the limit", out, err)
			}
			wantSlept(t, clock, 20*time.Second)
			wantCalls(t, stub, 2, "api", "--include", "--paginate", "repos/o/r/issues")
		})
	}

	t.Run("a paginated --slurp call reads each page's headers and returns one array", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		stub.Once(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"),
			Stdout: "[1]\n" + ghtest.Head("403 Forbidden", "Retry-After: 20") + `{"message":"Forbidden"}`,
			Stderr: "gh: Forbidden (HTTP 403)\n", Code: 1})
		stub.On(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "[1]\n" + ghtest.Head("200 OK") + `[2]`})

		out, err := client(stub, clock).Read(context.Background(), "api", "--paginate", "--slurp", "repos/o/r/issues")
		if err != nil || string(out) != "[[1],[2]]" {
			t.Fatalf("Read = %q, %v; want both pages as one array after the limit", out, err)
		}
		wantSlept(t, clock, 20*time.Second)
		wantCalls(t, stub, 2, "api", "--include", "--paginate", "repos/o/r/issues")
	})

	t.Run("--slurp without --paginate goes to gh, which refuses it", func(t *testing.T) {
		t.Parallel()
		stub, clock := ghtest.New(t), ghtest.NewClock()
		stub.On(t, "api", ghtest.Reply{Stderr: "`--paginate` required when passing `--slurp`\n", Code: 1})

		_, err := client(stub, clock).Read(context.Background(), "api", "--slurp", "repos/o/r/issues")
		if ce := (*ghx.CommandError)(nil); !errors.As(err, &ce) || !strings.Contains(err.Error(), "--paginate") {
			t.Fatalf("err = %v, want gh's refusal", err)
		}
		wantCalls(t, stub, 1, "api", "--include", "--slurp", "repos/o/r/issues")
	})

	// Its later pages' headers could not be told from the filter's output.
	for _, filter := range [][]string{{"--jq", ".[].title"}, {"-q.[].title"}, {"--template", "{{.title}}"}} {
		t.Run("a paginated call through "+filter[0]+" is refused without running gh", func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			args := append([]string{"api", "--paginate", "repos/o/r/issues"}, filter...)

			for _, do := range []func(context.Context, ...string) ([]byte, error){client(stub, clock).Read, client(stub, clock).Write} {
				if _, err := do(context.Background(), args...); !errors.Is(err, ghx.ErrFilteredPages) {
					t.Errorf("err = %v, want ErrFilteredPages", err)
				}
			}
			wantSlept(t, clock)
			wantCalls(t, stub, 0)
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
		stub.On(t, "api", limit429("3600"))

		_, err := client(stub, clock).Write(context.Background(), api...)
		if rl := (*ghx.RateLimitError)(nil); !errors.As(err, &rl) || rl.Waited != 0 {
			t.Fatalf("err = %v, want a rate limit error with no wait", err)
		}
		wantSlept(t, clock)
		wantCalls(t, stub, 1, apiSent...)
	})

	for _, retryAfter := range []string{"99999999999999999999999", "Fri, 31 Dec 9999 23:59:59 GMT"} {
		t.Run("retry-after "+retryAfter+" after an earlier wait fails without waiting more", func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			stub.Once(t, "api", limit403("X-Ratelimit-Remaining: 0"))
			stub.On(t, "api", limit429(retryAfter))

			_, err := client(stub, clock).Write(context.Background(), api...)
			if rl := (*ghx.RateLimitError)(nil); !errors.As(err, &rl) || rl.Waited != time.Minute {
				t.Fatalf("err = %v, want a rate limit error after the first minute's wait", err)
			}
			wantSlept(t, clock, time.Minute)
			wantCalls(t, stub, 2, apiSent...)
		})
	}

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
		name       string
		args, sent []string
		stderr     string
		next       string
	}{
		{"no scope named", []string{"pr", "create", "--fill"}, nil,
			"HTTP 403: Resource not accessible by personal access token (https://api.github.com/graphql)\n",
			"gh auth status"},
		{"a project command", []string{"project", "item-add", "1", "--owner", "o", "--url", "u"}, nil,
			"HTTP 403: Forbidden (https://api.github.com/graphql)\n",
			"gh auth refresh -s project"},
		{"gh's scope hint after its error line", []string{"project", "item-add", "1", "--owner", "o", "--url", "u"}, nil,
			"HTTP 403: Forbidden (https://api.github.com/graphql)\n" +
				`This API operation needs the "project" scope. To request it, run:  gh auth refresh -h github.com -s project` + "\n",
			"gh auth refresh -s project"},
		{"gh names the missing scopes", []string{"api", "-X", "POST", "orgs/o/projects"},
			[]string{"api", "--include", "-X", "POST", "orgs/o/projects"},
			"gh: Your token is missing required scopes [read:project project] (HTTP 403)\n",
			"gh auth refresh -s read:project,project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			stub.On(t, tc.args[0], ghtest.Reply{Header: ghtest.Head("403 Forbidden"), Stderr: tc.stderr, Code: 1})

			c := client(stub, clock)
			c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
				return strings.HasPrefix(kv, "GH_TOKEN=") || strings.HasPrefix(kv, "GITHUB_TOKEN=") || strings.HasPrefix(kv, "GH_HOST=")
			})
			_, err := c.Write(context.Background(), tc.args...)
			var pe *ghx.PermissionError
			if !errors.As(err, &pe) || !strings.Contains(pe.Next, tc.next) || !strings.Contains(err.Error(), strings.TrimSpace(tc.stderr)) {
				t.Fatalf("err = %v, want a permission error with gh's message and a next action with %q", err, tc.next)
			}
			wantSlept(t, clock)
			wantCalls(t, stub, 1, sentOr(tc.sent, tc.args)...)
		})
	}
}

// sentOr is sent when the wrapper passes gh other arguments than the
// caller's, else args.
func sentOr(sent, args []string) []string {
	if sent != nil {
		return sent
	}
	return args
}

// A failure is classified only from the response's status line and headers
// or gh's own error line, never from text in a response body or elsewhere in
// gh's output: such a failure runs once.
func TestPayloadTextNeverClassifies(t *testing.T) {
	t.Parallel()
	payload := `{"message":"see HTTP 429 and secondary rate limit"}` + "\nHTTP/2.0 429 Too Many Requests\nRetry-After: 5\nX-Ratelimit-Remaining: 0\n(HTTP 429)\n"
	for _, tc := range []struct {
		name       string
		args, sent []string
		reply      ghtest.Reply
		permission bool
	}{
		{"a 422 whose body names a rate limit", []string{"api", "-X", "POST", "repos/o/r/issues"},
			[]string{"api", "--include", "-X", "POST", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("422 Unprocessable Entity"), Stdout: payload, Stderr: "gh: Validation Failed (HTTP 422)\n", Code: 1}, false},
		{"a 403 whose body names a rate limit", []string{"api", "-X", "POST", "repos/o/r/issues"},
			[]string{"api", "--include", "-X", "POST", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("403 Forbidden"), Stdout: payload, Stderr: "gh: Resource not accessible by integration (HTTP 403)\n", Code: 1}, true},
		{"a command whose output holds headers and an unrelated HTTP 429", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stdout: ghtest.Head("429 Too Many Requests", "Retry-After: 5"), Stderr: "warning: HTTP 429 seen earlier (HTTP 429) today\nGraphQL: Validation failed (HTTP 422)\n", Code: 1}, false},
		{"an unrelated line ending in (HTTP 429) after gh's error line", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stderr: "GraphQL: Validation failed (HTTP 422)\nwarning: an earlier try was limited (HTTP 429)\n", Code: 1}, false},
		{"an unrelated line ending in (HTTP 429), and no other", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stderr: "warning: an earlier try was limited (HTTP 429)\n", Code: 1}, false},
		{"an unrelated line starting HTTP 429:, and no other", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stderr: "HTTP 429: seen in an earlier run\n", Code: 1}, false},
		{"a GraphQL error whose message holds a 429 error line", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stderr: "GraphQL: Validation failed\nHTTP 429: Too Many Requests (https://api.github.com/graphql)\n", Code: 1}, false},
		{"a multi-line error whose message holds gh api's 429 error line", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stderr: "Validation Failed\ngh: Too Many Requests (HTTP 429)\n", Code: 1}, false},
		{"a 403 whose message's later line is a secondary rate limit 403", []string{"issue", "create", "--title", "T"}, nil,
			ghtest.Reply{Stderr: "HTTP 403: Must have admin rights (https://api.github.com/repos/o/r/issues)\n" +
				"HTTP 403: You have exceeded a secondary rate limit (https://api.github.com/graphql)\n", Code: 1}, false},
		{"a GraphQL call that succeeded, whose error names a 429", []string{"api", "graphql", "-f", "query=mutation{x}"},
			[]string{"api", "--include", "graphql", "-f", "query=mutation{x}"},
			ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"errors":[{"message":"x (HTTP 429)"}]}`, Stderr: "gh: x (HTTP 429)\n", Code: 1}, false},
		{"a 403 with secondary rate limit text outside gh's error line", []string{"api", "-X", "POST", "repos/o/r/issues"},
			[]string{"api", "--include", "-X", "POST", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("403 Forbidden"), Stderr: "gh: Resource not accessible by integration (HTTP 403)\nnote: a secondary rate limit may apply\n", Code: 1}, true},
		{"header-shaped text in a later page's body that is not JSON", []string{"api", "--paginate", "repos/o/r/issues"},
			[]string{"api", "--include", "--paginate", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("200 OK"),
				Stdout: "[1]\n" + ghtest.Head("403 Forbidden") + "<html>\r\n" + ghtest.Head("429 Too Many Requests", "Retry-After: 5") + "</html>",
				Stderr: "gh: HTTP 403\n", Code: 1}, true},
		{"header-shaped text after the JSON of a later page that failed", []string{"api", "--paginate", "repos/o/r/issues"},
			[]string{"api", "--include", "--paginate", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("200 OK"),
				Stdout: "[1]\n" + ghtest.Head("403 Forbidden") + `{"message":"Forbidden"}` + "\n" + ghtest.Head("429 Too Many Requests", "Retry-After: 5") + "{}",
				Stderr: "gh: Forbidden (HTTP 403)\n", Code: 1}, true},
		{"header-shaped 429 text after the JSON of a page that succeeded, before a later page's failure", []string{"api", "--paginate", "repos/o/r/issues"},
			[]string{"api", "--include", "--paginate", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("200 OK"),
				Stdout: "[1]\n" + ghtest.Head("429 Too Many Requests", "Retry-After: 5") + "{}\n" + ghtest.Head("403 Forbidden") + `{"message":"Resource not accessible by integration"}`,
				Stderr: "gh: Resource not accessible by integration (HTTP 403)\n", Code: 1}, true},
		{"header-shaped 403 retry-after text after the JSON of a page that succeeded, before a later page's failure", []string{"api", "--paginate", "repos/o/r/issues"},
			[]string{"api", "--include", "--paginate", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("200 OK"),
				Stdout: "[1]\n" + ghtest.Head("403 Forbidden", "Retry-After: 5") + "{}\n" + ghtest.Head("403 Forbidden") + `{"message":"Resource not accessible by integration"}`,
				Stderr: "gh: Resource not accessible by integration (HTTP 403)\n", Code: 1}, true},
		{"header-shaped text ending a page that succeeded, when gh failed with no HTTP error", []string{"api", "--paginate", "repos/o/r/issues"},
			[]string{"api", "--include", "--paginate", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("200 OK"),
				Stdout: "[1]\n" + ghtest.Head("429 Too Many Requests", "Retry-After: 5") + "{}",
				Stderr: "write /dev/stdout: broken pipe\n", Code: 1}, false},
		{"header-shaped text after the JSON of a first page that failed", []string{"api", "--paginate", "repos/o/r/issues"},
			[]string{"api", "--include", "--paginate", "repos/o/r/issues"},
			ghtest.Reply{Header: ghtest.Head("422 Unprocessable Entity"),
				Stdout: `{"message":"Validation Failed"}` + "\n" + ghtest.Head("429 Too Many Requests", "Retry-After: 5") + "{}",
				Stderr: "gh: Validation Failed (HTTP 422)\n", Code: 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub, clock := ghtest.New(t), ghtest.NewClock()
			stub.On(t, tc.args[0], tc.reply)

			_, err := client(stub, clock).Write(context.Background(), tc.args...)
			var pe *ghx.PermissionError
			var ce *ghx.CommandError
			if tc.permission && !errors.As(err, &pe) || !tc.permission && !errors.As(err, &ce) {
				t.Fatalf("err = %v (%T), want a permission error: %v", err, err, tc.permission)
			}
			wantSlept(t, clock)
			wantCalls(t, stub, 1, sentOr(tc.sent, tc.args)...)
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

// Two pacers on one lock file, standing in for two drivers, never run writes
// at once, and each write starts at least 1 s after the last one ended.
func TestPacersSharingALockFilePaceTogether(t *testing.T) {
	t.Parallel()
	clock := ghtest.NewClock()
	lock := filepath.Join(t.TempDir(), "locks", "writes.lock")
	pacers := []*ghx.Pacer{{Gap: ghx.WriteGap, Clock: clock, Lock: lock}, {Gap: ghx.WriteGap, Clock: clock, Lock: lock}}
	var running, most atomic.Int32
	var mu sync.Mutex
	var spans [][2]time.Time // each write's start and end
	var wg sync.WaitGroup
	for _, p := range pacers {
		for range 4 {
			wg.Go(func() {
				err := p.Do(context.Background(), func() error {
					n := running.Add(1)
					for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
					}
					start := clock.Now()
					time.Sleep(time.Millisecond) // let any overlap show
					clock.Advance(100 * time.Millisecond)
					mu.Lock()
					spans = append(spans, [2]time.Time{start, clock.Now()})
					mu.Unlock()
					running.Add(-1)
					return nil
				})
				if err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Errorf("%d writes ran at once, want 1", most.Load())
	}
	if len(spans) != 8 {
		t.Fatalf("%d writes ran, want 8", len(spans))
	}
	slices.SortFunc(spans, func(a, b [2]time.Time) int { return a[0].Compare(b[0]) })
	for i := 1; i < len(spans); i++ {
		if gap := spans[i][0].Sub(spans[i-1][1]); gap < ghx.WriteGap {
			t.Errorf("write %d started %s after the last one ended, want at least %s", i+1, gap, ghx.WriteGap)
		}
	}
}

// A write whose end can't be kept in the lock file keeps the lock until the
// gap has passed, so another process's next write, which cannot tell when it
// ended, still starts at least 1 s after it; and the write is not reported as
// failed.
func TestPacerThatCannotKeepTheEndHoldsTheGap(t *testing.T) {
	t.Parallel()
	clock := ghtest.NewClock()
	lock := filepath.Join(t.TempDir(), "writes.lock")
	failing := &ghx.Pacer{Gap: ghx.WriteGap, Clock: clock, Lock: lock}
	ghx.FailPersist(failing)
	next := &ghx.Pacer{Gap: ghx.WriteGap, Clock: clock, Lock: lock}

	var ended, started time.Time
	if err := failing.Do(context.Background(), func() error { clock.Advance(100 * time.Millisecond); ended = clock.Now(); return nil }); err != nil {
		t.Fatalf("Do = %v, want the write that ran reported as done", err)
	}
	if err := next.Do(context.Background(), func() error { started = clock.Now(); return nil }); err != nil {
		t.Fatal(err)
	}
	if gap := started.Sub(ended); gap < ghx.WriteGap {
		t.Errorf("the next write started %s after the last one ended, want at least %s", gap, ghx.WriteGap)
	}
}

// timerFirstClock's Sleep ends ctx and reports the wait's end, as the wall
// clock's does when its timer and ctx end together.
type timerFirstClock struct {
	*ghtest.Clock
	cancel context.CancelFunc
}

func (c timerFirstClock) Sleep(context.Context, time.Duration) error { c.cancel(); return nil }

// A write whose ctx ends during the gap returns ctx's error without running,
// though the wait reported its end.
func TestWriteCanceledDuringTheGapDoesNotRun(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &ghx.Pacer{Gap: ghx.WriteGap, Clock: timerFirstClock{ghtest.NewClock(), cancel}}
	if err := p.Do(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	var ran bool
	err := p.Do(ctx, func() error { ran = true; return nil })
	if !errors.Is(err, context.Canceled) || ran {
		t.Errorf("Do = %v, ran %v; want context.Canceled without running", err, ran)
	}
}

// A write that waits for another write, in this process or another, returns
// ctx's error, without running, as soon as ctx ends, while the other write
// still runs.
func TestCanceledWriteStopsWaiting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		pacers func(lock string) (active, queued *ghx.Pacer)
	}{
		{"behind a write of this process", func(string) (*ghx.Pacer, *ghx.Pacer) {
			p := &ghx.Pacer{Gap: ghx.WriteGap, Clock: ghtest.NewClock()}
			return p, p
		}},
		{"behind another process's write", func(lock string) (*ghx.Pacer, *ghx.Pacer) {
			return &ghx.Pacer{Gap: ghx.WriteGap, Clock: ghtest.NewClock(), Lock: lock},
				&ghx.Pacer{Gap: ghx.WriteGap, Clock: ghtest.NewClock(), Lock: lock}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			active, queued := tc.pacers(filepath.Join(t.TempDir(), "writes.lock"))
			started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				done <- active.Do(context.Background(), func() error { close(started); <-release; return nil })
			}()
			defer func() {
				close(release)
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			<-started

			ctx, cancel := context.WithCancel(context.Background())
			var ran atomic.Bool
			canceled := make(chan error, 1)
			go func() { canceled <- queued.Do(ctx, func() error { ran.Store(true); return nil }) }()
			cancel()
			select {
			case err := <-canceled:
				if !errors.Is(err, context.Canceled) || ran.Load() {
					t.Errorf("Do = %v, ran %v; want context.Canceled without running", err, ran.Load())
				}
			case <-time.After(10 * time.Second):
				t.Error("a canceled write still waits while another write runs")
			}
		})
	}
}

// The write lock is under PRODCAPTAIN_HOME, else ~/.prodcaptain; with neither set,
// writes are paced in this process only.
func TestWritesLockIsUnderProdCaptainsFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"PRODCAPTAIN_HOME": "/b", "HOME": "/u"}, "/b/locks/writes.lock"},
		{map[string]string{"HOME": "/u"}, "/u/.prodcaptain/locks/writes.lock"},
		{map[string]string{}, ""},
	} {
		if got := ghx.WritesLock(func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("WritesLock with %v = %q, want %q", tc.env, got, tc.want)
		}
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

// #65: the token variable gh reads for the host in use, which a refresh of the
// stored credentials can't change.
func TestTokenVariable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"GH_TOKEN": "x"}, "GH_TOKEN"},
		{map[string]string{"GITHUB_TOKEN": "x"}, "GITHUB_TOKEN"},
		{map[string]string{"GH_HOST": "ghe.example.com", "GH_TOKEN": "x"}, ""},
		{map[string]string{"GH_HOST": "ghe.example.com", "GITHUB_ENTERPRISE_TOKEN": "x"}, "GITHUB_ENTERPRISE_TOKEN"},
		{map[string]string{"GH_HOST": "github.com", "GH_TOKEN": "x"}, "GH_TOKEN"},
		{map[string]string{"GH_HOST": "acme.ghe.com", "GH_TOKEN": "x"}, "GH_TOKEN"},
		{map[string]string{"GH_HOST": "github.localhost", "GITHUB_TOKEN": "x"}, "GITHUB_TOKEN"},
	} {
		if got := ghx.TokenVariable(func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("TokenVariable(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
}

// #65: with a token variable in the client's own environment, the permission
// error says to replace that token, not to refresh stored credentials.
func TestPermissionErrorNamesTheTokenInUse(t *testing.T) {
	t.Parallel()
	stub, clock := ghtest.New(t), ghtest.NewClock()
	stub.On(t, "project", ghtest.Reply{Header: ghtest.Head("403 Forbidden"), Stderr: "HTTP 403: Forbidden (https://api.github.com/graphql)\n", Code: 1})
	c := client(stub, clock)
	c.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GH_HOST=") }), "GH_TOKEN=x")
	_, err := c.Write(context.Background(), "project", "item-add", "1", "--owner", "o", "--url", "u")
	var pe *ghx.PermissionError
	if !errors.As(err, &pe) || !strings.Contains(pe.Next, "GH_TOKEN overrides") || strings.Contains(pe.Next, "gh auth refresh") {
		t.Fatalf("err = %v; want next to say GH_TOKEN overrides the stored credentials", err)
	}
}
