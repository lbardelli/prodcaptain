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

// A tracked folder that a file or a link replaced leaves the tree with
// everything below it, and the replacement is in the tree as itself, also when
// the link leads to files with the same names, in the worktree or outside it.
// A folder that replaced a tracked file is there with its files.
func TestWorktreeTreeHoldsReplacedFolders(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "f.txt"), "outside\n", 0o600)
	writeFile(t, filepath.Join(outside, "deep", "f.txt"), "outside\n", 0o600)
	link := func(target string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name, replaced string
		replace        func(t *testing.T, path string)
	}{
		{"file", "dir", func(t *testing.T, path string) { writeFile(t, path, "file\n", 0o600) }},
		{"file in a subfolder", "dir/deep", func(t *testing.T, path string) { writeFile(t, path, "file\n", 0o600) }},
		{"link in the worktree", "dir", link("other")},
		{"link outside the worktree", "dir", link(outside)},
		{"link in a subfolder", "dir/deep", link("../other/deep")},
		{"link to nothing", "dir", link("nowhere")},
		{"folder for a file", "README.md", func(t *testing.T, path string) { writeFile(t, filepath.Join(path, "f.txt"), "f\n", 0o600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			worktree, _ := gittest.Clone(t)
			for _, name := range []string{"dir/f.txt", "dir/deep/f.txt", "other/f.txt", "other/deep/f.txt"} {
				writeFile(t, filepath.Join(worktree, name), name+"\n", 0o600)
			}
			gittest.Git(t, worktree, "add", "-A")
			gittest.Git(t, worktree, "commit", "-q", "-m", "folders")
			path := filepath.Join(worktree, tc.replaced)
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			tc.replace(t, path)

			got, err := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}.WorktreeTree(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, worktree, "add", "-A")
			if want := strings.TrimSpace(gittest.Git(t, worktree, "write-tree")); got != want {
				t.Errorf("WorktreeTree = %s; want %s, the tree of git add -A:\n%s", got, want, gittest.Git(t, worktree, "diff-tree", "-r", want, got))
			}
		})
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

// A file whose name git would read as a quoted path is hashed as itself, not
// as the file the quotes name, so a change to it changes the tree.
func TestWorktreeTreeHoldsQuotedNames(t *testing.T) {
	t.Parallel()
	worktree, _ := gittest.Clone(t)
	repo := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}
	// README.md is in the fixture's commit; no file has the name of the other.
	for _, name := range []string{`"README.md"`, `"lone`} {
		var trees []string
		for _, text := range []string{"one\n", "two\n"} {
			writeFile(t, filepath.Join(worktree, name), text, 0o600)
			tree, err := repo.WorktreeTree(context.Background())
			if err != nil {
				t.Errorf("%s: %v", name, err)
				break
			}
			trees = append(trees, tree)
			if got := gittest.Git(t, worktree, "cat-file", "blob", tree+":"+name); got != text {
				t.Errorf("the tree holds %s as %q; want %q", name, got, text)
			}
		}
		if len(trees) == 2 && trees[0] == trees[1] {
			t.Errorf("%s: the tree is %s before and after a change; want another one", name, trees[0])
		}
	}
}

// A worktree that holds another repository is refused, as no change to that
// one's files would change the tree: a submodule, at its commit, at another,
// or with its folder emptied; and a nested repository, with a commit or none,
// also where a tracked file was. Following the refusal's advice clears it.
func TestWorktreeTreeRefusesOtherRepositories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	refused := func(t *testing.T, repo gitx.Repo, state, name, advice string) {
		t.Helper()
		tree, err := repo.WorktreeTree(ctx)
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), advice) {
			t.Errorf("%s: tree %q, %v; want it refused, naming %s and %q", state, tree, err, name, advice)
		}
	}
	// accepted wants the tree to be the one `git add -A` stores.
	accepted := func(t *testing.T, repo gitx.Repo, state string) {
		t.Helper()
		got, err := repo.WorktreeTree(ctx)
		gittest.Git(t, repo.Dir, "add", "-A")
		if want := strings.TrimSpace(gittest.Git(t, repo.Dir, "write-tree")); err != nil || got != want {
			t.Errorf("%s: tree %q, %v; want %s", state, got, err, want)
		}
	}

	t.Run("submodule", func(t *testing.T) {
		t.Parallel()
		worktree, remote := gittest.Clone(t)
		repo := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}
		module := filepath.Join(worktree, "module")
		gittest.Git(t, worktree, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", remote, "module")
		gittest.Git(t, worktree, "commit", "-q", "-m", "submodule")
		refused(t, repo, "at its commit", `"module"`, "git rm")
		gittest.Git(t, module, "commit", "-q", "--allow-empty", "-m", "another")
		refused(t, repo, "at another commit", `"module"`, "git rm")
		gittest.Git(t, module, "reset", "-q", "--hard", "HEAD~1")
		gittest.Git(t, worktree, "rm", "-q", "module")
		accepted(t, repo, "removed")
		if err := os.Mkdir(module, 0o700); err != nil {
			t.Fatal(err)
		}
		refused(t, repo, "emptied", `"module"`, "git rm")
	})
	t.Run("nested", func(t *testing.T) {
		t.Parallel()
		worktree, _ := gittest.Clone(t)
		repo := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}
		if err := os.Remove(filepath.Join(worktree, "README.md")); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"nested", "README.md"} {
			dir := filepath.Join(worktree, name)
			gittest.Git(t, worktree, "init", "-q", name)
			writeFile(t, filepath.Join(dir, "f.txt"), "f\n", 0o600)
			refused(t, repo, name+" with no commit", `"`+name+`/"`, "info/exclude")
			gittest.Git(t, dir, "add", "f.txt")
			gittest.Git(t, dir, "commit", "-q", "-m", "f")
			refused(t, repo, name+" with a commit", `"`+name+`/"`, "info/exclude")
			writeFile(t, filepath.Join(worktree, ".git", "info", "exclude"), "/nested/\n/README.md/\n", 0o600)
			accepted(t, repo, name+" ignored")
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(worktree, ".git", "info", "exclude"), "", 0o600)
			accepted(t, repo, name+" moved out")
		}
	})
}
