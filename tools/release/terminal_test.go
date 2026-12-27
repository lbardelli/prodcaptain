package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"prodcaptain/internal/ptytest"
)

// #240: the release tool runs in the operator's terminal, and each command it
// runs, a check or ssh-keygen, may use that terminal. These tests run the
// test binary as the tool, in a session of its own whose controlling terminal
// is a new pseudo-terminal, as a terminal window runs it, and run one command
// through Tool.run there.

// The test binary runs terminalScript through Tool.run, as build runs a
// check, when it is set: see runUnderTerminal.
const (
	terminalScript  = "RELEASE_TEST_TERMINAL_SCRIPT"
	terminalTimeout = "RELEASE_TEST_TERMINAL_TIMEOUT"
	// leadDelay is how long the test binary, as lead, waits before lead
	// runs, once it has said "lead starting.".
	leadDelay = "RELEASE_TEST_LEAD_DELAY"
)

// runUnderTerminal runs the script with /bin/sh through Tool.run, with the
// Ctrl-C handling of main, then prints how it ended and whether the tool has
// the terminal back.
func runUnderTerminal(script string) int {
	timeout, err := time.ParseDuration(os.Getenv(terminalTimeout))
	if err != nil {
		fmt.Println("timeout:", err)
		return 2
	}
	dir, err := os.Getwd()
	if err != nil {
		fmt.Println("dir:", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	before, err := unix.IoctlGetTermios(0, unix.TIOCGETA)
	if err != nil {
		fmt.Println("settings:", err)
		return 2
	}
	err = (&Tool{Dir: dir, Out: os.Stdout}).run(ctx, timeout, nil, "/bin/sh", "-c", script)
	_, foreground := foregroundTerminal(os.Stdin)
	after, aerr := unix.IoctlGetTermios(0, unix.TIOCGETA)
	if aerr == nil {
		// PENDIN is the kernel's state, not a setting: it sets it when
		// canonical mode comes back on.
		after.Lflag &^= unix.PENDIN
	}
	fmt.Printf("\nrun: %v\nforeground: %v\nsettings kept: %v\n", err, foreground, aerr == nil && *after == *before)
	return 0
}

// session is the tool in a terminal of its own: what the terminal shows, and
// its keyboard.
type session struct {
	controller *os.File
	mu         sync.Mutex
	out        bytes.Buffer
}

// underTerminal starts the tool on script, with timeout and env, in a new
// pseudo-terminal. The SSH agent and askpass of the test's environment are
// left out, so ssh-keygen asks the terminal for a passphrase.
func underTerminal(t *testing.T, script string, timeout time.Duration, env ...string) *session {
	t.Helper()
	controller, terminal := ptytest.Open(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self) // #nosec G204 -- this test binary, as the release tool
	cmd.Dir = t.TempDir()
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SSH_AUTH_SOCK=") && !strings.HasPrefix(kv, "SSH_ASKPASS") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, append([]string{terminalScript + "=" + script, terminalTimeout + "=" + timeout.String()}, env...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, terminal, terminal
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = terminal.Close()
	// The tool is reaped only after its group is killed, so the group's ID
	// is still its own.
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	s := &session{controller: controller}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := controller.Read(buf)
			s.mu.Lock()
			s.out.Write(buf[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

// until waits for the terminal to show what re matches, and returns its
// submatches.
func (s *session) until(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		m := re.FindStringSubmatch(s.out.String())
		s.mu.Unlock()
		if m != nil {
			return m
		}
		if time.Now().After(deadline) {
			t.Fatalf("the terminal shows no %s after a minute:\n%s", re, s.shown())
		}
	}
}

// ended waits for the tool to say how the command ended, and checks that it
// ended as want says and that the tool has the terminal back, with the
// settings it had.
func (s *session) ended(t *testing.T, want string) {
	t.Helper()
	got := s.until(t, regexp.MustCompile(`run: (.*)\r\nforeground: (\w+)\r\nsettings kept: (\w+)`))
	if got[1] != want {
		t.Errorf("run ended with %q, want %q; the terminal shows:\n%s", got[1], want, s.shown())
	}
	if got[2] != "true" {
		t.Errorf("the tool hasn't the terminal back after run; it shows:\n%s", s.shown())
	}
	if got[3] != "true" {
		t.Errorf("the terminal's settings changed across run; it shows:\n%s", s.shown())
	}
}

func (s *session) shown() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.String()
}

// typ types text on the terminal's keyboard.
func (s *session) typ(t *testing.T, text string) {
	t.Helper()
	if _, err := s.controller.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// A command that reads the terminal, or changes its settings, runs to its
// end: macOS stopped it in the background of the terminal until its timeout.
func TestRunGivesTheCommandTheTerminal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, script, input, want string }{
		{"reads it", `read line && echo "read: $line"`, "hello\n", "read: hello"},
		{"changes its settings", `stty -echo && stty echo && echo "stty: done"`, "", "stty: done"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := underTerminal(t, c.script, 30*time.Second)
			s.typ(t, c.input)
			s.ended(t, "<nil>")
			if !strings.Contains(s.shown(), c.want) {
				t.Errorf("the terminal doesn't show %q:\n%s", c.want, s.shown())
			}
		})
	}
}

// build signs checksums.txt with ssh-keygen through run: it asks the
// terminal for the key's passphrase, unless the SSH agent holds the key.
func TestRunSignsFromTheTerminal(t *testing.T) {
	t.Parallel()
	const passphrase = "release passphrase"
	sign := `ssh-keygen -Y sign -n ` + signer + ` -f "$KEY" "$SUMS"`
	setup := func(t *testing.T) (key, sums string) {
		dir := t.TempDir()
		key, sums = filepath.Join(dir, "release"), filepath.Join(dir, checksumsName)
		runCmd(t, "", nil, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "release", "-f", key)
		write(t, sums, "checksums\n")
		return key, sums
	}
	signed := func(t *testing.T, s *session, sums string) {
		t.Helper()
		s.ended(t, "<nil>")
		if _, err := os.Stat(sums + ".sig"); err != nil {
			t.Errorf("no signature after run: %v; the terminal shows:\n%s", err, s.shown())
		}
	}

	t.Run("passphrase", func(t *testing.T) {
		t.Parallel()
		key, sums := setup(t)
		runCmd(t, "", nil, "ssh-keygen", "-q", "-p", "-P", "", "-N", passphrase, "-f", key)
		s := underTerminal(t, sign, 30*time.Second, "KEY="+key, "SUMS="+sums)
		s.until(t, regexp.MustCompile(`(?i)passphrase`))
		s.typ(t, passphrase+"\n")
		signed(t, s, sums)
	})

	t.Run("key in the agent", func(t *testing.T) {
		t.Parallel()
		key, sums := setup(t)
		// A socket's path is short: t.TempDir's can be too long for one.
		dir, err := os.MkdirTemp("", "agent")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		sock := filepath.Join(dir, "s")
		agent := exec.Command("ssh-agent", "-D", "-a", sock)
		if err := agent.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = agent.Process.Kill(); _ = agent.Wait() })
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(sock); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("ssh-agent made no socket in 10 seconds")
			}
		}
		runCmd(t, "", []string{"SSH_AUTH_SOCK=" + sock}, "ssh-add", "-q", key)
		// The file now needs a passphrase: only the agent signs without one.
		runCmd(t, "", nil, "ssh-keygen", "-q", "-p", "-P", "", "-N", passphrase, "-f", key)
		s := underTerminal(t, sign, 30*time.Second, "KEY="+key, "SUMS="+sums, "SSH_AUTH_SOCK="+sock)
		signed(t, s, sums)
		if strings.Contains(strings.ToLower(s.shown()), "passphrase") {
			t.Errorf("ssh-keygen asked for the passphrase with the key in the agent:\n%s", s.shown())
		}
	})
}

// A timeout or Ctrl-C ends every process the command started, also one that
// ignores Ctrl-C, as a shell's background job does; so does the command's
// own end, without waiting for what it left behind. Ctrl-C reads as
// interrupted whatever the command does with it: dies of it, ignores it, or
// catches it and exits 0. The terminal's settings that the command changed
// are put back.
func TestRunEndsEveryProcess(t *testing.T) {
	t.Parallel()
	const job = `sleep 300 & echo "pid: $!."; `
	for _, c := range []struct {
		name, script string
		timeout      time.Duration
		ctrlC        bool
		want         string
	}{
		{"left behind", job + `exit 0`, time.Minute, false, "<nil>"},
		{"Ctrl-C", job + `sleep 301`, time.Minute, true, errInterrupted.Error()},
		{"Ctrl-C ignored", `trap '' INT; ` + job + `sleep 301`, time.Minute, true, errInterrupted.Error()},
		{"Ctrl-C caught", `trap 'exit 0' INT; ` + job + `sleep 301`, time.Minute, true, errInterrupted.Error()},
		{"Ctrl-C caught, exits at once", `exec perl -e '$SIG{INT} = sub { exit 0 }; $| = 1; print "pid: $$.\n"; sleep 300'`, time.Minute, true, errInterrupted.Error()},
		{"timeout", job + `sleep 301`, 2 * time.Second, false, "timed out after 2s"},
		{"timeout after changing settings", `stty -echo -icanon; ` + job + `sleep 301`, 2 * time.Second, false, "timed out after 2s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := underTerminal(t, c.script, c.timeout)
			pid, err := strconv.Atoi(s.until(t, regexp.MustCompile(`pid: (\d+)\.`))[1])
			if err != nil {
				t.Fatal(err)
			}
			if c.ctrlC {
				s.typ(t, "\x03")
			}
			s.ended(t, c.want)
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if err := unix.Kill(pid, 0); errors.Is(err, unix.ESRCH) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the command's process %d still runs 10 seconds after run ended", pid)
				}
			}
		})
	}
}

// Ctrl-C while lead starts, before it watches for Ctrl-C, reads as
// interrupted too: until lead has taken the terminal, Ctrl-C reaches the
// tool.
func TestRunInterruptedAtTheHandoff(t *testing.T) {
	t.Parallel()
	s := underTerminal(t, "exit 0", time.Minute, leadDelay+"=30s")
	s.until(t, regexp.MustCompile(`lead starting\.`))
	s.typ(t, "\x03")
	s.ended(t, errInterrupted.Error())
}
