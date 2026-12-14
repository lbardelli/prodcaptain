package agentcli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestCodexInteractiveKeepsCodexHome guards P5: preparing an interactive Codex
// step leaves the child's CODEX_HOME as the user set it, and lists, links and
// creates nothing inside it.
func TestCodexInteractiveKeepsCodexHome(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("CODEX_HOME", codexHome)
	if err := os.WriteFile(filepath.Join(codexHome, "auth"+".json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model = \"gpt-5.6-sol\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Move the folder's mtime into the past, so a later entry change shows.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(codexHome, past, past); err != nil {
		t.Fatal(err)
	}
	before := snapshotDir(t, codexHome)

	command := &CompletionCommand{Executable: "/Applications/ProdCaptain Tools/bin/prodcaptain", Args: []string{"step", "complete"}}
	prepare := func(t *testing.T, context InvocationContext) {
		t.Helper()
		adapter := &CodexAdapter{}
		input := &BuildArgsInput{Prompt: "work", Context: context, RunID: "run-1", CompletionCommand: command}
		if _, err := BuildInvocationArgs(adapter, input); err != nil {
			t.Fatalf("BuildInvocationArgs(%s) error = %v", context, err)
		}
		env, err := SpawnEnvForInvocation(adapter, input)
		if err != nil {
			t.Fatalf("SpawnEnvForInvocation(%s) error = %v", context, err)
		}
		for _, entry := range env {
			if strings.HasPrefix(entry, "CODEX_HOME=") {
				t.Fatalf("%s spawn env sets %q; the child must keep CODEX_HOME=%s", context, entry, codexHome)
			}
		}
	}

	for _, context := range []InvocationContext{ContextInteractive, ContextAutonomousInteractive} {
		t.Run(string(context), func(t *testing.T) {
			prepare(t, context)
			if after := snapshotDir(t, codexHome); after != before {
				t.Fatalf("CODEX_HOME changed during preparation:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}

	// A folder nobody may read or enter fails any listing, link or create
	// inside it, so preparation still succeeding shows it needs none of them.
	t.Run("unreadable CODEX_HOME", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores folder permissions")
		}
		info, err := os.Stat(codexHome)
		if err != nil {
			t.Fatal(err)
		}
		mode := info.Mode().Perm()
		if err := os.Chmod(codexHome, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(codexHome, mode) })
		for _, context := range []InvocationContext{ContextInteractive, ContextAutonomousInteractive} {
			prepare(t, context)
		}
		if err := os.Chmod(codexHome, mode); err != nil {
			t.Fatal(err)
		}
		if after := snapshotDir(t, codexHome); after != before {
			t.Fatalf("CODEX_HOME changed during preparation:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
}

// snapshotDir describes a folder and its direct entries: name, type, mode,
// size and modification time, without following links.
func snapshotDir(t *testing.T, dir string) string {
	t.Helper()
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString(". " + info.Mode().String() + " " + info.ModTime().UTC().Format(time.RFC3339Nano) + "\n")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(entry.Name() + " " + info.Mode().String() + " " + info.ModTime().UTC().Format(time.RFC3339Nano) + " " + strconv.FormatInt(info.Size(), 10) + "\n")
	}
	return b.String()
}
