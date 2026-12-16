package gitx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
)

// A commit and its push reach the bare remote, paced with gh writes through
// one shared pacer: at least 1 s apart.
func TestWritesReachTheRemoteAndArePaced(t *testing.T) {
	t.Parallel()
	worktree, remote := gittest.Clone(t)
	clock, stub := ghtest.NewClock(), ghtest.New(t)
	pacer := &ghx.Pacer{Gap: ghx.WriteGap, Clock: clock}
	repo := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ()), Pacer: pacer}
	gh := &ghx.Client{Path: stub.Path, Clock: clock, Pacer: pacer}
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(worktree, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, worktree, "add", "a.txt")
	fixture := gittest.Git(t, worktree, "rev-parse", "HEAD")
	for _, args := range [][]string{{"commit", "-q", "-m", "a"}, {"push", "-q", "origin", "HEAD:main"}} {
		if _, err := repo.Write(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gh.Write(ctx, "pr", "create", "--fill"); err != nil {
		t.Fatal(err)
	}

	head, err := repo.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if head == fixture {
		t.Errorf("HEAD is still the fixture's commit %s, want a new commit", strings.TrimSpace(head))
	}
	if got := gittest.Git(t, remote, "rev-parse", "main"); got != head {
		t.Errorf("the remote's main is %s, want the pushed commit %s", strings.TrimSpace(got), strings.TrimSpace(head))
	}
	if got := gittest.Git(t, remote, "show", "main:a.txt"); got != "a\n" {
		t.Errorf("the remote's main has a.txt %q, want %q", got, "a\n")
	}
	if got, want := clock.Slept(), []time.Duration{time.Second, time.Second}; !slices.Equal(got, want) {
		t.Errorf("waited %v before the writes after the first, want %v", got, want)
	}
}

// A failed command returns git's message.
func TestFailureCarriesGitsMessage(t *testing.T) {
	t.Parallel()
	worktree, _ := gittest.Clone(t)
	repo := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}

	_, err := repo.Run(context.Background(), "rev-parse", "--verify", "no-such-branch")
	var ge *gitx.Error
	if !errors.As(err, &ge) || !strings.Contains(err.Error(), "Needed a single revision") {
		t.Fatalf("err = %v, want a git error with git's message", err)
	}
}

func writeFile(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// The worktree's tree holds every change git doesn't ignore: a changed, a
// removed, an executable, a linked and a new file, in a subfolder too. It is
// the tree `git add -A` stores, and the repository's own index, HEAD and refs
// stay as they were.
func TestWorktreeTreeHoldsEveryChange(t *testing.T) {
	t.Parallel()
	worktree, _ := gittest.Clone(t)
	writeFile(t, filepath.Join(worktree, "gone.txt"), "gone\n", 0o600)
	writeFile(t, filepath.Join(worktree, ".gitignore"), "*.log\n", 0o600)
	gittest.Git(t, worktree, "add", "-A")
	gittest.Git(t, worktree, "commit", "-q", "-m", "second")
	head := gittest.Git(t, worktree, "rev-parse", "HEAD")

	writeFile(t, filepath.Join(worktree, "README.md"), "changed\n", 0o600)
	if err := os.Remove(filepath.Join(worktree, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(worktree, "run.sh"), "#!/bin/sh\n", 0o700)
	writeFile(t, filepath.Join(worktree, "sub", "new.go"), "package sub\n", 0o600)
	writeFile(t, filepath.Join(worktree, "build.log"), "ignored\n", 0o600)
	if err := os.Symlink("README.md", filepath.Join(worktree, "link")); err != nil {
		t.Fatal(err)
	}
	status := gittest.Git(t, worktree, "status", "--porcelain")

	got, err := gitx.Repo{Dir: filepath.Join(worktree, "sub"), Env: gittest.Env(os.Environ())}.WorktreeTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if after := gittest.Git(t, worktree, "status", "--porcelain"); after != status || gittest.Git(t, worktree, "rev-parse", "HEAD") != head {
		t.Fatalf("the repository changed: status %q, then %q", status, after)
	}
	gittest.Git(t, worktree, "add", "-A")
	if want := strings.TrimSpace(gittest.Git(t, worktree, "write-tree")); got != want {
		t.Errorf("WorktreeTree = %s; want %s, the tree of git add -A:\n%s", got, want, gittest.Git(t, worktree, "ls-tree", "-r", got))
	}
}

// Computing the tree runs no filter driver that the worktree's .gitattributes
// assigns: its command would run outside the check sandbox. Each file is
// stored as it is.
func TestWorktreeTreeRunsNoFilter(t *testing.T) {
	t.Parallel()
	worktree, _ := gittest.Clone(t)
	marker := filepath.Join(t.TempDir(), "filter-ran")
	gittest.Git(t, worktree, "config", "filter.mark.clean", "touch '"+marker+"'; cat")
	gittest.Git(t, worktree, "config", "filter.mark.smudge", "cat")
	gittest.Git(t, worktree, "config", "filter.mark.required", "true")
	writeFile(t, filepath.Join(worktree, ".gitattributes"), "* filter=mark\n", 0o600)
	writeFile(t, filepath.Join(worktree, "README.md"), "changed\n", 0o600)
	writeFile(t, filepath.Join(worktree, "new.txt"), "new\n", 0o600)

	tree, err := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}.WorktreeTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the filter's marker: %v; want none, as no filter may run", err)
	}
	listing := gittest.Git(t, worktree, "ls-tree", "-r", "--name-only", tree)
	readme := gittest.Git(t, worktree, "cat-file", "blob", tree+":README.md")
	if !strings.Contains(listing, "new.txt") || !strings.Contains(listing, ".gitattributes") || readme != "changed\n" {
		t.Errorf("tree %s holds %q, README.md %q; want every file, as it is in the worktree", tree, listing, readme)
	}
}
