package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
)

// LocalCICheck is the check that each project in Local CI has a repository set
// up to honour it (J1.6, J3.1; ADR-029). The setting changes no setting of
// the repository: this check only reads whether the operator's one-time
// setup is done, and names what is missing.
const LocalCICheck = "ci.local"

// checkLocalCI: a run that pinned Local CI, or under doctor each project whose
// next run would pin it, needs its repository to honour it, as
// RepositorySteps reads it. Each missing step is a problem, with what to set
// up; a warning refuses nothing. Under doctor, a project on GitHub-hosted CI
// is not checked, and reads nothing; a run pinned to it is checked by
// checkHostedRun.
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
			return problem(StatusProblem, err.Error(), "import a profile for this checkout with prodcaptain profile import <earlier-profile.json>")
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
		missing := false
		for _, s := range RepositorySteps(ctx, e, p) {
			pr := Problem{Message: "project " + p.ID + ": " + s.Message, Fix: s.Fix}
			switch s.Status {
			case StepMissing:
				res.Problems = append(res.Problems, pr)
				missing = true
			case StepWarning, StepNote:
				warnings = append(warnings, pr)
			}
		}
		if !missing {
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
	vars, err := readVariables(ctx, e, p, repo)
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

// The statuses of a setup step.
const (
	StepDone    = "done"
	StepMissing = "missing" // a run on Local CI is refused until it is done
	StepWarning = "warning" // refuses no run, and the setup is ready only once it is done
	StepNote    = "note"    // refuses nothing, and the setup can be ready with it
)

// The steps of a project's CI setup (J1.6; ADR-029), by ID.
const (
	StepWorkflow      = "workflow"
	StepVariable      = "variable"
	StepGate          = "gate"
	StepRequiredCheck = "required_check"
	StepHostedCI      = "hosted_ci"
)

// Confirm is the confirmation an action that changes the repository on
// GitHub needs: it names the repository and the change.
type Confirm struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Yes   string `json:"yes"`
}

// CIStep is one step of a project's CI setup: what is done or missing, and
// the fix. A step ProdCaptain can do has Action, the prodcaptain command
// that does it, as the extension runs it; one that changes the repository on
// GitHub also has Confirm. A step that needs a pull request into the base
// branch says so, with Text, the text to add.
type CIStep struct {
	ID          string   `json:"id"`
	Status      string   `json:"status"`
	Message     string   `json:"message"`
	Fix         string   `json:"fix,omitempty"`
	Action      []string `json:"action,omitempty"`
	Label       string   `json:"label,omitempty"`
	Confirm     *Confirm `json:"confirm,omitempty"`
	PullRequest bool     `json:"pull_request,omitempty"`
	Text        string   `json:"text,omitempty"`
}

// CISetup is a project's CI setup for the mode its next run pins. In Local
// CI, Ready is true only once every step that is not a note is done: the
// repository honours it and readiness can run the gate again. On
// GitHub-hosted CI, Ready is false only while the repository is still set up
// for Local CI; a variable that can't be read is a note.
type CISetup struct {
	Project string   `json:"project"`
	Repo    string   `json:"repo,omitempty"`
	Mode    string   `json:"mode"`
	Ready   bool     `json:"ready"`
	Steps   []CIStep `json:"steps"`
}

// LocalCINotice is what the operator is told before Local CI is turned on.
const LocalCINotice = "In Local CI, every pull request from the repository's own branches waits for a passing local result on its head, " +
	"which only a ProdCaptain run posts: a pull request you open by hand needs Review a PR before it can merge."

// SetupFor is p's CI setup for mode, read now: in Local CI, RepositorySteps
// and whether the project allows hosted_ci, which readiness needs to run the
// pull request's gate again; on GitHub-hosted CI, only whether the
// repository's Actions variable still says local. It changes nothing.
func SetupFor(ctx context.Context, e Env, p *profile.Profile, mode string) CISetup {
	s := CISetup{Project: p.ID, Mode: mode, Steps: []CIStep{}}
	s.Repo, _, _ = p.GitHub()
	if mode != profile.CILocal {
		s.Mode = profile.CIHosted
		if step, ok := hostedVariable(ctx, e, p); ok {
			s.Steps = append(s.Steps, step)
		}
	} else {
		s.Steps = RepositorySteps(ctx, e, p)
		if !slices.ContainsFunc(s.Steps, noPullRequestWorkflow) && s.Repo != "" {
			s.Steps = append(s.Steps, hostedCIStep(p))
		}
	}
	s.Ready = !slices.ContainsFunc(s.Steps, func(st CIStep) bool { return st.Status == StepMissing || st.Status == StepWarning })
	return s
}

// noPullRequestWorkflow reports whether st is the step of a repository with
// no workflow on any pull-request event: Local CI has nothing to replace
// there, so GitHub-hosted CI is its one fix, and no other step is given. A
// workflow on another pull-request event keeps Local CI possible, with the
// gate's text, and one that can't be read has no action.
func noPullRequestWorkflow(st CIStep) bool {
	return st.ID == StepWorkflow && len(st.Action) > 0 && !st.PullRequest
}

// SetupsFor is SetupFor for each project with the mode it is given, in the
// order given, read side by side.
func SetupsFor(ctx context.Context, e Env, list []*profile.Profile, modes []string) []CISetup {
	out := make([]CISetup, len(list))
	var wg sync.WaitGroup
	for i, p := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = SetupFor(ctx, e, p, modes[i])
		}()
	}
	wg.Wait()
	return out
}

// hostedCIStep is whether p allows hosted_ci: in Local CI, readiness runs a
// pull request's failed workflow jobs again once the local result is on its
// head, so its gate reads it, and only with hosted_ci (J1.8). Allowing it
// changes nothing on GitHub.
func hostedCIStep(p *profile.Profile) CIStep {
	perm, err := p.Permissions()
	if err == nil && perm.Allows(profile.UseHostedCI) {
		return CIStep{ID: StepHostedCI, Status: StepDone, Message: "the project allows " + profile.UseHostedCI + ", so readiness can run a pull request's gate again once the local result is on its head"}
	}
	return CIStep{
		ID:     StepHostedCI,
		Status: StepWarning,
		Message: "the project doesn't allow " + profile.UseHostedCI + ", so readiness can't run a pull request's gate again once the local result is on its head, " +
			"and the delivery waits for it",
		Fix:    "allow it with prodcaptain setup --allow=" + profile.UseHostedCI + " --profile=" + p.ID,
		Action: []string{"setup", "--allow=" + profile.UseHostedCI, "--profile=" + p.ID},
		Label:  "Allow " + profile.UseHostedCI,
	}
}

// hostedVariable is, for a project on GitHub-hosted CI, the repository's
// Actions variable still set to local, as a warning with the fix, or that it
// couldn't be read. ok is false when the variable is not local.
func hostedVariable(ctx context.Context, e Env, p *profile.Profile) (CIStep, bool) {
	repo, _, err := p.GitHub()
	if err != nil || repo == "" {
		return CIStep{}, false
	}
	vars, err := readVariables(ctx, e, p, repo)
	switch {
	case err != nil:
		return CIStep{ID: StepVariable, Status: StepNote,
			Message: fmt.Sprintf("cannot read the Actions variables of %s to see whether %s is still %s: %v", repo, profile.LocalCIVariable, profile.CILocal, err),
			Fix:     fmt.Sprintf("check it with gh variable list --repo %s", repo)}, true
	case !hasVariable(vars, profile.LocalCIVariable, profile.CILocal):
		return CIStep{}, false
	}
	return CIStep{
		ID:     StepVariable,
		Status: StepWarning,
		Message: fmt.Sprintf("the Actions variable %s of %s is still %s, so its hosted workflow skips the jobs Local CI leaves to the Mac on the project's own pull requests, "+
			"and their gate fails for want of a local result, which a run on GitHub-hosted CI doesn't post", profile.LocalCIVariable, repo, profile.CILocal),
		Fix:     fmt.Sprintf("delete it with prodcaptain ci variable %s --profile=%s --confirm=%s, or gh variable delete %s --repo %s; or choose Local CI again", profile.CIHosted, p.ID, repo, profile.LocalCIVariable, repo),
		Action:  []string{"ci", "variable", profile.CIHosted, "--profile=" + p.ID, "--confirm=" + repo},
		Label:   "Delete the variable",
		Confirm: VariableConfirm(repo, profile.CIHosted),
	}, true
}

// VariableConfirm is the confirmation of setting the Actions variable of repo
// for mode: local sets it to local, hosted deletes it.
func VariableConfirm(repo, mode string) *Confirm {
	if mode == profile.CILocal {
		return &Confirm{
			Title: "Set " + profile.LocalCIVariable + " on " + repo + "?",
			Body: fmt.Sprintf("This changes %s on GitHub: its Actions variable %s becomes %s. Its workflow then skips the jobs Local CI leaves to the Mac on pull requests from its own branches, "+
				"which wait for a local result. Deleting the variable undoes it.", repo, profile.LocalCIVariable, profile.CILocal),
			Yes: "Yes, set it on " + repo,
		}
	}
	return &Confirm{
		Title: "Delete " + profile.LocalCIVariable + " from " + repo + "?",
		Body: fmt.Sprintf("This changes %s on GitHub: its Actions variable %s is deleted, so its workflow runs every job on every pull request again. "+
			"Setting it to %s again undoes it.", repo, profile.LocalCIVariable, profile.CILocal),
		Yes: "Yes, delete it from " + repo,
	}
}

// RepositorySteps is what p's repository has, and lacks, to honour Local CI,
// read now, as doctor and preflight read it: a workflow that runs on pull
// requests, without which Local CI has nothing to replace; the Actions
// variable profile.LocalCIVariable set to local, which the workflow reads to
// leave the jobs ProdCaptain ran on the Mac to it; a workflow on
// origin/<base> that runs on pull requests and reads the commit status profile.LocalCIContext, so the
// base branch's required check passes only on a passing local result for the
// pull request's head; and a ruleset that requires a status check on the
// base branch, whose absence is a warning. It changes nothing.
func RepositorySteps(ctx context.Context, e Env, p *profile.Profile) []CIStep {
	repo, base, err := p.GitHub()
	if err == nil && (repo == "" || base == "") {
		err = fmt.Errorf("the profile %s has no github.repo or no github.base_branch", p.Path)
	}
	if err != nil {
		return []CIStep{{ID: StepVariable, Status: StepMissing, Message: err.Error(), Fix: "set github.repo and github.base_branch in " + p.Path}}
	}
	guide := "the user guide's Local CI setup"

	workflows, others, unread := pullRequestWorkflows(p.Worktree, base)
	hosted := CIStep{
		ID:     StepWorkflow,
		Status: StepMissing,
		Fix:    fmt.Sprintf("choose GitHub-hosted CI for the project with prodcaptain profile set ci.mode %s --profile=%s", profile.CIHosted, p.ID),
		Action: []string{"profile", "set", profile.CIModeKey, "--profile=" + p.ID, "--", profile.CIHosted},
		Label:  "Use GitHub-hosted CI",
	}
	var steps []CIStep
	switch {
	case unread != nil:
		// The steps that don't read the workflows are read all the same: the variable and the ruleset.
		steps = append(steps, CIStep{ID: StepWorkflow, Status: StepMissing, Message: fmt.Sprintf("cannot read the workflows of origin/%s: %v", base, unread),
			Fix: "fetch it with git fetch origin " + base + " in " + p.Worktree})
	case len(workflows) == 0 && len(others) > 0:
		// Another pull-request event runs its jobs whatever the mode: Local CI skips none of them.
		hosted.Message = fmt.Sprintf("no workflow on origin/%s runs on pull_request, the event whose jobs Local CI replaces in %s; "+
			"%s run on pull requests on another event, whatever the mode", base, repo, strings.Join(others, ", "))
		hosted.Fix = fmt.Sprintf("run the pull requests' checks in a workflow on pull_request, with the Local CI gate as %s shows, in a pull request into %s; or %s", guide, base, hosted.Fix)
		hosted.PullRequest, hosted.Text = true, LocalCIGate
		// Its fix keeps Local CI possible: the steps that don't read the workflows are read all the same, and its text is the gate.
		steps = append(steps, hosted)
	case len(workflows) == 0:
		hosted.Message = fmt.Sprintf("no workflow on origin/%s runs on pull requests, so Local CI has no hosted job to replace in %s: "+
			"GitHub-hosted CI already uses only the checks ProdCaptain runs on the Mac there", base, repo)
		return []CIStep{hosted}
	}

	vars, err := readVariables(ctx, e, p, repo)
	switch {
	case err != nil:
		steps = append(steps, CIStep{ID: StepVariable, Status: StepMissing, Message: fmt.Sprintf("cannot read the Actions variables of %s: %v", repo, err),
			Fix: fmt.Sprintf("check gh's access with gh variable list --repo %s", repo)})
	case !hasVariable(vars, profile.LocalCIVariable, profile.CILocal):
		steps = append(steps, CIStep{
			ID:      StepVariable,
			Status:  StepMissing,
			Message: fmt.Sprintf("the Actions variable %s of %s is not %s, so its hosted workflow runs every job on the project's pull requests", profile.LocalCIVariable, repo, profile.CILocal),
			Fix: fmt.Sprintf("set it with prodcaptain ci variable %s --profile=%s --confirm=%s, or, as %s says, gh variable set %s --repo %s --body %s; or choose GitHub-hosted CI for the project",
				profile.CILocal, p.ID, repo, guide, profile.LocalCIVariable, repo, profile.CILocal),
			Action:  []string{"ci", "variable", profile.CILocal, "--profile=" + p.ID, "--confirm=" + repo},
			Label:   "Set the variable",
			Confirm: VariableConfirm(repo, profile.CILocal),
		})
	default:
		steps = append(steps, CIStep{ID: StepVariable, Status: StepDone, Message: fmt.Sprintf("the Actions variable %s of %s is %s", profile.LocalCIVariable, repo, profile.CILocal)})
	}

	// The gate counts only in a workflow that runs on pull requests: the text anywhere else gates nothing.
	// Workflows that can't be read, or none on pull_request, say nothing of it: the workflow step names that, and no gate step is given.
	var gated []string
	for file, text := range workflows {
		if strings.Contains(text, profile.LocalCIContext) {
			gated = append(gated, file)
		}
	}
	slices.Sort(gated)
	switch {
	case unread != nil || len(workflows) == 0:
	case len(gated) == 0:
		steps = append(steps, CIStep{
			ID:     StepGate,
			Status: StepMissing,
			Message: fmt.Sprintf("no workflow on origin/%s that runs on pull requests reads ProdCaptain's local result, the commit status %s, so the base branch's checks can't accept it; "+
				"adding the gate takes a pull request into %s", base, profile.LocalCIContext, base),
			Fix:         fmt.Sprintf("add the Local CI gate to the repository's workflow as %s shows, merge it into %s, then git fetch origin %s", guide, base, base),
			PullRequest: true,
			Text:        LocalCIGate,
		})
	default:
		steps = append(steps, CIStep{ID: StepGate, Status: StepDone, Message: fmt.Sprintf("%s on origin/%s runs on pull requests and reads the commit status %s", gated[0], base, profile.LocalCIContext)})
	}

	rules, err := readRules(ctx, e, p, repo, base)
	switch {
	case err != nil:
		steps = append(steps, CIStep{ID: StepRequiredCheck, Status: StepMissing, Message: fmt.Sprintf("cannot read the rules of %s's branch %s: %v", repo, base, err),
			Fix: fmt.Sprintf("check gh's access with gh api repos/%s/rules/branches/%s", repo, url.PathEscape(base))})
	case !hasRule(rules, "required_status_checks"):
		steps = append(steps, CIStep{
			ID:      StepRequiredCheck,
			Status:  StepNote,
			Message: fmt.Sprintf("no ruleset of %s requires a status check on %s, so GitHub doesn't hold a merge whose head has no passing local result", repo, base),
			Fix:     "require the check of the workflow's gate job on " + base + ", as " + guide + " shows",
		})
	default:
		steps = append(steps, CIStep{ID: StepRequiredCheck, Status: StepDone, Message: fmt.Sprintf("a ruleset of %s requires a status check on %s", repo, base)})
	}
	return steps
}

// LocalCIGate is the text a repository's workflow needs to honour Local CI,
// as the user guide's Local CI setup gives it: the condition that skips a job
// on the repository's own pull requests, and the gate job, which reads the
// commit status profile.LocalCIContext.
const LocalCIGate = `# In each job whose checks are the profile's required checks, which ProdCaptain runs on the Mac:
    if: >-
      !(vars.PRODCAPTAIN_CI == 'local' &&
      github.event_name == 'pull_request' &&
      github.event.pull_request.head.repo.full_name == github.repository)

# The gate job, the one check the base branch requires; needs names every other job:
  result:
    name: CI result
    if: always()
    needs: [<every other job>]
    runs-on: ubuntu-24.04
    permissions:
      contents: read
      statuses: read
    steps:
      - env:
          # Each job by its name, one line each: those with the condition above in ON_MAC, every other job in ON_GITHUB.
          ON_MAC: >-
            ${{ needs.<job with the condition>.result }}
          ON_GITHUB: >-
            ${{ needs.<every other job>.result }}
          LOCAL: ${{ vars.PRODCAPTAIN_CI == 'local' && github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository }}
          GH_TOKEN: ${{ github.token }}
          REPO: ${{ github.repository }}
          HEAD: ${{ github.event.pull_request.head.sha }}
        run: |
          for result in $ON_MAC; do
            case "$result" in
              success) ;;
              skipped) test "$LOCAL" = true || exit 1 ;;
              *) exit 1 ;;
            esac
          done
          for result in $ON_GITHUB; do
            test "$result" = success || exit 1
          done
          if [ "$LOCAL" != true ]; then
            exit
          fi
          state=$(gh api "repos/$REPO/commits/$HEAD/status" --jq '.statuses[] | select(.context == "prodcaptain/local-ci") | .state')
          echo "prodcaptain/local-ci on $HEAD: ${state:-missing}"
          if [ "$state" != success ]; then
            echo "::error::No passing local result for $HEAD. Run ProdCaptain on this pull request (Review a PR): it certifies this head on the Mac, posts the result and runs this job again."
            exit 1
          fi
`

// SetVariable sets the Actions variable profile.LocalCIVariable of p's
// repository repo for mode: local sets it to local, hosted deletes it. A
// deletion GitHub answers with 404 is done only when a read of the
// repository's variables shows it gone, as 404 is also GitHub's answer for a
// repository the token can't see. It changes the repository on GitHub: only
// the operator's confirmed command calls it.
func SetVariable(ctx context.Context, e Env, p *profile.Profile, repo, mode string) error {
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}
	if mode == profile.CILocal {
		_, err := gh.Write(ctx, "variable", "set", profile.LocalCIVariable, "--repo", repo, "--body", profile.CILocal)
		return err
	}
	_, err := gh.Write(ctx, "variable", "delete", profile.LocalCIVariable, "--repo", repo)
	var ce *ghx.CommandError
	if errors.As(err, &ce) && strings.Contains(ce.Message(), "HTTP 404") {
		vars, readErr := readVariables(ctx, e, p, repo)
		if readErr == nil && !slices.ContainsFunc(vars, func(v variable) bool { return strings.EqualFold(v.Name, profile.LocalCIVariable) }) {
			return nil
		}
	}
	return err
}

// readVariables are the Actions variables of repo, as gh variable list gives
// them.
func readVariables(ctx context.Context, e Env, p *profile.Profile, repo string) ([]variable, error) {
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}
	data, err := gh.Read(ctx, "variable", "list", "--repo", repo, "--json", "name,value")
	var vars []variable
	if err == nil {
		err = json.Unmarshal(data, &vars)
	}
	return vars, err
}

// readRules are the rules that apply to repo's branch base.
func readRules(ctx context.Context, e Env, p *profile.Profile, repo, base string) ([]branchRule, error) {
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}
	data, err := gh.Read(ctx, "api", "repos/"+repo+"/rules/branches/"+url.PathEscape(base))
	var rules []branchRule
	if err == nil {
		err = json.Unmarshal(data, &rules)
	}
	return rules, err
}

// variable is an Actions variable of a repository, as gh variable list gives it.
type variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// hasVariable reports whether vars has name set to value, comparing both
// without regard to case, as GitHub does: a variable's name is case-blind,
// and a workflow's == compares strings without regard to case, so
// PRODCAPTAIN_CI=LOCAL meets vars.PRODCAPTAIN_CI == 'local'.
func hasVariable(vars []variable, name, value string) bool {
	for _, v := range vars {
		if strings.EqualFold(v.Name, name) {
			return strings.EqualFold(v.Value, value)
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

// pullRequestWorkflows are the workflow files on origin/<base> in the
// checkout dir, as git last fetched it, whose on: triggers include
// pull_request, each by its path with its text; and, as others, the files
// that run on another pull-request event, such as pull_request_target, and
// not on pull_request. GitHub runs only the YAML files right in
// .github/workflows, and one that isn't valid YAML runs on nothing.
func pullRequestWorkflows(dir, base string) (map[string]string, []string, error) {
	ref := "refs/remotes/origin/" + base
	// -z: each path as it is, whatever characters its name holds.
	files, err := gitOutput(dir, "", "ls-tree", "-z", "--name-only", ref, "--", ".github/workflows/")
	if err != nil {
		return nil, nil, err
	}
	found := map[string]string{}
	var others []string
	for _, file := range strings.Split(files, "\x00") {
		if ext := path.Ext(file); ext != ".yml" && ext != ".yaml" {
			continue
		}
		text, err := gitOutput(dir, "", "show", ref+":"+file)
		if err != nil {
			return nil, nil, err
		}
		var doc struct {
			On yaml.Node `yaml:"on"`
		}
		if yaml.Unmarshal([]byte(text), &doc) != nil {
			continue
		}
		events := triggers(&doc.On)
		switch {
		case slices.Contains(events, "pull_request"):
			found[file] = text
		case slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "pull_request") }):
			others = append(others, file)
		}
	}
	return found, others, nil
}

// triggers are the events a workflow's on: value names, in any of its forms:
// one event, a list of them, or a map from each to its filters.
func triggers(on *yaml.Node) []string {
	var events []string
	switch on = resolved(on); on.Kind {
	case yaml.ScalarNode:
		events = append(events, on.Value)
	case yaml.SequenceNode:
		for _, n := range on.Content {
			if n = resolved(n); n.Kind == yaml.ScalarNode {
				events = append(events, n.Value)
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(on.Content); i += 2 {
			events = append(events, resolved(on.Content[i]).Value)
		}
	}
	return events
}

// resolved follows a YAML alias (on: *event) to the node it names, as GitHub
// reads it. An alias with no node resolves to itself, which names no event.
func resolved(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}
