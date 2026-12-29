package doctor

import (
	"context"
	"os"
	"path/filepath"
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
	root := gitTree(t, map[string]string{".github/workflows/ci.yml": "name: CI\n"}, nil)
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
	write(t, root, map[string]string{".github/workflows/ci.yml": "name: CI\n# reads " + profile.LocalCIContext + "\n"})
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
