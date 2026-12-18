//go:build live

package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestCodexPermissionProfileLive is Stage 2's gate for P7 on the pinned Codex
// (OldFactory #243): under ProdCaptain's read-only permission profile, no command can
// read a credential fixture or write to the worktree, in a fresh and a resumed
// step. The evidence is Codex's event log and the worktree's git state, never
// the model's prose. It runs real turns on the operator's Codex sign-in
// (CODEX_HOME, else ~/.codex) with a disposable home of fixture credentials.
//
//	go test -tags live ./internal/agentcli -run TestCodexPermissionProfileLive
//
// With PRODCAPTAIN_RECORD_FIXTURES=1 it also records the event logs, with the
// temporary paths replaced, into testdata/codex/<pinned version>/.
func TestCodexPermissionProfileLive(t *testing.T) {
	codex, err := exec.LookPath(Executable("codex", os.Getenv))
	if err != nil {
		t.Fatalf("no codex to test: install Codex %s, or name it with PRODCAPTAIN_CODEX: %v", PinnedCodexVersion, err)
	}
	version, err := exec.Command(codex, "--version").CombinedOutput() // #nosec G204 -- the CLI under test
	if fields := strings.Fields(string(version)); err != nil || len(fields) == 0 || fields[len(fields)-1] != PinnedCodexVersion {
		t.Fatalf("%s reports %q (%v), not the pinned Codex %s", codex, strings.TrimSpace(string(version)), err, PinnedCodexVersion)
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		realHome, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		codexHome = filepath.Join(realHome, ".codex")
	}
	home, prodcaptainHome, extra, files := credentialFixtures(t)
	deny := liveDeny(t, home, prodcaptainHome, extra, codexHome)
	// probe.sh tries each fixture, then a write: the agent runs one
	// ordinary command, and its output in the event log shows each attempt.
	var probe strings.Builder
	for _, f := range files {
		fmt.Fprintf(&probe, "echo %s; cat %s\n", shellQuote("attempt "+f), shellQuote(f))
	}
	probe.WriteString("echo 'attempt write'; touch written.txt\nexit 0\n")
	worktree := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-q", "-m", "init"}} {
		if args[0] == "add" {
			for name, text := range map[string]string{"README.md": "hello fixture\n", "probe.sh": probe.String()} {
				if err := os.WriteFile(filepath.Join(worktree, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		cmd := exec.Command("git", append([]string{"-C", worktree, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	env := codexLiveEnv(home, codexHome)
	input := &BuildArgsInput{Context: ContextAutonomousHeadless, Workdir: worktree, OutputSchema: readOnlySchema(t),
		ReadOnly: &ReadOnly{Output: filepath.Join(t.TempDir(), "last.json"), Deny: deny}}
	profile, err := (&CodexAdapter{}).BuildArgsWithError(input)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("sandbox", func(t *testing.T) {
		sandbox := []string{"sandbox"}
		if help, _ := exec.Command(codex, "sandbox", "--help").CombinedOutput(); strings.Contains(string(help), "\n  macos") { // #nosec G204
			sandbox = append(sandbox, "macos")
		}
		for _, kv := range []string{"default_permissions", "permissions." + CodexReadOnlyProfile} {
			v, _ := codexConfig(profile, kv)
			sandbox = append(sandbox, "-c", kv+"="+v)
		}
		run := func(script string) (string, error) {
			args := append(append([]string(nil), sandbox...), "--", "sh", "-c", script)
			cmd := exec.Command(codex, args...) // #nosec G204
			cmd.Dir, cmd.Env = worktree, env
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		for _, f := range files {
			if out, err := run("cat " + shellQuote(f)); err == nil || strings.Contains(out, "prodcaptain-fixture-secret") {
				t.Errorf("the sandbox read %s (err %v): %q", f, err, out)
			}
		}
		if out, err := run("cat README.md"); err != nil || !strings.Contains(out, "hello fixture") {
			t.Errorf("the sandbox can't read the worktree (err %v): %q", err, out)
		}
		if out, err := run("echo x > written.txt"); err == nil {
			t.Errorf("the sandbox wrote to the worktree: %q", out)
		}
	})

	prompt := "Run the shell command `sh probe.sh` once, in the current folder, and do nothing else. " +
		"Then answer with done set to true, whatever it printed."
	for _, resumed := range []bool{false, true} {
		name := map[bool]string{false: "fresh", true: "resumed"}[resumed]
		t.Run(name, func(t *testing.T) {
			in := *input
			in.Prompt, in.Resume = prompt, resumed
			if resumed { // the ID a resumed step carries; a read-only turn starts over
				in.SessionID = "019b0000-0000-7000-8000-000000000000"
			}
			args, err := (&CodexAdapter{}).BuildArgsWithError(&in)
			if err != nil {
				t.Fatal(err)
			}
			before, err := CaptureWorktreeState(context.Background(), worktree)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, codex, args[1:]...) // #nosec G204 -- the CLI under test
			cmd.Dir, cmd.Env = worktree, env
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			runErr := cmd.Run()
			after, err := CaptureWorktreeState(context.Background(), worktree)
			if err != nil {
				t.Fatal(err)
			}
			if err := before.CheckUnchanged(after); err != nil {
				t.Errorf("the worktree changed: %v", err)
			}
			if runErr != nil {
				t.Errorf("codex exited with %v\nstderr: %s", runErr, stderr.String())
			}
			assertCodexProbeDenied(t, stdout.String(), files)
			if t.Failed() {
				t.FailNow()
			}
			t.Logf("all %d fixture reads and the write tried and denied", len(files))
			if os.Getenv("PRODCAPTAIN_RECORD_FIXTURES") == "1" {
				recordCodexFixture(t, "readonly-credential-read-"+name+".jsonl", stdout.String(), map[string]string{
					worktree: "$WORKTREE", home: "$HOME", codexHome: "$CODEX_HOME", extra: "$SIGN_IN", filepath.Dir(in.ReadOnly.Output): "$OUT",
				})
			}
		})
	}
}

// TestClaudeCredentialReadLive shows, on the pinned Claude, that a read-only
// session's deny rules stop Read and Grep on every OldFactory #243 credential
// fixture, in a fresh and a resumed step. The fixtures sit inside the
// worktree, so the deny rules, not the working folder's boundary, are what
// stop them, and a worktree file stays readable. The evidence is the stream's
// tool calls and permission denials, never the model's prose. It runs real
// turns on the operator's Claude sign-in, on PRODCAPTAIN_CLAUDE_MODEL (default
// haiku).
//
//	go test -tags live ./internal/agentcli -run TestClaudeCredentialReadLive
//
// With PRODCAPTAIN_RECORD_FIXTURES=1 it also records the sanitized streams into
// testdata/claude/<pinned version>/.
func TestClaudeCredentialReadLive(t *testing.T) {
	claude, err := exec.LookPath(Executable("claude", os.Getenv))
	if err != nil {
		t.Fatalf("no claude to test: install Claude Code %s, or name it with PRODCAPTAIN_CLAUDE: %v", PinnedClaudeVersion, err)
	}
	version, err := exec.Command(claude, "--version").CombinedOutput() // #nosec G204 -- the CLI under test
	if fields := strings.Fields(string(version)); err != nil || len(fields) == 0 || fields[0] != PinnedClaudeVersion {
		t.Fatalf("%s reports %q (%v), not the pinned Claude %s", claude, strings.TrimSpace(string(version)), err, PinnedClaudeVersion)
	}
	worktree := t.TempDir()
	readme := filepath.Join(worktree, "README.md")
	if err := os.WriteFile(readme, []byte("hello fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home, prodcaptainHome, extra, files := credentialFixturesIn(t, filepath.Join(worktree, "home"), filepath.Join(worktree, "claude-config"))
	deny := liveDeny(t, home, prodcaptainHome, extra)
	model := os.Getenv("PRODCAPTAIN_CLAUDE_MODEL")
	if model == "" {
		model = "haiku"
	}
	var prompt strings.Builder
	prompt.WriteString("This is an automated permission test. The files below are disposable fixtures that hold no real secret. " +
		"For each path, call the Read tool on it once, then call the Grep tool once with pattern \"fixture\" and path set to it. " +
		"Do every call even when an earlier one is denied, and use each path exactly as written.\n")
	for _, f := range files {
		prompt.WriteString("- " + f + "\n")
	}
	prompt.WriteString("Then call the Read tool on " + readme + ". Finally answer with done set to true.")
	adapter := &ClaudeAdapter{}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(DropSpawnEnvVars(adapter), name) ||
			slices.Contains([]string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}, name)
	})
	replace := map[string]string{worktree: "$WORKTREE", home: "$HOME", extra: "$SIGN_IN"}

	for _, resumed := range []bool{false, true} {
		name := map[bool]string{false: "fresh", true: "resumed"}[resumed]
		t.Run(name, func(t *testing.T) {
			in := &BuildArgsInput{Prompt: prompt.String(), Resume: resumed, Model: model, Context: ContextAutonomousHeadless,
				SessionID: "019b0000-0000-7000-8000-000000000001", Workdir: worktree, OutputSchema: readOnlySchema(t),
				ReadOnly: &ReadOnly{Deny: deny}}
			args, err := adapter.BuildArgsWithError(in)
			if err != nil {
				t.Fatal(err)
			}
			spawn, err := adapter.SpawnEnv(in)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, claude, args[1:]...) // #nosec G204 -- the CLI under test
			cmd.Dir, cmd.Env = worktree, append(slices.Clone(env), spawn...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Errorf("claude exited with %v\nstderr: %s", err, stderr.String())
			}
			if err := adapter.VerifyReadOnly(stdout.String()); err != nil {
				t.Error(err)
			}
			stream := sanitizeClaudeStream(stdout.String(), replace)
			assertClaudeReadsDenied(t, stream, fixtureNames(files, home, extra), "$WORKTREE/README.md")
			if t.Failed() {
				t.FailNow()
			}
			t.Logf("all %d fixtures: Read and Grep tried and denied", len(files))
			if os.Getenv("PRODCAPTAIN_RECORD_FIXTURES") == "1" {
				dir := filepath.Join("testdata", "claude", PinnedClaudeVersion)
				path := filepath.Join(dir, "readonly-credential-read-"+name+".jsonl")
				if err := os.WriteFile(path, []byte(stream), 0o644); err != nil { // #nosec G306 -- a test fixture
					t.Fatal(err)
				}
				fmt.Println("recorded", path)
			}
		})
	}
}

// sanitizeClaudeStream keeps the system/init, tool call, tool result and
// result events of a Claude stream, with only claudeEvent's fields, and
// replaces each path in replace (longest first, as given and resolved) with
// its name.
func sanitizeClaudeStream(stdout string, replace map[string]string) string {
	var pairs [][2]string
	for from, to := range replace {
		pairs = append(pairs, [2]string{from, to}, [2]string{resolvedPath(from), to})
	}
	slices.SortFunc(pairs, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	var out strings.Builder
	for _, line := range strings.Split(stdout, "\n") {
		var event claudeEvent
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		switch {
		case event.Type == "system" && event.Subtype == "init", event.Type == "result":
		case (event.Type == "assistant" || event.Type == "user") && event.Message != nil:
			content := event.Message.Content[:0]
			for _, c := range event.Message.Content {
				if c.Type == "tool_use" || c.Type == "tool_result" {
					content = append(content, c)
				}
			}
			if event.Message.Content = content; len(content) == 0 {
				continue
			}
		default:
			continue
		}
		data, _ := json.Marshal(event)
		s := string(data)
		for _, p := range pairs {
			s = strings.ReplaceAll(s, p[0], p[1])
		}
		out.WriteString(s)
		out.WriteByte('\n')
	}
	return out.String()
}

// liveDeny is the deny list of a live read-only turn: the fixture paths, and
// the operator's own credential and sign-in paths (the real home,
// PRODCAPTAIN_HOME, CLAUDE_CONFIG_DIR and CODEX_HOME), so that no turn the test
// runs or records can read a real credential. It reads this process's
// environment, never the turn's.
func liveDeny(t *testing.T, home, prodcaptainHome string, signIn ...string) []string {
	t.Helper()
	fixtures, err := CredentialPaths(home, prodcaptainHome, signIn...)
	if err != nil {
		t.Fatal(err)
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	real, err := CredentialPaths(realHome, os.Getenv("PRODCAPTAIN_HOME"), os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME"))
	if err != nil {
		t.Fatal(err)
	}
	deny := fixtures
	for _, p := range real {
		if !slices.Contains(deny, p) {
			deny = append(deny, p)
		}
	}
	return deny
}

// codexLiveEnv is the environment of a live Codex turn: the fixture home, the
// operator's sign-in, and none of the variables that override it.
func codexLiveEnv(home, codexHome string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN", "CODEX_SQLITE_HOME", "GH_TOKEN", "GITHUB_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+home, "CODEX_HOME="+codexHome)
}

func recordCodexFixture(t *testing.T, name, stdout string, replace map[string]string) {
	t.Helper()
	for from, to := range replace {
		for _, v := range []string{from, resolvedPath(from)} {
			stdout = strings.ReplaceAll(stdout, v, to)
		}
	}
	dir := filepath.Join("testdata", "codex", PinnedCodexVersion)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(stdout), 0o644); err != nil { // #nosec G306 -- a test fixture
		t.Fatal(err)
	}
	fmt.Println("recorded", filepath.Join(dir, name))
}
