package app

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"prodcaptain/internal/agentcli"
)

// statuslineRecord runs `prodcaptain internal statusline-record --report <path>
// [--delegate <command>]`, which Claude's status line runs during an
// interactive step (change E13, ported from AR's statusline_cmd.go). It
// records the payload Claude gives on stdin in the step's usage report, then
// runs the operator's own status-line command, if there was one, on the same
// payload: its output is the status line, and its exit status the command's.
// It prints nothing else, as Claude shows its stdout.
func (a *app) statuslineRecord(args []string) (any, error) {
	flags := flag.NewFlagSet("internal statusline-record", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	report := flags.String("report", "", "")
	delegate := flags.String("delegate", "", "")
	if err := flags.Parse(args); err != nil || *report == "" || flags.NArg() != 0 {
		return nil, errf(KindInvalidInput, "usage: prodcaptain internal statusline-record --report <path> [--delegate <command>]")
	}
	var stdin io.Reader = os.Stdin
	if a.env.stdin != nil {
		stdin = a.env.stdin
	}
	payload, err := io.ReadAll(stdin)
	if err != nil {
		return nil, errf(KindInvalidInput, "internal statusline-record: read the payload: %v", err)
	}
	agentcli.RecordClaudeStatusLine(*report, payload, time.Now())
	if *delegate == "" {
		return map[string]string{}, nil
	}
	if code := runStatusLineDelegate(*delegate, payload, a.out, a.errOut); code != 0 {
		return nil, &Error{Kind: KindControlError, Message: "the status-line command failed", exit: code}
	}
	return map[string]string{}, nil
}

// runStatusLineDelegate runs the operator's status-line command, as Claude
// would have, in a process group of its own, and returns its exit code. A
// SIGTERM or SIGINT ends the whole group, so no part of it outlives Claude's
// status line; the code is then 143 or 130.
func runStatusLineDelegate(command string, payload []byte, stdout, stderr io.Writer) int {
	cmd := exec.Command("sh", "-c", command) // #nosec G204 -- the operator's own configured status-line command
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case sig := <-signals:
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done // killed above, so its error is expected
		if sig == syscall.SIGINT {
			return 130
		}
		return 143
	case err := <-done:
		var exit *exec.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exit):
			return exit.ExitCode()
		}
		return 1
	}
}
