package lima

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"prodcaptain/internal/profile"
)

// Refusal is a runtime that can't be used, with the next action that
// resolves it. A check that needs the runtime is never a pass then.
type Refusal struct {
	Reason string
	Next   string
}

func (r *Refusal) Error() string { return r.Reason + "; " + r.Next }

// NotInstalled is the refusal of a missing or old Lima. err's message ends
// with InstallFix, which is the refusal's next action, said once.
func NotInstalled(err error) *Refusal {
	return &Refusal{Reason: strings.TrimSuffix(err.Error(), "; "+InstallFix), Next: InstallFix}
}

// Session is a run's use of its project's VM in this process, the run's
// driver: the check service and certification share it, so the VM starts
// once and is probed once per start.
type Session struct {
	mu       sync.Mutex
	runDir   string
	worktree string
	vm       VM
	rt       profile.Runtime
	home     string
	ready    bool
}

var (
	sessionsMu sync.Mutex
	sessions   = map[string]*Session{}
)

// Open is the session of the run in runDir, whose worktree is worktree, on
// the VM vm, sized and networked as rt says. home is the operator's home
// folder, which the probe checks the guest can't see. The first call of a
// run in this process makes it; a later one returns it, with the VM and
// runtime given now.
func Open(runDir, worktree, home string, vm VM, rt profile.Runtime) *Session {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	s, ok := sessions[runDir]
	if !ok {
		s = &Session{runDir: runDir}
		sessions[runDir] = s
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vm.Name != vm.Name || s.vm.Home != vm.Home || s.vm.SSH != vm.SSH || s.rt != rt {
		s.ready = false
	}
	s.worktree, s.home, s.vm, s.rt = worktree, home, vm, rt
	return s
}

// forget drops the run's session: its VM is stopped, or about to be.
func forget(runDir string) {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	delete(sessions, runDir)
}

// Ensure starts the VM, when it isn't running for the run already, and
// probes it (ADR-024). A VM that doesn't exist is created, with the network
// on, as its first start installs Docker Engine and the probe's image; one
// whose network differs from the runtime's is restarted with it. A VM
// another process started is refused: the worktree claim makes this run its
// only user, so it is a crashed run's, or the operator's. runtime.json
// records the start before it is made. A failed probe stops the VM and
// refuses it.
func (s *Session) Ensure(ctx context.Context, out io.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensure(ctx, out)
}

func (s *Session) ensure(ctx context.Context, out io.Writer) error {
	if s.ready {
		if status, err := s.vm.Status(ctx); err == nil && status == StatusRunning {
			return nil
		}
		s.ready = false
	}
	if _, err := s.vm.CheckVersion(ctx); err != nil {
		return NotInstalled(err)
	}
	status, err := s.vm.Status(ctx)
	if err != nil {
		return &Refusal{Reason: err.Error(), Next: "check that limactl works: LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " list"}
	}
	rec, found, err := ReadRecord(s.runDir)
	if err != nil {
		return err
	}
	mine := found && rec.Started && rec.Instance == s.vm.Name
	record := Record{Limactl: s.vm.Limactl, LimaHome: s.vm.Home, Instance: s.vm.Name, Started: true, StartedAt: time.Now().UTC(), Services: rec.Services, Forwards: rec.Forwards}
	switch status {
	case StatusRunning:
		if !mine {
			return &Refusal{Reason: "the project's VM " + s.vm.Name + " is running, and this run didn't start it: another run of the project, or one whose driver crashed, uses it",
				Next: "stop that run with prodcaptain stop <run>, or stop the VM with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " stop " + s.vm.Name + ", then resume this run"}
		}
	case StatusAbsent:
		if err := writeRecord(s.runDir, record); err != nil {
			return err
		}
		fmt.Fprintf(out, "prodcaptain: creating the project's VM %s; the first time takes a few minutes\n", s.vm.Name)
		if err := s.vm.create(ctx, Settings(s.rt, true), out); err != nil {
			return &Refusal{Reason: "the project's VM " + s.vm.Name + " could not be created: " + err.Error(),
				Next: "read the VM's log in " + s.vm.Home + "/" + s.vm.Name + "/, remove what it left with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " delete --force " + s.vm.Name + ", then resume this run"}
		}
		if exit, err := s.vm.Shell(ctx, "docker pull --quiet "+Quote(ProbeImage)+"\n", nil, out); err != nil || exit != 0 {
			return &Refusal{Reason: fmt.Sprintf("the new VM %s could not pull the probe's image %s (exit %d): %v", s.vm.Name, ProbeImage, exit, err),
				Next: "check the Mac's internet connection, remove the VM with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " delete --force " + s.vm.Name + ", then resume this run"}
		}
		if !s.rt.Network {
			if err := s.restart(ctx, false, out); err != nil {
				return err
			}
		}
	case StatusStopped:
		if err := writeRecord(s.runDir, record); err != nil {
			return err
		}
		if err := s.vm.setNetwork(ctx, s.rt.Network, out); err != nil {
			return &Refusal{Reason: err.Error(), Next: "check the VM with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " list, then resume this run"}
		}
		if err := s.vm.start(ctx, out); err != nil {
			return &Refusal{Reason: "the project's VM " + s.vm.Name + " could not start: " + err.Error(),
				Next: "read the VM's log in " + s.vm.Home + "/" + s.vm.Name + "/; if it is broken, remove it with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " delete --force " + s.vm.Name + " so the next run creates it again, then resume this run"}
		}
	default:
		return &Refusal{Reason: "the project's VM " + s.vm.Name + " is " + status,
			Next: "remove it with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " delete --force " + s.vm.Name + " so the run creates it again, then resume this run"}
	}
	if err := s.vm.prepare(ctx, s.worktree, out); err != nil {
		return &Refusal{Reason: "the project's VM " + s.vm.Name + " can't hold the worktree's copy: " + err.Error(), Next: "check the VM, then resume this run"}
	}
	if err := s.probe(ctx, out); err != nil {
		if stopErr := s.vm.Stop(ctx, out); stopErr != nil {
			fmt.Fprintf(out, "prodcaptain: warning: %v\n", stopErr)
		}
		return err
	}
	s.ready = true
	return nil
}

// The states DoctorProbe finds a project's VM in.
const (
	ProbePassed  = "passed"
	ProbeLater   = "later"
	ProbeInUse   = "in use"
	ProbeRefused = "refused"
)

// DoctorProbe is doctor's runtime probe of a project (J1.2): a stopped VM is
// started, probed and stopped again. A VM that doesn't exist yet is created,
// and probed, by the first run that needs it (ProbeLater); a running one is
// a run's, which probed it when it started it (ProbeInUse). A failed probe is
// ProbeRefused, with the refusal.
func DoctorProbe(ctx context.Context, vm VM, rt profile.Runtime, worktree, home string, out io.Writer) (string, error) {
	if _, err := vm.CheckVersion(ctx); err != nil {
		return ProbeRefused, NotInstalled(err)
	}
	status, err := vm.Status(ctx)
	if err != nil {
		return ProbeRefused, &Refusal{Reason: err.Error(), Next: "check that limactl works: LIMA_HOME=" + vm.Home + " " + vm.Limactl + " list"}
	}
	switch status {
	case StatusAbsent:
		return ProbeLater, nil
	case StatusRunning:
		return ProbeInUse, nil
	case StatusStopped:
	default:
		return ProbeRefused, &Refusal{Reason: "the project's VM " + vm.Name + " is " + status,
			Next: "remove it with LIMA_HOME=" + vm.Home + " " + vm.Limactl + " delete --force " + vm.Name + " so the next run creates it again"}
	}
	s := &Session{worktree: worktree, home: home, vm: vm, rt: rt}
	if err := vm.setNetwork(ctx, rt.Network, out); err != nil {
		return ProbeRefused, &Refusal{Reason: err.Error(), Next: "check the VM with LIMA_HOME=" + vm.Home + " " + vm.Limactl + " list"}
	}
	if err := vm.start(ctx, out); err != nil {
		return ProbeRefused, &Refusal{Reason: "the project's VM " + vm.Name + " could not start: " + err.Error(), Next: "read the VM's log in " + vm.Home + "/" + vm.Name + "/"}
	}
	err = vm.prepare(ctx, worktree, out)
	if err == nil {
		err = s.probe(ctx, out)
	}
	if stopErr := vm.Stop(ctx, out); stopErr != nil && err == nil {
		err = &Refusal{Reason: stopErr.Error(), Next: "stop it with LIMA_HOME=" + vm.Home + " " + vm.Limactl + " stop " + vm.Name}
	}
	if err != nil {
		return ProbeRefused, err
	}
	return ProbePassed, nil
}

// restart stops the VM it created, and starts it with the network on or off.
func (s *Session) restart(ctx context.Context, network bool, out io.Writer) error {
	if err := s.vm.Stop(ctx, out); err != nil {
		return &Refusal{Reason: err.Error(), Next: "check the VM with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " list, then resume this run"}
	}
	if err := s.vm.setNetwork(ctx, network, out); err != nil {
		return &Refusal{Reason: err.Error(), Next: "check the VM with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " list, then resume this run"}
	}
	if err := s.vm.start(ctx, out); err != nil {
		return &Refusal{Reason: "the project's VM " + s.vm.Name + " could not start: " + err.Error(), Next: "read the VM's log in " + s.vm.Home + "/" + s.vm.Name + "/, then resume this run"}
	}
	return nil
}

// Run runs command in the VM's copy of the worktree, after Ensure and Sync.
func (s *Session) Run(ctx context.Context, command string, timeout time.Duration, out io.Writer) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensure(ctx, out); err != nil {
		return -1, err
	}
	return s.vm.Run(ctx, s.worktree, command, timeout, out)
}

// Clean makes the VM's copy of the worktree hold the worktree's synced files
// and nothing else, after Ensure (SyncClean): certification runs a runtime
// check, and its setup tasks, on the candidate tree alone.
func (s *Session) Clean(ctx context.Context, out io.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensure(ctx, out); err != nil {
		return err
	}
	return s.vm.SyncClean(ctx, s.worktree, out)
}

// StartService starts the service task id, after Ensure, and records it.
func (s *Session) StartService(ctx context.Context, id, command string, out io.Writer) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensure(ctx, out); err != nil {
		return -1, err
	}
	if err := recordService(s.runDir, id); err != nil {
		return -1, err
	}
	return s.vm.StartService(ctx, s.worktree, id, command, out)
}

// CopyOut copies paths from the VM's copy of the worktree into dest.
func (s *Session) CopyOut(ctx context.Context, paths []string, dest string, out io.Writer) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensure(ctx, out); err != nil {
		return nil, err
	}
	return s.vm.CopyOut(ctx, s.worktree, paths, dest)
}
