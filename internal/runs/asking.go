package runs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
)

// AskingFile is the run folder's record of where the run's interactive steps
// ask the operator (ADR-019): {"in": "box"} or {"in": "terminal"}. The command
// that last started the run's driver decides it, through LaunchOptions.Asking:
// the extension, over the JSON interface, asks in the box; a person at the
// command line in a terminal, as before. A run with none asks in a terminal.
const AskingFile = "asking.json"

// Where a run's interactive steps ask.
const (
	// InBox runs an interactive step in the driver, headless, and parks the
	// run at each of its questions, which the extension's box shows.
	InBox = "box"
	// InTerminal parks the run at an interactive step, which
	// `prodcaptain resume <run> --attach` runs in a terminal (ADR-009).
	InTerminal = "terminal"
)

// Asking is where the interactive steps of the run in dir ask.
func Asking(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, AskingFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return InTerminal
	}
	var a struct {
		In string `json:"in"`
	}
	if json.Unmarshal(data, &a) != nil || a.In != InBox {
		return InTerminal
	}
	return InBox
}

// NeedsAttach reports whether a person at the command line resumes the run info
// with `prodcaptain resume <run> --attach`: it waits at an interactive step, and
// a plain resume there is refused with ErrAttach, wherever the run asked before.
func NeedsAttach(info Info) bool {
	if info.Park == nil || info.Park.Kind != model.ParkTerminal {
		return false
	}
	// A run whose contracts changed goes back to its gate, by a plain resume.
	gate, err := Reopens(info.Dir)
	return err != nil || gate == ""
}

// setAsking records where the interactive steps of the run in dir ask.
func setAsking(dir, in string) error {
	if in != InBox && in != InTerminal {
		return fmt.Errorf("an interactive step asks in the %s or in a %s, not %q", InBox, InTerminal, in)
	}
	// A run with no record asks in a terminal already.
	if Asking(dir) == in {
		return nil
	}
	return stateio.WriteJSONDurable(filepath.Join(dir, AskingFile), map[string]string{"in": in})
}

// StepQuestion reports whether the park is an interactive step's pause in
// the box: a form park whose data is the step's question (ask.View).
func StepQuestion(p *model.Park) bool {
	if p == nil || p.Kind != model.ParkForm {
		return false
	}
	switch d := p.Data.(type) {
	case ask.View:
		return d.Kind == ask.Kind
	case *ask.View:
		return d != nil && d.Kind == ask.Kind
	case map[string]any:
		return d["kind"] == ask.Kind
	}
	return false
}

// atInteractiveStep reports whether the park is at an interactive step: a
// terminal park, or the step's pause in the box.
func atInteractiveStep(p *model.Park) bool {
	return p != nil && (p.Kind == model.ParkTerminal || StepQuestion(p))
}

// Doing is what the agent of the running run's step that asks in the box is
// doing, as the Run screen shows it (ADR-019); "" when it records nothing.
func Doing(info Info) string {
	if info.Status != Running {
		return ""
	}
	a, ok := ask.ReadActivity(info.Dir)
	if !ok {
		return ""
	}
	return a.Doing
}
