package prompt

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

const workflow = `name: flow
steps:
  - id: s
    command: "true"
`

// setup makes a git worktree, a ProdCaptain home with the project's profile,
// and a run of the project whose implementer runs on provider. Each is in
// its own temporary folder.
func setup(t *testing.T, provider string) steps.Input {
	t.Helper()
	worktree, home := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(worktree, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"docs/brief.md": "# Brief\n", "issue.json": `{"number": 12}`} {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	doc := `{"version": 1, "id": "demo", "worktree": "` + worktree + `", "lifecycle": "inception",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "architecture", "path": "docs/architecture.md", "section": "Security"}]},
  "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}, {"id": "go-vet", "command": "go vet ./...", "required": true, "timeout_s": 60}]}`
	if err := os.MkdirAll(filepath.Join(home, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "projects", "demo.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	pins := profile.NewPins(profile.Defaults(), []byte(doc))
	pins.Roles["implementer"] = config.RolePin{Provider: provider}
	dir, _, err := runs.Create(runs.Spec{
		Home: home, Workflow: "flow", Project: "demo", Worktree: worktree, Version: "test", Pins: pins,
		Content: fstest.MapFS{
			"workflows/flow-v1.0.yaml":   {Data: []byte(workflow)},
			"skills/develop-gh/SKILL.md": {Data: []byte("# Develop GH\n\nImplement the issue.\n")},
			"schemas/handoff.json":       {Data: []byte("{}\n")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return steps.Input{StepID: "compose", ProjectRoot: worktree, WorkingDir: worktree, RunDir: dir,
		With: map[string]string{"skill": "develop-gh", "inputs": "issue.json", "args": "12"}}
}

func TestPromptComposeWritesTheFactoryContract(t *testing.T) {
	in := setup(t, "claude")
	runID := filepath.Base(in.RunDir)
	res, err := compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
	}
	text := res.Captures["prompt"]
	written, err := os.ReadFile(filepath.Join(in.RunDir, File))
	if err != nil || string(written) != text || res.Captures["file"] != filepath.Join(in.RunDir, File) {
		t.Fatalf("prompt.md = %q (%v), want the captured prompt", written, err)
	}
	for _, want := range []string{
		"# Develop GH\n\nImplement the issue.\n\n---\n\nFACTORY CONTRACT\n",
		"Run: " + runID + "\n",
		"Role: implementer\nPermission class: edit\n",
		"Skill: develop-gh (pinned, sha256 ",
		"Arguments: 12\n",
		`"id": "demo"`,
		"- brief `docs/brief.md`: present\n",
		"- architecture `docs/architecture.md#Security`: missing\n",
		"- `issue.json` sha256:" + sha([]byte(`{"number": 12}`)) + "\n",
		"Output: write `" + handoff.Rel(runID) + "` as one JSON document per schema `handoff`.",
		"`prodcaptain check <id>`",
		"The registered check IDs: go-test go-vet.",
		"No `git add`, commit, push, branch change or any `gh` write.",
		"Blocked protocol:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "factory-cli") || strings.Contains(text, "/.factory/") {
		t.Errorf("the prompt names the earlier factory's commands:\n%s", text)
	}

	// The handoff's folder exists, and git ignores it.
	if info, err := os.Stat(filepath.Join(in.ProjectRoot, filepath.Dir(handoff.Rel(runID)))); err != nil || !info.IsDir() {
		t.Fatalf("the handoff folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(in.ProjectRoot, handoff.Rel(runID)), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "status", "--porcelain", "--untracked-files=all")
	cmd.Dir = in.ProjectRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), ".prodcaptain") {
		t.Errorf("git status shows the agent's run files:\n%s", out)
	}

	// Composing again (a resume) gives the same prompt, and one exclude line.
	again, err := compose(context.Background(), in)
	if err != nil || again.Captures["prompt"] != text {
		t.Fatalf("prompt.compose again = %v; the prompt changed", err)
	}
	exclude, err := os.ReadFile(filepath.Join(in.ProjectRoot, ".git", "info", "exclude"))
	if err != nil || !strings.Contains("\n"+string(exclude), "\n.prodcaptain/\n") || strings.Count(string(exclude), ".prodcaptain/") != 1 {
		t.Errorf("info/exclude = %q (%v), want one .prodcaptain/ line", exclude, err)
	}
}

// Codex's sandbox can't run the check sandbox, so its agents are told to run
// no checks.
func TestPromptComposeOffersNoChecksToCodex(t *testing.T) {
	in := setup(t, "codex")
	res, err := compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
	}
	text := res.Captures["prompt"]
	if strings.Contains(text, "`prodcaptain check <id>`") || !strings.Contains(text, "Run no checks") {
		t.Errorf("a Codex prompt offers prodcaptain check:\n%s", text)
	}
}

func TestPromptComposeRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		with   map[string]string
		failed string // the failed reason; "" is an error
	}{
		{"no skill", map[string]string{}, ""},
		{"a skill path", map[string]string{"skill": "../x"}, ""},
		{"a read-only role", map[string]string{"skill": "develop-gh", "role": "reviewer"}, ""},
		{"the read-only class", map[string]string{"skill": "develop-gh", "class": "read-only"}, "not available yet"},
		{"an unknown skill", map[string]string{"skill": "nope"}, "no skill nope"},
		{"a missing input", map[string]string{"skill": "develop-gh", "inputs": "issue.json, gone.json"}, "missing inputs: gone.json"},
		{"an input outside the worktree", map[string]string{"skill": "develop-gh", "inputs": "../x"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setup(t, "claude")
			in.With = tc.with
			res, err := compose(context.Background(), in)
			if tc.failed == "" {
				if err == nil {
					t.Fatalf("prompt.compose decided %+v", res.Outcome)
				}
				return
			}
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, tc.failed) {
				t.Fatalf("prompt.compose = %+v, %v; want failed with %q", res.Outcome, err, tc.failed)
			}
		})
	}
}
