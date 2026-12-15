package audit

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

const maxEventBytes = 32 * 1024 * 1024

// LatestRunCompleted reports whether the latest run lifecycle in an
// events.jsonl ended successfully. A later run_start resets an earlier
// successful run_end. A malformed line is an error: the log is inconclusive.
func LatestRunCompleted(r io.Reader) (bool, error) {
	lines := bufio.NewScanner(r)
	lines.Buffer(nil, maxEventBytes)
	completed := false
	number := 0
	for lines.Scan() {
		number++
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		record, err := ParseRecord(lines.Bytes())
		if err != nil {
			return false, fmt.Errorf("parse event line %d: %w", number, err)
		}
		switch record.Type {
		case EventRunStart:
			completed = false
		case EventRunEnd:
			// A run that stopped early may end with success and completed: false.
			explicit, stated := record.Data["completed"].(bool)
			completed = record.Data["outcome"] == "success" && (explicit || !stated)
		}
	}
	if errors.Is(lines.Err(), bufio.ErrTooLong) {
		return false, fmt.Errorf("event line %d exceeds %d MiB", number+1, maxEventBytes/(1024*1024))
	}
	return completed && lines.Err() == nil, lines.Err()
}
