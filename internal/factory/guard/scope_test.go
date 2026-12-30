package guard

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The globs keep the meaning earlier profiles gave them: ** crosses folders, * and ? stay in
// one, a glob without a slash matches a name at any depth, and a trailing
// slash matches everything under the folder.
func TestGlobs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"**", "a/b/c.go", true},
		{"*.go", "main.go", true},
		{"*.go", "cmd/x/main.go", true},
		{"cmd/*.go", "cmd/main.go", true},
		{"cmd/*.go", "cmd/x/main.go", false},
		{"cmd/**", "cmd/x/main.go", true},
		{"docs/**/x.md", "docs/x.md", true},
		{"docs/**/x.md", "docs/a/b/x.md", true},
		{"docs/", "docs/a/b.md", true},
		{"docs/", "docs", false},
		{"docs/", "other/docs/a.md", true},
		{"a?.txt", "ab.txt", true},
		{"a?.txt", "a/.txt", false},
		{"a.txt", "aXtxt", false},
		{"(x)+.md", "(x)+.md", true},
	} {
		if got := Matches(c.path, []string{c.glob}); got != c.want {
			t.Errorf("Matches(%q, %q) = %v; want %v", c.path, c.glob, got, c.want)
		}
	}
	// The default denials apply whatever the profile says.
	for _, path := range []string{".env", "web/.env.local", "certs/tls.pem", "id.key", ".prodcaptain/runs/r/x", ".factory/x"} {
		if InScope(path, nil, nil) {
			t.Errorf("InScope(%q) with no profile scope; want denied by default", path)
		}
	}
	if !InScope("src/a.go", nil, nil) || InScope("src/a.go", []string{"docs/"}, nil) || InScope("src/a.go", nil, []string{"src/"}) {
		t.Error("InScope: want every path allowed by default, and allowed_paths and deny_paths to apply")
	}
}

// guard.scope fails on each changed path out of the profile's scope, both
// sides of a rename included, and passes when every change is in scope.
func TestScope(t *testing.T) {
	t.Parallel()
	dir := repo(t, "files")
	commit(t, dir, "old.go")
	home := t.TempDir()
	w, _ := json.Marshal(dir)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`,
  "allowed_paths": ["*.go", "docs/"], "deny_paths": ["secret.go"], "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}}`)
	runDir := filepath.Join(home, "runs", "demo", "run-1")
	rec, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "develop-issue", Project: "demo", Worktree: dir})
	writeFile(t, filepath.Join(runDir, runs.RunFile), string(rec))
	getenv := func(k string) string { return map[string]string{"PRODCAPTAIN_HOME": home}[k] }
	check := func() steps.Result {
		t.Helper()
		res, err := scope(getenv)(context.Background(), steps.Input{StepID: "scope", With: map[string]string{"step": "implement"}, ProjectRoot: dir, WorkingDir: dir, RunDir: runDir})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	writeFile(t, filepath.Join(dir, "a.go"), "package a\n")
	writeFile(t, filepath.Join(dir, "docs", "guide.md"), "guide\n")
	if res := check(); res.Outcome.Status != steps.StatusOK || res.Captures["changed"] != "2" {
		t.Fatalf("changes in scope: %+v; want ok with 2 changed", res)
	}

	writeFile(t, filepath.Join(dir, "secret.go"), "package a\n")
	writeFile(t, filepath.Join(dir, ".env.local"), "X=1\n")
	run(t, dir, "mv", "old.go", "README")
	res := check()
	want := []string{"README", ".env.local", "secret.go"} // in git status order
	if res.Outcome.Status != steps.StatusFailed || !reflect.DeepEqual(res.Output.(ScopeOutput).OutOfScope, want) {
		t.Fatalf("changes out of scope: %+v; want failed, naming %v", res, want)
	}
	for _, s := range append(want, "implement", "prodcaptain resume run-1") {
		if !strings.Contains(res.Outcome.Reason+res.Outcome.Next, s) {
			t.Errorf("outcome %+v does not name %q", res.Outcome, s)
		}
	}
	// The rename's source is in scope, and counted as changed.
	if out := res.Output.(ScopeOutput); !strings.Contains(strings.Join(out.Changed, ","), "old.go") {
		t.Errorf("changed %v; want both sides of the rename", out.Changed)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
