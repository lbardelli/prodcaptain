package checks

import (
	"encoding/json"
	"slices"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/runs"
)

// A setup block (#357; #332, J1.7, J5.11): a run parked as blocked because a
// check couldn't run, or the agent couldn't run something, for its
// environment, never for the project's code. Its main action is Fix setup,
// `prodcaptain setup --fix --for=<run>`; for a pending delivery, it opens the
// setup view at its question (#350, J5.7).

// The kinds of setup block, by where the run stopped.
const (
	// BlockPreflight: the preflight found a tool or the platform missing.
	BlockPreflight = "preflight"
	// BlockChecks: a required check couldn't run, and the delivery is pending.
	BlockChecks = "checks"
	// BlockAgent: the agent stopped as blocked on something it couldn't run.
	BlockAgent = "agent"
)

// SetupBlock is why a blocked run waits for setup.
type SetupBlock struct {
	Kind string `json:"kind"`
	// Reason is one plain sentence.
	Reason string `json:"reason"`
	// Check is the check whose outstanding requirement a pending delivery
	// waits for, when Kind is BlockChecks (#350).
	Check string `json:"check,omitempty"`
}

// SetupBlockOf tells whether the blocked run info waits for its project's
// setup, and why. It is nil for any other cause: a contract waiting for
// approval, a review finding, a code failure, which have their own actions.
func SetupBlockOf(home string, info runs.Info) *SetupBlock {
	if info.Status != string(model.ParkBlocked) || info.Park == nil || info.Park.Kind != model.ParkBlocked {
		return nil
	}
	if parkSetup(info.Park) {
		return &SetupBlock{Kind: BlockPreflight, Reason: oneSentence(info.Park.Reason, "")}
	}
	if reqs, err := ReadRequirements(home, info.Project); err == nil {
		for _, q := range reqs {
			if slices.ContainsFunc(q.Deliveries, func(d Delivery) bool { return d.Run == info.ID }) {
				return &SetupBlock{Kind: BlockChecks, Reason: q.Text, Check: q.Check}
			}
		}
	}
	if r, ok := handoff.RerunOf(info.Park); ok {
		// The agent's own words don't say whether the cause is setup: the
		// project's last diagnosis does, by a check that can't run.
		if d, err := ReadDiagnosis(home, info.Project); err == nil && d != nil {
			for _, c := range d.Checks {
				if c.State == StateRepairable || c.State == StateOperator {
					return &SetupBlock{Kind: BlockAgent, Reason: oneSentence(r.Reason, "")}
				}
			}
		}
	}
	return nil
}

// parkSetup reports whether the park's data carries the preflight's setup mark.
func parkSetup(p *model.Park) bool {
	if p.Data == nil {
		return false
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return false
	}
	var d struct {
		Setup bool `json:"setup"`
	}
	return json.Unmarshal(data, &d) == nil && d.Setup
}

// Fixable reports whether, after a fix, the block's cause is gone, so the run
// can continue: a pending delivery, when its requirement is met (the caller
// reads Fix's Met); a preflight block, always, since the preflight checks
// again; an agent block, when no check of the diagnosis still needs a repair
// or the operator.
func (b SetupBlock) Fixable(d Diagnosis, met bool) bool {
	switch b.Kind {
	case BlockChecks:
		return met
	case BlockAgent:
		return !slices.ContainsFunc(d.Checks, func(c CheckDiagnosis) bool {
			return c.State == StateRepairable || c.State == StateOperator
		})
	}
	return true
}

// FixedLines are the changes a fix made, one line each, for the agent that
// runs again.
func FixedLines(rep FixReport) []string {
	var out []string
	for _, f := range rep.Fixed {
		out = append(out, "check "+f.ID+" can run now, by ProdCaptain's repair "+f.Repair)
	}
	for _, q := range rep.Met {
		out = append(out, "met: "+strings.TrimRight(q.Text, "."))
	}
	if len(out) == 0 {
		out = append(out, "what the check needed is in place now")
	}
	return out
}
