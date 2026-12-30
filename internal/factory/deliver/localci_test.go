package deliver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// statusCall is the gh call that posts the passing local result on head, as
// gh gets it: ghx gives every gh api call --include.
func statusCall(head string) string {
	return "api --include --method POST repos/o/r/statuses/" + head + " -f state=success -f context=" + profile.LocalCIContext + " -f description="
}

// pinCI pins the fixture's run to the CI mode.
func (f fixture) pinCI(t *testing.T, mode string) {
	t.Helper()
	if err := profile.WritePins(f.runDir, profile.NewPins(profile.Layer{CI: profile.CI{Mode: mode}}, nil)); err != nil {
		t.Fatal(err)
	}
}

// home is the fixture's ProdCaptain home, which holds its run folder.
func (f fixture) home() string { return filepath.Dir(filepath.Dir(filepath.Dir(f.runDir))) }

// allow gives the fixture's project the permission id, as `prodcaptain setup
// --allow` does.
func (f fixture) allow(t *testing.T, id string) {
	t.Helper()
	p, err := profile.Load(f.home(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := profile.SetPermission(f.home(), p, id, true); err != nil {
		t.Fatal(err)
	}
}

// J1.6, ADR-029 (#325): a run that pinned Local CI posts, right after its
// push, its passing result on the head the checks certified, naming where
// they ran, the tree and the run; once per head, also when the push is
// resumed. A post that fails fails the push with its next action, and the
// resume posts it. A run on GitHub-hosted CI posts nothing.
func TestPushPostsTheLocalResult(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.pinCI(t, profile.CILocal)
	f.changed(t)
	commit := f.ok(t, CommitName, f.commitInput(), "committed")
	head := commit["sha"]
	tree := f.ledger(t).Commits[0].Tree

	f.gh.Once(t, statusCall(head), ghtest.Reply{Stderr: "HTTP 502: Bad Gateway\n", Code: 1})
	f.refused(t, PushName, f.input("push"), "HTTP 502")
	if l := f.ledger(t); l.Pushed != head || l.LocalCI != "" {
		t.Errorf("after the failed post, the ledger is %+v; want %s pushed and no local result", l, head)
	}
	f.ok(t, PushName, f.input("push"), "skipped")
	f.ok(t, PushName, f.input("push"), "skipped")
	if n := f.count(t, statusCall(head)); n != 2 {
		t.Errorf("the status was posted %d times; want the failed post and one more", n)
	}
	if l := f.ledger(t); l.LocalCI != head {
		t.Errorf("ledger %+v; want the local result on %s", l, head)
	}
	want := statusCall(head) + "Checks passed on the operator's Mac: tree " + tree[:12] + ", ProdCaptain run run-1"
	if n := f.count(t, want); n != 2 {
		t.Errorf("no status said where the checks ran, on which tree and in which run: want %q among %+v", want, f.gh.Calls(t))
	}

	// readiness finds it posted and posts it no more, but runs the head's
	// failed gates again, as they may have run before the post; once.
	f.allow(t, profile.UseHostedCI)
	runs := "api --include repos/o/r/actions/runs?head_sha=" + head + "&event=pull_request&status=failure&per_page=100"
	f.gh.On(t, runs, ghtest.Reply{Stdout: `{"total_count": 1, "workflow_runs": [{"id": 41}]}`})
	for range 2 {
		if out, err := (f.d).LocalResult(context.Background(), f.input("readiness"), head, tree); err != nil || out.Status != steps.StatusOK {
			t.Fatalf("readiness's local result: %+v, %v; want ok", out, err)
		}
	}
	if n := f.count(t, statusCall(head)); n != 2 {
		t.Errorf("readiness posted the status again: %d posts in %+v", n, f.gh.Calls(t))
	}
	if f.count(t, runs) != 1 || f.count(t, "api --include --method POST repos/o/r/actions/runs/41/rerun-failed-jobs") != 1 {
		t.Errorf("gh ran %+v; want the head's failed run 41 run again once, after the push posted the status", f.gh.Calls(t))
	}
	if l := f.ledger(t); l.LocalCIRerun != head {
		t.Errorf("ledger %+v; want the rerun recorded on %s", l, head)
	}

	hosted := setup(t)
	hosted.pinCI(t, profile.CIHosted)
	hosted.changed(t)
	hostedHead := hosted.ok(t, CommitName, hosted.commitInput(), "committed")["sha"]
	hosted.ok(t, PushName, hosted.input("push"), "pushed")
	if out, err := hosted.d.LocalResult(context.Background(), hosted.input("readiness"), hostedHead, "t"); err != nil || out.Status != steps.StatusOK {
		t.Errorf("a hosted run's readiness: %+v, %v; want ok", out, err)
	}
	if n := hosted.count(t, "api"); n != 0 || hosted.ledger(t).LocalCI != "" {
		t.Errorf("a hosted run called gh api %d times, ledger %+v; want no local result", n, hosted.ledger(t))
	}
}

// ADR-029: a head whose tree has no passing record of every required check,
// as a commit certified by the secret scan alone, gets no local result: its
// pull request's gate finds none, and waits for a run that certifies it.
func TestNoLocalResultWithoutEveryRequiredCheck(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.pinCI(t, profile.CILocal)
	f.changed(t)
	head := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]
	tree := f.ledger(t).Commits[0].Tree
	if err := os.Remove(filepath.Join(f.runDir, checks.CertDir, tree, "go-test.json")); err != nil {
		t.Fatal(err)
	}
	f.ok(t, PushName, f.input("push"), "pushed")
	if out, err := f.d.LocalResult(context.Background(), f.input("readiness"), head, tree); err != nil || out.Status != steps.StatusOK {
		t.Fatalf("readiness's local result: %+v, %v; want ok, with nothing posted", out, err)
	}
	if n := f.count(t, "api"); n != 0 || f.ledger(t).LocalCI != "" {
		t.Errorf("gh api ran %d times, ledger %+v; want no local result for a head without every required check", n, f.ledger(t))
	}
}

// ADR-029: a head the run certified but didn't push, as the head of a pull
// request it reviewed (J4), gets its local result at readiness, after the
// pull request's workflow ran: each failed workflow run of the head runs its
// failed jobs again, so the gate reads the result.
func TestReadinessPostsTheLocalResultAndRerunsTheGate(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.pinCI(t, profile.CILocal)
	f.changed(t)
	// After the checks are certified: a permission alone keeps them current,
	// so the result is posted.
	f.allow(t, profile.UseHostedCI)
	head := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]
	tree := f.ledger(t).Commits[0].Tree
	runs := "api --include repos/o/r/actions/runs?head_sha=" + head + "&event=pull_request&status=failure&per_page=100"
	f.gh.On(t, runs, ghtest.Reply{Stdout: `{"total_count": 2, "workflow_runs": [{"id": 41}, {"id": 42}]}`})

	out, err := f.d.LocalResult(context.Background(), f.input("readiness"), head, tree)
	if err != nil || out.Status != steps.StatusOK {
		t.Fatalf("readiness's local result: %+v, %v; want ok", out, err)
	}
	if f.count(t, statusCall(head)) != 1 || f.count(t, runs) != 1 ||
		f.count(t, "api --include --method POST repos/o/r/actions/runs/41/rerun-failed-jobs") != 1 || f.count(t, "api --include --method POST repos/o/r/actions/runs/42/rerun-failed-jobs") != 1 {
		t.Errorf("gh ran %+v; want the status on %s, then each failed run's jobs again", f.gh.Calls(t), head)
	}
	if strings.Contains(f.ledger(t).Pushed, head) {
		t.Errorf("readiness recorded a push: %+v", f.ledger(t))
	}
}

// ADR-029: a rerun that fails after the post fails readiness with its next
// action, and the resume runs the head's failed jobs again, without posting
// the status again; once it succeeded, readiness reruns nothing more.
func TestReadinessRetriesAFailedRerun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.pinCI(t, profile.CILocal)
	f.allow(t, profile.UseHostedCI)
	f.changed(t)
	head := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]
	tree := f.ledger(t).Commits[0].Tree
	runs := "api --include repos/o/r/actions/runs?head_sha=" + head + "&event=pull_request&status=failure&per_page=100"
	rerun := "api --include --method POST repos/o/r/actions/runs/41/rerun-failed-jobs"
	f.gh.On(t, runs, ghtest.Reply{Stdout: `{"total_count": 1, "workflow_runs": [{"id": 41}]}`})
	f.gh.Once(t, rerun, ghtest.Reply{Stderr: "HTTP 502: Bad Gateway\n", Code: 1})

	out, err := f.d.LocalResult(context.Background(), f.input("readiness"), head, tree)
	if err != nil || out.Status != steps.StatusFailed || !strings.Contains(out.Reason, "HTTP 502") || !strings.Contains(out.Next, "prodcaptain resume run-1") {
		t.Fatalf("readiness after a failed rerun: %+v, %v; want failed, saying HTTP 502, with the resume as next action", out, err)
	}
	if l := f.ledger(t); l.LocalCI != head || l.LocalCIRerun != "" {
		t.Errorf("after the failed rerun, the ledger is %+v; want the status on %s and no rerun", l, head)
	}
	for range 2 {
		if out, err := f.d.LocalResult(context.Background(), f.input("readiness"), head, tree); err != nil || out.Status != steps.StatusOK {
			t.Fatalf("the resumed readiness: %+v, %v; want ok", out, err)
		}
	}
	if n := f.count(t, statusCall(head)); n != 1 {
		t.Errorf("the status was posted %d times; want once", n)
	}
	if f.count(t, runs) != 2 || f.count(t, rerun) != 2 {
		t.Errorf("gh ran %+v; want the failed rerun, and one more on the resume", f.gh.Calls(t))
	}
	if l := f.ledger(t); l.LocalCIRerun != head {
		t.Errorf("ledger %+v; want the rerun recorded on %s", l, head)
	}
}

// J1.8: running a head's failed jobs again uses GitHub-hosted CI, which a
// project set up before its permissions doesn't allow. Readiness then runs
// none, fails with the answer as its next action, and records one
// outstanding requirement naming the run, answered with `prodcaptain setup
// --allow=hosted_ci`; once it is allowed, the resume runs them, and the
// requirement no longer holds the run.
func TestReadinessNeedsHostedCIToRunTheGateAgain(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.pinCI(t, profile.CILocal)
	f.changed(t)
	head := f.ok(t, CommitName, f.commitInput(), "committed")["sha"]
	tree := f.ledger(t).Commits[0].Tree
	runs := "api --include repos/o/r/actions/runs?head_sha=" + head + "&event=pull_request&status=failure&per_page=100"
	rerun := "api --include --method POST repos/o/r/actions/runs/41/rerun-failed-jobs"
	f.gh.On(t, runs, ghtest.Reply{Stdout: `{"total_count": 1, "workflow_runs": [{"id": 41}]}`})

	for range 2 {
		out, err := f.d.LocalResult(context.Background(), f.input("readiness"), head, tree)
		if err != nil || out.Status != steps.StatusFailed || !strings.Contains(out.Reason, "hosted_ci") ||
			!strings.Contains(out.Next, "`prodcaptain setup --allow=hosted_ci`") || !strings.Contains(out.Next, "prodcaptain resume run-1") {
			t.Fatalf("readiness without hosted_ci: %+v, %v; want failed, asking to allow hosted_ci, then resume", out, err)
		}
	}
	if n := f.count(t, rerun); n != 0 {
		t.Errorf("the failed jobs ran again %d times without hosted_ci; want none", n)
	}
	if l := f.ledger(t); l.LocalCI != head || l.LocalCIRerun != "" {
		t.Errorf("ledger %+v; want the status on %s and no rerun", l, head)
	}
	reqs, err := checks.ReadRequirements(f.home(), "demo")
	if err != nil || len(reqs) != 1 || reqs[0].Check != checks.HostedCICheck || reqs[0].Permission != profile.UseHostedCI ||
		checks.AllowAsked(reqs[0].Text) != profile.UseHostedCI || len(reqs[0].Deliveries) != 1 || reqs[0].Deliveries[0].Run != "run-1" {
		t.Fatalf("outstanding requirements %+v, %v; want one, answered by allowing hosted_ci, with run-1 waiting", reqs, err)
	}

	// The answer changes only the profile's permissions, which keeps the
	// checks the run certified current (J1.7, J5.7): nothing runs again.
	f.allow(t, profile.UseHostedCI)
	if found, problems, err := (checks.Runner{Getenv: f.d.getenv}).Certify(f.runDir, tree); err != nil || len(problems) != 0 || len(found) == 0 {
		t.Fatalf("Certify once hosted_ci is allowed: %+v, %v, %v; want every check still passing", found, problems, err)
	}
	if out, err := f.d.LocalResult(context.Background(), f.input("readiness"), head, tree); err != nil || out.Status != steps.StatusOK {
		t.Fatalf("readiness once hosted_ci is allowed: %+v, %v; want ok", out, err)
	}
	if n := f.count(t, rerun); n != 1 {
		t.Errorf("the failed jobs ran again %d times once allowed; want once", n)
	}
	if reqs, err := checks.ReadRequirements(f.home(), "demo"); err != nil || len(reqs) != 0 {
		t.Errorf("outstanding requirements once the jobs ran again: %+v, %v; want none", reqs, err)
	}
}
