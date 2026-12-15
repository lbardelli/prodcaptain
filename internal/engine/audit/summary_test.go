package audit

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLatestRunCompletedRejectsAuditRecordLargerThan32MiB(t *testing.T) {
	oversizedRecord := strings.Repeat("x", 32*1024*1024+1) + "\n"

	_, err := LatestRunCompleted(strings.NewReader(oversizedRecord))
	if err == nil {
		t.Fatal("LatestRunCompleted error = nil, want oversized audit record error")
	}
	if !strings.Contains(err.Error(), "event line 1 exceeds 32 MiB") {
		t.Fatalf("LatestRunCompleted error = %q, want bounded-record error", err)
	}
}

func TestLatestRunCompletedUsesLatestLifecycle(t *testing.T) {
	log := auditLine(t, Event{Timestamp: "2026-05-24T10:00:00Z", Type: EventRunStart}) +
		auditLine(t, Event{Timestamp: "2026-05-24T10:00:01Z", Type: EventRunEnd, Data: map[string]any{"outcome": "success"}}) +
		auditLine(t, Event{Timestamp: "2026-05-24T10:00:02Z", Type: EventRunStart})

	completed, err := LatestRunCompleted(strings.NewReader(log))
	if err != nil {
		t.Fatalf("LatestRunCompleted returned error: %v", err)
	}
	if completed {
		t.Fatal("LatestRunCompleted = true after a later run_start, want false")
	}
}

func TestLatestRunCompletedHandlesUnboundedAuditEvents(t *testing.T) {
	log := auditLine(t, Event{
		Timestamp: "2026-05-24T10:00:00Z",
		Type:      EventStepStart,
		Data:      map[string]any{"prompt": strings.Repeat("x", 17*1024*1024)},
	}) + auditLine(t, Event{
		Timestamp: "2026-05-24T10:00:01Z",
		Type:      EventRunEnd,
		Data:      map[string]any{"outcome": "success"},
	})

	completed, err := LatestRunCompleted(strings.NewReader(log))
	if err != nil {
		t.Fatalf("LatestRunCompleted returned error: %v", err)
	}
	if !completed {
		t.Fatal("LatestRunCompleted = false, want true after a large audit event followed by successful run_end")
	}
}

func auditLine(t *testing.T, event Event) string {
	t.Helper()
	line, err := json.Marshal(Record{Timestamp: event.Timestamp, Type: event.Type, Data: event.Data})
	if err != nil {
		t.Fatal(err)
	}
	return string(line) + "\n"
}

// A run that stopped early may say it did not complete, and a log that does
// not parse says nothing: resume then goes by state.json.
func TestLatestRunCompletedIsNotFooled(t *testing.T) {
	end := auditLine(t, Event{Type: EventRunEnd, Data: map[string]any{"outcome": "success"}})
	for name, tc := range map[string]struct {
		log       string
		completed bool
		malformed bool
	}{
		"finished":         {log: end, completed: true},
		"no final newline": {log: strings.TrimSuffix(end, "\n"), completed: true},
		"stopped early":    {log: auditLine(t, Event{Type: EventRunEnd, Data: map[string]any{"outcome": "success", "completed": false}})},
		"failed":           {log: auditLine(t, Event{Type: EventRunEnd, Data: map[string]any{"outcome": "failed"}})},
		"torn line":        {log: end + `{"seq":2,"type":"run_st`, malformed: true},
		"not an event":     {log: end + "{}\n", malformed: true},
		"empty":            {},
	} {
		completed, err := LatestRunCompleted(strings.NewReader(tc.log))
		if completed != tc.completed || (err != nil) != tc.malformed {
			t.Errorf("%s: completed = %v, error = %v", name, completed, err)
		}
	}
}
