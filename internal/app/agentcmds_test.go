package app

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/engine/control"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/runlock"
)

// commandEnv makes the test binary act as prodcaptain, for the command that
// needs a process and a pipe of its own.
const commandEnv = "PRODCAPTAIN_TEST_AS_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(commandEnv) != "" {
		os.Exit(Main(os.Args[1:], os.Stdout, os.Stderr))
	}
	if os.Getenv(fakeCLIEnv) != "" {
		os.Exit(fakeCLI(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// An agent ends its step with `step complete`, and its CLI's hook reports the
// saved turn, through the control socket of a real run (E10).
func TestAgentCommandsReachTheRun(t *testing.T) {
	t.Parallel()
	runDir := t.TempDir()
	// TMPDIR, as in the check sandbox, which reaches sockets only there; /tmp
	// when TMPDIR is too long for a socket's path, as macOS's own is.
	parent := os.TempDir()
	if len(parent) > 32 {
		parent = "/tmp"
	}
	tempDir, err := os.MkdirTemp(parent, "bfa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })
	if pid, err := runlock.Acquire(runDir); err != nil || pid != 0 {
		t.Fatalf("acquire run lock: PID %d, %v", pid, err)
	}
	t.Cleanup(func() { runlock.Delete(runDir) })
	proof, err := runlock.ProveHeld(runDir)
	if err != nil {
		t.Fatal(err)
	}
	server, err := control.NewControlServer(&control.ControlConfig{RunID: "run", RunDir: runDir, TempDir: tempDir, LockProof: proof})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	attempt := server.ActivateWithCheckpoint("design", nil)
	vars := attempt.EnvironmentMap()

	code, stdout, stderr := invoke(t, "darwin", "arm64", vars, "", "step", "complete", "--json")
	var result struct{ Receipt string }
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &result) != nil || result.Receipt == "" {
		t.Fatalf("step complete: exit %d, %s%s; want a receipt", code, stdout, stderr)
	}
	if got := <-server.Completions(); got.AttemptID != attempt.ID {
		t.Fatalf("completion = %+v, want attempt %s", got, attempt.ID)
	}
	// Codex adds its notification as an argument.
	if code, stdout, stderr := invoke(t, "darwin", "arm64", vars, "", "internal", "turn-committed", `{"type":"agent-turn-complete"}`); code != 0 || stdout != "" {
		t.Fatalf("turn-committed: exit %d, %q, %q; want success and no output", code, stdout, stderr)
	}
	if got := <-server.CommittedTurns(); got.AttemptID != attempt.ID {
		t.Fatalf("committed turn = %+v, want attempt %s", got, attempt.ID)
	}

	code, stdout, _ = invoke(t, "darwin", "arm64", nil, "", "step", "complete", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindControlError {
		t.Fatalf("outside a step: exit %d, %s; want %s", code, stdout, KindControlError)
	}
}

// The watchdog ends the interactive child's process group when its parent
// dies, which closes the pipe it holds as descriptor 3.
func TestWatchdogEndsTheChildWhenItsParentDies(t *testing.T) {
	t.Parallel()
	child := exec.Command("sleep", "600")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	identity, err := interactive.ReadProcessIdentity(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(child.Process.Pid)
	var output strings.Builder
	watchdog := exec.Command(self, "internal", "watchdog", "--pid", pid, "--pgid", pid, "--start-time", identity, "--grace", "5s")
	watchdog.Env = append(os.Environ(), commandEnv+"=1")
	watchdog.ExtraFiles = []*os.File{reader}
	watchdog.Stdout, watchdog.Stderr = io.Discard, &output
	if err := watchdog.Start(); err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := watchdog.Wait(); err != nil {
		t.Fatalf("watchdog: %v, %s", err, output.String())
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the child still runs after the watchdog ended")
	}
}
