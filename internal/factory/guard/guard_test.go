package guard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/steps"
)

// repo is a new git repository with one commit on main, in its own folder.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	commit(t, dir, "first")
	return dir
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
}

func commit(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", name)
	run(t, dir, "commit", "-q", "-m", name)
}

func guard(t *testing.T, dir, runDir, phase string) steps.Result {
	t.Helper()
	res, err := noGitMoves(context.Background(), steps.Input{
		StepID: "guard", With: map[string]string{"phase": phase}, ProjectRoot: dir, WorkingDir: dir, RunDir: runDir,
	})
	if err != nil {
		t.Fatalf("guard.no_git_moves %s: %v", phase, err)
	}
	return res
}

// TestGuardNoGitMoves: an edit step that moves HEAD or changes the branch
// fails the guard after it (P6); uncommitted edits pass.
func TestGuardNoGitMoves(t *testing.T) {
	for _, tc := range []struct {
		name  string
		agent func(t *testing.T, dir string)
		moved string // in the reason; "" passes
	}{
		{"uncommitted edits", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "first"), []byte("edited"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "new"), []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			run(t, dir, "add", "new")
		}, ""},
		{"a commit", func(t *testing.T, dir string) { commit(t, dir, "agent") }, "HEAD moved"},
		{"a new branch", func(t *testing.T, dir string) { run(t, dir, "switch", "-q", "-c", "agent") }, "the branch changed from refs/heads/main to refs/heads/agent"},
		{"a detached HEAD", func(t *testing.T, dir string) { run(t, dir, "switch", "-q", "--detach") }, "a detached HEAD"},
		{"a reset", func(t *testing.T, dir string) {
			commit(t, dir, "second")
			run(t, dir, "reset", "-q", "--hard", "HEAD~1")
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, runDir := repo(t), t.TempDir()
			if tc.name == "a reset" {
				// HEAD back where it was: no move, even though commits came and went.
				before := guard(t, dir, runDir, "before")
				tc.agent(t, dir)
				if after := guard(t, dir, runDir, "after"); after.Outcome.Status != steps.StatusOK || after.Captures["head"] != before.Captures["head"] {
					t.Fatalf("after = %+v, want ok at %s", after.Outcome, before.Captures["head"])
				}
				return
			}
			before := guard(t, dir, runDir, "before")
			if before.Outcome.Status != steps.StatusOK || before.Captures["branch"] != "refs/heads/main" || len(before.Captures["head"]) < 40 {
				t.Fatalf("before = %+v %v, want ok on main", before.Outcome, before.Captures)
			}
			tc.agent(t, dir)
			after := guard(t, dir, runDir, "after")
			if tc.moved == "" {
				if after.Outcome.Status != steps.StatusOK {
					t.Fatalf("after = %+v, want ok", after.Outcome)
				}
				return
			}
			if after.Outcome.Status != steps.StatusFailed || !strings.Contains(after.Outcome.Reason, tc.moved) || after.Outcome.Next == "" {
				t.Fatalf("after = %+v, want failed with %q and a next action", after.Outcome, tc.moved)
			}
		})
	}
}

func TestGuardNoGitMovesRefusesBadInput(t *testing.T) {
	dir := repo(t)
	for name, in := range map[string]steps.Input{
		"no phase":             {ProjectRoot: dir, RunDir: t.TempDir()},
		"unknown phase":        {With: map[string]string{"phase": "during"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"after with no record": {With: map[string]string{"phase": "after"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"key with a slash":     {With: map[string]string{"phase": "before", "key": "../x"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"no run folder":        {With: map[string]string{"phase": "before"}, ProjectRoot: dir},
		"not a repository":     {With: map[string]string{"phase": "before"}, ProjectRoot: t.TempDir(), RunDir: t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			if res, err := noGitMoves(context.Background(), in); err == nil {
				t.Fatalf("guard.no_git_moves decided %+v", res.Outcome)
			}
		})
	}
}

func TestGuardNoGitMovesOnAnEmptyRepository(t *testing.T) {
	dir, runDir := t.TempDir(), t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	if res := guard(t, dir, runDir, "before"); res.Captures["head"] != "" {
		t.Fatalf("head = %q, want none", res.Captures["head"])
	}
	commit(t, dir, "agent")
	if res := guard(t, dir, runDir, "after"); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "from no commit") {
		t.Fatalf("after = %+v, want failed from no commit", res.Outcome)
	}
}
