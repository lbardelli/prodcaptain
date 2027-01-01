package content_test

import (
	"io/fs"
	"path"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/handoff"
)

// #175: every handoff check names the agent step that wrote the handoff, the
// last agent step before it in its own scope, so an invalid handoff goes back
// to the step that wrote it. Sent back, that step runs again with only the
// steps that make its prompt: no delivery built-in and no other agent step,
// which would refuse its uncommitted edits or decide anew what it is given.
// develop-issue's implement runs again from criteria.commands, whose record
// of the criteria found before the implementation its prompt reads (#68),
// after the read-only step that found them.
func TestEveryHandoffCheckNamesItsAgentStep(t *testing.T) {
	files, err := fs.Glob(prodcaptain.Content, "workflows/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	checked, starts := 0, map[string]int{}
	var walk func(file string, scope []model.Step)
	walk = func(file string, scope []model.Step) {
		writer, at := "", -1
		for i := range scope {
			s := &scope[i]
			if s.StepType() == "agent" && s.Agent != "" {
				writer, at = s.ID, i
			}
			if s.Builtin == handoff.ValidateName {
				checked++
				if got := s.With["agent"]; got != writer {
					t.Errorf("%s: step %s checks the handoff of agent step %q; the last agent step before it in its scope is %q", path.Base(file), s.ID, got, writer)
				}
				if at < 0 {
					continue
				}
				start := exec.PromptStart(scope, at)
				for _, r := range scope[start:at] {
					if r.StepType() == "agent" || strings.HasPrefix(r.Builtin, "deliver.") {
						t.Errorf("%s: sending its handoff back to %s runs %s again", path.Base(file), writer, r.ID)
					}
				}
				if path.Base(file) == "develop-issue-v1.0.yaml" && writer == "implement" {
					starts[scope[start].ID]++
				}
			}
			walk(file, s.Steps)
		}
	}
	for _, f := range files {
		walk(f, parse(t, prodcaptain.Content, f).Steps)
	}
	if starts["unrunnable"] != 1 || len(starts) != 1 {
		t.Errorf("develop-issue's implement runs again from %v; want criteria.commands, which its prompt reads", starts)
	}
	if checked == 0 {
		t.Fatal("no workflow checks a handoff")
	}
}
