// Package gitx runs git for ProdCaptain. Writes (a commit, a push, a tag) go
// through the same pacer as gh writes: one at a time, at least 1 s apart
// (architecture, External constraints: GitHub).
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/ghx"
)

// Repo runs git in Dir with Env (nil: this process's environment).
type Repo struct {
	Dir   string
	Env   []string
	Pacer *ghx.Pacer // nil is ghx.Writes
	// NoHooks runs no git hook. core.hooksPath can name a folder of the
	// worktree, whose files an agent may have written: such a hook would run
	// with ProdCaptain's rights, outside the check sandbox.
	NoHooks bool
}

// Run runs a git command that changes nothing, and returns its stdout.
func (r Repo) Run(ctx context.Context, args ...string) (string, error) {
	return r.run(ctx, args)
}

// RunStderr is Run, and returns the command's stderr too: git can succeed and
// still say there that it skipped something.
func (r Repo) RunStderr(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	return r.runBoth(ctx, "", args)
}

// RunInput is Run with stdin as the command's input.
func (r Repo) RunInput(ctx context.Context, stdin string, args ...string) (string, error) {
	return r.runWith(ctx, stdin, args)
}

// Write runs a git command that changes the repository or its remote, paced
// with every other write, and returns its stdout.
func (r Repo) Write(ctx context.Context, args ...string) (string, error) {
	pacer := r.Pacer
	if pacer == nil {
		pacer = ghx.Writes
	}
	var out string
	err := pacer.Do(ctx, func() error {
		var err error
		out, err = r.run(ctx, args)
		return err
	})
	return out, err
}

func (r Repo) run(ctx context.Context, args []string) (string, error) {
	return r.runWith(ctx, "", args)
}

// runWith is run with stdin as the command's input.
func (r Repo) runWith(ctx context.Context, stdin string, args []string) (string, error) {
	out, _, err := r.runBoth(ctx, stdin, args)
	return out, err
}

// runBoth is runWith, and returns the command's stderr too.
func (r Repo) runBoth(ctx context.Context, stdin string, args []string) (string, string, error) {
	argv := args
	if r.NoHooks {
		argv = append([]string{"-c", "core.hooksPath=/dev/null"}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", argv...) // #nosec G204 -- git with the caller's arguments and no shell.
	cmd.Dir, cmd.Env = r.Dir, r.Env
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		return "", msg, &Error{Args: args, Err: err, Stderr: msg}
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), nil
}

// WorktreeTree is the SHA of the tree the worktree holds: HEAD with every
// change in the worktree, tracked or not, that git doesn't ignore. It is built
// in a temporary index, so the repository's own index, its refs and HEAD stay
// as they were; only the objects of the files are added.
//
// Files are stored as they are in the worktree, and no hook, filter driver or
// end-of-line conversion of .gitattributes runs: the worktree is an agent's,
// and a filter would run its command with ProdCaptain's rights, outside the
// check sandbox.
//
// It refuses a worktree that holds another repository, a submodule or a nested
// one that git doesn't ignore: a tree names at most the commit of one, never
// the files in it, which a command run in the worktree still reads. A
// submodule whose folder is gone is removed from the tree, as any other path.
func (r Repo) WorktreeTree(ctx context.Context) (string, error) {
	r.NoHooks = true
	top, err := r.run(ctx, []string{"rev-parse", "--show-toplevel"})
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "prodcaptain-index-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	base := r.Env
	if base == nil {
		base = os.Environ()
	}
	scratch := r
	scratch.Dir = strings.TrimSuffix(top, "\n")
	scratch.Env = append(slices.Clone(base), "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	if _, err := scratch.run(ctx, []string{"read-tree", "HEAD"}); err != nil {
		return "", err
	}
	staged, err := scratch.run(ctx, []string{"ls-files", "-z", "--stage"})
	if err != nil {
		return "", err
	}
	var entries strings.Builder // update-index --index-info's input
	var files []string          // the regular files, hashed together
	var modes []string
	// null is the object ID --index-info takes with mode 0 to remove a path,
	// as long as the repository's object IDs.
	null := ""
	lstat := lstatIn(scratch.Dir)
	add := func(path string) error {
		info, err := lstat(path)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return err
		case err != nil || info.IsDir() || !(info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0):
			// Gone, or no longer a file: a tracked path is removed, and an
			// untracked one was never in the index.
			if null != "" {
				fmt.Fprintf(&entries, "0 %s\t%s\x00", null, path)
			}
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(filepath.Join(scratch.Dir, filepath.FromSlash(path)))
			if err != nil {
				return err
			}
			oid, err := scratch.runWith(ctx, target, []string{"hash-object", "-w", "--no-filters", "--stdin"})
			if err != nil {
				return err
			}
			fmt.Fprintf(&entries, "120000 %s\t%s\x00", strings.TrimSpace(oid), path)
		default:
			mode := "100644"
			if info.Mode()&0o100 != 0 {
				mode = "100755"
			}
			files, modes = append(files, path), append(modes, mode)
		}
		return nil
	}
	for _, line := range strings.Split(staged, "\x00") {
		// <mode> <oid> <stage>\t<path>
		meta, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) < 2 {
			continue
		}
		if fields[0] == "160000" {
			info, err := lstat(path)
			if err == nil && info.IsDir() {
				return "", fmt.Errorf("the worktree holds the submodule %q, whose files its tree can't name, so no result on that tree would cover them: "+
					"projects with submodules aren't supported; remove it with `git rm`", path)
			}
		}
		null = strings.Repeat("0", len(fields[1]))
		if err := add(path); err != nil {
			return "", err
		}
	}
	// flush applies the entries so far to the index.
	flush := func() error {
		if entries.Len() == 0 {
			return nil
		}
		_, err := scratch.runWith(ctx, entries.String(), []string{"update-index", "-z", "--index-info"})
		entries.Reset()
		return err
	}
	// The removed paths leave the index first: git doesn't list a repository
	// that stands where the index has a file.
	if err := flush(); err != nil {
		return "", err
	}
	others, err := scratch.run(ctx, []string{"ls-files", "-z", "--others", "--exclude-standard"})
	if err != nil {
		return "", err
	}
	null = "" // an untracked path is never removed
	for _, path := range strings.Split(others, "\x00") {
		if path == "" {
			continue
		}
		if strings.HasSuffix(path, "/") {
			return "", fmt.Errorf("the worktree holds another git repository in %q, whose files its tree can't name, so no result on that tree would cover them: "+
				"move it out of the worktree, or have git ignore it (.gitignore, or .git/info/exclude)", path)
		}
		if err := add(path); err != nil {
			return "", err
		}
	}
	oids, err := scratch.hashFiles(ctx, files)
	if err != nil {
		return "", err
	}
	for i, path := range files {
		fmt.Fprintf(&entries, "%s %s\t%s\x00", modes[i], oids[i], path)
	}
	if err := flush(); err != nil {
		return "", err
	}
	out, err := scratch.run(ctx, []string{"write-tree"})
	return strings.TrimSpace(out), err
}

// lstatIn returns an lstat of git paths in the folder root. A path below
// anything but a real folder doesn't exist: where a file or a link has replaced
// a tracked folder, the files that were in it are gone, and those a link leads
// to have other paths, or are outside the worktree.
func lstatIn(root string) func(name string) (fs.FileInfo, error) {
	dirs := map[string]error{".": nil} // each folder seen: nil when it is a real one
	var lstat func(string) (fs.FileInfo, error)
	lstat = func(name string) (fs.FileInfo, error) {
		parent := path.Dir(name)
		err, seen := dirs[parent]
		if !seen {
			var info fs.FileInfo
			if info, err = lstat(parent); err == nil && !info.IsDir() {
				err = &fs.PathError{Op: "lstat", Path: parent, Err: fs.ErrNotExist}
			}
			dirs[parent] = err
		}
		if err != nil {
			return nil, err
		}
		return os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
	}
	return lstat
}

// hashFiles stores the files at paths, relative to r.Dir, as blobs, as they
// are, with no filter, and returns their object IDs in the same order.
func (r Repo) hashFiles(ctx context.Context, paths []string) ([]string, error) {
	oids := make([]string, len(paths))
	var batch []int
	for i, p := range paths {
		if strings.ContainsAny(p, "\n\r") || strings.HasPrefix(p, `"`) {
			// --stdin-paths reads one path a line, and one that starts with a
			// double quote as a quoted path, which names another file: such a
			// name goes alone.
			out, err := r.run(ctx, []string{"hash-object", "-w", "--no-filters", "--", p})
			if err != nil {
				return nil, err
			}
			oids[i] = strings.TrimSpace(out)
			continue
		}
		batch = append(batch, i)
	}
	if len(batch) == 0 {
		return oids, nil
	}
	var in strings.Builder
	for _, i := range batch {
		in.WriteString(paths[i] + "\n")
	}
	out, err := r.runWith(ctx, in.String(), []string{"hash-object", "-w", "--no-filters", "--stdin-paths"})
	if err != nil {
		return nil, err
	}
	got := strings.Fields(out)
	if len(got) != len(batch) {
		return nil, fmt.Errorf("git hash-object gave %d object IDs for %d files", len(got), len(batch))
	}
	for k, i := range batch {
		oids[i] = got[k]
	}
	return oids, nil
}

// Error is a git command that failed.
type Error struct {
	Args   []string
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Stderr)
}

func (e *Error) Unwrap() error { return e.Err }
