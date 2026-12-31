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
	// leadPause, set, makes lead wait for a line once it has taken the
	// terminal and said "terminal taken.".
	leadPause = "RELEASE_TEST_LEAD_PAUSE"
	// terminalCommand, set, is the command run runs in place of the
	// script.
	terminalCommand = "RELEASE_TEST_TERMINAL_COMMAND"
	// leaderSeenLate is how long run takes, as the tool, to go on once it
	// has seen its leader end.
	leaderSeenLate = "RELEASE_TEST_LEADER_SEEN_LATE"
	// leadOutlivesTerm, set, makes the test binary, as lead, ignore
	// SIGTERM while it waits leadDelay, then say "lead ready.": a lead that
	// asks for the terminal after run has begun to end its group.
	leadOutlivesTerm = "RELEASE_TEST_LEAD_OUTLIVES_TERM"
	// relayDelay is how long the test binary, as lead, waits before it
	// reports a signal.
	relayDelay = "RELEASE_TEST_RELAY_DELAY"
	// parentLate is how long the tool's ctx takes, as the tool, to end once
	// the tool has got Ctrl-C: signal.NotifyContext ends it from a goroutine
	// of its own, which may run late.
	parentLate = "RELEASE_TEST_PARENT_LATE"
	// interruptSeen is the file, in the command's folder, that the tool with
	// parentLate writes once it has got Ctrl-C.
	interruptSeen = "interrupt-seen"
	// leadHold is how long the test binary, as lead, waits once it has been
	// given the terminal, before it starts the command.
	leadHold = "RELEASE_TEST_LEAD_HOLD"
	// toolPID is the tool's process ID, in the command's environment.
	toolPID = "RELEASE_TEST_TOOL_PID"
	// toStop, set, makes the tool turn on the terminal's tostop setting
	// before run: a process in the background of the terminal that writes to
	// it is stopped.
	toStop = "RELEASE_TEST_TOSTOP"
	// launchPause is how long the test binary, as lead, waits once the
	// command couldn't start and it has said "launch failed.", before it
	// says why.
	launchPause = "RELEASE_TEST_LAUNCH_PAUSE"
	// terminalFirst, set, is a script the tool runs through Tool.run
	// before the one it reports on, as build runs one check after another.
	terminalFirst = "RELEASE_TEST_TERMINAL_FIRST"
	// outputPipe makes the tool's output, which the command writes to, a
	// pipe: "closed", one whose reader is closed, as in build | head once
	// head has ended; "full", one whose reader is open but reads nothing,
	// and that is full.
	outputPipe = "RELEASE_TEST_OUTPUT_PIPE"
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
	if d, err := time.ParseDuration(os.Getenv(leaderSeenLate)); err == nil {
		leaderEnded = func() { time.Sleep(d) }
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if d, err := time.ParseDuration(os.Getenv(parentLate)); err == nil {
		stop()
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		defer cancel()
		ints := make(chan os.Signal, 1)
		signal.Notify(ints, os.Interrupt)
		go func() {
			<-ints
			// The runtime has the signal now: a script can wait for this file.
			_ = os.WriteFile(filepath.Join(dir, interruptSeen), nil, 0o600)
			time.Sleep(d)
			cancel()
		}()
	}
	before, err := unix.IoctlGetTermios(0, unix.TIOCGETA)
	if err != nil {
		fmt.Println("settings:", err)
		return 2
	}
	if _, ok := os.LookupEnv(toStop); ok {
		before.Lflag |= unix.TOSTOP
		if err := unix.IoctlSetTermios(0, unix.TIOCSETA, before); err != nil {
			fmt.Println("settings:", err)
			return 2
		}
	}
	if first, ok := os.LookupEnv(terminalFirst); ok {
		err := (&Tool{Dir: dir, Out: os.Stdout}).run(ctx, timeout, nil, "/bin/sh", "-c", first)
		fmt.Printf("\nfirst run: %v\n", err)
	}
	name, args := "/bin/sh", []string{"-c", script}
	if command, ok := os.LookupEnv(terminalCommand); ok {
		name, args = command, nil
	}
	out := os.Stdout
	if kind, ok := os.LookupEnv(outputPipe); ok {
		r, w, err := os.Pipe()
		if err != nil {
			fmt.Println("pipe:", err)
			return 2
		}
		defer w.Close()
		if kind == "closed" {
			_ = r.Close()
		} else {
			defer r.Close()
			if err := fill(w); err != nil {
				fmt.Println("filling the pipe:", err)
				return 2
			}
		}
		out = w
	}
	err = (&Tool{Dir: dir, Out: out}).run(ctx, timeout, []string{toolPID + "=" + strconv.Itoa(os.Getpid())}, name, args...)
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

// fill writes to the pipe w until it is full, then leaves it blocking, as
// the command gets it.
func fill(w *os.File) error {
	fd := int(w.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		return err
	}
	var err error
	for _, size := range []int{4096, 1} {
		for b := make([]byte, size); err == nil; {
			_, err = unix.Write(fd, b)
		}
		if !errors.Is(err, unix.EAGAIN) {
			return err
		}
		err = nil
	}
	return unix.SetNonblock(fd, false)
}

// session is the tool in a terminal of its own: what the terminal shows, and
// its keyboard.
type session struct {
	controller *os.File
	tool       int // the tool's process ID, and its group's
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
	s := &session{controller: controller, tool: cmd.Process.Pid}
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
			t.Fatalf("the terminal shows no %s after a minute:\n%s\n%s", re, s.shown(), s.stuck())
		}
	}
}

// stuck says what the tool's processes are doing, for a failure that shows
// nothing else: their states, then what the terminal shows once SIGQUIT has
// made each Go process of the session print its goroutines.
func (s *session) stuck() string {
	list := func() string {
		out, err := exec.Command("/bin/ps", "-A", "-o", "pid=,ppid=,pgid=,tpgid=,stat=,wchan=,command=").CombinedOutput()
		if err != nil {
			return "ps: " + err.Error()
		}
		tool, lines := strconv.Itoa(s.tool), []string{"pid ppid pgid tpgid stat wchan command:"}
		for line := range strings.Lines(string(out)) {
			if f := strings.Fields(line); len(f) > 3 && (f[0] == tool || f[1] == tool || f[3] == tool) {
				lines = append(lines, strings.TrimRight(line, "\n"))
			}
		}
		return strings.Join(lines, "\n")
	}
	before := list()
	pgrp, err := unix.IoctlGetInt(int(s.controller.Fd()), unix.TIOCGPGRP)
	unread, uerr := unix.IoctlGetInt(int(s.controller.Fd()), unix.TIOCOUTQ)
	_ = unix.Kill(s.tool, unix.SIGQUIT)
	time.Sleep(time.Second)
	return fmt.Sprintf("%s\nforeground group %d (%v), unread output %d (%v)\nafter SIGQUIT the terminal shows:\n%s", before, pgrp, err, unread, uerr, s.shown())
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

// sleeping waits until n processes of pid's group run sleep. A child the shell
// has forked still has the shell's signal handlers until it runs sleep, and a
// SIGTERM they take then is lost: only SIGKILL, after killGrace, ends it.
func sleeping(t *testing.T, pid, n int) {
	t.Helper()
	pgid, err := unix.Getpgid(pid)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		// pgrep exits with 1 while it finds none.
		out, _ := exec.Command("/usr/bin/pgrep", "-g", strconv.Itoa(pgid), "-x", "sleep").Output()
		if len(strings.Fields(string(out))) >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d processes of the group %d run sleep after 10 seconds; want %d", len(strings.Fields(string(out))), pgid, n)
		}
	}
}

// A timeout, Ctrl-C or Ctrl-Z ends every process the command started, also
// one that ignores Ctrl-C, as a shell's background job does; so does the
// command's own end, without waiting for what it left behind. Ctrl-C reads as
// interrupted whatever the command does with it: dies of it, ignores it, or
// catches it and exits 0. Ctrl-Z reads as interrupted too, at once. A group
// that stops itself, lead included, is ended at once. A command that ended
// before its deadline didn't time out, however long what it left behind
// takes to end. The terminal's settings that the command changed are put
// back.
func TestRunEndsEveryProcess(t *testing.T) {
	t.Parallel()
	const job = `sleep 300 & echo "pid: $!."; `
	for _, c := range []struct {
		name, script string
		timeout      time.Duration
		key          string // typed once the command runs
		want         string
		env          []string
	}{
		{"left behind", job + `exit 0`, time.Minute, "", "<nil>", nil},
		{"left behind, ending past the deadline", `trap '' TERM; ` + job + `exit 0`, 2 * time.Second, "", "<nil>", nil},
		{"Ctrl-C", job + `sleep 301`, time.Minute, "\x03", errInterrupted.Error(), nil},
		{"Ctrl-C ignored", `trap '' INT; ` + job + `sleep 301`, time.Minute, "\x03", errInterrupted.Error(), nil},
		{"Ctrl-C caught", `trap 'exit 0' INT; ` + job + `sleep 301`, time.Minute, "\x03", errInterrupted.Error(), nil},
		{"Ctrl-C caught, exits at once", `exec perl -e '$SIG{INT} = sub { exit 0 }; $| = 1; print "pid: $$.\n"; sleep 300'`, time.Minute, "\x03", errInterrupted.Error(), nil},
		{"Ctrl-Z", job + `sleep 301`, time.Minute, "\x1a", errInterrupted.Error(), nil},
		// lead reports the Ctrl-C only after the timeout has begun to end
		// the group.
		{"Ctrl-C at the timeout", job + `sleep 301`, 2 * time.Second, "\x03", errInterrupted.Error(), []string{relayDelay + "=3s"}},
		{"group stopped", job + `kill -STOP 0; sleep 301`, time.Minute, "", "the processes of /bin/sh were stopped", nil},
		{"timeout", job + `sleep 301`, 2 * time.Second, "", "timed out after 2s", nil},
		{"timeout after changing settings", `stty -echo -icanon; ` + job + `sleep 301`, 2 * time.Second, "", "timed out after 2s", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := underTerminal(t, c.script, c.timeout, c.env...)
			pid, err := strconv.Atoi(s.until(t, regexp.MustCompile(`pid: (\d+)\.`))[1])
			if err != nil {
				t.Fatal(err)
			}
			if c.key != "" && strings.Contains(c.script, "sleep 301") {
				sleeping(t, pid, 2)
			}
			start := time.Now()
			if c.key != "" {
				s.typ(t, c.key)
			}
			s.ended(t, c.want)
			if c.timeout == time.Minute && time.Since(start) > killGrace-time.Second {
				t.Errorf("run ended %s after the command ran; want it to end at once", time.Since(start))
			}
			for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if err := unix.Kill(pid, 0); errors.Is(err, unix.ESRCH) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the command's process %d still runs 15 seconds after run ended", pid)
				}
			}
		})
	}
}

// Ctrl-C reads as interrupted when lead has just started, before it watches
// for Ctrl-C, and when the command can't start once lead has taken the
// terminal: until lead watches, Ctrl-C reaches the tool, and lead reports
// what it got before it gives the terminal back.
func TestRunInterruptedAtTheHandoff(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	for _, c := range []struct {
		name, shows string
		resume      string // typed after Ctrl-C, for a lead that waits for a line
		env         []string
	}{
		// Nothing is typed after Ctrl-C here: it ends the tool, and its
		// terminal may be gone.
		{"lead starting", `lead starting\.`, "", []string{leadDelay + "=30s"}},
		{"command can't start", `terminal taken\.`, "go\r", []string{leadPause + "=1", terminalCommand + "=" + missing}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := underTerminal(t, "exit 0", time.Minute, c.env...)
			s.until(t, regexp.MustCompile(c.shows))
			s.typ(t, "\x03")
			if c.resume != "" {
				s.typ(t, c.resume)
			}
			s.ended(t, errInterrupted.Error())
		})
	}
}

// Ctrl-C while run ends what the command left behind, after the command
// exited 0, reads as interrupted: the tool has the terminal back by then.
func TestRunInterruptedWhileTheGroupEnds(t *testing.T) {
	t.Parallel()
	// The leftover sleep ignores SIGTERM, so ending it takes the grace
	// period.
	s := underTerminal(t, `trap '' TERM; sleep 300 & echo "pid: $!."; exit 0`, time.Minute)
	s.until(t, regexp.MustCompile(`pid: \d+\.`))
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if pgrp, err := unix.IoctlGetInt(int(s.controller.Fd()), unix.TIOCGPGRP); err == nil && pgrp == s.tool {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the tool hasn't the terminal back 5 seconds after the command exited; it shows:\n%s", s.shown())
		}
	}
	s.typ(t, "\x03")
	s.ended(t, errInterrupted.Error())
}

// A command whose leader exited before its deadline didn't time out, also
// when the tool learns of it after the deadline.
func TestRunTimesOutOnlyWhenTheLeaderStillRuns(t *testing.T) {
	t.Parallel()
	s := underTerminal(t, "exit 0", time.Second, leaderSeenLate+"=2s")
	s.ended(t, "<nil>")
}

// A lead that asks for the terminal after run has begun to end its group,
// at the timeout or on Ctrl-C, doesn't get it: the tool keeps the terminal
// while the group ends.
func TestRunKeepsTheTerminalWhileTheGroupEnds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, key string
		timeout   time.Duration
		want      string
	}{
		{"Ctrl-C", "\x03", time.Minute, errInterrupted.Error()},
		{"timeout", "", time.Second, "timed out after 1s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := underTerminal(t, "sleep 300", c.timeout, leadDelay+"=2s", leadOutlivesTerm+"=1")
			s.until(t, regexp.MustCompile(`lead starting\.`))
			if c.key != "" {
				s.typ(t, c.key)
			}
			s.until(t, regexp.MustCompile(`lead ready\.`))
			// Until run has ended, or for a second.
			for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				pgrp, err := unix.IoctlGetInt(int(s.controller.Fd()), unix.TIOCGPGRP)
				if strings.Contains(s.shown(), "\nrun: ") {
					break
				}
				if err == nil && pgrp != s.tool {
					t.Fatalf("group %d, not the tool's, has the terminal while the group ends; it shows:\n%s", pgrp, s.shown())
				}
			}
			s.ended(t, c.want)
		})
	}
}

// A Ctrl-C that reaches the tool before run reads its result reads as
// interrupted, also while the tool's ctx hasn't seen it yet, and the command
// exited 0.
func TestRunReadsCtrlCTheContextHasNotSeen(t *testing.T) {
	t.Parallel()
	// The command ends once the signal has reached the tool: kill returns
	// before that.
	s := underTerminal(t, `kill -INT "$`+toolPID+`"; until [ -e `+interruptSeen+` ]; do sleep 0.02; done; exit 0`, time.Minute, parentLate+"=30s")
	s.ended(t, errInterrupted.Error())
}

// Once run is cancelled, lead starts no command, also when lead asks for the
// terminal before the tool's ctx has seen Ctrl-C, or has been given the
// terminal before the timeout.
func TestRunStartsNoCommandOnceCancelled(t *testing.T) {
	t.Parallel()
	const script = `echo "command started."; sleep 300`
	for _, c := range []struct {
		name, key string
		timeout   time.Duration
		env       []string
		want      string
	}{
		// Ctrl-C reaches the tool while lead starts: lead asks for the
		// terminal before the tool's ctx has ended.
		{"Ctrl-C before the grant", "\x03", time.Minute, []string{leadDelay + "=2s", parentLate + "=30s"}, errInterrupted.Error()},
		// The timeout comes while lead, given the terminal, has yet to start
		// the command.
		{"timeout after the grant", "", time.Second, []string{leadHold + "=2s"}, "timed out after 1s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := underTerminal(t, script, c.timeout, c.env...)
			if c.key != "" {
				s.until(t, regexp.MustCompile(`lead starting\.`))
				s.typ(t, c.key)
			}
			s.ended(t, c.want)
			if strings.Contains(s.shown(), "command started.") {
				t.Errorf("the command started once run was cancelled; the terminal shows:\n%s", s.shown())
			}
		})
	}
}

// A command that can't start once lead has the terminal shows why and ends
// at once, also on a terminal whose tostop setting stops a process that
// writes to it from the background.
func TestRunShowsWhyTheCommandCannotStart(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	s := underTerminal(t, "exit 0", time.Minute, toStop+"=1", terminalCommand+"="+missing)
	start := time.Now()
	s.ended(t, "exit status 127")
	if !strings.Contains(s.shown(), "release: fork/exec "+missing) {
		t.Errorf("the terminal doesn't show why %s can't start:\n%s", missing, s.shown())
	}
	if time.Since(start) > killGrace-time.Second {
		t.Errorf("run ended %s after it began; want it to end at once", time.Since(start))
	}
}

// A Ctrl-C that lead got while the command failed to start reads as
// interrupted, also when the timeout takes the terminal back before lead says
// why the command can't start, on a terminal with tostop, and when lead can't
// say it because nothing reads the tool's output: its reader has closed, or
// is stalled and the pipe is full.
func TestRunReportsCtrlCWhenTheCommandCannotStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		timeout time.Duration
		env     []string
	}{
		// The timeout has taken the terminal back when lead says why.
		{"after the timeout, with tostop", 2 * time.Second, []string{toStop + "=1"}},
		// lead's output is a pipe whose reader is closed.
		{"output to a closed pipe", time.Minute, []string{outputPipe + "=closed"}},
		// A Ctrl-C must not wait for the deadline: 10 s leaves the pause
		// room, and without the report run would time out.
		{"output to a full pipe", 10 * time.Second, []string{outputPipe + "=full"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			missing := filepath.Join(t.TempDir(), "missing")
			s := underTerminal(t, "exit 0", c.timeout, append(c.env, terminalCommand+"="+missing, launchPause+"=3s")...)
			s.until(t, regexp.MustCompile(`launch failed\.`))
			s.typ(t, "\x03")
			s.ended(t, errInterrupted.Error())
		})
	}
}

// A command that run starts after an earlier one gets SIGTTOU's default
// action, as a shell's job does: run's changes to the terminal don't leave it
// ignored. The command is exec'd, as /bin/sh does for a check of one command;
// a command that sh forks gets the default from sh anyway.
func TestRunKeepsSIGTTOUForLaterCommands(t *testing.T) {
	t.Parallel()
	s := underTerminal(t, `exec perl -e 'print "SIGTTOU: ", ($SIG{TTOU} || "default"), ".\n"'`, time.Minute, terminalFirst+"=true")
	s.ended(t, "<nil>")
	if !strings.Contains(s.shown(), "first run: <nil>") {
		t.Errorf("the first command didn't run to its end; the terminal shows:\n%s", s.shown())
	}
	if got := s.until(t, regexp.MustCompile(`SIGTTOU: (\w+)\.`))[1]; got != "default" {
		t.Errorf("the second command's SIGTTOU is %s, want default; the terminal shows:\n%s", got, s.shown())
	}
}
