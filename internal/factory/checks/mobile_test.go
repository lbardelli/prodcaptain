package checks

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/steps"
)

// A check's own sandbox may refuse to open a port, and the ssh stub opens
// none: a forward takes the Mac's port 61234, and is ready at once.
func init() {
	lima.UseForwardPorts(func() (int, error) { return 61234, nil }, func(string) bool { return true })
}

// mobileProfile is the demo profile with a Lima runtime, a backend service
// task in it that listens on 54321, and the mobile check ios-smoke, whose
// setup is that service: its command saves its environment. It allows the
// runtime and the iOS Simulator.
func (f fixture) mobileProfile(t *testing.T) {
	t.Helper()
	w, _ := json.Marshal(f.in.ProjectRoot)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "inception",
  "context": {"docs": []}, "runtime": {"kind": "lima"}, "permissions": {"uses": ["runtime"], "evidence": {"ios": ["simulator"]}},
  "devices": {"ios": {"device_type": "com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation", "runtime": "com.apple.CoreSimulator.SimRuntime.iOS-27-3"}},
  "tasks": [{"id": "backend", "command": "echo backend", "timeout_s": 60, "runtime": true, "service": true, "ports": [54321]}],
  "checks": [{"id": "ios-smoke", "command": "mkdir -p .artifacts && env > .artifacts/env.txt", "required": true, "timeout_s": 60, "devices": ["ios"], "setup": ["backend"]}]}`)
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".gitignore"), ".artifacts/\n.prodcaptain/\n")
}

// withSSH makes the fixture's runner forward with a recording ssh stub,
// which runs until it is stopped, and returns the file of its calls.
func (f *fixture) withSSH(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	path := filepath.Join(dir, "ssh")
	writeFile(t, path, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+calls+"'\nexec sleep 60\n")
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	base := f.r.Getenv
	f.r.Getenv = func(k string) string {
		if k == lima.EnvSSH {
			return path
		}
		return base(k)
	}
	return calls
}

// checkEnv is the environment the mobile check saved, as a map.
func (f fixture) checkEnv(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.in.ProjectRoot, ".artifacts", "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			env[k] = v
		}
	}
	return env
}

// ADR-025, architecture (Reaching the run's services): a mobile check runs
// with a grant of its own on the run's check service, which ends with the
// check, and reaches each port of the services the run started in its VM on
// a port of the Mac's 127.0.0.1, which its environment gives, for the rest
// of the run. Certification with no check service is blocked with the next
// action, and never a pass. The run's cleanup stops the forward.
func TestMobileCheckGrantAndServicePorts(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.mobileProfile(t)
	f.withLimactl(t)
	sshCalls := f.withSSH(t)
	f.r.Exe = stub(t, passthrough)
	ctx := context.Background()

	res, err := f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "check service") || res.Outcome.Next == "" {
		t.Fatalf("certification with no check service: %+v, %v; want it blocked, with the next action", res.Outcome, err)
	}

	// This test is about the grant, not the park: the pending delivery the
	// block left (its own test follows it) is put back as it was.
	restoreIgnore := func() {
		writeFile(t, filepath.Join(f.in.ProjectRoot, ".gitignore"), ".artifacts/\n.prodcaptain/\n")
		if err := os.RemoveAll(filepath.Join(f.in.RunDir, pendingDir)); err != nil {
			t.Fatal(err)
		}
	}
	restoreIgnore()
	s := f.startService(t)
	// The agent starts the service, then runs the mobile check.
	access, err := s.Access(ctx, "implement", "claude")
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(access.Env)
	if reply, err := Ask(ctx, env, KindTask, "backend", nil, io.Discard); err != nil || reply.Status != StatusPass {
		t.Fatalf("the backend task: %+v, %v", reply, err)
	}
	if reply, err := Ask(ctx, env, KindCheck, "ios-smoke", nil, io.Discard); err != nil || reply.Status != StatusPass {
		t.Fatalf("the agent's mobile check: %+v, %v", reply, err)
	}
	if got := f.checkEnv(t)[EnvServicePort+"54321"]; got != "61234" {
		t.Errorf("the agent's mobile check got %s54321=%q; want the Mac's port 61234", EnvServicePort, got)
	}
	access.End()

	res, err = f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
		t.Fatalf("certification with the check service: %+v, %v; want the mobile check passed", res, err)
	}
	got := f.checkEnv(t)
	if got[model.EnvCheckSocket] != s.socket || !strings.HasPrefix(got[model.EnvCheckStep], "check:ios-smoke:") || got[model.EnvCheckToken] == "" || got[EnvExecutable] == "" {
		t.Errorf("the certified check's environment %v; want the service's socket, a grant of its own and %s", got, EnvExecutable)
	}
	if got[EnvServicePort+"54321"] != "61234" {
		t.Errorf("the certified check got %s54321=%q; want the same Mac port 61234", EnvServicePort, got[EnvServicePort+"54321"])
	}
	s.mu.Lock()
	open := len(s.checks)
	s.mu.Unlock()
	if open != 0 {
		t.Errorf("%d check grants are still open after the check ended", open)
	}
	if _, err := Ask(ctx, envOf([]string{model.EnvCheckSocket + "=" + got[model.EnvCheckSocket], model.EnvCheckRun + "=" + got[model.EnvCheckRun],
		model.EnvCheckStep + "=" + got[model.EnvCheckStep], model.EnvCheckToken + "=" + got[model.EnvCheckToken]}), KindDevice, "ios", []string{"info"}, io.Discard); err == nil {
		t.Error("the certified check's grant still runs a device operation after the check ended")
	}

	data, err := os.ReadFile(sshCalls)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "-L 127.0.0.1:61234:127.0.0.1:54321 lima-prodcaptain-demo") ||
		!strings.Contains(lines[0], "-F "+filepath.Join(f.home, "lima", "prodcaptain-demo", "ssh.config")) {
		t.Fatalf("ssh calls %q; want one forward of 54321 to 61234 through the VM's ssh.config, reused by the next check", lines)
	}
	rec, _, err := lima.ReadRecord(f.in.RunDir)
	if err != nil || len(rec.Forwards) != 1 || rec.Forwards[0].PID == 0 || rec.Forwards[0].MacPort != 61234 {
		t.Fatalf("runtime.json forwards %+v, %v; want the forward recorded with its ssh", rec.Forwards, err)
	}
	pid := rec.Forwards[0].PID

	if err := lima.Cleanup(ctx, f.in.RunDir, io.Discard); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the forward's ssh %d still runs after the run's cleanup", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// An optional mobile check whose run has no check service is recorded as not
// run, with its reason, and holds nothing: the step succeeds, no required check
// failed, and the record is never a pass (#332).
func TestOptionalCheckThatCannotRunIsNotRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.mobileProfile(t)
	path := filepath.Join(f.home, "projects", "demo.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(data), `"required": true`, `"required": false`, 1))
	f.withLimactl(t)
	f.withSSH(t)
	f.r.Exe = stub(t, passthrough)

	res, err := f.r.Run(context.Background(), f.in)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" || res.Captures["failed_ids"] != "" {
		t.Fatalf("certification of an optional check that can't run: %+v, %v; want ok, with no failure", res, err)
	}
	found, _, err := f.r.Certify(f.in.RunDir, res.Captures["tree_sha"])
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range found {
		if x.ID != "ios-smoke" {
			continue
		}
		if !x.NotRun() || x.Passed() || !x.Optional || !strings.Contains(x.Detail, "check service") {
			t.Errorf("the optional check: %+v; want it not run, with its reason, and never passed", x)
		}
		if line := x.Line(); !strings.Contains(line, "not run (") || !strings.Contains(line, "holds nothing") {
			t.Errorf("its line %q; want it shown as not run", line)
		}
		_, recorded := LastCertified(f.in.RunDir)
		for _, r := range recorded {
			if r.ID == "ios-smoke" {
				if line := r.Line(); !strings.Contains(line, "ios-smoke: not run (") || !strings.Contains(line, "check service") {
					t.Errorf("recorded line %q; want not run with its reason", line)
				}
				return
			}
		}
		t.Errorf("ios-smoke not recorded: %+v", recorded)
		return
	}
	t.Errorf("no finding for ios-smoke in %+v", found)
}
