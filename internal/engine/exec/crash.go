package exec

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"prodcaptain/internal/engine/model"
)

const stderrMarker = "\n[... stderr truncated ...]\n"

// maxCrashReasonRunes bounds the evidence line in a crash reason, which is
// shown in the console, state.json, and the run list.
const maxCrashReasonRunes = 300

func boundStderr(stderr string) string {
	stderr = strings.ToValidUTF8(stderr, "\uFFFD")
	if len(stderr) <= 4096 {
		return stderr
	}
	remaining := 4096 - len(stderrMarker)
	headEnd := remaining / 2
	for headEnd > 0 && !utf8.RuneStart(stderr[headEnd]) {
		headEnd--
	}
	tailStart := len(stderr) - (remaining - remaining/2)
	for tailStart < len(stderr) && !utf8.RuneStart(stderr[tailStart]) {
		tailStart++
	}
	return stderr[:headEnd] + stderrMarker + stderr[tailStart:]
}

func recordAgentCrash(ctx *model.ExecutionContext, step *model.Step, prefix string, attempt int, invocation *AgentInvocationResult, runErr error) {
	record := model.CrashRecord{StepID: step.ID, Prefix: prefix, Path: stepPath(ctx, step), Attempt: attempt, ExecutionSessionID: ctx.ExecutionSessionID}
	if invocation != nil {
		record.Stderr = boundStderr(invocation.Stderr)
		record.AgentSessionID = invocation.DiscoveredSessionID
		if record.AgentSessionID == "" {
			record.AgentSessionID = invocation.SessionID
		}
		if invocation.CrashError != "" {
			record.Error = invocation.CrashError
		}
		if invocation.CLILaunched || invocation.ExitCode != 0 {
			exit := invocation.ExitCode
			record.ExitCode = &exit
		}
	}
	if invocation != nil {
		record.Quota = invocation.Quota
		if r := invocation.ModelRefused; r != nil {
			refused := *r
			refused.Role = stepProfileName(step, ctx)
			record.ModelRefused = &refused
		}
	}
	if runErr != nil {
		record.Error = runErr.Error()
	}
	ctx.Crashes.Add(&record)
	ctx.StepFailure = model.CrashFailure(&record)
}

// ClassifyCrash formats the root reason for the crash that ended the run.
func ClassifyCrash(record *model.CrashRecord, repairAttempts int) string {
	if record == nil {
		return ""
	}
	name := record.StepID
	if name == "repair" && len(record.Path) >= 2 {
		name = record.Path[len(record.Path)-2].StepID + " repair"
	}
	message := firstCrashLine(record.Error)
	if message == "" && record.Quota != nil {
		message = record.Quota.Evidence
	}
	if r := record.ModelRefused; r != nil && record.Error == "" {
		message = ModelRefusalMessage(r)
	}
	if message == "" {
		message = firstCrashLine(record.Stderr)
	}
	if message == "" && record.ExitCode != nil {
		message = "exit code " + strconv.Itoa(*record.ExitCode)
	}
	if message == "" {
		message = "agent session did not finish"
	}
	if runes := []rune(message); len(runes) > maxCrashReasonRunes {
		message = string(runes[:maxCrashReasonRunes-1]) + "…"
	}
	kind := model.CrashFailure(record).Kind
	reason := name + " failed (" + string(kind) + "): " + message
	if repairAttempts > 0 {
		reason += fmt.Sprintf(" after %d repair attempts", repairAttempts)
	}
	return reason
}

func firstCrashLine(value string) string {
	for _, line := range strings.Split(value, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// ModelRefusalMessage says that the CLI refused the role's model, in its own
// words (#93).
func ModelRefusalMessage(r *model.ModelRefusal) string {
	role := r.Role
	if role == "" {
		role = "the step's role"
	} else {
		role = "the role " + role
	}
	model := r.Model
	if model == "" {
		model = "its default model"
	}
	message := "the CLI refused " + model + ", the model of " + role
	if r.Evidence != "" {
		message += " (" + r.Evidence + ")"
	}
	return message
}

// ModelRefusalNext is the resume that runs the run called run again with
// role on another model (J5.3, #93): ProdCaptain never chooses one (P9), so
// <model> is the operator's to fill in. It is "" when the role isn't known.
func ModelRefusalNext(run string, r *model.ModelRefusal) string {
	if r == nil || r.Role == "" {
		return ""
	}
	return "prodcaptain resume " + run + " --role " + r.Role + " --model <model>"
}
