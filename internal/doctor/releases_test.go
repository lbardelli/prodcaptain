package doctor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/install"
)

// codexLatest is the gh call that asks for Codex's newest release, as ghx runs
// it: on github.com, whatever host gh would choose. codexRequests counts only
// this exact call, so a lookup without --hostname github.com asks nothing the
// tests count.
const codexLatest = "api --include repos/" + install.CodexRepo + "/releases/latest --hostname github.com --jq .tag_name"

// vendors are a local HTTPS server standing in for Claude's release bucket,
// counting the requests for its latest object, and the recording gh stub
// standing in for GitHub.
type vendors struct {
	claude   *httptest.Server
	latest   atomic.Value // the latest object's body
	requests atomic.Int32
	gh       *ghtest.Stub
}

func newVendors(t *testing.T, claude, codexTag string) *vendors {
	t.Helper()
	v := &vendors{gh: ghtest.New(t)}
	v.latest.Store(claude + "\n")
	v.claude = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/claude-code-releases/latest" {
			http.NotFound(w, r)
			return
		}
		v.requests.Add(1)
		_, _ = w.Write([]byte(v.latest.Load().(string)))
	}))
	t.Cleanup(v.claude.Close)
	v.gh.On(t, codexLatest, ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: codexTag + "\n"})
	return v
}

// codexRequests counts the gh calls that asked for Codex's newest release.
func (v *vendors) codexRequests(t *testing.T) int {
	t.Helper()
	n := 0
	for _, c := range v.gh.Calls(t) {
		if strings.Join(c.Args, " ") == codexLatest {
			n++
		}
	}
	return n
}

// releaseEnv is a machine with a fresh home that has never checked, whose
// vendors are v, at the time *now holds.
func releaseEnv(t *testing.T, v *vendors, now *time.Time) Env {
	t.Helper()
	// The stub needs mkdir and cat from the PATH it is given.
	vars := map[string]string{"PATH": "/usr/bin:/bin", "HOME": t.TempDir(), ghx.EnvGH: v.gh.Path}
	return Env{GOOS: "darwin", GOARCH: "arm64", Getenv: func(k string) string { return vars[k] }, Home: filepath.Join(vars["HOME"], ".prodcaptain"),
		ClaudeReleases: v.claude.URL + "/claude-code-releases", HTTP: v.claude.Client(), Now: func() time.Time { return *now }}
}

func newerRelease(t *testing.T, e Env) Result {
	t.Helper()
	results, err := Default.Run(context.Background(), e, []string{NewerReleaseCheck})
	if err != nil {
		t.Fatal(err)
	}
	return results[0]
}

// SEC-2: a newer release than a pin is a warning naming both versions, and
// the fix is the release step that records a new pin; a release equal to the
// pin is silent. Within 24 h of a check, the next asks no vendor and gives the
// same finding; a day later it asks again.
func TestNewerRelease(t *testing.T) {
	t.Parallel()
	pinClaude, pinCodex := agentcli.Pins["claude"].Version, agentcli.Pins["codex"].Version
	v := newVendors(t, "99.0.1", "rust-v"+pinCodex)
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	e := releaseEnv(t, v, &now)

	first := newerRelease(t, e)
	if first.Status != StatusWarning || len(first.Problems) != 1 {
		t.Fatalf("newer Claude: %+v; want one warning", first)
	}
	p := first.Problems[0]
	if !strings.Contains(p.Message, "99.0.1") || !strings.Contains(p.Message, pinClaude) || !strings.Contains(first.Summary, "claude 99.0.1 (pinned "+pinClaude+")") {
		t.Errorf("newer Claude: %+v; want the message and summary to name 99.0.1 and the pinned %s", first, pinClaude)
	}
	if !strings.Contains(p.Fix, "new pin") || !strings.Contains(p.Fix, "internal/agentcli/pins.go") || !strings.Contains(p.Fix, "testdata/claude/99.0.1/") {
		t.Errorf("newer Claude fix %q; want the release step that records a new pin", p.Fix)
	}
	if !strings.Contains(first.Summary, "no newer release than codex "+pinCodex) {
		t.Errorf("summary %q; want Codex, at its pin, reported current", first.Summary)
	}
	if v.requests.Load() != 1 || v.codexRequests(t) != 1 {
		t.Fatalf("first check asked Claude %d and Codex %d times; want once each", v.requests.Load(), v.codexRequests(t))
	}
	data, err := os.ReadFile(ReleasesFile(e.Home))
	if err != nil {
		t.Fatal(err)
	}
	var state releaseState
	if err := json.Unmarshal(data, &state); err != nil || state.Releases["claude"].Version != "99.0.1" || !state.Releases["codex"].CheckedAt.Equal(now) {
		t.Errorf("cli-releases.json = %s (%v); want both versions found, dated %s", data, err, now)
	}

	// 23 h later: no request, the same finding.
	now = now.Add(23 * time.Hour)
	if again := newerRelease(t, e); again.Status != StatusWarning || !reflect.DeepEqual(again.Problems[0], p) || v.requests.Load() != 1 || v.codexRequests(t) != 1 {
		t.Errorf("a check within 24 h: %+v, Claude asked %d and Codex %d times; want the same warning and no request", again, v.requests.Load(), v.codexRequests(t))
	}

	// A day after the first: both are asked again. The bucket now gives the
	// pin, which is silent.
	now = now.Add(time.Hour)
	v.latest.Store(pinClaude + "\n")
	if same := newerRelease(t, e); same.Status != StatusOK || len(same.Problems) != 0 || v.requests.Load() != 2 || v.codexRequests(t) != 2 {
		t.Errorf("a day later, every pin newest: %+v, Claude asked %d and Codex %d times; want ok and one more request each", same, v.requests.Load(), v.codexRequests(t))
	}

	// A version older than the pin is silent too.
	older := newVendors(t, "1.0.0", "rust-v0.1.0")
	if r := newerRelease(t, releaseEnv(t, older, &now)); r.Status != StatusOK {
		t.Errorf("older releases than the pins: %+v; want ok", r)
	}
}

// A newer Codex release is named from its rust-v tag.
func TestNewerReleaseCodex(t *testing.T) {
	t.Parallel()
	pinCodex := agentcli.Pins["codex"].Version
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	r := newerRelease(t, releaseEnv(t, newVendors(t, agentcli.Pins["claude"].Version, "rust-v0.999.0"), &now))
	if r.Status != StatusWarning || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Message, "0.999.0") || !strings.Contains(r.Problems[0].Message, pinCodex) {
		t.Errorf("newer Codex: %+v; want one warning naming 0.999.0 and the pinned %s", r, pinCodex)
	}
}

// A vendor that can't be reached, or answers with no version, gives a
// "couldn't check" warning, never a problem, and records nothing: the next
// check asks again.
func TestNewerReleaseCouldNotCheck(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		claude, codexTag string
		down             bool
		codexFails       bool
	}{
		"offline":           {down: true, codexFails: true},
		"unexpected bodies": {claude: "<html>moved</html>", codexTag: "v1.2.3"},
	} {
		v := newVendors(t, c.claude, c.codexTag)
		if c.down {
			v.claude.Close()
		}
		if c.codexFails {
			v.gh = ghtest.New(t) // gh can't reach GitHub
			v.gh.On(t, "api", ghtest.Reply{Stderr: "error connecting to api.github.com\n", Code: 1})
		}
		e := releaseEnv(t, v, &now)
		r := newerRelease(t, e)
		if r.Status != StatusWarning || len(r.Problems) != 2 || !strings.Contains(r.Summary, "couldn't check claude, codex") {
			t.Fatalf("%s: %+v; want a couldn't-check warning for each CLI", name, r)
		}
		for _, p := range r.Problems {
			if !strings.HasPrefix(p.Message, "couldn't check") || !strings.Contains(p.Fix, "nothing blocks") {
				t.Errorf("%s: %+v; want couldn't check, with a fix that blocks nothing", name, p)
			}
		}
		if _, err := os.Stat(ReleasesFile(e.Home)); !os.IsNotExist(err) {
			t.Errorf("%s: cli-releases.json exists (%v); want nothing recorded", name, err)
		}
		// A run starts: the warning refuses nothing.
		rep, err := Default.Prerequisites(context.Background(), e, []string{NewerReleaseCheck})
		if err != nil || rep.Problems != 0 || rep.Warnings != 2 {
			t.Errorf("%s: run start %+v, %v; want 2 warnings and no problem", name, rep, err)
		}
	}
}

// Checks that start together ask each vendor once: the first records under
// the lock, and the others read what it recorded. The clock moves on at each
// reading, so a check that read it before waiting for the lock would find the
// record dated after its own time, and ask again.
func TestNewerReleaseConcurrentChecksAskOnce(t *testing.T) {
	t.Parallel()
	v := newVendors(t, agentcli.Pins["claude"].Version, "rust-v"+agentcli.Pins["codex"].Version)
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	e := releaseEnv(t, v, &start)
	var ticks atomic.Int64
	e.Now = func() time.Time {
		at := start.Add(time.Duration(ticks.Add(1)) * time.Second)
		runtime.Gosched() // let another check read a later time and lock first
		return at
	}
	const checks = 8
	var wg sync.WaitGroup
	for range checks {
		wg.Go(func() {
			if r := newerRelease(t, e); r.Status != StatusOK {
				t.Errorf("concurrent check: %+v; want ok", r)
			}
		})
	}
	wg.Wait()
	if v.requests.Load() != 1 || v.codexRequests(t) != 1 {
		t.Errorf("%d concurrent checks asked Claude %d and Codex %d times; want once each", checks, v.requests.Load(), v.codexRequests(t))
	}
}

// A recorded check dated after now, as a clock set back leaves, is not
// current: the vendors are asked again.
func TestNewerReleaseFutureRecordAsksAgain(t *testing.T) {
	t.Parallel()
	v := newVendors(t, agentcli.Pins["claude"].Version, "rust-v"+agentcli.Pins["codex"].Version)
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	e := releaseEnv(t, v, &now)
	if err := RecordReleases(e.Home, map[string]string{"claude": "99.0.0", "codex": "99.0.0"}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r := newerRelease(t, e); r.Status != StatusOK || v.requests.Load() != 1 || v.codexRequests(t) != 1 {
		t.Errorf("a record dated in the future: %+v, Claude asked %d and Codex %d times; want ok from one new request each", r, v.requests.Load(), v.codexRequests(t))
	}
}
