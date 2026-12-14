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
	if !strings.Contains(err.Error(), "audit line 1 exceeds 32 MiB") {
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
	data, err := json.Marshal(event.Data)
	if err != nil {
		t.Fatalf("marshal event data: %v", err)
	}
	prefix := ""
	if event.Prefix != "" {
		prefix = " " + event.Prefix
	}
	return event.Timestamp + prefix + " " + string(event.Type) + " " + string(data) + "\n"
}

func TestLatestRunCompletedLeavesCappedRunResumable(t *testing.T) {
	completed, err := LatestRunCompleted(strings.NewReader("2026-07-25T00:00:00Z run_end {\"outcome\":\"success\",\"completed\":false}\n"))
	if err != nil || completed {
		t.Fatalf("completed=%v error=%v", completed, err)
	}
}
