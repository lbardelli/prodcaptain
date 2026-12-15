package profile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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
		})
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
