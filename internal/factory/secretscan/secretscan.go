// Package secretscan finds hard-coded secrets: the port of the
// security-baseline skill's secret-scan.sh, behind `prodcaptain secret-scan` and
// the reserved check secret-scan, which every delivery needs (D13).
//
// It reports where a secret is and never what it is: no value it matched is in
// a result or an error.
package secretscan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"prodcaptain/internal/gitx"
)

// CheckID is the reserved ID of the secret scan's check.
const CheckID = "secret-scan"

// Command is the command an operator or an agent repeats the scan with.
const Command = "prodcaptain secret-scan"

// The exit codes of `prodcaptain secret-scan`, as secret-scan.sh has them. A
// clean scan exits 0.
const (
	ExitHits   = 1
	ExitFailed = 2
	ExitStaged = 3
)

// ErrStaged is a worktree with staged changes, which Worktree refuses: it
// reads the files on disk, and a commit would take the staged content.
var ErrStaged = errors.New("staged changes: unstage them (git reset -q) and rerun; stage and commit only after a clean scan")

// patterns are the extended regular expressions of secret-scan.sh, matched
// ignoring case.
var patterns = []string{
	// A quoted value.
	`(password|passwd|pwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token)["']?[[:space:]]*[:=][[:space:]]*["'][^"'$ {<(][^"' ]{5,}["']`,
	// An unquoted value that ends its line, as in an env or YAML file.
	`^[[:space:]]*(export[[:space:]]+)?[A-Za-z0-9_.-]*(password|passwd|pwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token)[[:space:]]*[:=][[:space:]]*[^"'$[:space:]{<(][^[:space:],;().]{5,}[[:space:]]*$`,
	`-----BEGIN [A-Z ]*PRIVATE KEY-----`,
	`AKIA[0-9A-Z]{16}`,
	`gh[pousr]_[A-Za-z0-9]{36}`,
	`xox[abprs]-[A-Za-z0-9-]{10,}`,
}

// An env file is a hit by its name alone, unless its name says it is an
// example.
var (
	envFile     = regexp.MustCompile(`(^|/)\.env($|\.)`)
	envTemplate = regexp.MustCompile(`\.(example|sample|template)$`)
)

// Hit is one place a secret is in: a line of a file, or, with no line, an env
// file that must not be in the repository.
type Hit struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// String is the hit as path:line, or the bare path of an env file. A path
// with a control character is quoted, so a hit is always one line.
func (h Hit) String() string {
	path := h.Path
	if strings.ContainsFunc(path, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		path = strconv.Quote(path)
	}
	if h.Line == 0 {
		return path
	}
	return path + ":" + strconv.Itoa(h.Line)
}

// Worktree scans the whole worktree that holds dir: the files on disk that git
// tracks, or would track, and the names of the tracked ones. It refuses staged
// changes with ErrStaged.
func Worktree(ctx context.Context, dir string) ([]Hit, error) {
	repo, err := root(ctx, dir)
	if err != nil {
		return nil, err
	}
	if _, differs, err := git(ctx, repo, "diff", "--cached", "--quiet"); err != nil {
		return nil, err
	} else if differs {
		return nil, ErrStaged
	}
	return scan(ctx, repo, "", []string{"ls-files", "-z"})
}

// Tree scans the files of the tree with the given SHA, in the repository that
// holds dir. What is staged or changed in the worktree doesn't matter.
func Tree(ctx context.Context, dir, tree string) ([]Hit, error) {
	repo, err := root(ctx, dir)
	if err != nil {
		return nil, err
	}
	return scan(ctx, repo, tree, []string{"ls-tree", "-r", "-z", "--name-only", tree})
}

// environ is base for the scan's git commands. It has the C locale: in another,
// a line that isn't valid text in it matches nothing. It has no tracing, which
// writes on stderr, where anything fails the scan: GIT_TRACE and its kin are
// left out, and the GIT_TRACE2 variables are 0, which also turns off the user's
// trace2 settings.
func environ(base []string) []string {
	env := []string{}
	for _, kv := range base {
		if !strings.HasPrefix(kv, "GIT_TRACE") {
			env = append(env, kv)
		}
	}
	return append(env, "LC_ALL=C", "GIT_TRACE2=0", "GIT_TRACE2_EVENT=0", "GIT_TRACE2_PERF=0")
}

// root is the repository that holds dir, at its top.
func root(ctx context.Context, dir string) (gitx.Repo, error) {
	repo := gitx.Repo{Dir: dir, Env: environ(os.Environ())}
	top, _, err := git(ctx, repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return repo, err
	}
	repo.Dir = strings.TrimSuffix(top, "\n")
	return repo, nil
}

// scan searches tree, or the files on disk when tree is empty, and the names
// that the git command list prints.
func scan(ctx context.Context, repo gitx.Repo, tree string, list []string) ([]Hit, error) {
	// The flags after -E keep the user's git settings out of the output.
	args := []string{"grep", "-nIiE", "-z", "--no-color", "--no-column", "--no-recurse-submodules"}
	if tree == "" {
		args = append(args, "--untracked")
	}
	for _, p := range patterns {
		args = append(args, "-e", p)
	}
	if tree != "" {
		args = append(args, tree)
	}
	out, _, err := git(ctx, repo, append(args, "--", ".", ":(exclude)*.lock")...)
	if err != nil {
		return nil, err
	}
	hits := []Hit{}
	for out != "" {
		// Each match is "<path>\0<line>\0<text>\n", its path after "<tree>:"
		// when a tree is searched.
		path, rest, ok := strings.Cut(out, "\x00")
		number, rest, ok2 := strings.Cut(rest, "\x00")
		line, err := strconv.Atoi(number)
		if !ok || !ok2 || err != nil {
			return nil, errors.New("git grep: its output can't be read") // without the output: it holds values
		}
		if tree != "" {
			path = strings.TrimPrefix(path, tree+":")
		}
		hits = append(hits, Hit{Path: path, Line: line})
		_, out, _ = strings.Cut(rest, "\n")
	}
	names, _, err := git(ctx, repo, list...)
	if err != nil {
		return nil, err
	}
	for _, path := range strings.Split(names, "\x00") {
		if envFile.MatchString(path) && !envTemplate.MatchString(path) {
			hits = append(hits, Hit{Path: path})
		}
	}
	return hits, nil
}

// git runs one git command of the scan. Anything git says on stderr fails it,
// whatever its exit code, because git can skip a file and still succeed.
// exit1 is the silent exit 1 of diff, for a difference, and of grep, for no
// match.
func git(ctx context.Context, repo gitx.Repo, args ...string) (out string, exit1 bool, err error) {
	out, stderr, err := repo.RunStderr(ctx, args...)
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if err == nil && stderr == "" {
		return out, false, nil
	}
	var exit *exec.ExitError
	if stderr == "" && errors.As(err, &exit) && exit.ExitCode() == 1 && (args[0] == "diff" || args[0] == "grep") {
		return "", true, nil
	}
	return "", false, failure(repo.Dir, args[0], stderr, err)
}

// denied is the path in git's message about a file or folder it can't read.
var denied = regexp.MustCompile(`'([^']+)': Permission denied$`)

// failure says that a git command in dir failed, without git's own message,
// which can hold a value: that of a setting, for one. All it takes from the
// message is the path of a file or folder in dir that git can't read.
func failure(dir, command, stderr string, err error) error {
	for _, line := range strings.Split(stderr, "\n") {
		m := denied.FindStringSubmatch(line)
		if m == nil || !filepath.IsLocal(m[1]) {
			continue
		}
		// Only a path that is there: the text could be a setting's value.
		if _, statErr := os.Lstat(filepath.Join(dir, m[1])); statErr == nil {
			return fmt.Errorf("git %s can't read %s: make it readable, then scan again", command, Hit{Path: m[1]})
		}
	}
	cause := "it reported a problem"
	var e *gitx.Error
	if errors.As(err, &e) {
		cause = e.Err.Error() // the exit status, or why git didn't start
	}
	return fmt.Errorf("git %s: %s; git's message is left out, as it can hold a secret: "+
		"run `git status` and `git grep -q x` in the checkout to see it, and fix what it reports", command, cause)
}
