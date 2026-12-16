// Package gittest makes git repositories for tests: bare remotes, and
// checkouts that push to them, each in the test's own temporary folder and
// with no global or system git configuration (plan, Phase 2 §1).
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Env is base with git kept away from the user's and the system's
// configuration, with a fixed author and committer, and in the C locale, so
// git's messages are the same on every machine.
func Env(base []string) []string {
	return append(append([]string(nil), base...),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
}

// Bare makes an empty bare repository whose default branch is main, and
// returns its path.
func Bare(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(tempDir(t), "remote.git")
	Git(t, "", "init", "-q", "--bare", "-b", "main", dir)
	return dir
}

// Clone makes a checkout with one commit on main, pushed to a new bare
// remote named origin. It returns the checkout's path and the remote's.
func Clone(t testing.TB) (worktree, remote string) {
	t.Helper()
	remote = Bare(t)
	worktree = filepath.Join(tempDir(t), "worktree")
	Git(t, "", "init", "-q", "-b", "main", worktree)
	if err := os.WriteFile(filepath.Join(worktree, "README.md"), []byte("readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	Git(t, worktree, "add", "README.md")
	Git(t, worktree, "commit", "-q", "-m", "first")
	Git(t, worktree, "remote", "add", "origin", remote)
	Git(t, worktree, "push", "-q", "-u", "origin", "main")
	return worktree, remote
}

// Git runs git in dir with Env and returns its output; it fails t when git
// fails.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, Env(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// tempDir is t's temporary folder with symlinks resolved, as git names it.
func tempDir(t testing.TB) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
