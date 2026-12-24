package inception

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/doctor"
	"prodcaptain/internal/factory/design"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// fixture is a run of the project demo, at lifecycle inception, whose
// profile and origin name o/r, and whose gh is the recording stub.
type fixture struct {
	worktree, home, runDir string
	gh                     *ghtest.Stub
	i                      Inception
}

const demoProfile = `{"version": 1, "id": "demo", "worktree": %q, "lifecycle": "%s",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "user_journey", "path": "docs/journeys.md"},
    {"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}]},
  "github": {"repo": "o/r", "base_branch": "main"}, "checks": []}`

func newFixture(t *testing.T, lifecycle string) fixture {
	t.Helper()
	worktree, _ := gittest.Clone(t)
	gittest.Git(t, worktree, "remote", "set-url", "origin", "https://github.com/o/r.git")
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	f := fixture{worktree: worktree, home: home, runDir: filepath.Join(home, "runs", "demo", "run-1"), gh: ghtest.New(t)}
	writeFile(t, filepath.Join(home, "projects", "demo.json"), fmt.Sprintf(demoProfile, worktree, lifecycle))
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "project-inception", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(f.runDir, runs.RunFile), string(run))
	f.i = Inception{Env: append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home, f.gh.Env()), Pacer: &ghx.Pacer{Clock: ghtest.NewClock()}}
	return f
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) input(with map[string]string) steps.Input {
	return steps.Input{StepID: "s", With: with, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.runDir}
}

func (f fixture) call(t *testing.T, name string, with map[string]string) steps.Result {
	t.Helper()
	res, err := f.i.Builtins()[name](context.Background(), f.input(with))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func (f fixture) ok(t *testing.T, name string) map[string]string {
	t.Helper()
	res := f.call(t, name, nil)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s: %s: %s (next: %s)", name, res.Outcome.Status, res.Outcome.Reason, res.Outcome.Next)
	}
	return res.Captures
}

// shape is a project shape whose setup block names o/r on main, with the
// labels core, release and docs, and the milestones MVP and Later.
const shape = "# Project shape\n\nOne repository.\n\n```json\n" + `{"repo": {"owner": "o", "name": "r", "visibility": "private", "base_branch": "main"},
 "labels": [{"name": "core", "family": "area", "color": "0052cc", "description": "Core"},
   {"name": "release", "family": "type", "color": "ededed", "description": "Release readiness"},
   {"name": "docs", "family": "type", "color": "0075ca", "description": "Documentation"}],
 "docs_label": "docs",
 "milestones": [{"title": "MVP", "description": "The first release"}, {"title": "Later", "description": "After it"}]}` + "\n```\n"

// started runs inception.start, writes the project shape and checks it.
func (f fixture) started(t *testing.T, text string) State {
	t.Helper()
	c := f.ok(t, StartName)
	writeFile(t, filepath.Join(f.worktree, filepath.FromSlash(c["shape"])), text)
	f.ok(t, CheckShapeName)
	s, _, err := ReadState(f.runDir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func page(text string) ghtest.Reply {
	return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text}
}

// writes are the stub's calls that change GitHub: anything but a list read.
func (f fixture) writes(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range f.gh.Calls(t) {
		call := strings.Join(c.Args, " ")
		if !strings.HasPrefix(call, "api --include --paginate ") {
			out = append(out, call)
		}
	}
	return out
}

func (f fixture) github(t *testing.T) (labels map[string][]string, docs string, milestones []string) {
	t.Helper()
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	var shape struct {
		GitHub struct {
			Labels     map[string][]string `json:"labels"`
			DocsLabel  string              `json:"docs_label"`
			Milestones []string            `json:"milestones"`
		} `json:"github"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		t.Fatal(err)
	}
	return shape.GitHub.Labels, shape.GitHub.DocsLabel, shape.GitHub.Milestones
}

// J8.11: inception.apply creates only the labels and milestones the
// repository lacks, in GitHub's case-insensitive match for labels, then
// records every one of the block in the profile, by GitHub's own names.
func TestApplyCreatesOnlyMissing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, profile.LifecycleInception)
	f.started(t, shape)
	f.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"Core"}]`))
	f.gh.Once(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Later"}]`))
	f.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"Core"},{"name":"release"},{"name":"docs"}]`))
	f.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Later"},{"title":"MVP"}]`))

	c := f.ok(t, ApplyName)
	want := []string{
		"label create --repo o/r --color ededed --description Release readiness -- release",
		"label create --repo o/r --color 0075ca --description Documentation -- docs",
		"api --include --method POST repos/o/r/milestones -f title=MVP -f description=The first release",
	}
	if got := f.writes(t); !slices.Equal(got, want) {
		t.Errorf("writes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if c["created"] != "3" {
		t.Errorf("created = %q; want 3", c["created"])
	}
	labels, docs, milestones := f.github(t)
	if !slices.Equal(labels["area"], []string{"Core"}) || !slices.Equal(labels["type"], []string{"docs", "release"}) || docs != "docs" ||
		!slices.Equal(milestones, []string{"Later", "MVP"}) {
		t.Errorf("profile github: labels %v, docs %q, milestones %v; want GitHub's names of every item of the block", labels, docs, milestones)
	}
	s, _, _ := ReadState(f.runDir)
	if s.Applied == nil || s.Applied.ShapeSHA256 != s.ShapeSHA256 {
		t.Errorf("state.applied = %+v; want the checked block's sha256", s.Applied)
	}
}

// J8.11, P6: inception.apply never deletes or edits a label or a milestone,
// even those the block doesn't name, and writes only creates.
func TestApplyNeverDeletes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, profile.LifecycleInception)
	f.started(t, shape)
	all := `[{"name":"core"},{"name":"release"},{"name":"docs"},{"name":"bug"},{"name":"wontfix"}]`
	f.gh.On(t, "api --include --paginate repos/o/r/labels", page(all))
	f.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"MVP"},{"title":"Later"},{"title":"Old"}]`))

	f.ok(t, ApplyName)
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("a repository with every item of the block was written to:\n%s", strings.Join(w, "\n"))
	}
	for _, c := range f.gh.Calls(t) {
		call := strings.Join(c.Args, " ")
		if strings.Contains(call, "bug") || strings.Contains(call, "wontfix") || strings.Contains(call, "Old") {
			t.Errorf("a call names an item the block doesn't: %s", call)
		}
	}

	// Each write it can make is a create.
	g := newFixture(t, profile.LifecycleInception)
	g.started(t, shape)
	g.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"bug"}]`))
	g.gh.Once(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Old"}]`))
	g.gh.On(t, "api --include --paginate repos/o/r/labels", page(all))
	g.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"MVP"},{"title":"Later"},{"title":"Old"}]`))
	g.ok(t, ApplyName)
	for _, w := range g.writes(t) {
		if !strings.HasPrefix(w, "label create ") && !strings.HasPrefix(w, "api --include --method POST repos/o/r/milestones ") {
			t.Errorf("a write that is not a create: %s", w)
		}
	}
	if n := len(g.writes(t)); n != 5 {
		t.Errorf("%d creates; want 5, one per item of the block", n)
	}
}

// crash stands for the process dying right after a write.
type crash struct{}

// P15: a run that dies right after a write, its first label create or its
// first milestone create, then resumes, creates nothing twice: the resume
// reads what exists afresh and creates only the rest.
func TestCrashAfterLabelCreate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		at   int    // the write the process dies after: shape has 3 labels, then 2 milestones
		last string // that write's end
	}{
		"label":     {1, "-- core"},
		"milestone": {4, "title=MVP -f description=The first release"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, profile.LifecycleInception)
			f.started(t, shape)
			f.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[]`))
			f.gh.Once(t, "api --include --paginate repos/o/r/milestones", page(`[]`))
			crashed, n := f, 0
			crashed.i.wrote = func() {
				if n++; n == tc.at {
					panic(crash{})
				}
			}
			func() {
				defer func() {
					if _, ok := recover().(crash); !ok {
						t.Fatalf("the apply did not reach write %d", tc.at)
					}
				}()
				crashed.call(t, ApplyName, nil)
			}()
			before := f.writes(t)
			if len(before) != tc.at || !strings.HasSuffix(before[tc.at-1], tc.last) {
				t.Fatalf("before the crash: %v; want %d writes, the last ending %q", before, tc.at, tc.last)
			}
			if labels, _, _ := f.github(t); labels != nil {
				t.Errorf("the profile was written before the setup finished: %v", labels)
			}
			// #190 review R4-1: what the stopped attempt created is recorded,
			// for the run's output (J7.4).
			if s, _, _ := ReadState(f.runDir); len(s.Created) != tc.at {
				t.Errorf("recorded after the crash: %v; want the %d items created", s.Created, tc.at)
			}

			// The resume: GitHub has what the crashed run created.
			var labels, milestones []string
			for _, c := range f.gh.Calls(t) {
				switch {
				case c.Args[0] == "label":
					labels = append(labels, `{"name":`+strconv.Quote(c.Args[len(c.Args)-1])+`}`)
				case slices.Contains(c.Args, "POST"):
					for _, a := range c.Args {
						if title, ok := strings.CutPrefix(a, "title="); ok {
							milestones = append(milestones, `{"title":`+strconv.Quote(title)+`}`)
						}
					}
				}
			}
			f.gh.Once(t, "api --include --paginate repos/o/r/labels", page("["+strings.Join(labels, ",")+"]"))
			f.gh.Once(t, "api --include --paginate repos/o/r/milestones", page("["+strings.Join(milestones, ",")+"]"))
			f.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"release"},{"name":"docs"}]`))
			f.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"MVP"},{"title":"Later"}]`))
			f.ok(t, ApplyName)
			counts := map[string]int{}
			for _, w := range f.writes(t) {
				counts[w]++
			}
			for w, n := range counts {
				if n > 1 {
					t.Errorf("%s ran %d times", w, n)
				}
			}
			if len(counts) != 5 {
				t.Errorf("%d distinct creates: %v; want 5, one per item of the block", len(counts), counts)
			}
			// Every attempt's creations, the crashed one's included, once each.
			s, _, _ := ReadState(f.runDir)
			if want := []string{"label core", "label release", "label docs", "milestone MVP", "milestone Later"}; !slices.Equal(s.Created, want) {
				t.Errorf("recorded after the resume: %v; want %v", s.Created, want)
			}
			labelsOf, _, titles := f.github(t)
			if len(labelsOf["area"]) != 1 || len(labelsOf["type"]) != 2 || !slices.Equal(titles, []string{"Later", "MVP"}) {
				t.Errorf("profile labels %v and milestones %v after the resume; want the block's", labelsOf, titles)
			}
		})
	}
}

// inception.apply applies only the block inception.check_shape checked, and
// only to the profile's repository, its origin.
func TestApplyRefusesAChangedShapeOrAnotherOrigin(t *testing.T) {
	t.Parallel()
	f := newFixture(t, profile.LifecycleInception)
	s := f.started(t, shape)
	path := filepath.Join(f.worktree, filepath.FromSlash(s.Shape))
	// Edited, or deleted, after its check: the next action puts back the
	// shape that was checked, from the copy the check kept.
	for what, change := range map[string]func(){
		"a changed shape": func() { writeFile(t, path, strings.Replace(shape, "MVP", "Beta", 1)) },
		"a deleted shape": func() { _ = os.Remove(path) },
	} {
		change()
		res := f.call(t, ApplyName, nil)
		cmd, _, _ := strings.Cut(strings.TrimPrefix(res.Outcome.Next, "put back the project shape that was checked with `"), "`")
		if res.Outcome.Status != steps.StatusFailed || !strings.HasPrefix(cmd, "cp ") || !strings.HasSuffix(res.Outcome.Next, "then `prodcaptain resume run-1`") {
			t.Fatalf("%s: %+v; want failed, putting back the checked shape, then a resume", what, res.Outcome)
		}
		if out, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil { // #nosec G204 -- the step's own next action
			t.Fatalf("%s: the next action %q: %v\n%s", what, cmd, err, out)
		}
		if text, _ := os.ReadFile(path); string(text) != shape {
			t.Errorf("%s: the next action put back %q; want the checked shape", what, text)
		}
	}
	gittest.Git(t, f.worktree, "remote", "set-url", "origin", "https://github.com/o/other.git")
	if res := f.call(t, ApplyName, nil); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "not the profile's repository o/r") {
		t.Errorf("another origin: %+v; want failed", res.Outcome)
	}
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("a refused apply wrote: %v", w)
	}
}

// inception.check_shape takes only a valid setup block for the profile's
// repository and base branch, with the release label.
func TestCheckShape(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ text, says string }{
		"no block":       {"# Project shape\n", "has no setup block"},
		"invalid":        {strings.Replace(shape, `"color": "0052cc"`, `"color": "blue"`, 1), "is not valid"},
		"another repo":   {strings.Replace(shape, `"name": "r"`, `"name": "x"`, 1), "names the repository o/x"},
		"another base":   {strings.Replace(shape, `"base_branch": "main"`, `"base_branch": "dev"`, 1), "names the base branch dev"},
		"no release":     {strings.Replace(shape, `"name": "release"`, `"name": "chore"`, 1), "has no release label"},
		"docs not label": {strings.Replace(shape, `"docs_label": "docs"`, `"docs_label": "wiki"`, 1), "is not valid"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, profile.LifecycleInception)
			c := f.ok(t, StartName)
			writeFile(t, filepath.Join(f.worktree, filepath.FromSlash(c["shape"])), tc.text)
			res := f.call(t, CheckShapeName, nil)
			if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, tc.says) || !strings.Contains(res.Outcome.Next, "prodcaptain resume run-1") {
				t.Errorf("outcome %+v; want failed, saying %q, with a resume", res.Outcome, tc.says)
			}
		})
	}
}

// inception.start records the greenfield selection the inception skills'
// guard reads, ignored by git, and the design record the plan reviews read;
// a resume keeps both.
func TestStartRecordsSelectionAndDesign(t *testing.T) {
	t.Parallel()
	f := newFixture(t, profile.LifecycleInception)
	c := f.ok(t, StartName)
	if err := guard.Greenfield(context.Background(), f.worktree, filepath.Join(f.home, "projects", "demo.json")); err != nil {
		t.Errorf("the greenfield guard refuses the run's selection: %v", err)
	}
	if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("the selection shows as a change: %q", status)
	}
	ds, ok, err := design.ReadState(f.runDir)
	if err != nil || !ok || ds.Entry != design.EntryInception || ds.Brief != "docs/brief.md" || ds.Plan != c["plan"] || ds.Manifest != "docs/plans/demo.contracts.json" ||
		!slices.Equal(ds.PlanInputs, []string{c["shape"], c["security"]}) {
		t.Errorf("design record %+v (%v, %v); want the inception's, for the product brief", ds, ok, err)
	}
	for _, out := range []string{c["research"], c["shape"], c["architecture"], c["security"], "docs/journeys.json"} {
		if !strings.Contains(c["prior_outputs"], out) {
			t.Errorf("prior_outputs %q lacks %s", c["prior_outputs"], out)
		}
	}
	again := f.ok(t, StartName)
	if again["plan"] != c["plan"] || again["base_git_sha"] != c["base_git_sha"] {
		t.Errorf("a resume renamed the outputs: %v; was %v", again, c)
	}

	// An active profile is reassessed by onboarding, never set up again.
	g := newFixture(t, profile.LifecycleActive)
	if res := g.call(t, StartName, nil); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "Onboard existing project") {
		t.Errorf("an active profile: %+v; want failed, pointing to onboarding", res.Outcome)
	}
}

// bare is a checkout with one commit and no profile, and a ProdCaptain home.
func bare(t *testing.T) (worktree, home string, i Inception) {
	t.Helper()
	worktree, _ = gittest.Clone(t)
	home = filepath.Join(t.TempDir(), ".prodcaptain")
	return worktree, home, Inception{Env: append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home)}
}

func check(t *testing.T, i Inception, worktree, confirmed string) steps.Outcome {
	t.Helper()
	return checkWith(t, i, worktree, map[string]string{"confirmed": confirmed})
}

func checkWith(t *testing.T, i Inception, worktree string, with map[string]string) steps.Outcome {
	t.Helper()
	in := steps.Input{StepID: "prerequisites", With: with, WorkingDir: worktree, ProjectRoot: worktree,
		RunDir: filepath.Join(t.TempDir(), "run-1")}
	res, err := i.Builtins()[CheckName](context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return res.Outcome
}

// J8.1: New project starts only with the operator's confirmation that no
// product is built and there is no delivery history, in a checkout with a
// commit that no profile names. Without the confirmation the run fails, for
// a new run, since a resume keeps the launch form's values.
func TestNewProjectRequiresConfirmation(t *testing.T) {
	t.Parallel()
	worktree, home, i := bare(t)
	for _, v := range []string{"", "yes", "Confirmed", "true"} {
		o := check(t, i, worktree, v)
		if o.Status != steps.StatusFailed || !strings.Contains(o.Reason, "confirmation") || !strings.Contains(o.Next, "nothing_built_yet=confirmed") ||
			!strings.Contains(o.Next, "prodcaptain abandon run-1") {
			t.Errorf("confirmed=%q: %+v; want failed, asking for the confirmation", v, o)
		}
	}
	// Nothing is recorded without the confirmation.
	if _, err := os.Stat(filepath.Join(worktree, filepath.FromSlash(guard.SelectionRecord))); err == nil {
		t.Errorf("a run without the confirmation recorded a greenfield selection")
	}
	if o := check(t, i, worktree, Confirmed); o.Status != steps.StatusOK {
		t.Errorf("confirmed: %+v; want ok", o)
	}

	// The other prerequisites, confirmation or not: a commit, and no profile.
	// A failed one records nothing.
	empty := filepath.Join(t.TempDir(), "empty")
	gittest.Git(t, "", "init", "-q", "-b", "main", empty)
	if o := check(t, i, empty, Confirmed); o.Status != steps.StatusBlocked || !strings.Contains(o.Reason, "has no commit") || !strings.Contains(o.Next, "prodcaptain resume run-1") {
		t.Errorf("no commit: %+v; want blocked, naming it", o)
	}
	if _, err := os.Stat(filepath.Join(empty, ".factory")); err == nil {
		t.Errorf("a blocked check wrote under .factory/")
	}
	writeFile(t, filepath.Join(home, "projects", "demo.json"), fmt.Sprintf(demoProfile, worktree, profile.LifecycleActive))
	if o := check(t, i, worktree, Confirmed); o.Status != steps.StatusBlocked || !strings.Contains(o.Reason, "the profile demo names the checkout") {
		t.Errorf("a profile: %+v; want blocked, naming it", o)
	}
}

// J8.1, J5: a New project run that stops after profile.init and before
// inception.start, such as at pin.verify, whose next action is to abandon it
// and run it again, leaves a profile New project still takes. inception.check
// recorded the greenfield selection for it before profile.init wrote it, so
// project.new and inception.check pass for the rerun, and the record shows
// as no change. A profile at inception with no record is still refused.
func TestStoppedNewProjectRunsAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	worktree, home, i := bare(t)
	if o := checkWith(t, i, worktree, map[string]string{"confirmed": Confirmed, "id": "demo"}); o.Status != steps.StatusOK {
		t.Fatalf("the first run's check: %+v; want ok", o)
	}
	if _, _, err := profile.Init(ctx, home, worktree, profile.InitOptions{ID: "demo"}); err != nil {
		t.Fatal(err)
	}
	// The run stops here. Its rerun checks the prerequisites again.
	if _, problems := guard.NewProject(ctx, home, worktree); len(problems) > 0 {
		t.Errorf("project.new refuses the stopped run's profile: %+v", problems)
	}
	if o := check(t, i, worktree, Confirmed); o.Status != steps.StatusOK {
		t.Errorf("the rerun's check: %+v; want ok", o)
	}
	if status := gittest.Git(t, worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("the selection shows as a change: %q", status)
	}

	// Without the record, the profile is refused, pointing to onboarding.
	if err := os.Remove(filepath.Join(worktree, filepath.FromSlash(guard.SelectionRecord))); err != nil {
		t.Fatal(err)
	}
	if o := check(t, i, worktree, Confirmed); o.Status != steps.StatusBlocked || !strings.Contains(o.Next, "Onboard existing project") {
		t.Errorf("an inception profile with no record: %+v; want blocked, pointing to onboarding", o)
	}

	// With no id, the record is for the id profile.init gives the checkout.
	other, otherHome, j := bare(t)
	if o := check(t, j, other, Confirmed); o.Status != steps.StatusOK {
		t.Fatalf("check: %+v", o)
	}
	if _, _, err := profile.Init(ctx, otherHome, other, profile.InitOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, problems := guard.NewProject(ctx, otherHome, other); len(problems) > 0 {
		t.Errorf("project.new refuses the stopped run's profile under its default id: %+v", problems)
	}
}

// The selection record stays out of git as the step's own git environment
// judges it: a global excludes file there that ignores .factory/ already
// adds no line to info/exclude, and without one the line is added.
func TestSelectionIgnoredWithStepGitEnv(t *testing.T) {
	t.Parallel()
	for name, globallyIgnored := range map[string]bool{"ignored globally": true, "not ignored": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			worktree, _, i := bare(t)
			env := i.Env
			if globallyIgnored {
				dir := t.TempDir()
				writeFile(t, filepath.Join(dir, "ignore"), ".factory/\n")
				writeFile(t, filepath.Join(dir, "config"), "[core]\n\texcludesFile = "+filepath.Join(dir, "ignore")+"\n")
				env = append(env, "GIT_CONFIG_GLOBAL="+filepath.Join(dir, "config")) // the last one wins
				i.Env = env
			}
			if o := check(t, i, worktree, Confirmed); o.Status != steps.StatusOK {
				t.Fatalf("check: %+v", o)
			}
			exclude, _ := os.ReadFile(filepath.Join(worktree, ".git", "info", "exclude"))
			if added := strings.Contains(string(exclude), ".factory/"); added == globallyIgnored {
				t.Errorf("info/exclude %q: added .factory/ = %v; want %v", exclude, added, !globallyIgnored)
			}
			status := exec.Command("git", "status", "--porcelain", "--untracked-files=all")
			status.Dir, status.Env = worktree, env
			if out, err := status.Output(); err != nil || len(out) > 0 {
				t.Errorf("git status in the step's environment: %q (%v); want the record ignored", out, err)
			}
		})
	}
}

// J8 trigger: missing documents alone never send a project to inception. A
// checkout whose profile maps no document that exists is refused by New
// project, in the run and in its prerequisite, and pointed to Onboard
// existing project; doctor's missing-document fix never names New project.
// A checkout with neither documents nor a profile still needs the operator's
// confirmation.
func TestMissingDocsNeverRouteToInception(t *testing.T) {
	t.Parallel()
	worktree, home, i := bare(t)
	for _, lifecycle := range []string{profile.LifecycleActive, profile.LifecycleInception} {
		writeFile(t, filepath.Join(home, "projects", "demo.json"), fmt.Sprintf(demoProfile, worktree, lifecycle))
		// No fix in this checkout lets the run continue, so its next action
		// ends it rather than resuming it (J5.1).
		want := "end this run with `prodcaptain abandon run-1`, then " + guard.OnboardFix
		if o := check(t, i, worktree, Confirmed); o.Status != steps.StatusBlocked || o.Next != want {
			t.Errorf("%s profile, every document missing: %+v; want blocked, with the next action %q", lifecycle, o, want)
		}
		env := doctor.Env{Home: home, Dir: worktree, Worktree: worktree, Getenv: func(string) string { return "" }}
		rep, err := doctor.Default.Prerequisites(context.Background(), env, []string{doctor.NewProjectCheck, doctor.ProfileDocsCheck})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range rep.Checks {
			switch c.ID {
			case doctor.NewProjectCheck:
				if c.Status != doctor.StatusProblem || len(c.Problems) != 1 || !strings.Contains(c.Problems[0].Fix, "Onboard existing project") {
					t.Errorf("%s: %+v; want a problem pointing to Onboard existing project", c.ID, c)
				}
			case doctor.ProfileDocsCheck:
				// The ADR folder that doesn't exist is no ADR yet, never a
				// missing document (#191).
				if len(c.Problems) != 3 {
					t.Errorf("%s: %d problems; want the three missing documents, and none for the ADR folder", c.ID, len(c.Problems))
				}
				for _, p := range c.Problems {
					if strings.Contains(p.Message, "adr_dir") {
						t.Errorf("a problem for the ADR folder that doesn't exist: %s", p.Message)
					}
					if strings.Contains(p.Fix, "New project") || strings.Contains(p.Fix, "inception") {
						t.Errorf("a missing document's fix routes to inception: %s", p.Fix)
					}
				}
			}
		}
	}
	// Doctor's own run never runs New project's prerequisite.
	if c, ok := doctor.Default.Lookup(doctor.NewProjectCheck); !ok || !c.PrerequisiteOnly {
		t.Errorf("%s is not a prerequisite-only check", doctor.NewProjectCheck)
	}

	other, _, j := bare(t)
	if o := check(t, j, other, ""); o.Status != steps.StatusFailed || !strings.Contains(o.Reason, "confirmation") {
		t.Errorf("no documents, no profile, no confirmation: %+v; want failed for the confirmation", o)
	}
}
