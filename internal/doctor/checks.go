package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"prodcaptain/internal/profile"
)

// versionTimeout bounds a tool's --version, so a hung tool is a problem
// rather than a hung doctor.
const versionTimeout = 10 * time.Second

// LeakFix resolves a leak check's matches. A staged match is removed by
// staging only its own change, so the file's other unstaged edits stay out of
// the commit. The paths are the repository root's, and the ':/' pathspec
// reads them from there in any folder of the checkout.
const LeakFix = "remove or reword each term in the working copy; each path is relative to the repository root, and a match's line counts in its source (staged or working copy). " +
	"Then, for each staged match, stage only the change that removes it with git add -p ':/<path>', and leave the file's other changes unstaged"

// LeakHomes are the folders the leak check reads its terms from: ProdCaptain's
// home, then the earlier factory's ~/.factory (ADR-012, D15).
func LeakHomes(home, userHome string) []string {
	homes := []string{home}
	if userHome != "" {
		homes = append(homes, filepath.Join(userHome, ".factory"))
	}
	return homes
}

// LeakNotRunFix is the fix for a leak check that has no terms.
func LeakNotRunFix(home string) string {
	return fmt.Sprintf("add a profile to %s or a leak-terms.txt beside it", filepath.Join(home, "projects"))
}

func ok(summary string) Result { return Result{Status: StatusOK, Summary: summary} }

func problem(status, summary, fix string) Result {
	return Result{Status: status, Summary: summary, Problems: []Problem{{Message: summary, Fix: fix}}}
}

// checkPlatform: ProdCaptain runs only on macOS on Apple silicon (P1).
func checkPlatform(_ context.Context, e Env) Result {
	if e.GOOS == "darwin" && e.GOARCH == "arm64" {
		return ok("macOS on Apple silicon (darwin/arm64)")
	}
	return problem(StatusProblem, fmt.Sprintf("ProdCaptain runs only on macOS on Apple silicon (darwin/arm64), not on %s/%s", e.GOOS, e.GOARCH),
		"run ProdCaptain on a Mac with Apple silicon")
}

// tool is a program doctor looks for on PATH. A missing tool gets status
// missing, with its fix. Codex is looked for on PATH only, never inside the
// VS Code OpenAI extension (SA, Pinned CLI versions).
type tool struct {
	name    string
	missing string // the status of a missing tool
	fix     string
}

var tools = []tool{
	{name: "git", missing: StatusProblem, fix: "install git with xcode-select --install"},
	{name: "gh", missing: StatusProblem, fix: "install gh as its official instructions say: https://github.com/cli/cli#installation"},
	{name: "claude", missing: StatusProblem, fix: "install Claude Code as its official instructions say: https://docs.claude.com/en/docs/claude-code/setup"},
	{name: "codex", missing: StatusProblem, fix: "install Codex as its official instructions say: https://github.com/openai/codex#installation"},
	// Node builds the VS Code extension only, so a missing Node refuses nothing.
	{name: "node", missing: StatusWarning, fix: "install Node 24 with the official macOS installer from https://nodejs.org (needed only to build the VS Code extension)"},
}

// check finds the tool on PATH and reports the first line of its --version.
func (t tool) check(ctx context.Context, e Env) Result {
	path, found := lookPath(t.name, e.Getenv("PATH"))
	if !found {
		return problem(t.missing, t.name+" not found on PATH", t.fix)
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = append(os.Environ(), "PATH="+e.Getenv("PATH"))
	out, err := cmd.Output()
	if err != nil {
		return problem(t.missing, fmt.Sprintf("%s found at %s, but %s --version failed: %v", t.name, path, t.name, err), t.fix)
	}
	version := ""
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			version = line
			break
		}
	}
	return Result{Status: StatusOK, Summary: fmt.Sprintf("%s at %s", version, path), Detail: map[string]string{"path": path, "version": version}}
}

// lookPath finds an executable file called name in the folders of pathList.
// It reads the PATH given, not the process's, so a caller's environment
// decides.
func lookPath(name, pathList string) (string, bool) {
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// checkProfiles: each profile is valid and its worktree exists. With
// e.Worktree set, only the profile naming that checkout is read.
func checkProfiles(_ context.Context, e Env) Result {
	dir := filepath.Join(e.Home, "projects")
	importFix := "import a profile with prodcaptain profile import <oldfactory-profile.json>"
	var ids []string
	if e.Worktree != "" {
		p, err := profile.ForWorktree(e.Home, e.Worktree)
		if errors.Is(err, fs.ErrNotExist) {
			return problem(StatusProblem, err.Error(), importFix+" for this checkout")
		}
		if err != nil {
			return problem(StatusProblem, err.Error(), "correct or remove the profile the error names")
		}
		ids = []string{p.ID}
	} else {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return problem(StatusProblem, err.Error(), "make "+dir+" readable")
		}
		for _, en := range entries {
			if id, isProfile := strings.CutSuffix(en.Name(), ".json"); isProfile && !en.IsDir() {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return problem(StatusWarning, "no profile in "+dir, importFix)
		}
	}
	res := Result{Status: StatusOK, Problems: []Problem{}}
	for _, id := range ids {
		p, err := profile.Load(e.Home, id)
		if err != nil {
			res.Problems = append(res.Problems, Problem{Message: err.Error(), Fix: "correct the path the error names in " + filepath.Join(dir, id+".json")})
			continue
		}
		info, err := os.Stat(p.Worktree)
		if err != nil || !info.IsDir() {
			res.Problems = append(res.Problems, Problem{
				Message: fmt.Sprintf("profile %s: its worktree %s does not exist", id, p.Worktree),
				Fix:     fmt.Sprintf("set worktree in %s to the project's checkout, or clone the project there", p.Path),
			})
		}
	}
	if len(res.Problems) > 0 {
		res.Status = StatusProblem
		res.Summary = fmt.Sprintf("%d of %d profiles have a problem", len(res.Problems), len(ids))
	} else {
		res.Summary = fmt.Sprintf("%d valid, each worktree present", len(ids))
	}
	return res
}

// checkLeak runs the leak check on the checkout of e.Dir. Outside a checkout
// it is skipped: it scans ProdCaptain's own source, which only a checkout holds.
func checkLeak(_ context.Context, e Env) Result {
	if _, err := gitOutput(e.Dir, "", "rev-parse", "--show-toplevel"); err != nil {
		return Result{Status: StatusSkipped, Summary: "not in a git checkout: the leak check scans the checkout doctor runs in"}
	}
	r := LeakCheck(LeakSources{Dir: e.Dir, Homes: LeakHomes(e.Home, e.Getenv("HOME"))})
	summary := fmt.Sprintf("%s (%d terms)", r.Status, r.Terms)
	var res Result
	switch r.Status {
	case LeakPass:
		res = ok(summary)
	case LeakFail:
		res = problem(StatusProblem, fmt.Sprintf("the leak check found project terms (%d matches)", len(r.Matches)), LeakFix)
	case LeakNotRun:
		res = problem(StatusWarning, "the leak check has no terms", LeakNotRunFix(e.Home))
	default:
		res = problem(StatusProblem, "the leak check could not scan: "+r.Error, r.Fix)
	}
	res.Summary, res.Detail = summary, r
	return res
}

// checkCleanWorktree: an edit run starts in a worktree with no changes, so
// its edits are its own.
func checkCleanWorktree(_ context.Context, e Env) Result {
	dir := e.Worktree
	if dir == "" {
		dir = e.Dir
	}
	out, err := gitOutput(dir, "", "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return problem(StatusProblem, "cannot read the worktree's status: "+err.Error(), "run it inside the project's git checkout")
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if out == "" {
		return ok("the worktree has no changes")
	}
	msg := fmt.Sprintf("the worktree %s has %d changed or untracked paths", dir, len(lines))
	return problem(StatusProblem, msg, "commit, stash or remove the changes git status lists in "+dir+", then resume the run")
}
