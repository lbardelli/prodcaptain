package agentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/engine/model"
)

func TestReadCodexContextTolerantReading(t *testing.T) {
	start := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	usage := func(id string, n int64) string {
		return `{"timestamp":"2026-10-18T12:00:00Z","type":"token_usage_record","payload":{"thread_id":"session","response_id":"` + id + `","usage":{"input_tokens":` + strconv.FormatInt(n, 10) + `}}}`
	}
	t.Run("line larger than the stream scanner limit", func(t *testing.T) {
		huge := `{"timestamp":"2026-10-18T12:00:00Z","type":"response_item","payload":{"output":"` + strings.Repeat("x", streamScanBufferMax+1024) + `"}}`
		data := usage("one", 100) + "\n" + huge + "\n" + usage("two", 200) + "\n" + `{"timestamp":"2026-10-18T12:00:00Z","type":"turn_context","payload":{}}` + "\n"
		c, _ := readCodexRollout(strings.NewReader(data), "session", start)
		if c.Status != model.ContextAvailable || !equalContextInt(c.LastRequestInput, contextInt(200)) || !equalContextInt(c.PeakContext, contextInt(200)) {
			t.Fatalf("context %+v", c)
		}
	})
	t.Run("unrelated records with incompatible payloads", func(t *testing.T) {
		data := usage("one", 100) + "\n" +
			`{"timestamp":"2026-10-18T12:00:00Z","type":"response_item","payload":{"info":"text","usage":5}}` + "\n" +
			`{"timestamp":"2026-10-18T12:00:00Z","type":"response_item","payload":"just a string"}` + "\n" +
			`{"timestamp":"2026-10-18T12:00:00Z","type":"event_msg","payload":{"type":"agent_message","info":"text","usage":5}}` + "\n" +
			`{"timestamp":"2026-10-18T12:00:00Z","type":"event_msg","payload":"not an object"}` + "\n" +
			usage("two", 200) + "\n" +
			`{"timestamp":"2026-10-18T12:00:00Z","type":"turn_context","payload":{}}` + "\n"
		c, _ := readCodexRollout(strings.NewReader(data), "session", start)
		if c.Status != model.ContextAvailable || !equalContextInt(c.LastRequestInput, contextInt(200)) {
			t.Fatalf("context %+v", c)
		}
	})
	t.Run("used record types with undecodable payloads still fail", func(t *testing.T) {
		for _, bad := range []string{
			`{"timestamp":"2026-10-18T12:00:00Z","type":"token_usage_record","payload":{"thread_id":"session","usage":"x"}}`,
			`{"timestamp":"2026-10-18T12:00:00Z","type":"compacted","payload":{"compaction_response_id":5}}`,
			`{"timestamp":"2026-10-18T12:00:00Z","type":"event_msg","payload":{"type":"token_count","info":"text"}}`,
		} {
			c, _ := readCodexRollout(strings.NewReader(usage("one", 100)+"\n"+bad+"\n"+usage("two", 200)+"\n"), "session", start)
			if c.Status != model.ContextUnavailable || c.Reason != model.UnavailableParseFailure {
				t.Fatalf("%s: context %+v", bad, c)
			}
		}
	})
	t.Run("final line without trailing newline", func(t *testing.T) {
		tail := `{"timestamp":"2026-10-18T12:00:00Z","type":"turn_context","payload":{}}`
		// The unterminated final line is processed (here an unrelated record), so
		// the preceding usage record is not last and stays classified.
		c, _ := readCodexRollout(strings.NewReader(usage("one", 100)+"\n"+tail), "session", start)
		if c.Status != model.ContextAvailable || !equalContextInt(c.LastRequestInput, contextInt(100)) {
			t.Fatalf("context %+v", c)
		}
		// A usage record that is itself the unterminated last line is unclassified.
		c, _ = readCodexRollout(strings.NewReader(usage("one", 100)+"\n"+usage("two", 800000)), "session", start)
		if c.Status != model.ContextPartial || c.Reason != model.UnavailableContextUnclassifiedUpdate {
			t.Fatalf("context %+v", c)
		}
		// An unterminated, malformed final line is a parse failure.
		c, _ = readCodexRollout(strings.NewReader(usage("one", 100)+"\n"+`{"timestamp":`), "session", start)
		if c.Status != model.ContextUnavailable || c.Reason != model.UnavailableParseFailure {
			t.Fatalf("context %+v", c)
		}
	})
}

func TestCodexRequestEvidenceINT001(t *testing.T) {
	home := t.TempDir()
	source := filepath.Join(home, "source")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", source)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(source, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The child reads its rollouts from its own CODEX_HOME (no private runner home).
	private := source
	path := filepath.Join(source, "sessions", "rollout-test-S.jsonl")
	line := func(ts, thread, usage string) string {
		return `{"timestamp":"` + ts + `","type":"token_usage_record","payload":{"thread_id":"` + thread + `","response_id":"R","usage":` + usage + `}}` + "\n"
	}
	full := `{"input_tokens":300000,"cached_input_tokens":200000,"cache_write_input_tokens":20000,"output_tokens":2000}`
	data := line("2026-10-20T00:00:00Z", "S", full) + line("2026-10-20T00:00:01Z", "other", full) + line("2026-10-20T00:00:01Z", "S", full) + `{"timestamp":"2026-10-20T00:00:01Z","type":"compacted","payload":{"compaction_response_id":"R"}}` + "\n" + line("2026-10-20T00:00:01Z", "S", `{"input_tokens":10,"cached_input_tokens":0,"output_tokens":1}`) + line("2026-10-20T00:00:01Z", "S", `{"input_tokens":10,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":1}`)
	uc := UsageContext{Env: []string{"CODEX_HOME=" + private}, StartedAt: time.Date(2026, 10, 20, 0, 0, 1, 0, time.UTC)}
	stdout := `{"type":"thread.started","thread_id":"S"}` + "\n" + `{"type":"turn.completed","usage":{"input_tokens":300010,"cached_input_tokens":200000,"output_tokens":2001}}`
	for _, tt := range []struct {
		name, data string
		reason     model.UnavailableReason
	}{
		{"full", data, ""}, {"malformed", line("2026-10-20T00:00:01Z", "S", `"bad"`), model.UnavailableParseFailure}, {"old format", `{"timestamp":"2026-10-20T00:00:01Z","type":"event_msg","payload":{"type":"token_count"}}`, model.UnavailableCodexRolloutUnsupported}, {"missing", "", model.UnavailableCodexRolloutNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.data == "" {
				_ = os.Remove(path)
			} else if err := os.WriteFile(path, []byte(tt.data), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := (&CodexAdapter{}).ExtractUsageWithContext(stdout, uc)
			if err != nil {
				t.Fatal(err)
			}
			if got.Usage.Completeness != model.CompletenessPartial || got.Usage.Reason != "" {
				t.Fatalf("field absence must not set reason: %+v", got.Usage)
			}
			evidence := got.Usage.RequestEvidence
			if evidence == nil || evidence.Reason != tt.reason {
				t.Fatalf("evidence %+v", evidence)
			}
			if tt.reason == "" {
				if evidence.Status != model.UsageCollected || len(evidence.Requests) != 3 || evidence.Requests[0].Input != 300000 || *evidence.Requests[0].CacheWrite != 20000 || evidence.Requests[1].CacheWrite != nil || evidence.Requests[2].CacheWrite == nil || *evidence.Requests[2].CacheWrite != 0 {
					t.Fatalf("evidence %+v", evidence)
				}
			}
			raw, _ := json.Marshal(got.Usage)
			if strings.Contains(string(raw), "Requests") || strings.Contains(string(raw), "request_evidence") {
				t.Fatal(string(raw))
			}
		})
	}
}
