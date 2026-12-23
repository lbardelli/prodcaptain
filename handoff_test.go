package prodcaptain_test

import (
	"io/fs"
	"path"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/handoff"
)

// #175: every handoff check names the agent step that wrote the handoff, the
// last agent step before it in its own scope, so an invalid handoff goes back
// to the step that wrote it.
func TestEveryHandoffCheckNamesItsAgentStep(t *testing.T) {
	files, err := fs.Glob(prodcaptain.Content, "workflows/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	var walk func(file string, scope []model.Step)
	walk = func(file string, scope []model.Step) {
		writer := ""
		for i := range scope {
			s := &scope[i]
			if s.StepType() == "agent" && s.Agent != "" {
				writer = s.ID
			}
			if s.Builtin == handoff.ValidateName {
				checked++
				if got := s.With["agent"]; got != writer {
					t.Errorf("%s: step %s checks the handoff of agent step %q; the last agent step before it in its scope is %q", path.Base(file), s.ID, got, writer)
				}
			}
			walk(file, s.Steps)
		}
	}
	for _, f := range files {
		walk(f, parse(t, prodcaptain.Content, f).Steps)
	}
	if checked == 0 {
		t.Fatal("no workflow checks a handoff")
	}
}
