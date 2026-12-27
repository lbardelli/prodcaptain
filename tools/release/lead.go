package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// leaderEnv, set in its environment, makes the release tool lead: see lead.
const leaderEnv = "PRODCAPTAIN_RELEASE_LEADER"

// lead runs args, the command that run runs, as the leader of its process
// group, and exits as the command did. Ctrl-C reaches the whole group, lead
// too, whatever the command does with SIGINT: lead writes one byte on
// descriptor 3 for each SIGINT it gets while the command runs, so the tool
// learns of it.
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
			// A SIGINT that came with the command's end is reported too.
			for len(ints) > 0 {
				<-ints
				_, _ = reports.Write([]byte{'i'})
			}
			return exitAs(cmd.ProcessState)
		}
	}
}

// exitAs ends lead as the command whose state is state ended: with its exit
// code, or by its signal.
func exitAs(state *os.ProcessState) int {
	ws, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return state.ExitCode()
	}
	signal.Reset(ws.Signal())
	_ = syscall.Kill(os.Getpid(), ws.Signal())
	time.Sleep(time.Second) // the signal ends lead; a stopping one doesn't
	return 128 + int(ws.Signal())
}
