package content_test

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/flowctl"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/workflowcatalog"
)

// blockerWords are the names a blocker goes by. A blocker is a park, never a
// skip: the built-in that finds one returns blocked, so no condition may read
// one (architecture, Built-in steps).
var blockerWords = []string{"blocked", "blocker", "blockers"}

// conditionsReadingBlockers returns each skip_if or break_if in steps whose
// capture reference names a blocker, as "<step id>: <condition>".
func conditionsReadingBlockers(t *testing.T, steps []model.Step) []string {
	t.Helper()
	var found []string
	for i := range steps {
		step := &steps[i]
		for field, value := range map[string]string{"skip_if": step.SkipIf, "break_if": step.BreakIf} {
			if value == "" {
				continue
			}
			parse := flowctl.ParseSkipIf
			if field == "break_if" {
				parse = flowctl.ParseBreakIf
			}
			cond, err := parse(value)
			if err != nil {
				t.Errorf("step %q: %v", step.ID, err)
				continue
			}
			for _, part := range strings.Split(cond.Ref, ".") {
				if slices.Contains(blockerWords, strings.ToLower(part)) {
					found = append(found, step.ID+": "+value)
				}
			}
		}
		found = append(found, conditionsReadingBlockers(t, step.Steps)...)
	}
	return found
}

// No embedded workflow's condition reads a blocker.
func TestNoEmbeddedConditionReadsBlocker(t *testing.T) {
	// Walk the whole tree with the catalog's extension rule, so a nested or
	// .yml workflow is checked too.
	var files []string
	err := fs.WalkDir(prodcaptain.Content, "workflows", func(file string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && workflowcatalog.HasYAMLExtension(file) {
			files = append(files, file)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := fs.ReadFile(prodcaptain.Content, file)
		if err != nil {
			t.Fatal(err)
		}
		w, err := loader.ParseWorkflowSource(data, path.Base(file), loader.Options{})
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		if found := conditionsReadingBlockers(t, w.Steps); len(found) > 0 {
			t.Errorf("%s: conditions read a blocker, which must park instead: %v", file, found)
		}
	}
}

// The check above finds a blocker read at any depth, so it does not pass only
// because no embedded workflow reads one.
func TestConditionsReadingBlockersDetects(t *testing.T) {
	steps := []model.Step{
		{ID: "ok", SkipIf: "{{review.accepted_count}} == 0"},
		{ID: "loop", Steps: []model.Step{
			{ID: "skip", SkipIf: "{{handoff.blocked}} == null"},
			{ID: "brk", BreakIf: "{{blockers}}"},
		}},
	}
	got := conditionsReadingBlockers(t, steps)
	want := []string{"skip: {{handoff.blocked}} == null", "brk: {{blockers}}"}
	if !slices.Equal(got, want) {
		t.Fatalf("found %v, want %v", got, want)
	}
}
