// Package onboarding is onboarding (J1b). It holds the native onboarding
// checks of the onboard-project skill, the port of its verify-approval.sh and
// check-citations.sh (ADR-013): `prodcaptain onboarding verify-approval` and
// `prodcaptain onboarding check-citations`, which both only read; and the
// built-ins of the onboard-project workflow around its agent steps
// (workflow.go).
package onboarding

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// runDirReference is the ignored onboarding run folder, which no committed
// document may cite.
const runDirReference = ".factory/onboarding/"

// Exit codes of check-citations; verify-approval has the same.
const (
	ExitFound = 1 // citations found, or verification failed
	ExitError = 2 // a usage error, or the check could not run
)

// Hit is one line of a file that cites the run folder.
type Hit struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

// String is the hit as path:line, the path quoted when it holds a control
// character, so a hit is always one line.
func (h Hit) String() string {
	path := h.Path
	if strings.ContainsFunc(path, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		path = strconv.Quote(path)
	}
	return path + ":" + strconv.Itoa(h.Line)
}

// gitlinkMode is a tree entry's mode for a submodule's commit.
const gitlinkMode = "160000"

// CheckError is a citation check that could not run.
type CheckError struct{ Message string }

func (e *CheckError) Error() string { return e.Message }

// CheckCitations searches each file that head changes since its merge base
// with base, as committed at head, for references into the ignored onboarding
// run folder, from the repository that holds dir. It returns each line that
// has one; none means the docs PR may be approved.
func CheckCitations(ctx context.Context, dir, base, head string) ([]Hit, error) {
	for _, c := range []string{base, head} {
		if !isCommit(ctx, dir, c) {
			return nil, &CheckError{"missing commit " + c + ": fetch it"}
		}
	}
	out, err := git(ctx, dir, "diff", "-z", "--raw", "--no-renames", "--diff-filter=d", base+"..."+head, "--")
	if err != nil {
		return nil, &CheckError{fmt.Sprintf("cannot list the changes in %s...%s", base, head)}
	}
	if out == "" {
		return nil, &CheckError{fmt.Sprintf("no changed files in %s...%s", base, head)}
	}
	// Each change is ":<old mode> <new mode> <old> <new> <status>", then its
	// path.
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return nil, &CheckError{fmt.Sprintf("cannot list the changes in %s...%s", base, head)}
	}
	var hits []Hit
	for i := 0; i < len(fields); i += 2 {
		meta, f := strings.Fields(fields[i]), fields[i+1]
		if len(meta) > 1 && meta[1] == gitlinkMode {
			// A submodule's commit, which git grep, unrecursed, passes over.
			continue
		}
		found, err := grepFile(ctx, dir, head, f)
		if err != nil {
			return nil, &CheckError{fmt.Sprintf("cannot search %s at %s", f, head)}
		}
		hits = append(hits, found...)
	}
	return hits, nil
}

// grepFile is the lines of file, as committed at rev, that hold the run
// folder's path: what git grep -F -a finds there.
func grepFile(ctx context.Context, dir, rev, file string) ([]Hit, error) {
	blob, err := git(ctx, dir, "cat-file", "blob", rev+":"+file)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for i, line := range strings.Split(blob, "\n") {
		if strings.Contains(line, runDirReference) {
			hits = append(hits, Hit{Path: file, Line: i + 1})
		}
	}
	return hits, nil
}

func splitZ(s string) []string {
	var out []string
	for _, f := range strings.Split(s, "\x00") {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// env is the environment of every git command here: replace objects are
// never followed, so a revision reads as its own bytes.
func env() []string { return append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1") }

// git runs git in dir and returns its stdout.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- git with the caller's arguments and no shell.
	cmd.Dir, cmd.Env = dir, env()
	out, err := cmd.Output()
	return string(out), err
}

// isCommit reports whether rev names a commit in the repository of dir.
func isCommit(ctx context.Context, dir, rev string) bool {
	t, err := git(ctx, dir, "cat-file", "-t", rev)
	return err == nil && strings.TrimSpace(t) == "commit"
}
