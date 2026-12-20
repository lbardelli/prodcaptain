package codexprobe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// serverEnv makes this test binary act as codex app-server: its value names
// the answer it gives to account/rateLimits/read.
const serverEnv = "PRODCAPTAIN_TEST_APP_SERVER"

// The answers the stand-in server gives, by name. Their shapes follow the
// app-server protocol's GetAccountRateLimitsResponse.
var answers = map[string]string{
	"exhausted": `{"result":{"ordinaryUsageAllowed":false,"rateLimits":{"limitId":"codex","primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1797600000},"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1797627600},"rateLimitReachedType":null}}}`,
	"reached":   `{"result":{"ordinaryUsageAllowed":null,"rateLimits":{"primary":{"usedPercent":42,"resetsAt":1797600000},"secondary":{"usedPercent":100,"resetsAt":1797627600},"rateLimitReachedType":"rate_limit_reached"}}}`,
	"null":      `{"result":{"ordinaryUsageAllowed":null,"rateLimits":{"primary":{"usedPercent":100,"resetsAt":1797600000},"rateLimitReachedType":null}}}`,
	"allowed":   `{"result":{"ordinaryUsageAllowed":true,"rateLimits":{"primary":{"usedPercent":12,"resetsAt":1797600000}}}}`,
	"error":     `{"error":{"code":-32600,"message":"usageUnavailable"}}`,
}

// TestMain runs the stand-in server when serverEnv is set: it answers
// initialize, then, after a server notification, answers
// account/rateLimits/read as serverEnv names, and records each message it got
// in $PRODCAPTAIN_TEST_APP_SERVER_LOG with its arguments and CODEX_HOME. "exit"
// exits before answering; "silent" answers nothing until its input closes.
func TestMain(m *testing.M) {
	answer := os.Getenv(serverEnv)
	if answer == "" {
		os.Exit(m.Run())
	}
	log, err := os.Create(os.Getenv(serverEnv + "_LOG"))
	if err != nil {
		os.Exit(3)
	}
	fmt.Fprintf(log, "args %q\nCODEX_HOME=%s\n", os.Args[1:], os.Getenv("CODEX_HOME"))
	if answer == "exit" {
		fmt.Fprintln(os.Stderr, "Error: not logged in")
		os.Exit(1)
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		fmt.Fprintf(log, "%s\n", in.Bytes())
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		switch {
		case answer == "silent" || m.ID == nil:
		case m.Method == "initialize":
			fmt.Printf(`{"id":%d,"result":{"userAgent":"codex/0.177.4"}}`+"\n", *m.ID)
		case m.Method == "account/rateLimits/read":
			fmt.Println(`{"method":"account/rateLimits/updated","params":{}}`)
			fmt.Println(`{"id":99,"method":"item/tool/requestUserInput","params":{}}`)
			fmt.Printf(`{"id":%d,`+answers[answer][1:]+"\n", *m.ID)
		}
	}
	os.Exit(0)
}

// runIn is a Run that starts the child plainly, under env: the engine's
// supervision of it is tested where the engine runs it (internal/runs).
func runIn(env []string) Run {
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...) // #nosec G204 -- this test binary
		cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, stdin, stdout, stderr
		return cmd.Run()
	}
}

// probe runs Probe against the stand-in server giving answer, under a
// CODEX_HOME, and returns its result and what the server got.
func probe(t *testing.T, answer string) (Result, error, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := t.TempDir() + "/log"
	env := []string{serverEnv + "=" + answer, serverEnv + "_LOG=" + log, "CODEX_HOME=/accounts/codex/2"}
	r, err := Probe(context.Background(), runIn(env), self, []string{"-c", "check_for_update_on_startup=false"})
	got, _ := os.ReadFile(log)
	return r, err, string(got)
}

// The probe confirms a quota when the account reports ordinary usage used up,
// or a limit reached, with the latest reset among the windows at 100 %. It
// asks the server it starts under the failing account's environment, with
// initialize, initialized, then account/rateLimits/read without reset-credit
// details, and skips the server's own notifications and requests.
func TestOrdinaryUsageFalseConfirms(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		answer string
		want   Result
	}{
		{"exhausted", Result{Confirmed: true, ResetsAt: 1797627600, Detail: "ordinaryUsageAllowed is false"}},
		{"reached", Result{Confirmed: true, ResetsAt: 1797627600, Detail: "rateLimitReachedType is rate_limit_reached"}},
	} {
		t.Run(tt.answer, func(t *testing.T) {
			t.Parallel()
			r, err, got := probe(t, tt.answer)
			if err != nil || r != tt.want {
				t.Fatalf("Probe = %+v, %v; want %+v\nserver got:\n%s", r, err, tt.want, got)
			}
			lines := strings.Split(strings.TrimSpace(got), "\n")
			want := []string{
				`args ["-c" "check_for_update_on_startup=false" "app-server"]`,
				"CODEX_HOME=/accounts/codex/2",
				`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"prodcaptain","version":"1"}}}`,
				`{"method":"initialized"}`,
				`{"id":2,"method":"account/rateLimits/read","params":{"excludeResetCreditDetails":true}}`,
			}
			if !slices.Equal(lines, want) {
				t.Fatalf("the server got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
			}
		})
	}
}

// A null ordinaryUsageAllowed with no limit reached, usage still allowed, an
// error answer, a server that exits, and one that never answers confirm
// nothing: the quota stays text-only and the run stops.
func TestNullOrErrorStops(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		answer, detail, err string
	}{
		{"null", "ordinaryUsageAllowed is null", ""},
		{"allowed", "ordinaryUsageAllowed is true", ""},
		{"error", "", "account/rateLimits/read: error -32600: usageUnavailable"},
		{"exit", "", "not logged in"},
	} {
		t.Run(tt.answer, func(t *testing.T) {
			t.Parallel()
			r, err, got := probe(t, tt.answer)
			// The run is live, so no error speaks of a cancellation (R2-1).
			if r.Confirmed || r.Detail != tt.detail || (err == nil) != (tt.err == "") || (err != nil && (!strings.Contains(err.Error(), tt.err) || strings.Contains(err.Error(), "cancel"))) {
				t.Fatalf("Probe = %+v, %v; want unconfirmed, %q, error %q\nserver got:\n%s", r, err, tt.detail, tt.err, got)
			}
		})
	}

	t.Run("silent", func(t *testing.T) {
		t.Parallel()
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		// A server that never answers is stopped at the deadline, here the
		// test's rather than Timeout.
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		env := []string{serverEnv + "=silent", serverEnv + "_LOG=" + t.TempDir() + "/log"}
		r, err := Probe(ctx, runIn(env), self, nil)
		if err == nil || r.Confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Probe = %+v, %v; want the deadline's error", r, err)
		}
	})

	t.Run("no rateLimits", func(t *testing.T) {
		t.Parallel()
		if r, err := Decide(json.RawMessage(`{"ordinaryUsageAllowed":false}`)); err == nil || r.Confirmed {
			t.Fatalf("Decide = %+v, %v; want an error", r, err)
		}
	})
}
