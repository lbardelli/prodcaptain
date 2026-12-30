package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// versionTimeout bounds a tool's --version, so a hung tool is a problem
// rather than a hung doctor.
const versionTimeout = 10 * time.Second

// versionWaitDelay bounds how long a timed-out --version is waited for once
// it is killed, so a child that keeps its output open can't hold doctor.
const versionWaitDelay = time.Second

// sourceModule is the module ProdCaptain's own go.mod declares. The leak check
// scans only a checkout of ProdCaptain's source.
const sourceModule = "prodcaptain"

// LeakFix resolves a leak check's matches. A staged match is removed by
// staging only its own change, so the file's other unstaged edits stay out of
// the commit. The paths are the repository root's, and the ':/' pathspec
// reads them from there in any folder of the checkout.
const LeakFix = "remove or reword each term in the working copy; each path is relative to the repository root, and a match's line counts in its source (staged or working copy). " +
	"Then, for each staged match, stage only the change that removes it with git add -p ':/<path>', and leave the file's other changes unstaged. " +
	"A match on line 0 of an " + AcceptanceSpecName + " is the acceptance spec itself: move it out of the repository, to ~/.prodcaptain/" + AcceptanceSpecName + ", and git rm --cached it if it is staged"

// LeakHomes are the folders the leak check reads its terms from: ProdCaptain's
// home, then the earlier factory's ~/.factory (ADR-012, D15).
func LeakHomes(home, userHome string) []string {
	homes := []string{home}
	if userHome != "" {
		homes = append(homes, BFHome(userHome))
	}
	return homes
}

// BFHome is the earlier factory's folder, ~/.factory, whose profiles
// `prodcaptain profile import` converts (D7).
func BFHome(userHome string) string {
	return filepath.Join(userHome, ".factory")
}

// ImportProblem is the problem of a checkout no profile names, with fix as
// its fix. When one earlier profile names the checkout, the fix imports that
// file instead, as a button the extension runs (J1.1, D7).
func ImportProblem(message, fix, worktree string, getenv func(string) string) Problem {
	if getenv != nil && getenv("HOME") != "" {
		if file := profile.BFProfile(BFHome(getenv("HOME")), worktree); file != "" {
			p := commandProblem(message, "profile", "import", file)
			p.Label = "Import the earlier profile"
			return p
		}
	}
	return Problem{Message: message, Fix: fix}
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
// VS Code OpenAI extension (architecture, Agents, roles and accounts).
type tool struct {
	name    string
	missing string // the status of a missing tool
	fix     string
	// min, when set, is the lowest version that works, as X.Y.Z; an older
	// tool, or one whose version can't be read, gets status missing.
	min string
	// pin, when set, is the version ProdCaptain is tested with, as X.Y.Z (J3.1,
	// the pinned CLIs). Another version, a prerelease of it included, or one
	// whose X.Y.Z can't be read, still runs, with a warning (ADR-015).
	pin string
}

// versionToken is a version as a tool prints it: X.Y.Z with any prerelease
// or build suffix, so 0.177.4-alpha.1 is not 0.177.4.
var versionToken = regexp.MustCompile(`\d+\.\d+\.\d+[0-9A-Za-z.+-]*`)

// The agent CLI versions this release is tested with, from
// internal/agentcli/pins.go. #32's install-cli installs both.
const (
	PinnedClaudeVersion = agentcli.PinnedClaudeVersion
	PinnedCodexVersion  = agentcli.PinnedCodexVersion
)

// InstallCLIFix installs ProdCaptain's copy of provider's pinned CLI.
func InstallCLIFix(provider string) string { return "prodcaptain install-cli " + provider }

// ghInstallFix installs gh.
const ghInstallFix = "install gh as its official instructions say: https://github.com/cli/cli#installation"

var tools = []tool{
	{name: "git", missing: StatusProblem, fix: "install git with xcode-select --install"},
	{name: "gh", missing: StatusProblem, fix: ghInstallFix, min: MinGHVersion},
	// An agent CLI's one fix is ProdCaptain's own copy of the pin (D3, ADR-015).
	{name: "claude", missing: StatusProblem, pin: PinnedClaudeVersion, fix: InstallCLIFix("claude")},
	{name: "codex", missing: StatusProblem, pin: PinnedCodexVersion, fix: InstallCLIFix("codex")},
	// Node builds the VS Code extension only, so a missing Node refuses nothing.
	{name: "node", missing: StatusWarning, fix: "install Node 24 with the official macOS installer from https://nodejs.org (needed only to build the VS Code extension)"},
}

// find is the tool's path. For an agent CLI it is the one a run launches, in
// the pinned order: its override, ProdCaptain's copy, then PATH
// (agentcli.Resolve). For gh it is the program its override names
// (ghx.Executable), else gh on PATH; for any other tool, the tool on PATH.
func (t tool) find(ctx context.Context, e Env) (string, bool) {
	if t.pin != "" {
		r, err := agentcli.Resolve(ctx, t.name, e.Getenv)
		return r.Path, err == nil
	}
	if t.name == "gh" {
		if path := ghx.Executable(e.Getenv); path != t.name {
			return path, true
		}
	}
	return LookPath(t.name, e.Getenv("PATH"))
}

// override is the variable that selects an agent CLI in place of every
// other build (agentcli.Resolve takes it first), when it is set, and ""
// otherwise.
func (t tool) override(e Env) string {
	if v := agentcli.OverrideVariable(t.name); t.pin != "" && v != "" && e.Getenv(v) != "" {
		return v
	}
	return ""
}

// fixFor is the fix for a problem with the build of t a run launches: with an
// override set, no install changes that build, so the fix acts on the
// override.
func (t tool) fixFor(e Env) string {
	if v := t.override(e); v != "" {
		return "unset " + v
	}
	return t.fix
}

// selectedBy says which override selected t's build, or "" for none.
func (t tool) selectedBy(e Env) string {
	if v := t.override(e); v != "" {
		return fmt.Sprintf(" (selected by %s=%s)", v, e.Getenv(v))
	}
	return ""
}

// check finds the tool on PATH and reports the first line of its --version,
// which must be at least its min; one that is not its pin is a warning.
func (t tool) check(ctx context.Context, e Env) Result {
	path, found := t.find(ctx, e)
	if !found {
		if t.pin != "" {
			return problem(t.missing, t.name+" not found on PATH, and ProdCaptain has no copy", t.fix)
		}
		return problem(t.missing, t.name+" not found on PATH", t.fix)
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	// An agent CLI runs with its update-disabling setting, as every process
	// ProdCaptain starts from it does (ADR-015); its pin names it as one.
	var noUpdateEnv, noUpdateArgs []string
	if t.pin != "" {
		noUpdateEnv, noUpdateArgs = agentcli.NoUpdate(t.name)
	}
	cmd := exec.CommandContext(ctx, path, append(noUpdateArgs, "--version")...) // #nosec G204 -- a tool doctor checks
	cmd.Env = slices.Concat(os.Environ(), []string{"PATH=" + e.Getenv("PATH")}, noUpdateEnv)
	// A child the tool leaves running can hold its output open: past the
	// timeout, Output stops waiting for it after this delay.
	cmd.WaitDelay = versionWaitDelay
	out, err := cmd.Output()
	if err != nil {
		return problem(t.missing, fmt.Sprintf("%s found at %s%s, but %s --version failed: %v", t.name, path, t.selectedBy(e), t.name, err), t.fixFor(e))
	}
	version := ""
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			version = line
			break
		}
	}
	if version == "" {
		return problem(t.missing, fmt.Sprintf("%s found at %s%s, but %s --version printed no version", t.name, path, t.selectedBy(e), t.name), t.fixFor(e))
	}
	if t.min != "" && !atLeast(version, t.min) {
		return problem(t.missing, fmt.Sprintf("%s at %s is %q, and ProdCaptain needs %s %s or later", t.name, path, version, t.name, t.min),
			"upgrade "+t.name+" to "+t.min+" or later, "+strings.TrimPrefix(t.fix, "install "+t.name+" "))
	}
	res := Result{Status: StatusOK, Summary: fmt.Sprintf("%s at %s", version, path), Detail: map[string]string{"path": path, "version": version}}
	if t.pin != "" && versionToken.FindString(version) != t.pin {
		// Without an override, Resolve takes a pinned build, ProdCaptain's copy
		// or one on PATH, before this one: none was found.
		msg := fmt.Sprintf("no pinned build of %s %s found: a run launches %s at %s, which is %q", t.name, t.pin, t.name, path, version)
		if by := t.selectedBy(e); by != "" {
			msg = fmt.Sprintf("a run launches %s at %s%s, which is %q, not the pinned %s %s", t.name, path, by, version, t.name, t.pin)
		}
		warn := problem(StatusWarning, msg+". It still runs, but on that version a quota signal stops the run and never switches accounts", t.fixFor(e))
		warn.Detail = res.Detail
		return warn
	}
	return res
}

// LookPath finds an executable file called name in the folders of pathList.
// It reads the PATH given, not the process's, so a caller's environment
// decides.
func LookPath(name, pathList string) (string, bool) {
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
	importFix := "import a profile with prodcaptain profile import <earlier-profile.json>"
	var ids []string
	if e.Worktree != "" {
		p, err := profile.ForWorktree(e.Home, e.Worktree)
		if errors.Is(err, fs.ErrNotExist) {
			return Result{Status: StatusProblem, Summary: err.Error(), Problems: []Problem{ImportProblem(err.Error(), importFix+" for this checkout", e.Worktree, e.Getenv)}}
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

// checkLeak runs the leak check on the checkout of e.Dir when that checkout
// is ProdCaptain's own source, the only content the check scans. It is skipped
// only where that is confirmed not to be so; a checkout git or doctor cannot
// inspect is a problem with its fix.
func checkLeak(_ context.Context, e Env) Result {
	skipped := Result{Status: StatusSkipped, Summary: "the leak check scans only ProdCaptain's source checkout, and this folder is not one"}
	top, err := gitOutput(e.Dir, "", "rev-parse", "--show-toplevel")
	if err != nil {
		if noCheckout(e.Dir) {
			return skipped
		}
		return problem(StatusProblem, "the leak check could not inspect the checkout: "+err.Error(), fixFor(err, "make the checkout readable to git: git status in it must succeed"))
	}
	gomod := filepath.Join(strings.TrimSuffix(top, "\n"), "go.mod")
	isSource, err := declaresModule(gomod, sourceModule)
	if err != nil {
		return problem(StatusProblem, "the leak check could not read "+gomod+": "+err.Error(), fixFile)
	}
	if !isSource {
		return skipped
	}
	r := LeakCheck(LeakSources{Dir: e.Dir, Homes: LeakHomes(e.Home, e.Getenv("HOME"))})
	summary := fmt.Sprintf("%s (%d terms)", r.Status, r.Terms)
	var res Result
	switch r.Status {
	case LeakPass:
		res = ok(summary)
	case LeakFail:
		found := make([]string, len(r.Matches))
		for i, m := range r.Matches {
			found[i] = fmt.Sprintf("%s:%d (%s)", m.Path, m.Line, m.Source)
		}
		res = problem(StatusProblem, fmt.Sprintf("the leak check found project terms (%d matches): %s", len(r.Matches), strings.Join(found, ", ")), LeakFix)
	case LeakNotRun:
		res = problem(StatusWarning, "the leak check has no terms", LeakNotRunFix(e.Home))
	default:
		res = problem(StatusProblem, "the leak check could not scan: "+r.Error, r.Fix)
	}
	res.Summary, res.Detail = summary, r
	return res
}

// noCheckout reports whether dir is confirmed to be outside any git checkout:
// git is not told where one is, and neither dir nor any folder above it holds
// a .git. A .git that cannot be looked at confirms nothing. The folders above
// are those of dir's physical path, as git walks them, so a dir reached
// through a symbolic link is still found inside its checkout.
func noCheckout(dir string) bool {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" {
		return false
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return false
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return true
		}
		dir = parent
	}
}

// declaresModule reports whether the go.mod at path declares module. A
// missing go.mod declares none.
func declaresModule(path, module string) (bool, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the checkout's go.mod
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
			return strings.Trim(f[1], "\"`") == module, nil
		}
	}
	return false, nil
}

// SandboxCheck is the sandbox self-test's ID. doctor runs it, and so does
// every editing run at its start (ADR-014).
const SandboxCheck = "sandbox"

// sandboxBrokenFix is the fix for a boundary the self-test didn't show holds.
const sandboxBrokenFix = "checks can't run until every boundary holds: read the self-test's detail (prodcaptain doctor --json); a probe it calls inconclusive, such as the network probe with no network, needs running again where it can complete; " +
	"a boundary the sandbox let through is a ProdCaptain issue to report, with this macOS version and that detail (ADR-014)"

// checkSandbox is the sandbox self-test: it probes the check sandbox's six
// boundaries. A seatbelt that can't apply, or a boundary that didn't hold, is
// a problem, so checks never run unsandboxed: it fails closed.
func checkSandbox(ctx context.Context, e Env) Result {
	if e.GOOS != "darwin" {
		return Result{Status: StatusSkipped, Summary: "the check sandbox is macOS's seatbelt"}
	}
	selfTest := e.SandboxSelfTest
	if selfTest == nil {
		selfTest = func(ctx context.Context) ([]sandbox.Boundary, error) { return sandbox.SelfTest(ctx, sandbox.Exec) }
	}
	bounds, err := selfTest(ctx)
	if err != nil {
		return problem(StatusProblem, "the check sandbox can't run: "+err.Error(), sandbox.UnavailableFix)
	}
	var broken []string
	for _, b := range bounds {
		if !b.Held {
			broken = append(broken, b.Name)
		}
	}
	var res Result
	if len(broken) > 0 {
		res = problem(StatusProblem, "the check sandbox let through, or could not show it denies: "+strings.Join(broken, ", "), sandboxBrokenFix)
	} else {
		res = ok(fmt.Sprintf("the seatbelt holds its %d boundaries", len(bounds)))
	}
	res.Detail = bounds
	return res
}

// checkCleanWorktree: an edit run starts in a worktree with no changes, so
// its edits are its own.
func checkCleanWorktree(ctx context.Context, e Env) Result {
	dir := e.Worktree
	if dir == "" {
		dir = e.Dir
	}
	out, err := gitOutput(dir, "", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return problem(StatusProblem, "cannot read the worktree's status: "+err.Error(), "run it inside the project's git checkout")
	}
	paths := statusPaths(out)
	if len(paths) == 0 {
		return ok("the worktree has no changes")
	}
	msg := fmt.Sprintf("the worktree %s has %d changed or untracked paths", dir, len(paths))
	fix := "commit, stash or remove the changes git status lists in " + dir + ", then resume the run"
	m, f, save := keptChanges(ctx, e, dir)
	recoverable := false
	switch {
	case m != "":
		// A setup run's files keep their own fix, which saves them (#191).
		msg, fix = msg+m, f
	default:
		msg += ": " + strings.Join(paths, ", ")
		switch {
		case e.RunDir == "":
		case e.Lent != "":
			// Under a lent claim, the worktree is the milestone run's to
			// recover, once it has stopped (J3b.2).
			fix = fmt.Sprintf("once run %s has stopped, Recover its worktree (`%s`): it saves every staged, unstaged and untracked change, ignored files left alone, in its run folder, cleans the checkout and resumes it; "+
				"or commit, stash or remove them yourself, then resume run %s", e.Lent, runs.RecoverCommand(e.Lent), e.Lent)
		default:
			recoverable = true
			fix = fmt.Sprintf("Recover the worktree (`%s`): it saves every staged, unstaged and untracked change, ignored files left alone, in the folder of the run that left them, or of this run, cleans the checkout and resumes the run; "+
				"or commit, stash or remove them yourself, then resume the run", runs.RecoverCommand(filepath.Base(e.RunDir)))
		}
	}
	res := problem(StatusProblem, msg, fix)
	res.Problems[0].OtherRun = save
	res.Problems[0].Recover = recoverable
	return res
}

// statusPaths are the paths `git status --porcelain=v1 -z` lists, each with
// what changed in it: staged, unstaged or untracked.
func statusPaths(out string) []string {
	var paths []string
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) < 4 {
			continue
		}
		x, y, path := entry[0], entry[1], entry[3:]
		var kinds []string
		switch {
		case x == '?':
			kinds = []string{"untracked"}
		default:
			if x != ' ' {
				kinds = append(kinds, "staged")
			}
			if y != ' ' {
				kinds = append(kinds, "unstaged")
			}
		}
		paths = append(paths, path+" ("+strings.Join(kinds, " and ")+")")
	}
	return paths
}

// keptChanges says which of the worktree's uncommitted paths are a
// completed setup run's own files, the contracts it approved among them, or
// approved contract documents (#191): the message's addition, which names
// them, and the fix, which saves or commits them and never removes them,
// with the other paths' fix as before. Both are "" when none is.
//
// The fix's steps are in the order they work in: save-contracts refuses a
// file changed since the setup run wrote it, and any other uncommitted path,
// so those come first. save says that the fix is a save-contracts run. It is
// not when two setup runs left files, as each save would refuse the other's,
// nor under a claim another run lent this one, which that save would wait for:
// the operator commits them. Nor is it before git fetched the base branch the
// save starts from.
func keptChanges(ctx context.Context, e Env, dir string) (msg, fix string, save bool) {
	git := gitx.Repo{Dir: dir, Env: append(childEnv(e), "LC_ALL=C")}
	changed, err := onboarding.Dirty(ctx, git)
	if err != nil || len(changed) == 0 {
		return "", "", false
	}
	kept := map[string]bool{}
	var msgs, steps, edited, unsaved, putBack, saves, fetch []string
	var recorded map[string]string
	setup := ""
	// Why the operator commits the files, when no save can take them.
	byHand, again := "", "; then resume the run"
	if e.Lent != "" {
		again = "; then resume run " + e.Lent
		byHand = "as run " + e.Lent + " holds the worktree, which Save the contracts needs"
	}
	base := ""
	type left struct {
		runs.Info
		files   onboarding.Files
		pending onboarding.Pending
	}
	var setups []left
	all, _ := runs.List(e.Home)
	for _, r := range all {
		if r.Status != runs.Completed || !profile.SameFolder(r.Worktree, dir) {
			continue
		}
		f, ok, err := onboarding.ReadFiles(r.Dir)
		if err != nil || !ok {
			continue
		}
		p, err := onboarding.PendingOf(ctx, git, f)
		if err != nil {
			// Still that run's files, which are never to be removed.
			p = onboarding.Pending{Uncommitted: slices.DeleteFunc(f.Paths(), func(path string) bool { return !slices.Contains(changed, path) })}
			if len(p.Uncommitted) > 0 {
				byHand = "as git can't tell which of them are saved: " + err.Error()
			}
		}
		for _, path := range p.Uncommitted {
			kept[path] = true
		}
		setups = append(setups, left{r, f, p})
	}
	for _, r := range setups {
		p, f := r.pending, r.files
		// A path another setup run left as it is now is that run's.
		p.Changed = slices.DeleteFunc(p.Changed, func(path string) bool { return kept[path] })
		if len(p.Uncommitted) == 0 && len(p.Changed) == 0 {
			continue
		}
		var m string
		if len(p.Uncommitted) > 0 {
			m = fmt.Sprintf("%s are what run %s (%s) wrote and left uncommitted, the contracts approved at its gate among them",
				strings.Join(p.Uncommitted, ", "), r.ID, r.Workflow)
		}
		if len(p.Changed) > 0 {
			if m != "" {
				m += "; "
			}
			m += fmt.Sprintf("%s, which run %s (%s) left uncommitted too, changed since it wrote them", strings.Join(p.Changed, ", "), r.ID, r.Workflow)
			for _, path := range p.Changed {
				kept[path] = true
			}
			command, lost, blocking := f.PutBack(ctx, git, p.Changed)
			putBack = append(putBack, p.Changed...)
			if len(blocking) > 0 {
				edited = append(edited, deliver.BlockingStep(blocking))
			}
			edited = append(edited, fmt.Sprintf("put back run %s's version of %s with `%s`, once you have kept any edit you need", r.ID, strings.Join(p.Changed, ", "), command))
			if len(lost) > 0 && byHand == "" {
				byHand = fmt.Sprintf("as git doesn't hold the version of %s run %s wrote, which Save the contracts needs", strings.Join(lost, ", "), r.ID)
			}
		}
		msgs = append(msgs, m)
		unsaved = append(append(unsaved, p.Uncommitted...), p.Changed...)
		base, setup, recorded = f.BaseBranch, r.ID, f.Blobs()
		if step := fmt.Sprintf("fetch %s, which git never did here, with `git fetch origin +refs/heads/%s:refs/remotes/origin/%s`", base, base, base); p.Unfetched && !slices.Contains(fetch, step) {
			fetch = append(fetch, step)
		}
		saves = append(saves, fmt.Sprintf("save the files with Save the contracts on run %s's screen (`prodcaptain run %s run=%s`), which opens a pull request with exactly those files and keeps their approval, or commit them yourself and open one",
			r.ID, onboarding.SaveWorkflow, r.ID))
	}
	if len(saves) > 1 && byHand == "" {
		byHand = "as Save the contracts takes the files of one run only"
	}
	save = len(saves) == 1 && byHand == ""
	if save {
		steps = append(steps, edited...)
	}
	if p, err := runProfile(e); err == nil && e.RunDir != "" {
		// Only the project's own contracts are in this worktree.
		if pr, err := p.Project(); err == nil && pr.ContractsProject == "" {
			if schemas, err := handoff.Content(e.RunDir); err == nil {
				var approved []string
				for _, d := range contract.ReadDocuments(ctx, git, schemas, contract.ApprovalsDir(e.Home, p.ID), dir, pr) {
					if d.State == contract.StateApproved && slices.Contains(changed, d.Path) && !kept[d.Path] {
						approved = append(approved, d.Path)
						kept[d.Path] = true
					}
				}
				if len(approved) > 0 {
					msgs = append(msgs, strings.Join(approved, ", ")+" are approved contract documents, not committed yet")
					commit := "commit " + strings.Join(approved, ", ") + " as approved, unchanged"
					if len(saves) > 0 {
						// A commit on the base branch would keep the checkout
						// from coming up to date once the save is merged.
						commit += ", on a branch of their own, never on " + base + ", open a pull request with them, and come back here with `git switch -`"
					}
					steps = append(steps, commit+": their approval stays; don't remove them")
				}
			}
		}
	}
	if len(msgs) == 0 {
		return "", "", false
	}
	var others []string
	for _, path := range changed {
		if !kept[path] {
			others = append(others, path)
		}
	}
	if len(others) > 0 {
		msgs = append(msgs, "the other changes are "+strings.Join(others, ", "))
		other := "commit, stash or remove the other changes, " + strings.Join(others, ", ")
		if len(saves) > 0 {
			// A commit on the base branch would keep the checkout from
			// coming up to date once the save is merged.
			other = "commit the other changes, " + strings.Join(others, ", ") + ", on a branch of their own, never on " + base + ", or stash or remove them"
		}
		steps = append(steps, other)
	}
	if len(fetch) > 0 {
		// What the save would meet is known only then.
		return ": " + strings.Join(msgs, "; "), strings.Join(fetch, "; then ") + again + ", which says how to save the files; never remove them, they are a setup run's result", false
	}
	if save {
		// What the save's deliver.branch would refuse is cleared first.
		block, err := deliver.SaveBlock(ctx, git, onboarding.SaveBranch(setup), base, unsaved, putBack, recorded)
		if err != nil {
			save, byHand = false, "as git can't tell whether Save the contracts could take them: "+err.Error()
		} else {
			if block != nil {
				steps = append(steps, strings.Join(block.Steps, "; then ")+", as "+block.Reason)
			}
			steps = append(steps, saves[0])
		}
	}
	if len(saves) > 0 && !save {
		steps = append(steps, "commit "+strings.Join(unsaved, ", ")+" yourself, on a branch of their own, and open a pull request, "+byHand)
	}
	if len(saves) > 0 {
		update, err := deliver.UpdateStep(ctx, git, base)
		if err != nil {
			update = "bring the checkout up to date with origin/" + base
		}
		steps = append(steps, fmt.Sprintf("merge that pull request into %s, and %s; never remove the files, they are a setup run's result", base, update))
	}
	return ": " + strings.Join(msgs, "; "), strings.Join(steps, "; then ") + again, save
}
