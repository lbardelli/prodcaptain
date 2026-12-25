package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/review"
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
	runner              Runner
}

// newFixture makes the run. profileExtra is added to the profile's fields,
// and budgets are the run's pinned budgets.
func newFixture(t *testing.T, profileExtra string, budgets map[string]int) *fixture {
	t.Helper()
	f := &fixture{home: t.TempDir(), gh: ghtest.New(t), clock: ghtest.NewClock()}
	f.worktree, _ = gittest.Clone(t)
	w, _ := json.Marshal(f.worktree)
	github := `"github": {"repo": "o/r", "base_branch": "main"}`
	if strings.Contains(profileExtra, `"github"`) {
		github = "" // profileExtra sets its own
	}
	fields := slices.DeleteFunc([]string{`"context": {"docs": []}`, github, profileExtra}, func(s string) bool { return s == "" })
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
	f.runner = Runner{Env: append(os.Environ(), "PRODCAPTAIN_HOME="+f.home, f.gh.Env()), Clock: f.clock, Children: f.children}
	return f
}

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
	// drive, when set, is the status the child has after drive n (from 1).
	drive func(ctx context.Context, dir string, n int) runs.Info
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
	if info.Status == runs.Completed {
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
		want := "end the run with `prodcaptain abandon m-1`, then start one with the number of an open milestone of o/r, which `prodcaptain pick milestones` lists: `prodcaptain run deliver-milestone milestone=<number>`"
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
			if err != nil || res.Outcome.Status == steps.StatusOK {
				t.Fatalf("deliver = %+v, %v; want the run stopped with the child's next action", res.Outcome, err)
			}
			if !strings.Contains(res.Outcome.Reason, "child-12") || !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") {
				t.Errorf("outcome = %+v, want the child named, and the run's resume", res.Outcome)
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
// child is resumed once, and a second interruption stops the run; an issue
// closed during its delivery stops the run unless its pull request was
// merged; an abandoned child's issue is skipped; a resumed run lends the
// worktree to the child its ledger records; and each other state of a child
// stops the run with a next action. The cases of a child interrupted again,
// a closed issue, a running child and a stopped child follow their next
// action's resume, and those of a child at an interactive step and of a
// child whose next action reruns it follow its abandon; the cases of a
// missing run folder and of no readiness, whose next action ends this run,
// only assert it.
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

	t.Run("a child interrupted again stops the run", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.picked(t)
		f.children.drive = func(context.Context, string, int) runs.Info { return runs.Info{Status: runs.Interrupted} }
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "interrupted again") {
			t.Fatalf("deliver = %+v, %v; want failed, interrupted again", res.Outcome, err)
		}
		if !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") || !strings.Contains(res.Outcome.Next, "prodcaptain abandon child-12") {
			t.Errorf("next = %q, want the run's resume, or the child's abandon", res.Outcome.Next)
		}
		if got := f.children.count(); got != 2 {
			t.Errorf("the child was driven %d times, want 2", got)
		}
		if it := f.ledger(t).Items[0]; it.State != StateDelivering || it.Resumed != 1 || it.Child != "child-12" {
			t.Errorf("ledger item = %+v, want still delivering by child-12, resumed once", it)
		}
		// The next action: the operator's resume drives the child at once.
		f.children.drive = nil
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady {
			t.Errorf("ledger item = %+v, want ready", it)
		}
	})

	t.Run("an issue closed with its pull request open stops the run", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{{Issue: 12, Title: "Issue 12", State: StateDelivering}}})
		f.gh.Once(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "closed"}`))
		f.gh.On(t, "api --include repos/o/r/issues/12", ok(`{"number": 12, "state": "open"}`))
		f.gh.On(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: `{"number": 5, "url": "https://github.com/o/r/pull/5", "state": "OPEN", "headRefOid": "` + head + `", "baseRefName": "main"}`})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "#12 was closed on GitHub") {
			t.Fatalf("deliver = %+v, %v; want failed, #12 closed", res.Outcome, err)
		}
		if !strings.Contains(res.Outcome.Next, "reopen #12, then `prodcaptain resume m-1`") {
			t.Errorf("next = %q, want reopen #12, then the run's resume", res.Outcome.Next)
		}
		if it := f.ledger(t).Items[0]; it.State != StateDelivering || it.PR == nil || it.PR.Number != 5 {
			t.Errorf("ledger item = %+v, want still delivering, with pull request #5", it)
		}
		// The next action: #12 reopened, the resume records it ready, without
		// driving the completed child again.
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady {
			t.Errorf("ledger item = %+v, want ready", it)
		}
		if got := f.children.count(); got != 1 {
			t.Errorf("the child was driven %d times, want 1", got)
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
		if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "child-12") {
			t.Fatalf("deliver = %+v, %v; want blocked on child-12", res.Outcome, err)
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

	t.Run("a child at an interactive step waits for the operator", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.delivering(t, runs.Info{Status: string(model.ParkTerminal), Park: &model.Park{Kind: model.ParkTerminal, Step: "login", Reason: "the step needs a terminal", Next: "prodcaptain attach child-12"}})
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the step needs a terminal") {
			t.Fatalf("deliver = %+v, %v; want blocked on the child's terminal step", res.Outcome, err)
		}
		if want := childNext("prodcaptain attach child-12"); res.Outcome.Next != want {
			t.Errorf("next = %q, want %q", res.Outcome.Next, want)
		}
		if it := f.ledger(t).Items[0]; it.State != StateDelivering || f.children.count() != 0 {
			t.Errorf("ledger item = %+v after %d drives, want still delivering, and the child not driven in this process", it, f.children.count())
		}
		// The next action, its abandon: the resume goes on without #12.
		f.children.mu.Lock()
		f.children.status[filepath.Join(runs.RunsDir(f.home), "demo", "child-12")] = runs.Info{Run: runs.Run{ID: "child-12"}, Status: runs.Abandoned}
		f.children.mu.Unlock()
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateSkipped {
			t.Errorf("ledger item = %+v, want skipped", it)
		}
	})

	t.Run("a child whose next action reruns it is abandoned, not rerun", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.picked(t)
		// As check_repair_exhausted gives it: only a new run of the child helps.
		rerun := "fix it, then start a new run: end the run with `prodcaptain abandon child-12`, then run it again with `prodcaptain rerun child-12`"
		f.children.drive = func(context.Context, string, int) runs.Info {
			return runs.Info{Status: runs.Failed, Reason: "check_repair_exhausted: the checks still fail", Next: rerun}
		}
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "check_repair_exhausted") {
			t.Fatalf("deliver = %+v, %v; want failed, the child's checks", res.Outcome, err)
		}
		if want := childNext(rerun); res.Outcome.Next != want {
			t.Errorf("next = %q, want %q", res.Outcome.Next, want)
		}
		if it := f.ledger(t).Items[0]; it.State != StateDelivering || f.children.count() != 1 {
			t.Errorf("ledger item = %+v after %d drives, want still delivering after one", it, f.children.count())
		}
		// The next action: child-12 abandoned, the resume goes on without #12,
		// and leaves the child as it is, for its rerun once this run ends.
		f.children.mu.Lock()
		f.children.status[filepath.Join(runs.RunsDir(f.home), "demo", "child-12")] = runs.Info{Run: runs.Run{ID: "child-12"}, Status: runs.Abandoned}
		f.children.mu.Unlock()
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateSkipped || f.children.count() != 1 {
			t.Errorf("ledger item = %+v after %d drives, want skipped, and child-12 not driven again", it, f.children.count())
		}
	})

	t.Run("a stopped child stops the run", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.picked(t)
		f.children.drive = func(context.Context, string, int) runs.Info {
			return runs.Info{Status: runs.Stopped, Reason: "stopped by the operator"}
		}
		res, err := f.deliver(t, context.Background())
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "is stopped: stopped by the operator") {
			t.Fatalf("deliver = %+v, %v; want failed, the child stopped", res.Outcome, err)
		}
		if !strings.Contains(res.Outcome.Next, "prodcaptain resume m-1") || !strings.Contains(res.Outcome.Next, "prodcaptain abandon child-12") {
			t.Errorf("next = %q, want the run's resume, or the child's abandon", res.Outcome.Next)
		}
		if it := f.ledger(t).Items[0]; it.State != StateDelivering || f.children.count() != 1 {
			t.Errorf("ledger item = %+v after %d drives, want still delivering after one", it, f.children.count())
		}
		// The next action: the resume drives the child again.
		f.children.drive = nil
		if res, err := f.deliver(t, context.Background()); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed deliver = %+v, %v; want ok", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady || f.children.count() != 2 {
			t.Errorf("ledger item = %+v after %d drives, want ready after two", it, f.children.count())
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

		t.Run("a child completed with no readiness stops the run, auto_merge="+autoMerge, func(t *testing.T) {
			f := newFixture(t, "", nil)
			f.autoMerge(t, autoMerge)
			f.delivering(t, runs.Info{Status: runs.Completed})
			res, err := f.deliver(t, context.Background())
			if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "completed with no pull request at readiness") {
				t.Fatalf("deliver = %+v, %v; want failed, no readiness", res.Outcome, err)
			}
			if want := "see what child-12 left with `prodcaptain status child-12`; deliver #12 by hand and close it; " + ready + "then end the run with `prodcaptain abandon m-1`, then run it again with `prodcaptain rerun m-1`, which no longer picks #12"; res.Outcome.Next != want {
				t.Errorf("next = %q, want %q", res.Outcome.Next, want)
			}
			if it := f.ledger(t).Items[0]; it.State != StateDelivering || it.PR != nil || f.children.count() != 0 {
				t.Errorf("ledger item = %+v after %d drives, want still delivering, with no pull request, not driven", it, f.children.count())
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

// childNext is the next action of the milestone run m-1 that child-12, which
// delivers #12, stopped with next.
func childNext(next string) string {
	return "for child-12: " + next + ". If that keeps child-12, `prodcaptain resume m-1` goes on with it. " +
		"If it abandons or reruns child-12, or to go on without #12: abandon child-12 with `prodcaptain abandon child-12` and don't rerun it yet, then `prodcaptain resume m-1`, which goes on without #12; " +
		"once this run has released the worktree (it completed, or you abandoned it), `prodcaptain rerun child-12` delivers #12"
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
func (f *fixture) readyItem(t *testing.T) {
	t.Helper()
	f.setLedger(t, Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6},
		Items: []Item{{Issue: 12, Title: "Issue 12", State: StateReady, Child: "child-12", PR: &PR{Number: 5, URL: "https://github.com/o/r/pull/5"}, Head: head}}})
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
// the REST API at the head its readiness approved, once: a head that moved
// since readiness is not merged, and one merged already, by the runner or by
// hand, is not merged again (J3b.4, P15).
func TestMergeAtApprovedHeadOnly(t *testing.T) {
	const view = "pr view 5 --repo o/r"
	t.Run("the approved head", func(t *testing.T) {
		f := newFixture(t, `"milestone_runner": {"merge_method": "squash"}`, nil)
		f.readyItem(t)
		f.gh.Once(t, view, prView("OPEN", head))
		f.gh.On(t, view, prView("MERGED", head))
		f.gh.On(t, "api --include -X PUT", ok(`{"merged": true}`))
		for range 2 { // the second is a resume: it merges nothing again
			res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
				t.Fatalf("merge = %+v %v, %v; want merged", res.Outcome, res.Captures, err)
			}
		}
		want := []string{"api --include -X PUT repos/o/r/pulls/5/merge -f sha=" + head + " -f merge_method=squash"}
		if got := f.merges(t); !slices.Equal(got, want) {
			t.Errorf("merges = %q, want %q: one, at the approved head", got, want)
		}
		if m := f.ledger(t).Items[0].Merge; m == nil || m.By != "runner" || m.Head != head || m.Commit == "" {
			t.Errorf("merge record = %+v, want the runner's, at the approved head, with its merge commit", m)
		}
	})

	t.Run("a head that moved", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.readyItem(t)
		f.gh.On(t, view, prView("OPEN", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"))
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "moved since readiness") {
			t.Fatalf("merge = %+v, %v; want failed, as the head moved", res.Outcome, err)
		}
		if got := f.merges(t); len(got) > 0 {
			t.Errorf("merges = %q, want none", got)
		}
		// The next action is to merge it by hand; the resume then records
		// that merge, and asks for no other.
		f.gh = ghtest.New(t)
		f.runner.Env = append(os.Environ(), "PRODCAPTAIN_HOME="+f.home, f.gh.Env())
		f.gh.On(t, view, prView("MERGED", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"))
		res, err = f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("resumed merge = %+v, %v; want ok", res.Outcome, err)
		}
		if m := f.ledger(t).Items[0].Merge; m == nil || m.By != "outside" {
			t.Errorf("merge record = %+v, want one made outside the runner", m)
		}
		if got := f.merges(t); len(got) > 0 {
			t.Errorf("merges = %q, want none", got)
		}
	})

	t.Run("GitHub refuses", func(t *testing.T) {
		f := newFixture(t, "", nil)
		f.readyItem(t)
		f.gh.On(t, view, prView("OPEN", head))
		f.gh.On(t, "api --include -X PUT", ghtest.Reply{Header: ghtest.Head("409 Conflict"), Stdout: `{"message": "Head branch was modified"}`, Stderr: "gh: Head branch was modified. Review and try the merge again. (HTTP 409)", Code: 1})
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "was not merged") {
			t.Fatalf("merge = %+v, %v; want failed, not merged", res.Outcome, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateReady {
			t.Errorf("item state = %s, want still ready", it.State)
		}
	})
}

// TestIssueBudget: a run picks at most budgets.milestone_issues issues: with
// that many picked, an eligible issue left fails the run, naming each one,
// and none left ends it (J3b.2, P17). A budget above its ceiling of 100 is
// refused.
func TestIssueBudget(t *testing.T) {
	delivered := Ledger{V: 1, Repo: "o/r", Milestone: Milestone{Number: 6}, Items: []Item{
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
