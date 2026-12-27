package app

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/acceptance"
)

// A test binary is a source build: acceptance refuses it, in the envelope,
// naming the release build it needs, before it reads a spec or writes
// anything. A missing subcommand, an unknown flag, a flag without its value
// and verify --wait are usage errors.
func TestAcceptanceCommand(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	vars := map[string]string{"PATH": "/usr/bin:/bin", "HOME": home}
	for _, sub := range []string{"run", "verify"} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "acceptance", sub, "--spec", "/nowhere/spec.json", "--json")
		d := decode(t, stdout)
		if code != 1 || d.Error == nil || d.Error.Kind != KindAcceptanceRefused || !strings.Contains(d.Error.Message, "tools/release build") {
			t.Errorf("acceptance %s on a source build: exit %d, %s; want %s naming the release build", sub, code, stdout, KindAcceptanceRefused)
		}
	}
	for _, args := range [][]string{
		{"acceptance"},
		{"acceptance", "check"},
		{"acceptance", "run", "--force"},
		{"acceptance", "run", "--spec"},
		{"acceptance", "verify", "--wait"},
	} {
		if code, _, stderr := invoke(t, "darwin", "arm64", vars, "", args...); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
			t.Errorf("%v: exit %d, %q; want %s", args, code, stderr, KindInvalidInput)
		}
	}
}

// A target's profile acceptance can't import is refused as the spec is, with
// its next action, in the text output too, never as an internal error (#242).
func TestAcceptanceRunRefusesInvalidProfile(t *testing.T) {
	t.Parallel()
	const valid = `{"version": 1, "id": "sample", "worktree": "/elsewhere", "lifecycle": "active", "context": {"docs": []},
		"github": {"repo": "o/r", "base_branch": "main"}}`
	for name, tc := range map[string]struct{ profile, path string }{
		"another version": {`{"version": 9}`, "$.version"},
		// Acceptance replaces the worktree with the fresh clone, but only of a
		// profile that is valid as written.
		"a worktree that is no path": {strings.Replace(valid, `"/elsewhere"`, `42`, 1), "$.worktree"},
		"no worktree":                {strings.Replace(valid, `"worktree": "/elsewhere", `, ``, 1), "$.worktree"},
	} {
		file := filepath.Join(t.TempDir(), "p.json")
		if err := os.WriteFile(file, []byte(tc.profile), 0o600); err != nil {
			t.Fatal(err)
		}
		spec := &acceptance.Spec{Targets: []acceptance.Target{{Repo: "o/r", Profile: file, Runs: []acceptance.Run{{Journeys: acceptance.Journeys, Workflow: "w"}}}}}
		var stderr bytes.Buffer
		a := &app{out: io.Discard, errOut: &stderr, env: env{getenv: func(string) string { return "" }}}
		folder := t.TempDir()
		_, err := a.acceptanceRun(folder, acceptance.Binary{}, spec, "", false)
		var e *Error
		if !errors.As(err, &e) || e.Kind != KindAcceptanceRefused || !strings.Contains(e.Message, tc.path) || !strings.Contains(e.Next, "correct "+file) {
			t.Errorf("%s: got %+v; want %s naming %s, with the file to correct as its next action", name, err, KindAcceptanceRefused, tc.path)
		}
		if code := a.finish(nil, err); code != 1 || !strings.Contains(stderr.String(), "("+KindAcceptanceRefused+")\n  next: correct "+file) {
			t.Errorf("%s: printed %q, exit %d; want the refusal, then its next action", name, stderr.String(), code)
		}
		if entries, err := os.ReadDir(folder); err != nil || len(entries) != 1 || entries[0].Name() != "home" {
			t.Errorf("%s: the refused run left %v, %v in its folder; want its home alone, nothing cloned", name, entries, err)
		}
	}
}
