package doctor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// J1.6, J3.1 (#325): under doctor, a project on GitHub-hosted CI reads
// nothing of its repository; a run pinned to it reads only the repository's
// Actions variable list, never its branch rules. In Local CI, doctor, and the preflight of a run that pinned it
// whatever the settings say now, name each part of the repository's
// one-time setup that is missing, with what to set up: the Actions variable
// and a workflow on the base branch that reads the local result. Neither
// changes the repository. Once the operator sets both up, both pass; a base
// branch whose rules require no status check is then a warning only.
func TestLocalCICheckNamesTheMissingSetup(t *testing.T) {
	t.Parallel()
	root := gitTree(t, map[string]string{".github/workflows/ci.yml": "name: CI\non: pull_request\n"}, nil)
	commit := func() {
		git(t, root, "add", "-A")
		git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
		git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	}
	commit()
	e := testEnv(t, os.Getenv("PATH"))
	write(t, e.Home, map[string]string{"projects/demo.json": `{"version": 1, "id": "demo", "worktree": ` + strconv.Quote(root) +
		`, "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"},` +
		` "checks": [{"id": "test", "command": "true", "required": true, "timeout_s": 60}]}`})
	ctx := context.Background()

	// The two runs have one ID, so each takes the worktree's claim the
	// other left.
	localRun := filepath.Join(t.TempDir(), "run-1")
	if err := os.MkdirAll(localRun, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := profile.WritePins(localRun, profile.NewPins(profile.Layer{CI: profile.CI{Mode: profile.CILocal}}, nil)); err != nil {
		t.Fatal(err)
	}
	// preflight is an edit run's preflight, with gh the stub.
	preflight := func(gh *ghtest.Stub, runDir string) steps.Outcome {
		t.Helper()
		pre := Default.Preflight(func() (Env, error) { return withGH(e, gh), nil })
		res, err := pre(ctx, steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: runDir})
		if err != nil {
			t.Fatal(err)
		}
		return res.Outcome
	}

	// GitHub-hosted, the default: doctor reads nothing of the repository.
	hosted := ghtest.New(t)
	if got := checkLocalCI(ctx, withGH(e, hosted)); got.Status != StatusSkipped {
		t.Errorf("doctor with every project hosted: %+v; want skipped", got)
	}
	if calls := hosted.Calls(t); len(calls) != 0 {
		t.Errorf("doctor with every project hosted ran gh: %+v; want nothing read", calls)
	}

	// A run pinned to GitHub-hosted CI reads only the repository's Actions
	// variable list, never its branch rules: the preflight's other checks
	// run gh auth status only.
	hostedRun := filepath.Join(t.TempDir(), "run-1")
	if err := os.MkdirAll(hostedRun, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := profile.WritePins(hostedRun, profile.NewPins(profile.Layer{CI: profile.CI{Mode: profile.CIHosted}}, nil)); err != nil {
		t.Fatal(err)
	}
	readsOnlyTheVariables := func(name string, gh *ghtest.Stub) {
		t.Helper()
		calls, read := gh.Calls(t), false
		for _, c := range calls {
			switch args := strings.Join(c.Args, " "); {
			case strings.HasPrefix(args, "variable list --repo o/r "):
				read = true
			case !strings.HasPrefix(args, "auth status"):
				t.Errorf("%s ran gh %s; want only the read of the Actions variables", name, args)
			}
		}
		if !read {
			t.Errorf("%s ran gh %+v; want the Actions variables read", name, calls)
		}
	}

	// A hosted run whose repository's variable says local: its pull
	// requests' gate would wait for a local result the run never posts. The
	// run's preflight warns, naming the variable and the fix, and refuses
	// nothing. With the variable unset, or unreadable, the run passes.
	hostedRunCheck := func(gh *ghtest.Stub) Result {
		t.Helper()
		env := withGH(e, gh)
		env.Dir, env.Worktree, env.RunDir = root, root, hostedRun
		return checkLocalCI(ctx, env)
	}
	contradicts := ghtest.New(t)
	contradicts.On(t, "variable list --repo o/r", ghtest.Reply{Stdout: `[{"name": "prodcaptain_ci", "value": "local"}]`})
	got := hostedRunCheck(contradicts)
	if got.Status != StatusWarning || len(got.Problems) != 1 ||
		!strings.Contains(got.Problems[0].Message, "project demo: this run uses GitHub-hosted CI, but the Actions variable PRODCAPTAIN_CI of o/r is local") ||
		!strings.Contains(got.Problems[0].Fix, "prodcaptain profile set ci.mode local") ||
		!strings.Contains(got.Problems[0].Fix, "gh variable delete PRODCAPTAIN_CI --repo o/r") {
		t.Errorf("a hosted run whose repository's variable is local: %+v; want one warning naming the variable, with both fixes", got)
	}
	if out := preflight(contradicts, hostedRun); out.Status != steps.StatusOK {
		t.Errorf("a hosted run's preflight with the variable local: %+v; want ok, as a warning refuses nothing", out)
	}
	readsOnlyTheVariables("a hosted run with the variable local", contradicts)
	notLocal := ghtest.New(t)
	notLocal.On(t, "variable list --repo o/r", ghtest.Reply{Stdout: `[{"name": "OTHER", "value": "local"}]`})
	unreadable := ghtest.New(t)
	unreadable.On(t, "variable list --repo o/r", ghtest.Reply{Stderr: "HTTP 502: Bad Gateway\n", Code: 1})
	for _, c := range []struct {
		name string
		gh   *ghtest.Stub
		want string
	}{{"unset", notLocal, StatusOK}, {"unreadable", unreadable, StatusSkipped}} {
		if got := hostedRunCheck(c.gh); got.Status != c.want || len(got.Problems) != 0 {
			t.Errorf("a hosted run whose repository's variable is %s: %+v; want %s, with no problem", c.name, got, c.want)
		}
		if out := preflight(c.gh, hostedRun); out.Status != steps.StatusOK {
			t.Errorf("a hosted run's preflight with the variable %s: %+v; want ok", c.name, out)
		}
		readsOnlyTheVariables("a hosted run with the variable "+c.name, c.gh)
	}

	// Local CI, with nothing set up: the run that pinned it is refused
	// before any agent starts, with the settings still hosted.
	unset := ghtest.New(t)
	unset.On(t, "variable list --repo o/r", ghtest.Reply{Stdout: `[{"name": "OTHER", "value": "local"}]`})
	// ghx gives every gh api call --include.
	unset.On(t, "api --include repos/o/r/rules/branches/main", ghtest.Reply{Stdout: `[]`})
	setupFixes := []string{"gh variable set PRODCAPTAIN_CI --repo o/r --body local", "add the Local CI gate to the repository's workflow"}
	out := preflight(unset, localRun)
	if out.Status != steps.StatusBlocked || !strings.Contains(out.Reason, LocalCICheck+": project demo: the Actions variable PRODCAPTAIN_CI of o/r is not local") ||
		!strings.Contains(out.Reason, "no workflow on origin/main reads ProdCaptain's local result") {
		t.Errorf("a local run's preflight with no setup: %+v; want it blocked by %s, naming the variable and the workflow", out, LocalCICheck)
	}
	for _, fix := range setupFixes {
		if !strings.Contains(out.Next, fix) {
			t.Errorf("the preflight's next action %q; want it to hold %q", out.Next, fix)
		}
	}
	// doctor reads the settings: local for every project.
	if err := profile.Set(e.Home, profile.CIModeKey, profile.CILocal); err != nil {
		t.Fatal(err)
	}
	if got := checkLocalCI(ctx, withGH(e, unset)); got.Status != StatusProblem || len(got.Problems) != 2 {
		t.Errorf("doctor with the project local and nothing set up: %+v; want the two problems", got)
	}
	for _, c := range unset.Calls(t) {
		if args := strings.Join(c.Args, " "); !strings.HasPrefix(args, "variable list ") && !strings.HasPrefix(args, "api --include repos/o/r/rules/") && !strings.HasPrefix(args, "auth status") {
			t.Errorf("the check ran gh %s; want only reads of the setup", args)
		}
	}

	// The operator's setup, as the problems say: the variable set, and the
	// gate merged into main. A base branch whose rules require no status
	// check is a warning, which refuses nothing.
	write(t, root, map[string]string{".github/workflows/ci.yml": "name: CI\non: pull_request\n# reads " + profile.LocalCIContext + "\n"})
	commit()
	set := ghtest.New(t)
	set.On(t, "variable list --repo o/r", ghtest.Reply{Stdout: `[{"name": "PRODCAPTAIN_CI", "value": "local"}]`})
	set.Once(t, "api --include repos/o/r/rules/branches/main", ghtest.Reply{Stdout: `[{"type": "pull_request"}]`})
	set.On(t, "api --include repos/o/r/rules/branches/main", ghtest.Reply{Stdout: `[{"type": "required_status_checks"}]`})
	if got := checkLocalCI(ctx, withGH(e, set)); got.Status != StatusWarning || len(got.Problems) != 1 || !strings.Contains(got.Problems[0].Message, "requires a status check") {
		t.Errorf("doctor with the setup done and no required check: %+v; want one warning", got)
	}
	if out := preflight(set, localRun); out.Status != steps.StatusOK {
		t.Errorf("a local run's preflight with the setup done: %+v; want ok", out)
	}
	if got := checkLocalCI(ctx, withGH(e, set)); got.Status != StatusOK || !strings.Contains(got.Summary, "demo") {
		t.Errorf("doctor with the setup done: %+v; want ok, naming the project", got)
	}
}

// #81 (J1.6): the CI setup Settings and the ci.mode commands show, step by
// step. A repository set up for Local CI, with hosted_ci allowed, is ready;
// each missing step says what to do: the variable with the command that sets
// it, confirmed by naming the repository and the change; the gate as a pull
// request, with the text to add; hosted_ci with the command that allows it.
// A repository with no workflow on pull requests is told Local CI has
// nothing to replace there. Back on GitHub-hosted CI, a variable still set
// to local says so, with the command that deletes it. Reading changes
// nothing on GitHub.
func TestSetupForNamesEachStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := testEnv(t, os.Getenv("PATH"))
	project := func(id, workflow, permissions string) *profile.Profile {
		t.Helper()
		root := gitTree(t, map[string]string{".github/workflows/ci.yml": workflow}, nil)
		git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
		git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
		write(t, e.Home, map[string]string{"projects/" + id + ".json": `{"version": 1, "id": "` + id + `", "worktree": ` + strconv.Quote(root) +
			`, "context": {"docs": []}, "github": {"repo": "o/` + id + `", "base_branch": "main"}` + permissions + `,` +
			` "checks": [{"id": "test", "command": "true", "required": true, "timeout_s": 60}]}`})
		p, err := profile.Load(e.Home, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	gated := "on: pull_request\n# reads " + profile.LocalCIContext + "\n"
	allowed := `, "permissions": {"uses": ["hosted_ci"]}`
	gh := ghtest.New(t)
	gh.On(t, "variable list --repo o/ready", ghtest.Reply{Stdout: `[{"name": "PRODCAPTAIN_CI", "value": "local"}]`})
	gh.On(t, "variable list --repo o/nothing", ghtest.Reply{Stdout: `[]`})
	gh.On(t, "variable list --repo o/back", ghtest.Reply{Stdout: `[{"name": "PRODCAPTAIN_CI", "value": "local"}]`})
	gh.On(t, "variable list --repo o/gone", ghtest.Reply{Stdout: `[]`})
	gh.On(t, "api --include repos/o/ready/rules/branches/main", ghtest.Reply{Stdout: `[{"type": "required_status_checks"}]`})
	gh.On(t, "api --include repos/o/nothing/rules/branches/main", ghtest.Reply{Stdout: `[]`})
	env := withGH(e, gh)
	steps := func(s CISetup) map[string]CIStep {
		out := map[string]CIStep{}
		for _, st := range s.Steps {
			out[st.ID] = st
		}
		return out
	}

	ready := SetupFor(ctx, env, project("ready", gated, allowed), profile.CILocal)
	if !ready.Ready || ready.Repo != "o/ready" || len(ready.Steps) != 4 {
		t.Errorf("a repository set up for Local CI: %+v; want ready, with four steps", ready)
	}
	for id, st := range steps(ready) {
		if st.Status != StepDone {
			t.Errorf("a repository set up for Local CI: step %s is %s (%s); want done", id, st.Status, st.Message)
		}
	}

	nothing := SetupFor(ctx, env, project("nothing", "on: pull_request\n", ""), profile.CILocal)
	got := steps(nothing)
	if nothing.Ready {
		t.Errorf("a repository with nothing set up: %+v; want not ready", nothing)
	}
	variable := got[StepVariable]
	if variable.Status != StepMissing || !slices.Equal(variable.Action, []string{"ci", "variable", "local", "--profile=nothing", "--confirm=o/nothing"}) ||
		variable.Confirm == nil || !strings.Contains(variable.Confirm.Title, "o/nothing") ||
		!strings.Contains(variable.Confirm.Body, "This changes o/nothing on GitHub: its Actions variable PRODCAPTAIN_CI becomes local") {
		t.Errorf("the variable missing: %+v; want it missing, with the command that sets it and a confirmation naming the repository and the change", variable)
	}
	gate := got[StepGate]
	if gate.Status != StepMissing || !gate.PullRequest || gate.Text != LocalCIGate || len(gate.Action) != 0 || !strings.Contains(gate.Message, "takes a pull request into main") {
		t.Errorf("the gate missing: %+v; want it missing, as a pull request with the text to add, and no command", gate)
	}
	if hosted := got[StepHostedCI]; hosted.Status != StepWarning || !slices.Equal(hosted.Action, []string{"setup", "--allow=hosted_ci", "--profile=nothing"}) || hosted.Confirm != nil {
		t.Errorf("hosted_ci not allowed: %+v; want a warning with the command that allows it, which changes nothing on GitHub", hosted)
	}
	if rule := got[StepRequiredCheck]; rule.Status != StepNote {
		t.Errorf("no required status check: %+v; want a note, as GitHub's Free plan has no rulesets on a private repository", rule)
	}
	// Only hosted_ci allowed: not ready while the repository isn't.
	if s := SetupFor(ctx, env, project("nothing", "on: pull_request\n", allowed), profile.CILocal); s.Ready {
		t.Errorf("hosted_ci allowed, the repository not set up: %+v; want not ready", s)
	}
	// hosted_ci alone missing: not ready either, as readiness then can't run the gate again.
	if s := SetupFor(ctx, env, project("ready", gated, ""), profile.CILocal); s.Ready || steps(s)[StepHostedCI].Status != StepWarning {
		t.Errorf("the repository set up, hosted_ci not allowed: %+v; want not ready, naming hosted_ci", s)
	}

	noWorkflow := SetupFor(ctx, env, project("none", "on: push\n", allowed), profile.CILocal)
	if noWorkflow.Ready || len(noWorkflow.Steps) != 1 || noWorkflow.Steps[0].ID != StepWorkflow ||
		!strings.Contains(noWorkflow.Steps[0].Message, "Local CI has no hosted job to replace in o/none") ||
		!strings.Contains(noWorkflow.Steps[0].Message, "GitHub-hosted CI already uses only the checks ProdCaptain runs on the Mac") ||
		!slices.Equal(noWorkflow.Steps[0].Action, []string{"profile", "set", "ci.mode", "--profile=none", "--", "hosted"}) {
		t.Errorf("a repository with no workflow on pull requests: %+v; want only that step, with the command that goes back to GitHub-hosted CI", noWorkflow)
	}

	back := SetupFor(ctx, env, project("back", gated, ""), profile.CIHosted)
	if back.Ready || len(back.Steps) != 1 || back.Steps[0].Status != StepWarning ||
		!strings.Contains(back.Steps[0].Message, "PRODCAPTAIN_CI of o/back is still local") ||
		!slices.Equal(back.Steps[0].Action, []string{"ci", "variable", "hosted", "--profile=back", "--confirm=o/back"}) ||
		back.Steps[0].Confirm == nil || !strings.Contains(back.Steps[0].Confirm.Body, "This changes o/back on GitHub: its Actions variable PRODCAPTAIN_CI is deleted") {
		t.Errorf("back on GitHub-hosted CI with the variable still local: %+v; want one warning, with the confirmed command that deletes it", back)
	}
	if gone := SetupFor(ctx, env, project("gone", gated, ""), profile.CIHosted); !gone.Ready || len(gone.Steps) != 0 {
		t.Errorf("GitHub-hosted CI with no variable: %+v; want ready, with no step", gone)
	}
	// A variable that can't be read: a note, and the repository isn't said to be set up for Local CI.
	gh.On(t, "variable list --repo o/unread", ghtest.Reply{Stderr: "HTTP 502: Bad Gateway\n", Code: 1})
	if unread := SetupFor(ctx, env, project("unread", gated, ""), profile.CIHosted); !unread.Ready || len(unread.Steps) != 1 || unread.Steps[0].Status != StepNote ||
		!strings.Contains(unread.Steps[0].Message, "cannot read the Actions variables of o/unread") {
		t.Errorf("GitHub-hosted CI with the variable unreadable: %+v; want ready, with one note", unread)
	}
	for _, c := range gh.Calls(t) {
		if args := strings.Join(c.Args, " "); !strings.HasPrefix(args, "variable list ") && !strings.HasPrefix(args, "api --include repos/o/") {
			t.Errorf("reading the setup ran gh %s; want only reads", args)
		}
	}
}

// The gate's text is the user guide's, word for word, so what Settings
// gives is what the guide shows (#81).
func TestLocalCIGateIsTheGuides(t *testing.T) {
	t.Parallel()
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "user-guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	// The block is in a numbered list item: each line is indented by three spaces.
	var block strings.Builder
	block.WriteString("   ```yaml\n")
	for _, line := range strings.SplitAfter(strings.TrimSuffix(LocalCIGate, "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			block.WriteString("   ")
		}
		block.WriteString(line)
	}
	block.WriteString("\n   ```\n")
	if !strings.Contains(string(guide), block.String()) {
		t.Errorf("docs/user-guide.md doesn't show the Local CI gate as doctor.LocalCIGate gives it, in a yaml block of its setup list:\n%s", block.String())
	}
}
