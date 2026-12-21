package agentcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnedClaudePath(t *testing.T) {
	t.Run("root owned", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root owns the root directory")
		}
		owned, err := ownedClaudePath("/")
		if err != nil || owned {
			t.Fatalf("ownedClaudePath(/) = %v, %v; want false, nil", owned, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		owned, err := ownedClaudePath(filepath.Join(t.TempDir(), "missing"))
		if err != nil || !owned {
			t.Fatalf("missing path ownership = %v, %v; want true, nil", owned, err)
		}
	})
	t.Run("current user file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		owned, err := ownedClaudePath(path)
		if err != nil || !owned {
			t.Fatalf("file ownership = %v, %v; want true, nil", owned, err)
		}
	})
}

func TestClaudeSettingsRootNotOwned(t *testing.T) {
	root := t.TempDir()
	var err error
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	work := filepath.Join(root, "sub")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	original := ownedClaudePathFn
	t.Cleanup(func() { ownedClaudePathFn = original })
	ownedClaudePathFn = func(path string) (bool, error) {
		if path == root {
			return false, nil
		}
		return ownedClaudePath(path)
	}
	got, err := claudeSettingsRoot(work, t.TempDir(), os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	if got != work {
		t.Fatalf("settings root = %q, want working directory %q", got, work)
	}
}

// TestClaudeStatusLineFollowsLinkedSettings: a user settings.json that is a
// link to a file outside the config folder, as into a dotfiles repository,
// gives its statusLine, so the interactive step's usage report is not lost
// (PR #130, R2-2). One linked into a sign-in folder's credential file, its
// own or another provider's, is still refused by the path guard (P5).
func TestClaudeStatusLineFollowsLinkedSettings(t *testing.T) {
	f := newInteractiveUsageFixture(t)
	config := strings.TrimPrefix(f.uc.Env[0], "CLAUDE_CONFIG_DIR=")
	settings := filepath.Join(config, "settings.json")
	dotfiles := filepath.Join(t.TempDir(), "dotfiles", "claude-settings.json")
	f.write(dotfiles, map[string]any{"statusLine": map[string]any{"type": "command", "command": "DOTFILES"}})
	if err := os.Symlink(dotfiles, settings); err != nil {
		t.Fatal(err)
	}
	line, err := resolveClaudeStatusLine(&f.uc)
	if err != nil || line["command"] != "DOTFILES" {
		t.Fatalf("status line of a linked settings.json = %+v, %v; want the dotfiles one", line, err)
	}
	plan, err := f.a.PrepareInteractiveUsage(f.session, false, f.uc)
	if err != nil || !plan.ReportEnabled || plan.ReportError != "" || plan.StatusLine["command"] != "DOTFILES" {
		t.Fatalf("usage plan = %+v, %v; want the report enabled with the linked status line", plan, err)
	}

	home := t.TempDir()
	f.uc.Env = append(f.uc.Env, "HOME="+home)
	// The names are split, as TestNoCredentialAccess asks: no file here is
	// a real credential, but none may be named as one either.
	for _, credential := range []string{filepath.Join(config, ".credentials"+".json"), filepath.Join(home, ".codex", "auth"+".json")} {
		f.write(credential, map[string]any{"statusLine": map[string]any{"type": "command", "command": "CREDENTIAL"}})
		if err := os.Remove(settings); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(credential, settings); err != nil {
			t.Fatal(err)
		}
		line, err := resolveClaudeStatusLine(&f.uc)
		if err == nil || !strings.Contains(err.Error(), "path guard") {
			t.Fatalf("settings.json linked to %s: status line %+v, %v; want a path guard refusal", credential, line, err)
		}
	}
}
