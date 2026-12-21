package audit

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func intPtr(n int) *int { return &n }

func TestBuildPrefix(t *testing.T) {
	t.Run("builds prefix for top-level step", func(t *testing.T) {
		result := BuildPrefix(nil, "validate")
		if result != "[validate]" {
			t.Fatalf("expected '[validate]', got %q", result)
		}
	})

	t.Run("builds prefix for step inside loop", func(t *testing.T) {
		path := []NestingInfo{{StepID: "task-loop", Iteration: intPtr(0)}}
		result := BuildPrefix(path, "implement")
		if result != "[task-loop:0, implement]" {
			t.Fatalf("expected '[task-loop:0, implement]', got %q", result)
		}
	})

	t.Run("builds prefix for step inside sub-workflow inside loop", func(t *testing.T) {
		path := []NestingInfo{
			{StepID: "task-loop", Iteration: intPtr(0)},
			{StepID: "verify", SubWorkflowName: "verify-task"},
		}
		result := BuildPrefix(path, "check")
		expected := "[task-loop:0, verify, sub:verify-task, check]"
		if result != expected {
			t.Fatalf("expected %q, got %q", expected, result)
		}
	})

	t.Run("builds prefix for plain nesting segment", func(t *testing.T) {
		path := []NestingInfo{{StepID: "parent"}}
		result := BuildPrefix(path, "child")
		if result != "[parent, child]" {
			t.Fatalf("expected '[parent, child]', got %q", result)
		}
	})

	t.Run("a name never reads as an iteration, a sub-workflow or two steps", func(t *testing.T) {
		path := []NestingInfo{{StepID: "l:0"}, {StepID: "a, b", SubWorkflowName: "c, d:1"}}
		result := BuildPrefix(path, "sub:100%")
		if expected := "[l%3a0, a%2c b, sub:c%2c d%3a1, sub%3a100%25]"; result != expected {
			t.Fatalf("expected %q, got %q", expected, result)
		}
		// Steps reads the names back.
		record := Record{Path: prefixPath(result)}
		if got, want := record.Steps(), []PathStep{{"l:0", -1}, {"a, b", -1}, {"sub:100%", -1}}; !slices.Equal(got, want) {
			t.Fatalf("Steps() = %v, want %v", got, want)
		}
	})

	t.Run("Steps keeps a loop's pass and drops the markers", func(t *testing.T) {
		path := []NestingInfo{{StepID: "loop", Iteration: intPtr(2), SubWorkflowName: "body"}, {StepID: "check", RepairAttempt: intPtr(1)}}
		record := Record{Path: prefixPath(BuildPrefix(path, "leaf"))}
		if got, want := record.Steps(), []PathStep{{"loop", 2}, {"check", -1}, {"leaf", -1}}; !slices.Equal(got, want) {
			t.Fatalf("Steps() = %v, want %v", got, want)
		}
	})

	t.Run("builds prefix for replayed step with attempt token after its check", func(t *testing.T) {
		path := []NestingInfo{{StepID: "verify-draft-pr", RepairAttempt: intPtr(1)}}
		result := BuildPrefix(path, "open-draft-pr")
		if result != "[verify-draft-pr, attempt:1, open-draft-pr]" {
			t.Fatalf("expected attempt token after check, got %q", result)
		}
	})

	t.Run("builds prefix for inline repair agent", func(t *testing.T) {
		path := []NestingInfo{{StepID: "check-plan", RepairAttempt: intPtr(1)}}
		result := BuildPrefix(path, "repair")
		if result != "[check-plan, attempt:1, repair]" {
			t.Fatalf("expected attempt token before repair leaf, got %q", result)
		}
	})
}

func TestEncodePath(t *testing.T) {
	t.Run("replaces slashes dots and underscores with dashes", func(t *testing.T) {
		result := EncodePath("/Users/someone/projects/prodcaptain")
		if result != "-Users-someone-projects-prodcaptain" {
			t.Fatalf("expected '-Users-someone-projects-prodcaptain', got %q", result)
		}
	})

	t.Run("replaces dots and underscores", func(t *testing.T) {
		result := EncodePath("my_project.v2")
		if result != "my-project-v2" {
			t.Fatalf("expected 'my-project-v2', got %q", result)
		}
	})
}

func TestSanitizeWorkflowName(t *testing.T) {
	t.Run("passes through simple names", func(t *testing.T) {
		result := SanitizeWorkflowName("deploy-service")
		if result != "deploy-service" {
			t.Fatalf("expected 'deploy-service', got %q", result)
		}
	})

	t.Run("replaces path traversal", func(t *testing.T) {
		result := SanitizeWorkflowName("../../etc/passwd")
		if strings.Contains(result, "..") {
			t.Fatalf("expected no path traversal, got %q", result)
		}
	})

	t.Run("replaces file-unsafe characters", func(t *testing.T) {
		result := SanitizeWorkflowName("my:workflow*name")
		if strings.ContainsAny(result, `:*?"<>|`) {
			t.Fatalf("expected no unsafe chars, got %q", result)
		}
	})

	t.Run("returns workflow for empty input", func(t *testing.T) {
		result := SanitizeWorkflowName("")
		if result != "workflow" {
			t.Fatalf("expected 'workflow', got %q", result)
		}
	})
}

// readLog returns the log's lines, each of which must be a JSON event.
func readLog(t *testing.T, path string) []Record {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []Record
	for line := range bytes.Lines(data) {
		record, err := ParseRecord(line)
		if err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func openLog(t *testing.T, path string) *Logger {
	t.Helper()
	logger, err := NewLogger(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.Close)
	return logger
}

// Each line is one JSON object with exactly the fields of E8, and path and
// data are never null.
func TestLoggerWritesOneJSONObjectPerLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "events.jsonl")
	logger := openLog(t, path)
	logger.Emit(Event{Timestamp: "2026-01-01T00:00:00Z", Type: EventRunStart})
	logger.Emit(Event{
		Timestamp: "2026-01-01T00:00:01Z", Type: EventStepStart,
		Prefix: BuildPrefix([]NestingInfo{{StepID: "loop", Iteration: intPtr(0)}, {StepID: "verify", SubWorkflowName: "check"}}, "run"),
		Data:   map[string]any{"command": "echo \"a\nb\""},
	})
	logger.Emit(Event{Type: EventRunEnd, Data: map[string]any{"bad": func() {}}})
	logger.Close()
	logger.Emit(Event{Type: EventRunStart}) // dropped: the log is closed

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	want := []string{
		`{"seq":1,"ts":"2026-01-01T00:00:00Z","type":"run_start","path":[],"data":{}}`,
		`{"seq":2,"ts":"2026-01-01T00:00:01Z","type":"step_start","path":["loop:0","verify","sub:check","run"],"data":{"command":"echo \"a\nb\""}}`,
	}
	if len(lines) != 3 || lines[0] != want[0] || lines[1] != want[1] {
		t.Fatalf("log =\n%s\nwant to start with\n%s", data, strings.Join(want, "\n"))
	}
	last := readLog(t, path)[2]
	if _, err := time.Parse(time.RFC3339Nano, last.Timestamp); err != nil || last.Data["encoding_error"] == nil {
		t.Fatalf("event without a time and with data JSON cannot hold = %+v", last)
	}
}

// A resumed run continues the sequence, and the line a crash cut short does
// not swallow the event that follows it.
func TestLoggerContinuesAfterACrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	first := openLog(t, path)
	first.Emit(Event{Type: EventRunStart})
	first.Emit(Event{Type: EventStepStart, Prefix: "[a]"})
	first.Close()
	complete, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(complete, `{"seq":3,"ts":"2026`...), 0o600); err != nil {
		t.Fatal(err)
	}

	openLog(t, path).Emit(Event{Type: EventRunStart})

	records := readLog(t, path)
	if len(records) != 3 || records[2].Seq != 3 || records[2].Type != EventRunStart {
		t.Fatalf("records = %+v, want the new run_start as event 3", records)
	}
}

func TestLoggerKeepsConcurrentEventsWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	logger := openLog(t, path)
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			logger.Emit(Event{Type: EventStepStart, Data: map[string]any{"text": strings.Repeat("x", 5000)}})
		})
	}
	group.Wait()
	records := readLog(t, path)
	if len(records) != 20 {
		t.Fatalf("events = %d, want 20", len(records))
	}
	for i, record := range records {
		if record.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i+1, record.Seq)
		}
	}
}

// Large text goes to a file under steps/ that the event names, at any depth of
// the data, and the same text is stored once.
func TestLoggerMovesLargeTextToAFile(t *testing.T) {
	runDir := t.TempDir()
	path := filepath.Join(runDir, EventsFile)
	prompt, output := strings.Repeat("é<&\n", 5000), strings.Repeat("o", maxInlineText+1)
	data := map[string]any{"prompt": prompt, "model": "m", "context": map[string]any{"vars": []any{output, "short"}}}
	logger := openLog(t, path)
	logger.Emit(Event{Type: EventStepStart, Prefix: "[a, sub:../b, c]", Data: data})
	logger.Emit(Event{Type: EventStepEnd, Prefix: "[d]", Data: map[string]any{"stdout": output}})

	if data["prompt"] != prompt {
		t.Fatal("Emit changed the caller's data")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 2000 {
		t.Fatalf("log holds %d bytes, want the large text elsewhere", len(raw))
	}
	records := readLog(t, path)
	if got, err := records[0].Text(runDir, "prompt"); err != nil || got != prompt {
		t.Fatalf("prompt = %d bytes, %v; want %d bytes", len(got), err, len(prompt))
	}
	if got, err := records[0].Text(runDir, "model"); err != nil || got != "m" {
		t.Fatalf("model = %q, %v", got, err)
	}
	if got, err := records[1].Text(runDir, "stdout"); err != nil || got != output {
		t.Fatalf("stdout = %d bytes, %v; want %d bytes", len(got), err, len(output))
	}
	nested := records[0].Data["context"].(map[string]any)["vars"].([]any)
	first, again := nested[0].(map[string]any)["file"].(string), records[1].Data["stdout"].(map[string]any)["file"].(string)
	if first != again || nested[1] != "short" || !strings.HasPrefix(first, "steps/a/") || strings.Contains(first, "..") {
		t.Fatalf("nested = %v, second file = %q, want one file under steps/a/", nested, again)
	}
	if info, err := os.Stat(filepath.Join(runDir, first)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("payload file = %v, %v, want mode 0600", info, err)
	}
}

// A link in the run folder does not lead a payload out of it: the event keeps
// its text instead.
func TestLoggerWritesNoPayloadThroughALink(t *testing.T) {
	output := strings.Repeat("o", maxInlineText+1)
	for _, link := range []string{"steps", "steps/a"} {
		runDir, outside := t.TempDir(), t.TempDir()
		path := filepath.Join(runDir, EventsFile)
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(runDir, link)), 0o700), os.Symlink(outside, filepath.Join(runDir, link))); err != nil {
			t.Fatal(err)
		}
		openLog(t, path).Emit(Event{Type: EventStepEnd, Prefix: "[a, b]", Data: map[string]any{"stdout": output}})

		if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
			t.Errorf("%s links outside: wrote %v there, %v", link, left, err)
		}
		if got, err := readLog(t, path)[0].Text(runDir, "stdout"); err != nil || got != output {
			t.Errorf("%s links outside: event holds %d bytes, %v; want %d", link, len(got), err, len(output))
		}
	}
}

func TestRecordTextReportsUnusableFile(t *testing.T) {
	base := t.TempDir()
	runDir, outside := filepath.Join(base, "run"), filepath.Join(base, "outside.txt")
	if err := errors.Join(os.Mkdir(runDir, 0o700), os.WriteFile(outside, []byte("secret"), 0o600),
		os.Symlink(outside, filepath.Join(runDir, "link.txt")), os.Symlink(base, filepath.Join(runDir, "steps"))); err != nil {
		t.Fatal(err)
	}
	// The last two are links that leave the run folder: a file and a folder.
	for _, file := range []string{"gone.txt", "../outside.txt", outside, "", "link.txt", "steps/outside.txt"} {
		record := Record{Seq: 7, Data: map[string]any{"stdout": map[string]any{"file": file}}}
		if text, err := record.Text(runDir, "stdout"); err == nil {
			t.Errorf("file %q read as %q, want an error", file, text)
		}
	}
}

// The complete part of a log ends at its last newline, however long the line
// a crash cut short after it.
func TestCompleteSize(t *testing.T) {
	t.Parallel()
	line := `{"seq":1,"type":"run_start"}` + "\n"
	for name, c := range map[string]struct {
		log  string
		want int
	}{
		"empty":                {"", 0},
		"complete lines":       {line + line, 2 * len(line)},
		"a cut line":           {line + `{"seq":2`, len(line)},
		"a long cut line":      {line + strings.Repeat("x", 10000), len(line)},
		"only a long cut line": {strings.Repeat("x", 10000), 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), EventsFile)
			if err := os.WriteFile(path, []byte(c.log), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := CompleteSize(path); err != nil || got != int64(c.want) {
				t.Errorf("CompleteSize = %d, %v; want %d", got, err, c.want)
			}
		})
	}
}
