package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// E13: prodcaptain internal statusline-record, as Claude's status line runs it,
// records the payload's session, prompt, cost, usage and context window in
// the report, one line a call and nothing else of the payload, in a file only
// its user reads. With --delegate it then runs the operator's own status
// line on the same payload: its output is the command's, and so is its exit
// status. Without one, it prints nothing.
func TestStatuslineRecord(t *testing.T) {
	t.Parallel()
	report := filepath.Join(t.TempDir(), "report.jsonl")
	payload := `{"session_id":"session","prompt_id":"prompt","cost":{"total_cost_usd":0.42},` +
		`"context_window":{"current_usage":{"input_tokens":1},"context_window_size":200000},"transcript_path":"secret","rate_limits":{}}`
	for _, c := range []struct {
		delegate string
		code     int
		out      string
	}{
		{"", 0, ""},
		{"cat; exit 3", 3, payload},
	} {
		args := []string{"internal", "statusline-record", "--report", report}
		if c.delegate != "" {
			args = append(args, "--delegate", c.delegate)
		}
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr, env{goos: "darwin", goarch: "arm64", getenv: os.Getenv, stdin: strings.NewReader(payload)})
		if code != c.code || stdout.String() != c.out {
			t.Fatalf("delegate %q: exit %d, stdout %q (stderr %q); want exit %d, stdout %q", c.delegate, code, stdout.String(), stderr.String(), c.code, c.out)
		}
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || strings.Contains(string(data), "secret") || strings.Contains(string(data), "rate_limits") {
		t.Fatalf("report = %s; want two records, with no other field of the payload", data)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatal(err)
	}
	if record["session_id"] != "session" || record["prompt_id"] != "prompt" || record["total_cost_usd"] != 0.42 ||
		record["context_window_size"] != float64(200000) || record["current_usage"] == nil || record["recorded_at"] == nil {
		t.Fatalf("record = %s; want the payload's session, prompt, cost, usage and window", lines[0])
	}
	if info, err := os.Stat(report); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("report mode = %v, %v; want 0600", info, err)
	}

	var stderr bytes.Buffer
	if code := run([]string{"internal", "statusline-record"}, &bytes.Buffer{}, &stderr, env{goos: "darwin", goarch: "arm64", getenv: os.Getenv, stdin: strings.NewReader(payload)}); code == 0 || !strings.Contains(stderr.String(), "--report") {
		t.Fatalf("statusline-record with no report: exit %d, %q; want its usage", code, stderr.String())
	}
}
