package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// leaderEnv, set in its environment, makes the release tool lead: see lead.
// Its value leadForeground makes lead wait for the terminal on its standard
// input before it starts the command.
const (
	leaderEnv      = "PRODCAPTAIN_RELEASE_LEADER"
	leadForeground = "foreground"
)

// tookTerminal runs once lead has the terminal, relaying before lead reports
// a signal, and launchFailed once the command couldn't start: test seams.
var (
	tookTerminal = func() {}
	relaying     = func() {}
	launchFailed = func() {}
)

// lead runs args, the command that run runs, as the leader of its process
// group, and exits as the command did. Ctrl-C and Ctrl-Z reach the whole
// group, lead too, whatever the command does with them: lead writes one byte
// on descriptor 3 for each SIGINT or SIGTSTP it gets, so the tool learns of
// it, and lead itself is never stopped.
//
// With leadForeground, lead holds the terminal only while it watches for
// both. Once it watches, it writes 'r' on descriptor 3, and the tool gives its
// group the terminal and writes a byte on descriptor 4; a tool that is ending
// the group closes descriptor 4 instead, and lead then starts nothing. lead
// gives the terminal back to the tool's group before it stops watching, also
// when the command can't start. Before and after, Ctrl-C reaches the tool. A
// SIGINT that reaches lead once it no longer watches ends lead by that
// signal, which the tool reads as Ctrl-C too; a command that SIGINT ended
// makes lead exit with 130 instead. When run ends the group with SIGTERM,
// lead first reports every signal it got, then ends by SIGTERM.
func lead(args []string) int {
	// Only lead holds the reports' pipe: the tool reads it until lead ends,
	// even when the command leaves processes behind.
	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	reports := os.NewFile(3, "interrupts")
	ints := make(chan os.Signal, 8)
	signal.Notify(ints, os.Interrupt, syscall.SIGTSTP)
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "release: lead what?")
		return 2
	}
	foreground := os.Getenv(leaderEnv) == leadForeground
	tool := 0
	if foreground {
		var err error
		if tool, err = unix.Getpgid(os.Getppid()); err != nil {
			fmt.Fprintln(os.Stderr, "release: finding the tool's group:", err)
			return 125
		}
		_, _ = reports.Write([]byte{'r'})
		if _, err := os.NewFile(4, "terminal").Read(make([]byte, 1)); err != nil {
			return 125 // the tool is ending the group
		}
		tookTerminal()
	}
	state, err := runCommand(args, ints, terms, reports)
	if err != nil && !errors.Is(err, errTerminated) {
		launchFailed()
		// Before lead gives the terminal back: a write from the background
		// of a terminal with tostop would stop lead. run may have taken it
		// back already, so SIGTTOU is ignored too, or lead would stop before
		// it reports a Ctrl-C it got. So is SIGPIPE: the tool's output may
		// be a pipe its reader has closed, and the write would end lead
		// before that report. lead starts nothing after this, so no command
		// inherits either ignored signal.
		signal.Ignore(syscall.SIGTTOU, syscall.SIGPIPE)
		// The write may wait on a full pipe that nothing reads: lead
		// reports each Ctrl-C meanwhile, and stops waiting once run ends
		// the group.
		said := make(chan struct{})
		go func() {
			fmt.Fprintln(os.Stderr, "release:", err)
			close(said)
		}()
		relayUntil(said, ints, terms, reports)
	}
	if foreground {
		_ = setForeground(0, tool)
	}
	// Stop returns once every signal lead got is in ints, so one that came
	// with the command's end is reported too.
	signal.Stop(ints)
	for len(ints) > 0 {
		<-ints
		_, _ = reports.Write([]byte{'i'})
	}
	switch {
	case errors.Is(err, errTerminated):
		signal.Reset(syscall.SIGTERM)
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(time.Second)
		return 128 + int(syscall.SIGTERM)
	case err != nil:
		return 127
	}
	return exitAs(state)
}

// errTerminated is runCommand's error when lead got SIGTERM: run is ending
// the group.
var errTerminated = errors.New("terminated")

// runCommand starts args with lead's standard streams and environment,
// leaderEnv left out, and waits for it, reporting each signal on ints, until
// lead gets SIGTERM on terms. It starts nothing once lead has got SIGTERM.
func runCommand(args []string, ints, terms chan os.Signal, reports *os.File) (*os.ProcessState, error) {
	cmd := exec.Command(args[0], args[1:]...) // #nosec G204 -- the command run gave the leader.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, leaderEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	select {
	case <-terms:
		return nil, errTerminated // run is already ending the group
	default:
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	if !relayUntil(waited, ints, terms, reports) {
		return nil, errTerminated
	}
	return cmd.ProcessState, nil
}

// relayUntil reports each Ctrl-C or Ctrl-Z lead gets on reports until done
// closes. It returns false, at once, if run ends the group first.
func relayUntil(done <-chan struct{}, ints, terms <-chan os.Signal, reports *os.File) bool {
	for {
		select {
		case <-ints:
			relaying()
			_, _ = reports.Write([]byte{'i'})
		case <-done:
			return true
		case <-terms:
			return false
		}
	}
}

// setForeground makes the group pgrp the foreground of the terminal fd. The
// caller may be in the background then, where the change would stop it with
// SIGTTOU.
func setForeground(fd, pgrp int) error {
	return withoutTTOU(func() error { return unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, pgrp) })
}

// withoutTTOU runs change, a change to a terminal, with SIGTTOU blocked on
// the thread that makes it, so the change goes through from the background
// of the terminal. SIGTTOU's disposition stays as it was, and so does what
// every process started later inherits: signal.Reset after signal.Ignore
// would leave SIGTTOU ignored, and exec keeps an ignored signal ignored.
func withoutTTOU(change func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const sigBlock, sigSetmask = 1, 3 // SIG_BLOCK and SIG_SETMASK in <sys/signal.h>
	set, old := uint32(1)<<(syscall.SIGTTOU-1), uint32(0)
	// #nosec G103 -- x/sys has no pthread_sigmask for macOS
	if _, _, errno := syscall.Syscall(syscall.SYS___PTHREAD_SIGMASK, sigBlock, uintptr(unsafe.Pointer(&set)), uintptr(unsafe.Pointer(&old))); errno != 0 {
		return fmt.Errorf("blocking SIGTTOU: %w", errno)
	}
	err := change()
	// #nosec G103 -- as above
	if _, _, errno := syscall.Syscall(syscall.SYS___PTHREAD_SIGMASK, sigSetmask, uintptr(unsafe.Pointer(&old)), 0); errno != 0 {
		err = errors.Join(err, fmt.Errorf("unblocking SIGTTOU: %w", errno))
	}
	return err
}

// exitAs ends lead as the command whose state is state ended: with its exit
// code, 130 for SIGINT, or by its signal.
func exitAs(state *os.ProcessState) int {
	ws, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return state.ExitCode()
	}
	if ws.Signal() == syscall.SIGINT {
		return 128 + int(syscall.SIGINT)
	}
	signal.Reset(ws.Signal())
	_ = syscall.Kill(os.Getpid(), ws.Signal())
	time.Sleep(time.Second) // the signal ends lead; a stopping one doesn't
	return 128 + int(ws.Signal())
}
