package exec

import (
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
)

// EmitAgentDeprecations surfaces structured profile alias warnings once per
// workflow run and retains the same evidence in the audit trail.
func EmitAgentDeprecations(ctx *model.ExecutionContext, log Logger, warnings []config.Deprecation) {
	if ctx == nil {
		return
	}
	if ctx.AgentDeprecations == nil {
		ctx.AgentDeprecations = model.NewAgentDeprecationState()
	}
	for _, warning := range warnings {
		if !ctx.AgentDeprecations.Mark(warning.Alias) {
			continue
		}
		message := warning.String()
		if log != nil {
			log.Printf("prodcaptain: warning: %s\n", message)
		}
		if ctx.AuditLogger != nil {
			ctx.AuditLogger.Emit(audit.Event{
				Timestamp: formatAuditTimestamp(time.Now()),
				Type:      audit.EventWarning,
				Data: map[string]any{
					"message":   message,
					"alias":     warning.Alias,
					"canonical": warning.Canonical,
				},
			})
		}
	}
}
