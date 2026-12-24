package profile

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"prodcaptain/internal/steps"
)

// gitIn runs git in dir, as a test's fixture step.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// project is a git checkout with one commit, in a folder of the given name,
// whose origin is the given URL with its default branch base, as a clone has
// it: origin/HEAD names it. No URL means no origin.
func project(t *testing.T, name, origin, base string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	if origin != "" {
		gitIn(t, root, "remote", "add", "origin", origin)
		gitIn(t, root, "update-ref", "refs/remotes/origin/"+base, "HEAD")
		gitIn(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+base)
	}
	// The path git gives, which a profile names: on a Mac, /var is a link.
	top, err := Toplevel(root)
	if err != nil {
		t.Fatal(err)
	}
	return top
}

// writeDocs writes the contract documents a new profile maps.
func writeDocs(t *testing.T, root string) {
	t.Helper()
	for _, d := range newDocs {
		path := filepath.Join(root, filepath.FromSlash(d.Path))
		if d.Role == "adr_dir" {
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("# "+d.Role+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// J1.1, J8.2, J1b.2: profile.init writes a valid format-1 profile at
// inception, which names the checkout as its worktree and takes its
// repository and base branch from origin, and keeps it on a second run.
func TestInitFromOrigin(t *testing.T) {
	t.Parallel()
	ctx, home := context.Background(), t.TempDir()
	root := project(t, "My Widgets", "git@github.com:acme/widgets.git", "trunk")

	got, problems, err := Init(ctx, home, root, InitOptions{})
	if err != nil || problems != nil {
		t.Fatalf("Init: %v %v", problems, err)
	}
	path := filepath.Join(home, "projects", "my-widgets.json")
	want := &Initialized{ID: "my-widgets", Path: path, Worktree: root, Lifecycle: LifecycleInception, Repo: "acme/widgets", BaseBranch: "trunk", Created: true}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Init (-want +got):\n%s", diff)
	}
	p, err := ForWorktree(home, root)
	if err != nil {
		t.Fatalf("the new profile doesn't load for its worktree: %v", err)
	}
	pr, err := p.Project()
	if err != nil {
		t.Fatal(err)
	}
	if pr.Lifecycle != LifecycleInception || !cmp.Equal(pr.Docs, newDocs) {
		t.Errorf("lifecycle %q, docs %v; want inception and %v", pr.Lifecycle, pr.Docs, newDocs)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// On resume, the profile is there already: kept, not written again.
	again, problems, err := Init(ctx, home, root, InitOptions{ID: "other"})
	if err != nil || problems != nil {
		t.Fatalf("Init again: %v %v", problems, err)
	}
	want.Created = false
	if diff := cmp.Diff(want, again); diff != "" {
		t.Errorf("Init again (-want +got):\n%s", diff)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("a second Init rewrote the profile:\n%s\nwas\n%s", after, before)
	}
	if _, err := os.Stat(filepath.Join(home, "projects", "other.json")); !os.IsNotExist(err) {
		t.Errorf("a second Init added a profile for the same checkout: %v", err)
	}
}

// OriginRepo reads every form of a github.com remote, as delivery does, and
// nothing else.
func TestOriginRepoForms(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := project(t, "o", "https://github.com/acme/widgets", "main")
	for url, want := range map[string]string{
		"https://github.com/acme/widgets":              "acme/widgets",
		"https://user:secret@GitHub.com/acme/widgets/": "acme/widgets",
		"http://github.com:80/acme/widgets.git":        "acme/widgets",
		"ssh://github.com/acme/widgets":                "acme/widgets",
		"ssh://git@github.com:22/acme/widgets.git":     "acme/widgets",
		"git+ssh://me@github.com/acme/widgets.git":     "acme/widgets",
		"git@github.com:acme/widgets.git":              "acme/widgets",
		"org-1@GITHUB.COM:acme/widgets":                "acme/widgets",
		"ssh://git@github.com:2222/acme/widgets.git":   "",
		"https://gitlab.com/acme/widgets.git":          "",
		"git@example.com:acme/widgets.git":             "",
		"https://github.com/acme":                      "",
		"/srv/git/widgets.git":                         "",
	} {
		gitIn(t, root, "remote", "set-url", "origin", url)
		if got := OriginRepo(ctx, root); got != want {
			t.Errorf("OriginRepo with origin %s = %q; want %q", url, got, want)
		}
	}
}

// The launch form's values win over origin's; with no origin, the profile
// names no repository, as a new project may not have one yet.
func TestInitFromForm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	home, root := t.TempDir(), project(t, "x", "https://github.com/acme/widgets.git", "main")
	got, problems, err := Init(ctx, home, root, InitOptions{ID: "shop", Repo: "acme/shop", BaseBranch: "develop"})
	if err != nil || problems != nil {
		t.Fatalf("Init: %v %v", problems, err)
	}
	if got.ID != "shop" || got.Repo != "acme/shop" || got.BaseBranch != "develop" {
		t.Errorf("Init = %+v; want the form's id, repository and base branch", got)
	}

	home, root = t.TempDir(), project(t, "new", "", "")
	got, problems, err = Init(ctx, home, root, InitOptions{})
	if err != nil || problems != nil {
		t.Fatalf("Init with no origin: %v %v", problems, err)
	}
	data, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, has := doc["github"]; has || got.Repo != "" {
		t.Errorf("a checkout with no origin got a repository: %s", data)
	}
}

// A reassessment of an active project keeps its profile, active, with its
// settings (J1b.2).
func TestInitKeepsActiveProfile(t *testing.T) {
	t.Parallel()
	home, root := t.TempDir(), project(t, "p", "https://github.com/acme/p", "main")
	doc := `{"version": 1, "id": "live", "worktree": ` + strconv.Quote(root) + `, "lifecycle": "active", "context": {"docs": []},
  "github": {"repo": "acme/p", "base_branch": "main"}, "budgets": {"remediation": 4}}`
	writeProfile(t, home, "live", doc)
	got, problems, err := Init(context.Background(), home, root, InitOptions{})
	if err != nil || problems != nil {
		t.Fatalf("Init: %v %v", problems, err)
	}
	if got.ID != "live" || got.Lifecycle != LifecycleActive || got.Created {
		t.Errorf("Init = %+v; want the active profile live, kept", got)
	}
	if data, _ := os.ReadFile(filepath.Join(home, "projects", "live.json")); string(data) != doc {
		t.Errorf("Init changed the active profile:\n%s", data)
	}
}

// profile.init refuses what it can't make a profile of, each with its fix,
// and writes nothing.
func TestInitProblems(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	noCommit := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(noCommit, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, noCommit, "init", "-q")
	for _, tc := range []struct {
		name, dir string
		opt       InitOptions
		message   string
		fix       string
	}{
		{"not a checkout", t.TempDir(), InitOptions{}, "is not in a git checkout", "git init"},
		{"no commit", noCommit, InitOptions{}, "has no commit", "git commit --allow-empty"},
		{"bad repository", project(t, "r", "", ""), InitOptions{Repo: "not a repo"}, "$.github.repo:", "choose another value"},
		{"bad id", project(t, "i", "", ""), InitOptions{ID: "-x"}, "$.id:", "choose another value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			got, problems, err := Init(ctx, home, tc.dir, tc.opt)
			if err != nil || got != nil || len(problems) != 1 {
				t.Fatalf("Init = %+v, %v, %v; want one problem", got, problems, err)
			}
			if p := problems[0]; !strings.Contains(p.Message, tc.message) || !strings.Contains(p.Fix, tc.fix) {
				t.Errorf("problem %+v; want a message with %q and a fix with %q", p, tc.message, tc.fix)
			}
			if entries, _ := os.ReadDir(filepath.Join(home, "projects")); len(entries) > 0 {
				t.Errorf("a refused Init wrote %v", entries)
			}
		})
	}
}

// J1b.7: profile.verify names each thing that fails, with its fix.
func TestVerifyFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("no profile", func(t *testing.T) {
		t.Parallel()
		_, problems, err := Verify(ctx, t.TempDir(), project(t, "p", "", ""))
		if err != nil || len(problems) != 1 || !strings.Contains(problems[0].Fix, "profile.init") {
			t.Errorf("Verify = %v, %v; want one problem whose fix is profile.init", problems, err)
		}
	})
	t.Run("documents, repository and base", func(t *testing.T) {
		t.Parallel()
		home, root := t.TempDir(), project(t, "p", "https://github.com/acme/real.git", "main")
		if _, problems, err := Init(ctx, home, root, InitOptions{Repo: "acme/other", BaseBranch: "gone"}); err != nil || problems != nil {
			t.Fatalf("Init: %v %v", problems, err)
		}
		writeDocs(t, root)
		if err := os.Remove(filepath.Join(root, "docs", "journeys.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, "docs", "adr")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "docs", "adr"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, problems, err := Verify(ctx, home, root)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, "projects", "p.json")
		want := []Problem{
			{Message: "the user_journey document docs/journeys.md is missing", Fix: "write docs/journeys.md, or correct its path under context.docs in " + path},
			{Message: "the adr_dir docs/adr/ is not a folder", Fix: "make it the folder of the ADRs, or correct its path under context.docs in " + path},
			{Message: "the profile names the repository acme/other, but origin is acme/real", Fix: `set github.repo to "acme/real" in ` + path + ", or point origin at acme/other"},
			{Message: "origin has no branch gone in this checkout", Fix: "run `git fetch origin` there, or set github.base_branch in " + path + " to origin's default branch"},
		}
		if diff := cmp.Diff(want, problems); diff != "" {
			t.Errorf("problems (-want +got):\n%s", diff)
		}
	})
	// An origin that doesn't resolve to a github.com repository fails, as
	// delivery would refuse it; one in another form GitHub gives verifies.
	for _, tc := range []struct {
		name, origin string
		want         []Problem
	}{
		{"no origin", "", []Problem{
			{Message: "the checkout has no origin remote", Fix: "add it with `git remote add origin https://github.com/acme/p.git`"},
			{Message: "origin has no branch main in this checkout", Fix: "run `git fetch origin` there, or set github.base_branch in {path} to origin's default branch"},
		}},
		{"origin not on GitHub", "https://gitlab.com/acme/p.git", []Problem{
			{Message: "origin is not a github.com repository, so it can't be compared with github.repo acme/p", Fix: "point origin at github.com/acme/p with `git remote set-url origin https://github.com/acme/p.git`"},
		}},
		{"origin with ssh's port", "ssh://git@github.com:22/acme/p.git", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, root := t.TempDir(), project(t, "p", tc.origin, "main")
			if _, problems, err := Init(ctx, home, root, InitOptions{Repo: "acme/p", BaseBranch: "main"}); err != nil || problems != nil {
				t.Fatalf("Init: %v %v", problems, err)
			}
			writeDocs(t, root)
			_, problems, err := Verify(ctx, home, root)
			if err != nil {
				t.Fatal(err)
			}
			for i := range tc.want {
				tc.want[i].Fix = strings.ReplaceAll(tc.want[i].Fix, "{path}", filepath.Join(home, "projects", "p.json"))
			}
			if diff := cmp.Diff(tc.want, problems); diff != "" {
				t.Errorf("problems (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("no repository or base", func(t *testing.T) {
		t.Parallel()
		home, root := t.TempDir(), project(t, "p", "", "")
		if _, problems, err := Init(ctx, home, root, InitOptions{}); err != nil || problems != nil {
			t.Fatalf("Init: %v %v", problems, err)
		}
		writeDocs(t, root)
		_, problems, err := Verify(ctx, home, root)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, "projects", "p.json")
		want := []Problem{
			{Message: "the profile names no GitHub repository", Fix: "set github.repo to owner/name in " + path},
			{Message: "the profile names no base branch", Fix: "set github.base_branch in " + path},
		}
		if diff := cmp.Diff(want, problems); diff != "" {
			t.Errorf("problems (-want +got):\n%s", diff)
		}
	})
}

// profile.activate sets lifecycle: active once the profile verifies, keeps
// every other setting, and leaves an active profile as it is (J8.12).
func TestActivate(t *testing.T) {
	t.Parallel()
	ctx, home := context.Background(), t.TempDir()
	root := project(t, "shop", "https://github.com/acme/shop", "main")
	if _, problems, err := Init(ctx, home, root, InitOptions{}); err != nil || problems != nil {
		t.Fatalf("Init: %v %v", problems, err)
	}

	// Not yet: its documents are missing. The ADR folder that doesn't exist
	// isn't one: no ADR yet (#191).
	r, problems, err := Activate(ctx, home, root)
	if err != nil || r != nil || len(problems) != len(newDocs)-1 || slices.ContainsFunc(problems, func(p Problem) bool { return strings.Contains(p.Message, "adr") }) {
		t.Fatalf("Activate before the documents = %+v, %v, %v; want a problem per document but the ADR folder", r, problems, err)
	}
	if p, _ := Load(home, "shop"); p == nil || mustProject(t, p).Lifecycle != LifecycleInception {
		t.Fatal("a refused Activate changed the lifecycle")
	}

	// Every document but the ADR folder: no ADR yet, which git can't keep
	// as an empty folder, still activates (#191).
	writeDocs(t, root)
	if err := os.Remove(filepath.Join(root, "docs", "adr")); err != nil {
		t.Fatal(err)
	}
	r, problems, err = Activate(ctx, home, root)
	if err != nil || problems != nil {
		t.Fatalf("Activate: %v %v", problems, err)
	}
	path := filepath.Join(home, "projects", "shop.json")
	if diff := cmp.Diff(&Activated{ID: "shop", Path: path, Lifecycle: LifecycleActive, Changed: true}, r); diff != "" {
		t.Errorf("Activate (-want +got):\n%s", diff)
	}
	p, err := Load(home, "shop")
	if err != nil {
		t.Fatalf("the active profile doesn't load: %v", err)
	}
	if repo, base, _ := p.GitHub(); mustProject(t, p).Lifecycle != LifecycleActive || repo != "acme/shop" || base != "main" {
		t.Errorf("after Activate: %s", p.Doc)
	}

	r, problems, err = Activate(ctx, home, root)
	if err != nil || problems != nil || r.Changed {
		t.Errorf("Activate again = %+v, %v, %v; want unchanged", r, problems, err)
	}
}

func mustProject(t *testing.T, p *Profile) Project {
	t.Helper()
	pr, err := p.Project()
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

// The built-ins are registered under their names, and a problem parks the
// run as blocked, with every fix and the resume in its next action.
func TestProfileBuiltins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PRODCAPTAIN_HOME", home)
	Register()
	for _, name := range []string{InitName, VerifyName, ActivateName} {
		if _, ok := steps.Lookup(name); !ok {
			t.Errorf("%s is not registered", name)
		}
	}
	root := project(t, "site", "https://github.com/acme/site", "main")
	in := steps.Input{StepID: "init", ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1"), With: map[string]string{}}
	initStep, _ := steps.Lookup(InitName)
	res, err := initStep(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("profile.init = %+v, %v", res, err)
	}
	if want := map[string]string{"id": "site", "path": filepath.Join(home, "projects", "site.json"), "lifecycle": "inception", "created": "true"}; !cmp.Equal(want, res.Captures) {
		t.Errorf("captures %v; want %v", res.Captures, want)
	}

	verify, _ := steps.Lookup(VerifyName)
	res, err = verify(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Status != steps.StatusBlocked ||
		!strings.Contains(res.Outcome.Reason, "the brief document docs/brief.md is missing") ||
		!strings.HasSuffix(res.Outcome.Next, ", then `prodcaptain resume run-1`") {
		t.Errorf("profile.verify with no documents = %+v; want blocked, naming each and the resume", res.Outcome)
	}

	// A bad launch-form value comes back on a resume, so the run ends for a
	// new one with another value; following that clears it.
	other := project(t, "shop", "", "")
	bad := steps.Input{StepID: "init", ProjectRoot: other, RunDir: filepath.Join(t.TempDir(), "run-2"), With: map[string]string{"repo": "not a repo"}}
	res, err = initStep(context.Background(), bad)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Status != steps.StatusBlocked || strings.Contains(res.Outcome.Next, "prodcaptain resume") ||
		!strings.HasSuffix(res.Outcome.Next, "choose another value in the form, then end this run with `prodcaptain abandon run-2` and start the workflow again with the new value") {
		t.Errorf("profile.init with a bad repository = %+v; want blocked, ending the run instead of resuming it", res.Outcome)
	}
	again := steps.Input{StepID: "init", ProjectRoot: other, RunDir: filepath.Join(t.TempDir(), "run-3"), With: map[string]string{"repo": "acme/shop"}}
	if res, err = initStep(context.Background(), again); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("profile.init in a new run with another value = %+v, %v; want ok", res, err)
	}
}
