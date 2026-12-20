// Package ghtest is the recording gh stub and a fake clock for tests of code
// that runs gh through ghx (plan, Phase 2 §1). The stub is a shell script in
// the test's own temporary folder; Env names it in PRODCAPTAIN_GH.
package ghtest

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"prodcaptain/internal/ghx"
)

// Reply is what the stub prints and the status it exits with. As gh api does,
// the stub prints Header before Stdout only when the last of its -i, --include
// and --include=<bool> arguments before any "--" turns headers on, and prints
// neither when the last of its --silent and --silent=<bool> turns silence on.
type Reply struct {
	Header         string // a response's status line and headers: see Head
	Stdout, Stderr string
	Code           int
	// Files are written, by name, into the folder the run's last --dir or
	// -D names, as gh release download writes the assets it downloads.
	Files map[string]string
}

// Head is a response's status line and headers as gh api --include prints
// them, as in Head("403 Forbidden", "Retry-After: 30").
func Head(status string, headers ...string) string {
	var b strings.Builder
	b.WriteString("HTTP/2.0 " + status + "\n")
	for _, h := range headers {
		b.WriteString(h + "\r\n")
	}
	b.WriteString("\r\n")
	return b.String()
}

// Call is one recorded run of the stub: its arguments and what it read on
// stdin.
type Call struct {
	Args  []string
	Stdin string
}

// Stub is a recording gh. Each run records its arguments and stdin, then
// replies with the first rule, in the order they were added, whose prefix
// begins its space-joined arguments. With no rule it prints nothing and
// exits 0. Runs are recorded one at a time, so concurrent runs are safe.
type Stub struct {
	Path string // the stub's executable

	dir   string
	mu    sync.Mutex
	rules int
}

const script = `#!/bin/sh
dir=%s
while ! mkdir "$dir/lock" 2>/dev/null; do sleep 0.01; done
n=$(($(cat "$dir/count") + 1))
echo "$n" > "$dir/count"
printf '%%s\0' "$@" > "$dir/calls/$n.args"
cat > "$dir/calls/$n.stdin"
reply=
for rule in "$dir"/rules/*; do
  [ -e "$rule/match" ] && [ ! -e "$rule/used" ] || continue
  match=$(cat "$rule/match")
  case "$*" in
  "$match"*)
    reply=$rule
    if [ -e "$rule/once" ]; then : > "$rule/used"; fi
    break ;;
  esac
done
rmdir "$dir/lock"
[ -n "$reply" ] || exit 0
include= silent=
for a in "$@"; do
  case "$a" in
  --) break ;;
  -i|--include) include=1 ;;
  -i=*|--include=*) case "${a#*=}" in 1|t|T|true|TRUE|True) include=1 ;; *) include= ;; esac ;;
  --silent) silent=1 ;;
  --silent=*) case "${a#*=}" in 1|t|T|true|TRUE|True) silent=1 ;; *) silent= ;; esac ;;
  esac
done
if [ -d "$reply/files" ]; then
  out= next=
  for a in "$@"; do
    if [ -n "$next" ]; then out=$a; next=; continue; fi
    case "$a" in
    --) break ;;
    --dir|-D) next=1 ;;
    --dir=*) out=${a#--dir=} ;;
    esac
  done
  [ -n "$out" ] && cp "$reply/files"/* "$out"/
fi
if [ -z "$silent" ]; then
  [ -z "$include" ] || cat "$reply/header"
  cat "$reply/stdout"
fi
cat "$reply/stderr" >&2
exit "$(cat "$reply/code")"
`

// New makes a stub in a temporary folder of t's own.
func New(t testing.TB) *Stub {
	t.Helper()
	s := &Stub{dir: t.TempDir()}
	s.Path = filepath.Join(s.dir, "gh")
	for _, d := range []string{"calls", "rules"} {
		mustMkdir(t, filepath.Join(s.dir, d))
	}
	mustWrite(t, filepath.Join(s.dir, "count"), "0\n", 0o600)
	mustWrite(t, s.Path, fmt.Sprintf(script, shellQuote(s.dir)), 0o700)
	return s
}

// Env is the environment entry that makes ghx run the stub.
func (s *Stub) Env() string { return ghx.EnvGH + "=" + s.Path }

// On replies r to every run whose arguments begin with prefix.
func (s *Stub) On(t testing.TB, prefix string, r Reply) { s.add(t, prefix, r, false) }

// Once replies r to the first run whose arguments begin with prefix, and
// then to no other.
func (s *Stub) Once(t testing.TB, prefix string, r Reply) { s.add(t, prefix, r, true) }

func (s *Stub) add(t testing.TB, prefix string, r Reply, once bool) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules++
	rule := filepath.Join(s.dir, "rules", fmt.Sprintf("%06d", s.rules))
	mustMkdir(t, rule)
	mustWrite(t, filepath.Join(rule, "header"), r.Header, 0o600)
	mustWrite(t, filepath.Join(rule, "stdout"), r.Stdout, 0o600)
	mustWrite(t, filepath.Join(rule, "stderr"), r.Stderr, 0o600)
	mustWrite(t, filepath.Join(rule, "code"), strconv.Itoa(r.Code), 0o600)
	if len(r.Files) > 0 {
		mustMkdir(t, filepath.Join(rule, "files"))
		for name, text := range r.Files {
			mustWrite(t, filepath.Join(rule, "files", name), text, 0o600)
		}
	}
	if once {
		mustWrite(t, filepath.Join(rule, "once"), "", 0o600)
	}
	// The match file goes last: the stub skips a rule until it can read it.
	mustWrite(t, filepath.Join(rule, "match"), prefix, 0o600)
}

// Calls are the stub's runs so far, in order.
func (s *Stub) Calls(t testing.TB) []Call {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, "count"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(string(bytes.TrimSpace(data)))
	if err != nil {
		t.Fatal(err)
	}
	calls := make([]Call, 0, n)
	for i := 1; i <= n; i++ {
		base := filepath.Join(s.dir, "calls", strconv.Itoa(i))
		args, err := os.ReadFile(base + ".args")
		if err != nil {
			t.Fatal(err)
		}
		stdin, err := os.ReadFile(base + ".stdin")
		if err != nil {
			t.Fatal(err)
		}
		c := Call{Stdin: string(stdin)}
		c.Args = strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00")
		calls = append(calls, c)
	}
	return calls
}

// Clock is a fake ghx.Clock: Sleep returns at once, records how long it was
// asked to wait and moves the time on by that much.
type Clock struct {
	mu    sync.Mutex
	now   time.Time
	slept []time.Duration
}

// NewClock is a clock at a fixed time.
func NewClock() *Clock {
	return &Clock{now: time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)}
}

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Sleep records d when it is positive, and moves the time on by it.
func (c *Clock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slept = append(c.slept, d)
	c.now = c.now.Add(d)
	return nil
}

// Advance moves the time on by d, as a command that took d would.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Slept are the waits so far, in order.
func (c *Clock) Slept() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.slept...)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func mustMkdir(t testing.TB, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t testing.TB, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}
