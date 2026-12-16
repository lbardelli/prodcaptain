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
