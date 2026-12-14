package prevalidate

import (
	"context"
	"strings"
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/steps"
)

func init() {
	steps.Register("test_prevalidate.known", func(context.Context, steps.Input) (steps.Result, error) {
		return steps.Result{Outcome: steps.OK()}, nil
	})
}

// E1 and E12: prevalidate checks a built-in's name against the registry, its
// with: references, and the capture each condition reads.
func TestPipelineChecksBuiltinsAndConditions(t *testing.T) {
	cases := []struct {
		name, steps, wantErr string
	}{
		{"registered builtin with captured references", `
  - id: classify
    builtin: test_prevalidate.known
    with:
      issue: "{{issue}}"
    capture: classify
  - id: fix
    builtin: test_prevalidate.known
    skip_if: "{{classify.class}} != bug"
`, ""},
		{"unregistered builtin", `
  - id: classify
    builtin: test_prevalidate.absent
`, "unknown builtin"},
		{"undefined with reference", `
  - id: classify
    builtin: test_prevalidate.known
    with:
      issue: "{{missing}}"
`, "undefined variable reference {{missing}}"},
		{"condition reads an undefined capture", `
  - id: first
    builtin: test_prevalidate.known
  - id: fix
    builtin: test_prevalidate.known
    skip_if: "{{missing.class}} == bug"
`, "undefined variable reference {{missing.class}}"},
		// Prevalidation uses the runtime placeholder grammar, so a dotted
		// reference is checked like a plain one.
		{"undefined dotted with reference", `
  - id: classify
    builtin: test_prevalidate.known
    with:
      number: "{{missing.number}}"
`, "undefined variable reference {{missing.number}}"},
		// The runtime reads a field only from a map capture, never from a
		// param or a built-in.
		{"field of a param", `
  - id: classify
    builtin: test_prevalidate.known
    with:
      number: "{{issue.number}}"
`, `field reference {{issue.number}} needs a map capture, and "issue" is not a capture`},
		{"field of a built-in in a condition", `
  - id: classify
    builtin: test_prevalidate.known
    skip_if: "{{step_id.name}} == x"
`, `field reference {{step_id.name}} needs a map capture`},
		// A group shares its parent's capture map at run time.
		{"condition reads a capture made inside an earlier group", `
  - id: prepare
    steps:
      - id: classify
        builtin: test_prevalidate.known
        capture: classify
  - id: fix
    builtin: test_prevalidate.known
    skip_if: "{{classify.class}} != bug"
`, ""},
		{"quoted literal is not a reference", `
  - id: first
    builtin: test_prevalidate.known
    capture: first
  - id: fix
    builtin: test_prevalidate.known
    skip_if: '{{first.class}} == "{{missing}}"'
`, ""},
		{"break_if reads its own step's capture", `
  - id: cycle
    loop:
      max: 3
    steps:
      - id: review
        builtin: test_prevalidate.known
        capture: review
        break_if: "{{review.accepted_count}} == 0"
`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeWorkflow(t, t.TempDir(), "root-v1.0.yaml", "name: root\nparams:\n  - name: issue\nsteps:"+tc.steps)
			opts, _, _ := fakeOptions(t, &config.Config{})
			_, err := Pipeline(root, map[string]string{"issue": "6"}, Strict, opts)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("Pipeline error = %v, want none", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("Pipeline error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
