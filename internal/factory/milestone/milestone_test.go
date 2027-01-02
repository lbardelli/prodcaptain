package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// fixture is a deliver-milestone run of the project demo, which delivers to
// o/r: its run folder, which holds the worktree's claim, the recording gh
// stub, a fake clock and fake child runs.
type fixture struct {
	home, worktree, dir string
	gh                  *ghtest.Stub
	clock               *ghtest.Clock
	children            *fakeChildren
	power               *fakePower
	runner              Runner
}

// newFixture makes the run. profileExtra is added to the profile's fields,
// and budgets are the run's pinned budgets.
func newFixture(t *testing.T, profileExtra string, budgets map[string]int) *fixture {
	t.Helper()
	f := newFixtureGH(t, profileExtra, budgets)
	// GitHub is in reach, and has no pull request of an earlier run.
	f.gh.On(t, "api --include rate_limit", ok(`{"resources": {}}`))
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=open&per_page=100", ok(`[]`))
	return f
}

// newFixtureGH is newFixture with no reply yet to GitHub's rate_limit read,
// which tells whether GitHub is in reach, or to its list of open pull
// requests.
func newFixtureGH(t *testing.T, profileExtra string, budgets map[string]int) *fixture {
	t.Helper()
	f := &fixture{home: t.TempDir(), gh: ghtest.New(t), clock: ghtest.NewClock()}
	f.worktree, _ = gittest.Clone(t)
	w, _ := json.Marshal(f.worktree)
	github := `"github": {"repo": "o/r", "base_branch": "main"}`
	if strings.Contains(profileExtra, `"github"`) {
		github = "" // profileExtra sets its own
	}
	docs := `"context": {"docs": []}`
	if strings.Contains(profileExtra, `"context"`) {
		docs = "" // profileExtra sets its own
	}
	fields := slices.DeleteFunc([]string{docs, github, profileExtra}, func(s string) bool { return s == "" })
	write(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active", `+strings.Join(fields, ", ")+`}`)
	f.dir = filepath.Join(runs.RunsDir(f.home), "demo", "m-1")
	writeRun(t, f.dir, runs.Run{ID: "m-1", Workflow: "deliver-milestone", Project: "demo", Worktree: f.worktree})
	if err := profile.WritePins(f.dir, profile.Pins{Budgets: budgets}); err != nil {
		t.Fatal(err)
	}
	gitDir, err := claim.GitDir(f.worktree)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, "m-1"); err != nil {
		t.Fatal(err)
	}
	f.children = &fakeChildren{t: t, home: f.home, status: map[string]runs.Info{}}
	f.power = &fakePower{}
	f.runner = Runner{Env: append(os.Environ(), "PRODCAPTAIN_HOME="+f.home, f.gh.Env()), Clock: f.clock, Children: f.children, Power: f.power}
	// The run's round is done, with no change and nothing to do by hand, so
	// milestone.next picks issues (J3b.8): the operator accepted its lists,
	// with no contracts gate and no manifest. The round's own tests start
	// without one (reported).
	f.setRound(t, Round{V: 1, Needed: true, Approved: true, Listed: true, Unchanged: true,
		Input: ".prodcaptain/runs/m-1/" + RoundInput, ListsSHA256: strings.Repeat("e", 64)})
	// So is its release-candidate branch (J3b.9).
	f.setLedger(t, Ledger{V: 1, Repo: "o/r", RC: &RC{Branch: rcStage6, Base: "main", Described: true}})
	return f
}

// setRound writes the run's round.
func (f *fixture) setRound(t *testing.T, r Round) {
	t.Helper()
	if err := stateio.WriteJSONDurable(filepath.Join(f.dir, RoundFile), r); err != nil {
		t.Fatal(err)
	}
}

// fakePower records the process IDs it keeps the Mac awake for.
type fakePower struct {
	mu      sync.Mutex
	pids    []int
	fail    error
	battery bool
}

func (p *fakePower) KeepAwake(pid int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return p.fail
	}
	p.pids = append(p.pids, pid)
	return nil
}

func (p *fakePower) OnBattery(context.Context) (bool, error) { return p.battery, nil }

// call runs the built-in name with with.
func (f *fixture) call(t *testing.T, ctx context.Context, name string, with map[string]string) (steps.Result, error) {
	t.Helper()
	return f.runner.builtins()[name](ctx, steps.Input{StepID: name, With: with, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.dir})
}

// ledger is the run's ledger as written.
func (f *fixture) ledger(t *testing.T) Ledger {
	t.Helper()
	led, err := ReadLedger(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	return led
}

// setLedger writes the run's ledger.
func (f *fixture) setLedger(t *testing.T, led Ledger) {
	t.Helper()
	data, err := json.Marshal(led)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.dir, LedgerFile), string(data))
}

// milestone makes the stub answer milestone 6, open, and its open issues.
func (f *fixture) milestone(t *testing.T, issues string) {
	t.Helper()
	f.gh.On(t, "api --include repos/o/r/milestones/6", ok(`{"number": 6, "title": "Stage 6", "html_url": "https://github.com/o/r/milestone/6", "state": "open"}`))
	f.gh.On(t, "api --include --paginate repos/o/r/issues?milestone=6&state=open&per_page=100", ok(issues))
	// No pull request of an earlier run is merged into the milestone's
	// release-candidate branch (J3b.9).
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed", ok(`[]`))
}

// ghCalls are the stub's runs, each as its space-joined arguments.
func (f *fixture) ghCalls(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range f.gh.Calls(t) {
		out = append(out, strings.Join(c.Args, " "))
	}
	return out
}

func ok(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }

// openIssue is one issue of the milestone, as GitHub's REST API lists it.
func openIssue(n int, body string, labels ...string) string {
	ls := make([]string, len(labels))
	for i, l := range labels {
		ls[i] = fmt.Sprintf(`{"name": %q}`, l)
	}
	b, _ := json.Marshal(body)
	return fmt.Sprintf(`{"number": %d, "title": "Issue %d", "body": %s, "html_url": "https://github.com/o/r/issues/%d", "state": "open", "labels": [%s]}`,
		n, n, b, n, strings.Join(ls, ", "))
}

func page(issues ...string) string { return "[" + strings.Join(issues, ", ") + "]" }

// fakeChildren are child runs whose drives a script decides.
type fakeChildren struct {
	t      *testing.T
	home   string
	mu     sync.Mutex
	status map[string]runs.Info
	drives int
	// abandoned are the IDs of the children abandoned, in order.
	abandoned []string
	// drive, when set, is the status the child has after drive n (from 1).
	drive func(ctx context.Context, dir string, n int) runs.Info
	// repinned are the IDs of the children Repin found failed on a refused
	// model, in order.
	repinned []string
}

func (c *fakeChildren) Start(_ string, issue int) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := fmt.Sprintf("child-%d", issue)
	dir := filepath.Join(runs.RunsDir(c.home), "demo", id)
	writeRun(c.t, dir, runs.Run{ID: id, Workflow: ChildWorkflow, Project: "demo", Within: "m-1"})
	c.status[dir] = runs.Info{Run: runs.Run{ID: id}, Status: runs.Interrupted}
	return dir, nil
}

func (c *fakeChildren) Drive(ctx context.Context, dir string) (runs.Info, error) {
	c.mu.Lock()
	c.drives++
	n := c.drives
	c.mu.Unlock()
	info := runs.Info{Status: runs.Completed}
	if c.drive != nil {
		info = c.drive(ctx, dir, n)
	}
	// A closeout that found no change has no readiness record: its delivery
	// ledger records the issue it closed with its report (#71).
	if l, err := deliver.ReadLedger(dir); info.Status == runs.Completed && (err != nil || l.Closed == nil) {
		ready(c.t, dir, 5, head)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status[dir] = info
	return info, nil
}

func (c *fakeChildren) Status(dir string) (runs.Info, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status[dir], nil
}

// Idle takes the child's run lock, as runs.Idle does, so a test that holds
// it stands for the child's own driver; the status is the script's.
func (c *fakeChildren) Idle(dir string, do func(runs.Info) error) (runs.Info, error) {
	active, err := runlock.Acquire(dir)
	if err != nil {
		return runs.Info{}, err
	}
	if active > 0 {
		info, _ := c.Status(dir)
		info.Status = runs.Running
		return info, nil
	}
	defer runlock.Delete(dir)
	info, _ := c.Status(dir)
	if info.Status == runs.Running {
		return info, nil
	}
	return info, do(info)
}

func (c *fakeChildren) Abandon(dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	info := c.status[dir]
	info.Status, info.Park = runs.Abandoned, nil
	c.status[dir] = info
	c.abandoned = append(c.abandoned, filepath.Base(dir))
	return nil
}

// Repin records a child that failed on a model its CLI refused: Runs.Repin
// pins its role as the milestone run does (TestRepinTakesTheMilestonePin).
func (c *fakeChildren) Repin(_, dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status[dir].ModelRefused != nil {
		c.repinned = append(c.repinned, filepath.Base(dir))
	}
	return nil
}

func (c *fakeChildren) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.drives
}

// head is the head a child's readiness approves.
const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// quota is a child parked on quota, with reset its reset time or none.
func quota(reset time.Time) runs.Info {
	data := runs.QuotaPark{Structured: true}
	if !reset.IsZero() {
		data.ResetsAt = reset.UTC().Format(time.RFC3339)
	}
	return runs.Info{Status: string(model.ParkQuota), Park: &model.Park{Kind: model.ParkQuota, Step: "implement", Reason: "the account hit its usage limit", Data: data}}
}

// ready writes the readiness record of the child in dir.
func ready(t *testing.T, dir string, pr int, at string) {
	t.Helper()
	s := review.Summary{Outcome: "ready", PR: &review.PR{Number: pr, URL: fmt.Sprintf("https://github.com/o/r/pull/%d", pr)}, HeadSHA: &at}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, review.ReadinessFile), string(data))
}

func writeRun(t *testing.T, dir string, r runs.Run) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, runs.RunFile), string(data))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitReasons are the ledger's waiting issues, as "#<n>: <reason>".
func waitReasons(led Ledger) []string {
	var out []string
	for _, w := range led.Waiting {
		out = append(out, fmt.Sprintf("#%d: %s", w.Issue, w.Reason))
	}
	return out
}

// TestSkipsReleaseLabel: an issue labelled release is never picked, in any
// case, whether or not milestone_runner.exclude_labels names it, and so is
// one with a label it names (J3b.1, P28).
func TestSkipsReleaseLabel(t *testing.T) {
	for name, extra := range map[string]string{
		"no runner settings":    "",
		"other excluded labels": `"milestone_runner": {"exclude_labels": ["wontdo"]}`,
		"release excluded too":  `"milestone_runner": {"exclude_labels": ["release", "wontdo"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, extra, nil)
			issues := []string{openIssue(1, "", "release"), openIssue(2, "", "Release", "feature")}
			wantWaiting := []string{"#1: label release", "#2: label Release"}
			if extra != "" {
				issues = append(issues, openIssue(3, "", "WontDo"))
				wantWaiting = append(wantWaiting, "#3: label WontDo")
			}
			f.milestone(t, page(append(issues, openIssue(4, ""))...))
			res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("next = %+v, %v; want ok", res.Outcome, err)
			}
			if res.Captures["done"] != "false" || res.Captures["issue"] != "4" {
				t.Fatalf("next picked %q (done %q), want #4, the only issue with no excluded label", res.Captures["issue"], res.Captures["done"])
			}
			if got := waitReasons(f.ledger(t)); !slices.Equal(got, wantWaiting) {
				t.Errorf("waiting = %q, want %q", got, wantWaiting)
			}

			// With #4 delivered, only excluded issues are left: the run
			// is done, and the release issue was never picked.
			led := f.ledger(t)
			led.Items[0].State = StateMerged
			f.setLedger(t, led)
			res, err = f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
			if err != nil || res.Captures["done"] != "true" {
				t.Fatalf("next = %+v %v, %v; want done", res.Outcome, res.Captures, err)
			}
			for _, it := range f.ledger(t).Items {
				if it.Issue != 4 {
					t.Errorf("the ledger picked #%d, which has an excluded label", it.Issue)
				}
			}
		})
	}
}

// TestBlockedByDependencyWaits: an issue waits while an issue its
// Dependencies section says it is blocked by is open, in the milestone or
// not, in this repository or another, and while GitHub can't say; a closed
// blocker, and a "blocked by" outside that section, hold nothing (J3b.2).
func TestBlockedByDependencyWaits(t *testing.T) {
	f := newFixture(t, "", nil)
	f.milestone(t, page(
		openIssue(1, "## Dependencies / blockers\n- Blocked by #50 — the engine\n"),
		openIssue(2, "## Dependencies\n- Blocked by #3\n\n## Acceptance criteria\n- [ ] done\n"),
		openIssue(3, "Not blocked by #50: this line is outside the Dependencies section.\n"),
		openIssue(4, "## Dependencies\n- Blocked by other/repo#9\n- Blocked by #60\n"),
		openIssue(5, "## Dependencies\n- Blocked by #70\n"),
		// Fenced code is not read: a fenced "# ..." line doesn't end the
		// section, and a fenced Dependencies example blocks nothing.
		openIssue(6, "## Dependencies\n```sh\n# order matters\n```\n- Blocked by #50\n"),
		openIssue(7, "## Format\n```md\n## Dependencies\n- Blocked by #50\n```\n"),
	))
	f.gh.On(t, "api --include repos/o/r/issues/50", ok(`{"number": 50, "state": "open"}`))
	f.gh.On(t, "api --include repos/other/repo/issues/9", ok(`{"number": 9, "state": "closed"}`))
	f.gh.On(t, "api --include repos/o/r/issues/60", ok(`{"number": 60, "state": "closed"}`))
	f.gh.On(t, "api --include repos/o/r/issues/70", ghtest.Reply{Header: ghtest.Head("404 Not Found"), Stdout: `{"message": "Not Found"}`, Stderr: "gh: Not Found (HTTP 404)", Code: 1})
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("next = %+v, %v; want ok", res.Outcome, err)
	}
	if res.Captures["issue"] != "3" {
		t.Fatalf("next picked #%s, want #3, the first issue nothing open blocks", res.Captures["issue"])
	}
	want := []string{"#1: blocked by #50", "#2: blocked by #3", "#4: eligible, after #3", "#5: blocked by #70 (state unknown)",
		"#6: blocked by #50", "#7: eligible, after #3"}
	if got := waitReasons(f.ledger(t)); !slices.Equal(got, want) {
		t.Errorf("waiting = %q, want %q", got, want)
	}
	// #3 is open in the milestone: its state is the list's, read once.
	for _, c := range f.ghCalls(t) {
		if strings.Contains(c, "issues/3") {
			t.Errorf("gh read #3 on its own (%s), which the milestone's list gives", c)
		}
	}
}

// TestMilestoneRefused: a milestone GitHub doesn't have, or one that is
// closed, stops the run with a next action that can be followed as written:
// a closed milestone, reopened, lets the run's resume go on; for a missing
// one, which a resume asks for again, the run is ended and another started.
func TestMilestoneRefused(t *testing.T) {
	t.Run("a milestone GitHub doesn't have", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.gh.On(t, "api --include repos/o/r/milestones/6", ghtest.Reply{Header: ghtest.Head("404 Not Found"), Stdout: `{"message": "Not Found"}`, Stderr: "gh: Not Found (HTTP 404)", Code: 1})
		want := "end the run with `prodcaptain abandon m-1`, then start one for an open milestone of o/r, by its number or its whole title, which `prodcaptain pick milestones` lists: `prodcaptain run deliver-milestone milestone=<number>`"
		for range 2 { // the resume asks for milestone 6 again
			res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
			if err != nil || res.Outcome.Status != steps.StatusFailed || res.Outcome.Reason != "o/r has no milestone 6" || res.Outcome.Next != want {
				t.Fatalf("next = %+v, %v; want failed, o/r has no milestone 6, with next %q", res.Outcome, err, want)
			}
		}
	})

	t.Run("a closed milestone", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.gh.Once(t, "api --include repos/o/r/milestones/6", ok(`{"number": 6, "title": "Stage 6", "html_url": "https://github.com/o/r/milestone/6", "state": "closed"}`))
		f.milestone(t, page(openIssue(1, "")))
		res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
		want := "reopen it on GitHub, then `prodcaptain resume m-1`; or end the run with `prodcaptain abandon m-1`, then start one for an open milestone: `prodcaptain run deliver-milestone milestone=<number>`"
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "is closed") || res.Outcome.Next != want {
			t.Fatalf("next = %+v, %v; want failed, the milestone closed, with next %q", res.Outcome, err, want)
		}
		// The next action: the milestone reopened, the resume picks #1.
		if res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"}); err != nil || res.Captures["issue"] != "1" {
			t.Fatalf("resumed next = %+v %v, %v; want #1", res.Outcome, res.Captures, err)
		}
	})
}

// openMilestones makes the stub list the repository's open milestones:
// v0.2, number 1; Stage 6 — Milestone Runner and doc triage, number 6; and
// one titled 7, number 2. Milestone 8, titled Old, is closed: GitHub
// doesn't list it.
func (f *fixture) openMilestones(t *testing.T) {
	t.Helper()
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed", ok(`[]`))
	f.gh.On(t, "api --include --paginate repos/o/r/milestones?state=open&per_page=100", ok(`[
		{"number": 1, "title": "v0.2", "html_url": "https://github.com/o/r/milestone/1"},
		{"number": 6, "title": "Stage 6 — Milestone Runner and doc triage", "html_url": "https://github.com/o/r/milestone/6"},
		{"number": 2, "title": "7", "html_url": "https://github.com/o/r/milestone/2"}]`))
}

// TestMilestoneByTitle: with.milestone names the milestone by its number or
// by the whole title of an open milestone, its case included, with the
// spaces around it ignored; digits are always a number (#203). The run
// records the number it found, which the issues are read by.
func TestMilestoneByTitle(t *testing.T) {
	for _, c := range []struct {
		name, value string
		number      int
		// list is whether the run reads the open milestones, as only a
		// title needs.
		list bool
	}{
		{"a title", "v0.2", 1, true},
		{"a title with spaces in it, and around it", "  Stage 6 — Milestone Runner and doc triage ", 6, true},
		{"digits a milestone has as its title", "7", 7, false},
		{"a number with #", "#6", 6, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.openMilestones(t)
			n := strconv.Itoa(c.number)
			f.gh.On(t, "api --include repos/o/r/milestones/"+n, ok(`{"number": `+n+`, "title": "By number", "html_url": "https://github.com/o/r/milestone/`+n+`", "state": "open"}`))
			f.gh.On(t, "api --include --paginate repos/o/r/issues?milestone="+n+"&state=open&per_page=100", ok(page(openIssue(3, ""))))
			res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": c.value})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "3" {
				t.Fatalf("next = %+v %v, %v; want #3 of milestone %d picked", res.Outcome, res.Captures, err, c.number)
			}
			if got := f.ledger(t).Milestone.Number; got != c.number {
				t.Errorf("the ledger records milestone %d, want %d", got, c.number)
			}
			listed := slices.ContainsFunc(f.ghCalls(t), func(call string) bool { return strings.Contains(call, "milestones?state=open") })
			if listed != c.list {
				t.Errorf("read the open milestones: %v, want %v (calls %q)", listed, c.list, f.ghCalls(t))
			}
		})
	}
}

// TestMilestoneTitleRefused: a title no open milestone has, a closed
// milestone's included, or one that differs in case, fails the step; its
// message lists the open milestones with their numbers, and its next action,
// a new run with one of them, delivers it.
func TestMilestoneTitleRefused(t *testing.T) {
	for _, value := range []string{"v0.9", "Old", "V0.2"} {
		t.Run(value, func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.openMilestones(t)
			for range 2 { // the resume asks for the same title again
				res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": value})
				wantReason := fmt.Sprintf("o/r has no open milestone titled %q: they are #1 v0.2, #2 7, #6 Stage 6 — Milestone Runner and doc triage", value)
				wantNext := "end the run with `prodcaptain abandon m-1`, then start one for an open milestone of o/r, by its number or its whole title: `prodcaptain run deliver-milestone milestone=<number>`"
				if err != nil || res.Outcome.Status != steps.StatusFailed || res.Outcome.Reason != wantReason || res.Outcome.Next != wantNext {
					t.Fatalf("next = %+v, %v; want failed with %q, next %q", res.Outcome, err, wantReason, wantNext)
				}
				if led := f.ledger(t); led.Milestone.Number != 0 {
					t.Fatalf("the ledger records milestone %+v for a title that matched none", led.Milestone)
				}
			}
			// The next action: a new run, with a milestone the message lists.
			again := newFixture(t, "", nil)
			again.openMilestones(t)
			again.gh.On(t, "api --include --paginate repos/o/r/issues?milestone=1&state=open&per_page=100", ok(page(openIssue(3, ""))))
			if res, err := again.call(t, context.Background(), NextName, map[string]string{"milestone": "v0.2"}); err != nil || res.Captures["issue"] != "3" {
				t.Fatalf("the new run's next = %+v %v, %v; want #3", res.Outcome, res.Captures, err)
			}
		})
	}
}

// TestMilestoneRenamed: the run records the milestone's number when it
// first finds it; renamed between a stop and a resume, the milestone is the
// same one, and the resumed run reads no title again (#203).
func TestMilestoneRenamed(t *testing.T) {
	f := newFixture(t, "", nil)
	f.gh.Once(t, "api --include --paginate repos/o/r/milestones?state=open&per_page=100", ok(`[{"number": 1, "title": "v0.2", "html_url": "https://github.com/o/r/milestone/1"}]`))
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed", ok(`[]`))
	f.gh.On(t, "api --include --paginate repos/o/r/issues?milestone=1&state=open&per_page=100", ok(page(openIssue(3, ""), openIssue(5, ""))))
	with := map[string]string{"milestone": "v0.2"}
	// The report's step finds it first, then the run stops.
	if res, err := f.call(t, context.Background(), IssuesName, with); err != nil || res.Captures["issues"] != "2" {
		t.Fatalf("issues = %+v %v, %v; want the 2 open issues", res.Outcome, res.Captures, err)
	}
	if got := f.ledger(t).Milestone; got.Number != 1 || got.Title != "v0.2" {
		t.Fatalf("the ledger records %+v, want milestone 1, v0.2", got)
	}
	// Renamed on GitHub: a title read now would find no v0.2.
	f.gh.On(t, "api --include --paginate repos/o/r/milestones?state=open&per_page=100", ok(`[{"number": 1, "title": "v0.3", "html_url": "https://github.com/o/r/milestone/1"}]`))
	for _, want := range []string{"3", "5"} {
		res, err := f.call(t, context.Background(), NextName, with)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != want {
			t.Fatalf("resumed next = %+v %v, %v; want #%s of milestone 1", res.Outcome, res.Captures, err, want)
		}
		led := f.ledger(t)
		led.Items[len(led.Items)-1].State = StateMerged
		f.setLedger(t, led)
	}
	lists := 0
	for _, call := range f.ghCalls(t) {
		if strings.Contains(call, "milestones?state=open") {
			lists++
		}
	}
	if lists != 1 {
		t.Errorf("the run read the open milestones %d times, want once, before the rename", lists)
	}
}

// TestProjectStatusWaits: with ready_statuses, an issue waits while its
// Project Status is another, and while it isn't on the Project.
func TestProjectStatusWaits(t *testing.T) {
	f := newFixture(t, `"milestone_runner": {"ready_statuses": ["Ready"]}, "github": {"repo": "o/r", "base_branch": "main", "project": {"owner": "o", "number": 3}}`, nil)
	f.milestone(t, page(openIssue(1, ""), openIssue(2, ""), openIssue(3, "")))
	f.gh.On(t, "project item-list 3 --owner o --format json", ghtest.Reply{Stdout: `{"items": [
	  {"status": "Backlog", "content": {"url": "https://github.com/o/r/issues/1"}},
	  {"status": "ready", "content": {"url": "https://github.com/o/r/issues/3"}}]}`})
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Captures["issue"] != "3" {
		t.Fatalf("next = %+v %v, %v; want #3, the one issue in a ready status", res.Outcome, res.Captures, err)
	}
	want := []string{"#1: Project Status Backlog", "#2: not on the Project"}
	if got := waitReasons(f.ledger(t)); !slices.Equal(got, want) {
		t.Errorf("waiting = %q, want %q", got, want)
	}
}

// picked makes f's ledger hold issue 12, picked and not delivered yet.
func (f *fixture) picked(t *testing.T) {
	t.Helper()
	f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{{Issue: 12, Title: "Issue 12", State: StateDelivering}}})
	f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "open"}`))
}

// delivering makes f's ledger hold issue 12 delivered by its child run
// child-12, which a run before this one started, and which now has info's
// status.
func (f *fixture) delivering(t *testing.T, info runs.Info) {
	t.Helper()
	dir, err := f.children.Start(f.dir, 12)
	if err != nil {
		t.Fatal(err)
	}
	f.children.mu.Lock()
	info.ID = "child-12"
	f.children.status[dir] = info
	f.children.mu.Unlock()
	f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{{Issue: 12, Title: "Issue 12", State: StateDelivering, Child: "child-12"}}})
}

func (f *fixture) deliver(t *testing.T, ctx context.Context) (steps.Result, error) {
	t.Helper()
	return f.call(t, ctx, DeliverName, map[string]string{"issue": "12"})
}

// TestQuotaWaitBackoff: a child parked on quota is waited out until the
// reset its CLI reported, else for 15, 30, then 60 minutes, and resumed, up
// to budgets.quota_retries waits; then the step fails, naming the budget
// (J3b.3, P17, P18). Only a quota park is waited out.
func TestQuotaWaitBackoff(t *testing.T) {
	t.Run("backoff, then the reset", func(t *testing.T) {
		f := newFixture(t, "", map[string]int{"quota_retries": 3})
		f.picked(t)
		start := f.clock.Now()
		f.children.drive = func(_ context.Context, _ string, n int) runs.Info {
			switch n {
			case 1, 2:
				return quota(time.Time{})
			case 3: // 45 minutes later, the CLI names its reset 40 minutes on
				return quota(start.Add(85 * time.Minute))
			}
			return runs.Info{Status: runs.Completed}
		}
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if got, want := f.clock.Slept(), []time.Duration{15 * time.Minute, 30 * time.Minute, 40 * time.Minute}; !slices.Equal(got, want) {
			t.Errorf("waits = %v, want %v", got, want)
		}
		if got := f.children.count(); got != 4 {
			t.Errorf("the child was driven %d times, want 4: once, then once after each wait", got)
		}
		it := f.ledger(t).Items[0]
		if it.State != StateReady || it.QuotaWaits != 3 || it.PR == nil || it.PR.Number != 5 || it.Head != head {
			t.Errorf("ledger item = %+v, want ready with pull request #5 at the approved head, after 3 waits", it)
		}
	})

	t.Run("the budget runs out", func(t *testing.T) {
		f := newFixture(t, "", map[string]int{"quota_retries": 4})
		f.picked(t)
		f.children.drive = func(context.Context, string, int) runs.Info { return quota(time.Time{}) }
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.HasPrefix(res.Outcome.Reason, "quota_retries_exhausted") {
			t.Fatalf("deliver = %+v, %v; want failed with quota_retries_exhausted", res.Outcome, err)
		}
		if got, want := f.clock.Slept(), []time.Duration{15 * time.Minute, 30 * time.Minute, 60 * time.Minute, 60 * time.Minute}; !slices.Equal(got, want) {
			t.Errorf("waits = %v, want %v", got, want)
		}
		if got := f.children.count(); got != 5 {
			t.Errorf("the child was driven %d times, want 5", got)
		}
		if !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") {
			t.Errorf("next = %q, want the run's resume", res.Outcome.Next)
		}
		// The operator's resume, after the reset, resumes the child at once,
		// with the budget whole again.
		f.children.drive = func(_ context.Context, _ string, n int) runs.Info {
			if n == 6 {
				return quota(time.Time{})
			}
			return runs.Info{Status: runs.Completed}
		}
		res, err = f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if got := f.clock.Slept(); len(got) != 5 || got[4] != 15*time.Minute {
			t.Errorf("waits after the resume = %v, want one more of 15m: the budget starts again", got)
		}
	})

	for name, info := range map[string]runs.Info{
		"a failed child":  {Status: runs.Failed, Reason: "check_repair_exhausted", Next: "fix the checks"},
		"a blocked child": {Status: string(model.ParkBlocked), Park: &model.Park{Kind: model.ParkBlocked, Reason: "contracts not approved", Next: "approve them"}},
	} {
		t.Run(name+" is not waited out", func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.picked(t)
			f.children.drive = func(context.Context, string, int) runs.Info { return info }
			res, err := f.deliver(t, context.Background())
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("deliver = %+v, %v; want ok, the issue set aside", res.Outcome, err)
			}
			if it := f.ledger(t).Items[0]; it.State != StateSetAside || !strings.Contains(it.Reason, "child-12") {
				t.Errorf("ledger item = %+v, want set aside, naming child-12", it)
			}
			if got := f.clock.Slept(); len(got) > 0 {
				t.Errorf("waits = %v, want none: only a quota park is waited out", got)
			}
			if got := f.children.count(); got != 1 {
				t.Errorf("the child was driven %d times, want 1", got)
			}
		})
	}

	if got := QuotaDelay(7); got != time.Hour {
		t.Errorf("QuotaDelay(7) = %v, want 1h, the longest wait", got)
	}
}

// TestChildEdgeStates: milestone.deliver's J3b.2 edge states. An interrupted
// child is resumed once; an issue closed by its merged pull request is
// merged; an abandoned child's issue is skipped; a resumed run lends the
// worktree to the child its ledger records; a child running in its own
// driver fails the step, never parking it, and its resume records the child
// once it ends; a child with no run folder stops the run, whose next action
// ends it. The states that set an issue aside are TestSetAside's.
func TestChildEdgeStates(t *testing.T) {
	t.Run("an interrupted child is resumed once", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.picked(t)
		f.children.drive = func(_ context.Context, _ string, n int) runs.Info {
			if n == 1 {
				return runs.Info{Status: runs.Interrupted}
			}
			return runs.Info{Status: runs.Completed}
		}
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if got := f.children.count(); got != 2 {
			t.Errorf("the child was driven %d times, want 2: once, then its one resume", got)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady || it.Resumed != 1 {
			t.Errorf("ledger item = %+v, want ready after one resume", it)
		}
	})

	t.Run("an issue closed by its merged pull request is merged", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{{Issue: 12, Title: "Issue 12", State: StateDelivering}}})
		f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "closed"}`))
		f.gh.On(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: `{"number": 5, "url": "https://github.com/o/r/pull/5", "state": "MERGED", "headRefOid": "` + head + `", "baseRefName": "main", "mergeCommit": {"oid": "cccc"}}`})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateMerged || it.Merge == nil || it.Merge.By != "outside" || it.Merge.Commit != "cccc" {
			t.Errorf("ledger item = %+v (merge %+v), want merged outside the runner at cccc", it, it.Merge)
		}
	})

	t.Run("an abandoned child's issue is skipped", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.delivering(t, runs.Info{Status: runs.Abandoned})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateSkipped || !strings.Contains(it.Reason, "child-12 was abandoned") {
			t.Errorf("ledger item = %+v, want skipped, its child abandoned", it)
		}
		if got := f.children.count(); got != 0 {
			t.Errorf("the abandoned child was driven %d times, want none", got)
		}
	})

	t.Run("a resumed run lends the worktree to its child", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "open"}`))
		f.delivering(t, runs.Info{Status: runs.Failed, Reason: "check_repair_exhausted"})
		gitDir, err := claim.GitDir(f.worktree)
		if err != nil {
			t.Fatal(err)
		}
		// The claim as the run left it: lent to the child before.
		if err := claim.Lend(gitDir, "m-1", "child-9"); err != nil {
			t.Fatal(err)
		}
		var works bool
		f.children.drive = func(context.Context, string, int) runs.Info {
			owner, err := claim.Holder(gitDir)
			works = err == nil && owner.Works("child-12")
			return runs.Info{Status: runs.Completed}
		}
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if !works {
			t.Errorf("child-12 was driven without the worktree's claim lent to it")
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady || it.Child != "child-12" || it.PR == nil || it.PR.Number != 5 || it.Head != head {
			t.Errorf("ledger item = %+v, want ready by child-12, with pull request #5 at %s", it, head)
		}
	})

	t.Run("an issue already delivered is not delivered again", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{
			{Issue: 12, Title: "Issue 12", State: StateReady, Child: "child-12", PR: &PR{Number: 5}, Head: head}}})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["state"] != StateReady || res.Captures["pr"] != "5" {
			t.Fatalf("deliver = %+v %v, %v; want ok, #12 ready with pull request #5", res.Outcome, res.Captures, err)
		}
		if got := f.children.count(); got != 0 || len(f.children.status) != 0 {
			t.Errorf("a delivered issue's child was started or driven (%d drives)", got)
		}
	})

	t.Run("a child running in its own driver is waited for", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "open"}`))
		f.delivering(t, runs.Info{Status: runs.Running})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "child-12") {
			t.Fatalf("deliver = %+v, %v; want failed, never parked, on child-12", res.Outcome, err)
		}
		if !strings.Contains(res.Outcome.Next, "wait for it to end (`prodcaptain status child-12`), then `prodcaptain resume m-1`") {
			t.Errorf("next = %q, want to wait for child-12, then the run's resume", res.Outcome.Next)
		}
		if it := f.ledger(t).Items[0]; it.State != StateDelivering || f.children.count() != 0 {
			t.Errorf("ledger item = %+v after %d drives, want still delivering, and child-12 not driven", it, f.children.count())
		}
		// The next action: once child-12 has ended, the resume records it.
		f.children.mu.Lock()
		f.children.status[filepath.Join(runs.RunsDir(f.home), "demo", "child-12")] = runs.Info{Run: runs.Run{ID: "child-12"}, Status: runs.Completed}
		f.children.mu.Unlock()
		ready(t, filepath.Join(runs.RunsDir(f.home), "demo", "child-12"), 5, head)
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady || f.children.count() != 0 {
			t.Errorf("ledger item = %+v after %d drives, want ready, and child-12 not driven", it, f.children.count())
		}
	})

	// Its own run's resume can't go on: the next action ends it, and a rerun,
	// whose ledger starts empty, picks again each issue still open, so with
	// auto-merge off it first says what to do with the pull requests left at
	// readiness.
	for _, autoMerge := range []string{"false", "true"} {
		ready := ""
		if autoMerge == "false" {
			ready = readyNext
		}
		t.Run("a child with no run folder stops the run, auto_merge="+autoMerge, func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.autoMerge(t, autoMerge)
			f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "open"}`))
			f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{{Issue: 12, Title: "Issue 12", State: StateDelivering, Child: "child-12"}}})
			res, err := f.deliver(t, context.Background())
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "child-12, which delivers #12, has no run folder") {
				t.Fatalf("deliver = %+v, %v; want failed, child-12's folder gone", res.Outcome, err)
			}
			if want := ready + "end the run with `prodcaptain abandon m-1`, then run it again with `prodcaptain rerun m-1`, which delivers #12 with a new run"; res.Outcome.Next != want {
				t.Errorf("next = %q, want %q", res.Outcome.Next, want)
			}
			if it := f.ledger(t).Items[0]; it.State != StateDelivering || it.Child != "child-12" || f.children.count() != 0 {
				t.Errorf("ledger item = %+v after %d drives, want still delivering by child-12, not driven", it, f.children.count())
			}
		})

	}
}

// readyNext is what m-1's next action, with auto-merge off, says first about
// the pull requests it left at readiness, before a new milestone run.
const readyNext = "merge the pull requests this run left at readiness, which milestone.json in its run folder lists, or close the issue of each one you don't merge, which a new run would deliver again; "

// autoMerge makes f's run m-1 one started with auto_merge=value.
func (f *fixture) autoMerge(t *testing.T, value string) {
	t.Helper()
	writeRun(t, f.dir, runs.Run{ID: "m-1", Workflow: "deliver-milestone", Project: "demo", Worktree: f.worktree, Params: map[string]string{"milestone": "6", "auto_merge": value}})
}

// blockingClock is a clock whose Sleep returns only when its context ends.
type blockingClock struct {
	*ghtest.Clock
	sleeping chan time.Duration
}

func (c blockingClock) Sleep(ctx context.Context, d time.Duration) error {
	c.sleeping <- d
	<-ctx.Done()
	return ctx.Err()
}

// TestStopCancelsWait: Stop, which cancels the step's context, ends a quota
// wait at once, and the child is not resumed (J3b.3).
func TestStopCancelsWait(t *testing.T) {
	f := newFixture(t, "", nil)
	f.picked(t)
	clock := blockingClock{Clock: f.clock, sleeping: make(chan time.Duration, 1)}
	f.runner.Clock = clock
	f.children.drive = func(context.Context, string, int) runs.Info { return quota(time.Time{}) }
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	type result struct {
		res steps.Result
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := f.deliver(t, ctx)
		done <- result{res, err}
	}()
	select {
	case d := <-clock.sleeping:
		if d != 15*time.Minute {
			t.Errorf("the wait is %v, want 15m", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the step never waited")
	}
	stop()
	select {
	case r := <-done:
		if !errors.Is(r.err, context.Canceled) {
			t.Errorf("deliver = %+v, %v; want the step stopped with the context", r.res.Outcome, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not end the wait")
	}
	if got := f.children.count(); got != 1 {
		t.Errorf("the child was driven %d times, want 1: a stopped wait resumes nothing", got)
	}
}

// readyItem makes f's ledger hold issue 12, delivered with pull request #5
// at its readiness head.
func (f *fixture) readyItem(t *testing.T, files ...string) string {
	t.Helper()
	at := f.prHead(t, files...)
	f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6},
		Items: []Item{{Issue: 12, Title: "Issue 12", State: StateReady, Child: "child-12", PR: &PR{Number: 5, URL: "https://github.com/o/r/pull/5"}, Head: at}}})
	return at
}

// prHead is the head of pull request #5 on origin: a commit on main that
// changes files (a.txt when none is named), pushed as refs/pull/5/head and
// not kept in the worktree, which stays at main. A path "old->new" renames
// old to new; "|" ends a commit, as a remediation's comes after the
// implementation's.
func (f *fixture) prHead(t *testing.T, files ...string) string {
	t.Helper()
	if len(files) == 0 {
		files = []string{"a.txt"}
	}
	gittest.Git(t, f.worktree, "switch", "-q", "-c", "pr-5")
	for _, file := range files {
		if file == "|" {
			gittest.Git(t, f.worktree, "commit", "-q", "-m", "#12, implemented")
			continue
		}
		if from, to, ok := strings.Cut(file, "->"); ok {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(f.worktree, to)), 0o700); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, f.worktree, "mv", from, to)
			continue
		}
		write(t, filepath.Join(f.worktree, file), "changed by #12\n")
		gittest.Git(t, f.worktree, "add", "--", file)
	}
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "#12")
	at := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, f.worktree, "push", "-q", "origin", "HEAD:refs/pull/5/head")
	gittest.Git(t, f.worktree, "switch", "-q", "main")
	gittest.Git(t, f.worktree, "branch", "-q", "-D", "pr-5")
	return at
}

func prView(state, at string) ghtest.Reply {
	merge := "null"
	if state == "MERGED" {
		merge = `{"oid": "cccccccccccccccccccccccccccccccccccccccc"}`
	}
	return ghtest.Reply{Stdout: fmt.Sprintf(`{"number": 5, "url": "https://github.com/o/r/pull/5", "state": %q, "headRefOid": %q, "baseRefName": "main", "isCrossRepository": false, "mergeCommit": %s}`, state, at, merge)}
}

// merges are the stub's merge requests.
func (f *fixture) merges(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range f.ghCalls(t) {
		if strings.Contains(c, "/merge") {
			out = append(out, c)
		}
	}
	return out
}

// TestMergeAtApprovedHeadOnly: milestone.merge merges a pull request through
// the REST API at the head its readiness approved, once: one merged already,
// by the runner or by hand, is not merged again (J3b.4, P15). A head that
// moved since readiness, or a merge GitHub refuses, leaves the issue ready
// to merge with the reason, and the run goes on.
func TestMergeAtApprovedHeadOnly(t *testing.T) {
	const view = "pr view 5 --repo o/r"
	t.Run("the approved head", func(t *testing.T) {
		f := newFixture(t, `"milestone_runner": {"merge_method": "squash"}`, nil)
		at := f.readyItem(t)
		f.gh.Once(t, view, prView("OPEN", at))
		f.gh.On(t, view, prView("MERGED", at))
		f.gh.On(t, "api --include -X PUT", ok(`{"merged": true}`))
		for range 2 { // the second is a resume: it merges nothing again
			res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
				t.Fatalf("merge = %+v %v, %v; want merged", res.Outcome, res.Captures, err)
			}
		}
		want := []string{"api --include -X PUT repos/o/r/pulls/5/merge -f sha=" + at + " -f merge_method=squash"}
		if got := f.merges(t); !slices.Equal(got, want) {
			t.Errorf("merges = %q, want %q: one, at the approved head", got, want)
		}
		if m := f.ledger(t).Items[0].Merge; m == nil || m.By != "runner" || m.Head != at || m.Commit == "" {
			t.Errorf("merge record = %+v, want the runner's, at the approved head, with its merge commit", m)
		}
	})

	t.Run("a head that moved", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.readyItem(t)
		f.gh.On(t, view, prView("OPEN", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"))
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "false" {
			t.Fatalf("merge = %+v %v, %v; want ok, not merged", res.Outcome, res.Captures, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady || !strings.Contains(it.Reason, "moved since readiness") || !strings.Contains(it.Next, "merge it by hand") {
			t.Errorf("ledger item = %+v, want ready to merge by hand, as the head moved", it)
		}
		if got := f.merges(t); len(got) > 0 {
			t.Errorf("merges = %q, want none", got)
		}
	})

	t.Run("GitHub refuses", func(t *testing.T) {
		f := newFixture(t, "", nil)
		at := f.readyItem(t)
		f.gh.On(t, view, prView("OPEN", at))
		f.gh.On(t, "api --include -X PUT", ghtest.Reply{Header: ghtest.Head("409 Conflict"), Stdout: `{"message": "Head branch was modified"}`, Stderr: "gh: Head branch was modified. Review and try the merge again. (HTTP 409)", Code: 1})
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "false" {
			t.Fatalf("merge = %+v %v, %v; want ok, not merged", res.Outcome, res.Captures, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady || !strings.Contains(it.Reason, "was not merged") {
			t.Errorf("ledger item = %+v, want still ready, with why", it)
		}
	})
}

// TestMergeChecksContracts: with auto-merge on, a pull request that changes
// a contract document, the profile's context.docs or a file under its
// adr_dir, a rename counted as both its paths, is not merged: its issue
// waits for approval, with Approve and merge as its next action, and the run
// goes on (J3b.4, ADR-020). One that changes no contract document is merged
// as before. When its changed files can't be listed, it isn't merged.
func TestMergeChecksContracts(t *testing.T) {
	const view = "pr view 5 --repo o/r"
	docs := `"context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}]}`
	for name, tt := range map[string]struct {
		files []string
		want  string
	}{
		"a contract document": {files: []string{"src.go", "docs/architecture.md"}, want: "docs/architecture.md"},
		"a new ADR":           {files: []string{"docs/adr/ADR-9-new.md"}, want: "docs/adr/ADR-9-new.md"},
		// The implementation changed code; the remediation's later commit
		// changed the contract: whichever step made the edit.
		"an edit by remediation": {files: []string{"src.go", "|", "docs/architecture.md"}, want: "docs/architecture.md"},
		"a rename out":           {files: []string{"docs/adr/ADR-1.md", "docs/adr/ADR-1.md->notes/ADR-1.md"}, want: "docs/adr/ADR-1.md"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, docs, nil)
			if strings.Contains(name, "rename") {
				// ADR-1 is on main, as the merge base has it.
				write(t, filepath.Join(f.worktree, "docs", "adr", "ADR-1.md"), "adr\n")
				gittest.Git(t, f.worktree, "add", ".")
				gittest.Git(t, f.worktree, "commit", "-q", "-m", "adr")
				gittest.Git(t, f.worktree, "push", "-q", "origin", "main")
				tt.files = tt.files[1:]
			}
			at := f.readyItem(t, tt.files...)
			f.gh.On(t, view, prView("OPEN", at))
			res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "false" {
				t.Fatalf("merge = %+v %v, %v; want ok, not merged", res.Outcome, res.Captures, err)
			}
			it := f.ledger(t).Items[0]
			if it.State != StateWaitingApproval || !strings.Contains(it.Reason, tt.want) || it.Next != "Approve and merge: `prodcaptain run approve-contracts pr=5`" {
				t.Errorf("ledger item = %+v, want waiting for approval of %s, with Approve and merge", it, tt.want)
			}
			if got := f.merges(t); len(got) > 0 {
				t.Errorf("merges = %q, want none", got)
			}
		})
	}

	t.Run("no contract document", func(t *testing.T) {
		f := newFixture(t, docs, nil)
		at := f.readyItem(t, "src.go", "docs/notes.md")
		f.gh.Once(t, view, prView("OPEN", at))
		f.gh.On(t, view, prView("MERGED", at))
		f.gh.On(t, "api --include -X PUT", ok(`{"merged": true}`))
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Captures["merged"] != "true" {
			t.Fatalf("merge = %+v %v, %v; want merged, with no approval", res.Outcome, res.Captures, err)
		}
	})

	t.Run("files that can't be listed", func(t *testing.T) {
		f := newFixture(t, docs, nil)
		f.readyItem(t)
		const gone = "dddddddddddddddddddddddddddddddddddddddd"
		led := f.ledger(t)
		led.Items[0].Head = gone
		f.setLedger(t, led)
		f.gh.On(t, view, prView("OPEN", gone))
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Captures["merged"] != "false" {
			t.Fatalf("merge = %+v %v, %v; want not merged", res.Outcome, res.Captures, err)
		}
		// R3-3, ADR-020: a list it can't read waits for approval, like a
		// contract document, never ready to merge by hand.
		if it := f.ledger(t).Items[0]; it.State != StateWaitingApproval || !strings.Contains(it.Reason, "can't be listed") || it.Next != "Approve and merge: `"+ApproveMergeCommand(it.PR.Number)+"`" {
			t.Errorf("ledger item = %+v, want waiting for approval, not merged, as its files can't be listed", it)
		}
		if got := f.merges(t); len(got) > 0 {
			t.Errorf("merges = %q, want none", got)
		}
	})
}

// TestIssueBudget: a run picks at most budgets.milestone_issues issues: with
// that many picked, an eligible issue left fails the run, naming each one,
// and none left ends it (J3b.2, P17). A budget above its ceiling of 100 is
// refused.
func TestIssueBudget(t *testing.T) {
	delivered := Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, RC: &RC{Branch: rcStage6, Base: "main"}, Items: []Item{
		{Issue: 1, State: StateMerged}, {Issue: 2, State: StateReady, PR: &PR{Number: 9}}}}
	// The new run waits for this one, which holds the worktree, to end; with
	// auto-merge off, it would deliver again the issues whose pull requests
	// are still open.
	for autoMerge, want := range map[string]string{
		"false": "end this run with `prodcaptain abandon m-1`; " + readyNext + "then deliver the rest with a new run: `prodcaptain run deliver-milestone milestone=6`",
		"true":  "end this run with `prodcaptain abandon m-1`; then deliver the rest with a new run: `prodcaptain run deliver-milestone milestone=6`",
	} {
		t.Run("eligible issues left, auto_merge="+autoMerge, func(t *testing.T) {
			f := newFixture(t, "", map[string]int{"milestone_issues": 2})
			f.autoMerge(t, autoMerge)
			f.setLedger(t, delivered)
			f.milestone(t, page(openIssue(2, ""), openIssue(7, ""), openIssue(8, "")))
			res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
			if err != nil || res.Outcome.Status != steps.StatusFailed {
				t.Fatalf("next = %+v, %v; want failed", res.Outcome, err)
			}
			if !strings.HasPrefix(res.Outcome.Reason, "milestone_issues_exhausted") || !strings.Contains(res.Outcome.Reason, "#7, #8") {
				t.Errorf("reason = %q, want milestone_issues_exhausted naming #7 and #8", res.Outcome.Reason)
			}
			if res.Outcome.Next != want {
				t.Errorf("next = %q, want %q", res.Outcome.Next, want)
			}
			if n := len(f.ledger(t).Items); n != 2 {
				t.Errorf("the ledger picked %d issues, want 2, the budget", n)
			}
		})
	}
	t.Run("none left", func(t *testing.T) {
		f := newFixture(t, "", map[string]int{"milestone_issues": 2})
		f.setLedger(t, delivered)
		f.milestone(t, page(openIssue(2, "")))
		res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
		if err != nil || res.Captures["done"] != "true" {
			t.Fatalf("next = %+v %v, %v; want done", res.Outcome, res.Captures, err)
		}
		if got := waitReasons(f.ledger(t)); !slices.Equal(got, []string{"#2: delivered by this run: pull request #9"}) {
			t.Errorf("waiting = %q", got)
		}
	})
	t.Run("above the ceiling", func(t *testing.T) {
		f := newFixture(t, "", map[string]int{"milestone_issues": 101})
		f.milestone(t, page(openIssue(7, "")))
		res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "from 0 to 100") {
			t.Fatalf("next = %+v, %v; want failed, the budget above its ceiling", res.Outcome, err)
		}
		// The run reads the budget from its pins, which a resume keeps.
		if want := "set budgets.milestone_issues from 0 to 100, then end the run with `prodcaptain abandon m-1`, then run it again with `prodcaptain rerun m-1`"; res.Outcome.Next != want {
			t.Errorf("next = %q, want %q", res.Outcome.Next, want)
		}
		if n := len(f.ledger(t).Items); n != 0 {
			t.Errorf("the ledger picked %d issues, want none", n)
		}
	})
}

// dirty leaves the changes a child left uncommitted in worktree: a tracked
// file changed, an untracked one added, and an ignored one, which stays.
func dirty(t *testing.T, worktree string) {
	t.Helper()
	write(t, filepath.Join(worktree, "README.md"), "changed\n")
	write(t, filepath.Join(worktree, "new.txt"), "new\n")
	write(t, filepath.Join(worktree, ".git", "info", "exclude"), "ignored.log\n")
	write(t, filepath.Join(worktree, "ignored.log"), "kept\n")
}

// left checks that the worktree is as the run leaves it after an issue:
// clean, but for its ignored file, and at origin/main, detached.
func left(t *testing.T, worktree string) {
	t.Helper()
	if status := gittest.Git(t, worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("worktree status = %q, want clean", status)
	}
	if _, err := os.Stat(filepath.Join(worktree, "ignored.log")); err != nil {
		t.Errorf("the ignored file is gone: %v", err)
	}
	at := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "HEAD"))
	base := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "refs/remotes/origin/main"))
	if branch := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "--abbrev-ref", "HEAD")); branch != "HEAD" || at != base {
		t.Errorf("worktree at %s on %q, want detached at origin/main %s", at, branch, base)
	}
}

// TestSetAside: a child that fails, blocks, asks a question, waits at an
// interactive step, is stopped or is interrupted a second time sets its
// issue aside (J3b.2, ADR-021): the step succeeds, so the run goes on; the
// issue's reason is the child's, and its next action the child's, then its
// rerun; the changes it left uncommitted, untracked files included, are
// saved in its run folder; the worktree is clean, its ignored files kept,
// and at origin/<base>; and the child is abandoned, so nothing waits for the
// operator. Not one is waited out or parked.
func TestSetAside(t *testing.T) {
	for name, info := range map[string]runs.Info{
		"a failed child":            {Status: runs.Failed, Reason: "check_repair_exhausted: the checks still fail", Next: "fix the checks"},
		"a blocked child":           {Status: string(model.ParkBlocked), Step: "contract-implemented", Park: &model.Park{Kind: model.ParkBlocked, Reason: "unapproved contract change: docs/a.md", Next: "approve it"}},
		"a child with questions":    {Status: string(model.ParkForm), Park: &model.Park{Kind: model.ParkForm, Step: "implement", Reason: "the agent asks 2 questions", Next: "answer them"}},
		"an interactive child":      {Status: string(model.ParkTerminal), Park: &model.Park{Kind: model.ParkTerminal, Step: "login", Reason: "the step needs a terminal", Next: "prodcaptain attach child-12"}},
		"a stopped child":           {Status: runs.Stopped, Reason: "stopped by the operator"},
		"a child interrupted again": {Status: runs.Interrupted},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.picked(t)
			f.children.drive = func(context.Context, string, int) runs.Info {
				dirty(t, f.worktree)
				return info
			}
			res, err := f.deliver(t, context.Background())
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["state"] != StateSetAside {
				t.Fatalf("deliver = %+v %v, %v; want ok, the issue set aside", res.Outcome, res.Captures, err)
			}
			reason, next := why(info, nil)
			it := f.ledger(t).Items[0]
			if it.State != StateSetAside || !strings.Contains(it.Reason, "child-12, which delivers #12") || !strings.Contains(it.Reason, reason) {
				t.Errorf("ledger item = %+v, want set aside with the child's reason %q", it, reason)
			}
			if !strings.Contains(it.Next, next) || !strings.Contains(it.Next, "`prodcaptain rerun child-12` delivers #12 again") {
				t.Errorf("next = %q, want the child's next action %q, then its rerun", it.Next, next)
			}
			child := filepath.Join(runs.RunsDir(f.home), "demo", "child-12")
			patch, err := os.ReadFile(filepath.Join(child, PatchFile))
			if err != nil || it.Patch != filepath.Join(child, PatchFile) {
				t.Fatalf("patch %q: %v; want the ledger to name %s", it.Patch, err, PatchFile)
			}
			for _, want := range []string{"+changed", "+new", "b/new.txt"} {
				if !strings.Contains(string(patch), want) {
					t.Errorf("patch = %q, want it to hold %q", patch, want)
				}
			}
			if strings.Contains(string(patch), "ignored.log") {
				t.Errorf("patch = %q, want no ignored file", patch)
			}
			left(t, f.worktree)
			if !slices.Equal(f.children.abandoned, []string{"child-12"}) {
				t.Errorf("abandoned = %q, want child-12", f.children.abandoned)
			}
			if got := f.clock.Slept(); len(got) > 0 {
				t.Errorf("waits = %v, want none", got)
			}
			// The patch applies to the commit the child worked on.
			gittest.Git(t, f.worktree, "apply", "--check", filepath.Join(child, PatchFile))
		})
	}

	// A child parked on secret-scan findings (J3.11, #322): the parent's
	// result lists each by its place and decision, never a value, and its next
	// action is that child's review, then its rerun once the run released the
	// worktree.
	t.Run("a child parked on secret-scan findings", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.picked(t)
		planted := "hunter2" + "hunter2"
		park := secretscan.Park{Kind: secretscan.ParkKind, Tree: "abc", Findings: []secretscan.ParkFinding{
			{Path: "a.yaml", Line: 1, State: secretscan.StateUndecided},
			{Path: "b.yaml", Line: 2, Decision: secretscan.Threat, State: secretscan.StateRemediate},
		}}
		// As the child's status reads its park back from state.json.
		var data any
		raw, _ := json.Marshal(park)
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		f.children.drive = func(context.Context, string, int) runs.Info {
			dirty(t, f.worktree)
			return runs.Info{Status: string(model.ParkBlocked), Step: "checks/run-checks", Park: &model.Park{Kind: model.ParkBlocked, Step: "checks/run-checks",
				Reason: secretscan.Findings + ": the secret scan found 2 on the tree abc: a.yaml:1, b.yaml:2", Next: "review each finding", Data: data}}
		}
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["state"] != StateSetAside {
			t.Fatalf("deliver = %+v %v, %v; want ok, the issue set aside", res.Outcome, res.Captures, err)
		}
		it := f.ledger(t).Items[0]
		if len(it.Secrets) != 2 || it.Secrets[0].Place() != "a.yaml:1" || it.Secrets[1].State != secretscan.StateRemediate {
			t.Errorf("secrets = %+v, want a.yaml:1 undecided and b.yaml:2 to remediate", it.Secrets)
		}
		if !strings.Contains(it.Next, "`prodcaptain secret-scan review child-12 <path>:<line> threat|false-positive`") ||
			!strings.Contains(it.Next, "`prodcaptain rerun child-12` delivers #12 again") {
			t.Errorf("next = %q, want the child's review, then its rerun", it.Next)
		}
		if all, _ := json.Marshal(f.ledger(t)); strings.Contains(string(all), planted) {
			t.Errorf("the ledger holds a value: %s", all)
		}
		left(t, f.worktree)
	})

	t.Run("an issue closed with its pull request open", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{{Issue: 12, Title: "Issue 12", State: StateDelivering}}})
		f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "closed"}`))
		f.gh.On(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: `{"number": 5, "url": "https://github.com/o/r/pull/5", "state": "OPEN", "headRefOid": "` + head + `", "baseRefName": "main"}`})
		dirty(t, f.worktree)
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		it := f.ledger(t).Items[0]
		if it.State != StateSetAside || !strings.Contains(it.Reason, "#12 was closed on GitHub") || it.PR == nil || it.PR.Number != 5 {
			t.Errorf("ledger item = %+v, want set aside as closed, with pull request #5", it)
		}
		if len(f.children.abandoned) > 0 {
			t.Errorf("abandoned = %q, want the completed child left as it is", f.children.abandoned)
		}
		left(t, f.worktree)
	})

	t.Run("a child completed with no readiness", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.delivering(t, runs.Info{Status: runs.Completed})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateSetAside || !strings.Contains(it.Reason, "completed with no pull request at readiness") || it.PR != nil {
			t.Errorf("ledger item = %+v, want set aside with no pull request", it)
		}
	})

	t.Run("a resume after the worktree couldn't be left finishes it", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.delivering(t, runs.Info{Status: runs.Failed, Reason: "boom"})
		led := f.ledger(t)
		led.Items[0].State, led.Items[0].Reason = StateSetAside, "the run child-12, which delivers #12, is failed: boom"
		f.setLedger(t, led)
		dirty(t, f.worktree)
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; !it.Left || it.Patch == "" {
			t.Errorf("ledger item = %+v, want the worktree left, its changes saved", it)
		}
		left(t, f.worktree)
		if !slices.Equal(f.children.abandoned, []string{"child-12"}) {
			t.Errorf("abandoned = %q, want child-12", f.children.abandoned)
		}
	})

	// A worktree that can't be cleaned fails the run with Recover the
	// worktree as its next action, and its record names the child whose
	// changes it holds; once the cause is gone, the resume goes on with the
	// issue it stopped at (J3b.2, J5.10).
	t.Run("a worktree that can't be cleaned offers Recover the worktree", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.delivering(t, runs.Info{Status: runs.Failed, Reason: "boom"})
		// The child is delivering: its changes aren't known to be its own.
		if got := LeftBy(f.dir); got != "" {
			t.Errorf("LeftBy = %q while the child delivers; want none", got)
		}
		led := f.ledger(t)
		led.Items[0].State, led.Items[0].Reason = StateSetAside, "the run child-12, which delivers #12, is failed: boom"
		f.setLedger(t, led)
		dirty(t, f.worktree)
		lock := filepath.Join(f.worktree, ".git", "index.lock")
		write(t, lock, "")
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "the worktree can't be cleaned") {
			t.Fatalf("deliver = %+v, %v; want failed: the worktree can't be cleaned", res.Outcome, err)
		}
		if want := "`" + runs.RecoverCommand(filepath.Base(f.dir)) + "`"; !strings.Contains(res.Outcome.Next, want) || !strings.Contains(res.Outcome.Next, "run child-12's folder") {
			t.Errorf("next %q; want %s, saving in run child-12's folder", res.Outcome.Next, want)
		}
		if got := LeftBy(f.dir); got != "child-12" {
			t.Errorf("LeftBy = %q; want child-12, whose changes the worktree holds", got)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		res, err = f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("deliver after the cause is gone = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; !it.Left || it.State != StateSetAside {
			t.Errorf("ledger item = %+v, want the issue kept set aside and the worktree left", it)
		}
		left(t, f.worktree)
		if got := LeftBy(f.dir); got != "" {
			t.Errorf("LeftBy = %q once left; want none", got)
		}
	})
}

// TestThreeInARow: the third issue set aside in a row fails the step, naming
// the three (ADR-021); a delivered issue starts the count again, and so does
// the stop, so the resume goes on with the next issue.
func TestThreeInARow(t *testing.T) {
	f := newFixture(t, "", nil)
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main:refs/heads/"+rcStage6)
	f.gh.On(t, "api --include repos/o/r/issues/", ok(`{"state": "open"}`))
	failing := func(context.Context, string, int) runs.Info { return runs.Info{Status: runs.Failed, Reason: "boom"} }
	deliver := func(issue int, drive func(context.Context, string, int) runs.Info) steps.Result {
		t.Helper()
		led := f.ledger(t)
		led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
		led.Items = append(led.Items, Item{Issue: issue, Title: fmt.Sprintf("Issue %d", issue), State: StateDelivering})
		f.setLedger(t, led)
		f.children.drive = drive
		res, err := f.call(t, context.Background(), DeliverName, map[string]string{"issue": fmt.Sprint(issue)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := deliver(1, failing); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("first = %+v, want ok", res.Outcome)
	}
	if res := deliver(2, nil); res.Outcome.Status != steps.StatusOK || f.ledger(t).InARow != 0 {
		t.Fatalf("delivered = %+v, in a row %d; want ok, the count started again", res.Outcome, f.ledger(t).InARow)
	}
	for _, issue := range []int{3, 4} {
		if res := deliver(issue, failing); res.Outcome.Status != steps.StatusOK {
			t.Fatalf("#%d = %+v, want ok", issue, res.Outcome)
		}
	}
	res := deliver(5, failing)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "3 issues in a row were set aside") {
		t.Fatalf("third in a row = %+v, want failed", res.Outcome)
	}
	for _, want := range []string{"#3 (", "#4 (", "#5 ("} {
		if !strings.Contains(res.Outcome.Reason, want) {
			t.Errorf("reason = %q, want it to name %s", res.Outcome.Reason, want)
		}
	}
	if !strings.Contains(res.Outcome.Next, "`prodcaptain resume m-1`, which goes on with the next issue") {
		t.Errorf("next = %q, want the resume, which goes on", res.Outcome.Next)
	}
	led := f.ledger(t)
	if led.InARow != 0 || led.Items[4].State != StateSetAside {
		t.Errorf("ledger = in a row %d, #5 %s; want 0, set aside", led.InARow, led.Items[4].State)
	}
	// The resume: #5 is left as it is, and the next issue is delivered.
	again, err := f.call(t, context.Background(), DeliverName, map[string]string{"issue": "5"})
	if err != nil || again.Outcome.Status != steps.StatusOK {
		t.Fatalf("resumed = %+v, %v; want ok", again.Outcome, err)
	}
	if res := deliver(6, failing); res.Outcome.Status != steps.StatusOK {
		t.Errorf("after the resume = %+v, want ok, the count started again", res.Outcome)
	}

	// R1-2: the third in a row whose worktree can't be left fails on that;
	// once the worktree is fixed, the resume leaves it and starts the count
	// again, so the next issue set aside is the first of three.
	if res := deliver(7, failing); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("#7 = %+v, want ok", res.Outcome)
	}
	url := strings.TrimSpace(gittest.Git(t, f.worktree, "remote", "get-url", "origin"))
	gittest.Git(t, f.worktree, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if res := deliver(8, failing); res.Outcome.Status != steps.StatusFailed || strings.Contains(res.Outcome.Reason, "in a row") {
		t.Fatalf("#8, third in a row, with a worktree that can't be left = %+v; want failed on the worktree", res.Outcome)
	}
	gittest.Git(t, f.worktree, "remote", "set-url", "origin", url)
	if again, err := f.call(t, context.Background(), DeliverName, map[string]string{"issue": "8"}); err != nil || again.Outcome.Status != steps.StatusOK {
		t.Fatalf("resumed #8 = %+v, %v; want ok", again.Outcome, err)
	}
	if n := f.ledger(t).InARow; n != 0 {
		t.Errorf("in a row after the resume = %d, want 0", n)
	}
	if res := deliver(9, failing); res.Outcome.Status != steps.StatusOK || f.ledger(t).InARow != 1 {
		t.Errorf("#9 after the resume = %+v, in a row %d; want ok, the first of three", res.Outcome, f.ledger(t).InARow)
	}
}

// TestCloseoutWithNoChangeIsDelivered: a closeout child that completes with no
// change, its issue closed with its report and no pull request (J3.7, #71),
// is delivered as closed (J3b.2): it is never set aside, is given no next
// action, and starts the count of issues set aside in a row again, so two set
// aside around it never make three. milestone.merge has nothing to merge.
func TestCloseoutWithNoChangeIsDelivered(t *testing.T) {
	f := newFixture(t, "", nil)
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main:refs/heads/"+rcStage6)
	f.gh.On(t, "api --include repos/o/r/issues/", ok(`{"state": "open"}`))
	failing := func(context.Context, string, int) runs.Info { return runs.Info{Status: runs.Failed, Reason: "boom"} }
	closed := func(_ context.Context, dir string, _ int) runs.Info {
		write(t, filepath.Join(dir, deliver.LedgerFile), `{"commits": [], "comments": [],
  "closed": {"issue": 3, "report": {"marker": "<!-- factory:child-3:report -->", "id": 9, "url": "https://github.com/o/r/issues/3#issuecomment-9"}}}`)
		return runs.Info{Status: runs.Completed}
	}
	deliverIssue := func(issue int, drive func(context.Context, string, int) runs.Info) steps.Result {
		t.Helper()
		led := f.ledger(t)
		led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
		led.Items = append(led.Items, Item{Issue: issue, Title: fmt.Sprintf("Issue %d", issue), State: StateDelivering})
		f.setLedger(t, led)
		f.children.drive = drive
		res, err := f.call(t, context.Background(), DeliverName, map[string]string{"issue": fmt.Sprint(issue)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, issue := range []int{1, 2} {
		if res := deliverIssue(issue, failing); res.Outcome.Status != steps.StatusOK {
			t.Fatalf("#%d = %+v, want ok", issue, res.Outcome)
		}
	}
	res := deliverIssue(3, closed)
	if res.Outcome.Status != steps.StatusOK || res.Captures["state"] != StateClosed {
		t.Fatalf("the closeout = %+v, %v; want ok, closed", res.Outcome, res.Captures)
	}
	led := f.ledger(t)
	it := led.Items[2]
	if it.State != StateClosed || it.Next != "" || it.PR != nil || !strings.Contains(it.Reason, "https://github.com/o/r/issues/3#issuecomment-9") {
		t.Errorf("#3 = %+v; want closed, with its report in the reason, no pull request and no next action", it)
	}
	if led.InARow != 0 {
		t.Errorf("in a row after the closeout = %d, want 0", led.InARow)
	}
	if slices.Contains(f.children.abandoned, "child-3") {
		t.Errorf("abandoned %v; want child-3 left as it completed", f.children.abandoned)
	}
	merged, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "3"})
	if err != nil || merged.Outcome.Status != steps.StatusOK || merged.Captures["merged"] != "false" {
		t.Errorf("merge of the closeout = %+v, %v; want ok, nothing merged", merged, err)
	}
	if res := deliverIssue(4, failing); res.Outcome.Status != steps.StatusOK || f.ledger(t).InARow != 1 {
		t.Errorf("#4 after the closeout = %+v, in a row %d; want ok, the first of three", res.Outcome, f.ledger(t).InARow)
	}
}

// TestEveryIssueCause: a cause that affects every issue fails the step,
// never parking it, and sets nothing aside, so the run's resume goes on with
// the child (ADR-021): GitHub out of reach, or a problem the child's
// preflight found other than the issue's contracts, or CLIs off their pins.
// A preflight that found only the issue's contracts sets it aside.
func TestEveryIssueCause(t *testing.T) {
	preflight := func(reason string) runs.Info {
		return runs.Info{Status: string(model.ParkBlocked), Step: "preflight", Park: &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: reason, Next: "fix it"}}
	}
	for name, tt := range map[string]struct {
		info   runs.Info
		github ghtest.Reply
		every  bool
	}{
		"GitHub out of reach":   {info: runs.Info{Status: runs.Failed, Reason: "gh: connection refused"}, github: ghtest.Reply{Code: 1, Stderr: "error connecting to api.github.com"}, every: true},
		"gh signed out":         {info: preflight("gh.auth: gh is not signed in"), every: true},
		"no required check":     {info: preflight("contracts.approved: docs/a.md is not approved; checks.required: the profile has no required check"), every: true},
		"billing refused":       {info: preflight("billing.claude: the implementer's account would bill the API"), every: true},
		"pins":                  {info: runs.Info{Status: runs.Failed, Step: "pins", Reason: "claude 2.0 is not the pinned 2.1"}, every: true},
		"a setup run's files":   {info: preflight("worktree.clean: the worktree has 1 changed or untracked paths: docs/brief.md are what run s-1 wrote"), every: true},
		"the issue's contracts": {info: preflight("contracts.approved: docs/a.md is not approved at its current revision")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixtureGH(t, "", nil)
			reply := ok(`{"resources": {}}`)
			if tt.github.Code != 0 {
				reply = tt.github
			}
			f.gh.On(t, "api --include rate_limit", reply)
			f.picked(t)
			f.children.drive = func(context.Context, string, int) runs.Info { return tt.info }
			res, err := f.deliver(t, context.Background())
			if err != nil {
				t.Fatal(err)
			}
			it := f.ledger(t).Items[0]
			if !tt.every {
				if res.Outcome.Status != steps.StatusOK || it.State != StateSetAside {
					t.Errorf("deliver = %+v, #12 %s; want ok, set aside", res.Outcome, it.State)
				}
				return
			}
			if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") {
				t.Errorf("deliver = %+v; want failed, never parked, with the run's resume", res.Outcome)
			}
			if it.State != StateDelivering || len(f.children.abandoned) > 0 {
				t.Errorf("#12 %s, abandoned %q; want still delivering, the child kept", it.State, f.children.abandoned)
			}
		})
	}
}

// TestModelRefusedStopsTheMilestone (#93): a child whose CLI refused a
// role's model fails the step as a cause that affects every issue, since
// every child is pinned to it: the child stays, not set aside nor abandoned,
// and the next action is the milestone run's resume on another model. That
// resume repins the child before it drives it, and goes on with it.
func TestModelRefusedStopsTheMilestone(t *testing.T) {
	f := newFixtureGH(t, "", nil)
	f.picked(t)
	refused := runs.Info{Status: runs.Failed, Step: "review", Reason: "agent_crash_after_repair (model_refused): the CLI refused gpt-5.6-terra, the model of the role reviewer",
		Next: "prodcaptain resume child-12 --role reviewer --model <model>", ModelRefused: &model.ModelRefusal{Role: "reviewer", Model: "gpt-5.6-terra"}}
	f.children.drive = func(_ context.Context, _ string, n int) runs.Info {
		if n == 1 {
			return refused
		}
		return runs.Info{Status: runs.Completed}
	}
	res, err := f.deliver(t, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := "`prodcaptain resume m-1 --role reviewer --model <model>`, with a model you choose: it goes on with #12's run, and every later issue's, on that model"
	if res.Outcome.Status != steps.StatusFailed || res.Outcome.Next != want ||
		!strings.Contains(res.Outcome.Reason, "its CLI refused gpt-5.6-terra, the model of the role reviewer, which every issue's run is pinned to") {
		t.Fatalf("deliver = %+v; want failed, with next %q", res.Outcome, want)
	}
	if it := f.ledger(t).Items[0]; it.State != StateDelivering || len(f.children.abandoned) > 0 {
		t.Errorf("#12 %s, abandoned %q; want still delivering, the child kept for its resume", it.State, f.children.abandoned)
	}
	// The next action, followed: the resume repins the child and goes on.
	res, err = f.deliver(t, context.Background())
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("deliver after the resume = %+v, %v; want ok", res.Outcome, err)
	}
	if !slices.Equal(f.children.repinned, []string{"child-12"}) {
		t.Errorf("repinned %q; want child-12, before its drive", f.children.repinned)
	}
}

// TestRepinTakesTheMilestonePin (#93): a child that failed on a model its
// CLI refused takes the milestone run's pin of that role, which the
// operator's resume of the milestone run set, so its resume runs the new
// model; a child that failed otherwise, or pinned alike, is left as it is.
func TestRepinTakesTheMilestonePin(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	parent := filepath.Join(runs.RunsDir(home), "demo", "m-1")
	child := filepath.Join(runs.RunsDir(home), "demo", "child-12")
	writeRun(t, child, runs.Run{ID: "child-12", Workflow: ChildWorkflow, Project: "demo", Within: "m-1"})
	pins := profile.Pins{Roles: map[string]config.RolePin{"reviewer": {Provider: "codex", Model: "gpt-5.6-terra"}}, Budgets: map[string]int{}, Changes: []profile.PinChange{}}
	for _, dir := range []string{parent, child} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := profile.WritePins(dir, pins); err != nil {
			t.Fatal(err)
		}
	}
	failed := func(kind model.FailureKind, refused *model.ModelRefusal) {
		t.Helper()
		state := model.RunState{FailureKind: kind, Crashes: []model.CrashRecord{{ModelRefused: refused}}}
		if err := stateio.WriteState(&state, child); err != nil {
			t.Fatal(err)
		}
		if err := stateio.UpdateLifecycle(child, func(l *model.Lifecycle) { l.Status = model.StatusFailed }); err != nil {
			t.Fatal(err)
		}
	}
	reviewer := func() config.RolePin {
		t.Helper()
		p, err := profile.ReadPins(child)
		if err != nil {
			t.Fatal(err)
		}
		return p.Effective().Roles["reviewer"]
	}
	// The operator's resume of the milestone run, on another model.
	if err := profile.AppendPinChange(parent, profile.PinChange{Key: "roles.reviewer.model", To: "gpt-6.2-sol"}); err != nil {
		t.Fatal(err)
	}
	failed(model.FailureInfrastructure, nil)
	if err := (Runs{}).Repin(parent, child); err != nil || reviewer().Model != "gpt-5.6-terra" {
		t.Errorf("a child that failed otherwise: %v, reviewer %+v; want it left as it is", err, reviewer())
	}
	failed(model.FailureModel, &model.ModelRefusal{Role: "reviewer", Model: "gpt-5.6-terra"})
	if err := (Runs{}).Repin(parent, child); err != nil || reviewer() != (config.RolePin{Provider: "codex", Model: "gpt-6.2-sol"}) {
		t.Fatalf("a child its CLI refused the model: %v, reviewer %+v; want gpt-6.2-sol", err, reviewer())
	}
	// Pinned alike now: nothing more is recorded.
	if err := (Runs{}).Repin(parent, child); err != nil {
		t.Fatal(err)
	}
	if p, _ := profile.ReadPins(child); len(p.Changes) != 1 {
		t.Errorf("changes %+v; want the one repin", p.Changes)
	}
}

// TestMilestoneGoesOn: J3b.2's acceptance. In a milestone of three issues
// whose first child blocks, fails or asks a question, the other two are
// delivered, the worktree is clean before each one, the first is set aside
// with its reason, its uncommitted changes kept in its run folder, and the
// run is done, as no issue is eligible.
func TestMilestoneGoesOn(t *testing.T) {
	for name, stop := range map[string]runs.Info{
		"blocks": {Status: string(model.ParkBlocked), Park: &model.Park{Kind: model.ParkBlocked, Reason: "unapproved contract change: docs/a.md", Next: "approve it"}},
		"fails":  {Status: runs.Failed, Reason: "check_repair_exhausted", Next: "fix the checks"},
		"asks":   {Status: string(model.ParkForm), Park: &model.Park{Kind: model.ParkForm, Reason: "the agent asks a question", Next: "answer it"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "", nil)
			gittest.Git(t, f.worktree, "push", "-q", "origin", "main:refs/heads/"+rcStage6)
			f.milestone(t, page(openIssue(1, ""), openIssue(2, ""), openIssue(3, "")))
			f.gh.On(t, "api --include repos/o/r/issues/", ok(`{"state": "open"}`))
			var dirtyAtStart []string
			f.children.drive = func(_ context.Context, dir string, _ int) runs.Info {
				if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
					dirtyAtStart = append(dirtyAtStart, filepath.Base(dir)+": "+status)
				}
				if filepath.Base(dir) == "child-1" {
					dirty(t, f.worktree)
					return stop
				}
				return runs.Info{Status: runs.Completed}
			}
			for i := 0; i < 4; i++ {
				next, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
				if err != nil || next.Outcome.Status != steps.StatusOK {
					t.Fatalf("next = %+v, %v; want ok", next.Outcome, err)
				}
				if next.Captures["done"] == "true" {
					break
				}
				res, err := f.call(t, context.Background(), DeliverName, map[string]string{"issue": next.Captures["issue"]})
				if err != nil || res.Outcome.Status != steps.StatusOK {
					t.Fatalf("deliver #%s = %+v, %v; want ok", next.Captures["issue"], res.Outcome, err)
				}
			}
			if len(dirtyAtStart) > 0 {
				t.Errorf("the worktree was not clean when a child started: %q", dirtyAtStart)
			}
			led := f.ledger(t)
			var got []string
			for _, it := range led.Items {
				got = append(got, fmt.Sprintf("#%d %s", it.Issue, it.State))
			}
			if want := []string{"#1 set_aside", "#2 ready", "#3 ready"}; !slices.Equal(got, want) {
				t.Fatalf("items = %q, want %q", got, want)
			}
			reason, _ := why(stop, nil)
			if !strings.Contains(led.Items[0].Reason, reason) {
				t.Errorf("#1's reason = %q, want %q in it", led.Items[0].Reason, reason)
			}
			if _, err := os.Stat(filepath.Join(runs.RunsDir(f.home), "demo", "child-1", PatchFile)); err != nil {
				t.Errorf("#1's uncommitted changes were not kept: %v", err)
			}
			left(t, f.worktree)
		})
	}
}

// TestNeverTwice: an issue whose pull request from an earlier run is still
// open on its delivery branch is not delivered again, and the ledger says
// why (J3b.1); a pull request from a fork, or on another branch, doesn't
// count.
func TestNeverTwice(t *testing.T) {
	f := newFixtureGH(t, "", nil)
	f.gh.On(t, "api --include --paginate repos/o/r/pulls?state=open&per_page=100", ok(`[
	  {"number": 40, "html_url": "https://github.com/o/r/pull/40", "head": {"ref": "feat/issue-1-old-title", "repo": {"full_name": "o/r"}}},
	  {"number": 41, "html_url": "https://github.com/o/r/pull/41", "head": {"ref": "feat/issue-2", "repo": {"full_name": "someone/r"}}},
	  {"number": 42, "html_url": "https://github.com/o/r/pull/42", "head": {"ref": "fix/issue-2-other", "repo": {"full_name": "o/r"}}}]`))
	f.milestone(t, page(openIssue(1, ""), openIssue(2, "")))
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "2" {
		t.Fatalf("next = %+v %v, %v; want #2", res.Outcome, res.Captures, err)
	}
	if got := waitReasons(f.ledger(t)); len(got) == 0 || !strings.HasPrefix(got[0], "#1: pull request #40 from an earlier run is still open") {
		t.Errorf("waiting = %q, want #1 waiting on pull request #40", got)
	}
}

// TestNeverTwiceWithCriteriaNotConfirmed (J3b.1, J3.10, #289): an issue
// whose merged pull request left criteria not confirmed waits for their
// outcomes, with them as the reason; one whose pull request was closed
// without a merge, or whose criteria all have an outcome, a criterion not
// met among them, is delivered again. The round takes the same issues.
func TestNeverTwiceWithCriteriaNotConfirmed(t *testing.T) {
	f := newFixture(t, "", nil)
	for _, c := range []struct{ issue, pr int }{{1, 50}, {2, 51}, {3, 52}} {
		if _, err := criteria.Save(f.home, "demo", "o/r", c.issue, c.pr, "child-old", []string{"The app launches on a real Mac"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := criteria.SetOutcome(f.home, "demo", 3, "child-old", 1, criteria.NotMet, "fails on macOS 26"); err != nil {
		t.Fatal(err)
	}
	f.gh.On(t, "api --include repos/o/r/pulls/50", ok(`{"number": 50, "merged": true}`))
	f.gh.On(t, "api --include repos/o/r/pulls/51", ok(`{"number": 51, "merged": false}`))
	f.milestone(t, page(openIssue(1, ""), openIssue(2, ""), openIssue(3, "")))
	work, err := f.earlier(t)
	if err != nil || len(work.unconfirmed) != 1 || work.unconfirmed[1].PR != 50 {
		t.Fatalf("earlier work = %+v, %v; want only #1's merged pull request #50", work.unconfirmed, err)
	}
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "2" {
		t.Fatalf("next = %+v %v, %v; want #2", res.Outcome, res.Captures, err)
	}
	want := "#1: merged pull request #50 left criteria not confirmed (1. The app launches on a real Mac: not confirmed): record each outcome with `prodcaptain criteria child-old <n> confirmed|not-met`: once every criterion has an outcome, #1 is closed when all are confirmed, and a new run delivers it again when one is not met"
	if got := waitReasons(f.ledger(t)); len(got) != 2 || !strings.HasPrefix(got[0], want) || got[1] != "#3: eligible, after #2" {
		t.Errorf("waiting = %q, want #1 waiting for its criteria' outcomes, and #3 eligible", got)
	}
	if slices.Contains(f.ghCalls(t), "api --include repos/o/r/pulls/52") {
		t.Error("the pull request of #3, whose criterion has its outcome, was read")
	}
}

// TestCloseoutWithCriteriaWaits (#84, J3.7, J3b.1): a closeout with no change
// whose handoff left criteria not confirmed is recorded with PR 0. The issue
// stays open and waits for their outcomes, without a pull request lookup and
// never delivered again; the issues that depend on it go on.
func TestCloseoutWithCriteriaWaits(t *testing.T) {
	f := newFixture(t, "", nil)
	if _, err := criteria.Save(f.home, "demo", "o/r", 1, 0, "child-old", []string{"The app launches on a real Mac"}); err != nil {
		t.Fatal(err)
	}
	f.milestone(t, page(openIssue(1, ""), openIssue(2, "## Dependencies\n- Blocked by #1\n")))
	work, err := f.earlier(t)
	if err != nil || len(work.unconfirmed) != 1 || work.unconfirmed[1].PR != 0 {
		t.Fatalf("earlier work = %+v, %v; want only #1, with no pull request", work.unconfirmed, err)
	}
	for _, c := range f.ghCalls(t) {
		if strings.Contains(c, "repos/o/r/pulls/") {
			t.Errorf("gh call %q; want no pull request read for a record with no pull request", c)
		}
	}
	m, err := f.runner.open(steps.Input{StepID: NextName, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.dir})
	if err != nil {
		t.Fatal(err)
	}
	reason := m.outOfRun(issue{Number: 1}, nil, work)
	for _, want := range []string{"its closeout with no change left criteria not confirmed", "prodcaptain criteria child-old <n> confirmed|not-met", "a new run delivers it again when one is not met"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason = %q, want it to contain %q", reason, want)
		}
	}
	res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "2" {
		t.Fatalf("next = %+v %v, %v; want #2", res.Outcome, res.Captures, err)
	}
	if got := waitReasons(f.ledger(t)); len(got) == 0 || !strings.HasPrefix(got[0], "#1: its closeout with no change left criteria not confirmed") {
		t.Errorf("waiting = %q, want #1 waiting for its criteria' outcomes", got)
	}
}

// TestCloseoutWaitingUnblocks (#84, J3.7): in the run that delivered it, a
// closeout that left criteria not confirmed blocks no issue, though its own is
// still open on GitHub; an issue set aside still blocks the ones after it.
func TestCloseoutWaitingUnblocks(t *testing.T) {
	for _, c := range []struct {
		name string
		item Item
		want string
	}{
		{"waiting closeout", Item{Issue: 1, Title: "Issue 1", State: StateClosed, Criteria: true}, "2"},
		{"set aside", Item{Issue: 1, Title: "Issue 1", State: StateSetAside}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.milestone(t, page(openIssue(1, ""), openIssue(2, "## Dependencies\n- Blocked by #1\n")))
			led := f.ledger(t)
			led.Items = append(led.Items, c.item)
			f.setLedger(t, led)
			res, err := f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != c.want {
				t.Fatalf("next = %+v %v, %v; want issue %q", res.Outcome, res.Captures, err, c.want)
			}
		})
	}
}

// TestCloseoutWaitingIsRecorded: a completed closeout whose ledger says it is
// waiting sets Item.Criteria and the next action; one that is not, does not.
func TestCloseoutWaitingIsRecorded(t *testing.T) {
	for _, waiting := range []bool{true, false} {
		f := newFixture(t, "", nil)
		f.gh.On(t, "api --include repos/o/r/issues/", ok(`{"state": "open"}`))
		led := f.ledger(t)
		led.Repo, led.Milestone = "o/r", Milestone{Number: 6}
		led.Items = append(led.Items, Item{Issue: 3, Title: "Issue 3", State: StateDelivering})
		f.setLedger(t, led)
		f.children.drive = func(_ context.Context, dir string, _ int) runs.Info {
			write(t, filepath.Join(dir, deliver.LedgerFile), fmt.Sprintf(`{"commits": [], "comments": [],
  "closed": {"issue": 3, "waiting": %v, "report": {"marker": "<!-- factory:child-3:report -->", "id": 9, "url": "https://github.com/o/r/issues/3#issuecomment-9"}}}`, waiting))
			return runs.Info{Status: runs.Completed}
		}
		if _, err := f.call(t, context.Background(), DeliverName, map[string]string{"issue": "3"}); err != nil {
			t.Fatal(err)
		}
		it := f.ledger(t).Items[0]
		hasNext := strings.Contains(it.Next, "prodcaptain criteria")
		if it.State != StateClosed || it.Criteria != waiting || hasNext != waiting {
			t.Errorf("waiting=%v: item = %+v; want closed, criteria %v, next action %v", waiting, it, waiting, waiting)
		}
	}
}

// earlier is what milestone.next reads of earlier runs' work.
func (f *fixture) earlier(t *testing.T) (earlierWork, error) {
	t.Helper()
	m, err := f.runner.open(steps.Input{StepID: NextName, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.dir})
	if err != nil {
		t.Fatal(err)
	}
	return m.earlierWork(context.Background())
}

// TestKeepAwake: milestone.awake keeps the Mac awake for the driver's own
// process, once per driver, with milestone.deliver doing it in a driver that
// resumed the run; a Mac on battery, and a caffeinate that can't start, are
// warnings, and the run goes on (J3b.6).
func TestKeepAwake(t *testing.T) {
	t.Run("the driver's process", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.dir = filepath.Join(filepath.Dir(f.dir), "m-awake-1")
		writeRun(t, f.dir, runs.Run{ID: "m-awake-1", Workflow: "deliver-milestone", Project: "demo", Worktree: f.worktree})
		// awake holds each driver's run ID for the process: a repeated run of
		// the test starts from none (R2-2).
		t.Cleanup(func() { awake.Delete("m-awake-1") })
		if err := profile.WritePins(f.dir, profile.Pins{}); err != nil {
			t.Fatal(err)
		}
		res, err := f.call(t, context.Background(), AwakeName, nil)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["warnings"] != "0" {
			t.Fatalf("awake = %+v %v, %v; want ok with no warning", res.Outcome, res.Captures, err)
		}
		if _, err := f.call(t, context.Background(), AwakeName, nil); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.power.pids, []int{os.Getpid()}) {
			t.Errorf("kept awake for %v, want once for the driver's process %d", f.power.pids, os.Getpid())
		}
	})
	t.Run("a resumed driver", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.dir = filepath.Join(filepath.Dir(f.dir), "m-awake-2")
		writeRun(t, f.dir, runs.Run{ID: "m-awake-2", Workflow: "deliver-milestone", Project: "demo", Worktree: f.worktree})
		// awake holds each driver's run ID for the process: a repeated run of
		// the test starts from none (R2-2).
		t.Cleanup(func() { awake.Delete("m-awake-2") })
		if err := profile.WritePins(f.dir, profile.Pins{}); err != nil {
			t.Fatal(err)
		}
		f.setLedger(t, Ledger{V: 1, Repo: "o/r", Items: []Item{{Issue: 12, State: StateReady, Left: true}}})
		if _, err := f.deliver(t, context.Background()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.power.pids, []int{os.Getpid()}) {
			t.Errorf("kept awake for %v, want the driver's process %d", f.power.pids, os.Getpid())
		}
	})
	t.Run("warnings", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.dir = filepath.Join(filepath.Dir(f.dir), "m-awake-3")
		writeRun(t, f.dir, runs.Run{ID: "m-awake-3", Workflow: "deliver-milestone", Project: "demo", Worktree: f.worktree})
		// awake holds each driver's run ID for the process: a repeated run of
		// the test starts from none (R2-2).
		t.Cleanup(func() { awake.Delete("m-awake-3") })
		if err := profile.WritePins(f.dir, profile.Pins{}); err != nil {
			t.Fatal(err)
		}
		f.power.fail, f.power.battery = errors.New("no such file"), true
		res, err := f.call(t, context.Background(), AwakeName, nil)
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("awake = %+v, %v; want ok", res.Outcome, err)
		}
		got := f.ledger(t).Warnings
		if len(got) != 2 || !strings.Contains(got[0], "could not start (no such file)") || got[1] != warnBattery {
			t.Errorf("warnings = %q, want caffeinate's, then the battery's", got)
		}
	})
	t.Run("the command", func(t *testing.T) {
		if got, want := AwakeCommand(4242).Args, []string{Caffeinate, "-i", "-w", "4242"}; !slices.Equal(got, want) {
			t.Errorf("command = %q, want %q", got, want)
		}
		if !BatteryPowered("Now drawing from 'Battery Power'\n -InternalBattery-0 80%") || BatteryPowered("Now drawing from 'AC Power'\n") {
			t.Errorf("BatteryPowered misreads pmset's first line")
		}
	})
}

// TestReport: milestone.issues reads the milestone's open issues for the
// report step, and milestone.report checks its answer: each open issue once,
// with one of the four results and why (J3b.5). Neither changes the
// worktree's tracked files or GitHub. A missing answer, an invalid one, and
// open issues that can't be read fail the step before the first issue
// (ADR-027): its next action runs the report again, which clears it.
func TestReport(t *testing.T) {
	setup := func(t *testing.T) *fixture {
		t.Helper()
		f := newFixture(t, "", nil)
		schemaText, err := os.ReadFile(filepath.Join("..", "..", "..", "schemas", "issue-report.json"))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(f.dir, stateio.SnapshotDir, "schemas", "issue-report.json"), string(schemaText))
		return f
	}
	answer := func(t *testing.T, f *fixture, text string) {
		t.Helper()
		write(t, filepath.Join(f.dir, prompt.AnswersDir, ReportAnswer), text)
	}
	issues := func(t *testing.T, f *fixture) steps.Result {
		t.Helper()
		res, err := f.call(t, context.Background(), IssuesName, map[string]string{"milestone": "6"})
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("issues = %+v, %v; want ok", res.Outcome, err)
		}
		return res
	}
	report := func(t *testing.T, f *fixture) Report {
		t.Helper()
		res, err := f.call(t, context.Background(), ReportName, map[string]string{"report": "report"})
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("report = %+v, %v; want ok", res.Outcome, err)
		}
		r, ok, err := ReadReport(f.dir)
		if err != nil || !ok {
			t.Fatalf("read the report: %v, %v", ok, err)
		}
		if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
			t.Errorf("worktree status = %q, want unchanged", status)
		}
		return r
	}

	t.Run("an answer for each issue", func(t *testing.T) {
		f := setup(t)
		f.milestone(t, page(openIssue(1, "Edit docs/architecture.md"), openIssue(2, "")))
		res := issues(t, f)
		if res.Captures["ok"] != "true" || res.Captures["issues"] != "2" {
			t.Fatalf("issues captures = %v, want ok with 2 issues", res.Captures)
		}
		var in reportInput
		data, err := os.ReadFile(filepath.Join(f.worktree, filepath.FromSlash(res.Captures["input"])))
		if err != nil || json.Unmarshal(data, &in) != nil || len(in.Issues) != 2 || in.Issues[0].Body != "Edit docs/architecture.md" {
			t.Fatalf("input %s = %s, %v; want both issues with their bodies", res.Captures["input"], data, err)
		}
		answer(t, f, `{"issues": [{"issue": 1, "result": "contract_approval", "why": "it edits docs/architecture.md"}, {"issue": 2, "result": "ready", "why": "clear"}]}`)
		r := report(t, f)
		if r.Warning != "" || len(r.Issues) != 2 || r.Issues[0].Result != "contract_approval" || r.Issues[0].Title != "Issue 1" || r.Milestone.Number != 6 {
			t.Errorf("report = %+v, want both issues, #1 needing a contract approval", r)
		}
		for _, c := range f.ghCalls(t) {
			if !strings.HasPrefix(c, "api --include repos/") && !strings.HasPrefix(c, "api --include --paginate") {
				t.Errorf("a call other than a read: %s", c)
			}
		}
	})

	for name, text := range map[string]string{
		"a missing answer":     "",
		"an issue left out":    `{"issues": [{"issue": 1, "result": "ready", "why": "clear"}]}`,
		"an issue not open":    `{"issues": [{"issue": 1, "result": "ready", "why": "clear"}, {"issue": 2, "result": "ready", "why": "clear"}, {"issue": 9, "result": "ready", "why": "x"}]}`,
		"an answer off schema": `{"issues": [{"issue": 1, "result": "maybe", "why": "?"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.milestone(t, page(openIssue(1, ""), openIssue(2, "")))
			issues(t, f)
			if text != "" {
				answer(t, f, text)
			}
			res, err := f.call(t, context.Background(), ReportName, map[string]string{"report": "report"})
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "there is no valid report on the issues") ||
				res.Outcome.Next != "`prodcaptain resume m-1 --from report` runs the report again; no issue starts before it is valid" {
				t.Fatalf("report = %+v, %v; want refused, with a resume from the report step as the next action", res.Outcome, err)
			}
			if r, ok, err := ReadReport(f.dir); err != nil || !ok || r.Warning == "" || len(r.Issues) != 0 {
				t.Errorf("report = %+v (%v, %v), want a warning and no result", r, ok, err)
			}
			// The next action: the report step answers again, validly.
			answer(t, f, `{"issues": [{"issue": 1, "result": "ready", "why": "clear"}, {"issue": 2, "result": "unclear", "why": "no criteria"}]}`)
			if r := report(t, f); r.Warning != "" || len(r.Issues) != 2 {
				t.Errorf("report after it ran again = %+v, want both issues and no warning", r)
			}
		})
	}

	t.Run("issues that can't be read", func(t *testing.T) {
		f := setup(t)
		f.gh.Once(t, "api --include repos/o/r/milestones/6", ghtest.Reply{Header: ghtest.Head("500 Internal Server Error"), Code: 1, Stderr: "gh: server error (HTTP 500)"})
		res, err := f.call(t, context.Background(), IssuesName, map[string]string{"milestone": "6"})
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") {
			t.Fatalf("issues = %+v, %v; want failed, with resume as the next action", res.Outcome, err)
		}
		if _, ok, _ := ReadReport(f.dir); ok {
			t.Errorf("a report was written, want none before the issues are read")
		}
		// The next action: a resume reads them again, once GitHub answers.
		f.milestone(t, page(openIssue(1, "")))
		if res := issues(t, f); res.Captures["ok"] != "true" || res.Captures["issues"] != "1" {
			t.Errorf("issues after the resume = %v, want #1 read for the report", res.Captures)
		}
	})

	t.Run("no open issue", func(t *testing.T) {
		f := setup(t)
		f.milestone(t, page())
		if res := issues(t, f); res.Captures["ok"] != "false" {
			t.Fatalf("issues captures = %v, want ok false, which skips the report step", res.Captures)
		}
		if r := report(t, f); r.Warning != "" || len(r.Issues) != 0 {
			t.Errorf("report = %+v, want a valid, empty one", r)
		}
	})
}
