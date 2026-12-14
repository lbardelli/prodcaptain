package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"prodcaptain/internal/engine/model"
)

func TestUsageExtractorCapabilityExists(t *testing.T) {
	if reflect.TypeOf((*UsageExtractor)(nil)).Elem().Kind() != reflect.Interface {
		t.Fatal("UsageExtractor must be an optional adapter capability interface")
	}
}

func TestClaudeUsageExtraction(t *testing.T) {
	adapter := &ClaudeAdapter{}
	extractor := requireUsageExtractor(t, adapter)
	raw := readUsageFixture(t, "claude-stream.jsonl")

	wantCost := 0.0042
	want := UsageExtraction{
		Usage: model.UsageRecord{
			Status: model.UsageCollected, CLI: "claude", Provider: "anthropic",
			Context: &model.ContextMeasurement{Status: model.ContextAvailable, Source: "claude:stream-json", LastRequestInput: contextInt(115), PeakContext: contextInt(115)},
			Model:   "claude-sonnet-4-6",
			Tokens: model.TokenCounts{
				model.TokenInput: 3, model.TokenCachedInput: 101,
				model.TokenCacheWrite: 11, model.TokenOutput: 2,
			},
			TokenTotals: &model.TokenTotals{Input: 115, Output: 2, Total: 117},
			// Claude's total_cost_usd is session-cumulative; the metrics
			// collector attributes the per-invocation share.
			RawCumulativeCostUSD: &wantCost,
			Source:               "claude:result-event", Completeness: model.CompletenessComplete,
		},
	}
	got, err := extractor.ExtractUsage(raw)
	if err != nil {
		t.Fatalf("ExtractUsage() error = %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("ExtractUsage() mismatch (-want +got):\n%s", diff)
	}
	assertUsageJSONField(t, &got.Usage, "token_totals", map[string]any{
		"input": float64(115), "output": float64(2), "total": float64(117),
	})
}

func TestClaudeUsageExtractionHandlesLargeResultLine(t *testing.T) {
	adapter := &ClaudeAdapter{}
	extractor := requireUsageExtractor(t, adapter)

	// The result event embeds the whole turn's output text plus usage on one
	// line. Pad it past the old 1MiB scanner ceiling (still under the shared
	// ceiling) to prove usage is no longer lost on long sessions.
	big := strings.Repeat("x", 2*1024*1024)
	resultEvent := fmt.Sprintf(`{"type":"result","subtype":"success","result":%q,"total_cost_usd":0.0042,"usage":{"input_tokens":3,"output_tokens":2,"cache_creation_input_tokens":11,"cache_read_input_tokens":101}}`, big)
	raw := `{"type":"system","subtype":"init","model":"claude-sonnet-4-6"}` + "\n" + resultEvent + "\n"

	got, err := extractor.ExtractUsage(raw)
	if err != nil {
		t.Fatalf("ExtractUsage() on >1MiB result line error = %v", err)
	}
	if got.Usage.Status != model.UsageCollected {
		t.Fatalf("usage status = %q, want collected", got.Usage.Status)
	}
	wantTokens := model.TokenCounts{
		model.TokenInput: 3, model.TokenCachedInput: 101,
		model.TokenCacheWrite: 11, model.TokenOutput: 2,
	}
	if diff := cmp.Diff(wantTokens, got.Usage.Tokens); diff != "" {
		t.Fatalf("tokens mismatch (-want +got):\n%s", diff)
	}
}

func TestClaudeStructuredHeadlessOutput(t *testing.T) {
	adapter := &ClaudeAdapter{}

	t.Run("headless args request stream json", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{Prompt: "fixture", Context: ContextAutonomousHeadless})
		for _, want := range []string{"-p", "--output-format", "stream-json", "--verbose"} {
			if !containsString(args, want) {
				t.Fatalf("headless args %v do not contain %q", args, want)
			}
		}
	})

	t.Run("interactive args remain unstructured", func(t *testing.T) {
		args := adapter.BuildArgs(&BuildArgsInput{Prompt: "fixture", Context: ContextInteractive})
		for _, unwanted := range []string{"--output-format", "stream-json", "--verbose"} {
			if containsString(args, unwanted) {
				t.Fatalf("interactive args %v contain %q", args, unwanted)
			}
		}
	})

	t.Run("capture filter returns result text", func(t *testing.T) {
		filter, ok := any(adapter).(OutputFilter)
		if !ok {
			t.Fatal("ClaudeAdapter does not implement OutputFilter")
		}
		if got := filter.FilterOutput(readUsageFixture(t, "claude-stream.jsonl")); got != "fixture-ok" {
			t.Fatalf("FilterOutput() = %q, want fixture-ok", got)
		}
	})

	t.Run("capture filter handles result lines larger than one MiB", func(t *testing.T) {
		filter := any(adapter).(OutputFilter)
		want := strings.Repeat("x", 1024*1024+1)
		raw := fmt.Sprintf(`{"type":"result","result":%q}`, want) + "\n"
		if got := filter.FilterOutput(raw); got != want {
			t.Fatalf("FilterOutput() length = %d, want %d", len(got), len(want))
		}
	})

	t.Run("live stream does not repeat final result", func(t *testing.T) {
		wrapper, ok := any(adapter).(StdoutWrapper)
		if !ok {
			t.Fatal("ClaudeAdapter does not implement StdoutWrapper")
		}
		var display bytes.Buffer
		writer := wrapper.WrapStdout(&display)
		if _, err := io.WriteString(writer, readUsageFixture(t, "claude-stream.jsonl")); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		if closer, ok := writer.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}
		}
		if got := display.String(); got != "fixture-ok" {
			t.Fatalf("display = %q, want one copy of fixture-ok", got)
		}
	})
}

func TestCodexUsageExtraction(t *testing.T) {
	extractor := requireUsageExtractor(t, &CodexAdapter{})
	want := UsageExtraction{Usage: model.UsageRecord{
		Status: model.UsageCollected, CLI: "codex", Provider: "openai",
		RawCumulative: model.TokenCounts{
			model.TokenInput: 2521, model.TokenCachedInput: 2432,
			model.TokenOutput: 3, model.TokenReasoning: 19,
		},
		RawCumulativeTokenTotals: &model.TokenTotals{Input: 2521, Output: 3, Total: 2524},
		Source:                   "codex:turn.completed", Completeness: model.CompletenessComplete,
	}}
	got, err := extractor.ExtractUsage(readUsageFixture(t, "codex.jsonl"))
	if err != nil {
		t.Fatalf("ExtractUsage() error = %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("ExtractUsage() mismatch (-want +got):\n%s", diff)
	}
	if got.Usage.Tokens != nil || got.Usage.TokenTotals != nil {
		t.Fatalf("unattributed Codex usage must not contain step tokens or totals, got %+v", got.Usage)
	}
	assertUsageJSONField(t, &got.Usage, "raw_cumulative_token_totals", map[string]any{
		"input": float64(2521), "output": float64(3), "total": float64(2524),
	})
}

func TestUsageExtractionUnavailableAndMalformed(t *testing.T) {
	tests := []struct {
		name    string
		adapter Adapter
		valid   string
		cli     string
		source  string
	}{
		{name: "claude", adapter: &ClaudeAdapter{}, valid: `{"type":"system","subtype":"init"}` + "\n", cli: "claude", source: "claude:result-event"},
		{name: "codex", adapter: &CodexAdapter{}, valid: `{"type":"turn.started"}` + "\n", cli: "codex", source: "codex:turn.completed"},
	}
	for _, tt := range tests {
		t.Run(tt.name+" no usage event", func(t *testing.T) {
			got, err := requireUsageExtractor(t, tt.adapter).ExtractUsage(tt.valid)
			if err != nil {
				t.Fatalf("ExtractUsage() error = %v", err)
			}
			want := UsageExtraction{Usage: model.UsageRecord{
				Status: model.UsageUnavailable, Reason: model.UnavailableNoUsageEvent,
				CLI: tt.cli, Source: tt.source,
			}}
			if tt.cli != "codex" {
				source, reason := tt.cli, model.UnavailableContextUnsupported
				if tt.cli == "claude" {
					source = "claude:stream-json"
					reason = model.UnavailableNoUsageEvent
				}
				want.Usage.Context = &model.ContextMeasurement{Status: model.ContextUnavailable, Reason: reason, Source: source}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("ExtractUsage() mismatch (-want +got):\n%s", diff)
			}
		})
		t.Run(tt.name+" malformed output", func(t *testing.T) {
			if _, err := requireUsageExtractor(t, tt.adapter).ExtractUsage("not-json\n"); err == nil {
				t.Fatal("ExtractUsage() error = nil, want parse error")
			}
		})
	}
}

func TestUsageExtractionEdgeSemantics(t *testing.T) {
	t.Run("last Claude result wins and unknown numeric category is preserved", func(t *testing.T) {
		raw := `{"type":"result","usage":{"input_tokens":1},"total_cost_usd":0.1}` + "\n" +
			`{"type":"result","usage":{"input_tokens":2,"future_tokens":7},"total_cost_usd":0.2}` + "\n"
		got, err := requireUsageExtractor(t, &ClaudeAdapter{}).ExtractUsage(raw)
		if err != nil {
			t.Fatal(err)
		}
		wantTokens := model.TokenCounts{model.TokenInput: 2, "other:future_tokens": 7}
		if diff := cmp.Diff(wantTokens, got.Usage.Tokens); diff != "" {
			t.Fatalf("tokens mismatch (-want +got):\n%s", diff)
		}
		if got.Usage.Completeness != model.CompletenessPartial || got.EstimatedCostUSD != nil || got.Usage.RawCumulativeCostUSD == nil || *got.Usage.RawCumulativeCostUSD != 0.2 {
			t.Fatalf("extraction = %#v", got)
		}
	})

	t.Run("malformed known token count is a parse failure", func(t *testing.T) {
		raw := `{"type":"result","usage":{"input_tokens":"many","output_tokens":2}}` + "\n"
		if _, err := requireUsageExtractor(t, &ClaudeAdapter{}).ExtractUsage(raw); err == nil {
			t.Fatal("ExtractUsage() error = nil, want malformed token count error")
		}
	})

	t.Run("Claude drops cost when usage is absent", func(t *testing.T) {
		raw := `{"type":"result","total_cost_usd":0.2}` + "\n"
		got, err := requireUsageExtractor(t, &ClaudeAdapter{}).ExtractUsage(raw)
		if err != nil {
			t.Fatalf("ExtractUsage() error = %v", err)
		}
		if got.Usage.Status != model.UsageUnavailable || got.Usage.Reason != model.UnavailableNoUsageEvent {
			t.Fatalf("usage = %#v, want no-usage-event", got.Usage)
		}
		if got.EstimatedCostUSD != nil {
			t.Fatalf("cost = %#v, want nil when usage is unavailable", got.EstimatedCostUSD)
		}
	})
}

func requireUsageExtractor(t *testing.T, adapter Adapter) UsageExtractor {
	t.Helper()
	extractor, ok := adapter.(UsageExtractor)
	if !ok {
		t.Fatalf("%T does not implement UsageExtractor", adapter)
	}
	return extractor
}

func readUsageFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "usage", name))
	if err != nil {
		t.Fatalf("read usage fixture: %v", err)
	}
	return strings.TrimSpace(string(raw)) + "\n"
}

func assertUsageJSONField(t *testing.T, usage *model.UsageRecord, field string, want any) {
	t.Helper()
	data, err := json.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, object[field]); diff != "" {
		t.Fatalf("usage %s mismatch (-want +got):\n%s\nusage: %s", field, diff, data)
	}
}
