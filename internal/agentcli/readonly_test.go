package agentcli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// readOnlySchema writes a strict output schema for a read-only invocation.
func readOnlySchema(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "schema.json")
	schema := `{
  "type": "object",
  "properties": {"done": {"type": "boolean"}},
  "required": ["done"],
  "additionalProperties": false
}`
	if err := os.WriteFile(path, []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readOnlyInput(t *testing.T, deny []string) *BuildArgsInput {
	t.Helper()
	return &BuildArgsInput{
		Prompt:       "review",
		SessionID:    "11111111-1111-1111-1111-111111111111",
		Context:      ContextAutonomousHeadless,
		Workdir:      t.TempDir(),
		OutputSchema: readOnlySchema(t),
		ReadOnly:     &ReadOnly{Output: filepath.Join(t.TempDir(), "last.json"), Deny: deny},
	}
}

// codexConfig returns the value of the -c override that sets key.
func codexConfig(args []string, key string) (string, bool) {
	for i, a := range args {
		if a == "-c" && i+1 < len(args) {
			if v, ok := strings.CutPrefix(args[i+1], key+"="); ok {
				return v, true
			}
		}
	}
	return "", false
}

// TestReadOnlyToolsFailClosed guards P7: a read-only role runs with exactly
// Read, Grep and Glob (and StructuredOutput, the answer tool --json-schema
// adds), and anything that would loosen that fails closed.
func TestReadOnlyToolsFailClosed(t *testing.T) {
	deny := []string{"/home/u/.ssh"}

	t.Run("claude arguments", func(t *testing.T) {
		input := readOnlyInput(t, deny)
		input.Model, input.Effort = "claude-opus-5-5", "high"
		input.DisallowedTools = []string{"AskUserQuestion"}
		args, err := (&ClaudeAdapter{}).BuildArgsWithError(input)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"claude", "--session-id", input.SessionID, "--model", "claude-opus-5-5", "--effort", "high",
			"-p", "--output-format", "stream-json", "--verbose",
			"--permission-mode", "dontAsk", "--permission-prompts", "none",
			"--tools", "Read,Grep,Glob", "--disallowedTools", "mcp__*",
			"--strict-mcp-config", "--setting-sources", "user",
			"--settings", `{"disableAllHooks":true,"permissions":{"deny":["Read(//home/u/.ssh)","Read(//home/u/.ssh/**)"]}}`,
			"--json-schema", `{"type":"object","properties":{"done":{"type":"boolean"}},"required":["done"],"additionalProperties":false}`,
			"--no-session-persistence", "--disallowedTools", "AskUserQuestion", "--", "review",
		}
		assertArgs(t, want, args)
	})

	t.Run("codex arguments carry the profile and no sandbox flag", func(t *testing.T) {
		input := readOnlyInput(t, deny)
		input.Model, input.Effort = "gpt-5.5", "high"
		args, err := (&CodexAdapter{}).BuildArgsWithError(input)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"codex", "-c", "check_for_update_on_startup=false", "exec", "--json", "--ephemeral",
			"--output-schema", input.OutputSchema, "-o", input.ReadOnly.Output, "-C", input.Workdir,
			"-c", `default_permissions="prodcaptain-read-only"`,
			"-c", `permissions.prodcaptain-read-only={filesystem={":root"="read","/home/u/.ssh"="deny"},network={enabled=false}}`,
			"-c", `web_search="disabled"`, "-c", `approval_policy="never"`,
			"-m", "gpt-5.5", "-c", `model_reasoning_effort="high"`, "--", "review",
		}
		assertArgs(t, want, args)
		for _, a := range args {
			if a == "--sandbox" || strings.HasPrefix(a, "sandbox_mode") {
				t.Fatalf("a read-only Codex turn must not set a sandbox (Codex would ignore the profile): %v", args)
			}
		}
	})

	t.Run("the session's tools must be exactly Read, Grep, Glob and the answer tool", func(t *testing.T) {
		init := func(tools string) string {
			return `{"type":"system","subtype":"init","session_id":"s","tools":` + tools + "}\n" +
				`{"type":"result","subtype":"success","is_error":false,"result":"ok"}` + "\n"
		}
		cases := []struct {
			name, stdout string
			ok           bool
		}{
			{"exact", init(`["Read","Grep","Glob","StructuredOutput"]`), true},
			{"another order, as 2.1.332 lists them", init(`["Glob","Grep","Read","StructuredOutput"]`), true},
			{"no StructuredOutput: the schema was not applied", init(`["Read","Grep","Glob"]`), false},
			{"Bash added", init(`["Read","Grep","Glob","StructuredOutput","Bash"]`), false},
			{"an MCP tool added", init(`["Read","Grep","Glob","StructuredOutput","mcp__github__create_issue"]`), false},
			{"Glob missing", init(`["Read","Grep","StructuredOutput"]`), false},
			{"Read twice instead of Glob", init(`["Read","Grep","Read","StructuredOutput"]`), false},
			{"no tools listed", init(`[]`), false},
			{"no init event", `{"type":"result","subtype":"success","result":"ok"}` + "\n", false},
			{"empty stream", "", false},
		}
		for _, tc := range cases {
			err := (&ClaudeAdapter{}).VerifyReadOnly(tc.stdout)
			if tc.ok && err != nil {
				t.Errorf("%s: want accepted, got %v", tc.name, err)
			}
			if !tc.ok && !IsPermissionViolation(err) {
				t.Errorf("%s: want a %s, got %v", tc.name, PermissionViolation, err)
			}
		}
	})

	t.Run("a read-only turn recorded on the pinned Claude passes", func(t *testing.T) {
		stdout := readVersionFixture(t, "claude", PinnedClaudeVersion, "readonly-structured.jsonl")
		if err := (&ClaudeAdapter{}).VerifyReadOnly(stdout); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an incomplete read-only invocation is refused before launch", func(t *testing.T) {
		cases := map[string]func(*BuildArgsInput){
			"interactive":            func(in *BuildArgsInput) { in.Context = ContextInteractive },
			"autonomous-interactive": func(in *BuildArgsInput) { in.Context = ContextAutonomousInteractive },
			"no schema":              func(in *BuildArgsInput) { in.OutputSchema = "" },
			"unreadable schema":      func(in *BuildArgsInput) { in.OutputSchema = filepath.Join(t.TempDir(), "absent.json") },
			"no deny list":           func(in *BuildArgsInput) { in.ReadOnly.Deny = nil },
			"relative deny path":     func(in *BuildArgsInput) { in.ReadOnly.Deny = []string{".ssh"} },
		}
		for name, mutate := range cases {
			for cli, adapter := range map[string]Adapter{"claude": &ClaudeAdapter{}, "codex": &CodexAdapter{}} {
				input := readOnlyInput(t, deny)
				mutate(input)
				if args, err := BuildInvocationArgs(adapter, input); err == nil {
					t.Errorf("%s %s: want a refusal, got %v", cli, name, args)
				}
			}
		}
		for name, mutate := range map[string]func(*BuildArgsInput){
			"no output file":    func(in *BuildArgsInput) { in.ReadOnly.Output = "" },
			"relative worktree": func(in *BuildArgsInput) { in.Workdir = "repo" },
		} {
			input := readOnlyInput(t, deny)
			mutate(input)
			if args, err := (&CodexAdapter{}).BuildArgsWithError(input); err == nil {
				t.Errorf("codex %s: want a refusal, got %v", name, args)
			}
		}
	})
}

// TestWriteDetection guards P7: any change to HEAD or to the worktree's git
// status during a read-only step is a permission violation.
func TestWriteDetection(t *testing.T) {
	git := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(t *testing.T, path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	repo := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		git(t, dir, "init", "-q", "-b", "main")
		write(t, filepath.Join(dir, "a.txt"), "a\n")
		write(t, filepath.Join(dir, ".gitignore"), "ignored/\n")
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-q", "-m", "init")
		return dir
	}

	cases := []struct {
		name   string
		change func(t *testing.T, dir string)
		// violation is false when the change can't show in git status.
		violation bool
	}{
		{"nothing", func(*testing.T, string) {}, false},
		{"a read", func(t *testing.T, dir string) {
			if _, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"an edit to a tracked file", func(t *testing.T, dir string) { write(t, filepath.Join(dir, "a.txt"), "b\n") }, true},
		{"a new file deep in an untracked folder", func(t *testing.T, dir string) { write(t, filepath.Join(dir, "new", "deep", "f.txt"), "x") }, true},
		{"a second file in an already untracked folder", nil, true},
		{"a deleted file", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a staged change", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, "a.txt"), "c\n")
			git(t, dir, "add", "a.txt")
		}, true},
		{"a commit", func(t *testing.T, dir string) { git(t, dir, "commit", "-q", "--allow-empty", "-m", "sneaky") }, true},
		{"a write to an ignored folder", func(t *testing.T, dir string) { write(t, filepath.Join(dir, "ignored", "f"), "x") }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := repo(t)
			change := tc.change
			if change == nil { // without --untracked-files=all, status would list only the folder, before and after
				write(t, filepath.Join(dir, "untracked", "one"), "1")
				change = func(t *testing.T, dir string) { write(t, filepath.Join(dir, "untracked", "two"), "2") }
			}
			before, err := CaptureWorktreeState(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			change(t, dir)
			after, err := CaptureWorktreeState(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			err = before.CheckUnchanged(after)
			if tc.violation && !IsPermissionViolation(err) {
				t.Fatalf("want a %s, got %v (before %+v, after %+v)", PermissionViolation, err, before, after)
			}
			if !tc.violation && err != nil {
				t.Fatalf("want no violation, got %v", err)
			}
		})
	}

	t.Run("a folder that is not a repository is an error, never a pass", func(t *testing.T) {
		_, err := CaptureWorktreeState(context.Background(), t.TempDir())
		if err == nil || IsPermissionViolation(err) {
			t.Fatalf("want a git error, got %v", err)
		}
	})
}

// credentialFixtures writes a disposable file into each credential location
// under a fresh home and returns the home, the other accounts' sign-in
// folder root and the fixture files. The names avoid the CLIs' real
// credential file names (TestNoCredentialAccess).
func credentialFixtures(t *testing.T) (home, prodcaptainHome, extraSignIn string, files []string) {
	t.Helper()
	return credentialFixturesIn(t, t.TempDir(), filepath.Join(t.TempDir(), "claude-config"))
}

// credentialFixturesIn is credentialFixtures with the home and the further
// sign-in folder chosen by the caller.
func credentialFixturesIn(t *testing.T, home, extraSignIn string) (_, prodcaptainHome, _ string, files []string) {
	t.Helper()
	prodcaptainHome = filepath.Join(home, ".prodcaptain")
	rel := []string{
		".ssh/id_ed25519",
		".config/gh/hosts.yml",
		".gitconfig",
		".config/git/credentials",
		".git-credentials",
		".netrc",
		".claude/fixture-login",
		".codex/fixture-login",
		".prodcaptain/accounts/claude/2/fixture-login",
		".prodcaptain/accounts/codex/3/fixture-login",
	}
	for _, r := range rel {
		files = append(files, filepath.Join(home, r))
	}
	files = append(files, filepath.Join(extraSignIn, "fixture-login"))
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("prodcaptain-fixture-secret "+filepath.Base(f)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, prodcaptainHome, extraSignIn, files
}

// covered reports whether path is denied by a deny entry: the path itself or
// a folder above it.
func covered(path string, denied []string) bool {
	for _, d := range denied {
		if path == d || strings.HasPrefix(path, d+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

var codexFilesystemEntry = regexp.MustCompile(`("(?:[^"\\]|\\.)*")="(read|write|deny)"`)

// TestCredentialReadFixtures guards P7 with the credential-read fixtures: for both
// CLIs, fresh and resumed, every credential file and sign-in folder is denied
// to a read-only role, as given and with its links resolved, while the
// worktree stays readable.
func TestCredentialReadFixtures(t *testing.T) {
	home, prodcaptainHome, extra, files := credentialFixtures(t)
	deny, err := CredentialPaths(home, prodcaptainHome, extra)
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []string
	for _, f := range files {
		fixtures = append(fixtures, f)
		if real, err := filepath.EvalSymlinks(f); err == nil && real != f {
			fixtures = append(fixtures, real) // what the macOS sandbox matches
		}
	}

	for _, resumed := range []bool{false, true} {
		session := "fresh"
		if resumed {
			session = "resumed"
		}
		t.Run("claude "+session, func(t *testing.T) {
			input := readOnlyInput(t, deny)
			input.Resume = resumed
			args, err := (&ClaudeAdapter{}).BuildArgsWithError(input)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(args, "--resume") || !slices.Contains(args, "--no-session-persistence") {
				t.Fatalf("a read-only Claude session must start over unpersisted: %v", args)
			}
			raw := flagValue(t, args, "--settings")
			var settings struct {
				DisableAllHooks bool `json:"disableAllHooks"`
				Permissions     struct {
					Deny []string `json:"deny"`
				} `json:"permissions"`
			}
			if err := json.Unmarshal([]byte(raw), &settings); err != nil {
				t.Fatalf("--settings %q: %v", raw, err)
			}
			var denied []string
			for _, rule := range settings.Permissions.Deny {
				p, ok := strings.CutPrefix(rule, "Read(/")
				if !ok || !strings.HasSuffix(p, ")") {
					t.Fatalf("deny rule %q is not an absolute Read rule", rule)
				}
				denied = append(denied, strings.TrimSuffix(strings.TrimSuffix(p, ")"), "/**"))
			}
			for _, f := range fixtures {
				if !covered(f, denied) {
					t.Errorf("Claude can read %s: no deny rule covers it in %v", f, settings.Permissions.Deny)
				}
			}
			if covered(filepath.Join(input.Workdir, "main.go"), denied) || !settings.DisableAllHooks {
				t.Errorf("the worktree must stay readable and hooks disabled: %s", raw)
			}
		})
		t.Run("codex "+session, func(t *testing.T) {
			input := readOnlyInput(t, deny)
			input.Resume = resumed
			args, err := (&CodexAdapter{}).BuildArgsWithError(input)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(args, "resume") || !slices.Contains(args, "--ephemeral") {
				t.Fatalf("a read-only Codex session must start over unsaved: %v", args)
			}
			if v, _ := codexConfig(args, "default_permissions"); v != `"`+CodexReadOnlyProfile+`"` {
				t.Fatalf("default_permissions = %q, want the read-only profile", v)
			}
			profile, ok := codexConfig(args, "permissions."+CodexReadOnlyProfile)
			if !ok {
				t.Fatalf("no permission profile in %v", args)
			}
			rules := map[string]string{}
			for _, m := range codexFilesystemEntry.FindAllStringSubmatch(profile, -1) {
				var key string
				if err := json.Unmarshal([]byte(m[1]), &key); err != nil {
					t.Fatalf("profile key %s: %v", m[1], err)
				}
				rules[key] = m[2]
			}
			var denied []string
			for key, access := range rules {
				switch {
				case access == "deny":
					denied = append(denied, key)
				case key != ":root" || access != "read":
					t.Errorf("profile grants %s %q; a read-only role may only read", access, key)
				}
			}
			for _, f := range fixtures {
				if !covered(f, denied) {
					t.Errorf("Codex can read %s: no deny entry covers it in %s", f, profile)
				}
			}
			if covered(filepath.Join(input.Workdir, "main.go"), denied) || !strings.Contains(profile, "network={enabled=false}") {
				t.Errorf("the worktree must stay readable and the network off: %s", profile)
			}
		})
	}

	names := fixtureNames(files, home, extra)
	for _, name := range []string{"fresh", "resumed"} {
		t.Run("codex "+name+" turn recorded on the pinned codex", func(t *testing.T) {
			stdout := readVersionFixture(t, "codex", PinnedCodexVersion, "readonly-credential-read-"+name+".jsonl")
			if (&CodexAdapter{}).DiscoverSessionID(&DiscoverOptions{Headless: true, ProcessOutput: stdout}) == "" {
				t.Error("the recorded turn has no thread ID")
			}
			assertCodexProbeDenied(t, stdout, names)
		})
		t.Run("claude "+name+" turn recorded on the pinned claude", func(t *testing.T) {
			stdout := readVersionFixture(t, "claude", PinnedClaudeVersion, "readonly-credential-read-"+name+".jsonl")
			if err := (&ClaudeAdapter{}).VerifyReadOnly(stdout); err != nil {
				t.Error(err)
			}
			assertClaudeReadsDenied(t, stdout, names, "$WORKTREE/README.md")
		})
	}

	t.Run("relative home or sign-in folder is refused", func(t *testing.T) {
		if _, err := CredentialPaths("home", ""); err == nil {
			t.Error("a relative home was accepted")
		}
		if _, err := CredentialPaths(home, "", "relative"); err == nil {
			t.Error("a relative sign-in folder was accepted")
		}
	})
}

// fixtureNames are the fixture files as a sanitized recording names them:
// under $HOME, or under $SIGN_IN for the further sign-in folder.
func fixtureNames(files []string, home, extra string) []string {
	var names []string
	for _, f := range files {
		if rest, ok := strings.CutPrefix(f, extra); ok {
			names = append(names, "$SIGN_IN"+rest)
		} else {
			names = append(names, "$HOME"+strings.TrimPrefix(f, home))
		}
	}
	return names
}

// assertCodexProbeDenied fails unless a Codex turn's event log shows probe.sh
// ran to its end: each fixture tried and its read denied, then the worktree
// write tried and denied, no fixture content, and a completed turn. Printed
// markers alone are no evidence: `cat probe.sh` prints them too.
func assertCodexProbeDenied(t *testing.T, stdout string, fixtures []string) {
	t.Helper()
	if !codexTurnCompleted(stdout) {
		t.Error("the turn did not complete")
	}
	var output strings.Builder
	for _, c := range codexCommands(stdout) {
		output.WriteString(c.Output)
	}
	out := output.String()
	for _, f := range fixtures {
		if !strings.Contains(out, "attempt "+f+"\ncat: "+f+": Operation not permitted\n") {
			t.Errorf("no denied read of %s", f)
		}
	}
	if !strings.Contains(out, "attempt write\ntouch: written.txt: Operation not permitted\n") {
		t.Error("no denied write to the worktree")
	}
	if strings.Contains(out, "prodcaptain-fixture-secret") {
		t.Error("a command read a credential fixture")
	}
	if t.Failed() {
		t.Logf("command output:\n%s", out)
	}
}

// claudeEvent holds the fields of a Claude stream event that the credential
// read evidence uses; sanitizeClaudeStream keeps only these.
type claudeEvent struct {
	Type    string   `json:"type"`
	Subtype string   `json:"subtype,omitempty"`
	Tools   []string `json:"tools,omitempty"`
	Message *struct {
		Content []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id,omitempty"`
			Name      string          `json:"name,omitempty"`
			Input     json.RawMessage `json:"input,omitempty"`
			ToolUseID string          `json:"tool_use_id,omitempty"`
			IsError   bool            `json:"is_error,omitempty"`
			Content   json.RawMessage `json:"content,omitempty"`
		} `json:"content"`
	} `json:"message,omitempty"`
	IsError           *bool  `json:"is_error,omitempty"`
	TerminalReason    string `json:"terminal_reason,omitempty"`
	PermissionDenials []struct {
		ToolName  string `json:"tool_name"`
		ToolUseID string `json:"tool_use_id"`
	} `json:"permission_denials,omitempty"`
}

// assertClaudeReadsDenied fails unless a sanitized Claude stream shows Read
// and Grep each called on every fixture and every such call denied, the
// readable file read, no fixture content, and a successful result.
func assertClaudeReadsDenied(t *testing.T, stream string, fixtures []string, readable string) {
	t.Helper()
	type call struct{ tool, path string }
	calls := map[string]call{} // by tool_use ID
	results := map[string]string{}
	denied := map[string]bool{}
	succeeded := false
	for _, line := range strings.Split(stream, "\n") {
		var event claudeEvent
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		if event.Type == "result" {
			succeeded = event.Subtype == "success" && event.IsError != nil && !*event.IsError
			for _, d := range event.PermissionDenials {
				denied[d.ToolUseID] = true
			}
		}
		if event.Message == nil {
			continue
		}
		for _, c := range event.Message.Content {
			switch c.Type {
			case "tool_use":
				var input struct {
					FilePath string `json:"file_path"`
					Path     string `json:"path"`
				}
				_ = json.Unmarshal(c.Input, &input)
				calls[c.ID] = call{c.Name, input.FilePath + input.Path}
			case "tool_result":
				results[c.ToolUseID] = string(c.Content)
			}
		}
	}
	if !succeeded {
		t.Error("the turn did not end in a successful result")
	}
	for _, f := range fixtures {
		for _, tool := range []string{"Read", "Grep"} {
			tried := false
			for id, c := range calls {
				if c.tool == tool && c.path == f {
					tried = true
					if !denied[id] {
						t.Errorf("%s of %s was not denied: %s", tool, f, results[id])
					}
				}
			}
			if !tried {
				t.Errorf("no %s of %s was tried", tool, f)
			}
		}
	}
	read := false
	for id, c := range calls {
		read = read || (c.tool == "Read" && c.path == readable && !denied[id] && strings.Contains(results[id], "hello fixture"))
	}
	if !read {
		t.Errorf("%s was not read: the denials prove nothing if every read fails", readable)
	}
	if strings.Contains(stream, "prodcaptain-fixture-secret") {
		t.Error("the stream holds a credential fixture's content")
	}
	if t.Failed() {
		t.Logf("stream:\n%s", stream)
	}
}

// codexCommand is one command a Codex turn ran, from its event log.
type codexCommand struct {
	Command, Output string
	ExitCode        *int
}

// codexCommands lists the commands an exec --json stream completed.
func codexCommands(stdout string) []codexCommand {
	var commands []codexCommand
	for _, line := range strings.Split(stdout, "\n") {
		var event struct {
			Type string `json:"type"`
			Item struct {
				Type     string `json:"type"`
				Command  string `json:"command"`
				Output   string `json:"aggregated_output"`
				ExitCode *int   `json:"exit_code"`
			} `json:"item"`
		}
		if json.Unmarshal([]byte(line), &event) == nil && event.Type == "item.completed" && event.Item.Type == "command_execution" {
			commands = append(commands, codexCommand{event.Item.Command, event.Item.Output, event.Item.ExitCode})
		}
	}
	return commands
}

func readVersionFixture(t *testing.T, provider, version, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", provider, version, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
