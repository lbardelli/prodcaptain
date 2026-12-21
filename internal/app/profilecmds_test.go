package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The profile and config commands share PRODCAPTAIN_HOME: an imported profile is
// found again from its checkout, with the settings merged under it.
func TestProfileAndConfigCommands(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"sub/a.txt": "a\n"})
	writeFiles(t, home, map[string]string{"oldfactory.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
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
		{"profile import oldfactory.json --network lint", home, KindInvalidInput, []string{"lint"}},
		{"profile import oldfactory.json --network=deps", home, "", []string{`"key":"agent_runner_profile","action":"dropped"`, `"network":["deps"]`}},
		{"profile import oldfactory.json", home, KindProfileExists, []string{"sample.json"}},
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
		{"profile import oldfactory.json --network", home, KindInvalidInput, []string{"usage:"}},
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
