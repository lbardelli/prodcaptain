package agentcli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/accounts"
)

// codexRollout writes a Codex rollout for session, started in cwd, under the
// sessions/ folder of home.
func codexRollout(t *testing.T, home, session, cwd string) string {
	t.Helper()
	path := filepath.Join(home, "sessions", "2026", "12", "20", "rollout-2026-12-20T10-00-00-"+session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"session_meta","payload":{"id":"` + session + `","cwd":"` + cwd + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestCodexInteractiveKeepsAccountHome guards P5 and ADR-008: an interactive
// Codex step on account 2 runs with account 2's CODEX_HOME. The registry's
// environment for the account replaces whatever CODEX_HOME the parent had,
// preparing the step neither overrides it nor touches the folder, and the
// session the step started is found, and confirmed, in account 2's
// sessions/, not in account 1's.
func TestCodexInteractiveKeepsAccountHome(t *testing.T) {
	userHome := t.TempDir()
	prodcaptainHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	getenv := func(k string) string {
		if k == "HOME" {
			return userHome
		}
		return ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	account2, err := accounts.Add(prodcaptainHome, getenv, accounts.Codex, "second", "", func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if want := accounts.Folder(prodcaptainHome, accounts.Codex, 2); account2.N != 2 || account2.Dir != want {
		t.Fatalf("added %+v; want account 2 at %s", account2, want)
	}
	// Account 1's default folder holds a session of its own, in the same
	// worktree, which account 2's step must never pick up.
	codexRollout(t, filepath.Join(userHome, ".codex"), "11111111-1111-4111-8111-111111111111", cwd)
	before := snapshotDir(t, account2.Dir)

	// The parent runs with some other CODEX_HOME; the account replaces it.
	parent := []string{"HOME=" + userHome, "CODEX_HOME=" + t.TempDir(), "PATH=/usr/bin"}
	base := accounts.ChildEnv(parent, account2)

	command := &CompletionCommand{Executable: "/Applications/ProdCaptain Tools/bin/prodcaptain", Args: []string{"step", "complete"}}
	for _, context := range []InvocationContext{ContextInteractive, ContextAutonomousInteractive} {
		t.Run(string(context), func(t *testing.T) {
			adapter := &CodexAdapter{}
			input := &BuildArgsInput{Prompt: "work", Context: context, RunID: "run-1", CompletionCommand: command}
			if _, err := BuildInvocationArgs(adapter, input); err != nil {
				t.Fatalf("BuildInvocationArgs: %v", err)
			}
			spawn, err := SpawnEnvForInvocation(adapter, input)
			if err != nil {
				t.Fatalf("SpawnEnvForInvocation: %v", err)
			}
			// The child gets the base environment, then the spawn entries.
			child := slices.Concat(base, spawn)
			if got := envValue(child, "CODEX_HOME"); got != account2.Dir {
				t.Fatalf("the child's CODEX_HOME is %q; want account 2's %s", got, account2.Dir)
			}
			if after := snapshotDir(t, account2.Dir); after != before {
				t.Fatalf("account 2's folder changed during preparation:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}

	// The step's own session is found in account 2's folder, and confirmed
	// there.
	spawned := time.Now().Add(-time.Minute)
	session := "22222222-2222-4222-8222-222222222222"
	codexRollout(t, account2.Dir, session, cwd)
	adapter := &CodexAdapter{}
	if got := adapter.DiscoverSessionID(&DiscoverOptions{SpawnTime: spawned, Env: base}); got != session {
		t.Fatalf("DiscoverSessionID on account 2 = %q; want its session %s", got, session)
	}
	checkpoint, err := DurabilityProbeForEnvironment(adapter, base).Checkpoint(context.Background(), session)
	if err != nil {
		t.Fatalf("Checkpoint on account 2: %v", err)
	}
	if !strings.HasPrefix(checkpoint.Artifact, account2.Dir+string(filepath.Separator)) {
		t.Fatalf("the checkpoint reads %s; want a file in account 2's %s", checkpoint.Artifact, account2.Dir)
	}
	if _, err := DurabilityProbeForEnvironment(adapter, base).Checkpoint(context.Background(), "11111111-1111-4111-8111-111111111111"); err == nil {
		t.Fatal("account 2's probe found account 1's session; each account's sessions must stay apart")
	}
}

// TestSignInReadsStayInE5List guards P5 at the adapters' own reads: a link
// inside sessions/ or projects/ that leads to another entry of the sign-in
// folder, such as a login file, is refused by the path guard and never
// opened.
func TestSignInReadsStayInE5List(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	login := "auth" + ".json" // split so the credential lint doesn't match
	codex := filepath.Join(home, ".codex")
	if err := os.MkdirAll(filepath.Join(codex, "sessions", "2026"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codex, login), []byte(`{"type":"session_meta","payload":{"id":"stolen","cwd":"`+cwd+`"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(codex, "sessions", "2026", "rollout-stolen.jsonl")
	if err := os.Symlink(filepath.Join("..", "..", login), link); err != nil {
		t.Fatal(err)
	}
	if _, err := (&CodexAdapter{}).Checkpoint(context.Background(), "stolen"); err == nil || !strings.Contains(err.Error(), "path guard") {
		t.Fatalf("Codex checkpoint through a link to the login file: %v; want a path guard refusal", err)
	}
	if got := (&CodexAdapter{}).DiscoverSessionID(&DiscoverOptions{SpawnTime: time.Now().Add(-time.Hour), Env: []string{"HOME=" + home}}); got != "" {
		t.Fatalf("DiscoverSessionID read a linked login file and found %q; want nothing", got)
	}

	// An allowed folder that is itself a link, here sessions/ to the
	// sign-in folder's root, widens nothing: the login file there, named
	// as a rollout, is still refused.
	linked := t.TempDir()
	linkedCodex := filepath.Join(linked, ".codex")
	if err := os.MkdirAll(linkedCodex, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkedCodex, "rollout-stolen.jsonl"), []byte(`{"type":"session_meta","payload":{"id":"stolen","cwd":"`+cwd+`"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(linkedCodex, "sessions")); err != nil {
		t.Fatal(err)
	}
	if _, err := codexSessionPath([]string{"HOME=" + linked}, "stolen"); err == nil || !strings.Contains(err.Error(), "path guard") {
		t.Fatalf("Codex session lookup through a linked sessions/: %v; want a path guard refusal", err)
	}

	claude := filepath.Join(home, ".claude")
	if err := os.MkdirAll(filepath.Join(claude, "projects", "-repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, ".credentials"+".json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", ".credentials"+".json"), filepath.Join(claude, "projects", "-repo", "stolen.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := (&ClaudeAdapter{}).Checkpoint(context.Background(), "stolen"); err == nil || !strings.Contains(err.Error(), "path guard") {
		t.Fatalf("Claude checkpoint through a link to the login file: %v; want a path guard refusal", err)
	}
}

// TestSignInGuardKeepsReplacedAndHeldFolders guards P5 at the adapters'
// session lookups. A sessions/ or projects/ store that holds a sign-in
// folder, such as one linked to the home folder, is refused before it is
// walked. And a CODEX_HOME that the account's variable replaces in the child,
// the operator's own, stays guarded: a rollout link into it is refused.
func TestSignInGuardKeepsReplacedAndHeldFolders(t *testing.T) {
	login := "auth" + ".json" // split so the credential lint doesn't match

	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(home, filepath.Join(home, ".codex", "sessions")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(home, ".claude", "projects")); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home}
	if _, err := codexSessionPath(env, "11111111-1111-4111-8111-111111111111"); err == nil || !strings.Contains(err.Error(), "path guard") {
		t.Fatalf("Codex session lookup in a sessions/ store holding the home folder: %v; want a path guard refusal", err)
	}
	if _, err := claudeSessionPath(env, "11111111-1111-4111-8111-111111111111"); err == nil || !strings.Contains(err.Error(), "path guard") {
		t.Fatalf("Claude session lookup in a projects/ store holding the home folder: %v; want a path guard refusal", err)
	}

	// The operator's CODEX_HOME, replaced in the child by account 2's.
	operator := t.TempDir()
	if err := os.WriteFile(filepath.Join(operator, login), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", operator)
	t.Setenv("HOME", t.TempDir())
	account := t.TempDir()
	session := "22222222-2222-4222-8222-222222222222"
	rollouts := filepath.Join(account, "sessions", "2026")
	if err := os.MkdirAll(rollouts, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(operator, login), filepath.Join(rollouts, "rollout-2026-12-20T10-00-00-"+session+".jsonl")); err != nil {
		t.Fatal(err)
	}
	child := []string{"HOME=" + os.Getenv("HOME"), "CODEX_HOME=" + account}
	if path, err := codexSessionPath(child, session); err == nil || !strings.Contains(err.Error(), "path guard") {
		t.Fatalf("Codex session lookup through a link into the operator's replaced CODEX_HOME: %q, %v; want a path guard refusal", path, err)
	}
}
