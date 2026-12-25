package prodcaptain_test

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"

	"prodcaptain"
)

// docTriageFile is the doc triage workflow's file (J6), and runDocTriage the
// command that starts it, however it is spaced.
var (
	docTriageFile = regexp.MustCompile(`^doc-triage-v[0-9]+\.[0-9]+\.yaml$`)
	runDocTriage  = regexp.MustCompile(`\brun\s+doc-triage\b`)
)

// docTriageStarts lists every way the content starts doc triage without the
// operator: a workflow that runs it as a sub-workflow, a command or script
// step (a hook) or any text of a workflow or skill that runs `prodcaptain run
// doc-triage`, and, in its own workflow, a loop that runs it again (a timer),
// a command or script step, or a sub-workflow. ok is false when the content
// ships no doc triage workflow.
func docTriageStarts(t *testing.T, content fs.FS) (starts []string, ok bool) {
	t.Helper()
	workflows, err := fs.Glob(content, "workflows/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range workflows {
		data, err := fs.ReadFile(content, file)
		if err != nil {
			t.Fatal(err)
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		own := docTriageFile.MatchString(path.Base(file))
		ok = ok || own
		var walk func(n *yaml.Node)
		walk = func(n *yaml.Node) {
			if n.Kind == yaml.ScalarNode && runDocTriage.MatchString(n.Value) {
				starts = append(starts, fmt.Sprintf("%s:%d runs `prodcaptain run doc-triage`", file, n.Line))
			}
			if n.Kind != yaml.MappingNode {
				for _, c := range n.Content {
					walk(c)
				}
				return
			}
			for i := 0; i+1 < len(n.Content); i += 2 {
				key, value := n.Content[i].Value, n.Content[i+1]
				switch {
				case key == "description":
					// Words for the operator, which nothing runs: they may say
					// how the operator starts it.
					continue
				case key == "workflow" && docTriageFile.MatchString(path.Base(value.Value)):
					starts = append(starts, fmt.Sprintf("%s:%d runs %s as a sub-workflow", file, n.Content[i].Line, value.Value))
				case own && slices.Contains([]string{"command", "script", "loop", "workflow"}, key):
					starts = append(starts, fmt.Sprintf("%s:%d has a %s step", file, n.Content[i].Line, key))
				}
				walk(value)
			}
		}
		walk(&doc)
	}
	skills, err := fs.Glob(content, "skills/*/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range skills {
		data, err := fs.ReadFile(content, file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if runDocTriage.MatchString(line) {
				starts = append(starts, fmt.Sprintf("%s:%d tells an agent to run doc triage", file, i+1))
			}
		}
	}
	return starts, ok
}

// TestDocTriageHasNoSchedule (P29, D2): doc triage runs only when the
// operator starts it. No embedded workflow starts it from a hook, a timer or
// another workflow, and no skill tells an agent to.
func TestDocTriageHasNoSchedule(t *testing.T) {
	t.Parallel()
	starts, ok := docTriageStarts(t, prodcaptain.Content)
	if !ok {
		t.Fatal("the content ships no doc-triage workflow")
	}
	for _, s := range starts {
		t.Errorf("doc triage is started without the operator: %s", s)
	}

	// The check finds each way in: a sub-workflow, a hook's command, a loop
	// in its own workflow, and a skill that runs it.
	own, err := fs.ReadFile(prodcaptain.Content, "workflows/doc-triage-v1.0.yaml")
	if err != nil {
		t.Fatal(err)
	}
	planted := fstest.MapFS{
		"workflows/doc-triage-v1.0.yaml": {Data: append(own, []byte("  - id: again\n    loop: {max: 3}\n    steps: []\n")...)},
		"workflows/other-v1.0.yaml": {Data: []byte("name: other\nsteps:\n  - id: triage\n    workflow: doc-triage-v1.0.yaml\n" +
			"  - id: hook\n    command: prodcaptain  run doc-triage\n")},
		"skills/x/SKILL.md": {Data: []byte("# X\n\nWhen done, run `prodcaptain run doc-triage`.\n")},
	}
	starts, _ = docTriageStarts(t, planted)
	for _, want := range []string{
		"workflows/doc-triage-v1.0.yaml:", "has a loop step",
		"workflows/other-v1.0.yaml:4 runs doc-triage-v1.0.yaml as a sub-workflow",
		"workflows/other-v1.0.yaml:6 runs `prodcaptain run doc-triage`",
		"skills/x/SKILL.md:3 tells an agent to run doc triage",
	} {
		if !slices.ContainsFunc(starts, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("the planted starts gave %q; want one with %q", starts, want)
		}
	}
}
