package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/profile"
)

// The profile and config commands share PRODCAPTAIN_HOME: an imported profile is
// found again from its checkout, with the settings merged under it.
func TestProfileAndConfigCommands(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"sub/a.txt": "a\n"})
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default", "roles": {"reviewer": {"effort": "high"}},
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain")}
	sub := filepath.Join(repo, "sub")

	for _, step := range []struct {
		args string // split at spaces; '' is an empty argument
		dir  string
		kind string   // the error's kind; empty for success
		want []string // what the JSON document holds
	}{
		{"profile show", sub, KindProfileNotFound, []string{`"next":"prodcaptain profile import`}},
		{"profile import earlier.json --network lint", home, KindInvalidInput, []string{"lint"}},
		{"profile import earlier.json --network=deps", home, "", []string{`"key":"agent_runner_profile","action":"dropped"`, `"network":["deps"]`}},
		{"profile import earlier.json", home, KindProfileExists, []string{"sample.json"}},
		{"config set roles.reviewer.model a-model", home, "", []string{`"key":"roles.reviewer.model","value":"a-model"`}},
		{"config set budgets.research 6", home, KindInvalidInput, []string{`"path":"$.budgets.research"`}},
		{"config get budgets.research", home, "", []string{`"value":3`}},
		{"config get", home, "", []string{`"reviewer":{"cli":"codex","model":"a-model"}`, `"remediation":2`}},
		{"profile show", sub, "", []string{`"id":"sample"`, `"reviewer":{"cli":"codex","model":"a-model","effort":"high"}`}},
		{"profile show sample", home, "", []string{`"id":"sample"`}},
		{"config set roles.reviewer.model ''", home, "", []string{`"value":null`}},
		{"config set models.codex.gpt-6.2-sol.efforts low,high", home, "", []string{`"key":"models.codex.gpt-6.2-sol.efforts","value":["low","high"]`}},
		{"config set models.codex.gpt-6.2-sol.family acme", home, KindInvalidInput, []string{`"path":"$.models.codex[0].family"`}},
		{"config get models.codex", home, "", []string{`"value":[{"id":"gpt-6.2-sol","efforts":["low","high"]}]`}},
		{"config get", home, "", []string{`"models":{"codex":[{"id":"gpt-6.2-sol","efforts":["low","high"]}]}`,
			`"accounts":[{"provider":"claude","n":1,"billing":"subscription","order":1,"actions":[{"id":"login","argv":["account","login","claude","1"]}]}`}},
		// After --, a value is taken as given, also one that starts with "-"
		// or is --json; before it, --json is the output flag.
		{"config set roles.reviewer.label -- -a-label", home, "", []string{`"key":"roles.reviewer.label","value":"-a-label"`}},
		{"config set roles.reviewer.label -- --json", home, "", []string{`"key":"roles.reviewer.label","value":"--json"`}},
		{"config set roles.reviewer.label -- ''", home, "", []string{`"key":"roles.reviewer.label","value":null`}},
		{"config set roles.reviewer.label -- a b", home, KindInvalidInput, []string{"usage:"}},
		{"profile show", home, KindInvalidInput, []string{"prodcaptain profile show <id>"}},
		{"profile show sample --network deps", home, KindInvalidInput, []string{"usage:"}},
		{"profile import", home, KindInvalidInput, []string{"usage:"}},
		{"profile import earlier.json --network", home, KindInvalidInput, []string{"usage:"}},
		{"config set budgets.research", home, KindInvalidInput, []string{"usage:"}},
		{"config", home, KindInvalidInput, []string{"usage:"}},
	} {
		args := strings.Fields(step.args)
		for i := range args {
			args[i] = strings.Trim(args[i], "'")
		}
		// --json goes before any --, as the extension sends it.
		if i := slices.Index(args, "--"); i >= 0 {
			args = slices.Insert(args, i, "--json")
		} else {
			args = append(args, "--json")
		}
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, step.dir, args...)
		d := decode(t, stdout)
		kind := ""
		if d.Error != nil {
			kind = d.Error.Kind
		}
		if kind != step.kind || (code == 0) != (step.kind == "") {
			t.Fatalf("%s: exit %d, %s; want the error kind %q", step.args, code, stdout, step.kind)
		}
		for _, want := range step.want {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s: got %s; want it to hold %s", step.args, stdout, want)
			}
		}
	}

	// A --json after -- is the value, not the output flag: without --json
	// before it, the answer is text, and the value is saved as given.
	code, stdout, _ := invoke(t, "darwin", "arm64", vars, home, "config", "set", "roles.reviewer.label", "--", "--json")
	if code != 0 || stdout != "roles.reviewer.label = --json\n" {
		t.Errorf("config set roles.reviewer.label -- --json: exit %d, printed %q; want the text roles.reviewer.label = --json", code, stdout)
	}
	if _, out, _ := invoke(t, "darwin", "arm64", vars, home, "config", "get", "roles.reviewer.label", "--json"); !strings.Contains(out, `"value":"--json"`) {
		t.Errorf("config get roles.reviewer.label --json = %s; want the saved value --json", out)
	}

	// People get the same facts as text.
	_, stdout, _ = invoke(t, "darwin", "arm64", vars, sub, "profile", "show")
	for _, want := range []string{"sample.json\n", `"version": 1`, "\nroles.reviewer.effort = high\n", "\nbudgets.remediation = 2\n", "\nmodels.codex.gpt-6.2-sol = efforts low,high\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("profile show printed %q; want it to hold %q", stdout, want)
		}
	}
	_, stdout, _ = invoke(t, "darwin", "arm64", vars, home, "config", "get", "models.codex")
	if want := "models.codex.gpt-6.2-sol = efforts low,high\n"; stdout != want {
		t.Errorf("config get models.codex printed %q; want %q", stdout, want)
	}
}

// #272: profile set changes one role field or budget of a project's profile,
// checked as config set checks a setting, and config get shows, for the open
// folder's project, each value its next run pins and where it comes from.
// A refusal leaves the profile byte for byte; removing a value gives the
// settings' back to the next run.
func TestProfileSet(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"sub/a.txt": "a\n"})
	bare := gitRepo(t, map[string]string{"a.txt": "a\n"})
	pcHome := filepath.Join(home, "prodcaptain")
	vars := map[string]string{"PRODCAPTAIN_HOME": pcHome}
	sub := filepath.Join(repo, "sub")
	const doc = `{"version": 1, "id": "sample", "worktree": "%s", "lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60}]}`
	writeFiles(t, filepath.Join(pcHome, "projects"), map[string]string{"sample.json": fmt.Sprintf(doc, repo)})
	profilePath := filepath.Join(pcHome, "projects", "sample.json")

	for _, step := range []struct {
		args string // split at spaces; '' is an empty argument
		dir  string
		kind string   // the error's kind; empty for success
		want []string // what the JSON document holds
	}{
		{"config get", repo, "", []string{`"project":{"id":"sample","path":"` + profilePath + `"`, `"roles.reviewer.cli":{"value":"codex","source":"default"}`,
			`"budgets.research":{"value":3,"source":"default"}`, `"model_lists":[]`}},
		{"config set roles.reviewer.cli claude", home, "", nil},
		{"config get", sub, "", []string{`"roles.reviewer.cli":{"value":"claude","source":"settings"}`}},
		{"profile set roles.reviewer.cli codex", sub, "", []string{`"profile":"sample"`, `"key":"roles.reviewer.cli","own":"codex","value":"codex","source":"project"`}},
		{"profile set budgets.research 4 --profile=sample", home, "", []string{`"key":"budgets.research","own":4,"value":4,"source":"project"`}},
		// Under all projects, the setting stays claude, and the project's
		// value, which wins for it, is codex.
		{"config get", repo, "", []string{`"reviewer":{"cli":"claude"}`, `"roles.reviewer.cli":{"value":"codex","source":"project"}`,
			`"budgets.research":{"value":4,"source":"project"}`}},
		// Each refusal says why, and changes nothing.
		{"profile set budgets.research 6", repo, KindInvalidInput, []string{`$.budgets.research: must be at most 5`}},
		{"profile set roles.reviewer.effort huge", repo, KindInvalidInput, []string{`\"huge\" is not an effort`}},
		{"profile set roles.nobody.cli codex", repo, KindInvalidInput, []string{"unknown setting"}},
		{"profile set roles.reviewer.cli gemini", repo, KindInvalidInput, []string{"$.roles.reviewer.cli"}},
		{"profile set models.codex.gpt-x.label X", repo, KindInvalidInput, []string{"model lists are not changed here"}},
		// #65: the GitHub Project, whole on a profile with none, then field
		// by field, and removed.
		{"profile set github.project my-org/7", repo, "", []string{`"key":"github.project","own":"my-org/7","value":"my-org/7","source":"project"`}},
		{"profile set github.project.status Todo", repo, "", []string{`"key":"github.project.status","own":"Todo"`}},
		{"profile set github.project.number 8", repo, "", []string{`"key":"github.project.number","own":8`}},
		{"profile set github.project.number 0", repo, KindInvalidInput, []string{"is not a Project number"}},
		{"profile set github.project my-org", repo, KindInvalidInput, []string{"is not <owner>/<number>"}},
		{"profile set github.project.status -- ''", repo, "", []string{`"key":"github.project.status","own":null`}},
		{"profile set github.project -- ''", repo, "", []string{`"key":"github.project","own":null`}},
		{"profile set github.project.number 3", repo, KindInvalidInput, []string{"owner"}},
		// Every refusal appends the usage line, so each step asserts the
		// text only its own reason gives.
		{"profile set roles.reviewer.cli codex", home, KindInvalidInput, []string{"the current folder is not in a git checkout: name the profile with --profile=<id>"}},
		{"profile set roles.reviewer.cli codex --profile=nosuch", home, KindProfileNotFound, nil},
		{"profile set roles.reviewer.cli", repo, KindInvalidInput, []string{`"message":"usage: prodcaptain profile set`}},
		{"profile set roles.reviewer.cli codex --for=x", repo, KindInvalidInput, []string{"does not take --for=x"}},
		// J1.6 (#325): where CI runs, hosted by default, local for all
		// projects, and each way for one; a mode that isn't one is refused.
		{"config get", repo, "", []string{`"ci":{"mode":"hosted"}`, `"ci.mode":{"value":"hosted","source":"default"}`}},
		{"config set ci.mode local", home, "", []string{`"key":"ci.mode","value":"local"`}},
		{"config get", repo, "", []string{`"ci.mode":{"value":"local","source":"settings"}`}},
		{"profile set ci.mode hosted", repo, "", []string{`"key":"ci.mode","own":"hosted","value":"hosted","source":"project"`}},
		{"profile set ci.mode -- ''", repo, "", []string{`"key":"ci.mode","own":null,"value":"local","source":"settings"`}},
		{"config set ci.mode hosted", home, "", nil},
		{"profile set ci.mode local", repo, "", []string{`"key":"ci.mode","own":"local","value":"local","source":"project"`}},
		{"profile set ci.mode self-hosted", repo, KindInvalidInput, []string{`\"self-hosted\" is not a CI mode`}},
		{"config set ci.mode self-hosted", home, KindInvalidInput, []string{`\"self-hosted\" is not a CI mode`}},
		// An empty value removes the project's own, and the settings' applies.
		{"profile set roles.reviewer.cli -- ''", sub, "", []string{`"own":null,"value":"claude","source":"settings"`}},
		{"config get", home, "", []string{`"no_project":"The open folder is not in a git checkout`}},
		{"config get", bare, "", []string{`"no_project":"No profile names the open folder`}},
	} {
		args := strings.Fields(step.args)
		for i := range args {
			args[i] = strings.Trim(args[i], "'")
		}
		if i := slices.Index(args, "--"); i >= 0 {
			args = slices.Insert(args, i, "--json")
		} else {
			args = append(args, "--json")
		}
		before, err := os.ReadFile(profilePath)
		if err != nil {
			t.Fatal(err)
		}
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, step.dir, args...)
		d := decode(t, stdout)
		kind := ""
		if d.Error != nil {
			kind = d.Error.Kind
		}
		if kind != step.kind || (code == 0) != (step.kind == "") {
			t.Fatalf("%s: exit %d, %s; want the error kind %q", step.args, code, stdout, step.kind)
		}
		for _, want := range step.want {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s: got %s; want it to hold %s", step.args, stdout, want)
			}
		}
		if after, err := os.ReadFile(profilePath); kind != "" && (err != nil || string(after) != string(before)) {
			t.Errorf("%s was refused, yet the profile changed from %s to %s (%v)", step.args, before, after, err)
		}
	}
	// #65: what the message says the next publication does with the stored
	// values, in the text a person reads.
	text := func(args ...string) string {
		_, out, _ := invoke(t, "darwin", "arm64", vars, repo, args...)
		return out
	}
	text("profile", "set", "github.project", "my-org/7")
	if got := text("profile", "set", "github.project.status", ""); !strings.Contains(got, "Project 7 of my-org stays, and its Status defaults to Backlog") {
		t.Errorf("clearing the Status said %q; want the Project to stay with Backlog", got)
	}
	if got := text("profile", "set", "github.project.status", "Todo"); !strings.Contains(got, "go to Project 7 of my-org with Status Todo, for each plan that names no Project of its own") {
		t.Errorf("setting the Status said %q; want the profile's Project as the default for plans that name none", got)
	}
	if got := text("profile", "set", "github.project", ""); !strings.Contains(got, "places no issue on a Project") {
		t.Errorf("removing the Project said %q", got)
	}
	// The writes kept the profile's other keys.
	written, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(written, &p); err != nil || p["checks"] == nil || p["context"] == nil || p["lifecycle"] != "inception" || p["worktree"] != repo {
		t.Errorf("the profile lost a key: %s (%v)", written, err)
	}

	// The next run pins the project's value.
	if _, out, _ := invoke(t, "darwin", "arm64", vars, repo, "profile", "set", "roles.verifier.effort", "xhigh"); !strings.Contains(out, "roles.verifier.effort = xhigh in "+profilePath) {
		t.Errorf("profile set without --json printed %q; want the value and the profile", out)
	}
	a := &app{out: io.Discard, errOut: io.Discard, env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: repo}}
	spec, err := a.runSpec(pcHome, "")
	if err != nil {
		t.Fatal(err)
	}
	if pin := spec.Pins.Roles["verifier"]; pin.Effort != "xhigh" || spec.Pins.Budgets["research"] != 4 || spec.Pins.Roles["reviewer"].Provider != "claude" {
		t.Errorf("the next run pins verifier %+v, research %d and reviewer %+v; want xhigh and 4 from the project, claude from the settings",
			pin, spec.Pins.Budgets["research"], spec.Pins.Roles["reviewer"])
	}
	if spec.Pins.CIMode() != profile.CILocal {
		t.Errorf("the next run pins CI %q; want local, from the project", spec.Pins.CI)
	}
}
