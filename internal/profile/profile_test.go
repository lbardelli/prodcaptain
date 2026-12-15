package profile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"prodcaptain/internal/schema"
)

// bfProfile is a profile of the earlier factory with every key it folds, plus
// the fields given.
func bfProfile(fields string) []byte {
	return []byte(`{
  "id": "sample",
  "worktree": "/path/to/worktree",
  "context": {"docs": []},
  "checks": [
    {"id": "deps", "command": "make deps && make tools", "required": true, "timeout_s": 60},
    {"id": "test", "command": "make test", "required": true, "timeout_s": 60}
  ],
  "roles": {"reviewer": {"cli": "codex", "model": null, "effort": "high"}},
  "agent_runner_profile": "default",
  "github": {"repo": "owner/repo", "base_branch": "main"}` + fields + `
}`)
}

func wantFault(t *testing.T, err error, path string) {
	t.Helper()
	var faults schema.Errors
	if !errors.As(err, &faults) || faults[0].Path != path {
		t.Errorf("got error %v; want a fault at %s", err, path)
	}
}

// Each field takes the first layer that sets it: the run override, the profile,
// the settings, then the built-in default.
func TestMergeOrder(t *testing.T) {
	t.Parallel()
	override := Layer{
		Roles:   map[string]Role{"reviewer": {Model: "from-override"}},
		Budgets: map[string]int{"remediation": 0},
	}
	project := Layer{
		Roles:   map[string]Role{"reviewer": {CLI: "claude", Model: "from-profile"}},
		Budgets: map[string]int{"remediation": 7, "research": 4},
	}
	settings := Layer{
		Roles: map[string]Role{
			"reviewer": {CLI: "codex", Model: "from-settings", Effort: "high"},
			"drafter":  {Label: "work"},
		},
		Budgets: map[string]int{"remediation": 8, "research": 5, "quota_retries": 9},
	}
	got, err := Resolve(override, project, settings)
	if err != nil {
		t.Fatal(err)
	}
	want := Layer{
		Roles: map[string]Role{
			"implementer": {CLI: "claude"},
			"designer":    {CLI: "claude"},
			"reviewer":    {CLI: "claude", Model: "from-override", Effort: "high"},
			"challenger":  {CLI: "claude"},
			"verifier":    {CLI: "claude"},
			"drafter":     {CLI: "claude", Label: "work"},
		},
		Budgets: map[string]int{
			"check_repair": 2, "remediation": 0, "research": 4,
			"journey_turns": 200, "milestone_issues": 100, "quota_retries": 9,
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("merged selection (-want +got):\n%s", diff)
	}

	_, err = Resolve(Layer{Roles: map[string]Role{"reviewer": {CLI: "other"}}}, Layer{}, Layer{})
	wantFault(t, err, "$.roles.reviewer.cli")
}

// A value above its ceiling is refused wherever it comes from, and the ceiling
// itself is accepted (P17).
func TestBudgetCeiling(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]schema.Budget{
		"check_repair":     {Default: 2, Ceiling: 5},
		"remediation":      {Default: 2, Ceiling: 20},
		"research":         {Default: 3, Ceiling: 5},
		"journey_turns":    {Default: 200, Ceiling: 200},
		"milestone_issues": {Default: 100, Ceiling: 100},
		"quota_retries":    {Default: 3, Ceiling: 10},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, path := t.TempDir(), "$.budgets."+name
			if got := Defaults().Budgets[name]; got != want.Default {
				t.Errorf("the default is %d; want %d", got, want.Default)
			}
			at, above := map[string]int{name: want.Ceiling}, map[string]int{name: want.Ceiling + 1}

			if got, err := Resolve(Layer{Budgets: at}, Layer{}, Layer{}); err != nil || got.Budgets[name] != want.Ceiling {
				t.Errorf("a run override at the ceiling gives %d, %v; want %d", got.Budgets[name], err, want.Ceiling)
			}
			_, err := Resolve(Layer{Budgets: above}, Layer{}, Layer{})
			wantFault(t, err, path)

			if err := Set(home, "budgets."+name, strconv.Itoa(want.Ceiling)); err != nil {
				t.Errorf("a setting at the ceiling is refused: %v", err)
			}
			wantFault(t, Set(home, "budgets."+name, strconv.Itoa(want.Ceiling+1)), path)
			if got, err := LoadSettings(home); err != nil || got.Budgets[name] != want.Ceiling {
				t.Errorf("after the refusal the setting is %d, %v; want %d, unchanged", got.Budgets[name], err, want.Ceiling)
			}

			doc, err := json.Marshal(map[string]any{
				"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception",
				"context": map[string]any{"docs": []any{}}, "budgets": above,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(projectsDir(home), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(projectsDir(home), "sample.json"), doc, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = Load(home, "sample")
			wantFault(t, err, path)
		})
	}
}

func TestImportBFProfile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	source := bfProfile(`, "remediation_budget": 4, "doc_triage_max_items": 5,
		"milestone_runner": {"merge_method": "squash", "quota_retries": 6}`)
	r, err := Import(home, source, []string{"deps"})
	if err != nil {
		t.Fatal(err)
	}
	var folded []string
	for _, c := range r.Changes {
		folded = append(folded, c.Action+" "+c.Key+" > "+c.To)
	}
	if diff := cmp.Diff([]string{
		"folded agent_runner_profile > roles",
		"folded remediation_budget > budgets.remediation",
		"folded milestone_runner.quota_retries > budgets.quota_retries",
	}, folded); diff != "" {
		t.Errorf("reported changes (-want +got):\n%s", diff)
	}
	if !strings.Contains(r.Changes[0].Note, `"default"`) {
		t.Errorf("the note %q doesn't name the profile set", r.Changes[0].Note)
	}

	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	// The whole document: what folded moved, what was added, and all the rest.
	var want, got map[string]any
	if err := json.Unmarshal(bfProfile(`, "version": 1, "doc_triage_max_items": 5,
		"milestone_runner": {"merge_method": "squash"},
		"budgets": {"remediation": 4, "quota_retries": 6}`), &want); err != nil {
		t.Fatal(err)
	}
	delete(want, "agent_runner_profile")
	want["checks"].([]any)[0].(map[string]any)["network"] = true
	if err := json.Unmarshal(p.Doc, &got); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("imported profile (-want +got):\n%s", diff)
	}
	if !strings.Contains(string(p.Doc), "make deps && make tools") {
		t.Errorf("the check's command is escaped, so it is hard to edit:\n%s", p.Doc)
	}

	// A second import never replaces the profile, which may have been edited.
	if _, err := Import(home, bfProfile(""), nil); !errors.Is(err, fs.ErrExist) {
		t.Errorf("importing again: %v; want fs.ErrExist", err)
	}
	if again, err := Load(home, "sample"); err != nil || string(again.Doc) != string(p.Doc) {
		t.Errorf("importing again changed the profile (%v)", err)
	}
}

// A refused import names the fault where the operator's file has it, and writes
// no profile.
func TestImportRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, fields, path string }{
		{"unknown key", `, "colour": "red"`, "$.colour"},
		{"unknown nested key", `, "timeouts": {"agents_s": 1}`, "$.timeouts.agents_s"},
		{"profile already in format 1", `, "version": 1`, "$.version"},
		{"folded budget above its ceiling", `, "remediation_budget": 21`, "$.remediation_budget"},
		{"folded retries above their ceiling", `, "milestone_runner": {"quota_retries": 11}`, "$.milestone_runner.quota_retries"},
		{"wrongly typed doc triage items", `, "doc_triage_max_items": "5"`, "$.doc_triage_max_items"},
		{"id that leaves the folder", `, "id": "../sample"`, "$.id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			_, err := Import(home, bfProfile(tc.fields), nil)
			wantFault(t, err, tc.path)
			if files, _ := filepath.Glob(filepath.Join(home, "*", "*")); len(files) > 0 {
				t.Errorf("the refused import wrote %v", files)
			}
		})
	}
	for _, doc := range []string{"", "null", "[]", "{} {}"} {
		if _, err := Import(t.TempDir(), []byte(doc), nil); err == nil {
			t.Errorf("imported %q", doc)
		}
	}
	if _, err := Import(t.TempDir(), bfProfile(""), []string{"deps", "lint"}); err == nil || !strings.Contains(err.Error(), `"lint"`) {
		t.Errorf("network for a check the profile lacks: %v; want an error naming it", err)
	}
}

func TestForWorktree(t *testing.T) {
	t.Parallel()
	home, worktree := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(worktree, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ForWorktree(home, worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("with no profiles: %v; want fs.ErrNotExist", err)
	}
	add := func(id, worktree string) {
		t.Helper()
		doc := strings.NewReplacer(`"sample"`, strconv.Quote(id), `"/path/to/worktree"`, strconv.Quote(worktree)).Replace(string(bfProfile("")))
		if _, err := Import(home, []byte(doc), nil); err != nil {
			t.Fatal(err)
		}
	}
	add("other", "/elsewhere")
	add("linked", link)
	if p, err := ForWorktree(home, worktree); err != nil || p.ID != "linked" {
		t.Errorf("got %v, %v; want the profile that names the folder through a link", p, err)
	}
	add("twin", worktree)
	if _, err := ForWorktree(home, worktree); err == nil || !strings.Contains(err.Error(), "linked, twin") {
		t.Errorf("two profiles of one worktree: %v; want an error naming both", err)
	}
}

// Set keeps the other settings, also when several processes write at once, and
// an empty value removes a setting.
func TestSetSettings(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	want := Layer{Roles: map[string]Role{}, Budgets: map[string]int{}}
	for role := range Defaults().Roles {
		want.Roles[role] = Role{CLI: "codex", Model: "a-model"}
	}
	for name := range Defaults().Budgets {
		want.Budgets[name] = 1
	}
	var wg sync.WaitGroup
	for _, key := range Keys() {
		value, _ := want.Get(key)
		if value == nil {
			continue
		}
		wg.Go(func() {
			text, ok := value.(string)
			if !ok {
				text = strconv.Itoa(value.(int))
			}
			if err := Set(home, key, text); err != nil {
				t.Errorf("set %s: %v", key, err)
			}
		})
	}
	wg.Wait()
	got, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("settings after concurrent changes (-want +got):\n%s", diff)
	}

	for _, key := range []string{"roles.reviewer.cli", "roles.reviewer.model", "budgets.research"} {
		if err := Set(home, key, ""); err != nil {
			t.Fatal(err)
		}
	}
	delete(want.Roles, "reviewer")
	delete(want.Budgets, "research")
	if got, err = LoadSettings(home); err != nil || !cmp.Equal(want, got) {
		t.Errorf("after removing three settings (%v) (-want +got):\n%s", err, cmp.Diff(want, got))
	}

	for key, value := range map[string]string{"roles.reviewer": "codex", "budget.research": "1", "budgets.research": "many"} {
		if err := Set(home, key, value); err == nil {
			t.Errorf("set %s to %s: accepted", key, value)
		}
	}
}

// An invalid settings file is refused with its path, and a change doesn't
// overwrite it.
func TestInvalidSettings(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.json")
	const doc = `{"budgets": {"research": 99}}`
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	_, loadErr := LoadSettings(home)
	for what, err := range map[string]error{"load": loadErr, "set": Set(home, "budgets.remediation", "1")} {
		wantFault(t, err, "$.budgets.research")
		if err != nil && !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v doesn't name %s", what, err, path)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != doc {
		t.Errorf("the file is now %q (%v); want it unchanged", data, err)
	}
}
