package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/agentcli"
)

// prodcaptain install-cli prints one line per CLI. With a working copy of the
// pinned version in place it downloads nothing, and --prune then deletes a
// version folder nothing names.
func TestInstallCLI(t *testing.T) {
	t.Parallel()
	userHome := t.TempDir()
	home := filepath.Join(userHome, ".prodcaptain")
	vars := map[string]string{"HOME": userHome, "PATH": "/usr/bin:/bin"}
	dir := agentcli.VersionDir(home, "claude", agentcli.PinnedClaudeVersion)
	old := agentcli.VersionDir(home, "claude", "2.1.100")
	writeFiles(t, dir, map[string]string{"claude": "#!/bin/sh\necho '" + agentcli.PinnedClaudeVersion + " (Claude Code)'\n", agentcli.InstallFile: "{}\n"})
	writeFiles(t, old, map[string]string{"claude": "old"})
	if err := os.Chmod(filepath.Join(dir, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := invoke(t, "darwin", "arm64", vars, "", "install-cli", "claude", "--prune")
	want := "claude " + agentcli.PinnedClaudeVersion + ": already installed at " + filepath.Join(dir, "claude") + "\npruned " + old + "\n"
	if code != 0 || stdout != want {
		t.Errorf("install-cli claude --prune: exit %d, %q, %q; want %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(old); err == nil {
		t.Errorf("%s is still there", old)
	}
	if code, _, stderr := invoke(t, "darwin", "arm64", vars, "", "install-cli", "gh"); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
		t.Errorf("install-cli gh: exit %d, %q; want %s: it never installs gh", code, stderr, KindInvalidInput)
	}
}
