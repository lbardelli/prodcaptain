package selection

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"prodcaptain/internal/engine/config"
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
// challenger the run pins, with every later pin change applied, and writes
// it to the run's independence.json. A resume on another provider or model
// writes it again. A side whose step resume --role ran as another role is
// decided by that role's pin, and the reason names it (J3.8, J5.3).
func WriteIndependence(runDir string, pins profile.Pins) (Independence, error) {
	var sides [2]Side
	var ranAs []string
	for i, role := range []string{"reviewer", "challenger"} {
		as := stepRoleOf(pins, role)
		pin, err := Role(pins, as)
		if err != nil {
			return Independence{}, err
		}
		sides[i] = SideOf(role, pin)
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

// stepRoleOf is the role role's step runs as: the role the last resume
// --role change of a step that ran as role names, or role itself.
func stepRoleOf(pins profile.Pins, role string) string {
	as, origin := role, map[string]string{} // the role each step ran as first
	for _, c := range pins.Changes {
		path, ok := profile.StepOfRoleKey(c.Key)
		if !ok {
			continue
		}
		if _, seen := origin[path]; !seen {
			origin[path] = c.From
		}
		if origin[path] == role {
			as = c.To
		}
	}
	return as
}
