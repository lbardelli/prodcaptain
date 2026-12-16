package loader

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/workflowcatalog"
)

func TestLoadWorkflow(t *testing.T) {
	// the engine fixtures live in internal/engine/testdata
	testdata := filepath.Join("..", "testdata")

	t.Run("loads a valid workflow from YAML", func(t *testing.T) {
		w, err := LoadWorkflow(filepath.Join(testdata, "valid-workflow-v1.0.yaml"), Options{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Name == "" {
			t.Fatal("expected workflow name")
		}
		if len(w.Steps) == 0 {
			t.Fatal("expected steps")
		}
	})

	t.Run("loads a minimal workflow with defaults", func(t *testing.T) {
		w, err := LoadWorkflow(filepath.Join(testdata, "minimal-workflow-v1.0.yaml"), Options{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w.Params == nil {
			t.Fatal("expected params to be initialized")
		}
	})

	t.Run("throws for workflow with empty steps", func(t *testing.T) {
		_, err := LoadWorkflow(filepath.Join(testdata, "invalid-no-steps-v1.0.yaml"), Options{})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("throws for shell step without command", func(t *testing.T) {
		_, err := LoadWorkflow(filepath.Join(testdata, "invalid-shell-no-command-v1.0.yaml"), Options{})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("throws for non-existent file", func(t *testing.T) {
		_, err := LoadWorkflow("/nonexistent/workflow-v1.0.yaml", Options{})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("loads hidden workflow field", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "hidden-v1.0.yaml")
		if err := os.WriteFile(path, []byte(`name: hidden
hidden: true
steps:
  - id: step1
    command: echo hidden
`), 0o600); err != nil {
			t.Fatalf("write workflow: %v", err)
		}

		w, err := LoadWorkflow(path, Options{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !w.Hidden {
			t.Fatal("expected hidden workflow field to round-trip")
		}
	})
}

func TestLoadWorkflowEnforcesVersionedSourceIdentity(t *testing.T) {
	t.Run("rejects an unversioned path before reading it", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "deploy.yaml")

		_, err := LoadWorkflow(missing, Options{})
		var filenameErr *workflowcatalog.FilenameError
		if !errors.As(err, &filenameErr) {
			t.Fatalf("error = %T %v, want *workflowcatalog.FilenameError", err, err)
		}
		if filenameErr.Path != missing {
			t.Fatalf("filename error path = %q, want %q", filenameErr.Path, missing)
		}
		if strings.Contains(err.Error(), "cannot read workflow file") {
			t.Fatalf("error = %v, want filename guidance before file read", err)
		}
	})

	for _, test := range []struct {
		name       string
		sourcePath string
		yamlName   string
		want       string
	}{
		{
			name:       "directory-qualified YAML name",
			sourcePath: filepath.Join("team", "deploy-v2.0.yaml"),
			yamlName:   "team/deploy",
			want:       `expected "deploy", got "team/deploy"`,
		},
		{
			name:       "version-bearing YAML name",
			sourcePath: "deploy-v2.0.yaml",
			yamlName:   "deploy-v2.0",
			want:       `expected "deploy", got "deploy-v2.0"`,
		},
		{
			name:       "uppercase YAML name",
			sourcePath: "deploy-v2.0.yaml",
			yamlName:   "Deploy",
			want:       `expected "deploy", got "Deploy"`,
		},
	} {
		t.Run("rejects "+test.name, func(t *testing.T) {
			dir := t.TempDir()
			filePath := filepath.Join(dir, test.sourcePath)
			if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
				t.Fatalf("make workflow directory: %v", err)
			}
			data := []byte("name: " + test.yamlName + "\nsteps:\n  - id: run\n    command: echo ok\n")
			if err := os.WriteFile(filePath, data, 0o600); err != nil {
				t.Fatalf("write workflow: %v", err)
			}

			_, err := LoadWorkflow(filePath, Options{})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want text %q", err, test.want)
			}
		})
	}
}

func TestParseWorkflowAgentTools(t *testing.T) {

	for _, tt := range []struct {
		name  string
		tools string
	}{
		{name: "omitted tools", tools: ""},
		{name: "empty tools", tools: "    tools: []\n"},
	} {
		t.Run(tt.name+" enables no tools", func(t *testing.T) {
			w, err := ParseWorkflow([]byte(`
name: tool-test
steps:
  - id: review
    agent: reviewer
`+tt.tools+`    prompt: Review the change.
`), Options{})
			if err != nil {
				t.Fatalf("ParseWorkflow() error = %v", err)
			}
			encoded, err := json.Marshal(w.Steps[0])
			if err != nil {
				t.Fatalf("marshal loaded step: %v", err)
			}
			if strings.Contains(string(encoded), `"tools"`) {
				t.Fatalf("loaded step = %s, want no enabled tools", encoded)
			}
		})
	}

	t.Run("check enables prodcaptain check", func(t *testing.T) {
		w, err := ParseWorkflow([]byte(`
name: tool-test
steps:
  - id: implement
    agent: implementer
    tools: [check]
    prompt: Implement the change.
`), Options{})
		if err != nil || !w.Steps[0].HasTool(model.RunnerToolCheck) {
			t.Fatalf("ParseWorkflow() = %+v, %v; want the check tool enabled", w, err)
		}
	})

	for _, tt := range []struct {
		name        string
		declaration string
		wantError   string
	}{
		{
			name:        "unknown tool",
			declaration: "    tools: [other]\n",
			wantError:   "unknown tool",
		},
		{
			name:        "the cut call_agent tool",
			declaration: "    tools: [call_agent]\n",
			wantError:   "unknown tool",
		},
		{
			name:        "scalar declaration",
			declaration: "    tools: call_agent\n",
			wantError:   "tools",
		},
		{
			name:        "placeholder declaration",
			declaration: "    tools: ['{{tool_name}}']\n",
			wantError:   "unknown tool",
		},
	} {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			_, err := ParseWorkflow([]byte(`
name: tool-test
steps:
  - id: review
    agent: reviewer
`+tt.declaration+`    prompt: Review the change.
`), Options{})
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("ParseWorkflow() error = %v, want error containing %q", err, tt.wantError)
			}
		})
	}
}

func TestParseWorkflowSourceEnforcesNameWhileParseWorkflowRemainsContentOnly(t *testing.T) {
	data := []byte("name: other\nsteps:\n  - id: run\n    command: echo ok\n")

	if _, err := ParseWorkflow(data, Options{}); err != nil {
		t.Fatalf("ParseWorkflow content-only parse returned error: %v", err)
	}

	_, err := ParseWorkflowSource(data, "nested/deploy-v1.0.yml", Options{})
	if err == nil || !strings.Contains(err.Error(), `expected "deploy", got "other"`) {
		t.Fatalf("ParseWorkflowSource error = %v, want name-alignment error", err)
	}
}

func TestParseWorkflowRejectsToolsOnNonAgentSteps(t *testing.T) {
	for _, tt := range []struct {
		name        string
		declaration string
	}{
		{name: "call_agent", declaration: "    tools: [call_agent]\n"},
		{name: "empty sequence", declaration: "    tools: []\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseWorkflow([]byte(`
name: tool-test
steps:
  - id: shell
    command: echo hi
`+tt.declaration), Options{})
			if err == nil || !strings.Contains(err.Error(), `"tools" is only allowed on agent steps`) {
				t.Fatalf("ParseWorkflow() error = %v, want agent-only tools error", err)
			}
		})
	}

	t.Run("nested shell declaration", func(t *testing.T) {
		_, err := ParseWorkflow([]byte(`
name: tool-test
steps:
  - id: repeated
    loop:
      max: 1
    steps:
      - id: shell
        command: echo hi
        tools: []
`), Options{})
		if err == nil || !strings.Contains(err.Error(), `"tools" is only allowed on agent steps`) {
			t.Fatalf("ParseWorkflow() error = %v, want nested agent-only tools error", err)
		}
	})
}

func TestInterpolateParams(t *testing.T) {
	t.Run("replaces all placeholders", func(t *testing.T) {
		result, err := InterpolateParams("hello {{name}} and {{thing}}", map[string]string{
			"name":  "world",
			"thing": "stuff",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result != "hello world and stuff" {
			t.Fatalf("expected 'hello world and stuff', got %q", result)
		}
	})

	t.Run("returns string unchanged when no placeholders", func(t *testing.T) {
		result, err := InterpolateParams("no placeholders", map[string]string{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result != "no placeholders" {
			t.Fatalf("expected unchanged string, got %q", result)
		}
	})

	t.Run("throws for missing parameter", func(t *testing.T) {
		_, err := InterpolateParams("{{missing}}", map[string]string{})
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "missing parameter") {
			t.Fatalf("expected 'missing parameter' error, got: %v", err)
		}
	})

	t.Run("replaces duplicate placeholders", func(t *testing.T) {
		result, err := InterpolateParams("{{x}} and {{x}}", map[string]string{"x": "val"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result != "val and val" {
			t.Fatalf("expected 'val and val', got %q", result)
		}
	})

	t.Run("replaces file placeholders", func(t *testing.T) {
		dir := t.TempDir()
		fpath := filepath.Join(dir, "test.txt")
		os.WriteFile(fpath, []byte("file content"), 0o644)

		result, err := InterpolateParams("before {{file:myfile}} after", map[string]string{
			"myfile": fpath,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(result, "file content") {
			t.Fatalf("expected file content in result, got: %q", result)
		}
		if !strings.Contains(result, "<file path=") {
			t.Fatalf("expected file XML tag in result, got: %q", result)
		}
	})
}

func TestParseWorkflowSourceRejectsSubmitRouteOutsideBuiltInIntake(t *testing.T) {
	data := []byte("name: example\nsteps:\n  - id: plan\n    agent: lead\n    prompt: route\n    tools: [submit_route]\n")
	_, err := ParseWorkflowSource(data, "example-v1.0.yaml", Options{})
	if err == nil || !strings.Contains(err.Error(), "submit_route") {
		t.Fatalf("ParseWorkflowSource() error = %v, want submit_route eligibility failure", err)
	}
}

// P17 (bounded loops): every loop declares a literal max, its fixed ceiling.
func TestLoopWithoutMaxRejected(t *testing.T) {
	body := "    steps:\n      - id: body\n        command: echo ok\n"
	for name, loop := range map[string]string{
		"empty loop":      "    loop: {}\n",
		"max_param alone": "    loop:\n      max_param: rounds\n",
		"for-each":        "    loop:\n      over: \"*.md\"\n      as: file\n",
	} {
		t.Run(name, func(t *testing.T) {
			source := "name: flow\nparams:\n  - name: rounds\nsteps:\n  - id: cycle\n" + loop + body
			_, err := ParseWorkflow([]byte(source), Options{})
			if err == nil || !strings.Contains(err.Error(), `loop requires "max"`) {
				t.Fatalf("ParseWorkflow() error = %v, want the missing max error", err)
			}
		})
	}
	// A max that is not an integer is refused, never truncated, also when a
	// YAML merge key supplies it.
	for name, value := range map[string]string{
		"fraction":           "max: 2.9",
		"string":             `max: "3"`,
		"merged fraction":    "<<: {max: 2.9}",
		"fraction in a list": "<<: [{max: 2.9}]",
	} {
		t.Run("max as "+name, func(t *testing.T) {
			source := "name: flow\nsteps:\n  - id: cycle\n    loop:\n      " + value + "\n" + body
			if _, err := ParseWorkflow([]byte(source), Options{}); err == nil || !strings.Contains(err.Error(), `loop "max" must be an integer`) {
				t.Fatalf("ParseWorkflow() error = %v, want the integer max error", err)
			}
		})
	}
	t.Run("a loop with max loads", func(t *testing.T) {
		source := "name: flow\nsteps:\n  - id: cycle\n    loop:\n      max: 3\n" + body
		if _, err := ParseWorkflow([]byte(source), Options{}); err != nil {
			t.Fatalf("ParseWorkflow() error = %v", err)
		}
	})
	t.Run("an aliased integer max loads", func(t *testing.T) {
		source := "name: flow\nsteps:\n  - id: first\n    loop:\n      max: &rounds 3\n" + body +
			"  - id: second\n    loop:\n      max: *rounds\n" + body
		w, err := ParseWorkflow([]byte(source), Options{})
		if err != nil {
			t.Fatalf("ParseWorkflow() error = %v", err)
		}
		if got := w.Steps[1].Loop.Max; got == nil || *got != 3 {
			t.Fatalf("second loop max = %v, want 3", got)
		}
	})
}

// E12: the loader parses each condition before any interpolation and rejects
// every form but the keywords and the three capture expressions.
func TestConditionFormsAtLoad(t *testing.T) {
	load := func(field, value string) error {
		source := "name: flow\nsteps:\n  - id: first\n    command: echo one\n  - id: cycle\n    loop:\n      max: 2\n    steps:\n      - id: seed\n        command: echo seed\n      - id: body\n        command: echo body\n        " + field + ": '" + value + "'\n"
		_, err := ParseWorkflow([]byte(source), Options{})
		return err
	}
	for _, value := range []string{"previous_success", "{{class}}", "{{class}} == bug", `{{review.accepted_count}} != "0"`} {
		if err := load("skip_if", value); err != nil {
			t.Errorf("skip_if %q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"success", "failure", "{{class}}", "{{class}} != bug"} {
		if err := load("break_if", value); err != nil {
			t.Errorf("break_if %q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"sh: true", "sh: test {{class}} = bug", "{{class}} == {{other}}", "{{class}} = bug", "always"} {
		for _, field := range []string{"skip_if", "break_if"} {
			if err := load(field, value); err == nil {
				t.Errorf("%s %q loaded; want it rejected", field, value)
			}
		}
	}
}
