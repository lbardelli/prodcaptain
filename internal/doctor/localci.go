package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os/exec"
	"strings"

	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
)

// LocalCICheck is the check that each project in Local CI has a repository set
// up to honour it (J1.6, J3.1; ADR-029). The setting changes no setting of
// the repository: this check only reads whether the operator's one-time
// setup is done, and names what is missing.
const LocalCICheck = "ci.local"

// checkLocalCI: a run that pinned Local CI, or under doctor each project whose
// next run would pin it, needs its repository to honour it:
//
//   - the Actions variable profile.LocalCIVariable set to local, which the
//     workflow reads to leave the jobs ProdCaptain ran on the Mac to it;
//   - a workflow on origin/<base> that reads the commit status
//     profile.LocalCIContext, so the base branch's required check passes only
//     on a passing local result for the pull request's head.
//
// Each missing one is a problem, with what to set up. No ruleset on the base
// branch that requires a status check is a warning: GitHub then holds no
// merge for a missing local result, and only the readiness comment does.
// Under doctor, a project on GitHub-hosted CI is not checked, and reads
// nothing; a run pinned to it is checked by checkHostedRun.
func checkLocalCI(ctx context.Context, e Env) Result {
	var local []*profile.Profile
	if e.RunDir != "" {
		// A run with no pins posts no local result, as deliver.push and
		// review.readiness read the same pins.
		pins, err := profile.ReadPins(e.RunDir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return problem(StatusProblem, "cannot read the run's pins: "+err.Error(), "start the run again")
		}
		if pins.Effective().CIMode() != profile.CILocal {
			if err != nil {
				return Result{Status: StatusSkipped, Summary: "this run uses GitHub-hosted CI"}
			}
			return checkHostedRun(ctx, e)
		}
		p, err := runProfile(e)
		if err != nil {
			return problem(StatusProblem, err.Error(), "import a profile for this checkout with prodcaptain profile import <oldfactory-profile.json>")
		}
		local = append(local, p)
	} else {
		list, stop := projectProfiles(e)
		if stop != nil {
			return *stop
		}
		settings, err := profile.LoadSettings(e.Home)
		if err != nil {
			return problem(StatusProblem, err.Error(), "correct the settings file the error names")
		}
		for _, p := range list {
			if merged, _, _ := profile.Explain(p.Layer, settings); merged.CI.Mode == profile.CILocal {
				local = append(local, p)
			}
		}
	}
	if len(local) == 0 {
		return Result{Status: StatusSkipped, Summary: "no project uses Local CI"}
	}
	res := Result{Status: StatusOK, Problems: []Problem{}}
	var warnings []Problem
	var ready []string
	for _, p := range local {
		problems, warned := localCISetup(ctx, e, p)
		res.Problems = append(res.Problems, problems...)
		warnings = append(warnings, warned...)
		if len(problems) == 0 {
			ready = append(ready, p.ID)
		}
	}
	switch {
	case len(res.Problems) > 0:
		res.Status = StatusProblem
		res.Summary = fmt.Sprintf("%d Local CI setup problems", len(res.Problems))
	case len(warnings) > 0:
		res.Status, res.Problems = StatusWarning, warnings
		res.Summary = "Local CI is set up for " + strings.Join(ready, ", ") + ", with a warning"
	default:
		res.Summary = "Local CI is set up for " + strings.Join(ready, ", ")
	}
	return res
}

// checkHostedRun: a run pinned to GitHub-hosted CI needs its repository's
// hosted workflow to run every job. With the Actions variable
// profile.LocalCIVariable set to local, the workflow skips the jobs Local CI
// leaves to the Mac on the project's own pull requests, and its gate fails
// for want of a local result the run never posts. That is a warning, naming
// the variable and the fix. A variable the check can't read refuses nothing:
// the run is on the repository's default.
func checkHostedRun(ctx context.Context, e Env) Result {
	hosted := Result{Status: StatusSkipped, Summary: "this run uses GitHub-hosted CI"}
	p, err := runProfile(e)
	if err != nil {
		return hosted
	}
	repo, _, err := p.GitHub()
	if err != nil || repo == "" {
		return hosted
	}
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}
	data, err := gh.Read(ctx, "variable", "list", "--repo", repo, "--json", "name,value")
	var vars []variable
	if err == nil {
		err = json.Unmarshal(data, &vars)
	}
	if err != nil {
		return hosted
	}
	if !hasVariable(vars, profile.LocalCIVariable, profile.CILocal) {
		return Result{Status: StatusOK, Summary: "this run uses GitHub-hosted CI, as " + repo + "'s workflow does", Problems: []Problem{}}
	}
	return Result{Status: StatusWarning, Summary: "this run uses GitHub-hosted CI, and " + repo + " is set up for Local CI", Problems: []Problem{{
		Message: fmt.Sprintf("project %s: this run uses GitHub-hosted CI, but the Actions variable %s of %s is %s, so its hosted workflow skips the jobs Local CI leaves to the Mac on the project's own pull requests, and its gate fails for want of a local result", p.ID, profile.LocalCIVariable, repo, profile.CILocal),
		Fix:     fmt.Sprintf("choose Local CI for the project with prodcaptain profile set ci.mode %s, then start a new run; or delete the variable with gh variable delete %s --repo %s", profile.CILocal, profile.LocalCIVariable, repo),
	}}}
}

// localCISetup is what p's repository lacks to honour Local CI: problems, and
// warnings that refuse nothing.
func localCISetup(ctx context.Context, e Env, p *profile.Profile) (problems, warnings []Problem) {
	name := "project " + p.ID + ": "
	repo, base, err := p.GitHub()
	if err == nil && (repo == "" || base == "") {
		err = fmt.Errorf("the profile %s has no github.repo or no github.base_branch", p.Path)
	}
	if err != nil {
		return []Problem{{Message: name + err.Error(), Fix: "set github.repo and github.base_branch in " + p.Path}}, nil
	}
	guide := "the user guide's Local CI setup"
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}

	data, err := gh.Read(ctx, "variable", "list", "--repo", repo, "--json", "name,value")
	var vars []variable
	if err == nil {
		err = json.Unmarshal(data, &vars)
	}
	switch {
	case err != nil:
		problems = append(problems, Problem{Message: fmt.Sprintf("%scannot read the Actions variables of %s: %v", name, repo, err),
			Fix: fmt.Sprintf("check gh's access with gh variable list --repo %s", repo)})
	case !hasVariable(vars, profile.LocalCIVariable, profile.CILocal):
		problems = append(problems, Problem{
			Message: fmt.Sprintf("%sthe Actions variable %s of %s is not %s, so its hosted workflow runs every job on the project's pull requests", name, profile.LocalCIVariable, repo, profile.CILocal),
			Fix:     fmt.Sprintf("as %s says, set it with gh variable set %s --repo %s --body %s; or choose GitHub-hosted CI for the project", guide, profile.LocalCIVariable, repo, profile.CILocal),
		})
	}

	switch found, err := workflowReads(p.Worktree, base, profile.LocalCIContext); {
	case err != nil:
		problems = append(problems, Problem{Message: fmt.Sprintf("%scannot read the workflows of origin/%s: %v", name, base, err),
			Fix: "fetch it with git fetch origin " + base + " in " + p.Worktree})
	case !found:
		problems = append(problems, Problem{
			Message: fmt.Sprintf("%sno workflow on origin/%s reads ProdCaptain's local result, the commit status %s, so the base branch's checks can't accept it", name, base, profile.LocalCIContext),
			Fix:     fmt.Sprintf("add the Local CI gate to the repository's workflow as %s shows, merge it into %s, then git fetch origin %s", guide, base, base),
		})
	}

	data, err = gh.Read(ctx, "api", "repos/"+repo+"/rules/branches/"+url.PathEscape(base))
	var rules []branchRule
	if err == nil {
		err = json.Unmarshal(data, &rules)
	}
	switch {
	case err != nil:
		problems = append(problems, Problem{Message: fmt.Sprintf("%scannot read the rules of %s's branch %s: %v", name, repo, base, err),
			Fix: fmt.Sprintf("check gh's access with gh api repos/%s/rules/branches/%s", repo, url.PathEscape(base))})
	case !hasRule(rules, "required_status_checks"):
		warnings = append(warnings, Problem{
			Message: fmt.Sprintf("%sno ruleset of %s requires a status check on %s, so GitHub doesn't hold a merge whose head has no passing local result", name, repo, base),
			Fix:     "require the check of the workflow's gate job on " + base + ", as " + guide + " shows",
		})
	}
	return problems, warnings
}

// variable is an Actions variable of a repository, as gh variable list gives it.
type variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// hasVariable reports whether vars hold name, whose case GitHub ignores, with
// the value value.
func hasVariable(vars []variable, name, value string) bool {
	for _, v := range vars {
		if strings.EqualFold(v.Name, name) {
			return v.Value == value
		}
	}
	return false
}

// branchRule is a rule that applies to a branch, as GitHub's rules API gives it.
type branchRule struct {
	Type string `json:"type"`
}

func hasRule(rules []branchRule, kind string) bool {
	for _, r := range rules {
		if r.Type == kind {
			return true
		}
	}
	return false
}

// workflowReads reports whether a workflow file on origin/<base> in the
// checkout dir names text, as git last fetched it.
func workflowReads(dir, base, text string) (bool, error) {
	cmd := gitCommand(dir, "", "grep", "-q", "-F", "-e", text, "refs/remotes/origin/"+base, "--", ".github/workflows")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0:
		return false, nil
	}
	return false, gitError("grep", stderr.String(), err)
}
