package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// leaderEnv, set in its environment, makes the release tool lead: see lead.
// Its value leadForeground makes lead take the terminal on its standard input.
const (
	leaderEnv      = "PRODCAPTAIN_RELEASE_LEADER"
	leadForeground = "foreground"
)

// tookTerminal runs once lead has taken the terminal: a test seam.
var tookTerminal = func() {}

// lead runs args, the command that run runs, as the leader of its process
// group, and exits as the command did. Ctrl-C and Ctrl-Z reach the whole
// group, lead too, whatever the command does with them: lead writes one byte
// on descriptor 3 for each SIGINT or SIGTSTP it gets, so the tool learns of
// it, and lead itself is never stopped.
//
// With leadForeground, lead holds the terminal only while it watches for
// both: it takes the terminal once it watches, and gives it back to the
// tool's group before it stops watching, also when the command can't start.
// Before and after, Ctrl-C reaches the tool. A SIGINT that reaches lead once
// it no longer watches ends lead by that signal, which the tool reads as
// Ctrl-C too; a command that SIGINT ended makes lead exit with 130 instead.
func lead(args []string) int {
	// Only lead holds the reports' pipe: the tool reads it until lead ends,
	// even when the command leaves processes behind.
	syscall.CloseOnExec(3)
	reports := os.NewFile(3, "interrupts")
	ints := make(chan os.Signal, 8)
	signal.Notify(ints, os.Interrupt, syscall.SIGTSTP)
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "release: lead what?")
		return 2
	}
	foreground := os.Getenv(leaderEnv) == leadForeground
	tool := 0
	if foreground {
		var err error
		if tool, err = unix.Getpgid(os.Getppid()); err == nil {
			err = setForeground(0, unix.Getpgrp())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "release: taking the terminal:", err)
			return 125
		}
		tookTerminal()
	}
	state, err := runCommand(args, ints, reports)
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
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		return 127
	}
	return exitAs(state)
}

// runCommand starts args with lead's standard streams and environment,
// leaderEnv left out, and waits for it, reporting each signal on ints.
func runCommand(args []string, ints chan os.Signal, reports *os.File) (*os.ProcessState, error) {
	cmd := exec.Command(args[0], args[1:]...) // #nosec G204 -- the command run gave the leader.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, leaderEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	for {
		select {
		case <-ints:
			_, _ = reports.Write([]byte{'i'})
		case <-waited:
			return cmd.ProcessState, nil
		}
	}
}

// setForeground makes the group pgrp the foreground of the terminal fd. lead
// may be in the background then, where the change would stop it with
// SIGTTOU; the command it starts after gets SIGTTOU's default back.
func setForeground(fd, pgrp int) error {
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)
	return unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, pgrp)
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
