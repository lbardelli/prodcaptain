package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
)

// The IDs of the gh and run checks.
const (
	GHAuthCheck         = "gh.auth"
	GHProjectCheck      = "gh.project"
	RequiredChecksCheck = "checks.required"
	ContractsCheck      = "contracts.approved"
)

// MinGHVersion is the oldest gh ProdCaptain runs: deliver.pr and fetch.pr read
// closingIssuesReferences, which gh 2.72.0 added.
const MinGHVersion = "2.72.0"

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// atLeast reports whether the first X.Y.Z in version is min or later.
func atLeast(version, min string) bool {
	have, want := versionRe.FindStringSubmatch(version), versionRe.FindStringSubmatch(min)
	if have == nil || want == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		h, _ := strconv.Atoi(have[i])
		w, _ := strconv.Atoi(want[i])
		if h != w {
			return h > w
		}
	}
	return true
}

// childEnv is the environment of a program a check runs: the process's, with
// the machine's PATH and the gh override, so a test's stub stands in.
func childEnv(e Env) []string {
	env := append(os.Environ(), "PATH="+e.Getenv("PATH"))
	if gh := e.Getenv(ghx.EnvGH); gh != "" {
		env = append(env, ghx.EnvGH+"="+gh)
	}
	return env
}

// ghHost is the host gh reaches for a profile's owner/name repository:
// GH_HOST, else github.com, as gh decides.
func ghHost(e Env) string {
	if h := e.Getenv("GH_HOST"); h != "" {
		return h
	}
	return "github.com"
}

// ghScope is a check that gh's active account on the host the run reaches
// (ghHost) is signed in with a token that has scope. Another account, or
// another host, never counts: gh runs as the active account. Its fix names
// the gh command that adds the scope.
func ghScope(scope, why string) func(context.Context, Env) Result {
	return func(ctx context.Context, e Env) Result {
		path, found := tool{name: "gh"}.find(ctx, e)
		if !found {
			return problem(StatusProblem, "gh not found on PATH", ghInstallFix)
		}
		host := ghHost(e)
		ctx, cancel := context.WithTimeout(ctx, versionTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "auth", "status", "--active", "--hostname", host) // #nosec G204 -- gh, or the program its override names
		cmd.Env = childEnv(e)
		cmd.WaitDelay = versionWaitDelay
		// gh prints the status to stdout or stderr, as its version decides.
		out, err := cmd.CombinedOutput()
		if err != nil {
			return problem(StatusProblem, "gh is not signed in to "+host+": gh auth status failed: "+firstLine(string(out), err), "sign in with gh auth login --hostname "+host)
		}
		if !strings.Contains(string(out), "'"+scope+"'") {
			return problem(StatusProblem, fmt.Sprintf("the token of gh's active account on %s lacks the %s scope, which %s needs", host, scope, why),
				"add it with gh auth refresh --hostname "+host+" -s "+scope+", or switch to an account that has it with gh auth switch --hostname "+host)
		}
		return ok(fmt.Sprintf("gh's active account on %s is signed in with the %s scope", host, scope))
	}
}

func firstLine(out string, err error) string {
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return err.Error()
}

// runProfile is the profile of the run's worktree.
func runProfile(e Env) (*profile.Profile, error) {
	worktree := e.Worktree
	if worktree == "" {
		top, err := profile.Toplevel(e.Dir)
		if err != nil {
			return nil, err
		}
		worktree = top
	}
	return profile.ForWorktree(e.Home, worktree)
}

// checkRequiredChecks: a delivery is certified by its profile's required
// checks, and a missing check is never a pass, so at least one must be
// required (checks.require has the same rule).
func checkRequiredChecks(ctx context.Context, e Env) Result {
	p, err := runProfile(e)
	if err != nil {
		return problem(StatusProblem, err.Error(), "import a profile for this checkout with prodcaptain profile import <oldfactory-profile.json>")
	}
	list, err := p.Checks()
	if err != nil {
		return problem(StatusProblem, err.Error(), "correct the profile the error names")
	}
	var ids []string
	for _, c := range list {
		if c.Required {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		// The park records it apart from the other blockers, so the run's
		// action is Add a check, which then continues it (J1.4, #198).
		fix := "add one with `prodcaptain profile add-check <id> --command=<command>`"
		if e.RunDir != "" {
			cmd := AddCheckCommand(filepath.Base(e.RunDir))
			// The check the project's last setup run found makes a command
			// that works as printed.
			if c, ok := checks.LastCandidate(e.Home, p.ID, list); ok {
				cmd = AddCandidateCommand(c, filepath.Base(e.RunDir))
			}
			fix = "add one with `" + cmd + "`, which then continues this run"
		}
		return Result{Status: StatusProblem, Summary: "no check is required", Problems: []Problem{{
			Message: "no check is required in " + p.Path + ", and a missing check is never a pass", Fix: fix, AddCheck: true}}}
	}
	// The checks the run's issue lists under Required checks: add to the
	// profile's; one the profile doesn't run refuses the run before any
	// agent starts (J3.1).
	if e.Issue != "" && e.RunDir != "" {
		issue := strings.TrimPrefix(e.Issue, "#")
		body, fail := issueBody(ctx, e, p, issue)
		if fail != nil {
			return *fail
		}
		extra := checks.RequiredByIssue(body)
		if bad := checks.UnknownRequired(extra, list); len(bad) > 0 {
			res := Result{Status: StatusProblem, Summary: fmt.Sprintf("issue #%s requires %d checks the profile doesn't run", issue, len(bad)), Problems: []Problem{}}
			for _, b := range bad {
				res.Problems = append(res.Problems, Problem{Message: "issue #" + issue + " requires the check " + b,
					Fix: "add it to " + p.Path + " with `prodcaptain profile add-check <id> --command=<command>`, or correct the issue's Required checks: line, then resume the run"})
			}
			return res
		}
		for _, id := range extra {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ok(fmt.Sprintf("%d required: %s", len(ids), strings.Join(ids, ", ")))
}

// issueBody is the body of the run's issue, read from GitHub, as the run has
// not fetched it yet; or the result that refuses the run when it can't be
// read.
func issueBody(ctx context.Context, e Env, p *profile.Profile, issue string) (string, *Result) {
	repo, _, err := p.GitHub()
	if err == nil && repo == "" {
		err = fmt.Errorf("the profile %s has no github.repo", p.Path)
	}
	if err != nil {
		res := problem(StatusProblem, err.Error(), "set github.repo in "+p.Path)
		return "", &res
	}
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}
	data, err := gh.Read(ctx, "issue", "view", issue, "--repo", repo, "--json", "body")
	var shape struct {
		Body *string `json:"body"`
	}
	if err == nil && (json.Unmarshal(data, &shape) != nil || shape.Body == nil) {
		err = fmt.Errorf("gh gave no body for it")
	}
	if err != nil {
		res := problem(StatusProblem, fmt.Sprintf("cannot read issue #%s of %s: %v", issue, repo, err), fmt.Sprintf("check it with gh issue view %s --repo %s", issue, repo))
		return "", &res
	}
	return *shape.Body, nil
}

// AddCheckCommand is the command that adds a required check to the profile
// of the run id and then continues it (J1.4), with its values to give.
func AddCheckCommand(runID string) string {
	return "prodcaptain profile add-check <id> --command=<command> --for=" + runID
}

// AddCandidateCommand is the command that adds the candidate c to the
// profile of the run id as a required check, then continues the run, each
// word quoted for the shell as it needs.
func AddCandidateCommand(c checks.Candidate, runID string) string {
	words := []string{"prodcaptain", "profile", "add-check", contract.ShellWord(c.ID), contract.ShellWord("--command=" + c.Command),
		"--timeout=" + strconv.Itoa(c.TimeoutS)}
	if c.Network {
		words = append(words, "--network")
	}
	return strings.Join(append(words, "--for="+runID), " ")
}

// checkContracts: every contract the run's issue (Env.Issue) cites is
// approved at its current revision (J3.1), against the project's approved
// manifests: an unchanged cited revision passes only when it is approved, with
// or without the profile's require_contract_approval, which decides only
// whether an issue must cite one. The issue is read from GitHub, as the run
// has not fetched it yet.
func checkContracts(ctx context.Context, e Env) Result {
	if e.Issue == "" || e.RunDir == "" {
		return problem(StatusProblem, "the contracts check needs the run's issue and its run folder", "pass with.issue to preflight.run in the workflow")
	}
	p, err := runProfile(e)
	if err != nil {
		return problem(StatusProblem, err.Error(), "import a profile for this checkout with prodcaptain profile import <oldfactory-profile.json>")
	}
	repo, _, err := p.GitHub()
	if err == nil && repo == "" {
		err = fmt.Errorf("the profile %s has no github.repo", p.Path)
	}
	if err != nil {
		return problem(StatusProblem, err.Error(), "set github.repo in "+p.Path)
	}
	pr, err := p.Project()
	if err != nil {
		return problem(StatusProblem, err.Error(), "correct the profile the error names")
	}
	issue := strings.TrimPrefix(e.Issue, "#")
	gh := ghx.Client{Dir: p.Worktree, Env: childEnv(e)}
	data, err := gh.Read(ctx, "issue", "view", issue, "--repo", repo, "--json", "body")
	var shape struct {
		Body *string `json:"body"`
	}
	if err == nil && (json.Unmarshal(data, &shape) != nil || shape.Body == nil) {
		err = fmt.Errorf("gh gave no body for it")
	}
	if err != nil {
		return problem(StatusProblem, fmt.Sprintf("cannot read issue #%s of %s: %v", issue, repo, err), fmt.Sprintf("check it with gh issue view %s --repo %s", issue, repo))
	}
	schemas, err := handoff.Content(e.RunDir)
	if err != nil {
		return problem(StatusProblem, err.Error(), "start the run again: its snapshot is incomplete")
	}
	// The contracts are the project's own, or the linked project's (#182).
	src, err := contract.SourceOf(e.Home, p, pr)
	if err != nil {
		return problem(StatusProblem, err.Error(), "correct context.contracts_project in "+p.Path)
	}
	git := src.Git(append(childEnv(e), "LC_ALL=C"))
	approved, err := contract.ReadApproved(ctx, git, schemas, src.ApprovalsDir(e.Home))
	if err != nil {
		return problem(StatusProblem, "cannot read the contract approvals: "+err.Error(), "make "+src.ApprovalsDir(e.Home)+" readable")
	}
	refs := contract.Refs(*shape.Body)
	_, blockers, err := contract.Evaluate(src.Worktree(), refs, approved, filepath.Base(e.RunDir), src.Project())
	if err != nil {
		return problem(StatusProblem, "cannot read a cited contract: "+err.Error(), "make the cited contract documents readable")
	}
	blockers = src.Elsewhere(blockers, filepath.Base(e.RunDir))
	res := Result{Status: StatusOK, Problems: []Problem{}}
	for _, b := range blockers {
		res.Problems = append(res.Problems, Problem{Message: b.Reason, Fix: b.Next, Approve: b.Approve, Linked: b.Linked})
	}
	if pr.RequireContractApproval && len(refs) == 0 {
		res.Problems = append(res.Problems, Problem{Message: "missing contract: issue #" + issue + " cites none, and " + p.Path + " requires an approved one",
			Fix: "plan the issue from approved contracts and cite them in its Contract refs section"})
	}
	if len(res.Problems) > 0 {
		res.Status = StatusProblem
		res.Summary = fmt.Sprintf("issue #%s: %d contract problems", issue, len(res.Problems))
	} else {
		res.Summary = fmt.Sprintf("issue #%s cites %d contracts, each approved at its current revision", issue, len(refs))
	}
	return res
}
