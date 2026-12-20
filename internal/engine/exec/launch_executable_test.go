package exec

import (
	"strings"
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
)

// In a run, an agent launch runs the CLI the run's pins recorded, whatever
// PATH or ProdCaptain's folder hold now, and a CLI they don't record is refused
// (ADR-015). Outside a run, a CLI runs as agentcli.Executable finds it.
func TestLaunchExecutableIsTheRecordedCLI(t *testing.T) {
	t.Setenv("PRODCAPTAIN_CODEX", "")
	t.Setenv("PRODCAPTAIN_HOME", t.TempDir())
	run := &model.ExecutionContext{ProfileStore: &config.Config{Executables: map[string]string{"claude": "/pinned/claude"}}}
	if got, err := launchExecutable(run, "claude"); err != nil || got != "/pinned/claude" {
		t.Errorf("claude launches %s, %v; want the recorded /pinned/claude", got, err)
	}
	if got, err := launchExecutable(run, "codex"); err == nil || !strings.Contains(err.Error(), "prodcaptain install-cli codex") {
		t.Errorf("codex launches %s, %v; want refused, naming install-cli", got, err)
	}
	for _, ctx := range []*model.ExecutionContext{{}, {ProfileStore: &config.Config{}}} {
		if got, err := launchExecutable(ctx, "codex"); err != nil || got != "codex" {
			t.Errorf("outside a run codex launches %s, %v; want codex from PATH", got, err)
		}
	}
}
