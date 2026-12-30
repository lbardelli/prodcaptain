package agentcli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegisteredAdaptersImplementTurnDurabilityProbe(t *testing.T) {
	for _, name := range KnownCLIs() {
		adapter, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := adapter.(TurnDurabilityProbe); !ok {
			t.Fatalf("adapter %q does not implement TurnDurabilityProbe", name)
		}
	}
}

// The home's name has pattern characters, which the lookup takes as they are.
func TestClaudeDurabilityProbeFindsCompletedAssistantAfterCheckpoint(t *testing.T) {
	home := filepath.Join(t.TempDir(), `h[o]m*e?\`)
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".claude", "projects", "-repo", "claude-session.jsonl")
	copyFixture(t, "testdata/durability/claude/session.jsonl", path)
	probe := &ClaudeAdapter{}
	checkpoint, err := probe.Checkpoint(context.Background(), "claude-session")
	if err != nil {
		t.Fatal(err)
	}
	appendFixture(t, path, "testdata/durability/claude/intermediate.jsonl")
	appendFixtureAfter(t, path, "testdata/durability/claude/committed.jsonl")
	waitForProbe(t, probe, "claude-session", checkpoint)
}

func TestCodexDurabilityProbeRequiresTaskCompleteAfterCheckpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".codex", "sessions", "2026", "07", "16", "rollout-codex-session.jsonl")
	copyFixture(t, "testdata/durability/codex/session.jsonl", path)
	probe := &CodexAdapter{}
	checkpoint, err := probe.Checkpoint(context.Background(), "codex-session")
	if err != nil {
		t.Fatal(err)
	}
	appendFixture(t, path, "testdata/durability/codex/intermediate.jsonl")
	appendFixtureAfter(t, path, "testdata/durability/codex/committed.jsonl")
	waitForProbe(t, probe, "codex-session", checkpoint)
}

// cursorFixtureReceipt is the acceptance receipt embedded in the committed
// Cursor fixture's persisted completion-client tool result.
const cursorFixtureReceipt = "3f6bb84a-97c5-4a02-b7f1-8a2f4f4e9d1c"

func TestDurabilityProbeHonorsContextWhenNoCommittedTurnAppears(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".claude", "projects", "-repo", "claude-session.jsonl")
	copyFixture(t, "testdata/durability/claude/session.jsonl", path)
	probe := &ClaudeAdapter{}
	checkpoint, err := probe.Checkpoint(context.Background(), "claude-session")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := probe.WaitForCommittedTurn(ctx, "claude-session", checkpoint); err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("WaitForCommittedTurn error = %v, want context deadline", err)
	}
}

func TestCheckpointReportsAbsentSessionStoreAsNotExist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	probes := map[string]TurnDurabilityProbe{
		"claude": &ClaudeAdapter{},
		"codex":  &CodexAdapter{},
	}
	for name, probe := range probes {
		if _, err := probe.Checkpoint(context.Background(), "absent-session"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s Checkpoint error = %v, want fs.ErrNotExist classification for an absent store", name, err)
		}
	}
}

func TestFileCheckpointStartsAtIncompleteTrailingRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	const complete = "{\"type\":\"complete\"}\n"
	if err := os.WriteFile(path, []byte(complete+`{"type":"assistant"`), 0o600); err != nil {
		t.Fatal(err)
	}

	checkpoint, err := fileCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.Offset != int64(len(complete)) {
		t.Fatalf("checkpoint offset = %d, want incomplete record start %d", checkpoint.Offset, len(complete))
	}
}

func TestClaudeDurabilityProbeAcceptsRecordLargerThanFourMiB(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".claude", "projects", "-repo", "claude-session.jsonl")
	copyFixture(t, "testdata/durability/claude/session.jsonl", path)
	probe := &ClaudeAdapter{}
	checkpoint, err := probe.Checkpoint(context.Background(), "claude-session")
	if err != nil {
		t.Fatal(err)
	}
	record := `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":"` +
		strings.Repeat("x", 5*1024*1024) + `"}}` + "\n"
	appendFile(t, path, record)

	waitForProbe(t, probe, "claude-session", checkpoint)
}

func waitForProbe(t *testing.T, probe TurnDurabilityProbe, sessionID string, checkpoint Checkpoint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := probe.WaitForCommittedTurn(ctx, sessionID, checkpoint); err != nil {
		t.Fatalf("WaitForCommittedTurn: %v", err)
	}
}

func appendAfter(t *testing.T, path, content string) {
	t.Helper()
	go func() {
		time.Sleep(30 * time.Millisecond)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = f.WriteString(content)
		_ = f.Close()
	}()
}

func appendFixture(t *testing.T, path, fixture string) {
	t.Helper()
	appendFile(t, path, string(readFixture(t, fixture)))
}

func appendFixtureAfter(t *testing.T, path, fixture string) {
	t.Helper()
	appendAfter(t, path, string(readFixture(t, fixture)))
}

func replaceFixture(t *testing.T, path, fixture string) {
	t.Helper()
	temporary := path + ".replacement"
	if err := os.WriteFile(temporary, readFixture(t, fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, path); err != nil {
		t.Fatal(err)
	}
}

func replaceFixtureAfter(t *testing.T, path, fixture string) {
	t.Helper()
	data := readFixture(t, fixture)
	go func() {
		time.Sleep(30 * time.Millisecond)
		temporary := path + ".replacement"
		if os.WriteFile(temporary, data, 0o600) == nil {
			_ = os.Rename(temporary, path)
		}
	}()
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func copyFixture(t *testing.T, fixture, destination string) {
	t.Helper()
	data := readFixture(t, fixture)
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
