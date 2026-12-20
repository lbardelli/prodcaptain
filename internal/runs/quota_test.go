package runs_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/runs"
)

// claudeQuota is how Claude ends a turn on a usage limit: a rejected rate
// limit, then a 429 usage_limit_reached result. Its reset is far ahead: one
// already past when the limit is handled is no reset time (ADR-008).
const claudeQuota = `{"type":"system","subtype":"init","session_id":"ro","tools":["Read","Grep","Glob","StructuredOutput"]}
{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":4102444800,"rateLimitType":"seven_day"}}
{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}
`

// P20: a run whose agent hits its account's usage limit, with no account to
// switch to, parks as quota and shows when the limit resets. Resume runs the
// step again: it parks again while the limit holds, a text-only limit parks
// with no reset time, and once the limit has reset the run goes on.
func TestQuotaParkResetsAt(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "roles": {"reviewer": {"cli": "codex", "model": "gpt-5.2-codex"}, "challenger": {"cli": "claude", "model": "opus"}}`)
	write(t, filepath.Join(p.stub, "answer"), handoffJSON("done", "Read the code."), 0o600)
	quota := filepath.Join(p.stub, "quota")
	write(t, quota, claudeQuota, 0o600)

	r := p.start(t, "run-skill", "skill=research-codebase", "class=read-only", "--wait")
	reset := time.Unix(4102444800, 0)
	want(t, r, string(model.ParkQuota), "", "resets at "+reset.Local().Format("2006-01-02 15:04 MST"))
	wantQuotaPark(t, r, reset.UTC().Format(time.RFC3339), true)
	if !strings.Contains(r.Park.Reason, "rate limit seven_day rejected") || r.Park.Next != "after "+reset.Local().Format("2006-01-02 15:04 MST")+", run prodcaptain resume "+r.ID {
		t.Fatalf("park = %+v, want the signal and the resume after the reset", r.Park)
	}
	if r.Park.Step != r.Step || !strings.HasSuffix(r.Step, "/draft") {
		t.Fatalf("parked at %q, run at %q; want both the drafter step", r.Park.Step, r.Step)
	}
	if status := p.ok(t, "status", r.ID).Result.Info; status.Status != string(model.ParkQuota) || status.Park == nil || status.Park.Next != r.Park.Next {
		t.Fatalf("status shows %s, park %+v; want the quota park", status.Status, status.Park)
	}

	again := p.ok(t, "resume", r.ID, "--wait").Result.Info
	want(t, again, string(model.ParkQuota), r.Step, "resets at")

	write(t, quota, "", 0o600)
	write(t, filepath.Join(p.stub, "quota-stderr"), "You've hit your limit · resets 3pm\n", 0o600)
	again = p.ok(t, "resume", r.ID, "--wait").Result.Info
	want(t, again, string(model.ParkQuota), r.Step, "could not confirm")
	wantQuotaPark(t, again, "", false)

	if err := os.Remove(quota); err != nil {
		t.Fatal(err)
	}
	again = p.ok(t, "resume", r.ID, "--wait").Result.Info
	want(t, again, runs.Completed, "", "")
	if n := len(p.readOnlyLaunches(t)); n != 4 {
		t.Fatalf("the drafter launched %d times, want 4: once at the start and once per resume", n)
	}
}

// wantQuotaPark checks a quota park's data and the actions it allows.
func wantQuotaPark(t *testing.T, info runs.Info, resetsAt string, structured bool) {
	t.Helper()
	data, _ := info.Park.Data.(map[string]any)
	if got, _ := data["resets_at"].(string); got != resetsAt || data["structured"] != structured {
		t.Fatalf("park data = %v, want resets_at %q, structured %t", info.Park.Data, resetsAt, structured)
	}
	if want := []string{runs.ActionResume, runs.ActionStop, runs.ActionAbandon}; !slices.Equal(info.Actions, want) {
		t.Fatalf("a quota park allows %v, want %v", info.Actions, want)
	}
}
