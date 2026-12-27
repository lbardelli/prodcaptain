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

// lead runs args, the command that run runs, as the leader of its process
// group, and exits as the command did. Ctrl-C reaches the whole group, lead
// too, whatever the command does with SIGINT: lead writes one byte on
// descriptor 3 for each SIGINT it gets, so the tool learns of it.
//
// lead watches for SIGINT before its group can get one from the terminal:
// with leadForeground, it takes the terminal itself, and only then. Until
// then the tool's group has the terminal, and the tool gets Ctrl-C. A SIGINT
// that reaches lead once it no longer watches ends lead by that signal, which
// the tool reads as Ctrl-C too; a command that SIGINT ended makes lead exit
// with 130 instead.
func lead(args []string) int {
	// Only lead holds the reports' pipe: the tool reads it until lead ends,
	// even when the command leaves processes behind.
	syscall.CloseOnExec(3)
	reports := os.NewFile(3, "interrupts")
	ints := make(chan os.Signal, 8)
	signal.Notify(ints, os.Interrupt)
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "release: lead what?")
		return 2
	}
	if os.Getenv(leaderEnv) == leadForeground {
		if err := takeTerminal(0); err != nil {
			fmt.Fprintln(os.Stderr, "release: taking the terminal:", err)
			return 125
		}
	}
	cmd := exec.Command(args[0], args[1:]...) // #nosec G204 -- the command run gave the leader.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, leaderEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		return 127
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
			// Stop returns once every SIGINT lead got is in ints, so one
			// that came with the command's end is reported too.
			signal.Stop(ints)
			for len(ints) > 0 {
				<-ints
				_, _ = reports.Write([]byte{'i'})
			}
			return exitAs(cmd.ProcessState)
		}
	}
}

// takeTerminal makes lead's group the foreground of the terminal fd. lead is
// in the background until then, where the change would stop it with SIGTTOU;
// the command it starts after gets SIGTTOU's default back.
func takeTerminal(fd int) error {
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)
	return unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, unix.Getpgrp())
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
