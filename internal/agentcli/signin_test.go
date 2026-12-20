package agentcli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const signInTestSession = "019df0c7-daf4-7120-b587-0731815d36cb"

// Each E5 lookup finds a session in the sign-in folder that the child's
// CLAUDE_CONFIG_DIR or CODEX_HOME names, and in the default folder under the
// child's HOME when the variable is unset. A session in the other folder is
// not found.
func TestSignInPathsHonorChildEnvironment(t *testing.T) {
	t.Parallel()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	lookups := []struct {
		name     string
		variable string
		dflt     string
		write    func(t *testing.T, folder string)
		found    func(env []string) bool
	}{
		{
			name: "claude session exists", variable: "CLAUDE_CONFIG_DIR", dflt: ".claude",
			write: func(t *testing.T, folder string) {
				encoded := claudePathUnsafeRe.ReplaceAllString(cwd, "-")
				writeSignInFile(t, filepath.Join(folder, "projects", encoded, signInTestSession+".jsonl"), "{}\n")
			},
			found: func(env []string) bool { return (&ClaudeAdapter{}).SessionExists(signInTestSession, cwd, env) },
		},
		{
			name: "claude durability store", variable: "CLAUDE_CONFIG_DIR", dflt: ".claude",
			write: func(t *testing.T, folder string) {
				writeSignInFile(t, filepath.Join(folder, "projects", "-repo", signInTestSession+".jsonl"), "{}\n")
			},
			found: func(env []string) bool {
				_, err := (&ClaudeAdapter{}).ForEnvironment(env).Checkpoint(context.Background(), signInTestSession)
				return err == nil
			},
		},
		{
			name: "codex durability store", variable: "CODEX_HOME", dflt: ".codex",
			write: func(t *testing.T, folder string) { writeCodexRollout(t, folder, cwd) },
			found: func(env []string) bool {
				_, err := (&CodexAdapter{}).ForEnvironment(env).Checkpoint(context.Background(), signInTestSession)
				return err == nil
			},
		},
		{
			name: "codex interactive discovery", variable: "CODEX_HOME", dflt: ".codex",
			write: func(t *testing.T, folder string) { writeCodexRollout(t, folder, cwd) },
			found: func(env []string) bool {
				id := (&CodexAdapter{}).DiscoverSessionID(&DiscoverOptions{SpawnTime: time.Now().Add(-time.Minute), Env: env})
				return id == signInTestSession
			},
		},
	}
	for _, lookup := range lookups {
		t.Run(lookup.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			account := t.TempDir()
			lookup.write(t, account)
			lookup.write(t, filepath.Join(home, lookup.dflt))
			emptyHome := t.TempDir()

			cases := []struct {
				name string
				env  []string
				want bool
			}{
				{"variable names the folder", []string{"HOME=" + emptyHome, lookup.variable + "=" + account}, true},
				{"variable unset uses the default folder", []string{"HOME=" + home}, true},
				{"variable names an empty folder", []string{"HOME=" + home, lookup.variable + "=" + t.TempDir()}, false},
				{"default folder is empty", []string{"HOME=" + emptyHome}, false},
			}
			for _, c := range cases {
				if got := lookup.found(c.env); got != c.want {
					t.Errorf("%s: found = %t, want %t (env %q)", c.name, got, c.want, c.env)
				}
			}
		})
	}
}

func writeCodexRollout(t *testing.T, folder, cwd string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]string{"id": signInTestSession, "cwd": cwd}})
	if err != nil {
		t.Fatal(err)
	}
	writeSignInFile(t, filepath.Join(folder, "sessions", "2026", "12", "20", "rollout-2026-12-20T12-00-00-"+signInTestSession+".jsonl"), string(data)+"\n")
}

func writeSignInFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
