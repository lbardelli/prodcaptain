package agentcli

import (
	"prodcaptain/internal/engine/model"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestRegistry(t *testing.T) {
	t.Run("resolves known CLI claude", func(t *testing.T) {
		adapter, err := Get("claude")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if adapter == nil {
			t.Fatal("expected non-nil adapter")
		}
	})

	t.Run("resolves known CLI codex", func(t *testing.T) {
		adapter, err := Get("codex")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if adapter == nil {
			t.Fatal("expected non-nil adapter")
		}
	})

	t.Run("returns error for unknown CLI", func(t *testing.T) {
		_, err := Get("unknown")
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "unknown CLI adapter") {
			t.Fatalf("expected 'unknown CLI adapter' error, got: %v", err)
		}
	})

	t.Run("KnownCLIs returns all registered names", func(t *testing.T) {
		names := KnownCLIs()
		if len(names) != 2 {
			t.Fatalf("expected 2 known CLIs, got %d: %v", len(names), names)
		}
		found := map[string]bool{}
		for _, name := range names {
			found[name] = true
		}
		if !found["claude"] {
			t.Fatal("expected 'claude' in known CLIs")
		}
		if !found["codex"] {
			t.Fatal("expected 'codex' in known CLIs")
		}
	})
}

func TestClaudeAdapter(t *testing.T) {
	adapter := &ClaudeAdapter{}

	t.Run("fresh headless with session-id", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "do something",
			SessionID: "uuid-123",
			Context:   ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--session-id", "uuid-123", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("fresh interactive with session-id", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "review code",
			SessionID: "uuid-456",
			Context:   ContextInteractive,
		})
		expected := []string{"claude", "--session-id", "uuid-456", "--", "review code"}
		assertArgs(t, expected, args)
	})

	t.Run("fresh headless without session-id", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("permission mode matrix", func(t *testing.T) {
		for _, tc := range []struct {
			context InvocationContext
			want    []string
		}{
			{ContextInteractive, []string{"", "", ""}},
			{ContextAutonomousHeadless, []string{"acceptEdits", "acceptEdits", "bypassPermissions"}},
			{ContextAutonomousInteractive, []string{"acceptEdits", "acceptEdits", "auto"}},
		} {
			for i, mode := range []model.AutonomousPermissionMode{"", model.PermissionModeConservative, model.PermissionModeYOLO} {
				t.Run(string(tc.context)+"/"+string(mode), func(t *testing.T) {
					args, err := adapter.BuildArgsWithError(&BuildArgsInput{Context: tc.context, PermissionMode: mode, Prompt: "do something"})
					if err != nil {
						t.Fatal(err)
					}
					want := []string{"claude"}
					if tc.want[i] != "" {
						want = append(want, "--permission-mode", tc.want[i])
					}
					if tc.context.IsHeadless() {
						want = append(want, "-p", "--output-format", "stream-json", "--verbose")
					}
					want = append(want, "--", "do something")
					assertArgs(t, want, args)
				})
			}
		}
	})

	t.Run("yolo autonomous-interactive resume uses auto", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{Context: ContextAutonomousInteractive, PermissionMode: "yolo", Resume: true, SessionID: "id", Prompt: "continue"})
		assertArgs(t, []string{"claude", "--resume", "id", "--permission-mode", "auto", "--", "continue"}, args)
	})

	t.Run("yolo auto keeps clarification questions blocked", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{Context: ContextAutonomousInteractive, PermissionMode: "yolo", DisallowedTools: []string{"AskUserQuestion"}})
		assertArgs(t, []string{"claude", "--permission-mode", "auto", "--disallowedTools", "AskUserQuestion"}, args)
	})

	t.Run("resume headless uses --resume", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue",
			SessionID: "session-abc",
			Resume:    true,
			Context:   ContextAutonomousHeadless,
		})
		// --session-id is reserved for fresh sessions — Claude CLI rejects it
		// for existing session IDs. Use --resume for headless continuations too.
		expected := []string{"claude", "--resume", "session-abc", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "continue"}
		assertArgs(t, expected, args)
	})

	t.Run("resume interactive", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue review",
			SessionID: "session-abc",
			Resume:    true,
			Context:   ContextInteractive,
		})
		expected := []string{"claude", "--resume", "session-abc", "--", "continue review"}
		assertArgs(t, expected, args)
	})

	t.Run("model override", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Model:   "opus",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--model", "opus", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("resume drops model flag", func(t *testing.T) {
		// A Claude session keeps the model it was started with; passing
		// --model on resume would be at best ignored and at worst rejected,
		// so the adapter must omit it even when Model is set on the input.
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue",
			SessionID: "session-abc",
			Resume:    true,
			Model:     "sonnet",
			Context:   ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--resume", "session-abc", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "continue"}
		assertArgs(t, expected, args)
	})

	t.Run("resume headless with disallowed tools", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:          "continue",
			SessionID:       "session-abc",
			Resume:          true,
			Context:         ContextAutonomousHeadless,
			DisallowedTools: []string{"AskUserQuestion"},
		})
		// --disallowedTools is compatible with --resume; both flags coexist on
		// autonomous resume steps.
		expected := []string{"claude", "--resume", "session-abc", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--disallowedTools", "AskUserQuestion", "--", "continue"}
		assertArgs(t, expected, args)
	})

	t.Run("effort level specified", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Effort:  "high",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--effort", "high", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("effort level not specified", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		for _, a := range args {
			if a == "--effort" {
				t.Fatalf("did not expect --effort when Effort is empty, got %v", args)
			}
		}
	})

	t.Run("effort with model", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Model:   "opus",
			Effort:  "low",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--model", "opus", "--effort", "low", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("supports system prompt", func(t *testing.T) {
		if !adapter.SupportsSystemPrompt() {
			t.Fatal("expected Claude adapter to support system prompt")
		}
	})

	t.Run("interactive with system prompt emits --append-system-prompt", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			SystemPrompt: "you are helpful",
			SessionID:    "uuid-789",
			Context:      ContextInteractive,
		})
		expected := []string{"claude", "--session-id", "uuid-789", "--append-system-prompt", "you are helpful"}
		assertArgs(t, expected, args)
	})

	t.Run("system prompt with autonomous prompt emits both", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:       "do something",
			SystemPrompt: "extra context",
			SessionID:    "uuid-abc",
			Context:      ContextAutonomousHeadless,
		})
		expected := []string{"claude", "--session-id", "uuid-abc", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--append-system-prompt", "extra context", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("disallowed tools emits --disallowedTools flags", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:          "do something",
			Context:         ContextAutonomousHeadless,
			DisallowedTools: []string{"AskUserQuestion"},
		})
		expected := []string{"claude", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--disallowedTools", "AskUserQuestion", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("multiple disallowed tools", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:          "do something",
			Context:         ContextAutonomousHeadless,
			DisallowedTools: []string{"AskUserQuestion", "WebSearch"},
		})
		expected := []string{"claude", "--permission-mode", "acceptEdits", "-p", "--output-format", "stream-json", "--verbose", "--disallowedTools", "AskUserQuestion", "--disallowedTools", "WebSearch", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("no disallowed tools omits flag", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		for _, a := range args {
			if a == "--disallowedTools" {
				t.Fatalf("did not expect --disallowedTools when DisallowedTools is empty, got %v", args)
			}
		}
	})

	t.Run("no system prompt omits flag", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		for _, a := range args {
			if a == "--append-system-prompt" {
				t.Fatalf("did not expect --append-system-prompt when SystemPrompt is empty, got %v", args)
			}
		}
	})

	t.Run("discover session ID returns preset", func(t *testing.T) {
		id := adapter.DiscoverSessionID(&DiscoverOptions{
			PresetID: "preset-123",
		})
		if id != "preset-123" {
			t.Fatalf("expected 'preset-123', got %q", id)
		}
	})

	t.Run("discover session ID returns empty when no preset", func(t *testing.T) {
		id := adapter.DiscoverSessionID(&DiscoverOptions{})
		if id != "" {
			t.Fatalf("expected empty string, got %q", id)
		}
	})
}

func TestCodexAdapter(t *testing.T) {
	adapter := &CodexAdapter{}

	t.Run("fresh headless", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "--json", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("yolo autonomous uses danger full access sandbox", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:         "do something",
			Context:        ContextAutonomousHeadless,
			PermissionMode: "yolo",
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "danger-full-access", "exec", "--skip-git-repo-check", "--json", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("yolo interactive does not loosen permissions", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:         "review code",
			Context:        ContextInteractive,
			PermissionMode: "yolo",
		})
		for i, a := range args {
			if a == "--sandbox" && i+1 < len(args) && args[i+1] == "danger-full-access" {
				t.Fatalf("did not expect danger-full-access sandbox for interactive mode, got %v", args)
			}
		}
	})

	t.Run("yolo autonomous-interactive uses danger-full-access sandbox", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:         "do something",
			Context:        ContextAutonomousInteractive,
			PermissionMode: "yolo",
		})
		if !hasFlagValue(args, "--sandbox", "danger-full-access") {
			t.Fatalf("expected --sandbox danger-full-access in autonomous-interactive yolo args, got %v", args)
		}
		if containsString(args, "--skip-git-repo-check") {
			t.Fatalf("did not expect --skip-git-repo-check without exec subcommand, got %v", args)
		}
	})

	t.Run("fresh interactive", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "review code",
			Context: ContextInteractive,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--no-alt-screen", "--", "review code"}
		assertArgs(t, expected, args)
	})

	t.Run("resume headless", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue",
			SessionID: "thread-abc",
			Context:   ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "resume", "--json", "--", "thread-abc", "continue"}
		assertArgs(t, expected, args)
	})

	t.Run("resume interactive", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue review",
			SessionID: "thread-abc",
			Context:   ContextInteractive,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "resume", "--no-alt-screen", "--", "thread-abc", "continue review"}
		assertArgs(t, expected, args)
	})

	t.Run("resume interactive normalizes legacy rollout session IDs", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue review",
			SessionID: "rollout-2026-05-03T22-18-42-019df0c7-daf4-7120-b587-0731815d36cb",
			Context:   ContextInteractive,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "resume", "--no-alt-screen", "--", "019df0c7-daf4-7120-b587-0731815d36cb", "continue review"}
		assertArgs(t, expected, args)
	})

	t.Run("model override headless", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Model:   "o3",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "--json", "-m", "o3", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("model override interactive", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "review",
			Model:   "o3",
			Context: ContextInteractive,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--no-alt-screen", "-m", "o3", "--", "review"}
		assertArgs(t, expected, args)
	})

	t.Run("resume keeps model flag", func(t *testing.T) {
		// Codex resumes with its current default model when -m is omitted, so
		// keep the workflow/profile model on resume to avoid model drift.
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue",
			SessionID: "thread-abc",
			Model:     "o3",
			Context:   ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "resume", "--json", "-m", "o3", "--", "thread-abc", "continue"}
		assertArgs(t, expected, args)
	})

	t.Run("resume interactive keeps model flag", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue review",
			SessionID: "thread-abc",
			Model:     "gpt-5.4-mini",
			Context:   ContextInteractive,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "resume", "--no-alt-screen", "-m", "gpt-5.4-mini", "--", "thread-abc", "continue review"}
		assertArgs(t, expected, args)
	})

	t.Run("resume headless keeps effort config", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue",
			SessionID: "thread-abc",
			Effort:    "low",
			Context:   ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "resume", "--json", "-c", `model_reasoning_effort="low"`, "--", "thread-abc", "continue"}
		assertArgs(t, expected, args)
	})

	t.Run("effort level specified headless", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Effort:  "medium",
			Context: ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "--json", "-c", `model_reasoning_effort="medium"`, "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("effort level specified interactive", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt: "review",
			Effort: "high",
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--no-alt-screen", "-c", `model_reasoning_effort="high"`, "--", "review"}
		assertArgs(t, expected, args)
	})

	t.Run("resume interactive keeps effort config", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:    "continue review",
			SessionID: "thread-abc",
			Effort:    "medium",
			Context:   ContextInteractive,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "resume", "--no-alt-screen", "-c", `model_reasoning_effort="medium"`, "--", "thread-abc", "continue review"}
		assertArgs(t, expected, args)
	})

	t.Run("effort level not specified", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		for _, a := range args {
			if a == "--effort" {
				t.Fatalf("did not expect --effort when Effort is empty, got %v", args)
			}
		}
	})

	t.Run("does not support system prompt", func(t *testing.T) {
		if adapter.SupportsSystemPrompt() {
			t.Fatal("expected Codex adapter to not support system prompt")
		}
	})

	t.Run("ignores system prompt field", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:       "do something",
			SystemPrompt: "should be ignored",
			Context:      ContextAutonomousHeadless,
		})
		expected := []string{"codex", "-c", "check_for_update_on_startup=false", "--sandbox", "workspace-write", "exec", "--skip-git-repo-check", "--json", "--", "do something"}
		assertArgs(t, expected, args)
	})

	t.Run("interactive does not include skip git repo check", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "review",
			Context: ContextInteractive,
		})
		if containsString(args, "--skip-git-repo-check") {
			t.Fatalf("did not expect --skip-git-repo-check for interactive mode, got %v", args)
		}
	})

	t.Run("interactive always includes --no-alt-screen", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "review",
			Context: ContextInteractive,
		})
		found := false
		for _, a := range args {
			if a == "--no-alt-screen" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected --no-alt-screen for interactive mode, got %v", args)
		}
	})

	t.Run("headless does not include --no-alt-screen", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "do something",
			Context: ContextAutonomousHeadless,
		})
		for _, a := range args {
			if a == "--no-alt-screen" {
				t.Fatalf("did not expect --no-alt-screen for autonomous mode, got %v", args)
			}
		}
	})

	t.Run("interactive does not include permission bypass flags", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:  "review",
			Context: ContextInteractive,
		})
		for i, a := range args {
			if a == "-a" && i+1 < len(args) && args[i+1] == "never" {
				t.Fatalf("did not expect -a never for interactive mode, got %v", args)
			}
			if a == "--dangerously-bypass-approvals-and-sandbox" {
				t.Fatalf("did not expect sandbox bypass for interactive mode, got %v", args)
			}
		}
	})

	t.Run("codex ignores DisallowedTools", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{
			Prompt:          "do something",
			Context:         ContextAutonomousHeadless,
			DisallowedTools: []string{"AskUserQuestion"},
		})
		for _, a := range args {
			if a == "--disallowedTools" {
				t.Fatalf("did not expect --disallowedTools for codex, got %v", args)
			}
		}
	})

	t.Run("discover headless session from JSONL", func(t *testing.T) {
		output := `{"type":"thread.started","thread_id":"thread-xyz-123"}
{"type":"message","content":"hello"}`
		id := adapter.DiscoverSessionID(&DiscoverOptions{
			ProcessOutput: output,
			Headless:      true,
		})
		if id != "thread-xyz-123" {
			t.Fatalf("expected 'thread-xyz-123', got %q", id)
		}
	})

	t.Run("discover headless session prefers JSONL over preset", func(t *testing.T) {
		output := `{"type":"thread.started","thread_id":"019df0cd-7acc-7813-9c4e-180741b19f5f"}`
		id := adapter.DiscoverSessionID(&DiscoverOptions{
			ProcessOutput: output,
			PresetID:      "rollout-2026-05-03T22-18-42-019df0c7-daf4-7120-b587-0731815d36cb",
			Headless:      true,
		})
		if id != "019df0cd-7acc-7813-9c4e-180741b19f5f" {
			t.Fatalf("expected JSONL thread id, got %q", id)
		}
	})

	t.Run("discover headless session returns empty for no thread.started", func(t *testing.T) {
		output := `{"type":"message","content":"hello"}`
		id := adapter.DiscoverSessionID(&DiscoverOptions{
			ProcessOutput: output,
			Headless:      true,
		})
		if id != "" {
			t.Fatalf("expected empty string, got %q", id)
		}
	})

	t.Run("discover headless session returns empty for empty output", func(t *testing.T) {
		id := adapter.DiscoverSessionID(&DiscoverOptions{
			ProcessOutput: "",
			Headless:      true,
		})
		if id != "" {
			t.Fatalf("expected empty string, got %q", id)
		}
	})

	t.Run("matches interactive session cwd from payload metadata", func(t *testing.T) {
		sessionFile := filepath.Join(t.TempDir(), "session.jsonl")
		cwd := "/repo/worktree"
		data := `{"type":"session_meta","payload":{"id":"session-abc","cwd":"/repo/worktree"}}` + "\n"
		if err := os.WriteFile(sessionFile, []byte(data), 0o600); err != nil {
			t.Fatalf("write session fixture: %v", err)
		}

		if !matchesSessionCwd(sessionFile, cwd) {
			t.Fatal("expected session_meta payload cwd to match")
		}
	})

	t.Run("discover interactive session returns session_meta id", func(t *testing.T) {
		fakeHome := t.TempDir()
		cwd := t.TempDir()
		canonCwd, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}

		origHome := os.Getenv("HOME")
		origCwd, _ := os.Getwd()
		t.Cleanup(func() {
			os.Setenv("HOME", origHome)
			_ = os.Chdir(origCwd)
		})
		os.Setenv("HOME", fakeHome)
		if err := os.Chdir(canonCwd); err != nil {
			t.Fatalf("chdir: %v", err)
		}

		sessionDir := filepath.Join(fakeHome, ".codex", "sessions", "2026", "05", "03")
		if err := os.MkdirAll(sessionDir, 0o700); err != nil {
			t.Fatalf("mkdir session dir: %v", err)
		}
		sessionFile := filepath.Join(sessionDir, "rollout-2026-05-03T22-18-42-019df0c7-daf4-7120-b587-0731815d36cb.jsonl")
		data := fmt.Sprintf(`{"type":"session_meta","payload":{"id":"019df0c7-daf4-7120-b587-0731815d36cb","cwd":%q}}`, canonCwd) + "\n"
		if err := os.WriteFile(sessionFile, []byte(data), 0o600); err != nil {
			t.Fatalf("write session fixture: %v", err)
		}

		id := adapter.DiscoverSessionID(&DiscoverOptions{
			SpawnTime: time.Now().Add(-time.Second),
			Headless:  false,
		})
		if id != "019df0c7-daf4-7120-b587-0731815d36cb" {
			t.Fatalf("expected session_meta id, got %q", id)
		}
	})

	t.Run("discover interactive session skips newer sub-agent sessions", func(t *testing.T) {
		fakeHome := t.TempDir()
		cwd := t.TempDir()
		canonCwd, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}

		origHome := os.Getenv("HOME")
		origCwd, _ := os.Getwd()
		t.Cleanup(func() {
			os.Setenv("HOME", origHome)
			_ = os.Chdir(origCwd)
		})
		os.Setenv("HOME", fakeHome)
		if err := os.Chdir(canonCwd); err != nil {
			t.Fatalf("chdir: %v", err)
		}

		sessionDir := filepath.Join(fakeHome, ".codex", "sessions", "2026", "10", "09")
		if err := os.MkdirAll(sessionDir, 0o700); err != nil {
			t.Fatalf("mkdir session dir: %v", err)
		}
		const leadID = "01a11e8c-aea3-7f60-b2fe-45d12021735d"
		leadFile := filepath.Join(sessionDir, "rollout-2026-10-09T10-00-00-"+leadID+".jsonl")
		leadData := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`, leadID, canonCwd) + "\n"
		if err := os.WriteFile(leadFile, []byte(leadData), 0o600); err != nil {
			t.Fatalf("write lead fixture: %v", err)
		}
		for name, meta := range map[string]string{
			"01a11e8c-c1d3-7dd1-b9ec-bc014efd3f4c": fmt.Sprintf(`"parent_thread_id":%q,"source":{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1}}}`, leadID, leadID),
			"01a11e8c-d000-7dd1-b9ec-bc014efd3f4c": fmt.Sprintf(`"parent_thread_id":%q,"forked_from_id":%q`, leadID, leadID),
		} {
			childFile := filepath.Join(sessionDir, "rollout-2026-10-09T10-00-05-"+name+".jsonl")
			childData := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,%s}}`, name, canonCwd, meta) + "\n"
			if err := os.WriteFile(childFile, []byte(childData), 0o600); err != nil {
				t.Fatalf("write child fixture: %v", err)
			}
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(childFile, later, later); err != nil {
				t.Fatalf("chtimes child fixture: %v", err)
			}
		}

		id := adapter.DiscoverSessionID(&DiscoverOptions{
			SpawnTime: time.Now().Add(-time.Second),
			Headless:  false,
		})
		if id != leadID {
			t.Fatalf("expected lead session %q, got %q", leadID, id)
		}
	})

	t.Run("discover interactive session accepts a newer user fork", func(t *testing.T) {
		fakeHome := t.TempDir()
		cwd := t.TempDir()
		canonCwd, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}

		origHome := os.Getenv("HOME")
		origCwd, _ := os.Getwd()
		t.Cleanup(func() {
			os.Setenv("HOME", origHome)
			_ = os.Chdir(origCwd)
		})
		os.Setenv("HOME", fakeHome)
		if err := os.Chdir(canonCwd); err != nil {
			t.Fatalf("chdir: %v", err)
		}

		sessionDir := filepath.Join(fakeHome, ".codex", "sessions", "2026", "10", "09")
		if err := os.MkdirAll(sessionDir, 0o700); err != nil {
			t.Fatalf("mkdir session dir: %v", err)
		}
		const originalID = "01a11e8c-aea3-7f60-b2fe-45d12021735d"
		const forkID = "01a11e8c-e000-7dd1-b9ec-bc014efd3f4c"
		originalFile := filepath.Join(sessionDir, "rollout-2026-10-09T10-00-00-"+originalID+".jsonl")
		originalData := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`, originalID, canonCwd) + "\n"
		if err := os.WriteFile(originalFile, []byte(originalData), 0o600); err != nil {
			t.Fatalf("write original fixture: %v", err)
		}
		forkFile := filepath.Join(sessionDir, "rollout-2026-10-09T10-00-05-"+forkID+".jsonl")
		forkData := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"forked_from_id":%q}}`, forkID, canonCwd, originalID) + "\n"
		if err := os.WriteFile(forkFile, []byte(forkData), 0o600); err != nil {
			t.Fatalf("write fork fixture: %v", err)
		}
		later := time.Now().Add(time.Minute)
		if err := os.Chtimes(forkFile, later, later); err != nil {
			t.Fatalf("chtimes fork fixture: %v", err)
		}

		id := adapter.DiscoverSessionID(&DiscoverOptions{
			SpawnTime: time.Now().Add(-time.Second),
			Headless:  false,
		})
		if id != forkID {
			t.Fatalf("expected user fork %q, got %q", forkID, id)
		}
	})

	t.Run("implements OutputFilter interface", func(t *testing.T) {
		var a Adapter = adapter
		if _, ok := a.(OutputFilter); !ok {
			t.Fatal("expected CodexAdapter to implement OutputFilter")
		}
	})

	t.Run("FilterOutput extracts agent message text from JSONL", func(t *testing.T) {
		output := `{"type":"thread.started","thread_id":"019dc6a3-68a4-7751-8c3a-43c3c84a24ba"}` + "\n" +
			`{"type":"turn.started"}` + "\n" +
			`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"codex headless smoke ok."}}` + "\n" +
			`{"type":"turn.completed","usage":{"input_tokens":2521,"cached_input_tokens":2432,"output_tokens":3,"reasoning_output_tokens":19}}` + "\n"
		got := adapter.FilterOutput(output)
		if got != "codex headless smoke ok." {
			t.Fatalf("expected filtered Codex response, got %q", got)
		}
	})

	t.Run("FilterOutput extracts codex error events", func(t *testing.T) {
		output := `{"type":"thread.started","thread_id":"019dc6bc-d6c4-7a13-bd75-6aab9fd8b457"}` + "\n" +
			`{"type":"turn.started"}` + "\n" +
			`{"type":"error","message":"You've hit your usage limit."}` + "\n" +
			`{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}` + "\n"
		got := adapter.FilterOutput(output)
		if got != "You've hit your usage limit." {
			t.Fatalf("expected filtered Codex error, got %q", got)
		}
	})

	t.Run("WrapStdout filters JSONL to plain text", func(t *testing.T) {
		var buf bytes.Buffer
		w := adapter.WrapStdout(&buf)
		input := `{"type":"thread.started","thread_id":"019dc6a3-68a4-7751-8c3a-43c3c84a24ba"}` + "\n" +
			`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"codex headless smoke ok."}}` + "\n" +
			`{"type":"turn.completed","usage":{"input_tokens":2521}}` + "\n"
		if _, err := w.Write([]byte(input)); err != nil {
			t.Fatalf("unexpected write error: %v", err)
		}
		if got := buf.String(); got != "codex headless smoke ok." {
			t.Fatalf("expected filtered Codex response, got %q", got)
		}
	})

	t.Run("implements StderrWrapper interface", func(t *testing.T) {
		var a Adapter = adapter
		if _, ok := a.(StderrWrapper); !ok {
			t.Fatal("expected CodexAdapter to implement StderrWrapper")
		}
	})

	t.Run("WrapStderr suppresses rollout recording warning", func(t *testing.T) {
		var buf bytes.Buffer
		w := adapter.WrapStderr(&buf)
		input := "debug: kept\n" +
			"Reading additional input from stdin...\n" +
			"2026-04-25T21:54:58.585861Z ERROR codex_core::session: failed to record rollout items: thread 019dc6a3-68a4-7751-8c3a-43c3c84a24ba not found\n" +
			"fatal: kept\n"
		if _, err := w.Write([]byte(input)); err != nil {
			t.Fatalf("unexpected write error: %v", err)
		}
		if got := buf.String(); got != "debug: kept\nfatal: kept\n" {
			t.Fatalf("expected rollout warning filtered from live stderr, got %q", got)
		}
	})

	t.Run("WrapStderr preserves apply_patch verification diagnostics", func(t *testing.T) {
		var buf bytes.Buffer
		w := adapter.WrapStderr(&buf)
		input := "debug: kept\n" +
			"2026-04-26T01:38:46.042347Z ERROR codex_core::tools::router: error=apply_patch verification failed: Failed to find expected lines in /repo/src/core/run-executor-helpers.ts:\n" +
			"  effectiveBaseBranch: string;\n" +
			"}\n" +
			"fatal: kept\n"
		if _, err := w.Write([]byte(input)); err != nil {
			t.Fatalf("unexpected write error: %v", err)
		}
		if got := buf.String(); got != input {
			t.Fatalf("expected apply_patch diagnostic to remain in live stderr, got %q", got)
		}
	})

	t.Run("rollout recording error is ignored after completed headless turn", func(t *testing.T) {
		stdout := `{"type":"turn.completed","usage":{"input_tokens":2521}}` + "\n"
		stderr := "Reading additional input from stdin...\n2026-04-25T21:54:58.585861Z ERROR codex_core::session: failed to record rollout items: thread 019dc6a3-68a4-7751-8c3a-43c3c84a24ba not found"
		exitCode, filteredStderr := adapter.FilterHeadlessResult(1, stdout, stderr)
		if exitCode != 0 {
			t.Fatalf("expected exit code normalized to 0, got %d", exitCode)
		}
		if filteredStderr != "" {
			t.Fatalf("expected stderr to be filtered, got %q", filteredStderr)
		}
	})

	t.Run("apply_patch verification diagnostic is ignored after successful headless turn", func(t *testing.T) {
		stdout := `{"type":"turn.completed","usage":{"input_tokens":2521}}` + "\n"
		stderr := "2026-04-26T01:38:46.042347Z ERROR codex_core::tools::router: error=apply_patch verification failed: Failed to find expected lines in /repo/src/core/run-executor-helpers.ts:\n" +
			"  effectiveBaseBranch: string;\n" +
			"}"
		exitCode, filteredStderr := adapter.FilterHeadlessResult(0, stdout, stderr)
		if exitCode != 0 {
			t.Fatalf("expected exit code to remain 0, got %d", exitCode)
		}
		if filteredStderr != "" {
			t.Fatalf("expected apply_patch diagnostic to be filtered, got %q", filteredStderr)
		}
	})

	t.Run("apply_patch verification diagnostic is preserved when headless turn fails", func(t *testing.T) {
		stdout := `{"type":"turn.failed","error":{"message":"failed"}}` + "\n"
		stderr := "2026-04-26T01:38:46.042347Z ERROR codex_core::tools::router: error=apply_patch verification failed: Failed to find expected lines in /repo/src/core/run-executor-helpers.ts:\n" +
			"  effectiveBaseBranch: string;\n" +
			"}"
		exitCode, filteredStderr := adapter.FilterHeadlessResult(1, stdout, stderr)
		if exitCode != 1 {
			t.Fatalf("expected exit code to remain 1, got %d", exitCode)
		}
		if filteredStderr != stderr {
			t.Fatalf("expected apply_patch diagnostic to remain on failure, got %q", filteredStderr)
		}
	})

	t.Run("ignored diagnostics do not hide failure without completed turn", func(t *testing.T) {
		stderr := "Reading additional input from stdin...\ncodex_core::session: failed to record rollout items: thread 019dc6a3-68a4-7751-8c3a-43c3c84a24ba not found"
		exitCode, filteredStderr := adapter.FilterHeadlessResult(1, "", stderr)
		if exitCode != 1 {
			t.Fatalf("expected exit code to remain 1, got %d", exitCode)
		}
		if filteredStderr != "" {
			t.Fatalf("expected ignored stderr diagnostics to be filtered, got %q", filteredStderr)
		}
	})

	t.Run("rollout recording error does not hide unrelated stderr", func(t *testing.T) {
		stdout := `{"type":"turn.completed","usage":{"input_tokens":2521}}` + "\n"
		stderr := "codex_core::session: failed to record rollout items: thread missing not found\nfatal: unrelated"
		exitCode, filteredStderr := adapter.FilterHeadlessResult(1, stdout, stderr)
		if exitCode != 1 {
			t.Fatalf("expected exit code to remain 1 with unrelated stderr, got %d", exitCode)
		}
		if filteredStderr != "fatal: unrelated" {
			t.Fatalf("expected unrelated stderr to remain, got %q", filteredStderr)
		}
	})
}

func TestCodexDiscoveryExcludesCalledChild(t *testing.T) {
	for _, metadataID := range []bool{true, false} {
		t.Run(fmt.Sprintf("metadata ID %t", metadataID), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			spawnTime := time.Now().Add(-10 * time.Second)
			ids := []string{"019df0c7-daf4-7120-b587-0731815d36cb", "019df0c7-daf4-7120-b587-0731815d36cc"}
			dir := filepath.Join(home, ".codex", "sessions", "2026", "10", "10")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for i, id := range ids {
				path := filepath.Join(dir, "rollout-2026-10-10T12-00-00-"+id+".jsonl")
				payload := map[string]string{"cwd": cwd}
				if metadataID {
					payload["id"] = id
				}
				data, err := json.Marshal(map[string]any{"type": "session_meta", "payload": payload})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
				modTime := spawnTime.Add(time.Duration(i+1) * time.Second)
				if err := os.Chtimes(path, modTime, modTime); err != nil {
					t.Fatal(err)
				}
			}
			got := (&CodexAdapter{}).DiscoverSessionID(&DiscoverOptions{
				SpawnTime: spawnTime, ExcludeSessionIDs: []string{ids[1]},
			})
			if diff := cmp.Diff(ids[0], got); diff != "" {
				t.Fatalf("session ID mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

type errorWriter struct {
	err error
}

func (w errorWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestSpawnEnvForInvocationDefaultsToNil(t *testing.T) {
	adapter, err := Get("codex")
	if err != nil {
		t.Fatal(err)
	}
	env, err := SpawnEnvForInvocation(adapter, &BuildArgsInput{Context: ContextInteractive})
	if err != nil || env != nil {
		t.Fatalf("SpawnEnvForInvocation(codex) = %v, %v; want nil, nil", env, err)
	}
}

func TestClaudeHeadlessSpawnEnvironment(t *testing.T) {
	adapter := &ClaudeAdapter{}
	for _, tt := range []struct {
		name       string
		timeout    string
		background string
		want       []string
	}{
		{name: "default timeout", want: []string{"DISABLE_UPDATES=1", "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1", "BASH_DEFAULT_TIMEOUT_MS=600000"}},
		{name: "inherited timeout", timeout: "900000", want: []string{"DISABLE_UPDATES=1", "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1"}},
		{name: "override background setting", background: "0", want: []string{"DISABLE_UPDATES=1", "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1", "BASH_DEFAULT_TIMEOUT_MS=600000"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.timeout != "" {
				t.Setenv("BASH_DEFAULT_TIMEOUT_MS", tt.timeout)
			} else {
				unsetTestEnv(t, "BASH_DEFAULT_TIMEOUT_MS")
			}
			t.Setenv("CLAUDE_CODE_DISABLE_BACKGROUND_TASKS", tt.background)
			env, err := SpawnEnvForInvocation(adapter, &BuildArgsInput{Context: ContextAutonomousHeadless})
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, env); diff != "" {
				t.Fatalf("headless env mismatch (-want +got):\n%s", diff)
			}
			if got := os.Getenv("CLAUDE_CODE_DISABLE_BACKGROUND_TASKS"); got != tt.background {
				t.Fatalf("runner background setting changed to %q", got)
			}
			if got := os.Getenv("BASH_DEFAULT_TIMEOUT_MS"); got != tt.timeout {
				t.Fatalf("runner timeout changed to %q", got)
			}
		})
	}
}

func TestClaudeInteractiveSpawnEnvironment(t *testing.T) {
	t.Setenv("BASH_DEFAULT_TIMEOUT_MS", "900000")
	for _, context := range []InvocationContext{ContextInteractive, ContextAutonomousInteractive} {
		// Only the update-disabling setting, which every Claude child gets
		// (ADR-015).
		env, err := SpawnEnvForInvocation(&ClaudeAdapter{}, &BuildArgsInput{Context: context})
		if err != nil || !slices.Equal(env, []string{"DISABLE_UPDATES=1"}) {
			t.Fatalf("%s env = %v, %v; want only DISABLE_UPDATES=1", context, env, err)
		}
	}
}

func TestOtherAdaptersDoNotContributeClaudeHeadlessEnvironment(t *testing.T) {
	for _, name := range []string{"codex"} {
		t.Run(name, func(t *testing.T) {
			adapter, err := Get(name)
			if err != nil {
				t.Fatal(err)
			}
			env, err := SpawnEnvForInvocation(adapter, &BuildArgsInput{Context: ContextAutonomousHeadless})
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range env {
				if strings.HasPrefix(entry, "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=") || strings.HasPrefix(entry, "BASH_DEFAULT_TIMEOUT_MS=") {
					t.Fatalf("%s contributed Claude setting %q", name, entry)
				}
			}
		})
	}
}

func TestClaudeAdapterDropsEnclosingSessionEnv(t *testing.T) {
	adapter, err := Get("claude")
	if err != nil {
		t.Fatalf("get claude adapter: %v", err)
	}
	got := DropSpawnEnvVars(adapter)
	want := []string{"CLAUDECODE",
		"CLAUDE_CODE_SESSION_ATTENDED",
		"CLAUDE_EFFORT", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID"}
	assertArgs(t, want, got)
}

func TestDropSpawnEnvVarsDefaultsToNil(t *testing.T) {
	adapter, err := Get("codex")
	if err != nil {
		t.Fatalf("get codex adapter: %v", err)
	}
	if got := DropSpawnEnvVars(adapter); got != nil {
		t.Fatalf("DropSpawnEnvVars(codex) = %v, want nil", got)
	}
}

func assertArgs(t *testing.T, expected, actual []string) {
	t.Helper()
	if len(expected) != len(actual) {
		t.Fatalf("expected args %v, got %v", expected, actual)
	}
	for i := range expected {
		if expected[i] != actual[i] {
			t.Fatalf("arg[%d]: expected %q, got %q (full: %v)", i, expected[i], actual[i], actual)
		}
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func hasFlagValue(values []string, flag, value string) bool {
	for i, v := range values {
		if v == flag && i+1 < len(values) && values[i+1] == value {
			return true
		}
	}
	return false
}

func unsetTestEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

// #198: an agent step is granted only the runner commands it needs: no grant
// covers `prodcaptain profile`, so no agent adds a check to a profile, as none
// approves a gate or answers a question.
func TestNoRunnerCommandEditsTheProfile(t *testing.T) {
	t.Parallel()
	for kind := RunnerCommandKind(0); ; kind++ {
		c := RunnerCommand{Kind: kind, Executable: "/usr/local/bin/prodcaptain"}
		args := c.Args()
		if args == nil {
			if kind == 0 {
				t.Fatal("no runner command kind")
			}
			break
		}
		for _, banned := range []string{"profile", "approve", "answer"} {
			if args[0] == banned || strings.Contains(c.claudeRule(), " "+banned) {
				t.Errorf("runner command %d grants %q (%s)", kind, banned, c.claudeRule())
			}
		}
	}
}
