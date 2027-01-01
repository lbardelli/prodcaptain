package prompt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"prodcaptain"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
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

const (
	skillText = "# Develop GH\n\nImplement the issue.\n"
	issueText = `{"number": 12}`
)

// sum256 is the sha256 of data, computed here, apart from the helper the
// prompt uses.
func sum256(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// setup makes a git worktree, a ProdCaptain home with the project's profile,
// and a run of the project whose implementer runs on provider. Each is in
// its own temporary folder.
func setup(t *testing.T, provider string) steps.Input {
	t.Helper()
	worktree := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return setupIn(t, provider, worktree, nil)
}

// setupIn is setup on an existing worktree, with extra content in the run's
// snapshot.
func setupIn(t *testing.T, provider, worktree string, extra fstest.MapFS) steps.Input {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(worktree, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"docs/brief.md": "# Brief\n", "issue.json": issueText} {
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
	shipped, err := fs.ReadFile(prodcaptain.Content, "schemas/handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	content := fstest.MapFS{
		"workflows/flow-v1.0.yaml":   {Data: []byte(workflow)},
		"skills/develop-gh/SKILL.md": {Data: []byte(skillText)},
		"schemas/handoff.json":       {Data: shipped},
	}
	maps.Copy(content, extra)
	dir, _, err := runs.Create(runs.Spec{
		Home: home, Workflow: "flow", Project: "demo", Worktree: worktree, Version: "test", Pins: pins, Content: content,
	})
	if err != nil {
		t.Fatal(err)
	}
	return steps.Input{StepID: "compose", ProjectRoot: worktree, WorkingDir: worktree, RunDir: dir,
		With: map[string]string{"skill": "develop-gh", "inputs": "issue.json", "args": "12", "class": "edit", "checks_after": "false"}}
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
	if got := res.Output.(map[string]any)["skill_sha256"]; got != sum256(skillText) {
		t.Errorf("skill_sha256 = %v, want %s", got, sum256(skillText))
	}
	for _, want := range []string{
		"# Develop GH\n\nImplement the issue.\n\n---\n\nFACTORY CONTRACT\n",
		"Run: " + runID + "\n",
		"Role: implementer\nPermission class: edit\n",
		"Skill: develop-gh (pinned, sha256 " + sum256(skillText) + ")\n",
		"Arguments: 12\n",
		`"id": "demo"`,
		"- brief `docs/brief.md`: present\n",
		"- architecture `docs/architecture.md#Security`: missing\n",
		"Input manifest (repo-relative path and sha256):\n- `issue.json` sha256:" + sum256(issueText) + "\n\n",
		"Output: write `" + handoff.Rel(runID) + "` as one JSON document per schema `handoff`.",
		"Run no checks",
		"The registered check IDs: go-test go-vet.",
		"No `git add`, commit, push, branch change or any `gh` write. They are not this\n  step's work: a workflow that delivers the change does them itself.\n",
		// #68: a command no rule lists needs an approval nobody can give; the
		// criterion goes to criteria_not_confirmed, the reason to unfixed_problems.
		"A command the rules above don't list, such as a test command a project\n  document gives, needs an approval nobody can give in this step: don't run it,",
		"`criteria_not_confirmed` and the reason in `unfixed_problems`.\n",
		// The implementer is a delivery role: the documents decide, and an
		// ambiguity is never a reason to block.
		"\nDecision rules (never ask the operator a question or leave a decision to them):\n",
		"record it as an assumption, and continue.\n",
		"Record it as a follow-up.\n",
		"An ambiguous requirement is never a blocker: the decision rules\nsettle it.",
		// ADR-020: the contract edit goes in the change, approved before
		// it is merged; a contradiction or a SEC-<n> change still blocks.
		"An edit of a contract document the\nwork needs, a new ADR included, is no blocker: make it in this change",
		"work that contradicts a cited\ncontract or changes or drops a SEC-<n>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "(ambiguous requirements,") {
		t.Errorf("the implementer's blocked protocol still blocks on an ambiguity:\n%s", text)
	}
	if strings.Contains(text, "unapproved contract change") {
		t.Errorf("the implementer's blocked protocol still blocks on a contract edit (ADR-020):\n%s", text)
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

// A role outside delivery gets no decision rules, and still blocks on an
// ambiguity. So does a delivery role resumed on a snapshot from before #103,
// whose handoff schema refuses the notes the rules ask for: its prompt names
// no notes at all, as its handoff schema has none. A role outside delivery
// still sees the notes its handoff schema requires (#175).
func TestPromptComposeWithoutDecisionRules(t *testing.T) {
	for _, tc := range []struct {
		name, role string
		snapshot   fstest.MapFS
	}{
		{"designer", "designer", nil},
		{"implementer on an earlier snapshot", "implementer", fstest.MapFS{"schemas/handoff.json": {Data: withoutNotes(t, "handoff")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worktree := t.TempDir()
			if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			in := setupIn(t, "claude", worktree, tc.snapshot)
			in.With["role"] = tc.role
			res, err := compose(context.Background(), in)
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
			}
			text := res.Captures["prompt"]
			if strings.Contains(text, "Decision rules") || strings.Contains(text, "Record them in the output") ||
				!strings.Contains(text, "Blocked protocol: when the work cannot be completed (ambiguous requirements,") {
				t.Errorf("want no decision rules and a blocked protocol that names ambiguity:\n%s", text)
			}
			if notes := tc.snapshot == nil; strings.Contains(text, "follow_ups") != notes {
				t.Errorf("the prompt names follow_ups: %v, want %v, as the run's handoff schema declares them:\n%s", !notes, notes, text)
			}
		})
	}
}

// withoutNotes is the shipped schema name as it was before #103 added the
// assumptions and follow-ups.
func withoutNotes(t *testing.T, name string) []byte {
	t.Helper()
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name+".json")
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	delete(s["properties"].(map[string]any), "assumptions")
	delete(s["properties"].(map[string]any), "follow_ups")
	s["required"] = slices.DeleteFunc(s["required"].([]any), func(r any) bool { return r == "assumptions" || r == "follow_ups" })
	if data, err = json.Marshal(s); err != nil {
		t.Fatal(err)
	}
	return data
}

// gitIn runs git in dir and returns its output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// An ignore rule that re-includes .prodcaptain/ takes precedence over
// info/exclude: the step fails before an agent starts, also when the exclude
// line is already there or git still ignores the handoff itself. The command
// the refusal names shows the rules, also when a file of .prodcaptain/ is
// tracked, and each recovery it names clears the refusal.
func TestPromptComposeNeedsTheRunFolderIgnored(t *testing.T) {
	for _, tc := range []struct {
		name          string
		ignore        string // .gitignore
		nested        string // .prodcaptain/.gitignore
		shown         []string
		handoffHidden bool
	}{
		{name: "the folder", ignore: "!.prodcaptain/\n", shown: []string{".gitignore:1:!.prodcaptain/"}},
		{name: "every dot file", ignore: "!.*\n", shown: []string{".gitignore:1:!.*"}},
		{name: "all but the handoff", ignore: "!.prodcaptain/\nhandoff.json\n", shown: []string{".gitignore:1:!.prodcaptain/"}, handoffHidden: true},
		{name: "a nested rule", ignore: "!.prodcaptain/\n", nested: "*\n!runs/\n!runs/**\n", shown: []string{".gitignore:1:!.prodcaptain/", ".prodcaptain/.gitignore:2:!runs/", ".prodcaptain/.gitignore:3:!runs/**"}},
	} {
		for _, recovery := range []string{"rules removed", "line added"} {
			t.Run(tc.name+", "+recovery, func(t *testing.T) {
				in := setup(t, "claude")
				write := func(name, text string) {
					t.Helper()
					path := filepath.Join(in.ProjectRoot, name)
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				git := func(args ...string) string {
					t.Helper()
					return gitIn(t, in.ProjectRoot, args...)
				}
				write(".prodcaptain/workflows/a.yaml", "")
				git("add", "-f", ".prodcaptain/workflows/a.yaml")
				write(".gitignore", tc.ignore)
				if tc.nested != "" {
					write(".prodcaptain/.gitignore", tc.nested)
				}

				rel := handoff.Rel(filepath.Base(in.RunDir))
				dir := filepath.Dir(rel)
				command := "check-ignore -v --no-index .prodcaptain .prodcaptain/runs " + dir
				for _, attempt := range []string{"first", "resumed"} {
					res, err := compose(context.Background(), in)
					if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "git does not ignore "+dir+",") {
						t.Fatalf("%s prompt.compose = %+v, %v; want failed: the run folder is not ignored", attempt, res.Outcome, err)
					}
					if want := "`git " + command + "`"; !strings.Contains(res.Outcome.Next, want) {
						t.Fatalf("next = %q, want %s", res.Outcome.Next, want)
					}
				}
				shown := git(strings.Fields(command)...)
				for _, want := range tc.shown {
					if !strings.Contains("\n"+shown, "\n"+want+"\t") {
						t.Errorf("the command the refusal names gives %q, want the rule %s", shown, want)
					}
				}
				write(rel, "{}")
				write(filepath.Join(dir, "input.md"), "")
				status := git("status", "--porcelain", "--untracked-files=all")
				if !strings.Contains(status, dir+"/input.md") || strings.Contains(status, rel) == tc.handoffHidden {
					t.Fatalf("git status = %q, want input.md shown, and the handoff hidden: %t", status, tc.handoffHidden)
				}

				if recovery == "line added" {
					write(".gitignore", tc.ignore+".prodcaptain/\n")
				} else {
					for name, text := range map[string]string{".gitignore": tc.ignore, ".prodcaptain/.gitignore": tc.nested} {
						if text != "" {
							write(name, regexp.MustCompile(`(?m)^!.*\n`).ReplaceAllString(text, ""))
						}
					}
				}
				if res, err := compose(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
					t.Fatalf("prompt.compose after the recovery = %+v, %v", res.Outcome, err)
				}
				if status := git("status", "--porcelain", "--untracked-files=all"); strings.Contains(status, dir) {
					t.Errorf("git status shows the agent's run files after the recovery:\n%s", status)
				}
			})
		}
	}
}

// No ignore rule hides a file git tracks: a tracked file in the run folder
// fails the step, which names the file. The command it names clears that and
// keeps the file. When an ignore rule is at fault too, the next refusal is
// about the rule.
func TestPromptComposeNeedsTheRunFolderUntracked(t *testing.T) {
	for _, state := range []string{"staged", "staged, then changed", "committed"} {
		for _, rule := range []string{"", "!.prodcaptain/\n"} {
			t.Run(fmt.Sprintf("%s, .gitignore %q", state, rule), func(t *testing.T) {
				in := setup(t, "claude")
				rel := handoff.Rel(filepath.Base(in.RunDir))
				file, ignore := filepath.Join(in.ProjectRoot, rel), filepath.Join(in.ProjectRoot, ".gitignore")
				write := func(path, text string) {
					t.Helper()
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				refused := func(reason string) string {
					t.Helper()
					res, err := compose(context.Background(), in)
					if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.HasPrefix(res.Outcome.Reason, reason) {
						t.Fatalf("prompt.compose = %+v, %v; want failed with %q", res.Outcome, err, reason)
					}
					return res.Outcome.Next
				}
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				write(ignore, rule)
				text := "{}"
				write(file, text)
				gitIn(t, in.ProjectRoot, "add", "-f", rel)
				switch state {
				case "staged, then changed":
					text = `{"status": "done"}`
					write(file, text)
				case "committed":
					gitIn(t, in.ProjectRoot, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "run files")
				}

				command := "rm -r -f --cached -- " + filepath.Dir(rel)
				if next := refused("git tracks " + rel + ","); !strings.Contains(next, "`git "+command+"`") {
					t.Fatalf("next = %q, want `git %s`", next, command)
				}
				gitIn(t, in.ProjectRoot, strings.Fields(command)...)
				if data, err := os.ReadFile(file); err != nil || string(data) != text {
					t.Fatalf("after the recovery the handoff is %q (%v), want it kept as %q", data, err, text)
				}
				if rule != "" {
					refused("git does not ignore " + filepath.Dir(rel) + ",")
					write(ignore, rule+".prodcaptain/\n")
				}
				if res, err := compose(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
					t.Fatalf("prompt.compose after the recovery = %+v, %v", res.Outcome, err)
				}
			})
		}
	}
}

func TestMain(m *testing.M) {
	// Whether the check sandbox applies depends on where the tests run; a
	// test that needs it usable says so.
	sandboxUsable = func(context.Context) bool { return false }
	os.Exit(m.Run())
}

// A Claude or Codex implementer is told it may run `prodcaptain check <id>`,
// as its step's check tool grants it, where the check sandbox applies: the
// run's check service runs it outside the agent's own sandbox (ADR-024). Any
// role where the sandbox doesn't apply is told to run no checks. The prompt
// promises checks after the step only when the workflow says it runs them.
func TestPromptComposeOffersTheCheckCommand(t *testing.T) {
	const promise = "ProdCaptain runs every registered check after this"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sandboxUsable = func(context.Context) bool { return false } })
	for _, tc := range []struct {
		provider, after string
		usable          bool
	}{
		{"claude", "false", true}, {"claude", "true", true}, {"claude", "false", false},
		{"codex", "false", true}, {"codex", "true", true}, {"codex", "false", false},
	} {
		t.Run(fmt.Sprintf("%s, checks after %s, sandbox usable %v", tc.provider, tc.after, tc.usable), func(t *testing.T) {
			t.Setenv("PRODCAPTAIN_EXECUTABLE", exe)
			sandboxUsable = func(context.Context) bool { return tc.usable }
			in := setup(t, tc.provider)
			in.With["checks_after"] = tc.after
			res, err := compose(context.Background(), in)
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
			}
			text := res.Captures["prompt"]
			offered := tc.usable
			if strings.Contains(text, "`"+exe+" check <id>`") != offered || strings.Contains(text, "Run no checks") == offered ||
				!strings.Contains(text, "The registered check IDs: go-test go-vet.") {
				t.Errorf("the prompt offers `%s check <id>`: want %v, and otherwise to run no checks:\n%s", exe, offered, text)
			}
			if after := tc.after == "true"; strings.Contains(text, promise) != after {
				t.Errorf("checks after the step: %s, but the prompt says otherwise:\n%s", tc.after, text)
			}
		})
	}
}

// handoffPathRe matches each handoff path a prompt names, but not the schema
// schemas/handoff.json.
var handoffPathRe = regexp.MustCompile("[^\\s`]*runs/[^\\s`]*handoff\\.json")

// bfCheck matches the earlier check command, factory check, but not prodcaptain check.
var bfCheck = regexp.MustCompile(`(^|[^b])factory check`)

// With the shipped skills that edit code, a prompt names one handoff path, the
// one handoff.validate reads, in its output line and in the handoff check
// command, and no check command this build lacks or check run the workflow
// doesn't have.
func TestPromptComposeAgreesWithTheShippedSkills(t *testing.T) {
	for _, skill := range []string{"develop-gh", "implement-cr"} {
		t.Run(skill, func(t *testing.T) {
			data, err := fs.ReadFile(prodcaptain.Content, "skills/"+skill+"/SKILL.md")
			if err != nil {
				t.Fatal(err)
			}
			worktree := t.TempDir()
			if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			in := setupIn(t, "claude", worktree, fstest.MapFS{"skills/" + skill + "/SKILL.md": {Data: data}})
			in.With["skill"] = skill
			res, err := compose(context.Background(), in)
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
			}
			text := res.Captures["prompt"]
			want := handoff.Rel(filepath.Base(in.RunDir))
			if got := slices.Compact(handoffPathRe.FindAllString(text, -1)); len(got) != 1 || got[0] != want {
				t.Errorf("the prompt names the handoff paths %q, want only %s", got, want)
			}
			// The earlier `factory check`, not prodcaptain's own `prodcaptain check`,
			// which the skill names (#25).
			if bfCheck.MatchString(text) {
				t.Errorf("the prompt names the earlier command: %q", bfCheck.FindString(text))
			}
			for _, stale := range []string{"runs every check again", "`secret-scan` check covers"} {
				if strings.Contains(text, stale) {
					t.Errorf("the prompt says %q, which this build or workflow doesn't do", stale)
				}
			}
		})
	}
}

// A skill's prompt holds each references/ file its front matter requires,
// read from the run's snapshot: here the shipped plan-to-issues skill.
func TestPromptComposeInlinesTheSkillsReferences(t *testing.T) {
	shipped := fstest.MapFS{}
	files := map[string]string{}
	for _, name := range []string{"SKILL.md", "references/issue-template.md", "references/closeout-issues.md", "references/release-readiness-issue.md"} {
		data, err := fs.ReadFile(prodcaptain.Content, "skills/plan-to-issues/"+name)
		if err != nil {
			t.Fatal(err)
		}
		shipped["skills/plan-to-issues/"+name] = &fstest.MapFile{Data: data}
		files[name] = strings.TrimRight(string(data), "\n")
	}
	worktree := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	in := setupIn(t, "claude", worktree, shipped)
	in.With = map[string]string{"skill": "plan-to-issues", "class": "edit", "checks_after": "false"}
	res, err := compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
	}
	text := res.Captures["prompt"]
	skill := strings.Index(text, files["SKILL.md"])
	template := strings.Index(text, "Reference file `references/issue-template.md` of skill plan-to-issues (from the run's snapshot):\n\n"+files["references/issue-template.md"]+"\n\n---\n\n")
	closeout := strings.Index(text, "Reference file `references/closeout-issues.md` of skill plan-to-issues (from the run's snapshot):\n\n"+files["references/closeout-issues.md"]+"\n\n---\n\n")
	release := strings.Index(text, "Reference file `references/release-readiness-issue.md` of skill plan-to-issues (from the run's snapshot):\n\n"+files["references/release-readiness-issue.md"]+"\n\n---\n\n")
	contract := strings.Index(text, "FACTORY CONTRACT\n")
	if skill != 0 || template <= skill || closeout <= template || release <= closeout || contract <= release {
		t.Fatalf("want the skill, its three references in order, then the contract block; at %d, %d, %d, %d, %d:\n%s", skill, template, closeout, release, contract, text)
	}

	// A required reference the snapshot lacks fails the step, naming it.
	if err := os.Remove(filepath.Join(in.RunDir, stateio.SnapshotDir, "skills", "plan-to-issues", "references", "closeout-issues.md")); err != nil {
		t.Fatal(err)
	}
	res, err = compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "skills/plan-to-issues/references/closeout-issues.md") {
		t.Fatalf("prompt.compose without a reference = %+v, %v; want failed naming it", res.Outcome, err)
	}
}

// A missing optional reference is left out; requires entries outside
// references/ are not inlined.
func TestPromptComposeSkipsOptionalAndOtherRequires(t *testing.T) {
	skill := "---\nname: demo\ndescription: a skill: with colons\nrequires:\n  - { path: references/gone.md, optional: true }\n  - { path: scripts/run.sh, optional: false }\n  - { path: references/here.md, optional: false }\n---\n\n# Demo\n"
	worktree := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	in := setupIn(t, "claude", worktree, fstest.MapFS{
		"skills/demo/SKILL.md":           {Data: []byte(skill)},
		"skills/demo/references/here.md": {Data: []byte("HERE\n")},
	})
	in.With = map[string]string{"skill": "demo", "class": "edit", "checks_after": "false"}
	res, err := compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
	}
	text := res.Captures["prompt"]
	if !strings.Contains(text, "Reference file `references/here.md` of skill demo (from the run's snapshot):\n\nHERE\n") || strings.Contains(text, "gone.md`") || strings.Contains(text, "`scripts/run.sh`") {
		t.Errorf("want only references/here.md inlined:\n%s", text)
	}
}

// Adding the .prodcaptain/ line never drops an entry another writer adds after
// PrepareWorkDir read info/exclude. The file is a named pipe here, so what the
// update writes after that read is all this test gets: its own line, appended
// in place. Writing back what it read, or replacing the file, would drop the
// other writer's entry.
func TestPrepareWorkDirOnlyAppendsToExclude(t *testing.T) {
	in := setup(t, "claude")
	exclude := filepath.Join(in.ProjectRoot, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(exclude); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(exclude, 0o600); err != nil {
		t.Fatal(err)
	}
	updated := make(chan error, 1)
	go func() {
		updated <- PrepareWorkDir(context.Background(), in.ProjectRoot, filepath.Dir(handoff.Rel("r")))
	}()
	type result struct {
		text string
		err  error
	}
	written := make(chan result, 1)
	go func() {
		// Each open waits for the update to open the other end: first to read
		// the file, then to write it.
		if err := os.WriteFile(exclude, []byte("# an entry\n"), 0o600); err != nil {
			written <- result{err: err}
			return
		}
		data, err := os.ReadFile(exclude)
		written <- result{string(data), err}
	}()
	deadline := time.After(30 * time.Second)
	select {
	case err := <-updated:
		if err != nil {
			t.Fatal(err)
		}
	case <-deadline:
		t.Fatal("PrepareWorkDir did not read info/exclude, then write it")
	}
	if info, err := os.Lstat(exclude); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("info/exclude was replaced (%v), want it appended to in place", err)
	}
	select {
	case got := <-written:
		if want := "\n.prodcaptain/\n"; got.err != nil || got.text != want {
			t.Fatalf("PrepareWorkDir wrote %q (%v), want only its own line %q", got.text, got.err, want)
		}
	case <-deadline:
		t.Fatal("PrepareWorkDir wrote nothing to info/exclude")
	}
}

// Linked worktrees of one repository share its info/exclude: their runs can
// compose at once, and each succeeds with .prodcaptain/ excluded and the file's
// own lines kept.
func TestPromptComposeConcurrentlyInLinkedWorktrees(t *testing.T) {
	primary := t.TempDir()
	linked := filepath.Join(t.TempDir(), "linked")
	for _, args := range [][]string{
		{"init", "-q", primary},
		{"-C", primary, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", primary, "worktree", "add", "-q", "--detach", linked},
	} {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	ins := []steps.Input{setupIn(t, "claude", primary, nil), setupIn(t, "claude", linked, nil)}
	info := filepath.Join(primary, ".git", "info")
	exclude := filepath.Join(info, "exclude")
	const ownLine = "# git ls-files --others --exclude-from=.git/info/exclude"
	// No .prodcaptain/ line yet, so both runs update the file.
	if err := os.WriteFile(exclude, []byte(ownLine+"\n"), 0o644); err != nil { // #nosec G306 -- git's own file mode
		t.Fatal(err)
	}
	start := make(chan struct{})
	errs := make([]error, len(ins))
	var wg sync.WaitGroup
	for i, in := range ins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := compose(context.Background(), in)
			if err == nil && res.Outcome.Status != steps.StatusOK {
				err = fmt.Errorf("outcome %+v", res.Outcome)
			}
			errs[i] = err
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("prompt.compose in worktree %d: %v", i, err)
		}
	}
	data, err := os.ReadFile(exclude)
	lines := strings.Split(string(data), "\n")
	// Both runs may have added the line, each before it saw the other's.
	if err != nil || !slices.Contains(lines, ".prodcaptain/") || !slices.Contains(lines, ownLine) {
		t.Fatalf("info/exclude = %q (%v), want its own line and a .prodcaptain/ line", data, err)
	}
	entries, err := os.ReadDir(info)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "exclude" {
			t.Errorf("info/ holds %s, a temporary file left behind", e.Name())
		}
	}
}

func TestPromptComposeRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		with   map[string]string
		failed string // the failed reason; "" is an error
		next   string // in the next action
	}{
		{"no skill", map[string]string{}, "", ""},
		{"a skill path", map[string]string{"skill": "../x"}, "", ""},
		{"a read-only role", map[string]string{"skill": "develop-gh", "role": "reviewer"}, "", ""},
		// A new run would park behind this run's claim: it ends first.
		{"an unknown class", map[string]string{"skill": "develop-gh", "class": "write"}, `class "write" is not a permission class`, "end the run with `prodcaptain abandon "},
		{"an empty class", map[string]string{"skill": "develop-gh", "class": ""}, `class "" is not a permission class`, "class=read-only"},
		{"an edit role, read-only", map[string]string{"skill": "develop-gh", "class": "read-only", "role": "implementer"}, "", ""},
		{"an edit role's other schema", map[string]string{"skill": "develop-gh", "schema": "findings"}, "", ""},
		{"a schema the snapshot lacks", map[string]string{"skill": "develop-gh", "class": "read-only", "schema": "findings", "answer": "a.json"}, "", ""},
		{"an answer outside the run", map[string]string{"skill": "develop-gh", "class": "read-only", "schema": "summary", "answer": "../a.json"}, "", ""},
		// An answer is a file of the answers folder, so it never replaces a
		// record of the run, such as its snapshot.
		{"an answer in a run subfolder", map[string]string{"skill": "develop-gh", "class": "read-only", "schema": "summary", "answer": "snapshot/schemas/summary.json"}, "", ""},
		{"an unknown skill", map[string]string{"skill": "nope"}, "no skill nope", "end the run with `prodcaptain abandon "},
		{"a missing input", map[string]string{"skill": "develop-gh", "inputs": "issue.json, gone.json"}, "missing inputs: gone.json", "`prodcaptain resume "},
		{"an input outside the worktree", map[string]string{"skill": "develop-gh", "inputs": "../x"}, "", ""},
		{"no word on later checks", map[string]string{"skill": "develop-gh", "checks_after": ""}, "", ""},
		// #68: only a read-only step lists an edit role's commands.
		{"commands of, in the edit class", map[string]string{"skill": "develop-gh", "commands_of": "implementer"}, "", ""},
		{"commands of a read-only role", map[string]string{"skill": "develop-gh", "class": "read-only", "commands_of": "reviewer"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setup(t, "claude")
			in.With = map[string]string{"class": "edit", "checks_after": "false"}
			maps.Copy(in.With, tc.with)
			res, err := compose(context.Background(), in)
			if tc.failed == "" {
				if err == nil {
					t.Fatalf("prompt.compose decided %+v", res.Outcome)
				}
				return
			}
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, tc.failed) || !strings.Contains(res.Outcome.Next, tc.next) {
				t.Fatalf("prompt.compose = %+v, %v; want failed with %q, next %q", res.Outcome, err, tc.failed, tc.next)
			}
		})
	}
}

// J10.2, read-only class: the role answers with one JSON document, which the
// engine saves where the capture says, and the prompt forbids every write. A
// handoff answer goes where an edit role's handoff would.
func TestPromptComposeReadOnly(t *testing.T) {
	summary, err := fs.ReadFile(prodcaptain.Content, "schemas/summary.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, role, schema, answer string
		want, absent               []string
	}{
		// run.json names the run's own record, which the answer never replaces.
		{"a reviewer's findings", "reviewer", "summary", "run.json",
			[]string{"Role: reviewer\nPermission class: read-only\n", "Output: answer with one JSON document per schema `summary`",
				"This role is read-only: it edits no file, runs no project code or check,\n", "If your adapter exposes\n  only a shell tool, use it for read-only inspection alone", "\nDecision rules", "Role inputs (read them; they are where this step starts):\nReturn `reviewed: null`.\n",
				"Missing inputs: when an input"},
			[]string{"prodcaptain check", "Use editing tools", "Blocked protocol", "runs no command", "git commands"}},
		{"a drafter's handoff", "", "", "",
			[]string{"Role: drafter\nPermission class: read-only\n", "per schema `handoff`", `answer with status "blocked"`, "(ambiguous requirements,"},
			[]string{"Decision rules", "Role inputs"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worktree := t.TempDir()
			if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			in := setupIn(t, "claude", worktree, fstest.MapFS{"schemas/summary.json": {Data: summary}})
			in.With = map[string]string{"skill": "develop-gh", "class": "read-only", "role": tc.role, "schema": tc.schema, "answer": tc.answer}
			if tc.role == "reviewer" {
				in.With["note"] = "Return `reviewed: null`.\n"
			}
			res, err := compose(context.Background(), in)
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
			}
			text := res.Captures["prompt"]
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("the prompt lacks %q:\n%s", w, text)
				}
			}
			for _, w := range tc.absent {
				if strings.Contains(text, w) {
					t.Errorf("the prompt has %q:\n%s", w, text)
				}
			}
			kind, answer := "summary", filepath.Join(in.RunDir, AnswersDir, tc.answer)
			if tc.schema == "" {
				kind, answer = "handoff", filepath.Join(worktree, handoff.Rel(filepath.Base(in.RunDir)))
			}
			if got := res.Captures["schema"]; got != filepath.Join(in.RunDir, stateio.SnapshotDir, "schemas", kind+".json") {
				t.Errorf("schema = %q, want the snapshot's %s schema", got, kind)
			}
			if got := res.Captures["answer"]; got != answer {
				t.Errorf("answer = %q, want %q", got, answer)
			}
		})
	}
}

// #68: a read-only step that reads, before the implementation, which criteria
// need a command the implementer can't execute is told what the implementer's
// edit step will grant: the checks where the check sandbox applies, with the
// tasks and the project's VM, and no check where it doesn't. An edit step's
// block never lists another role's commands.
func TestPromptComposeListsTheImplementersCommands(t *testing.T) {
	t.Cleanup(func() { sandboxUsable = func(context.Context) bool { return false } })
	for _, tc := range []struct {
		name           string
		usable, extras bool
		want, absent   []string
		unrun          []string    // checks given a not_applicable_reason
		edits          [][2]string // other edits of the profile, old to new
	}{
		{"sandbox usable, a task and a runtime", true, true,
			[]string{"Commands the implementer can execute in its edit step", "- Each registered check, with `prodcaptain check <id>`, where the run's check\n  service runs it, with no git metadata and no credentials:\n  - in the check sandbox, with no network: go-test go-vet.",
				"`prodcaptain task <id>`: db-reset.", "Any command in the project's VM, with `prodcaptain exec -- <command>`",
				// R2-2, ADR-024: the guest's own disk is in reach; only the host's files outside the worktree are not.
				"the guest's own disk, such as its\n  /tmp, which it can read and write", "It never reaches\n  the operator's Docker, a host network or the host's files outside the worktree."},
			[]string{"No check:", "No task:", "No command in a VM", "not applicable"}, nil, nil},
		{"sandbox usable, no task or runtime", true, false,
			[]string{"`prodcaptain check <id>`", "No task: the profile registers none the implementer can run.", "No command in a VM: the project has no runtime the implementer can use."},
			[]string{"No check:", "prodcaptain exec"}, nil, nil},
		{"no sandbox", false, true,
			[]string{"No check: the check sandbox can't apply where the run's driver runs", "runs the registered checks after the step: go-test go-vet.", "No task:", "No command in a VM"},
			[]string{"prodcaptain check <id>", "prodcaptain exec"}, nil, nil},
		// R3-2: a check that never runs is no way to verify a criterion.
		{"a check not applicable", true, false,
			[]string{"  - in the check sandbox, with no network: go-test.",
				"- Never a check registered as not applicable here, which no step runs, in the\n  step or after it, so it verifies no criterion: go-vet."},
			[]string{"with no network: go-test go-vet."}, []string{"go-vet"}, nil},
		{"every check not applicable", true, false,
			[]string{"- No check: every registered check is not applicable here, so none runs.", "verifies no criterion: go-test go-vet."},
			[]string{"prodcaptain check <id>"}, []string{"go-test", "go-vet"}, nil},
		// R4-2, ADR-024: a check is described by where the check service
		// runs it, and what it reaches there.
		{"a runtime check, the VM's network on", true, true,
			[]string{"  - in the check sandbox, with no network: go-test.",
				"  - in the project's VM, with the services the run started and the internet, as the project's runtime allows: go-vet."},
			[]string{"with no network: go-test go-vet."}, nil, [][2]string{{`{"id": "go-vet",`, `{"id": "go-vet", "runtime": true,`}, {`"kind": "lima"`, `"kind": "lima", "network": true`}}},
		{"a runtime check, the VM's network off", true, true,
			[]string{"  - in the project's VM, with the services the run started and of the network only the guest's own services: go-vet."},
			[]string{"the internet"}, nil, [][2]string{{`{"id": "go-vet",`, `{"id": "go-vet", "runtime": true,`}}},
		{"a check with the network", true, false,
			[]string{"  - in the check sandbox, with no network: go-test.", "  - in the check sandbox, with the network: go-vet."},
			[]string{"project's VM, with the services"}, nil, [][2]string{{`{"id": "go-vet",`, `{"id": "go-vet", "network": true,`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandboxUsable = func(context.Context) bool { return tc.usable }
			schema, err := fs.ReadFile(prodcaptain.Content, "schemas/criteria-commands.json")
			if err != nil {
				t.Fatal(err)
			}
			worktree := t.TempDir()
			if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			in := setupIn(t, "claude", worktree, fstest.MapFS{"schemas/criteria-commands.json": {Data: schema}})
			if tc.extras {
				path := filepath.Join(homeOf(in.RunDir), "projects", "demo.json")
				doc, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				extra := `"runtime": {"kind": "lima"}, "tasks": [{"id": "db-reset", "command": "reset", "timeout_s": 60, "runtime": true}], "checks":`
				if err := os.WriteFile(path, []byte(strings.Replace(string(doc), `"checks":`, extra, 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, e := range tc.edits {
				path := filepath.Join(homeOf(in.RunDir), "projects", "demo.json")
				doc, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(doc), e[0]) {
					t.Fatalf("the profile has no %q to edit:\n%s", e[0], doc)
				}
				if err := os.WriteFile(path, []byte(strings.Replace(string(doc), e[0], e[1], 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range tc.unrun {
				path := filepath.Join(homeOf(in.RunDir), "projects", "demo.json")
				doc, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(strings.Replace(string(doc), `{"id": "`+id+`",`, `{"id": "`+id+`", "not_applicable_reason": "not on this machine",`, 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			in.With = map[string]string{"skill": "develop-gh", "class": "read-only", "role": "drafter", "schema": "criteria-commands",
				"answer": "criteria-commands.json", "inputs": "issue.json", "commands_of": "implementer"}
			res, err := compose(context.Background(), in)
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
			}
			text := res.Captures["prompt"]
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("the prompt lacks %q:\n%s", w, text)
				}
			}
			for _, w := range tc.absent {
				if strings.Contains(text, w) {
					t.Errorf("the prompt has %q:\n%s", w, text)
				}
			}
		})
	}
	// The implementer's own block grants its commands, and names no other
	// role's.
	in := setup(t, "claude")
	res, err := compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
	}
	if text := res.Captures["prompt"]; strings.Contains(text, "can execute in its edit step") {
		t.Errorf("an edit step's block lists a role's commands:\n%s", text)
	}
}

// Only a line that is exactly "---" closes a skill's front matter: a line
// such as "---x" doesn't, so requires after it is still read, and front
// matter it alone would close is no front matter.
func TestFrontMatterClosesOnlyAtDashes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, text string
		ok         bool
		requires   []Requirement
	}{
		{"closed", "---\nname: a\nrequires:\n  - { path: r.md, optional: false }\n---\n", true, []Requirement{{Path: "r.md"}}},
		{"closed at the end", "---\nname: a\nrequires:\n  - { path: r.md, optional: false }\n---", true, []Requirement{{Path: "r.md"}}},
		{"---x before requires", "---\nname: a\n---x\nrequires:\n  - { path: r.md, optional: false }\n---\n", true, []Requirement{{Path: "r.md"}}},
		{"closed only by ---x", "---\nname: a\nrequires:\n  - { path: r.md, optional: false }\n---x\n", false, nil},
	} {
		_, ok := FrontMatter([]byte(c.text))
		reqs, err := Requires([]byte(c.text))
		if ok != c.ok || err != nil || !slices.Equal(reqs, c.requires) {
			t.Errorf("%s: closed %v, requires %+v, %v; want closed %v, requires %+v", c.name, ok, reqs, err, c.ok, c.requires)
		}
	}
}

// #175: every step of onboard-project, project-inception and develop-issue
// whose agent writes a handoff gets a prompt that shows the handoff schema,
// its rules and a valid done and blocked example, for each agent CLI, in a
// worktree with no schemas/ folder: the agent never has to find the schema
// in the project, as it had to on the projects #67 onboarded.
func TestPromptComposeShowsTheHandoffSchemaInEveryShippedStep(t *testing.T) {
	shipped := fstest.MapFS{}
	err := fs.WalkDir(prodcaptain.Content, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasPrefix(p, "skills/") || strings.HasPrefix(p, "schemas/")) {
			return err
		}
		data, err := fs.ReadFile(prodcaptain.Content, p)
		shipped[p] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, workflow := range []string{"onboard-project", "project-inception", "develop-issue"} {
		data, err := fs.ReadFile(prodcaptain.Content, "workflows/"+workflow+"-v1.0.yaml")
		if err != nil {
			t.Fatal(err)
		}
		w, err := loader.ParseWorkflowSource(data, workflow+"-v1.0.yaml", loader.Options{})
		if err != nil {
			t.Fatal(err)
		}
		var composes []*model.Step
		var walk func([]model.Step)
		walk = func(scope []model.Step) {
			for i := range scope {
				if s := &scope[i]; s.Builtin == ComposeName && (s.With["schema"] == "" || s.With["schema"] == "handoff") {
					composes = append(composes, s)
				}
				walk(scope[i].Steps)
			}
		}
		walk(w.Steps)
		if len(composes) == 0 {
			t.Fatalf("%s composes no prompt", workflow)
		}
		for _, s := range composes {
			for _, provider := range []string{"claude", "codex"} {
				t.Run(workflow+"/"+s.ID+"/"+provider, func(t *testing.T) {
					worktree := t.TempDir()
					if out, err := exec.Command("git", "init", "-q", worktree).CombinedOutput(); err != nil {
						t.Fatalf("git init: %v: %s", err, out)
					}
					in := setupIn(t, provider, worktree, shipped)
					in.With = map[string]string{}
					for k, v := range s.With {
						if strings.Contains(v, "{{") { // the run's own values: none needed here
							v = ""
						}
						in.With[k] = v
					}
					res, err := compose(context.Background(), in)
					if err != nil || res.Outcome.Status != steps.StatusOK {
						t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
					}
					if _, err := os.Stat(filepath.Join(worktree, "schemas")); !os.IsNotExist(err) {
						t.Fatalf("the worktree has a schemas/ folder: %v", err)
					}
					text := res.Captures["prompt"]
					for _, part := range []string{
						"The handoff schema, `handoff`, as this run's snapshot holds it",
						`"guide_disposition"`,
						"Rules the schema alone doesn't state:",
						handoff.ExampleDone,
						handoff.ExampleBlocked,
					} {
						if !strings.Contains(text, part) {
							t.Errorf("the prompt lacks %q", part)
						}
					}
					if strings.Contains(text, "schemas/handoff.json") {
						t.Error("the prompt names schemas/handoff.json, a file of ProdCaptain's repository, not of the worktree")
					}
					// Only the operator adds a check to a profile (#198): no
					// agent is told of the command, as of approve and answer.
					if strings.Contains(text, "add-check") {
						t.Error("the prompt names add-check, which only the operator runs")
					}
					if s.With["class"] != ClassReadOnly && !strings.Contains(text, " handoff validate "+handoff.Rel(filepath.Base(in.RunDir))+" --run ") {
						t.Error("the prompt doesn't give the handoff check command")
					}
				})
			}
		}
	}
}

// #182: the prompt of a project whose profile links the project holding its
// contracts lists that project's documents, each with the project and its
// checkout, present or missing there, as documents to read and never to
// change in this run. A link that can't be followed refuses the prompt with
// what to correct.
func TestPromptComposeListsLinkedContracts(t *testing.T) {
	t.Parallel()
	in := setup(t, "claude")
	home := filepath.Dir(filepath.Dir(filepath.Dir(in.RunDir)))
	design := t.TempDir()
	if err := os.MkdirAll(filepath.Join(design, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(design, "docs", "architecture.md"), []byte("# Architecture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(id, doc string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "projects", id+".json"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("design", `{"version": 1, "id": "design", "worktree": "`+design+`", "lifecycle": "inception",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}, {"role": "user_journey", "path": "docs/journeys.md"}]}}`)
	write("demo", `{"version": 1, "id": "demo", "worktree": "`+in.ProjectRoot+`", "lifecycle": "inception", "context": {"docs": [], "contracts_project": "design"},
  "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]}`)
	res, err := compose(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("prompt.compose = %+v, %v", res.Outcome, err)
	}
	for _, want := range []string{
		"- architecture `docs/architecture.md`: present, in the ProdCaptain project design at " + design + ", which holds this project's contracts: read it there; only a run of that project changes it\n",
		"- user_journey `docs/journeys.md`: missing, in the ProdCaptain project design at " + design + ",",
	} {
		if !strings.Contains(res.Captures["prompt"], want) {
			t.Errorf("the prompt lacks %q:\n%s", want, res.Captures["prompt"])
		}
	}

	write("demo", `{"version": 1, "id": "demo", "worktree": "`+in.ProjectRoot+`", "lifecycle": "inception", "context": {"docs": [], "contracts_project": "nowhere"},
  "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]}`)
	if res, err := compose(context.Background(), in); err == nil && res.Outcome.Status == steps.StatusOK {
		t.Errorf("prompt.compose with a link to no profile = %+v; want it refused", res.Outcome)
	} else if text := fmt.Sprint(err) + res.Outcome.Reason + res.Outcome.Next; !strings.Contains(text, "context.contracts_project") {
		t.Errorf("the refusal %q names no context.contracts_project to correct", text)
	}
}

// R2-5, ADR-003: commands_of is an input of prompt.compose@2 only; the name
// the shipped snapshots use keeps its inputs, and refuses it.
func TestPromptComposeTakesCommandsOfAsVersion2Only(t *testing.T) {
	t.Parallel()
	in := steps.Input{RunDir: t.TempDir(), With: map[string]string{"skill": "criteria-commands", "role": "drafter", "class": ClassReadOnly, "commands_of": "implementer"}}
	if _, err := compose1(context.Background(), in); err == nil || !strings.Contains(err.Error(), "with.commands_of needs prompt.compose@2") {
		t.Errorf("prompt.compose with commands_of = %v; want a refusal naming prompt.compose@2", err)
	}
	Register()
	for name, want := range map[string]bool{ComposeName: true, Compose2Name: true} {
		if _, ok := steps.Lookup(name); ok != want {
			t.Errorf("%s registered %v; want %v", name, ok, want)
		}
	}
}
