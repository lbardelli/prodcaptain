package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/profile"
)

// #81 (J1.6): choosing where CI runs reads, at once, the CI setup of each
// project the choice applies to, and says what is missing. config set names
// every project that takes the mode from the settings, and none that sets its
// own; profile set, its one project. Going back to GitHub-hosted CI with the
// variable still local says so, with the fix. ci variable changes the
// repository on GitHub only when --confirm names it; setup --allow=hosted_ci
// --profile allows hosted_ci for a project that isn't the open one. Once
// each step is done, the project's setup is ready.
func TestChoosingCIModeReadsEachProjectsSetup(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	gh := ghtest.New(t)
	vars := map[string]string{"PRODCAPTAIN_HOME": home, "PATH": os.Getenv("PATH"), "PRODCAPTAIN_GH": gh.Path}
	project := func(id, own string) string {
		t.Helper()
		root := gitRepo(t, map[string]string{".github/workflows/ci.yml": "on: pull_request\n"})
		for _, args := range [][]string{
			{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c"},
			{"update-ref", "refs/remotes/origin/main", "HEAD"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		writeFiles(t, home, map[string]string{"projects/" + id + ".json": `{"version": 1, "id": "` + id + `", "worktree": "` + root + `",
			"context": {"docs": []}, "github": {"repo": "o/` + id + `", "base_branch": "main"}` + own + `,
			"checks": [{"id": "test", "command": "true", "required": true, "timeout_s": 60}]}`})
		return root
	}
	alpha := project("alpha", "")
	project("beta", "")
	project("gamma", `, "ci": {"mode": "hosted"}`)
	gh.On(t, "variable list --repo o/alpha", ghtest.Reply{Stdout: `[]`})
	gh.On(t, "variable list --repo o/beta", ghtest.Reply{Stdout: `[{"name": "PRODCAPTAIN_CI", "value": "local"}]`})
	gh.On(t, "variable list --repo o/gamma", ghtest.Reply{Stdout: `[{"name": "PRODCAPTAIN_CI", "value": "local"}]`})
	gh.On(t, "api --include repos/", ghtest.Reply{Stdout: `[]`})
	gh.On(t, "variable set ", ghtest.Reply{})

	type setup struct {
		Project string `json:"project"`
		Mode    string `json:"mode"`
		Ready   bool   `json:"ready"`
		Steps   []struct {
			ID      string   `json:"id"`
			Status  string   `json:"status"`
			Action  []string `json:"action"`
			Confirm *struct {
				Title string `json:"title"`
			} `json:"confirm"`
		} `json:"steps"`
	}
	type report struct {
		Mode     string  `json:"mode"`
		Notice   string  `json:"notice"`
		Projects []setup `json:"projects"`
	}
	cli := func(dir string, args ...string) (doc, string) {
		t.Helper()
		if i := slices.Index(args, "--"); i >= 0 {
			args = slices.Insert(args, i, "--json")
		} else {
			args = append(args, "--json")
		}
		_, stdout, _ := invoke(t, "darwin", "arm64", vars, dir, args...)
		return decode(t, stdout), stdout
	}
	reportOf := func(d doc) report {
		t.Helper()
		var r struct {
			CI *report `json:"ci"`
		}
		if err := json.Unmarshal(d.Result, &r); err != nil || r.CI == nil {
			t.Fatalf("no ci report in %s (%v)", d.Result, err)
		}
		return *r.CI
	}
	step := func(s setup, id string) (string, []string) {
		for _, st := range s.Steps {
			if st.ID == id {
				return st.Status, st.Action
			}
		}
		return "", nil
	}
	names := func(r report) []string {
		var out []string
		for _, s := range r.Projects {
			out = append(out, s.Project)
		}
		return out
	}
	writes := func() []string {
		var out []string
		for _, c := range gh.Calls(t) {
			if args := strings.Join(c.Args, " "); !strings.HasPrefix(args, "variable list ") && !strings.HasPrefix(args, "api --include ") {
				out = append(out, args)
			}
		}
		return out
	}

	// Local CI for all projects: alpha and beta take it from the settings,
	// and gamma, which sets its own mode, is not named.
	d, _ := cli(home, "config", "set", "ci.mode", "local")
	r := reportOf(d)
	if d.Error != nil || r.Mode != profile.CILocal || !strings.Contains(r.Notice, "a pull request you open by hand needs Review a PR") ||
		!slices.Equal(names(r), []string{"alpha", "beta"}) {
		t.Fatalf("config set ci.mode local: %+v, %+v; want Local CI, the notice, and the setup of alpha and beta", d.Error, r)
	}
	for _, s := range r.Projects {
		if s.Ready || s.Mode != profile.CILocal {
			t.Errorf("%s with no gate: %+v; want Local CI, not ready", s.Project, s)
		}
	}
	if status, action := step(r.Projects[0], "variable"); status != "missing" || !slices.Equal(action, []string{"ci", "variable", "local", "--profile=alpha", "--confirm=o/alpha"}) {
		t.Errorf("alpha's variable: %s %q; want missing, with the command that sets it", status, action)
	}
	if status, _ := step(r.Projects[1], "variable"); status != "done" {
		t.Errorf("beta's variable, already local: %s; want done", status)
	}
	if status, _ := step(r.Projects[0], "gate"); status != "missing" {
		t.Errorf("alpha's gate: %s; want missing", status)
	}
	// config get carries the same, for Settings.
	d, _ = cli(alpha, "config", "get")
	var view struct {
		LocalCI []setup `json:"local_ci"`
		Notice  string  `json:"local_ci_notice"`
	}
	if err := json.Unmarshal(d.Result, &view); err != nil || len(view.LocalCI) != 2 || view.LocalCI[0].Ready || view.Notice == "" {
		t.Errorf("config get with Local CI for all projects: %s; want the two projects, not ready, and the notice", d.Result)
	}

	// The variable changes the repository on GitHub: refused, and nothing
	// written, until --confirm names the repository.
	for _, args := range [][]string{
		{"ci", "variable", "local", "--profile=alpha"},
		{"ci", "variable", "local", "--profile=alpha", "--confirm=o/beta"},
	} {
		d, _ = cli(home, args...)
		if d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, "This changes o/alpha on GitHub") ||
			!strings.Contains(d.Error.Message, "--confirm=o/alpha") || len(writes()) != 0 {
			t.Errorf("%q: %+v; want it refused, naming the repository and the change, with nothing written (%q)", args, d.Error, writes())
		}
	}
	d, _ = cli(home, "ci", "variable", "local", "--profile=alpha", "--confirm=o/alpha")
	if w := writes(); d.Error != nil || !slices.Equal(w, []string{"variable set PRODCAPTAIN_CI --repo o/alpha --body local"}) {
		t.Errorf("ci variable local, confirmed: %+v; want the variable set on o/alpha only, got %q", d.Error, w)
	}
	// An empty --profile= names no project: refused, and the open folder's project keeps its permissions.
	if d, _ = cli(alpha, "setup", "--allow=hosted_ci", "--profile="); d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, "--profile= names no profile") {
		t.Errorf("setup --allow=hosted_ci --profile= in alpha's folder: %+v; want it refused, naming the empty --profile=", d.Error)
	}
	if alphaProfile, _ := profile.Load(home, "alpha"); alphaProfile != nil {
		if perm, _ := alphaProfile.Permissions(); perm.Allows(profile.UseHostedCI) {
			t.Errorf("the open folder's project alpha after setup --allow=hosted_ci --profile=: hosted_ci allowed; want it unchanged")
		}
	}
	// hosted_ci, for a project that is not the open folder's.
	if d, _ = cli(alpha, "setup", "--allow=hosted_ci", "--profile=gamma"); d.Error != nil {
		t.Fatalf("setup --allow=hosted_ci --profile=gamma: %+v", d.Error)
	}
	gamma, err := profile.Load(home, "gamma")
	if err != nil {
		t.Fatal(err)
	}
	if perm, _ := gamma.Permissions(); !perm.Allows(profile.UseHostedCI) {
		t.Errorf("gamma's permissions after setup --allow=hosted_ci --profile=gamma: %+v; want hosted_ci allowed", perm)
	}
	if alphaProfile, _ := profile.Load(home, "alpha"); alphaProfile != nil {
		if perm, _ := alphaProfile.Permissions(); perm.Allows(profile.UseHostedCI) {
			t.Errorf("the open folder's project alpha: hosted_ci allowed; want only gamma changed")
		}
	}
	if d, _ = cli(home, "setup", "--profile=gamma", "--diagnose"); d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("setup --diagnose --profile=gamma: %+v; want --profile refused outside --allow, --deny and --review", d.Error)
	}

	// profile set names only its project: gamma, with its variable local,
	// its gate merged and hosted_ci allowed, is ready.
	writeFiles(t, gamma.Worktree, map[string]string{".github/workflows/ci.yml": "on: pull_request\n# reads " + profile.LocalCIContext + "\n"})
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "gate"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = gamma.Worktree
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	d, _ = cli(home, "profile", "set", "ci.mode", "--profile=gamma", "--", "local")
	r = reportOf(d)
	if d.Error != nil || r.Mode != profile.CILocal || !slices.Equal(names(r), []string{"gamma"}) || !r.Projects[0].Ready {
		t.Errorf("profile set ci.mode local for gamma, set up: %+v, %+v; want gamma alone, ready", d.Error, r)
	}

	// Back to GitHub-hosted CI for all projects: alpha and beta take it, and
	// beta's variable is still local, which is said at once, with the
	// confirmed command that deletes it.
	d, stdout := cli(home, "config", "set", "ci.mode", "hosted")
	r = reportOf(d)
	if d.Error != nil || r.Mode != profile.CIHosted || r.Notice != "" || !slices.Equal(names(r), []string{"alpha", "beta"}) {
		t.Fatalf("config set ci.mode hosted: %+v, %s; want alpha and beta, which take the mode from the settings", d.Error, stdout)
	}
	if !r.Projects[0].Ready || len(r.Projects[0].Steps) != 0 {
		t.Errorf("alpha back on GitHub-hosted CI, with no variable: %+v; want nothing to do", r.Projects[0])
	}
	if status, action := step(r.Projects[1], "variable"); status != "warning" || r.Projects[1].Ready ||
		!slices.Equal(action, []string{"ci", "variable", "hosted", "--profile=beta", "--confirm=o/beta"}) {
		t.Errorf("beta back on GitHub-hosted CI with the variable still local: %+v; want a warning with the command that deletes it", r.Projects[1])
	}

	// People get the same as text.
	_, text, _ := invoke(t, "darwin", "arm64", vars, home, "config", "set", "ci.mode", "local")
	for _, want := range []string{
		"ci.mode = local\n",
		"In Local CI, every pull request from the repository's own branches waits for a passing local result",
		"project alpha (o/alpha): Local CI is not ready\n",
		"  missing: no workflow on origin/main that runs on pull requests reads ProdCaptain's local result",
		"    text to add, in a pull request:\n# In each job whose checks",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("config set ci.mode local printed %q; want it to hold %q", text, want)
		}
	}
	// The notice comes before the change is saved, and so before the line that says it was.
	notice := "In Local CI, every pull request from the repository's own branches waits for a passing local result"
	if n, saved := strings.Index(text, notice), strings.Index(text, "ci.mode = local\n"); n < 0 || saved < 0 || n > saved {
		t.Errorf("config set ci.mode local printed %q; want the notice before ci.mode = local", text)
	}
	// A project that drops its own mode while the settings choose Local CI is told first too.
	_, text, _ = invoke(t, "darwin", "arm64", vars, home, "profile", "set", "ci.mode", "--profile=gamma", "--", "")
	if n, saved := strings.Index(text, notice), strings.Index(text, "ci.mode is not set in "); n < 0 || saved < 0 || n > saved {
		t.Errorf("profile set ci.mode \"\" for gamma, with the settings on Local CI, printed %q; want the notice before the saved line", text)
	}
	// Going back to GitHub-hosted CI tells nothing of Local CI.
	if _, text, _ = invoke(t, "darwin", "arm64", vars, home, "profile", "set", "ci.mode", "--profile=gamma", "--", "hosted"); strings.Contains(text, notice) {
		t.Errorf("profile set ci.mode hosted printed %q; want no Local CI notice", text)
	}

	// Settings that can't be read refuse ci variable before it writes: the repository stays as it was.
	before := len(writes())
	writeFiles(t, home, map[string]string{"config.json": "{"})
	if d, _ = cli(home, "ci", "variable", "hosted", "--profile=alpha", "--confirm=o/alpha"); d.Error == nil {
		t.Errorf("ci variable hosted with unreadable settings: no error; want it refused")
	}
	if w := writes(); len(w) != before {
		t.Errorf("ci variable hosted with unreadable settings wrote %q; want no write to GitHub", w[before:])
	}
}
