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

// repo is a new git repository with one commit on main, in its own folder,
// storing its refs in format: files or reftable.
func repo(t *testing.T, format string) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main", "--ref-format="+format)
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

// write changes a tracked file and adds an untracked one.
func write(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"first", "new"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("edited"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestGuardNoGitMoves: an edit step that moves HEAD or changes the branch
// fails the guard after it (P6), also when HEAD ends where it started, however
// the repository stores its refs; unstaged edits pass. Following the next
// action, the worktree put back and a new run, passes the guard.
func TestGuardNoGitMoves(t *testing.T) {
	for _, format := range []string{"files", "reftable"} {
		t.Run(format, func(t *testing.T) { testGuardNoGitMoves(t, format) })
	}
}

func testGuardNoGitMoves(t *testing.T, format string) {
	for _, tc := range []struct {
		name  string
		agent func(t *testing.T, dir string)
		moved string // in the reason; "" passes
	}{
		{"unstaged edits", write, ""},
		{"a commit", func(t *testing.T, dir string) { commit(t, dir, "agent") }, "HEAD moved"},
		{"a new branch", func(t *testing.T, dir string) { run(t, dir, "switch", "-q", "-c", "agent") }, "the branch changed from refs/heads/main to refs/heads/agent"},
		{"a detached HEAD", func(t *testing.T, dir string) { run(t, dir, "switch", "-q", "--detach") }, "a detached HEAD"},
		// HEAD back where it was, but commits or branches came and went.
		{"a reset", func(t *testing.T, dir string) {
			commit(t, dir, "second")
			run(t, dir, "reset", "-q", "--hard", "HEAD~1")
		}, "HEAD was updated during the step"},
		{"a branch switch and back", func(t *testing.T, dir string) {
			run(t, dir, "switch", "-q", "-c", "agent")
			run(t, dir, "switch", "-q", "main")
		}, "HEAD was updated during the step"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, runDir := repo(t, format), filepath.Join(t.TempDir(), "run-1")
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
			if after.Outcome.Status != steps.StatusFailed || !strings.Contains(after.Outcome.Reason, tc.moved) {
				t.Fatalf("after = %+v, want failed with %q", after.Outcome, tc.moved)
			}
			// The run may hold the worktree's claim: it ends before a rerun.
			back := "put the worktree back at " + before.Captures["head"] + " on refs/heads/main, then end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`"
			if !strings.Contains(after.Outcome.Next, back) {
				t.Fatalf("next = %q, want %q", after.Outcome.Next, back)
			}

			// Following it: the worktree back where it was, then a new run,
			// whose guard records git afresh, around an edit step that leaves
			// git alone.
			run(t, dir, "switch", "-q", "main")
			run(t, dir, "reset", "-q", "--hard", before.Captures["head"])
			rerunDir := filepath.Join(t.TempDir(), "run-2")
			guard(t, dir, rerunDir, "before")
			if again := guard(t, dir, rerunDir, "after"); again.Outcome.Status != steps.StatusOK {
				t.Fatalf("after the recovery: %+v, want ok", again.Outcome)
			}
		})
	}
}

// An edit step that stages anything fails the guard after it. Its edits are
// kept: following the next action, the index put back and the run resumed,
// which runs the guard again, passes.
func TestGuardNoGitMovesFindsStagedEdits(t *testing.T) {
	for name, args := range map[string][]string{
		"a changed file":   {"add", "first"},
		"a new file":       {"add", "new"},
		"an intent to add": {"add", "--intent-to-add", "new"},
		"a removed file":   {"rm", "-q", "--cached", "first"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, runDir := repo(t, "files"), filepath.Join(t.TempDir(), "run-1")
			guard(t, dir, runDir, "before")
			write(t, dir)
			run(t, dir, args...)
			after := guard(t, dir, runDir, "after")
			if after.Outcome.Status != steps.StatusFailed || !strings.Contains(after.Outcome.Reason, "index") {
				t.Fatalf("after = %+v, want failed on the index", after.Outcome)
			}
			if next := after.Outcome.Next; !strings.Contains(next, "`git restore --staged .`") || !strings.Contains(next, "`prodcaptain resume run-1`") {
				t.Fatalf("next = %q, want the index put back, then resume", next)
			}
			run(t, dir, "restore", "--staged", ".")
			if again := guard(t, dir, runDir, "after"); again.Outcome.Status != steps.StatusOK {
				t.Fatalf("after the recovery: %+v, want ok", again.Outcome)
			}
			if data, err := os.ReadFile(filepath.Join(dir, "new")); err != nil || string(data) != "edited" {
				t.Fatalf("the step's edit = %q, %v; want it kept", data, err)
			}
		})
	}
}

// With rerun_at, a move's fix brings the checkout to the ref the new run
// starts from, never back to the recorded position, which that run would
// refuse; a staged edit's fix is unchanged.
func TestGuardNoGitMovesRerunsAt(t *testing.T) {
	dir, runDir := repo(t, "files"), filepath.Join(t.TempDir(), "run-1")
	call := func(phase string) steps.Result {
		t.Helper()
		return rerunAt(t, dir, runDir, phase, "origin/main")
	}
	before := call("before")
	commit(t, dir, "agent")
	after := call("after")
	want := "bring the checkout to origin/main, where the new run starts: on main, `git pull --ff-only`, or `git switch --detach origin/main`, then end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`"
	if next := after.Outcome.Next; after.Outcome.Status != steps.StatusFailed || !strings.Contains(next, want) || strings.Contains(next, before.Captures["head"]) {
		t.Fatalf("after = %+v; want failed with %q, and not the recorded HEAD %s", after.Outcome, want, before.Captures["head"])
	}
	run(t, dir, "reset", "-q", "HEAD~1")
	call("before")
	write(t, dir)
	run(t, dir, "add", "new")
	if next := call("after").Outcome.Next; !strings.Contains(next, "`git restore --staged .`") || !strings.Contains(next, "`prodcaptain resume run-1`") {
		t.Fatalf("next = %q, want the index put back, then resume", next)
	}
}

// rerun_at takes any base branch that git takes, as onboarding.start does,
// beyond the plain names: with no move the guard passes, and a move's fix
// names that branch.
func TestGuardNoGitMovesRerunsAtAnyBranchName(t *testing.T) {
	for _, base := range []string{"release+1", "dev@team", "développement"} {
		t.Run(base, func(t *testing.T) {
			dir, runDir, ref := repo(t, "files"), filepath.Join(t.TempDir(), "run-1"), "origin/"+base
			rerunAt(t, dir, runDir, "before", ref)
			write(t, dir)
			if o := rerunAt(t, dir, runDir, "after", ref).Outcome; o.Status != steps.StatusOK {
				t.Fatalf("after with no move = %+v, want ok", o)
			}
			rerunAt(t, dir, runDir, "before", ref)
			commit(t, dir, "agent")
			want := "bring the checkout to " + ref + ", where the new run starts: on " + base + ", `git pull --ff-only`, or `git switch --detach " + ref + "`"
			if o := rerunAt(t, dir, runDir, "after", ref).Outcome; o.Status != steps.StatusFailed || !strings.Contains(o.Next, want) {
				t.Fatalf("after a move = %+v, want failed with %q", o, want)
			}
		})
	}
}

func rerunAt(t *testing.T, dir, runDir, phase, ref string) steps.Result {
	t.Helper()
	res, err := noGitMoves(context.Background(), steps.Input{StepID: "guard", RunDir: runDir, ProjectRoot: dir, WorkingDir: dir,
		With: map[string]string{"phase": phase, "rerun_at": ref}})
	if err != nil {
		t.Fatalf("guard.no_git_moves %s with rerun_at %s: %v", phase, ref, err)
	}
	return res
}

// A worktree whose HEAD has no reflog is refused before the edit step, as a
// commit and a reset would leave no trace. Following the next action gives it
// one, and the guard then finds that move.
func TestGuardNoGitMovesNeedsAReflog(t *testing.T) {
	for _, format := range []string{"files", "reftable"} {
		t.Run(format, func(t *testing.T) {
			dir, runDir := t.TempDir(), filepath.Join(t.TempDir(), "run-1")
			run(t, dir, "init", "-q", "-b", "main", "--ref-format="+format)
			run(t, dir, "config", "core.logAllRefUpdates", "false")
			commit(t, dir, "first")
			res := guard(t, dir, runDir, "before")
			if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "no reflog") {
				t.Fatalf("before = %+v, want failed for lack of a reflog", res.Outcome)
			}
			for _, want := range []string{"`git config core.logAllRefUpdates true`", "`git reset --soft HEAD`", "`prodcaptain resume run-1`"} {
				if !strings.Contains(res.Outcome.Next, want) {
					t.Fatalf("next = %q, want %s", res.Outcome.Next, want)
				}
			}
			run(t, dir, "config", "core.logAllRefUpdates", "true")
			run(t, dir, "reset", "--soft", "HEAD")
			if again := guard(t, dir, runDir, "before"); again.Outcome.Status != steps.StatusOK {
				t.Fatalf("before, after the recovery: %+v, want ok", again.Outcome)
			}
			commit(t, dir, "second")
			run(t, dir, "reset", "-q", "--hard", "HEAD~1")
			if after := guard(t, dir, runDir, "after"); after.Outcome.Status != steps.StatusFailed || !strings.Contains(after.Outcome.Reason, "HEAD was updated during the step") {
				t.Fatalf("after = %+v, want failed on HEAD's update", after.Outcome)
			}
		})
	}
}

func TestGuardNoGitMovesRefusesBadInput(t *testing.T) {
	dir := repo(t, "files")
	for name, in := range map[string]steps.Input{
		"no phase":             {ProjectRoot: dir, RunDir: t.TempDir()},
		"unknown phase":        {With: map[string]string{"phase": "during"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"after with no record": {With: map[string]string{"phase": "after"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"key with a slash":     {With: map[string]string{"phase": "before", "key": "../x"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"rerun_at in quotes":   {With: map[string]string{"phase": "after", "rerun_at": "main`; rm -rf ."}, ProjectRoot: dir, RunDir: t.TempDir()},
		"rerun_at with ..":     {With: map[string]string{"phase": "after", "rerun_at": "origin/../main"}, ProjectRoot: dir, RunDir: t.TempDir()},
		"rerun_at with a line": {With: map[string]string{"phase": "after", "rerun_at": "origin/main\nrm"}, ProjectRoot: dir, RunDir: t.TempDir()},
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

// A repository with no commit has no reflog either: it is refused until it has
// its first commit.
func TestGuardNoGitMovesOnAnEmptyRepository(t *testing.T) {
	dir, runDir := t.TempDir(), filepath.Join(t.TempDir(), "run-1")
	run(t, dir, "init", "-q", "-b", "main")
	res := guard(t, dir, runDir, "before")
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "no commit yet") || !strings.Contains(res.Outcome.Next, "make the first commit, then `prodcaptain resume run-1`") {
		t.Fatalf("before = %+v, want failed until the first commit", res.Outcome)
	}
	commit(t, dir, "first")
	if again := guard(t, dir, runDir, "before"); again.Outcome.Status != steps.StatusOK {
		t.Fatalf("before, after the first commit: %+v, want ok", again.Outcome)
	}
}
