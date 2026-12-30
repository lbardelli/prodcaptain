//go:build darwin || linux

package exec

import (
	"context"
	"errors"
	"os"
	stdexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestConfigureAgentCommandCreatesInvocationProcessGroup(t *testing.T) {
	command := stdexec.Command("sh", "-c", "exit 0")
	ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true})

	if command.SysProcAttr == nil || !command.SysProcAttr.Setpgid {
		t.Fatalf("agent command SysProcAttr = %#v, want invocation process group", command.SysProcAttr)
	}
	if command.Cancel == nil {
		t.Fatal("agent command cancellation was not configured")
	}
}

func TestConfigureAgentCommandCancellationKillsTermIgnoringDescendant(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	workdir := t.TempDir()
	command := stdexec.CommandContext(ctx, "sh", "-c", `trap '' TERM; sh -c 'trap "" TERM; echo $$ > child.pid; while :; do sleep 1; done' & wait`)
	command.Dir = workdir
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: 50 * time.Millisecond})
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }()

	childPID := waitForChildPID(t, filepath.Join(workdir, "child.pid"))
	cancel()
	if err := errors.Join(supervisor.AwaitExit(), supervisor.EndGroup()); err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err == nil {
		t.Fatal("canceled command returned no error")
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("term-ignoring descendant %d survived process-group cancellation: %v", childPID, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForChildPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(path)
		// The shell's redirection creates the file before echo writes the PID
		// and its newline: until the newline is there, the file isn't written.
		if err == nil && strings.HasSuffix(string(data), "\n") {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr != nil {
				t.Fatalf("parse child PID: %v", parseErr)
			}
			return pid
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for child PID")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEndGroupAgentGroupReportsSurvivingGroup(t *testing.T) {
	original := signalProcess
	defer func() { signalProcess = original }()
	signalProcess = func(int, syscall.Signal) error { return nil }
	command := &stdexec.Cmd{Process: &os.Process{Pid: 4242}}
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: 20 * time.Millisecond})

	err := supervisor.EndGroup()

	if !errors.Is(err, ErrAgentGroupSurvived) || !strings.Contains(err.Error(), "4242") {
		t.Fatalf("error = %v, want surviving process group 4242", err)
	}
}

type survivingGroupRunner struct{ mockRunner }

func (*survivingGroupRunner) RunAgent(*AgentProcessOptions) (ProcessResult, error) {
	return ProcessResult{Started: true}, errors.Join(ErrRunInterrupted, ErrAgentGroupSurvived)
}

func TestInterruptedAgentLogsSurvivingGroup(t *testing.T) {
	log := &mockLogger{}

	outcome, _, _, crashed, _ := runHeadlessAgentProcess(&survivingGroupRunner{}, nil, &AgentProcessOptions{Context: context.Background()}, log)

	if outcome != OutcomeAborted || crashed {
		t.Fatalf("outcome = %s crashed = %t, want aborted", outcome, crashed)
	}
	if got := strings.Join(log.lines, "\n"); !strings.Contains(got, ErrAgentGroupSurvived.Error()) {
		t.Fatalf("log = %q, want the surviving group", got)
	}
}

type recordedSignal struct {
	signal syscall.Signal
	at     time.Time
}

// recordSignals replaces the signal seam. The group stays alive until
// groupGone reports otherwise; only non-probe signals are recorded.
func recordSignals(t *testing.T, groupGone func() bool) func() []recordedSignal {
	t.Helper()
	original := signalProcess
	t.Cleanup(func() { signalProcess = original })
	var mu sync.Mutex
	var sent []recordedSignal
	signalProcess = func(_ int, signal syscall.Signal) error {
		if signal != 0 {
			mu.Lock()
			sent = append(sent, recordedSignal{signal: signal, at: time.Now()})
			mu.Unlock()
		}
		if groupGone() {
			return syscall.ESRCH
		}
		return nil
	}
	return func() []recordedSignal {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedSignal(nil), sent...)
	}
}

func countSignals(sent []recordedSignal, signal syscall.Signal) int {
	n := 0
	for _, s := range sent {
		if s.signal == signal {
			n++
		}
	}
	return n
}

func TestEndGroupDoesNotResendTermAfterCancellation(t *testing.T) {
	var terms atomic.Int32
	sent := recordSignals(t, func() bool { return terms.Load() > 0 })
	command := &stdexec.Cmd{Process: &os.Process{Pid: 4242}}
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: time.Hour})

	if err := command.Cancel(); err != nil {
		t.Fatal(err)
	}
	terms.Add(1)
	if err := supervisor.EndGroup(); err != nil {
		t.Fatal(err)
	}

	if got := countSignals(sent(), syscall.SIGTERM); got != 1 {
		t.Fatalf("SIGTERM sent %d times, want 1", got)
	}
}

func TestEndGroupKeepsCancellationGraceDeadline(t *testing.T) {
	sent := recordSignals(t, func() bool { return false })
	command := &stdexec.Cmd{Process: &os.Process{Pid: 4242}}
	// A fresh grace period would keep EndGroup for an hour, so the test needs
	// no tight limit, which a slow machine would miss.
	const grace = time.Hour
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: grace})

	before := time.Now()
	if err := command.Cancel(); err != nil {
		t.Fatal(err)
	}
	if d := supervisor.termDeadline; d.Before(before.Add(grace)) || d.After(time.Now().Add(grace)) {
		t.Fatalf("deadline is %s after the cancellation began, want the %s grace period", d.Sub(before), grace)
	}
	// As if all but the last moment of the grace period had passed.
	deadline := time.Now().Add(100 * time.Millisecond)
	supervisor.termDeadline = deadline
	ended := make(chan error, 1)
	go func() { ended <- supervisor.EndGroup() }()
	select {
	case err := <-ended:
		if !errors.Is(err, ErrAgentGroupSurvived) {
			t.Fatalf("error = %v, want surviving group", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("EndGroup still waits 30 seconds later, want the original grace deadline to be kept")
	}
	signals := sent()
	if got := countSignals(signals, syscall.SIGTERM); got != 1 {
		t.Fatalf("SIGTERM sent %d times, want 1", got)
	}
	for _, s := range signals {
		if s.signal == syscall.SIGKILL && s.at.Before(deadline) {
			t.Fatalf("SIGKILL sent %s before the grace deadline", deadline.Sub(s.at))
		}
	}
}

// RunAgent calls Cancel after ErrWaitDelay while the context is still live:
// the agent exited, but a descendant kept an output pipe open.
func TestEndGroupForcesGroupCanceledWithLiveContext(t *testing.T) {
	sent := recordSignals(t, func() bool { return false })
	command := &stdexec.Cmd{Process: &os.Process{Pid: 4242}}
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: 20 * time.Millisecond})

	if err := command.Cancel(); err != nil {
		t.Fatal(err)
	}
	err := supervisor.EndGroup()

	if !errors.Is(err, ErrAgentGroupSurvived) {
		t.Fatalf("error = %v, want surviving group", err)
	}
	if got := countSignals(sent(), syscall.SIGKILL); got != 1 {
		t.Fatalf("SIGKILL sent %d times, want 1", got)
	}
}

// Most steps leave nothing behind: their group is already gone, and ending it
// neither waits nor escalates.
func TestEndGroupReturnsWhenTheGroupIsAlreadyGone(t *testing.T) {
	sent := recordSignals(t, func() bool { return true })
	command := &stdexec.Cmd{Process: &os.Process{Pid: 4242}}
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: time.Hour})

	if err := supervisor.EndGroup(); err != nil {
		t.Fatal(err)
	}
	if got := countSignals(sent(), syscall.SIGKILL); got != 0 {
		t.Fatalf("SIGKILL sent %d times, want 0", got)
	}
}

// Once the direct child has ended, EndGroup alone signals its group: Wait may
// reap the child any time after that, which frees the group's ID for reuse.
func TestCancelSignalsNothingAfterTheChildEnded(t *testing.T) {
	command := stdexec.CommandContext(context.Background(), "sh", "-c", "exit 0")
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true})
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = command.Wait() }()
	if err := supervisor.AwaitExit(); err != nil {
		t.Fatal(err)
	}
	sent := recordSignals(t, func() bool { return false })

	if err := command.Cancel(); !errors.Is(err, os.ErrProcessDone) || len(sent()) != 0 {
		t.Fatalf("Cancel = %v, signals = %v; want %v and no signal", err, sent(), os.ErrProcessDone)
	}
}

// macOS reports a child that is only stopped as if it had ended.
func TestAwaitExitWaitsForAStoppedChild(t *testing.T) {
	command := stdexec.CommandContext(context.Background(), "sh", "-c", "kill -STOP $$; exit 5")
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true})
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- supervisor.AwaitExit() }()
	select {
	case err := <-ended:
		_ = command.Process.Kill()
		_ = command.Wait()
		t.Fatalf("AwaitExit returned %v for a stopped child", err)
	case <-time.After(200 * time.Millisecond):
	}
	for done := false; !done; { // until the child has stopped and continued
		if err := syscall.Kill(command.Process.Pid, syscall.SIGCONT); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-ended:
			if done = true; err != nil {
				t.Error(err)
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	var exit *stdexec.ExitError
	if err := command.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 5 {
		t.Errorf("Wait = %v, want exit status 5", err)
	}
}

func TestCancelLeavesSIGKILLToEndGroup(t *testing.T) {
	sent := recordSignals(t, func() bool { return false })
	command := &stdexec.Cmd{Process: &os.Process{Pid: 4242}}
	grace := 20 * time.Millisecond
	ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: grace})

	if err := command.Cancel(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * grace)

	// Only EndGroup may escalate: it alone knows whether the group is gone.
	if got := countSignals(sent(), syscall.SIGKILL); got != 0 {
		t.Fatalf("cancellation sent SIGKILL %d times, want 0", got)
	}
}

func TestEndGroupHonorsTerminationGrace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	workdir := t.TempDir()
	command := stdexec.CommandContext(ctx, "sh", "-c",
		`sh -c 'trap "sleep 0.2; touch child.done; exit 0" TERM; echo $$ > child.pid; while :; do sleep 0.05; done' & wait`)
	command.Dir = workdir
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: 20 * time.Second})
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }()
	waitForChildPID(t, filepath.Join(workdir, "child.pid"))

	// The agent CLI exits promptly on SIGTERM while its descendant is still
	// running its shutdown handler.
	cancel()
	defer func() { _ = command.Wait() }()
	if err := errors.Join(supervisor.AwaitExit(), supervisor.EndGroup()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "child.done")); err != nil {
		t.Fatalf("descendant was killed before its termination grace expired: %v", err)
	}
}

// A stopped group whose processes handle SIGTERM ends at SIGTERM, without
// waiting for the grace period's SIGKILL.
func TestCancelEndsAStoppedGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	command := stdexec.CommandContext(ctx, "sh", "-c", "trap 'exit 3' TERM; kill -STOP $$; exit 5")
	supervisor := ConfigureAgentCommand(command, AgentProcessSupervision{ProcessGroup: true, TerminationGrace: time.Minute})
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	pid := command.Process.Pid
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		// Not ps, which a check's sandbox denies. The shell can't exit before
		// it is continued, so this never reaps it. On macOS, Go calls a SIGSTOP
		// stop Continued; without WCONTINUED, either is a stop.
		var status syscall.WaitStatus
		if got, _ := syscall.Wait4(pid, &status, syscall.WUNTRACED|syscall.WNOHANG, nil); got == pid && (status.Stopped() || status.Continued()) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
			_ = command.Wait()
			t.Fatalf("process %d didn't stop", pid)
		}
	}
	cancel()
	start := time.Now()
	err := supervisor.AwaitExitOrKill(ctx)
	elapsed := time.Since(start)
	if err == nil {
		err = supervisor.EndGroup()
	}
	waitErr := command.Wait()
	if err != nil {
		t.Fatal(err)
	}
	var exit *stdexec.ExitError
	if elapsed > 10*time.Second || !errors.As(waitErr, &exit) || exit.ExitCode() != 3 {
		t.Errorf("the stopped group ended %s after the cancellation with %v; want it ended by its SIGTERM handler (exit status 3) at once", elapsed, waitErr)
	}
}
