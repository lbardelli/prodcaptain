//go:build darwin || linux

package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	stdexec "os/exec"
	"sync"
	"syscall"
	"time"
)

// AgentGroupSupervisor owns the termination of one invocation's process group,
// so cancellation and cleanup share a single SIGTERM and grace deadline. Its
// caller runs AwaitExit, EndGroup and the command's Wait, in that order: the
// direct child reserves the group's ID until Wait reaps it, so no signal can
// reach a group that reused the ID.
type AgentGroupSupervisor struct {
	command *stdexec.Cmd
	grace   time.Duration

	mu           sync.Mutex
	termDeadline time.Time // zero until the group has been sent SIGTERM
	exited       bool      // the direct child has ended; only EndGroup signals now
}

// ConfigureAgentCommand gives one invocation its own process group and makes
// context cancellation signal that group instead of only the direct child. The
// returned supervisor is nil when process-group supervision is off.
func ConfigureAgentCommand(command *stdexec.Cmd, supervision AgentProcessSupervision) *AgentGroupSupervisor {
	if command == nil || !supervision.ProcessGroup {
		return nil
	}
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
	supervisor := &AgentGroupSupervisor{command: command, grace: terminationGrace(supervision)}
	command.WaitDelay = supervisor.grace
	command.Cancel = supervisor.cancel
	return supervisor
}

func (s *AgentGroupSupervisor) cancel() error {
	if s.command.Process == nil {
		return os.ErrProcessDone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exited {
		return os.ErrProcessDone
	}
	err := terminate(-s.command.Process.Pid)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	if err == nil {
		s.termDeadline = time.Now().Add(s.grace)
	}
	return err
}

// signalProcess is a test seam: a group that survives SIGKILL cannot be staged.
var signalProcess = syscall.Kill

// terminate sends pid SIGTERM, then SIGCONT. A stopped process that handles
// SIGTERM, as every Go program does, runs its handler only once continued;
// without SIGCONT it would wait for SIGKILL.
func terminate(pid int) error {
	err := signalProcess(pid, syscall.SIGTERM)
	if err == nil {
		_ = signalProcess(pid, syscall.SIGCONT)
	}
	return err
}

// AwaitExit blocks until the direct child has ended, and leaves it unreaped.
// From then on a cancellation no longer signals the group: the child ended
// before it.
func (s *AgentGroupSupervisor) AwaitExit() error {
	if s == nil || s.command.Process == nil {
		return nil
	}
	if err := waitForExit(s.command.Process.Pid); err != nil {
		return err
	}
	s.mu.Lock()
	s.exited = true
	s.mu.Unlock()
	return nil
}

// AwaitExitOrKill is AwaitExit for a command made with exec.CommandContext(ctx,
// ...): when ctx ends first, exec's cancellation has sent the group SIGTERM,
// and a direct child still running after the grace period gets SIGKILL with
// its group. The child is still unreaped then, so the group's ID is still its
// own.
func (s *AgentGroupSupervisor) AwaitExitOrKill(ctx context.Context) error {
	done := make(chan error, 1)
	go func() { done <- s.AwaitExit() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	timer := time.NewTimer(s.grace)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
	}
	_ = signalProcess(-s.command.Process.Pid, syscall.SIGKILL)
	return <-done
}

// EndGroup blocks until no process of the invocation's group runs, however the
// direct child ended: it can exit, successfully too, while descendants are
// still running. EndGroup terminates the group unless cancellation already did,
// waits out the grace period that SIGTERM started, and then forces it. A group
// that outlives the bounded wait after SIGKILL is reported. Cancellation only
// sends SIGTERM: escalation lives here alone, because only this knows whether
// the group is gone. Call it after AwaitExit and before the command's Wait.
func (s *AgentGroupSupervisor) EndGroup() error {
	if s == nil || s.command.Process == nil {
		return nil
	}
	processGroupID := s.command.Process.Pid
	s.mu.Lock()
	termDeadline := s.termDeadline
	s.mu.Unlock()
	if termDeadline.IsZero() {
		if errors.Is(terminate(-processGroupID), syscall.ESRCH) {
			return nil
		}
		termDeadline = time.Now().Add(s.grace)
	}
	if groupEndedBy(processGroupID, termDeadline) {
		return nil
	}
	if errors.Is(signalProcess(-processGroupID, syscall.SIGKILL), syscall.ESRCH) {
		return nil
	}
	if groupEndedBy(processGroupID, time.Now().Add(time.Second)) {
		return nil
	}
	return fmt.Errorf("%w: process group %d", ErrAgentGroupSurvived, processGroupID)
}

func groupEndedBy(processGroupID int, deadline time.Time) bool {
	for {
		if groupEnded(processGroupID) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func terminationGrace(supervision AgentProcessSupervision) time.Duration {
	if supervision.TerminationGrace > 0 {
		return supervision.TerminationGrace
	}
	return 3 * time.Second
}
