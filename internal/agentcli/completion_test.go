package agentcli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletionCommandValidation(t *testing.T) {
	tests := []struct {
		name    string
		command CompletionCommand
		want    bool
	}{
		{
			name: "absolute fixed completion command",
			command: CompletionCommand{
				Executable: "/opt/prodcaptain/bin/prodcaptain",
				Args:       []string{"step", "complete"},
			},
			want: true,
		},
		{
			name:    "relative executable",
			command: CompletionCommand{Executable: "prodcaptain", Args: []string{"step", "complete"}},
			want:    false,
		},
		{
			name:    "additional argument",
			command: CompletionCommand{Executable: "/opt/prodcaptain/bin/prodcaptain", Args: []string{"step", "complete", "extra"}},
			want:    false,
		},
		{
			name:    "different subcommand",
			command: CompletionCommand{Executable: "/opt/prodcaptain/bin/prodcaptain", Args: []string{"internal", "turn-committed"}},
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.command.Valid(); got != tt.want {
				t.Fatalf("Valid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func envEntry(t *testing.T, env []string, prefix string) string {
	t.Helper()
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, prefix); ok {
			return value
		}
	}
	return ""
}

func TestCompletionCommandShellCommandQuotesExecutablePath(t *testing.T) {
	command := CompletionCommand{
		Executable: "/Applications/ProdCaptain Tools/bin/prodcaptain",
		Args:       []string{"step", "complete"},
	}

	if got, want := command.ShellCommand(), "'/Applications/ProdCaptain Tools/bin/prodcaptain' step complete"; got != want {
		t.Fatalf("ShellCommand() = %q, want %q", got, want)
	}
}

func TestAdaptersEmitCompletionIntegrations(t *testing.T) {
	command := &CompletionCommand{
		Executable: "/Applications/ProdCaptain Tools/bin/prodcaptain",
		Args:       []string{"step", "complete"},
	}

	t.Run("claude preapproves only the quoted exact command and adds stop hook", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		args := (&ClaudeAdapter{}).BuildArgs(&BuildArgsInput{
			Prompt:            "work",
			Context:           ContextInteractive,
			CompletionCommand: command,
		})
		wantCommand := "'/Applications/ProdCaptain Tools/bin/prodcaptain' step complete"
		if !hasFlagValue(args, "--allowedTools", "Bash("+wantCommand+")") {
			t.Fatalf("Claude args do not narrowly allow completion command: %v", args)
		}
		settings := flagValue(t, args, "--settings")
		var decoded struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal([]byte(settings), &decoded); err != nil {
			t.Fatalf("decode Claude settings: %v", err)
		}
		got := decoded.Hooks["Stop"][0].Hooks[0]
		if got.Type != "command" || got.Command != "'/Applications/ProdCaptain Tools/bin/prodcaptain' internal turn-committed" {
			t.Fatalf("Claude Stop hook = %#v", got)
		}
		assertNextCommandPlugin(t, args, "--plugin-dir", "'/Applications/ProdCaptain Tools/bin/prodcaptain' step complete")
	})

	t.Run("codex injects additive turn complete notification without broad approval", func(t *testing.T) {
		realCodexHome := t.TempDir()
		t.Setenv("HOME", t.TempDir())
		t.Setenv("CODEX_HOME", realCodexHome)
		if err := os.WriteFile(filepath.Join(realCodexHome, "config.toml"), []byte("model = \"gpt-5.6-sol\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		adapter := &CodexAdapter{}
		input := &BuildArgsInput{
			Prompt:            "work",
			Context:           ContextInteractive,
			RunID:             "test-run",
			CompletionCommand: command,
		}
		args, err := BuildInvocationArgs(adapter, input)
		if err != nil {
			t.Fatalf("build Codex invocation: %v", err)
		}
		if !hasFlagValue(args, "-c", `notify=["/Applications/ProdCaptain Tools/bin/prodcaptain","internal","turn-committed"]`) {
			t.Fatalf("Codex args do not include notify integration: %v", args)
		}
		for _, arg := range args {
			if strings.Contains(arg, "marketplaces.prodcaptain") || strings.Contains(arg, `plugins."prodcaptain`) {
				t.Fatalf("Codex invocation leaks plugin configuration through ineffective -c overrides: %v", args)
			}
		}
		env, err := SpawnEnvForInvocation(adapter, input)
		if err != nil {
			t.Fatalf("build Codex spawn env: %v", err)
		}
		if home := envEntry(t, env, "CODEX_HOME="); home != "" {
			t.Fatalf("Codex spawn env = %v, want no CODEX_HOME override of %s", env, realCodexHome)
		}
		for _, broad := range []string{"approval_policy=\"never\"", "danger-full-access", "--full-auto"} {
			if strings.Contains(strings.Join(args, " "), broad) {
				t.Fatalf("Codex args contain broad approval %q: %v", broad, args)
			}
		}
	})

}

func TestCommandPluginAdaptersFailWhenCompletionPluginCreationFails(t *testing.T) {
	command := &CompletionCommand{
		Executable: "/opt/prodcaptain/bin/prodcaptain",
		Args:       []string{"step", "complete"},
	}
	for _, test := range []struct {
		name    string
		adapter Adapter
	}{
		{name: "claude", adapter: &ClaudeAdapter{prepareCompletionPlugin: func(CompletionCommand) (string, error) {
			return "", errors.New("cache dir unavailable")
		}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args, err := BuildInvocationArgs(test.adapter, &BuildArgsInput{
				Prompt:            "work",
				Context:           ContextInteractive,
				CompletionCommand: command,
			})
			if err == nil {
				t.Fatalf("BuildInvocationArgs = %v, want error when completion plugin creation fails", args)
			}
			if !strings.Contains(err.Error(), "completion plugin") || !strings.Contains(err.Error(), "cache dir unavailable") {
				t.Fatalf("BuildInvocationArgs error = %v, want descriptive completion plugin error", err)
			}
		})
	}
}

func TestInvalidCompletionDescriptorDoesNotLoosenPermissions(t *testing.T) {
	invalid := &CompletionCommand{
		Executable: "/opt/prodcaptain/bin/prodcaptain",
		Args:       []string{"step", "complete", "; rm -rf /"},
	}
	adapters := []Adapter{
		&ClaudeAdapter{},
		&CodexAdapter{},
	}
	for _, adapter := range adapters {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:            "work",
			Context:           ContextInteractive,
			CompletionCommand: invalid,
		})
		joined := strings.Join(args, " ")
		for _, forbidden := range []string{"--allowedTools", "--allow-tool=shell", "OPENCODE_PERMISSION=", "notify=["} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("%T emitted completion integration for invalid descriptor: %v", adapter, args)
			}
		}
	}
}

func TestHeadlessInvocationDoesNotEmitInteractiveCompletionIntegration(t *testing.T) {
	command := &CompletionCommand{
		Executable: "/opt/prodcaptain/bin/prodcaptain",
		Args:       []string{"step", "complete"},
	}
	adapters := []Adapter{
		&ClaudeAdapter{},
		&CodexAdapter{},
	}
	for _, adapter := range adapters {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:            "work",
			Context:           ContextAutonomousHeadless,
			CompletionCommand: command,
		})
		joined := strings.Join(args, " ")
		for _, forbidden := range []string{"--allowedTools", "--allow-tool=shell", "OPENCODE_PERMISSION=", "notify=[", "--plugin-dir"} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("%T emitted interactive completion integration in headless context: %v", adapter, args)
			}
		}
	}
}

func flagValue(t *testing.T, args []string, flag string) string {
	t.Helper()
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	t.Fatalf("flag %q not found in %v", flag, args)
	return ""
}

func assertNextCommandPlugin(t *testing.T, args []string, flag, command string) {
	t.Helper()
	pluginDir := flagValue(t, args, flag)
	next, err := os.ReadFile(filepath.Join(pluginDir, "commands", "next.md"))
	if err != nil {
		t.Fatalf("read /prodcaptain:next command: %v", err)
	}
	if !strings.Contains(string(next), command) {
		t.Fatalf("/prodcaptain:next command does not route through %q: %s", command, next)
	}
	manifest, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil {
		t.Fatalf("read completion plugin manifest: %v", err)
	}
	var decoded struct {
		Name     string `json:"name"`
		Commands string `json:"commands"`
	}
	if err := json.Unmarshal(manifest, &decoded); err != nil {
		t.Fatalf("decode completion plugin manifest: %v", err)
	}
	if decoded.Name != "prodcaptain" || decoded.Commands != "./commands/" {
		t.Fatalf("completion plugin identity = %#v, want name prodcaptain and ./commands/", decoded)
	}
}
