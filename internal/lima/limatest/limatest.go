// Package limatest is a recording limactl stub for tests of a project's
// runtime (ADR-024): it records each call, keeps one instance's status, and
// runs the commands a run sends the guest on this machine, in the worktree
// itself, as its guest. No VM starts.
package limatest

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Stub is a limactl stand-in in a folder of the test's own.
type Stub struct {
	// Dir holds the stub, what it records and its settings.
	Dir string
	// Path is the stub's executable, for lima.EnvLimactl.
	Path string
}

// script is the stub. It records "<args>" a line in calls. list prints the
// instance with the status in state, if any; start and stop set it; a
// command run as runner (bash -s) has its script saved and, unless it is a
// sync, a clean, a pull, a probe or a stop of the services, run here with
// sh, with a timeout that only runs its command. As the worktree is its
// guest's copy, the files a sync would send are already there, and a clean
// removes the worktree's ignored files: all the real one would find there
// that the sync didn't send, as git metadata never is in the guest. The
// probe prints every check ok, or a failed mac check when probe-fail exists.
const script = `#!/bin/sh
stub=%s
printf '%%s\n' "$*" >> "$stub/calls"
case "$1" in
--version) echo "limactl version $(cat "$stub/version" 2>/dev/null || echo 2.3.2)"; exit 0 ;;
list)
  if [ -s "$stub/state" ]; then printf '{"name":"%%s","status":"%%s"}\n' "$(cat "$stub/name")" "$(cat "$stub/state")"; fi
  exit 0 ;;
start) echo Running > "$stub/state"; exit 0 ;;
stop) echo Stopped > "$stub/state"; exit 0 ;;
edit) exit 0 ;;
esac
case "$*" in
*"bash -s") ;;
*) exit 0 ;;
esac
n=$(wc -l < "$stub/calls" | tr -d ' ')
cat > "$stub/in-$n"
if grep -aq prodcaptain_sync "$stub/in-$n"; then echo sync >> "$stub/guest"; exit 0; fi
if grep -aq prodcaptain_clean "$stub/in-$n"; then
  echo clean >> "$stub/guest"
  dest=$(sed -n "s/^cd '\(.*\)'\$/\1/p" "$stub/in-$n")
  cd "$dest" || exit 125
  git ls-files -z --others --ignored --exclude-standard | xargs -0 rm -f --
  exit 0
fi
if grep -aq 'docker pull' "$stub/in-$n"; then echo pull >> "$stub/guest"; exit 0; fi
if grep -aq 'say() { echo "probe guest' "$stub/in-$n"; then
  echo probe >> "$stub/guest"
  for c in home git worktrees root mac own internet dns; do echo "probe guest $c ok"; done
  for c in home git own internet dns; do echo "probe container $c ok"; done
  if [ -e "$stub/probe-fail" ]; then echo "probe container mac FAIL reached 192.168.5.2:1"; else echo "probe container mac ok"; fi
  exit 0
fi
if grep -aq "systemctl --user stop 'prodcaptain-task-" "$stub/in-$n"; then echo stop-all >> "$stub/guest"; exit 0; fi
if grep -aq 'systemd-run' "$stub/in-$n"; then echo service >> "$stub/guest"; exit 0; fi
echo command >> "$stub/guest"
mkdir -p "$stub/bin"
printf '#!/bin/sh\nshift 3\nexec "$@"\n' > "$stub/bin/timeout"
chmod +x "$stub/bin/timeout"
PATH="$stub/bin:$PATH" exec sh "$stub/in-$n"
`

// New writes a stub that answers for the instance name, which doesn't exist
// yet.
func New(t *testing.T, name string) *Stub {
	t.Helper()
	dir := t.TempDir()
	s := &Stub{Dir: dir, Path: filepath.Join(dir, "limactl")}
	q := "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
	s.write(t, "limactl", fmt.Sprintf(script, q))
	if err := os.Chmod(s.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	s.write(t, "name", name)
	return s
}

func (s *Stub) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.Dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *Stub) read(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// SetState gives the instance the status state, as limactl list shows it;
// "" makes it absent.
func (s *Stub) SetState(t *testing.T, state string) { t.Helper(); s.write(t, "state", state) }

// State is the instance's status now, "" when it is absent.
func (s *Stub) State(t *testing.T) string {
	t.Helper()
	if lines := s.read(t, "state"); len(lines) > 0 {
		return lines[0]
	}
	return ""
}

// SetVersion makes limactl report version.
func (s *Stub) SetVersion(t *testing.T, version string) { t.Helper(); s.write(t, "version", version) }

// FailProbe makes the runtime probe report that a container reached the
// Mac.
func (s *Stub) FailProbe(t *testing.T) { t.Helper(); s.write(t, "probe-fail", "") }

// Calls are the stub's calls so far, each its arguments joined by spaces.
func (s *Stub) Calls(t *testing.T) []string { t.Helper(); return s.read(t, "calls") }

// Guest is what the guest got so far, in order: sync, clean, pull, probe,
// stop-all, service or command.
func (s *Stub) Guest(t *testing.T) []string { t.Helper(); return s.read(t, "guest") }

// NoPort stands in for the port the runtime probe opens on the Mac
// (lima.UseProbeListener): the stub's guest tries none, and a check's own
// sandbox may refuse to open one. It is a listener on 127.0.0.1:4242 that
// no connection reaches.
func NoPort() (net.Listener, error) { return &fakeListener{done: make(chan struct{})}, nil }

type fakeListener struct {
	done chan struct{}
	once sync.Once
}

func (l *fakeListener) Accept() (net.Conn, error) { <-l.done; return nil, net.ErrClosed }

func (l *fakeListener) Close() error { l.once.Do(func() { close(l.done) }); return nil }

func (l *fakeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4242} }
