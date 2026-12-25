package factory_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// J3b end to end, with auto-merge off: deliver-milestone picks the
// milestone's one eligible issue, never its release issue, and delivers it
// with a child develop-issue run that runs in the milestone run's driver,
// under its worktree claim, to a pull request at readiness; with nothing
// eligible left, the run completes and releases the worktree, and nothing
// was merged.
func TestDeliverMilestone(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)
	ok := func(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }
	d.gh.On(t, "api --include repos/o/r/milestones/6", ok(`{"number": 6, "title": "Stage 6", "html_url": "https://github.com/o/r/milestone/6", "state": "open"}`))
	// #7 stays open after its delivery: merging is the operator's.
	d.gh.On(t, "api --include --paginate repos/o/r/issues?milestone=6&state=open&per_page=100", ok(`[
	  {"number": 7, "title": "Add a thing", "body": "Make a.txt say fixed.", "html_url": "https://github.com/o/r/issues/7", "state": "open", "labels": []},
	  {"number": 8, "title": "Verify release readiness", "body": "", "html_url": "https://github.com/o/r/issues/8", "state": "open", "labels": [{"name": "release"}]}]`))
	d.gh.On(t, "api --include repos/o/r/issues/7", ok(`{"number": 7, "state": "open"}`))

	r := d.result(t, "run", "deliver-milestone", "milestone=6", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	led, err := milestone.ReadLedger(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Items) != 1 {
		t.Fatalf("ledger items = %+v, want #7 alone", led.Items)
	}
	it := led.Items[0]
	if it.Issue != 7 || it.State != milestone.StateReady || it.PR == nil || it.PR.Number != 12 || it.Merge != nil {
		t.Errorf("ledger item = %+v, want #7 ready with pull request #12, not merged", it)
	}
	if got, want := waitReasons(led), []string{"#7: delivered by this run: pull request #12", "#8: label release"}; !slices.Equal(got, want) {
		t.Errorf("waiting = %q, want %q", got, want)
	}

	child := d.result(t, "status", it.Child)
	want(t, child, runs.Completed, "", "", "")
	if child.Within != r.ID || child.Workflow != "develop-issue" || child.Params["issue"] != "7" {
		t.Errorf("child run = %s of %s with %v, within %q; want develop-issue issue=7 within %s", child.ID, child.Workflow, child.Params, child.Within, r.ID)
	}
	if child.Summary == nil || child.Summary.HeadSHA == nil || *child.Summary.HeadSHA != it.Head {
		t.Errorf("the child's summary = %+v, want the head the ledger approved, %s", child.Summary, it.Head)
	}
	if got := d.recorded(t, "phases"); got != "implement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q, want one delivery's", got)
	}
	if owner := d.claimedBy(t); owner != "" {
		t.Errorf("the completed run left the worktree claimed by %s", owner)
	}
	// With auto-merge off, nothing is merged. (The child's own writes are
	// P6's, as in TestDevelopIssue.)
	for _, c := range d.gh.Calls(t) {
		if call := strings.Join(c.Args, " "); strings.Contains(call, "/merge") {
			t.Errorf("a merge was requested with auto-merge off: %s", call)
		}
	}
}

// waitReasons are the ledger's waiting issues, as "#<n>: <reason>".
func waitReasons(led milestone.Ledger) []string {
	var out []string
	for _, w := range led.Waiting {
		out = append(out, "#"+strconv.Itoa(w.Issue)+": "+w.Reason)
	}
	return out
}
