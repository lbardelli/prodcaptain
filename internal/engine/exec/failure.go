package exec

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
)

// RecordPreStartFailure records a step error that occurred before a process
// started, replacing any earlier failure.
func RecordPreStartFailure(ctx *model.ExecutionContext, step *model.Step, prefix string, err error) {
	ctx.LastFailure = &model.FailureRecord{StepID: step.ID, Prefix: prefix, Stderr: err.Error()}
}

// errorOutcome is how a step whose work returned err ends: aborted when the
// run was canceled, so it can resume, and failed otherwise.
func errorOutcome(err error) StepOutcome {
	if errors.Is(err, ErrRunInterrupted) {
		return OutcomeAborted
	}
	return OutcomeFailed
}

// endStepOnError emits the step_end of a step whose work returned err, with
// the error added to data. Only a failed step leaves a failure record: a
// canceled run has nothing to repair or report.
func endStepOnError(ctx *model.ExecutionContext, step *model.Step, prefix string, startTime time.Time, err error, data map[string]any) (StepOutcome, error) {
	outcome := errorOutcome(err)
	if outcome == OutcomeFailed {
		RecordPreStartFailure(ctx, step, prefix, err)
	}
	if data == nil {
		data = map[string]any{}
	}
	data["error"] = err.Error()
	emitStepEnd(ctx, prefix, startTime, string(outcome), data, step)
	return outcome, err
}

// recordCheckFailure updates ctx.LastFailure from a shell or script check's
// process result: on non-zero exit it builds a FailureRecord naming the
// check (by its own audit prefix and attempt) and its guarded execution (if
// one ran earlier in this scope); on success it clears any earlier failure
// record from this same check. prefix and attempt are the check's own audit
// identity, matching the prefix and identity.attempt on its step_end.
//
// Returns an error when a guarded execution reference exists but could not
// be rebuilt from audit: repair evidence would otherwise be materially
// incomplete (an empty guarded response), so the caller must not proceed as
// if nothing was guarding this check.
func recordCheckFailure(ctx *model.ExecutionContext, step *model.Step, outcome StepOutcome, prefix string, attempt, exitCode int, stdout, stderr string, log Logger) error {
	if outcome != OutcomeFailed {
		ctx.LastFailure = nil
		return nil
	}
	record := &model.FailureRecord{
		StepID: step.ID, Prefix: prefix, Attempt: attempt,
		ExitCode: exitCode, Stdout: stdout, Stderr: stderr,
	}
	guarded, err := resolveGuardedExecution(ctx, log)
	if err != nil {
		return err
	}
	record.Guarded = guarded
	ctx.LastFailure = record
	return nil
}

// resolveGuardedExecution returns the scope's guarded execution, rebuilding
// it from audit when only the persisted reference survived an interruption
// between the agent step and this check (the in-memory record carries no
// response in that case). When reconstruction fails, the caller must not
// silently proceed with an empty guarded response: durable evidence for the
// declared guarded execution is missing, which would make any repair attempt
// act on incomplete information.
func resolveGuardedExecution(ctx *model.ExecutionContext, log Logger) (*model.AgentExecutionRecord, error) {
	guarded := ctx.LastAgentExecution
	if guarded == nil {
		return nil, nil
	}
	if guarded.Response != "" || ctx.SessionDir == "" {
		return guarded, nil
	}
	rebuilt, err := LoadAgentExecution(ctx.SessionDir, guarded.Ref)
	if err != nil {
		wrapped := fmt.Errorf("rebuild guarded execution %s attempt %d: %w", guarded.Ref.Prefix, guarded.Ref.Attempt, err)
		if log != nil {
			log.Errorf("prodcaptain: %v\n", wrapped)
		}
		return nil, wrapped
	}
	return rebuilt, nil
}

// addGuardedLinkage adds guarded_prefix and guarded_attempt to a failed
// shell/script step_end's data when an agent execution ran earlier in the
// same scope. It is written regardless of whether the step declares repair.
func addGuardedLinkage(data map[string]any, outcome StepOutcome, ctx *model.ExecutionContext) {
	if outcome != OutcomeFailed || ctx.LastAgentExecution == nil {
		return
	}
	data["guarded_prefix"] = ctx.LastAgentExecution.Ref.Prefix
	data["guarded_attempt"] = ctx.LastAgentExecution.Ref.Attempt
}

// LoadAgentExecution rebuilds an AgentExecutionRecord from the event log at
// sessionDir by exact prefix and attempt: the agent's own step_end (stdout is
// its final response) plus any agent_call_end events nested under its
// prefix (their response field, labeled by call_id).
func LoadAgentExecution(sessionDir string, ref model.ExecutionRef) (*model.AgentExecutionRecord, error) {
	events, err := readAuditEvents(sessionDir)
	if err != nil {
		return nil, err
	}
	return agentExecutionFromEvents(events, sessionDir, ref)
}

// agentExecutionFromEvents is LoadAgentExecution over an already-parsed
// event log, so callers that have just read it do not read it again.
func agentExecutionFromEvents(events []audit.Record, sessionDir string, ref model.ExecutionRef) (*model.AgentExecutionRecord, error) {
	var record *model.AgentExecutionRecord
	for i := range events {
		event := &events[i]
		if event.Type != audit.EventStepEnd || event.Prefix() != ref.Prefix {
			continue
		}
		identity, _ := event.Data["identity"].(map[string]any)
		if intFromAny(identity["attempt"]) != ref.Attempt {
			continue
		}
		response, err := event.Text(sessionDir, "stdout")
		if err != nil {
			return nil, err
		}
		record = &model.AgentExecutionRecord{Ref: ref, Response: response}
	}
	if record == nil {
		return nil, fmt.Errorf("no step_end found in the event log for prefix %q attempt %d", ref.Prefix, ref.Attempt)
	}

	callPrefix := strings.TrimSuffix(ref.Prefix, "]") + ", call:"
	for i := range events {
		event := &events[i]
		if event.Type != audit.EventAgentCallEnd || !strings.HasPrefix(event.Prefix(), callPrefix) {
			continue
		}
		// parent_execution_attempt attributes this call to one specific
		// parent execution: without it, a resumed repair could pick up call
		// evidence from an earlier or later attempt of the same-prefix step.
		if intFromAny(event.Data["parent_execution_attempt"]) != ref.Attempt {
			continue
		}
		callID, _ := event.Data["call_id"].(string)
		response, err := event.Text(sessionDir, "response")
		if err != nil {
			return nil, err
		}
		record.CallResponses = append(record.CallResponses, model.CallResponse{CallID: callID, Response: response})
	}
	return record, nil
}

// RestoreLastFailureForResume rebuilds ctx.LastFailure from the event log for
// an open repair frame just restored on resume. ctx.LastFailure itself is
// never persisted to state.json, but the repair evidence block (the check's
// stdout/stderr and the guarded agent's response) is required again whenever
// a resumed run re-enters the cycle: at the check for the inline and
// checking/repairing phases, and at the rerun target for the replaying
// phase. The check's own stdout/stderr/exit code are rebuilt from the most
// recent repair_attempt_start event under the check's own owning audit
// prefix, when one exists. A check that was blocked on its very first
// failure never reaches the repair budget loop, so no such event exists; in
// that case the output is taken from the check's own most recent failed
// step_end, which carries the same fields. The guarded execution named by
// frame.Guarded is always rebuilt when present, since it is the evidence a
// resumed rerun target's prompt actually needs.
func RestoreLastFailureForResume(ctx *model.ExecutionContext) error {
	frame := ctx.RepairFrame
	if frame == nil {
		return nil
	}
	owningPrefix := auditBuildPrefixForOwningCheck(ctx, frame.CheckID)

	events, err := readAuditEvents(ctx.SessionDir)
	if err != nil {
		return fmt.Errorf("rebuild repair evidence for resumed check %q: %w", frame.CheckID, err)
	}
	record := &model.FailureRecord{StepID: frame.CheckID, Prefix: owningPrefix}
	var evidence *audit.Record
	for i := range events {
		event := &events[i]
		if event.Type != audit.EventRepairAttemptStart || event.Prefix() != owningPrefix {
			continue
		}
		// An attempt re-armed after an absorbed replay failure carries no check result.
		if _, hasResult := event.Data["exit_code"]; !hasResult {
			continue
		}
		evidence = event
	}
	if evidence == nil {
		for i := range events {
			event := &events[i]
			if event.Type == audit.EventStepEnd && event.Prefix() == owningPrefix && event.Data["outcome"] == "failed" {
				evidence = event
			}
		}
	}
	if evidence != nil {
		record.ExitCode = intFromAny(evidence.Data["exit_code"])
		var stdoutErr, stderrErr error
		record.Stdout, stdoutErr = evidence.Text(ctx.SessionDir, "stdout")
		record.Stderr, stderrErr = evidence.Text(ctx.SessionDir, "stderr")
		if err := errors.Join(stdoutErr, stderrErr); err != nil {
			return fmt.Errorf("rebuild repair evidence for resumed check %q: %w", frame.CheckID, err)
		}
	}
	if frame.Guarded != nil {
		guarded, err := agentExecutionFromEvents(events, ctx.SessionDir, *frame.Guarded)
		if err != nil {
			return fmt.Errorf("rebuild guarded execution for resumed repair: %w", err)
		}
		record.Guarded = guarded
	}
	ctx.LastFailure = record
	return nil
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}

// readAuditEvents reads the run's event log. A line that does not parse is
// skipped: the evidence a caller needs is then reported as missing.
func readAuditEvents(sessionDir string) ([]audit.Record, error) {
	data, err := os.ReadFile(filepath.Join(sessionDir, audit.EventsFile)) // #nosec G304 -- session dir is Runner-owned
	if err != nil {
		return nil, fmt.Errorf("read event log: %w", err)
	}
	var events []audit.Record
	for line := range bytes.Lines(data) {
		if event, err := audit.ParseRecord(line); err == nil {
			events = append(events, event)
		}
	}
	return events, nil
}

// ClassifyFailure renders the classified root failure reason for a failing
// step: the step ID, then "failed:", then the first non-empty line of
// stderr (or the exit code when stderr is empty), then a blocked clause and
// a repair-attempts clause when the repair executor recorded them.
func ClassifyFailure(record *model.FailureRecord) string {
	var sb strings.Builder
	if line := firstLine(record.Stderr); line != "" {
		label := ""
		if record.OutputBeforeRepair {
			label = "before repair: "
		}
		fmt.Fprintf(&sb, "%s failed: %s%s", record.StepID, label, line)
	} else {
		fmt.Fprintf(&sb, "%s failed with exit code %d", record.StepID, record.ExitCode)
		if record.OutputBeforeRepair {
			sb.WriteString(" before repair")
		}
	}
	if record.Blocked {
		fmt.Fprintf(&sb, "; blocked: %s", firstLine(record.BlockedBy))
	}
	if record.RepairAttempts > 0 {
		fmt.Fprintf(&sb, " after %d repair attempts", record.RepairAttempts)
	}
	return sb.String()
}

// firstLine returns the first non-empty (after trimming) line of s, skipping
// any leading blank lines. Returns "" when every line is blank.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
