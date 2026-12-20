package runs

import (
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
)

// QuotaPark is the data of a quota park.
type QuotaPark struct {
	// ResetsAt is when the account's limit resets, in RFC 3339, or empty
	// when the CLI didn't say.
	ResetsAt string `json:"resets_at,omitempty"`
	// Structured is true when the CLI reported the quota in a structured
	// field, or the account confirmed it; false for a text-only match.
	Structured bool `json:"structured"`
}

// quotaPark is the park of a run that failed on its account's usage limit:
// no account is left to switch to, so the run waits for the reset (ADR-008).
// A text-only quota, which never switches accounts, parks the same way. It is
// nil for any other end. The engine keeps the failure in the state, so resume
// runs the failed step again as it does for a failed run.
func quotaPark(s *runner.PostFinalizationSummary, runID string) *model.Park {
	origin := s.Failure.Origin
	if s.Result != runner.ResultFailed || s.Failure.Kind != model.FailureQuota || origin == nil || origin.Quota == nil {
		return nil
	}
	q := origin.Quota
	data := QuotaPark{Structured: q.Structured}
	park := &model.Park{Kind: model.ParkQuota, Step: crashStep(origin), Data: data}
	switch {
	case !q.Structured:
		park.Reason = "the agent reported a usage limit that its CLI could not confirm: " + q.Evidence
		park.Next = "check the account's usage, then run prodcaptain resume " + runID
	case q.ResetsAt > 0:
		reset := time.Unix(q.ResetsAt, 0)
		data.ResetsAt = reset.UTC().Format(time.RFC3339)
		park.Data = data
		park.Reason = "the account hit its usage limit, which resets at " + reset.Local().Format("2006-01-02 15:04 MST") + ": " + q.Evidence
		park.Next = "after " + reset.Local().Format("2006-01-02 15:04 MST") + ", run prodcaptain resume " + runID
	default:
		park.Reason = "the account hit its usage limit: " + q.Evidence
		park.Next = "once the account's usage limit resets, run prodcaptain resume " + runID
	}
	return park
}

// crashStep is the path of step IDs of the step a crash record names, as a
// park names its step: loop iterations, sub-workflow names and repair
// attempts are not part of it.
func crashStep(record *model.CrashRecord) string {
	ids := make([]string, 0, len(record.Path))
	for _, segment := range record.Path {
		if segment.StepID != "" && segment.RepairAttempt == nil {
			ids = append(ids, segment.StepID)
		}
	}
	if len(ids) == 0 {
		return record.StepID
	}
	return strings.Join(ids, "/")
}
