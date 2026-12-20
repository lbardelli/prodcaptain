package selection

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
)

// IndependenceFile is the independence record's name in the run folder.
const IndependenceFile = "independence.json"

// The independence statuses. A reduced independence is recorded and shown;
// it never stops a run.
const (
	Independent = "independent"
	Reduced     = "reduced"
)

// UnknownFamily is the family of a model ID ModelFamily can't place.
const UnknownFamily = "unknown"

var oSeries = regexp.MustCompile(`^o[0-9]`)

// ModelFamily is the family of a model ID: anthropic, openai or google, or
// UnknownFamily (OldFactory selection.go, modelFamily).
func ModelFamily(model string) string {
	m := strings.ToLower(model)
	switch {
	case m == "":
		return UnknownFamily
	case strings.Contains(m, "claude") || strings.HasPrefix(m, "opus") || strings.HasPrefix(m, "sonnet") ||
		strings.HasPrefix(m, "haiku") || strings.HasPrefix(m, "fable"):
		return "anthropic"
	case strings.HasPrefix(m, "gpt") || oSeries.MatchString(m) ||
		strings.Contains(m, "codex") || strings.HasPrefix(m, "chatgpt"):
		return "openai"
	case strings.HasPrefix(m, "gemini"):
		return "google"
	}
	return UnknownFamily
}

// Side is one side of the review's independence: the role, the provider it
// runs on, its model (nil when the run leaves it to the CLI) and that model's
// family.
type Side struct {
	Role   string  `json:"role"`
	CLI    string  `json:"cli"`
	Model  *string `json:"model"`
	Family string  `json:"family"`
}

// Independence is the run's independence.json: whether the reviewer and the
// challenger run models of different families.
type Independence struct {
	V          int    `json:"v"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Reviewer   Side   `json:"reviewer"`
	Challenger Side   `json:"challenger"`
}

// SideOf is a role's side, from its pin.
func SideOf(role string, pin config.RolePin) Side {
	s := Side{Role: role, CLI: pin.Provider, Family: ModelFamily(pin.Model)}
	if pin.Model != "" {
		model := pin.Model
		s.Model = &model
	}
	return s
}

// Decide decides independence by the model family each side runs, never by
// the CLI: a family that can't be determined is reduced (OldFactory selection.go,
// writeIndependence).
func Decide(reviewer, challenger Side) Independence {
	d := Independence{V: 1, Status: Reduced, Reviewer: reviewer, Challenger: challenger}
	switch {
	case reviewer.Family == UnknownFamily || challenger.Family == UnknownFamily:
		d.Reason = "a model family could not be determined: set the role's model in the profile or the settings"
	case reviewer.Family == challenger.Family:
		d.Reason = "reviewer and challenger share the " + reviewer.Family + " family"
	default:
		d.Status, d.Reason = Independent, "different model families"
	}
	return d
}

// WriteIndependence decides the independence of the reviewer and the
// challenger and writes it to the run's independence.json. A model the run's
// model list names has the family listed there. A side whose step
// has run is decided by the role, provider and model its agent last started
// as and on, which a later pin change doesn't alter until the step runs
// again. A side whose step hasn't run is decided by the run's pins, with
// every later change applied: by the role resume --role recorded for it, if
// any. The reason names a step that ran, or will run, as another role (J3.8,
// J5.3).
func WriteIndependence(runDir string, pins profile.Pins) (Independence, error) {
	life, err := stateio.ReadLifecycle(runDir)
	if err != nil {
		return Independence{}, err
	}
	var sides [2]Side
	var ranAs []string
	for i, role := range []string{"reviewer", "challenger"} {
		as := role
		if run, ok := agentRunOf(pins, life, role); ok {
			as, sides[i] = run.Role, SideOf(role, config.RolePin{Provider: run.CLI, Model: run.Model})
		} else {
			as = pendingRoleOf(pins, life, role)
			pin, err := Role(pins, as)
			if err != nil {
				return Independence{}, err
			}
			sides[i] = SideOf(role, pin)
		}
		// The run's model list names a listed model's family; an unlisted
		// one is told from its ID.
		if model := sides[i].Model; model != nil {
			if family := pins.Family(sides[i].CLI, *model); family != "" {
				sides[i].Family = family
			}
		}
		if as != role {
			ranAs = append(ranAs, "the "+role+"'s step ran as the "+as)
		}
	}
	d := Decide(sides[0], sides[1])
	if len(ranAs) > 0 {
		d.Reason += " (" + strings.Join(ranAs, "; ") + ")"
	}
	if err := stateio.WriteJSONDurable(filepath.Join(runDir, IndependenceFile), d); err != nil {
		return Independence{}, fmt.Errorf("write %s: %w", IndependenceFile, err)
	}
	return d, nil
}

// agentRunOf is the agent role's step last started: that of a step whose
// own role is role, which is the role its first resume --role changed it
// from, or else the role it ran as. ok is false when no such step started.
func agentRunOf(pins profile.Pins, life model.Lifecycle, role string) (run model.AgentRun, ok bool) {
	for _, path := range slices.Sorted(maps.Keys(life.AgentRuns)) {
		r := life.AgentRuns[path]
		if ownRole(pins, path, r.Role) == role {
			run, ok = r, true
		}
	}
	return run, ok
}

// ownRole is the role of the step at path: the role its first resume --role
// changed it from, else the role it ran as.
func ownRole(pins profile.Pins, path, ran string) string {
	for _, c := range pins.Changes {
		if p, ok := profile.StepOfRoleKey(c.Key); ok && p == path {
			return c.From
		}
	}
	return ran
}

// pendingRoleOf is the role role's step, not started yet, will run as: the
// role resume --role recorded for it and its agent hasn't started as, else
// its own.
func pendingRoleOf(pins profile.Pins, life model.Lifecycle, role string) string {
	path, pending := pins.PendingStepRole(life.PinChangesApplied)
	if path != "" && ownRole(pins, path, "") == role {
		return pending
	}
	return role
}
