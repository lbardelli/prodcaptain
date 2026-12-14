package audit

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const maxAuditRecordBytes = 32 * 1024 * 1024

// LatestRunCompleted reports whether the latest run lifecycle in r ended
// successfully. A later run_start resets an earlier successful run_end.
func LatestRunCompleted(r io.Reader) (bool, error) {
	completed := false
	err := visitAuditLines(r, func(lineNo int, line string) error {
		if strings.TrimSpace(line) == "" {
			return nil
		}
		event, err := parseAuditLine(line)
		if err != nil {
			return fmt.Errorf("parse audit line %d: %w", lineNo, err)
		}
		switch event.Type {
		case EventRunStart:
			completed = false
		case EventRunEnd:
			completed = stringField(event.Data, "outcome") == "success"
			if explicit, ok := event.Data["completed"].(bool); ok {
				completed = completed && explicit
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return completed, nil
}

func visitAuditLines(r io.Reader, visit func(lineNo int, line string) error) error {
	reader := bufio.NewReader(r)
	var record []byte
	for lineNo := 1; ; {
		fragment, readErr := reader.ReadSlice('\n')
		recordBytes := len(record) + len(fragment)
		if len(fragment) > 0 && fragment[len(fragment)-1] == '\n' {
			recordBytes--
		}
		if recordBytes > maxAuditRecordBytes {
			return fmt.Errorf("audit line %d exceeds %d MiB", lineNo, maxAuditRecordBytes/(1024*1024))
		}
		record = append(record, fragment...)

		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
		if len(record) > 0 {
			line := strings.TrimSuffix(string(record), "\n")
			line = strings.TrimSuffix(line, "\r")
			if err := visit(lineNo, line); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		record = record[:0]
		lineNo++
	}
}

func parseAuditLine(line string) (Event, error) {
	var event Event
	sp := strings.IndexByte(line, ' ')
	if sp < 0 {
		return event, fmt.Errorf("no space after timestamp")
	}
	event.Timestamp = line[:sp]
	rest := line[sp+1:]
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return event, fmt.Errorf("unclosed prefix")
		}
		event.Prefix = rest[:end+1]
		rest = strings.TrimLeft(rest[end+1:], " ")
	}
	sp = strings.IndexByte(rest, ' ')
	if sp < 0 {
		event.Type = EventType(rest)
		event.Data = map[string]any{}
		return event, nil
	}
	event.Type = EventType(rest[:sp])
	rawData := rest[sp+1:]
	event.Data = map[string]any{}
	if rawData != "" {
		if err := json.Unmarshal([]byte(rawData), &event.Data); err != nil {
			return event, fmt.Errorf("decode data: %w", err)
		}
	}
	return event, nil
}

func stringField(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}
