package factory_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
)

// newMilestoneDelivery is a delivery project whose milestone 6 has two open
// issues: #7, which develop-issue delivers as pull request #12, and the
// release issue #8.
func newMilestoneDelivery(t *testing.T) delivery {
	t.Helper()
	d := newDelivery(t)
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)
	ok := func(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }
	d.gh.On(t, "api --include repos/o/r/milestones/6", ok(`{"number": 6, "title": "Stage 6", "html_url": "https://github.com/o/r/milestone/6", "state": "open"}`))
	// #7 stays open after its delivery, as GitHub's list was read.
	d.gh.On(t, "api --include --paginate repos/o/r/issues?milestone=6&state=open&per_page=100", ok(`[
	  {"number": 7, "title": "Add a thing", "body": "Make a.txt say fixed.", "html_url": "https://github.com/o/r/issues/7", "state": "open", "labels": []},
	  {"number": 8, "title": "Verify release readiness", "body": "", "html_url": "https://github.com/o/r/issues/8", "state": "open", "labels": [{"name": "release"}]}]`))
	d.gh.On(t, "api --include repos/o/r/issues/7", ok(`{"number": 7, "state": "open"}`))
	// No pull request from an earlier run is open.
	d.gh.On(t, "api --include --paginate repos/o/r/pulls?state=open&per_page=100", ok(`[]`))
	// The report's read-only drafter (J3b.5).
	write(t, filepath.Join(d.stub, "drafter.json"), `{"issues": [{"issue": 7, "result": "ready", "why": "It names the file and the text."}, {"issue": 8, "result": "unclear", "why": "No acceptance criteria."}]}`, 0o644)
	return d
}

// deliveredItem checks the milestone run r completed with #7 alone delivered,
// by a child develop-issue run within r, whose readiness approved the head
// the ledger records, and the release issue #8 waiting; it returns #7's
// ledger item.
func (d delivery) deliveredItem(t *testing.T, r result, state string) milestone.Item {
	t.Helper()
	want(t, r, runs.Completed, "", "", "")
	led, err := milestone.ReadLedger(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Items) != 1 {
		t.Fatalf("ledger items = %+v, want #7 alone", led.Items)
	}
	it := led.Items[0]
	if it.Issue != 7 || it.State != state || it.PR == nil || it.PR.Number != 12 {
		t.Errorf("ledger item = %+v, want #7 %s with pull request #12", it, state)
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
	// J3b.5: before the first issue, the read-only drafter reported on both
	// open issues, the release issue included.
	report, ok, err := milestone.ReadReport(r.Dir)
	if err != nil || !ok || report.Warning != "" || len(report.Issues) != 2 || report.Issues[0].Issue != 7 || report.Issues[1].Result != "unclear" {
		t.Errorf("report = %+v (%v, %v), want #7 ready and #8 unclear", report, ok, err)
	}
	if launches := d.recorded(t, "launches"); !strings.Contains(launches, "Skill: milestone-report") || strings.Index(launches, "Skill: milestone-report") > strings.Index(launches, "Skill: develop-gh") {
		t.Errorf("the report's drafter did not run before the first issue:\n%s", launches)
	}
	if owner := d.claimedBy(t); owner != "" {
		t.Errorf("the completed run left the worktree claimed by %s", owner)
	}
	return it
}

// J3b end to end, with auto-merge off: deliver-milestone picks the
// milestone's one eligible issue, never its release issue, and delivers it
// with a child develop-issue run that runs in the milestone run's driver,
// under its worktree claim, to a pull request at readiness; with nothing
// eligible left, the run completes and releases the worktree, and nothing
// was merged.
func TestDeliverMilestone(t *testing.T) {
	t.Parallel()
	d := newMilestoneDelivery(t)
	r := d.result(t, "run", "deliver-milestone", "milestone=6", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	if it := d.deliveredItem(t, r, milestone.StateReady); it.Merge != nil {
		t.Errorf("ledger item = %+v, want it not merged", it)
	}
	// With auto-merge off, nothing is merged. (The child's own writes are
	// P6's, as in TestDevelopIssue.)
	for _, c := range d.gh.Calls(t) {
		if call := strings.Join(c.Args, " "); strings.Contains(call, "/merge") {
			t.Errorf("a merge was requested with auto-merge off: %s", call)
		}
	}
}

// J3b.4 end to end, with auto-merge on: the delivered pull request is merged
// once, through the REST API at the head the child's readiness approved,
// inside milestone.merge; the milestone run's own writes are made in its
// built-ins alone (P6), the child's inside milestone.deliver, which runs it.
func TestDeliverMilestoneAutoMerge(t *testing.T) {
	t.Parallel()
	d := newMilestoneDelivery(t)
	// The pull request GitHub shows: at the head pushed to its branch, and
	// merged once a merge was requested.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	merged := filepath.Join(d.stub, "merged")
	view := "pr view 12 --repo o/r --json number,url,state,headRefOid,baseRefName,isCrossRepository,mergeCommit"
	pr := `case "$*" in
` + quote(view) + `)
  state=OPEN; [ -e ` + quote(merged) + ` ] && state=MERGED
  printf '{"number":12,"url":"https://github.com/o/r/pull/12","state":"%s","headRefOid":"%s","baseRefName":"main","isCrossRepository":false}' "$state" "$(` + quote(realGit) + ` --git-dir=` + quote(d.remote) + ` rev-parse refs/heads/` + deliver.IssueBranch(7, "Add a thing") + `)"
  exit 0 ;;
"api --include -X PUT repos/o/r/pulls/12/merge "*) : > ` + quote(merged) + ` ;;
esac
`
	gh := strings.Replace(fmt.Sprintf(recorder, "gh", quote(filepath.Join(d.stub, "calls")), quote(d.gh.Path)), "exec ", pr+"exec ", 1)
	write(t, filepath.Join(filepath.Dir(d.stub), "bin", "gh"), gh, 0o755)
	d.gh.On(t, "api --include -X PUT repos/o/r/pulls/12/merge", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"merged": true}`})

	r := d.result(t, "run", "deliver-milestone", "milestone=6", "auto_merge=true", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	it := d.deliveredItem(t, r, milestone.StateMerged)
	if it.Merge == nil || it.Merge.By != "runner" || it.Merge.Head != it.Head {
		t.Errorf("merge = %+v, want by the runner at %s", it.Merge, it.Head)
	}
	head := strings.TrimSpace(gittest.Git(t, d.remote, "rev-parse", "refs/heads/"+deliver.IssueBranch(7, "Add a thing")))
	writes, _ := d.writes(t, r)
	var merges []string
	for _, w := range writes {
		step, _, _ := strings.Cut(w, ": ")
		switch step {
		case milestone.MergeName:
			merges = append(merges, w)
		case milestone.DeliverName: // the child's, checked in TestDevelopIssue
		default:
			t.Errorf("a write outside milestone.merge, and outside the child's delivery: %s", w)
		}
	}
	if want := []string{milestone.MergeName + ": gh api --include -X PUT repos/o/r/pulls/12/merge -f sha=" + head + " -f merge_method=merge"}; !slices.Equal(merges, want) {
		t.Errorf("milestone.merge's writes = %q, want %q", merges, want)
	}
	if !slices.ContainsFunc(writes, func(w string) bool { return strings.HasPrefix(w, milestone.DeliverName+": gh pr create") }) {
		t.Errorf("no pull request was opened inside milestone.deliver; writes:\n%s", strings.Join(writes, "\n"))
	}
}

// #217 end to end: an issue whose earlier pull request was closed without
// being merged, its branch deleted, is delivered again by a new milestone run,
// as merge.go's next action for such an issue says, without the operator
// reopening it: its child opens a new pull request. gh answers as GitHub does,
// which keeps the closed pull request's head branch name: it lists the closed
// one, #5, for the issue's branch whenever closed ones are asked for.
func TestDeliverMilestoneAfterClosedPR(t *testing.T) {
	t.Parallel()
	d := newMilestoneDelivery(t)
	list := "pr list --repo o/r --head " + deliver.IssueBranch(7, "Add a thing") + " --state "
	closed := `[{"number":5,"url":"https://github.com/o/r/pull/5","state":"CLOSED","baseRefName":"main","isCrossRepository":false,"body":""}]`
	pr := `case "$*" in
` + quote(list+"all") + `*|` + quote(list+"closed") + `*) printf '%s' ` + quote(closed) + `; exit 0 ;;
esac
`
	gh := strings.Replace(fmt.Sprintf(recorder, "gh", quote(filepath.Join(d.stub, "calls")), quote(d.gh.Path)), "exec ", pr+"exec ", 1)
	write(t, filepath.Join(filepath.Dir(d.stub), "bin", "gh"), gh, 0o755)

	r := d.result(t, "run", "deliver-milestone", "milestone=6", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	d.deliveredItem(t, r, milestone.StateReady)
}

// waitReasons are the ledger's waiting issues, as "#<n>: <reason>".
func waitReasons(led milestone.Ledger) []string {
	var out []string
	for _, w := range led.Waiting {
		out = append(out, "#"+strconv.Itoa(w.Issue)+": "+w.Reason)
	}
	return out
}
