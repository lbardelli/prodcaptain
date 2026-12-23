package testaudit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Check is one configured command that Time times.
type Check struct {
	ID, Command string
}

// ParseCheck reads a check given as <id>=<command>.
func ParseCheck(spec string) (Check, error) {
	id, command, ok := strings.Cut(spec, "=")
	if !ok || id == "" || command == "" {
		return Check{}, &UsageError{fmt.Sprintf("time: '%s' is not <id>=<command>", spec)}
	}
	return Check{ID: id, Command: command}, nil
}

// Time runs each check once in dir, through sh -c, timed, and writes out, a
// version 1 timing report with one scenario per check: a bounded run for a
// project without a per-test timing report. With a timeout, each check runs
// in its own process group, all of which the timeout stops; it then fails
// with exit 124. A failed check is a FAIL scenario, not an error. Each
// result is also a line on progress.
func Time(ctx context.Context, dir, out string, timeout time.Duration, checks []Check, progress io.Writer) error {
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	started := time.Now()
	var scenarios []Scenario
	for _, c := range checks {
		t0 := time.Now()
		rc := runCheck(ctx, dir, c.Command, timeout)
		ms := float64(time.Since(t0).Milliseconds())
		s := Scenario{ID: c.ID, Group: "checks", Phase: "-", Outcome: "PASS", DurationMS: &ms, Note: ""}
		note := ""
		if rc != 0 {
			s.Outcome, note = "FAIL", fmt.Sprintf("exit %d", rc)
			s.Note = note
			note = " (" + note + ")"
		}
		fmt.Fprintf(progress, "%s %s %s ms%s\n", s.Outcome, c.ID, num(ms), note)
		scenarios = append(scenarios, s)
	}
	total := float64(time.Since(started).Milliseconds())

	var commit *string
	dirty := false
	if head, err := gitOut(ctx, dir, "rev-parse", "HEAD"); err == nil && head != "" {
		commit = &head
		status, err := gitOut(ctx, dir, "status", "--porcelain")
		dirty = err == nil && status != ""
	}
	var u unix.Utsname
	sysname, machine := runtime.GOOS, runtime.GOARCH
	if unix.Uname(&u) == nil {
		sysname, machine = unix.ByteSliceToString(u.Sysname[:]), unix.ByteSliceToString(u.Machine[:])
	}
	report := Run{Version: 1, Commit: commit, Dirty: dirty, Timestamp: stamp, Groups: []string{"checks"},
		Runner:   Runner{OS: sysname, Arch: machine, Jobs: ptr(1.0), CPUs: ptr(float64(runtime.NumCPU())), CI: false},
		Complete: true, ElapsedMS: &total, Scenarios: scenarios}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	tmp := out + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("time: could not write %s: %w", out, err)
	}
	if err := os.Rename(tmp, out); err != nil {
		return fmt.Errorf("time: could not write %s: %w", out, err)
	}
	return nil
}

// runCheck runs command through sh -c in dir and returns its exit status: 124
// after a timeout, and 128 plus the signal for one a signal ended.
func runCheck(ctx context.Context, dir, command string, timeout time.Duration) int {
	cmd := exec.Command("sh", "-c", command) // #nosec G204 -- the operator's configured check, as the skill gives it.
	cmd.Dir = dir
	if timeout > 0 {
		// Without a timeout the check stays in the caller's group, so a
		// terminal's interrupt reaches it, as audit.sh time ran it.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		return 127
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case err := <-done:
		return exitStatus(err)
	case <-ctx.Done():
	case <-expired:
	}
	// The whole group when the check has one: its children too.
	target := cmd.Process.Pid
	if timeout > 0 {
		target = -target
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	select {
	case <-done:
		// The group's other processes may outlive its leader.
		_ = syscall.Kill(target, syscall.SIGKILL)
	case <-time.After(500 * time.Millisecond):
		_ = syscall.Kill(target, syscall.SIGKILL)
		<-done
	}
	return 124
}

func exitStatus(err error) int {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
}

// gitOut runs git in dir and returns its trimmed stdout.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- git with fixed arguments.
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
