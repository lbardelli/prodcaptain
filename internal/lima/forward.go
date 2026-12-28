package lima

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"prodcaptain/internal/engine/interactive"
)

// EnvSSH names the ssh that forwards a service's port in place of
// /usr/bin/ssh: a test's recording stub.
const EnvSSH = "PRODCAPTAIN_SSH"

// defaultSSH is macOS's ssh.
const defaultSSH = "/usr/bin/ssh"

// Forward is a port of a service task in the VM that the run forwards to the
// Mac's 127.0.0.1, for its mobile checks (architecture, Reaching the run's
// services): ssh, with the VM's own ssh.config, listens on MacPort and
// connects each connection to GuestPort on the guest's 127.0.0.1.
type Forward struct {
	// Service is the service task whose port it is.
	Service string `json:"service"`
	// GuestPort is the port the service listens on in the VM.
	GuestPort int `json:"guest_port"`
	// MacPort is the port of the Mac's 127.0.0.1 the run picked for it.
	MacPort int `json:"mac_port"`
	// PID and Identity are the ssh process that forwards it: cleanup stops
	// it only while PID still has that identity.
	PID      int    `json:"pid"`
	Identity string `json:"identity"`
}

// The Mac's side of a forward: freeMacPort picks a free port of the Mac's
// 127.0.0.1, and forwardReady reports whether something listens on addr.
var (
	freeMacPort = func() (int, error) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		port := l.Addr().(*net.TCPAddr).Port
		return port, l.Close()
	}
	forwardReady = func(addr string) bool {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	}
)

// UseForwardPorts makes a forward pick its Mac port with free and wait for
// it with ready, in this process. Only a test binary calls it, before it
// starts, where its own sandbox may refuse to open a port and the ssh is a
// stub that opens none; no input at run time can.
func UseForwardPorts(free func() (int, error), ready func(addr string) bool) {
	freeMacPort, forwardReady = free, ready
}

// forwardWait bounds how long a forward has to open its port on the Mac.
var forwardWait = 30 * time.Second

// forwarding reports whether f's ssh still runs: its PID has the identity
// the run recorded.
func forwarding(f Forward) bool {
	return f.PID > 0 && interactive.ProcessIdentityMatches(f.PID, f.Identity)
}

// stopForward stops f's ssh, while its PID is still the one the run
// started; anything else is left as it is.
func stopForward(f Forward) {
	if forwarding(f) {
		_ = syscall.Kill(-f.PID, syscall.SIGTERM)
	}
}

// Forward forwards guestPort, a port of the run's service task service, to
// a port of the Mac's 127.0.0.1 the run picks, after Ensure, and returns that
// port. A forward that still runs is reused, so the port stays the same for
// the rest of the run; one that ended, as when the VM restarted, is started
// again, on its port when it is still free. runtime.json records each
// forward, and Cleanup stops it.
func (s *Session) Forward(ctx context.Context, service string, guestPort int, out io.Writer) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensure(ctx, out); err != nil {
		return 0, err
	}
	rec, found, err := ReadRecord(s.runDir)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, fmt.Errorf("the run has no %s for the VM it uses", RecordFile)
	}
	want := 0
	if i := slices.IndexFunc(rec.Forwards, func(f Forward) bool { return f.GuestPort == guestPort }); i >= 0 {
		if forwarding(rec.Forwards[i]) {
			return rec.Forwards[i].MacPort, nil
		}
		want = rec.Forwards[i].MacPort
		rec.Forwards = slices.Delete(rec.Forwards, i, i+1)
	}
	mac := want
	if mac == 0 || forwardReady(fmt.Sprintf("127.0.0.1:%d", mac)) {
		if mac, err = freeMacPort(); err != nil {
			return 0, fmt.Errorf("pick a port on the Mac for the service %s: %w", service, err)
		}
	}
	f, err := s.startForward(ctx, service, guestPort, mac)
	if err != nil {
		return 0, err
	}
	rec.Forwards = append(rec.Forwards, f)
	if err := writeRecord(s.runDir, rec); err != nil {
		stopForward(f)
		return 0, err
	}
	fmt.Fprintf(out, "prodcaptain: the service %s's port %d in the VM is at 127.0.0.1:%d on the Mac\n", service, guestPort, mac)
	return mac, nil
}

// startForward starts the ssh that forwards guestPort to mac, and waits for
// it to listen.
func (s *Session) startForward(ctx context.Context, service string, guestPort, mac int) (Forward, error) {
	ssh := s.vm.SSH
	if ssh == "" {
		ssh = defaultSSH
	}
	logPath := filepath.Join(s.runDir, fmt.Sprintf("forward-%d.log", guestPort))
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return Forward{}, err
	}
	cmd := exec.Command(ssh, "-F", filepath.Join(s.vm.Home, s.vm.Name, "ssh.config"), // #nosec G204 -- ssh, with the VM's own ssh.config
		"-N", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=15",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", mac, guestPort), "lima-"+s.vm.Name)
	cmd.Env = slices.Clone(s.vm.Env)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return Forward{}, fmt.Errorf("forward the service %s's port %d: %w", service, guestPort, err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = logFile.Close()
		close(exited)
	}()
	f := Forward{Service: service, GuestPort: guestPort, MacPort: mac, PID: cmd.Process.Pid}
	refuse := func(why string) (Forward, error) {
		_ = syscall.Kill(-f.PID, syscall.SIGTERM)
		log, _ := os.ReadFile(logPath) // #nosec G304 -- the run's own folder
		return Forward{}, &Refusal{Reason: fmt.Sprintf("the service %s's port %d in the VM could not be forwarded to the Mac: %s: %s", service, guestPort, why, lastLine(string(log))),
			Next: "read " + logPath + "; check that the service listens on port " + fmt.Sprint(guestPort) + " in the VM, then resume this run"}
	}
	if f.Identity, err = interactive.ReadProcessIdentity(f.PID); err != nil {
		return refuse("its ssh ended as it started")
	}
	deadline := time.Now().Add(forwardWait)
	for !forwardReady(fmt.Sprintf("127.0.0.1:%d", mac)) {
		select {
		case <-exited:
			return refuse("its ssh ended")
		case <-ctx.Done():
			return refuse(ctx.Err().Error())
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return refuse("ssh did not listen within " + forwardWait.String())
		}
	}
	return f, nil
}

// stopForwards stops the forwards rec records, and reports each to out.
func stopForwards(rec Record, out io.Writer) {
	for _, f := range rec.Forwards {
		if forwarding(f) {
			stopForward(f)
			fmt.Fprintf(out, "prodcaptain: stopped forwarding the service %s's port %d to 127.0.0.1:%d\n", f.Service, f.GuestPort, f.MacPort)
		}
	}
}
