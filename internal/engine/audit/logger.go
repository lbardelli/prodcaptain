// Package audit writes and reads a run's event log, events.jsonl.
package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EventsFile is the event log's name in the run folder.
const EventsFile = "events.jsonl"

// Record is one line of events.jsonl (change E8). Path holds the step path's
// tokens, outermost first, and is empty for an event of the whole run.
type Record struct {
	Seq       int64          `json:"seq"`
	Timestamp string         `json:"ts"`
	Type      EventType      `json:"type"`
	Path      []string       `json:"path"`
	Data      map[string]any `json:"data"`
}

// ParseRecord decodes one line of events.jsonl.
func ParseRecord(line []byte) (Record, error) {
	var record Record
	if err := json.Unmarshal(line, &record); err != nil {
		return Record{}, err
	}
	if record.Type == "" {
		return Record{}, errors.New("event has no type")
	}
	return record, nil
}

// Prefix is the record's path in the form BuildPrefix gives it.
func (r *Record) Prefix() string {
	if len(r.Path) == 0 {
		return ""
	}
	return "[" + strings.Join(r.Path, prefixSeparator) + "]"
}

const prefixSeparator = ", "

// PathStep is one step of a record's path, outermost first.
type PathStep struct {
	ID string
	// Iteration is the pass, from 0, of a loop the path goes through; -1 for
	// any other step, a loop's own events included.
	Iteration int
}

// Steps are the steps the record's path names: its tokens without the
// sub-workflow names and repair attempts BuildPrefix adds after a step.
func (r *Record) Steps() []PathStep {
	var out []PathStep
	for i, token := range r.Path {
		id, suffix, marked := strings.Cut(token, ":")
		if i > 0 && marked && (id == "sub" || id == "attempt") {
			continue
		}
		step := PathStep{ID: tokenUnescaper.Replace(id), Iteration: -1}
		if n, err := strconv.Atoi(suffix); marked && err == nil {
			step.Iteration = n
		}
		out = append(out, step)
	}
	return out
}

func prefixPath(prefix string) []string {
	if prefix == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(strings.TrimPrefix(prefix, "["), "]"), prefixSeparator)
}

// Logger appends events to events.jsonl. Text too large for a line goes to a
// file beside it, which the event names (payload.go).
type Logger struct {
	mu       sync.Mutex
	file     *os.File
	size     int64
	seq      int64
	payloads payloadStore
	closed   bool
}

// NewLogger opens the event log at filePath, creating it when it is missing.
// The sequence continues from the log's last event. A last line that a crash
// cut short is removed, because an event appended to it would be lost too.
func NewLogger(filePath string) (*Logger, error) {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create event log dir: %w", err)
	}
	f, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the event log path is constructed internally
	if err != nil {
		return nil, fmt.Errorf("open event log: %w", err)
	}
	size, seq, err := recoverLog(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("recover event log: %w", err)
	}
	return &Logger{file: f, size: size, seq: seq, payloads: payloadStore{root: dir, written: map[[32]byte]string{}}}, nil
}

// recoverLog returns the length of the log's complete lines and its highest
// sequence number, and cuts off an incomplete last line.
func recoverLog(f *os.File) (size, seq int64, err error) {
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			if len(line) == 0 {
				return size, seq, nil
			}
			return size, seq, f.Truncate(size)
		}
		if readErr != nil {
			return 0, 0, readErr
		}
		size += int64(len(line))
		if record, parseErr := ParseRecord(line); parseErr == nil {
			seq = max(seq, record.Seq)
		}
	}
}

// CompleteSize is the length of the complete lines of the event log at
// filePath: what recoverLog keeps, and no later write changes.
func CompleteSize(filePath string) (int64, error) {
	f, err := os.Open(filePath) // #nosec G304 -- the event log path is constructed internally
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return CompleteWithin(f, info.Size())
}

// CompleteWithin is the length of the complete lines in the first size bytes
// of an event log. It reads back from there, so it costs the same however
// long the log is.
func CompleteWithin(f io.ReaderAt, size int64) (int64, error) {
	buf := make([]byte, 4096)
	for end := size; end > 0; {
		start := max(end-int64(len(buf)), 0)
		// A driver may cut the log short meanwhile: the read then ends early.
		n, err := f.ReadAt(buf[:end-start], start)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return 0, nil
}

// Emit appends one event. Logging never fails a run, so an event that cannot
// be written is dropped, whole.
func (l *Logger) Emit(event Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	path := prefixPath(event.Prefix)
	timestamp := event.Timestamp
	if timestamp == "" {
		timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	line, err := json.Marshal(struct {
		Seq       int64           `json:"seq"`
		Timestamp string          `json:"ts"`
		Type      EventType       `json:"type"`
		Path      []string        `json:"path"`
		Data      json.RawMessage `json:"data"`
	}{l.seq + 1, timestamp, event.Type, path, l.payloads.encode(event.Data, path, l.seq+1)})
	if err != nil {
		return
	}
	n, err := l.file.Write(append(line, '\n'))
	if err != nil {
		if n > 0 {
			_ = l.file.Truncate(l.size)
		}
		return
	}
	l.size += int64(n)
	l.seq++
}

// Close closes the event log.
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	_ = l.file.Close()
}

// NestingInfo holds the minimum info for building an audit prefix.
type NestingInfo struct {
	StepID          string
	Iteration       *int
	SubWorkflowName string
	// RepairAttempt, when set, renders an "attempt:N" token immediately after
	// this segment's own token (and after any sub: token), identifying a
	// replayed rerun target or an inline repair agent under this check.
	RepairAttempt *int
}

// tokenEscaper escapes what a prefix gives a meaning of its own, so a step
// named "loop:0" or "a, b" does not read as an iteration or as two steps.
var tokenEscaper = strings.NewReplacer("%", "%25", ":", "%3a", ",", "%2c")

// tokenUnescaper reverses tokenEscaper.
var tokenUnescaper = strings.NewReplacer("%25", "%", "%3a", ":", "%2c", ",")

// BuildPrefix constructs the nesting prefix string. Two different step paths
// have different prefixes: a ":", "," or "%" in a name is percent-encoded.
// Examples:
//   - [], "validate" → "[validate]"
//   - [{stepId: "loop", iteration: 0}], "impl" → "[loop:0, impl]"
func BuildPrefix(nestingPath []NestingInfo, stepID string) string {
	tokens := make([]string, 0, len(nestingPath)*3+1)

	for _, seg := range nestingPath {
		id := tokenEscaper.Replace(seg.StepID)
		if seg.Iteration != nil {
			tokens = append(tokens, fmt.Sprintf("%s:%d", id, *seg.Iteration))
		} else {
			tokens = append(tokens, id)
		}
		if seg.SubWorkflowName != "" {
			tokens = append(tokens, "sub:"+tokenEscaper.Replace(seg.SubWorkflowName))
		}
		if seg.RepairAttempt != nil {
			tokens = append(tokens, fmt.Sprintf("attempt:%d", *seg.RepairAttempt))
		}
	}

	tokens = append(tokens, tokenEscaper.Replace(stepID))
	return "[" + strings.Join(tokens, prefixSeparator) + "]"
}

var pathUnsafeRe = regexp.MustCompile(`[/._]`)
var fileUnsafeRe = regexp.MustCompile(`[\\/:*?"<>|]`)

// EncodePath replaces path-unsafe characters (/, ., _) with dashes for use
// in directory names under ~/.prodcaptain/projects/.
func EncodePath(dirPath string) string {
	return pathUnsafeRe.ReplaceAllString(dirPath, "-")
}

// SanitizeWorkflowName replaces path traversal sequences and file-unsafe
// characters with dashes, returning "workflow" for empty input.
func SanitizeWorkflowName(name string) string {
	sanitized := strings.ReplaceAll(name, "..", "-")
	sanitized = fileUnsafeRe.ReplaceAllString(sanitized, "-")
	sanitized = strings.TrimSpace(sanitized)
	if sanitized == "" {
		return "workflow"
	}
	return sanitized
}
