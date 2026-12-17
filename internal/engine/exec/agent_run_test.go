package exec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/control"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
)

type timedOutRunner struct{ mockRunner }

func (*timedOutRunner) RunAgent(*AgentProcessOptions) (ProcessResult, error) {
	return ProcessResult{Started: true, ExitCode: -1}, fmt.Errorf("claude timed out after 30m0s: %w", context.DeadlineExceeded)
}

// An agent that ran too long fails its step, and the timeout is the reason the
// run reports (E7).
func TestAgentTimeoutIsTheFailureReason(t *testing.T) {
	ctx := makeCtx()
	step := model.Step{ID: "think", Agent: "author", Mode: model.ModeAutonomous, Prompt: "think", Session: model.SessionNew}

	outcome, _ := ExecuteAgentStep(&step, ctx, &timedOutRunner{}, &mockLogger{})

	if outcome != OutcomeFailed || ctx.LastFailure == nil || !strings.Contains(ClassifyFailure(ctx.LastFailure), "think failed: claude timed out after 30m0s") {
		t.Fatalf("outcome = %s, last failure = %+v; want the timeout", outcome, ctx.LastFailure)
	}
}

// macOS refuses a socket path of 104 bytes or more. Whatever TMPDIR, HOME and
// PRODCAPTAIN_HOME hold, an interactive step's socket stays short, and an agent's
// event reaches the run through it (E10).
func TestControlSocketStaysShortUnderLongFolders(t *testing.T) {
	// The name is sandbox.EnvInSandbox; that package imports this one.
	if os.Getenv("PRODCAPTAIN_IN_SANDBOX") != "" {
		t.Skip("skipped: the control socket is always in /tmp, where the check sandbox denies writes")
	}
	long := filepath.Join(t.TempDir(), strings.Repeat("x", 60), strings.Repeat("y", 60))
	sessionDir := filepath.Join(long, "runs", "project", "20260101-000000-a-run-with-a-long-name")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TMPDIR", "HOME", "PRODCAPTAIN_HOME"} {
		t.Setenv(name, long)
	}
	if pid, err := runlock.Acquire(sessionDir); err != nil || pid != 0 {
		t.Fatalf("acquire run lock: PID %d, %v", pid, err)
	}
	t.Cleanup(func() { runlock.Delete(sessionDir) })
	ctx := makeCtx()
	ctx.SessionDir = sessionDir

	server, err := controlServerForContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	socket := server.SocketPath()
	if len(socket) >= 104 || filepath.Dir(socket) != fmt.Sprintf("/tmp/prodcaptain-%d", os.Getuid()) {
		t.Fatalf("socket = %s (%d bytes), want it in /tmp/prodcaptain-<uid>, under 104 bytes", socket, len(socket))
	}
	attempt := server.ActivateWithCheckpoint("step", nil)
	environment := attempt.EnvironmentMap()
	if _, err := control.SendControlEventFromEnvironment(context.Background(), control.MessageCompleteStep, func(key string) string { return environment[key] }); err != nil {
		t.Fatal(err)
	}
	if got := <-server.Completions(); got.AttemptID != attempt.ID {
		t.Fatalf("completion = %+v, want attempt %s", got, attempt.ID)
	}
}
