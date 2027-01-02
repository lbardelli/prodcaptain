package profile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"prodcaptain/internal/schema"
)

// checkout makes an empty git repository and returns its root.
func checkout(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return root
}

// bfProfile is a profile of the earlier factory for the given worktree, plus
// the fields given.
func bfProfile(worktree, fields string) []byte {
	return []byte(`{
  "id": "sample",
  "worktree": ` + strconv.Quote(worktree) + `,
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

// writeProfile writes a profile's file as it is, unchecked.
func writeProfile(t *testing.T, home, id, doc string) {
	t.Helper()
	if err := os.MkdirAll(projectsDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectsDir(home), id+".json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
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
		CI: CI{Mode: CIHosted},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("merged selection (-want +got):\n%s", diff)
	}

	_, err = Resolve(Layer{Roles: map[string]Role{"reviewer": {CLI: "other"}}}, Layer{}, Layer{})
	wantFault(t, err, "$.roles.reviewer.cli")
}

// P17: every budget is clamped to its ceiling. No source can take a budget past
// it: a value above it is refused wherever it comes from (a run override, a
// setting, a profile or a change of a running run's pins), and nothing is
// written; the ceiling itself is accepted.
func TestBudgetClampedToCeiling(t *testing.T) {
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

			load := func(budgets map[string]int) (*Profile, error) {
				doc, err := json.Marshal(map[string]any{
					"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception",
					"context": map[string]any{"docs": []any{}}, "budgets": budgets,
				})
				if err != nil {
					t.Fatal(err)
				}
				writeProfile(t, home, "sample", string(doc))
				return Load(home, "sample")
			}
			if p, err := load(at); err != nil || p.Budgets[name] != want.Ceiling {
				t.Errorf("a profile at the ceiling gives %v, %v; want %d", p, err, want.Ceiling)
			}
			_, err = load(above)
			wantFault(t, err, path)

			runDir := t.TempDir()
			resolved, err := Resolve(Layer{}, Layer{}, Layer{})
			if err != nil {
				t.Fatal(err)
			}
			if err := WritePins(runDir, NewPins(resolved, nil)); err != nil {
				t.Fatal(err)
			}
			if err := AppendPinChange(runDir, PinChange{Key: "budgets." + name, To: strconv.Itoa(want.Ceiling + 1)}); err == nil {
				t.Errorf("a running run's budget was raised above its ceiling")
			}
			if err := AppendPinChange(runDir, PinChange{Key: "budgets." + name, To: strconv.Itoa(want.Ceiling)}); err != nil {
				t.Errorf("a running run's budget at the ceiling is refused: %v", err)
			}
			if pins, err := ReadPins(runDir); err != nil || pins.Effective().Budgets[name] != want.Ceiling {
				t.Errorf("the running run's budget is %d, %v; want %d", pins.Effective().Budgets[name], err, want.Ceiling)
			}
		})
	}
}

// P4: a profile overrides the settings field by field, and a provider's model
// list whole; a run pins what applied when it started, so a setting changed
// mid-run applies only to the next run.
func TestProfileOverridesSettings(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, kv := range [][2]string{
		{"roles.reviewer.cli", "codex"},
		{"roles.reviewer.model", "gpt-x"},
		{"roles.reviewer.effort", "high"},
		{"roles.challenger.model", "claude-opus-5-5"},
		{"models.codex.gpt-x.efforts", "low,medium,high,xhigh"},
		{"models.codex.gpt-x.family", "openai"},
		{"models.claude.claude-opus-5-5.label", "Opus 5.5"},
		{"models.claude.claude-opus-5-5.family", "anthropic"},
		{"budgets.research", "4"},
		{"budgets.remediation", "5"},
	} {
		if err := Set(home, kv[0], kv[1]); err != nil {
			t.Fatalf("set %s %s: %v", kv[0], kv[1], err)
		}
	}
	profileDoc := func(effort string) string {
		return `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": []},
			"roles": {"reviewer": {"model": "gpt-y", "effort": "` + effort + `"}},
			"models": {"codex": [{"id": "gpt-y", "label": "GPT Y", "efforts": ["medium", "high"], "family": "openai"}]},
			"budgets": {"remediation": 7}}`
	}
	writeProfile(t, home, "sample", profileDoc("medium"))
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(Layer{}, p.Layer, settings)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Role{CLI: "codex", Model: "gpt-y", Effort: "medium"}); got.Roles["reviewer"] != want {
		t.Errorf("reviewer = %+v; want %+v: the profile's model and effort, the settings' CLI", got.Roles["reviewer"], want)
	}
	if want := (Role{CLI: "claude", Model: "claude-opus-5-5"}); got.Roles["challenger"] != want {
		t.Errorf("challenger = %+v; want %+v, from the settings", got.Roles["challenger"], want)
	}
	wantModels := map[string][]Model{
		"codex":  {{ID: "gpt-y", Label: "GPT Y", Efforts: []string{"medium", "high"}, Family: "openai"}},
		"claude": {{ID: "claude-opus-5-5", Label: "Opus 5.5", Family: "anthropic"}},
	}
	if diff := cmp.Diff(wantModels, got.Models); diff != "" {
		t.Errorf("model lists (-want +got):\n%s", diff)
	}
	if got.Budgets["remediation"] != 7 || got.Budgets["research"] != 4 || got.Budgets["check_repair"] != 2 {
		t.Errorf("budgets = %v; want remediation 7 from the profile, research 4 from the settings, check_repair 2 by default", got.Budgets)
	}

	// The run pins that, and its model list checks a later change.
	runDir := t.TempDir()
	if err := WritePins(runDir, NewPins(got, p.Doc)); err != nil {
		t.Fatal(err)
	}
	if err := AppendPinChange(runDir, PinChange{Key: "roles.reviewer.effort", To: "xhigh"}); err == nil {
		t.Error("a running run's reviewer moved to an effort its pinned model doesn't support")
	}

	// A setting changed mid-run reaches the next run only.
	if err := Set(home, "roles.challenger.model", "claude-sonnet-5-5"); err != nil {
		t.Fatal(err)
	}
	pins, err := ReadPins(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if m := pins.Effective().Roles["challenger"].Model; m != "claude-opus-5-5" {
		t.Errorf("the running run's challenger model is %q; want claude-opus-5-5, as pinned", m)
	}
	if pins.Family("codex", "gpt-y") != "openai" {
		t.Errorf("the pinned model list gives gpt-y the family %q; want openai", pins.Family("codex", "gpt-y"))
	}
	if settings, err = LoadSettings(home); err != nil {
		t.Fatal(err)
	}
	if next, err := Resolve(Layer{}, p.Layer, settings); err != nil || next.Roles["challenger"].Model != "claude-sonnet-5-5" {
		t.Errorf("the next run's challenger = %+v, %v; want claude-sonnet-5-5", next.Roles["challenger"], err)
	}

	// The profile's effort must be one its model supports.
	writeProfile(t, home, "sample", profileDoc("xhigh"))
	if p, err = Load(home, "sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(Layer{}, p.Layer, settings); err == nil || !strings.Contains(err.Error(), "roles.reviewer.effort") {
		t.Errorf("a profile's reviewer on an effort gpt-y doesn't support resolves, %v; want a refusal naming roles.reviewer.effort", err)
	}
}

// A model ID that ends in a field's name is refused wherever it comes from, as
// the settings file, a profile or a run override give it, so every
// models.<provider>.<id>[.<field>] key names one model and field. Other dotted
// IDs are taken, and so is the ID the refusal asks for instead.
func TestModelIDNotAFieldName(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"custom.family", "x.label", "efforts"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			models := map[string]any{"codex": []any{map[string]any{"id": "gpt-6.2-sol"}, map[string]any{"id": id, "family": "openai"}}}
			const path = "$.models.codex[1].id"

			settings, err := json.Marshal(map[string]any{"models": models})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "config.json"), settings, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = LoadSettings(home)
			wantFault(t, err, path)

			doc, err := json.Marshal(map[string]any{
				"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception",
				"context": map[string]any{"docs": []any{}}, "models": models,
			})
			if err != nil {
				t.Fatal(err)
			}
			writeProfile(t, home, "sample", string(doc))
			_, err = Load(home, "sample")
			wantFault(t, err, path)

			override := Layer{Models: map[string][]Model{"codex": {{ID: "gpt-6.2-sol"}, {ID: id}}}}
			_, err = Resolve(override, Layer{}, Layer{})
			wantFault(t, err, path)

			// The fix: another ID.
			renamed := strings.ReplaceAll(id, ".", "-") + "-model"
			if err := os.Remove(filepath.Join(home, "config.json")); err != nil {
				t.Fatal(err)
			}
			if err := Set(home, "models.codex."+renamed+".family", "openai"); err != nil {
				t.Fatalf("the renamed model %s is refused: %v", renamed, err)
			}
			got, err := LoadSettings(home)
			if err != nil {
				t.Fatal(err)
			}
			if m, err := got.Get("models.codex." + renamed); err != nil || !cmp.Equal(m, Model{ID: renamed, Family: "openai"}) {
				t.Errorf("get models.codex.%s = %v, %v; want the one model", renamed, m, err)
			}
		})
	}
}

// config set edits a provider's model list one field at a time; get reads it
// back. A model is added last, an empty value removes a field or the model, and
// what the list's rules refuse writes nothing.
func TestSetModels(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, kv := range [][2]string{
		{"models.codex.gpt-6.2-sol.label", "GPT 6.2 Sol"},
		{"models.codex.gpt-6.2-sol.efforts", "low, medium,high"},
		{"models.codex.gpt-6.2-sol.family", "openai"},
		{"models.codex.house-model.family", "openai"},
	} {
		if err := Set(home, kv[0], kv[1]); err != nil {
			t.Fatalf("set %s %s: %v", kv[0], kv[1], err)
		}
	}
	settings, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	want := []Model{
		{ID: "gpt-6.2-sol", Label: "GPT 6.2 Sol", Efforts: []string{"low", "medium", "high"}, Family: "openai"},
		{ID: "house-model", Family: "openai"},
	}
	if diff := cmp.Diff(want, settings.Models["codex"]); diff != "" {
		t.Errorf("codex models (-want +got):\n%s", diff)
	}
	for key, value := range map[string]any{
		"models.codex":                         want,
		"models.codex.gpt-6.2-sol":             want[0],
		"models.codex.gpt-6.2-sol.efforts":     []string{"low", "medium", "high"},
		"models.codex.house-model.label":       nil,
		"models.claude":                        nil,
		"models.claude.claude-opus-5-5.family": nil,
	} {
		if got, err := settings.Get(key); err != nil || !cmp.Equal(got, value) {
			t.Errorf("get %s = %v, %v; want %v", key, got, err, value)
		}
	}

	path := filepath.Join(home, "config.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Set(home, "roles.reviewer.model", "gpt-6.2-sol"); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, "roles.reviewer.effort", "xhigh"); err == nil || !strings.Contains(err.Error(), "roles.reviewer.effort") {
		t.Errorf("set the reviewer's effort above what its model supports: %v; want a refusal", err)
	}
	if err := Set(home, "roles.implementer.model", "gpt-6.2-sol"); err == nil || !strings.Contains(err.Error(), "codex model") {
		t.Errorf("set a codex model for the claude implementer: %v; want a refusal", err)
	}
	if err := Set(home, "roles.reviewer.model", ""); err != nil {
		t.Fatal(err)
	}
	wantFault(t, Set(home, "models.codex.house-model.family", "acme"), "$.models.codex[1].family")
	wantFault(t, Set(home, "models.codex.house-model.efforts", "high,huge"), "$.models.codex[1].efforts[1]")
	// An ID ending in a field's name would be read back as that field of
	// another model.
	wantFault(t, Set(home, "models.codex.custom.family.label", "Custom"), "$.models.codex[2].id")
	for key, value := range map[string]string{
		"models.gemini.x.label":    "X", // no such provider
		"models.codex":             "",  // no model named
		"models.codex.gpt-6.2-sol": "x", // no field named
		"models.codex..label":      "X", // a blank ID
	} {
		if err := Set(home, key, value); err == nil {
			t.Errorf("set %s %q: accepted", key, value)
		}
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("the refusals changed config.json (%v):\n%s\nwant\n%s", err, after, before)
	}

	for _, key := range []string{"models.codex.gpt-6.2-sol.efforts", "models.codex.house-model"} {
		if err := Set(home, key, ""); err != nil {
			t.Fatal(err)
		}
	}
	if settings, err = LoadSettings(home); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]Model{{ID: "gpt-6.2-sol", Label: "GPT 6.2 Sol", Family: "openai"}}, settings.Models["codex"]); diff != "" {
		t.Errorf("after the removals (-want +got):\n%s", diff)
	}
	if err := Set(home, "models.codex.gpt-6.2-sol", ""); err != nil {
		t.Fatal(err)
	}
	if raw, err := SettingsValue(home, "models"); err != nil || raw != nil {
		t.Errorf("after removing the last model, models = %s, %v; want it gone", raw, err)
	}
}

func TestImportBFProfile(t *testing.T) {
	t.Parallel()
	home, worktree := t.TempDir(), checkout(t)
	source := bfProfile(worktree, `, "remediation_budget": 4, "doc_triage_max_items": 5,
		"milestone_runner": {"merge_method": "squash", "quota_retries": 6}`)
	r, err := Import(home, source, []string{"deps"})
	if err != nil {
		t.Fatal(err)
	}
	var changes []string
	for _, c := range r.Changes {
		changes = append(changes, c.Action+" "+c.Key+" > "+c.To)
	}
	if diff := cmp.Diff([]string{
		"dropped agent_runner_profile > ",
		"folded remediation_budget > budgets.remediation",
		"folded milestone_runner.quota_retries > budgets.quota_retries",
	}, changes); diff != "" {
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
	if err := json.Unmarshal(bfProfile(worktree, `, "version": 1, "doc_triage_max_items": 5,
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
	if _, err := Import(home, bfProfile(worktree, ""), nil); !errors.Is(err, fs.ErrExist) {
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
	worktree := checkout(t)
	sub := filepath.Join(worktree, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, fields, path string }{
		{"unknown key", `, "colour": "red"`, "$.colour"},
		{"unknown nested key", `, "timeouts": {"agents_s": 1}`, "$.timeouts.agents_s"},
		{"profile already in format 1", `, "version": 1`, "$.version"},
		{"folded budget above its ceiling", `, "remediation_budget": 21`, "$.remediation_budget"},
		{"folded retries above their ceiling", `, "milestone_runner": {"quota_retries": 11}`, "$.milestone_runner.quota_retries"},
		{"wrongly typed doc triage items", `, "doc_triage_max_items": "5"`, "$.doc_triage_max_items"},
		{"id that leaves the folder", `, "id": "../sample"`, "$.id"},
		{"worktree that doesn't exist", `, "worktree": ` + strconv.Quote(filepath.Join(worktree, "gone")), "$.worktree"},
		{"worktree outside git", `, "worktree": ` + strconv.Quote(t.TempDir()), "$.worktree"},
		{"worktree below the checkout's root", `, "worktree": ` + strconv.Quote(sub), "$.worktree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			_, err := Import(home, bfProfile(worktree, tc.fields), nil)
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
	if _, err := Import(t.TempDir(), bfProfile(worktree, ""), []string{"deps", "lint"}); err == nil || !strings.Contains(err.Error(), `"lint"`) {
		t.Errorf("network for a check the profile lacks: %v; want an error naming it", err)
	}
}

// Another project's broken file never hides a checkout's profile. When nothing
// matches, the error names the broken file, which may be the one looked for.
func TestForWorktree(t *testing.T) {
	t.Parallel()
	home, worktree := t.TempDir(), checkout(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(worktree, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ForWorktree(home, worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("with no profiles: %v; want fs.ErrNotExist", err)
	}
	writeProfile(t, home, "a-syntax", "{bad")
	writeProfile(t, home, "b-type", "[]")
	if err := os.Symlink("gone", filepath.Join(projectsDir(home), "c-unreadable.json")); err != nil {
		t.Fatal(err)
	}
	_, err := ForWorktree(home, worktree)
	for _, file := range []string{"a-syntax.json", "b-type.json", "c-unreadable.json"} {
		if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), file) {
			t.Errorf("with only broken profiles: %v; want fs.ErrNotExist, naming %s", err, file)
		}
	}

	for id, worktree := range map[string]string{"other": checkout(t), "linked": link} {
		doc := strings.Replace(string(bfProfile(worktree, "")), `"sample"`, strconv.Quote(id), 1)
		if _, err := Import(home, []byte(doc), nil); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := ForWorktree(home, worktree); err != nil || p.ID != "linked" {
		t.Errorf("got %v, %v; want the profile that names the folder through a link", p, err)
	}
	// An import adds no second profile, but a person can still write one.
	writeProfile(t, home, "twin", `{"worktree": `+strconv.Quote(worktree)+`}`)
	if _, err := ForWorktree(home, worktree); err == nil || !strings.Contains(err.Error(), "linked, twin") {
		t.Errorf("two profiles of one worktree: %v; want an error naming both", err)
	}
}

// BFProfile finds the one earlier profile that names a checkout, also through
// a link, and none when no profile or two of them name it.
func TestBFProfile(t *testing.T) {
	t.Parallel()
	earlier, worktree := t.TempDir(), checkout(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(worktree, link); err != nil {
		t.Fatal(err)
	}
	if got := BFProfile(earlier, worktree); got != "" {
		t.Errorf("with no earlier folder: %q; want none", got)
	}
	writeProfile(t, earlier, "other", string(bfProfile(checkout(t), "")))
	writeProfile(t, earlier, "broken", "{bad")
	if got := BFProfile(earlier, worktree); got != "" {
		t.Errorf("with no earlier profile of the checkout: %q; want none", got)
	}
	writeProfile(t, earlier, "sample", string(bfProfile(link, "")))
	if got, want := BFProfile(earlier, worktree), filepath.Join(earlier, "projects", "sample.json"); got != want {
		t.Errorf("with one earlier profile of the checkout: %q; want %q", got, want)
	}
	writeProfile(t, earlier, "twin", string(bfProfile(worktree, "")))
	if got := BFProfile(earlier, worktree); got != "" {
		t.Errorf("with two earlier profiles of the checkout: %q; want none, as neither is the one", got)
	}
}

// Of several imports for one checkout, also at once, one is written. The others
// are refused until the file the refusal names is deleted.
func TestImportOneProfilePerCheckout(t *testing.T) {
	t.Parallel()
	home, worktree := t.TempDir(), checkout(t)
	add := func(id string) error {
		doc := strings.Replace(string(bfProfile(worktree, "")), `"sample"`, strconv.Quote(id), 1)
		_, err := Import(home, []byte(doc), nil)
		return err
	}
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = add("p" + strconv.Itoa(i)) })
	}
	wg.Wait()
	p, err := ForWorktree(home, worktree)
	if err != nil {
		t.Fatal(err)
	}
	for i, err := range errs {
		if id := "p" + strconv.Itoa(i); id == p.ID {
			if err != nil {
				t.Errorf("%s was written, but its import says %v", id, err)
			}
		} else if !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), p.Path) {
			t.Errorf("import of %s: %v; want fs.ErrExist, naming %s", id, err, p.Path)
		}
	}

	if err := os.Remove(p.Path); err != nil {
		t.Fatal(err)
	}
	if err := add("next"); err != nil {
		t.Errorf("after deleting the file the refusal named: %v", err)
	}
}

// On a volume that ignores case, a checkout is one folder however its path is
// capitalized: it can be imported and found, and it still has one profile.
func TestWorktreeInOtherCapitals(t *testing.T) {
	t.Parallel()
	worktree := checkout(t)
	other := strings.ToLower(worktree)
	if _, err := os.Stat(other); err != nil {
		t.Skipf("this volume tells capitals apart: %v", err)
	}
	for _, tc := range []struct{ name, stored, asked string }{
		{"profile in other capitals", other, worktree},
		{"lookup in other capitals", worktree, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			if _, err := Import(home, bfProfile(tc.stored, ""), nil); err != nil {
				t.Fatalf("import of %s: %v", tc.stored, err)
			}
			p, err := ForWorktree(home, tc.asked)
			if err != nil {
				t.Fatalf("lookup of %s: %v; want the profile that names %s", tc.asked, err, tc.stored)
			}
			second := bfProfile(tc.asked, `, "id": "second"`)
			if _, err := Import(home, second, nil); !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), p.Path) {
				t.Errorf("second import for the checkout: %v; want fs.ErrExist, naming %s", err, p.Path)
			}
			if err := os.Remove(p.Path); err != nil {
				t.Fatal(err)
			}
			if _, err := Import(home, second, nil); err != nil {
				t.Errorf("after deleting the file the refusal named: %v", err)
			}
		})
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

	for key, value := range map[string]string{"roles.reviewer": "codex", "budget.research": "1", "budgets.research": "many", "roles.reviewer.effort": "huge"} {
		if err := Set(home, key, value); err == nil {
			t.Errorf("set %s to %s: accepted", key, value)
		}
	}
}

// #272: SetProject sets or removes one role field or budget of a profile,
// checked as a setting is and against the settings it merges with; a refusal
// leaves the file byte for byte, and a write keeps every other key and the
// file's permissions. Explain then says what the next run pins and where
// each value comes from, as Resolve pins it.
func TestSetProject(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, kv := range [][2]string{
		{"models.codex.gpt-x.efforts", "medium,high"},
		{"roles.reviewer.model", "gpt-x"},
		{"roles.reviewer.effort", "medium"},
		{"budgets.research", "4"},
	} {
		if err := Set(home, kv[0], kv[1]); err != nil {
			t.Fatalf("set %s %s: %v", kv[0], kv[1], err)
		}
	}
	const doc = `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
		"checks": [{"id": "test", "command": "make test && echo <ok>", "required": true, "timeout_s": 60, "not_applicable_reason": null}],
		"roles": {"drafter": {"cli": "codex", "model": null}}, "doc_triage_max_items": 20}`
	writeProfile(t, home, "sample", doc)
	path := filepath.Join(projectsDir(home), "sample.json")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	// nextRun is what the project's next run pins, as run resolves it, and
	// Explain's account of it.
	nextRun := func() (Pins, map[string]string) {
		t.Helper()
		p, err := Load(home, "sample")
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := Resolve(Layer{}, p.Layer, settings)
		if err != nil {
			t.Fatal(err)
		}
		explained, sources, err := Explain(p.Layer, settings)
		if err != nil || !cmp.Equal(explained, resolved) {
			t.Errorf("Explain gives %v (-Resolve +Explain):\n%s", err, cmp.Diff(resolved, explained))
		}
		return NewPins(resolved, p.Doc), sources
	}

	for _, c := range []struct{ key, value, why string }{
		{"roles.reviewer.cli", "claude", "gpt-x is a codex model"},
		{"roles.reviewer.effort", "xhigh", "supports medium, high, not xhigh"},
		{"roles.reviewer.effort", "huge", `"huge" is not an effort`},
		{"roles.nobody.cli", "claude", "unknown setting"},
		{"roles.reviewer.colour", "red", "unknown setting"},
		{"budgets.research", "6", "$.budgets.research"},
		{"budgets.research", "many", "takes a whole number"},
		{"models.codex.gpt-y.label", "Y", "model lists are not changed here"},
	} {
		err := SetProject(home, p, c.key, c.value)
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("set %s to %s: %v; want a refusal that says %q", c.key, c.value, err, c.why)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != doc {
			t.Errorf("after the refused %s = %s, the profile is %q (%v); want it unchanged", c.key, c.value, data, err)
		}
	}

	for _, kv := range [][2]string{{"roles.reviewer.effort", "high"}, {"budgets.research", "5"}, {"roles.drafter.cli", ""}} {
		if err := SetProject(home, p, kv[0], kv[1]); err != nil {
			t.Fatalf("set %s to %q: %v", kv[0], kv[1], err)
		}
	}
	if p.Roles["reviewer"].Effort != "high" || p.Budgets["research"] != 5 {
		t.Errorf("SetProject left p at %+v; want it read again", p.Layer)
	}
	pins, sources := nextRun()
	if pin := pins.Roles["reviewer"]; pin.Provider != "codex" || pin.Model != "gpt-x" || pin.Effort != "high" || pins.Budgets["research"] != 5 {
		t.Errorf("the next run pins reviewer %+v and research %d; want codex, gpt-x from the settings, high and 5 from the project", pin, pins.Budgets["research"])
	}
	for key, want := range map[string]string{"roles.reviewer.effort": FromProject, "budgets.research": FromProject, "roles.reviewer.model": FromSettings,
		"roles.reviewer.cli": FromDefault, "roles.drafter.cli": FromDefault, "budgets.remediation": FromDefault} {
		if sources[key] != want {
			t.Errorf("%s comes from %q; want %q", key, sources[key], want)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("the profile's permissions are %v; want 0640, as they were", info.Mode().Perm())
	}
	var before, after map[string]any
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal([]byte(doc), &before) != nil || json.Unmarshal(data, &after) != nil {
		t.Fatalf("the profile is not JSON: %s", data)
	}
	before["roles"] = map[string]any{"drafter": map[string]any{"model": nil}, "reviewer": map[string]any{"effort": "high"}}
	before["budgets"] = map[string]any{"research": 5.0}
	if diff := cmp.Diff(before, after); diff != "" {
		t.Errorf("the profile after the writes (-want +got):\n%s", diff)
	}

	// Removing the project's values gives the settings', or the default,
	// back to the next run.
	for _, key := range []string{"roles.reviewer.effort", "budgets.research", "roles.drafter.model"} {
		if err := SetProject(home, p, key, ""); err != nil {
			t.Fatalf("remove %s: %v", key, err)
		}
	}
	pins, sources = nextRun()
	if pins.Roles["reviewer"].Effort != "medium" || pins.Budgets["research"] != 4 || sources["roles.reviewer.effort"] != FromSettings || sources["budgets.research"] != FromSettings {
		t.Errorf("after the removals the next run pins effort %q and research %d, from %s and %s; want medium and 4 from the settings",
			pins.Roles["reviewer"].Effort, pins.Budgets["research"], sources["roles.reviewer.effort"], sources["budgets.research"])
	}
	if p.Doc == nil || strings.Contains(string(p.Doc), `"roles"`) || strings.Contains(string(p.Doc), `"budgets"`) {
		t.Errorf("the profile still holds roles or budgets with nothing set: %s", p.Doc)
	}
	// Removing what isn't there changes no byte.
	held := slices.Clone(p.Doc)
	if err := SetProject(home, p, "roles.reviewer.cli", ""); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(held) {
		t.Errorf("removing a value the profile doesn't set rewrote it: %q (%v); want %q", data, err, held)
	}
}

// J1.6 (#325): ci.mode is hosted by default; the settings set it for every
// project, and a project overrides it either way, or inherits it again with
// an empty value. A run pins local, and a run whose pins name no mode, as a
// run started before the setting existed, stays hosted. A mode that isn't
// one is refused, and changes nothing.
func TestCIMode(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const doc = `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
		"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}]}`
	writeProfile(t, home, "sample", doc)
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	// next is the mode the project's next run pins and where it comes from.
	next := func() (pinned, source string) {
		t.Helper()
		settings, err := LoadSettings(home)
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := Resolve(Layer{}, p.Layer, settings)
		if err != nil {
			t.Fatal(err)
		}
		_, sources, err := Explain(p.Layer, settings)
		if err != nil {
			t.Fatal(err)
		}
		return NewPins(resolved, p.Doc).CIMode(), sources[CIModeKey]
	}
	steps := []struct {
		what    string
		set     func() error
		want    string
		wantSrc string
	}{
		{"nothing set", func() error { return nil }, CIHosted, FromDefault},
		{"the settings choose local", func() error { return Set(home, CIModeKey, CILocal) }, CILocal, FromSettings},
		{"the project chooses hosted", func() error { return SetProject(home, p, CIModeKey, CIHosted) }, CIHosted, FromProject},
		{"the settings go back to hosted", func() error { return Set(home, CIModeKey, CIHosted) }, CIHosted, FromProject},
		{"the project chooses local", func() error { return SetProject(home, p, CIModeKey, CILocal) }, CILocal, FromProject},
		{"the project inherits again", func() error { return SetProject(home, p, CIModeKey, "") }, CIHosted, FromSettings},
		{"the settings are removed", func() error { return Set(home, CIModeKey, "") }, CIHosted, FromDefault},
	}
	for _, s := range steps {
		if err := s.set(); err != nil {
			t.Fatalf("%s: %v", s.what, err)
		}
		if got, src := next(); got != s.want || src != s.wantSrc {
			t.Errorf("%s: the next run pins %s, from %s; want %s, from %s", s.what, got, src, s.want, s.wantSrc)
		}
	}
	if data, err := os.ReadFile(p.Path); err != nil || strings.Contains(string(data), `"ci"`) {
		t.Errorf("the profile holds ci with nothing set: %s (%v)", data, err)
	}

	for _, set := range []func() error{
		func() error { return Set(home, CIModeKey, "self-hosted") },
		func() error { return SetProject(home, p, CIModeKey, "self-hosted") },
		func() error { return SetProject(home, p, "ci.where", "local") },
	} {
		if err := set(); err == nil || !strings.Contains(err.Error(), "ci.mode") {
			t.Errorf("an unknown mode or key: %v; want a refusal that names ci.mode", err)
		}
	}
	if data, err := os.ReadFile(p.Path); err != nil || strings.Contains(string(data), "self-hosted") {
		t.Errorf("a refused mode was written: %s (%v)", data, err)
	}
	for _, bad := range []string{`{"ci": {"mode": "self-hosted"}}`, `{"ci": {"where": "local"}}`} {
		if _, err := parseSettings("config.json", []byte(bad)); err == nil {
			t.Errorf("settings %s: accepted", bad)
		}
	}

	// A run keeps what it pinned: local stays local whatever the settings
	// say later, and pins with no mode stay hosted.
	dir := t.TempDir()
	if err := WritePins(dir, NewPins(Layer{CI: CI{Mode: CILocal}}, nil)); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, CIModeKey, CIHosted); err != nil {
		t.Fatal(err)
	}
	if pins, err := ReadPins(dir); err != nil || pins.Effective().CIMode() != CILocal {
		t.Errorf("a resumed local run reads %q (%v); want local", pins.CI, err)
	}
	if hosted := NewPins(Defaults(), nil); hosted.CI != "" || hosted.CIMode() != CIHosted {
		t.Errorf("a hosted run pins %q, mode %s; want no ci key, and hosted", hosted.CI, hosted.CIMode())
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

// ImportFor takes a profile in either format for another checkout: its
// worktree is replaced, and one in format 1 is kept as it is otherwise, its
// checks' network included. CheckFor gives the same ID, or fault, without a
// checkout and without writing.
func TestImportForTakesEitherFormat(t *testing.T) {
	t.Parallel()
	const format1 = `{"version": 1, "id": "sample", "worktree": "/nowhere", "lifecycle": "active", "context": {"docs": []},
		"github": {"repo": "owner/repo", "base_branch": "main"}, "budgets": {"remediation": 4},
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60},
			{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "network": true}]}`
	for name, tc := range map[string]struct {
		data    []byte
		changes int
		network []bool
	}{
		"ProdCaptain's":      {[]byte(format1), 0, []bool{true, true}},
		"the earlier format": {bfProfile("/nowhere", `, "remediation_budget": 4`), 2, []bool{true, false}},
	} {
		home, worktree := t.TempDir(), checkout(t)
		if id, err := CheckFor(tc.data, "/not/yet", []string{"deps"}); err != nil || id != "sample" {
			t.Errorf("%s: CheckFor = %q, %v; want sample", name, id, err)
		}
		r, err := ImportFor(home, tc.data, worktree, []string{"deps"})
		if err != nil || len(r.Changes) != tc.changes {
			t.Errorf("%s: ImportFor = %+v, %v; want %d changes", name, r, err, tc.changes)
			continue
		}
		p, err := Load(home, "sample")
		if err != nil || p.Worktree != worktree {
			t.Errorf("%s: imported %+v, %v; want the worktree %s", name, p, err, worktree)
			continue
		}
		var doc struct {
			Budgets map[string]int `json:"budgets"`
			Checks  []struct {
				Network bool `json:"network"`
			} `json:"checks"`
		}
		if err := json.Unmarshal(p.Doc, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Budgets["remediation"] != 4 || len(doc.Checks) != 2 || doc.Checks[0].Network != tc.network[0] || doc.Checks[1].Network != tc.network[1] {
			t.Errorf("%s: imported %+v; want the budget 4 and network %v", name, doc, tc.network)
		}
	}
	for name, tc := range map[string]struct{ data, path string }{
		"another version": {strings.Replace(format1, `"version": 1`, `"version": 2`, 1), "$.version"},
		"network, not a boolean, on a check the caller names": {strings.Replace(format1, `"timeout_s": 60}`, `"timeout_s": 60, "network": "yes"}`, 1), "$.checks[0].network"},
		"unknown key": {strings.Replace(format1, `"lifecycle"`, `"colour": "red", "lifecycle"`, 1), "$.colour"},
		// The worktree is replaced, but only once the profile is valid as written.
		"a worktree that is no path":                          {strings.Replace(format1, `"/nowhere"`, `42`, 1), "$.worktree"},
		"no worktree":                                         {strings.Replace(format1, `"worktree": "/nowhere", `, ``, 1), "$.worktree"},
		"the earlier format, with no worktree":                {strings.Replace(string(bfProfile("/nowhere", "")), `"worktree": "/nowhere",`, ``, 1), "$.worktree"},
		"the earlier format, with a worktree that is no path": {strings.Replace(string(bfProfile("/nowhere", "")), `"/nowhere"`, `42`, 1), "$.worktree"},
	} {
		home := t.TempDir()
		_, err := CheckFor([]byte(tc.data), "/not/yet", []string{"deps"})
		wantFault(t, err, tc.path)
		_, err = ImportFor(home, []byte(tc.data), checkout(t), []string{"deps"})
		wantFault(t, err, tc.path)
		if files, _ := filepath.Glob(filepath.Join(home, "*", "*")); len(files) > 0 {
			t.Errorf("%s: the refused import wrote %v", name, files)
		}
	}
}

// #65: SetProject changes the owner, number and Status of github.project,
// refuses a number that is not a Project's, keeps every other key and the
// file's permissions, and removes the Project with its last field.
func TestSetProjectGitHubProject(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "sample", `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
		"github": {"repo": "o/r", "base_branch": "main", "project": {"owner": "o", "number": 3}},
		"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}]}`)
	path := filepath.Join(projectsDir(home), "sample.json")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"github.project.owner", "other"}, {"github.project.number", "7"}, {"github.project.status", "Todo"}} {
		if err := SetProject(home, p, kv[0], kv[1]); err != nil {
			t.Fatalf("set %s %s: %v", kv[0], kv[1], err)
		}
	}
	if owner, n, status, ok := p.GitHubProject(); !ok || owner != "other" || n != 7 || status != "Todo" {
		t.Errorf("project = %q %d %q (%v); want other 7 Todo", owner, n, status, ok)
	}
	for _, kv := range [][2]string{{"github.project.number", "0"}, {"github.project.number", "x"}, {"github.project.number", "07"}, {"github.project.number", "99999999999999999999999"}, {"github.project", "other/99999999999999999999999"}, {"github.project", "other"}, {"github.project", "/7"}, {"github.project.owner", "a/b"}, {"github.project.url", "x"}, {"github.project.", ""}, {"github.project.", "x"}} {
		if err := SetProject(home, p, kv[0], kv[1]); err == nil {
			t.Errorf("set %s %q: want a refusal", kv[0], kv[1])
		}
	}
	if owner, n, _, _ := p.GitHubProject(); owner != "other" || n != 7 {
		t.Errorf("a refusal changed the project to %q %d", owner, n)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("profile mode %v (%v); want 0640 kept", info, err)
	}
	if !strings.Contains(string(p.Doc), `"repo": "o/r"`) && !strings.Contains(string(p.Doc), `"repo":"o/r"`) {
		t.Errorf("profile %s lost github.repo", p.Doc)
	}
	// A Status option's name may hold a slash; the owner's may not.
	if err := SetProject(home, p, "github.project.status", "Ready / Review"); err != nil {
		t.Fatalf("a Status with a slash: %v", err)
	}
	if _, _, status, _ := p.GitHubProject(); status != "Ready / Review" {
		t.Errorf("status = %q; want Ready / Review", status)
	}
	// Any non-blank name the schema accepts, with space or a line break in it.
	for _, st := range []string{"Ready ", "Ready\nReview"} {
		if err := SetProject(home, p, "github.project.status", st); err != nil {
			t.Errorf("Status %q: %v; want it accepted, as the schema accepts it", st, err)
		}
	}
	if err := SetProject(home, p, "github.project.status", "   "); err == nil {
		t.Errorf("a blank Status was accepted")
	}
	if err := SetProject(home, p, "github.project.status", ""); err != nil {
		t.Fatal(err)
	}
	if owner, n, status, _ := p.GitHubProject(); owner != "other" || n != 7 || status != "" {
		t.Errorf("project = %q %d %q after removing its status; want other 7", owner, n, status)
	}
	// From a profile with no Project, the whole key sets it at once.
	if err := SetProject(home, p, "github.project", ""); err != nil {
		t.Fatal(err)
	}
	if err := SetProject(home, p, "github.project", "my-org/12"); err != nil {
		t.Fatal(err)
	}
	if owner, n, _, ok := p.GitHubProject(); !ok || owner != "my-org" || n != 12 {
		t.Errorf("project = %q %d (%v); want my-org 12", owner, n, ok)
	}
	if err := SetProject(home, p, "github.project.owner", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := p.GitHubProject(); ok {
		t.Errorf("project still set after removing its owner: %s", p.Doc)
	}
}

// #93: a model's provider is told from its ID when its family is clearly
// one provider's, and not otherwise.
func TestModelProvider(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]string{
		"claude-opus-5-5": "claude", "Claude-Sonnet-5-5": "claude", "opus": "claude", "sonnet[1m]": "claude", "haiku": "claude", "fable": "claude", "opusplan": "claude",
		"gpt-5.6-terra": "codex", "GPT-6.2-sol": "codex", "codex-auto-review": "codex", "o3": "codex", "o4-mini": "codex",
		"": "", "my-model": "", "gemini-3-pro": "", "ollama/llama3": "", "o": "", "omni": "",
	} {
		if got := ModelProvider(id); got != want {
			t.Errorf("ModelProvider(%q) = %q; want %q", id, got, want)
		}
	}
}

// #93: a role whose model clearly belongs to another provider is refused,
// also when no model list names it: a Claude role given a GPT model merged
// from two layers, when the run is resolved, and by config set and profile
// set for the project they affect, with nothing written. A model whose
// provider can't be told is taken. Setting the role a model of its own
// provider, or none, clears the refusal.
func TestRoleModelOfAnotherProvider(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const doc = `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
		"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}],
		"roles": {"reviewer": {"cli": "claude"}}, "doc_triage_max_items": 20}`
	writeProfile(t, home, "sample", doc)
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	settings := Layer{Roles: map[string]Role{"reviewer": {Model: "gpt-5.6-terra"}}}
	var me *ModelError
	if _, err := Resolve(Layer{}, p.Layer, settings); !errors.As(err, &me) || *me != (ModelError{Role: "reviewer", Model: "gpt-5.6-terra", Of: "codex", Runs: "claude"}) ||
		err.Error() != "roles.reviewer.model: gpt-5.6-terra is a codex model, and the role runs claude" {
		t.Errorf("a Claude reviewer with gpt-5.6-terra from the settings resolves, %v; want the ModelError that names the role, model and providers", err)
	}
	if _, _, err := Explain(p.Layer, settings); !errors.As(err, &me) {
		t.Errorf("Explain gives %v; want the same refusal", err)
	}
	if _, err := Resolve(Layer{}, p.Layer, Layer{Roles: map[string]Role{"reviewer": {Model: "my-model"}}}); err != nil {
		t.Errorf("a model whose provider can't be told is refused: %v", err)
	}
	if _, err := Resolve(Layer{}, p.Layer, Layer{Models: map[string][]Model{"claude": {{ID: "gpt-proxy"}}}, Roles: map[string]Role{"reviewer": {Model: "gpt-proxy"}}}); err != nil {
		t.Errorf("a model listed for the role's provider is refused: %v", err)
	}

	// config set refuses it for the project whose reviewer runs Claude, and
	// writes nothing.
	if err := Set(home, "roles.reviewer.model", "gpt-5.6-terra"); err == nil || !strings.Contains(err.Error(), "project sample: roles.reviewer.model: gpt-5.6-terra is a codex model, and the role runs claude") {
		t.Errorf("config set of a GPT model for the reviewer: %v; want a refusal naming project sample", err)
	}
	if _, err := os.Stat(settingsPath(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused config set wrote the settings: %v", err)
	}
	if err := SetProject(home, p, "roles.reviewer.model", "o3"); err == nil || !strings.Contains(err.Error(), "o3 is a codex model, and the role runs claude") {
		t.Errorf("profile set of o3 for a Claude reviewer: %v; want a refusal", err)
	}
	if data, err := os.ReadFile(p.Path); err != nil || string(data) != doc {
		t.Errorf("after the refused profile set, the profile is %q (%v); want it unchanged", data, err)
	}

	// The fixes: a Claude model, or an empty value for Claude's default.
	for _, model := range []string{"claude-opus-5-5", ""} {
		if err := SetProject(home, p, "roles.reviewer.model", model); err != nil {
			t.Errorf("profile set roles.reviewer.model %q: %v", model, err)
		}
	}
	if err := SetProject(home, p, "roles.reviewer.cli", "codex"); err != nil {
		t.Errorf("profile set roles.reviewer.cli codex: %v", err)
	}
	if err := Set(home, "roles.reviewer.model", "gpt-6.2-sol"); err != nil {
		t.Errorf("config set of a GPT model once the project's reviewer runs Codex: %v", err)
	}
	// profile set refuses the CLI that would run the settings' GPT model.
	before, err := os.ReadFile(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetProject(home, p, "roles.reviewer.cli", "claude"); err == nil || !strings.Contains(err.Error(), "gpt-6.2-sol is a codex model, and the role runs claude") {
		t.Errorf("profile set of Claude for a reviewer the settings give gpt-6.2-sol: %v; want a refusal", err)
	}
	if data, err := os.ReadFile(p.Path); err != nil || string(data) != string(before) {
		t.Errorf("after the refused profile set, the profile is %q (%v); want it unchanged", data, err)
	}
}

// R1-6: a model list's change that gives a project's role a model of another
// provider is refused, naming the project, and writes nothing.
func TestModelListEditRefusedForAProject(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "sample", `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
		"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}],
		"roles": {"implementer": {"model": "house-model"}}, "doc_triage_max_items": 20}`)
	if err := Set(home, "models.codex.house-model.label", "House"); err == nil ||
		!strings.Contains(err.Error(), "project sample: roles.implementer.model: house-model is a codex model, and the role runs claude") {
		t.Errorf("listing the Claude implementer's house-model for codex: %v; want a refusal naming project sample", err)
	}
	if _, err := os.Stat(settingsPath(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused config set wrote the settings: %v", err)
	}
	// Listed for the role's own provider, it is taken.
	if err := Set(home, "models.claude.house-model.label", "House"); err != nil {
		t.Errorf("listing house-model for claude: %v", err)
	}
}

// R1-7: with two roles of a layer on another provider's model, each fix
// doctor and run print is taken on its own, while the other still waits; a
// write that gives a role such a model is still refused.
func TestModelFixesTakenOneAtATime(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const doc = `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
		"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}],
		"roles": {"implementer": {"model": "gpt-6.2-sol"}, "verifier": {"model": "o3"}}, "doc_triage_max_items": 20}`
	writeProfile(t, home, "sample", doc)
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetProject(home, p, "roles.designer.model", "o4-mini"); err == nil || !strings.Contains(err.Error(), "roles.designer.model: o4-mini is a codex model") {
		t.Errorf("profile set of o4-mini for the designer: %v; want it refused", err)
	}
	for _, role := range []string{"implementer", "verifier"} {
		if err := SetProject(home, p, "roles."+role+".model", "claude-opus-5-5"); err != nil {
			t.Fatalf("profile set roles.%s.model claude-opus-5-5, the fix doctor prints: %v", role, err)
		}
	}
	if _, err := Resolve(Layer{}, p.Layer, Layer{}); err != nil {
		t.Errorf("after both fixes: %v; want the project to resolve", err)
	}

	// The same in the settings.
	writeSettings := func(text string) {
		t.Helper()
		if err := os.WriteFile(settingsPath(home), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(`{"roles": {"implementer": {"model": "gpt-6.2-sol"}, "designer": {"model": "o3"}}}`)
	if err := Set(home, "roles.verifier.model", "o4-mini"); err == nil {
		t.Error("config set of o4-mini for the verifier is taken; want it refused")
	}
	for _, role := range []string{"implementer", "designer"} {
		if err := Set(home, "roles."+role+".model", ""); err != nil {
			t.Fatalf("config set roles.%s.model \"\", the fix doctor prints: %v", role, err)
		}
	}
}
