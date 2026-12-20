package exec

import (
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
)

// An agent launch runs the CLI the run's pins recorded, whatever PATH or
// ProdCaptain's folder hold now (ADR-015); a CLI they recorded none for runs as
// agentcli.Executable finds it.
func TestLaunchExecutableIsTheRecordedCLI(t *testing.T) {
	t.Setenv("PRODCAPTAIN_CODEX", "")
	t.Setenv("PRODCAPTAIN_HOME", t.TempDir())
	ctx := &model.ExecutionContext{ProfileStore: &config.Config{Executables: map[string]string{"claude": "/pinned/claude"}}}
	if got := launchExecutable(ctx, "claude"); got != "/pinned/claude" {
		t.Errorf("claude launches %s, want the recorded /pinned/claude", got)
	}
	if got := launchExecutable(ctx, "codex"); got != "codex" {
		t.Errorf("codex launches %s, want codex from PATH", got)
	}
	if got := launchExecutable(&model.ExecutionContext{}, "claude"); got == "/pinned/claude" {
		t.Error("a run with no profile store launched a recorded CLI")
	}
}
