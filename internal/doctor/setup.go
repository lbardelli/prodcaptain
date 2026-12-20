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
	"strings"

	"prodcaptain"
	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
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
// api_keys check. An account the accounts check refuses, or whose CLI isn't
// installed, is not run: those checks report it.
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
		executable, found := tool{name: a.Provider}.executable(e)
		switch {
		case a.N > 1 && !agentcli.MultiAccount(a.Provider):
			d.Status, d.Detail = StatusSkipped, "refused until the pinned CLI is qualified for several accounts: the accounts check reports it"
		case !found:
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
			status := selection.RunStatusWith(map[string]string{a.Provider: executable})
			_, err := selection.CheckBillingOn(ctx, a.Provider, env, a.Env(), api, status)
			var be *selection.BillingError
			switch {
			case errors.As(err, &be):
				d.Status, d.Detail = StatusProblem, be.Reason
				res.Problems = append(res.Problems, Problem{Message: name + ": " + be.Reason, Fix: fmt.Sprintf("prodcaptain account login %s %d", a.Provider, a.N)})
			case err != nil:
				d.Status, d.Detail = StatusProblem, err.Error()
				res.Problems = append(res.Problems, Problem{Message: name + ": " + err.Error(), Fix: InstallCLIFix(a.Provider)})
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

// executable is the agent CLI a status command runs, as agentcli.Executable
// finds it, and whether there is one: an override, ProdCaptain's copy, or the
// CLI on PATH.
func (t tool) executable(e Env) (string, bool) {
	path := agentcli.Executable(t.name, e.Getenv)
	if path != t.name {
		return path, true
	}
	return lookPath(t.name, e.Getenv("PATH"))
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
	return problem(StatusWarning,
		"API-billing variables are set: "+strings.Join(set, ", ")+". Every agent launch refuses them, unless the project's profile sets billing.allow_api_billing",
		"unset "+strings.Join(set, " ")+" to run on your subscriptions, or set billing.allow_api_billing in the profile of each project that may bill the API")
}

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
	front := frontMatter(text)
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
		p := path.Join(dir, r.Path)
		if path.IsAbs(r.Path) || !strings.HasPrefix(p, "skills/") {
			out = append(out, fmt.Sprintf("it requires %s, which is outside the shipped skills", r.Path))
			continue
		}
		if _, err := fs.Stat(content, p); err != nil {
			out = append(out, fmt.Sprintf("it requires %s, and %s is not shipped", r.Path, p))
		}
	}
	return out
}

// frontMatter is the top-level "key: value" lines of a SKILL.md's front
// matter, each value unquoted. Nested and list lines are left out.
func frontMatter(text []byte) map[string]string {
	out := map[string]string{}
	rest, ok := strings.CutPrefix(strings.ReplaceAll(string(text), "\r\n", "\n"), "---\n")
	if !ok {
		return out
	}
	front, _, _ := strings.Cut(rest, "\n---")
	for _, line := range strings.Split(front, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-' {
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			out[k] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return out
}

// checkProfileDocs: each contract document a valid profile names by role
// exists in its worktree. A missing one is a warning: a project being set up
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
			if _, err := os.Stat(filepath.Join(p.Worktree, filepath.FromSlash(d.Path))); err != nil {
				res.Problems = append(res.Problems, Problem{
					Message: fmt.Sprintf("profile %s: its %s document %s is missing from %s", p.ID, d.Role, d.Path, p.Worktree),
					Fix:     fmt.Sprintf("restore %s in %s, or correct its path under context.docs in %s", d.Path, p.Worktree, p.Path),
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
