package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"prodcaptain"
	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/install"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// The IDs of the setup checks J1.2 adds to the tools: ProdCaptain's unused CLI
// copies, each account's sign-in and billing, the API-billing variables, the
// shipped skills and the profiles' contract documents.
const (
	UnusedCLIsCheck  = "cli.unused"
	SignInCheck      = "accounts.signin"
	APIKeysCheck     = "api_keys"
	SkillsCheck      = "skills"
	ProfileDocsCheck = "profiles.documents"
	// NewProjectCheck is New project's prerequisite (J8.1), which only a
	// workflow's prerequisites run.
	NewProjectCheck = "project.new"
)

// PruneFix deletes the copies no pin and no unfinished run uses.
const PruneFix = "prodcaptain install-cli --prune"

// rebuildSkillsFix replaces the shipped skills, which only a build changes.
const rebuildSkillsFix = "rebuild prodcaptain from a clean checkout of its source: go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain"

// environ is the whole environment e describes: e.Environ, else the process's.
func environ(e Env) []string {
	if e.Environ != nil {
		return e.Environ()
	}
	return os.Environ()
}

// checkUnusedCLIs lists the version folders under ProdCaptain's cli/ that no
// current pin and no unfinished run uses: install-cli --prune deletes them.
// They refuse nothing, so they are a warning.
func checkUnusedCLIs(_ context.Context, e Env) Result {
	cli := agentcli.CLIDir(e.Home)
	keep, err := install.InUse(e.Home)
	var dirs []string
	if err == nil {
		dirs, err = install.Unused(e.Home, keep)
	}
	var bad *install.BadPinsError
	if errors.As(err, &bad) {
		// A running run can't be abandoned: stop it first, and the next
		// doctor gives abandon.
		msg, fix := ". The run can't be resumed without its pins", []string{"abandon", bad.Run}
		if bad.Running {
			msg, fix = ". The run can't be resumed without its pins, and it is running: stop it, then abandon it", []string{"stop", bad.Run}
		}
		summary := "couldn't list the unused copies under " + cli + ": " + bad.Error() + msg
		return Result{Status: StatusWarning, Summary: summary, Problems: []Problem{commandProblem(summary, fix...)}}
	}
	if err != nil {
		return problem(StatusWarning, "couldn't list the unused copies under "+cli+": "+err.Error(),
			"make "+cli+" and "+runs.RunsDir(e.Home)+" readable, as the error names")
	}
	if len(dirs) == 0 {
		return ok("no copy under " + cli + " is unused")
	}
	res := problem(StatusWarning, fmt.Sprintf("%d copies under %s that no pin and no unfinished run uses: %s", len(dirs), cli, strings.Join(dirs, ", ")), PruneFix)
	res.Detail = dirs
	return res
}

// signInDetail is one account's sign-in, as its CLI reports it.
type signInDetail struct {
	Provider string `json:"provider"`
	N        int    `json:"n"`
	Billing  string `json:"billing"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
}

// checkSignIns runs each account's sign-in status command, with that
// account's folder variable, as the billing check before every launch does
// (P9): a subscription account must be signed in with its subscription, an
// API-billed one signed in at all. The API-billing variables are left to the
// api_keys check. Each runs on the CLI a run launches (agentcli.Resolve), the
// one tool.<provider> reports. An account the accounts check refuses, or
// whose CLI isn't installed, is not run: those checks report it.
func checkSignIns(ctx context.Context, e Env) Result {
	all, err := accounts.Load(e.Home)
	if err != nil {
		return Result{Status: StatusSkipped, Summary: "not run, as the account registry can't be read: the accounts check reports it"}
	}
	res := Result{Status: StatusOK}
	var details []signInDetail
	var parts []string
	for _, a := range all {
		d := signInDetail{Provider: a.Provider, N: a.N, Billing: a.Billing}
		if d.Billing == "" {
			d.Billing = accounts.BillingSubscription
		}
		name := fmt.Sprintf("%s %d", a.Provider, a.N)
		// The build's fixes are its tool check's: the pinned install, or
		// unsetting the override that selects it.
		cli := tool{name: a.Provider, pin: agentcli.Pins[a.Provider].Version, fix: InstallCLIFix(a.Provider)}
		resolved, resolveErr := agentcli.Resolve(ctx, a.Provider, e.Getenv)
		// A build problem's fix changes the CLI a run launches: the override's
		// or the pinned install's (cli.fixFor), or, for ProdCaptain's own copy,
		// which install-cli takes as installed while its install.json is
		// there, that record removed first, so install-cli replaces it.
		buildFix, buildAt := cli.fixFor(e), cli.selectedBy(e)
		if resolveErr == nil && resolved.Source == agentcli.SourceProdCaptain {
			record := filepath.Join(agentcli.VersionDir(agentcli.Home(e.Getenv), a.Provider, cli.pin), agentcli.InstallFile)
			buildFix = "rm " + shellQuote(record) + " && " + InstallCLIFix(a.Provider)
			buildAt = " (ProdCaptain's copy at " + resolved.Path + ")"
		}
		switch {
		case a.N > 1 && !agentcli.MultiAccount(a.Provider):
			d.Status, d.Detail = StatusSkipped, "refused until the pinned CLI is qualified for several accounts: the accounts check reports it"
		case resolveErr != nil:
			d.Status, d.Detail = StatusSkipped, a.Provider+" is not installed: tool."+a.Provider+" reports it"
		default:
			api := d.Billing == accounts.BillingAPI
			env := environ(e)
			if !api {
				// Only the sign-in is checked here: the api_keys check
				// reports a set API-billing variable.
				env = selection.CleanEnv(env, false)
			}
			env = append(env, "PATH="+e.Getenv("PATH"), "HOME="+e.Getenv("HOME"))
			status := selection.RunStatusWith(map[string]string{a.Provider: resolved.Path})
			_, err := selection.CheckBillingOn(ctx, a.Provider, env, a.Env(), api, status)
			var be *selection.BillingError
			switch {
			case errors.As(err, &be):
				// Signing in fixes only a sign-in the CLI reported; a CLI
				// that gives no status document needs the pinned build.
				p := commandProblem(name+": "+be.Reason, "account", "login", a.Provider, strconv.Itoa(a.N))
				if be.NoStatus {
					// A build problem: name what selects the build.
					p = Problem{Message: name + buildAt + ": " + be.Reason, Fix: buildFix}
				}
				d.Status, d.Detail = StatusProblem, be.Reason
				res.Problems = append(res.Problems, p)
			case err != nil:
				d.Status, d.Detail = StatusProblem, err.Error()
				res.Problems = append(res.Problems, Problem{Message: name + buildAt + ": " + err.Error(), Fix: buildFix})
			default:
				d.Status = StatusOK
			}
		}
		details = append(details, d)
		parts = append(parts, name+": "+map[string]string{StatusOK: "signed in (" + d.Billing + ")", StatusProblem: "not signed in", StatusSkipped: "not checked"}[d.Status])
	}
	if len(res.Problems) > 0 {
		res.Status = StatusProblem
	}
	res.Summary = strings.Join(parts, "; ")
	res.Detail = details
	return res
}

// checkAPIKeys reports the API-billing variables that are set: every agent
// launch refuses them, unless the project's profile sets
// billing.allow_api_billing (P9). Whether a project allows it is the
// project's choice, so doctor warns.
func checkAPIKeys(_ context.Context, e Env) Result {
	set := selection.BillingVars(environ(e))
	if len(set) == 0 {
		return ok("no API-billing variable is set")
	}
	// unset is a shell command only for names that are shell identifiers. A
	// name another launcher set that isn't one can't be unset in a shell, and
	// is never pasted as shell syntax: the one fix then names every variable.
	fix := "unset " + strings.Join(set, " ")
	if slices.ContainsFunc(set, func(n string) bool { return !shellName.MatchString(n) }) {
		quoted := make([]string, len(set))
		for i, n := range set {
			quoted[i] = fmt.Sprintf("%q", n)
		}
		fix = "remove " + strings.Join(quoted, ", ") + " from the environment that launches prodcaptain"
	}
	return problem(StatusWarning,
		"API-billing variables are set: "+strings.Join(set, ", ")+". Every agent launch refuses them, unless the project's profile sets billing.allow_api_billing, which a project that may bill the API sets instead of unsetting them",
		fix)
}

// shellName is a POSIX shell variable name, which unset takes.
var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// skillVersion is a skill's version: X.Y.Z.
var skillVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// checkSkills checks the skills the binary ships, which every run snapshots:
// each folder has a SKILL.md whose front matter names it and gives an X.Y.Z
// version, and every file its requires list doesn't mark optional is
// shipped. A required path is relative to the skill's folder, and must stay
// among the shipped skills.
func checkSkills(_ context.Context, e Env) Result {
	content := e.Content
	if content == nil {
		content = prodcaptain.Content
	}
	entries, err := fs.ReadDir(content, "skills")
	if err != nil {
		return problem(StatusProblem, "the shipped skills can't be read: "+err.Error(), rebuildSkillsFix)
	}
	res := Result{Status: StatusOK}
	n := 0
	for _, en := range entries {
		if !en.IsDir() {
			continue
		}
		n++
		for _, msg := range skillProblems(content, en.Name()) {
			res.Problems = append(res.Problems, Problem{Message: "skill " + en.Name() + ": " + msg, Fix: rebuildSkillsFix})
		}
	}
	if len(res.Problems) > 0 {
		res.Status = StatusProblem
		res.Summary = fmt.Sprintf("%d problems in the %d shipped skills", len(res.Problems), n)
	} else {
		res.Summary = fmt.Sprintf("%d shipped skills, each with its name, version and required files", n)
	}
	return res
}

// skillProblems is what is wrong with the shipped skill in skills/name.
func skillProblems(content fs.FS, name string) []string {
	dir := path.Join("skills", name)
	text, err := fs.ReadFile(content, path.Join(dir, "SKILL.md"))
	if err != nil {
		return []string{"no SKILL.md: " + err.Error()}
	}
	var out []string
	front, closed := frontMatter(text)
	if !closed {
		// Without both delimiters, nothing in it can be read.
		return []string{"its SKILL.md has no front matter between two --- lines"}
	}
	if front["name"] != name {
		out = append(out, fmt.Sprintf("its front matter names %q, not its folder's name %q", front["name"], name))
	}
	if !skillVersion.MatchString(front["version"]) {
		out = append(out, fmt.Sprintf("its front matter's version is %q, not X.Y.Z", front["version"]))
	}
	reqs, err := prompt.Requires(text)
	if err != nil {
		return append(out, err.Error())
	}
	for _, r := range reqs {
		if r.Optional {
			continue
		}
		if strings.TrimSpace(r.Path) == "" {
			out = append(out, "it requires an empty path")
			continue
		}
		p := path.Join(dir, r.Path)
		if path.IsAbs(r.Path) || !strings.HasPrefix(p, "skills/") {
			out = append(out, fmt.Sprintf("it requires %s, which is outside the shipped skills", r.Path))
			continue
		}
		if info, err := fs.Stat(content, p); err != nil || !info.Mode().IsRegular() {
			out = append(out, fmt.Sprintf("it requires %s, and %s is not shipped as a file", r.Path, p))
		}
	}
	return out
}

// frontMatter is the top-level "key: value" lines of a SKILL.md's front
// matter (prompt.FrontMatter), each value unquoted, and whether the front
// matter is closed. Nested and list lines are left out.
func frontMatter(text []byte) (map[string]string, bool) {
	out := map[string]string{}
	front, ok := prompt.FrontMatter(text)
	if !ok {
		return out, false
	}
	for _, line := range strings.Split(front, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-' {
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			out[k] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return out, true
}

// checkProfileDocs: each contract document a valid profile names by role
// exists in its worktree, as a folder for the adr_dir role and a file for
// every other. A missing one is a warning: a project being set up
// writes its documents as it goes. A profile the profiles check finds a
// problem with is left to it. With e.Worktree set, only the profile naming
// that checkout is read.
func checkProfileDocs(_ context.Context, e Env) Result {
	var ps []*profile.Profile
	if e.Worktree != "" {
		if p, err := profile.ForWorktree(e.Home, e.Worktree); err == nil {
			ps = append(ps, p)
		}
	} else {
		entries, _ := os.ReadDir(filepath.Join(e.Home, "projects"))
		for _, en := range entries {
			if id, isProfile := strings.CutSuffix(en.Name(), ".json"); isProfile && !en.IsDir() {
				if p, err := profile.Load(e.Home, id); err == nil {
					ps = append(ps, p)
				}
			}
		}
	}
	res := Result{Status: StatusOK}
	docs := 0
	for _, p := range ps {
		pr, err := p.Project()
		if err != nil {
			continue
		}
		if info, err := os.Stat(p.Worktree); err != nil || !info.IsDir() {
			continue
		}
		for _, d := range pr.Docs {
			docs++
			if why := docMissing(p.Worktree, d); why != "" {
				res.Problems = append(res.Problems, Problem{
					Message: fmt.Sprintf("profile %s: its %s document %s %s %s; if the path is wrong, correct it under context.docs in %s", p.ID, d.Role, d.Path, why, p.Worktree, p.Path),
					Fix:     fmt.Sprintf("restore %s in %s", d.Path, p.Worktree),
				})
			}
		}
	}
	if len(res.Problems) > 0 {
		res.Status = StatusWarning
		res.Summary = fmt.Sprintf("%d of %d contract documents are missing", len(res.Problems), docs)
	} else {
		res.Summary = fmt.Sprintf("%d contract documents in %d profiles, each present", docs, len(ps))
	}
	return res
}

// checkNewProject is New project's prerequisite (J8.1): the checkout the
// workflow starts in, or the folder doctor runs in, is a git checkout with a
// commit that no profile names (guard.NewProject). Missing contract documents
// never decide it. A problem disables New project, naming the prerequisite
// that failed and its fix.
func checkNewProject(ctx context.Context, e Env) Result {
	dir := e.Worktree
	if dir == "" {
		dir = e.Dir
	}
	if dir == "" {
		dir = "."
	}
	top, problems := guard.NewProject(ctx, e.Home, dir)
	if len(problems) == 0 {
		return Result{Status: StatusOK, Summary: top + " is a git checkout with a commit, which no profile names", Problems: []Problem{}}
	}
	res := Result{Status: StatusProblem, Summary: problems[0].Message}
	for _, p := range problems {
		res.Problems = append(res.Problems, Problem{Message: p.Message, Fix: p.Fix})
	}
	return res
}

// docMissing says why the document d is not present in worktree, or "" when
// it is: an adr_dir role's path is a folder (profile.Doc), any other a file.
// An adr_dir folder that doesn't exist is no ADR yet (#191): it comes with
// the first one.
func docMissing(worktree string, d profile.Doc) string {
	info, err := os.Stat(filepath.Join(worktree, filepath.FromSlash(d.Path)))
	switch {
	case err != nil && d.Role == "adr_dir" && errors.Is(err, fs.ErrNotExist):
		return ""
	case err != nil:
		return "is missing from"
	case d.Role == "adr_dir" && !info.IsDir():
		return "is not a folder in"
	case d.Role != "adr_dir" && !info.Mode().IsRegular():
		return "is not a file in"
	}
	return ""
}

// shellQuote is s as one POSIX shell word, so a fix the operator pastes acts
// on exactly that path, whatever characters ProdCaptain's home has.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
