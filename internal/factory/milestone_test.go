package factory_test

import (
	"bytes"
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
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
)

// rcStage6 is the release-candidate branch of milestone 6, "Stage 6", which
// every milestone run here delivers to (J3b.9).
const rcStage6 = "RC/stage-6"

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
	// No pull request from an earlier run is open, or merged into the
	// milestone's release-candidate branch.
	d.gh.On(t, "api --include --paginate repos/o/r/pulls?state=open&per_page=100", ok(`[]`))
	d.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed", ok(`[]`))
	// The report's read-only drafter (J3b.5).
	write(t, filepath.Join(d.stub, "drafter.json"), `{"issues": [{"issue": 7, "result": "ready", "why": "It names the file and the text."}, {"issue": 8, "result": "unclear", "why": "No acceptance criteria."}]}`, 0o644)
	// The round's designer (J3b.8, #288): #7, reported ready, is in the round,
	// and needs no contract change.
	d.phase(t, "milestone-contracts", roundLists(`{"no_change": [7], "by_hand": [], "explanation": []}`)+handoffDone("#7 needs no contract change.", "[]"))
	return d
}

// roundLists is the round's designer writing its lists, the JSON document
// lists, where the round's input says.
func roundLists(lists string) string {
	return `printf '%s' ` + quote(lists) + ` > "$run/` + milestone.RoundLists + `"
`
}

// acceptRound starts deliver-milestone on milestone 6 with params, and
// answers the round's designer, which changes no contract document: the
// operator accepts its lists in the interactive step, and the run goes on
// with no contracts gate (J3b.8). It returns the run once no driver runs it.
func (d delivery) acceptRound(t *testing.T, params ...string) result {
	t.Helper()
	r := d.result(t, append([]string{"run", "deliver-milestone", "milestone=6"}, append(params, "--wait")...)...)
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "draft/designer", "is interactive", "--attach")
	d.attach(t, r)
	return d.result(t, "status", r.ID)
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
	// #288: the round, for #7 reported ready, then its delivery.
	if got := d.recorded(t, "phases"); got != "interactive milestone-contracts\nimplement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q, want the round, then one delivery", got)
	}
	if round, ok, err := milestone.ReadRound(r.Dir); err != nil || !ok || !round.Done() || len(round.Issues) != 1 || round.Issues[0].Issue != 7 || !slices.Equal(round.NoChange, []int{7}) ||
		!round.Approved || !round.Unchanged || round.Manifest != "" || len(round.Docs) != 0 || round.PR != nil {
		t.Errorf("round = %+v (%v, %v), want #7 alone, needing no change, and approved on its lists, with no manifest and no pull request", round, ok, err)
	}
	// J3b.8: a round with no change opens no contracts gate.
	if _, err := os.Stat(filepath.Join(r.Dir, contract.RunApproval)); err == nil {
		t.Errorf("the round's contracts gate approved it, with no contract change")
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
//
// #217: the issue's earlier pull request was closed without being merged,
// its branch deleted, and the run delivers it again, as merge.go's next
// action for such an issue says, without the operator reopening it: its child
// opens a new pull request. gh answers as GitHub does, which keeps the closed
// pull request's head branch name: it lists the closed one, #5, for the
// issue's branch whenever closed ones are asked for. A delivery with no
// earlier pull request is TestDeliverMilestoneAutoMerge's.
func TestDeliverMilestone(t *testing.T) {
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

	r := d.acceptRound(t)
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
	view := "pr view 12 --repo o/r --json number,url,state,headRefOid,headRefName,baseRefName,isCrossRepository,mergeCommit"
	pr := `case "$*" in
` + quote(view) + `)
  state=OPEN; [ -e ` + quote(merged) + ` ] && state=MERGED
  printf '{"number":12,"url":"https://github.com/o/r/pull/12","state":"%s","headRefOid":"%s","baseRefName":"` + rcStage6 + `","isCrossRepository":false}' "$state" "$(` + quote(realGit) + ` --git-dir=` + quote(d.remote) + ` rev-parse refs/heads/` + deliver.IssueBranch(7, "Add a thing") + `)"
  exit 0 ;;
"api --include -X PUT repos/o/r/pulls/12/merge "*) : > ` + quote(merged) + ` ;;
esac
`
	gh := strings.Replace(fmt.Sprintf(recorder, "gh", quote(filepath.Join(d.stub, "calls")), quote(d.gh.Path)), "exec ", pr+"exec ", 1)
	write(t, filepath.Join(filepath.Dir(d.stub), "bin", "gh"), gh, 0o755)
	d.gh.On(t, "api --include -X PUT repos/o/r/pulls/12/merge", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"merged": true}`})

	r := d.acceptRound(t, "auto_merge=true")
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
		case milestone.RoundName: // the worktree put at origin/main for the round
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

// The round's documents: the journeys and the ADR as the designer drafts
// them, the ADR with a part the work fills in later.
const (
	roundJourneysDoc = "# Journeys\n\n## J1\n\n- J1.1: a.txt says fixed, for #7 and #9\n"
	roundADRDoc      = "# ADR-001: Say fixed\n\n## Results\n\n<!-- prodcaptain:later results -->\nTo be filled in by #7: what a.txt says.\n<!-- prodcaptain:end results -->\n"
)

// roundExplained are the lists of newRoundDelivery's designer: two issues on
// one journey step, each explained (#321).
const roundExplained = `{"no_change": [], "by_hand": [], "explanation": [
  {"issue": 7, "journey": "J1", "step": "J1.1 - a.txt says it", "change": "changed", "today": "a.txt says broken.", "today_source": "verified", "after": "a.txt says fixed.", "why": "#7 asks for it."},
  {"issue": 9, "journey": "J1", "step": "J1.1 - a.txt says it", "change": "changed", "today": "Nothing uses it.", "today_source": "contract", "after": "Using it reads a.txt fixed.", "why": "#9 was unclear: this settles it."}]}`

// J3b.8 end to end: a milestone in which two issues need contract changes,
// #7 an edit of J1 and #9, unclear, settled by the same journey, opens one
// round before the first issue starts. The round's designer, interactive,
// reads both issues with what the report said of them; the contracts gate
// shows the exact text of every document it changed, the ADR's part to be
// filled in later included; once approved, one pull request with all of them
// is merged to the release-candidate branch, with auto-merge off, before #7's child starts from it.
// #9, blocked by #7, which stays open, is never delivered, and the run's
// result says that its contract change is merged though it wasn't
// delivered. The release issue is in no round.
func TestDeliverMilestoneRound(t *testing.T) {
	t.Parallel()
	d := newRoundDelivery(t)
	// One gate, after the designer.
	r, park := d.toGate(t)
	var in struct {
		Issues []struct {
			Number int    `json:"number"`
			Body   string `json:"body"`
			Result string `json:"result"`
		} `json:"issues"`
	}
	if data, err := os.ReadFile(filepath.Join(d.stub, "round-input.json")); err != nil || json.Unmarshal(data, &in) != nil ||
		len(in.Issues) != 2 || in.Issues[0].Number != 7 || in.Issues[0].Result != "contract_approval" || in.Issues[0].Body != "Make a.txt say fixed." ||
		in.Issues[1].Number != 9 || in.Issues[1].Result != "unclear" {
		t.Errorf("the designer read %s (%v); want #7 and #9, each with its body and the report's result, and not the release issue", data, err)
	}

	// The gate shows the exact text of each document the round changed.
	var docs []string
	for _, doc := range park.Docs {
		if doc.Changed {
			docs = append(docs, doc.Path)
		}
	}
	if !slices.Equal(docs, []string{"docs/journeys.md", roundADR}) {
		t.Errorf("the gate shows %v changed; want the journeys and the new ADR", docs)
	}
	// #321: the run kept the designer's explanation with the manifest the
	// gate approves, each issue with its title and link.
	var explained []string
	for _, e := range contract.ReadExplanation(r.Dir, park.ManifestSHA256) {
		explained = append(explained, fmt.Sprintf("#%d %s %s %s: %s -> %s", e.Issue, e.Title, e.URL, e.Step, e.Today, e.After))
	}
	if want := []string{
		"#7 Add a thing https://github.com/o/r/issues/7 J1.1 - a.txt says it: a.txt says broken. -> a.txt says fixed.",
		"#9 Use the thing https://github.com/o/r/issues/9 J1.1 - a.txt says it: Nothing uses it. -> Using it reads a.txt fixed.",
	}; !slices.Equal(explained, want) {
		t.Errorf("the gate's explanation = %q, want %q", explained, want)
	}
	for _, line := range []string{"+- J1.1: a.txt says fixed, for #7 and #9", "+<!-- prodcaptain:later results -->", "+To be filled in by #7: what a.txt says."} {
		if !strings.Contains(park.Diff, line+"\n") {
			t.Errorf("the gate's diff lacks %q:\n%s", line, park.Diff)
		}
	}
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, runs.Completed, "", "", "")

	// The approved text is on the release-candidate branch, from one pull request merged before #7's
	// child started; the child then delivered #7.
	for path, text := range map[string]string{"docs/journeys.md": roundJourneysDoc, roundADR: roundADRDoc} {
		if got := gittest.Git(t, d.remote, "show", rcStage6+":"+path); got != text {
			t.Errorf("%s's %s = %q, want the approved %q", rcStage6, path, got, text)
		}
	}
	d.mainUntouched(t)
	round, ok2, err := milestone.ReadRound(r.Dir)
	if err != nil || !ok2 || !round.Merged() || round.PR == nil || round.PR.Number != 30 || len(round.Issues) != 2 ||
		len(round.Docs) != 2 || !slices.Equal(round.Docs[1].Later, []string{"results"}) {
		t.Errorf("round = %+v (%v, %v); want #7 and #9, merged in pull request #30, with the ADR's part to be filled in later", round, ok2, err)
	}
	writes, _ := d.writes(t, r)
	mergedAt, childAt := -1, -1
	for i, w := range writes {
		step, command, _ := strings.Cut(w, ": ")
		switch {
		case step == milestone.RoundMergeName && strings.Contains(command, "repos/o/r/pulls/30/merge"):
			mergedAt = i
		case step == milestone.DeliverName && strings.HasPrefix(command, "gh pr create") && childAt < 0:
			childAt = i
		case step == milestone.DeliverName, step == milestone.RoundName, step == milestone.RoundMergeName, strings.HasPrefix(step, "deliver."):
		default:
			t.Errorf("a write outside the round's decision, delivery and merge, and the child's: %s", w)
		}
	}
	if mergedAt < 0 || childAt < 0 || mergedAt > childAt {
		t.Errorf("writes:\n%s\nwant the round's pull request merged before #7's child opened its own", strings.Join(writes, "\n"))
	}
	led, err := milestone.ReadLedger(r.Dir)
	if err != nil || len(led.Items) != 1 || led.Items[0].Issue != 7 || led.Items[0].State != milestone.StateReady {
		t.Errorf("ledger = %+v, %v; want #7 alone, ready", led.Items, err)
	}
	if got := d.recorded(t, "phases"); got != "interactive milestone-contracts\nimplement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q, want the round, then one delivery", got)
	}
	// The result names #9: its contract change is merged, and it wasn't
	// delivered.
	status := d.prodcaptain(t, "status", r.ID)
	for _, line := range []string{"round: approved and merged, before the first issue", "round pull request: #30", "#9, which was not delivered"} {
		if !strings.Contains(status, line) {
			t.Errorf("status lacks %q:\n%s", line, status)
		}
	}
}

// roundADR is the ADR the round's designer writes.
const roundADR = "docs/adr/ADR-001-fixed.md"

// newRoundDelivery is the milestone of TestDeliverMilestoneRound: #7, which
// changes J1, #9, unclear and blocked by #7, and the release issue #8. The
// report sends #7 and #9 to the round, whose designer writes J1 and the ADR,
// its results to be filled in by #7. gh answers as GitHub does: the round's
// pull request is #30, #7's #12 and #9's #13; each is open at its branch's
// head, and merged into main once its merge is asked for, which closes #7
// when #12 is merged. The round's pull request is opened only once
// $stub/round-pr-go exists, which the delivery has; while it waits, it
// writes $stub/round-pr-waiting.
func newRoundDelivery(t *testing.T) delivery {
	t.Helper()
	d := newDelivery(t)
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}, {"role": "adr_dir", "path": "docs/adr/"}], "plans_dir": "docs/plans"},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]}`, 0o600)
	// main passes the check, so the round's pull request can be committed;
	// the child's implementation then changes a.txt again.
	write(t, filepath.Join(d.worktree, "a.txt"), "fixed, before the milestone\n", 0o644)
	write(t, filepath.Join(d.worktree, "docs", "journeys.md"), "# Journeys\n\n## J1\n\n- J1.1: a.txt says broken\n", 0o644)
	d.git(t, "add", "a.txt", "docs/journeys.md")
	d.git(t, "commit", "-q", "-m", "journeys")
	d.git(t, "push", "-q", "origin", "main")

	ok := func(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }
	d.gh.On(t, "api --include repos/o/r/milestones/6", ok(`{"number": 6, "title": "Stage 6", "html_url": "https://github.com/o/r/milestone/6", "state": "open"}`))
	// The milestone's open issues: #7 leaves them once its merge closed it.
	seven := `{"number": 7, "title": "Add a thing", "body": "Make a.txt say fixed.", "html_url": "https://github.com/o/r/issues/7", "state": "open", "labels": []},`
	others := `{"number": 8, "title": "Verify release readiness", "body": "", "html_url": "https://github.com/o/r/issues/8", "state": "open", "labels": [{"name": "release"}]},
	  {"number": 9, "title": "Use the thing", "body": "Use it.\n\n## Dependencies\n\n- Blocked by #7\n", "html_url": "https://github.com/o/r/issues/9", "state": "open", "labels": []}`
	d.gh.On(t, "api --include --paginate repos/o/r/pulls?state=open&per_page=100", ok(`[]`))
	d.gh.On(t, "api --include --paginate repos/o/r/pulls?state=closed", ok(`[]`))
	d.gh.On(t, "api --include -X PUT repos/o/r/pulls/", ok(`{"merged": true}`))
	// #9's child, as #7's in newDelivery.
	d.gh.On(t, "issue view 9 --repo o/r --json", ghtest.Reply{Stdout: `{"number":9,"title":"Use the thing","body":"Use it.\n\n## Dependencies\n\n- Blocked by #7\n","url":"https://github.com/o/r/issues/9","labels":[]}`})
	d.gh.On(t, "api --include --paginate repos/o/r/issues/13/comments", ok("[]"))
	d.gh.On(t, "api --include --method POST repos/o/r/issues/13/comments",
		ghtest.Reply{Header: ghtest.Head("201 Created"), Stdout: `{"id":102,"html_url":"https://github.com/o/r/pull/13#issuecomment-102"}`})
	// One line: the stub prints it inside one line of stream JSON.
	write(t, filepath.Join(d.stub, "drafter.json"), `{"issues": [`+
		`{"issue": 7, "result": "contract_approval", "why": "It changes J1.1 in docs/journeys.md."}, `+
		`{"issue": 8, "result": "unclear", "why": "No acceptance criteria."}, `+
		`{"issue": 9, "result": "unclear", "why": "It does not say what using it means."}]}`, 0o644)
	// The round's designer keeps its input, and writes J1 and the ADR.
	d.phase(t, "milestone-contracts", `cp "$run/milestone-round.json" "$stub/round-input.json"
printf '%s' `+quote(roundJourneysDoc)+` > docs/journeys.md
mkdir -p docs/adr
printf '%s' `+quote(roundADRDoc)+` > docs/adr/ADR-001-fixed.md
`+roundLists(roundExplained)+handoffDone("J1: a.txt says fixed, for #7 and #9; ADR-001, its results to be filled in by #7.", "[]"))

	// The fix round of #9's child reads the description of its pull request
	// as GitHub has it (#326); newDelivery answers for #7's.
	d.gh.On(t, "pr view 13 --repo o/r --json body,state", ghtest.Reply{Stdout: `{"body":"Their change.","state":"OPEN"}`})
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	remote := quote(realGit) + " --git-dir=" + quote(d.remote)
	b7, b9 := deliver.IssueBranch(7, "Add a thing"), deliver.IssueBranch(9, "Use the thing")
	view := func(n string) string {
		return quote("pr view " + n + " --repo o/r --json number,url,state,headRefOid,headRefName,baseRefName,isCrossRepository,mergeCommit")
	}
	pr := `stubdir=` + quote(d.stub) + `
round() { ` + remote + ` for-each-ref --format='%(objectname)' 'refs/heads/docs/milestone-*'; }
branch() { ` + remote + ` rev-parse "refs/heads/$1"; }
# view <number> <head>: the pull request, merged once its merge was asked for.
view() {
  state=OPEN; commit=null
  if [ -e "$stubdir/merged-$1" ]; then state=MERGED; commit='{"oid":"'"$2"'"}'; fi
  printf '{"number":%s,"url":"https://github.com/o/r/pull/%s","state":"%s","headRefOid":"%s","baseRefName":"` + rcStage6 + `","isCrossRepository":false,"mergeCommit":%s}' "$1" "$1" "$state" "$2" "$commit"
  exit 0
}
# merged <number> <head>: the milestone's release-candidate branch moves to
# the head, as the merge leaves it; main doesn't (J3b.9).
merged() { ` + remote + ` update-ref refs/heads/` + rcStage6 + ` "$2" && : > "$stubdir/merged-$1"; }
case "$*" in
"pr create --repo o/r --base ` + rcStage6 + ` --head docs/milestone-"*)
  while [ ! -e "$stubdir/round-pr-go" ]; do : > "$stubdir/round-pr-waiting"; sleep 0.1; done
  cat >/dev/null; echo https://github.com/o/r/pull/30; exit 0 ;;
"pr create --repo o/r --base ` + rcStage6 + ` --head "` + quote(b7) + `*) cat >/dev/null; echo https://github.com/o/r/pull/12; exit 0 ;;
"pr create --repo o/r --base ` + rcStage6 + ` --head "` + quote(b9) + `*) cat >/dev/null; echo https://github.com/o/r/pull/13; exit 0 ;;
` + view("30") + `) view 30 "$(round)" ;;
` + view("12") + `) view 12 "$(branch ` + quote(b7) + `)" ;;
` + view("13") + `) view 13 "$(branch ` + quote(b9) + `)" ;;
"api --include -X PUT repos/o/r/pulls/30/merge "*) merged 30 "$(round)" ;;
"api --include -X PUT repos/o/r/pulls/12/merge "*) merged 12 "$(branch ` + quote(b7) + `)" ;;
"api --include -X PUT repos/o/r/pulls/13/merge "*) merged 13 "$(branch ` + quote(b9) + `)" ;;
"api --include --paginate repos/o/r/issues?milestone=6&state=open&per_page=100")
  first=` + quote(seven) + `; if [ -e "$stubdir/merged-12" ]; then first=; fi
  printf 'HTTP/2.0 200 OK\n\r\n[%s%s]' "$first" ` + quote(others) + `; exit 0 ;;
"api --include repos/o/r/issues/7"|"api --include repos/o/r/issues/7 "*)
  state=open; if [ -e "$stubdir/merged-12" ]; then state=closed; fi
  printf 'HTTP/2.0 200 OK\n\r\n{"number":7,"state":"%s"}' "$state"; exit 0 ;;
esac
`
	gh := strings.Replace(fmt.Sprintf(recorder, "gh", quote(filepath.Join(d.stub, "calls")), quote(d.gh.Path)), "exec ", pr+"exec ", 1)
	write(t, filepath.Join(filepath.Dir(d.stub), "bin", "gh"), gh, 0o755)
	write(t, filepath.Join(d.stub, "round-pr-go"), "", 0o644)
	return d
}

// toGate starts deliver-milestone on milestone 6 with params, runs the
// round's interactive designer, and returns the run parked at the round's
// one contracts gate, with the gate's park.
func (d delivery) toGate(t *testing.T, params ...string) (result, contract.GatePark) {
	t.Helper()
	r := d.result(t, append([]string{"run", "deliver-milestone", "milestone=6"}, append(params, "--wait")...)...)
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	// Before any issue: the round's interactive step.
	want(t, r, string(model.ParkTerminal), "draft/designer", "is interactive", "--attach")
	if launches := d.recorded(t, "launches"); strings.Contains(launches, "Skill: develop-gh") {
		t.Fatalf("an issue started before the round:\n%s", launches)
	}
	r = d.attach(t, r)
	return r, gatePark(t, r)
}

// gatePark is the park of r, parked at the round's contracts gate.
func gatePark(t *testing.T, r result) contract.GatePark {
	t.Helper()
	want(t, r, string(model.ParkApproval), "draft/gate", "", "prodcaptain approve")
	data, _ := json.Marshal(r.Park.Data)
	var park contract.GatePark
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	return park
}

// roundADRFilled is the round's ADR once #7 filled in its results.
var roundADRFilled = strings.Replace(roundADRDoc, "To be filled in by #7: what a.txt says.", "a.txt says fixed twice.", 1)

// fillsTheADR is the implementation of each issue of newRoundDelivery's
// milestone: it fills in the ADR's results while they are still to be filled
// in, which only #7's does, and adds a line to delivered.txt.
const fillsTheADR = `f=` + roundADR + `
if grep -q 'To be filled in by #7' "$f"; then
  sed 's/To be filled in by #7: what a.txt says\./a.txt says fixed twice./' "$f" > "$f.new" && mv "$f.new" "$f"
fi
echo delivered >> delivered.txt
` + implementBroken

// J3b.4 and J3b.8 end to end, with auto-merge on: #7's pull request only
// fills in the part of the ADR the round marked to be filled in later, and
// is merged on the round's approval, with no gate of its own; the filled-in
// ADR is then approved at its new revision. #9, which #7 blocked, becomes
// eligible once #7 is closed, and is delivered and merged in the same run.
//
// #290: an earlier run set #7 aside before its first commit, which left its
// branch at main as it was then; the round's merge moves main on. #7's child
// moves that empty branch to main's new head, and its run's events say so,
// instead of refusing it and leaving #9 waiting.
func TestDeliverMilestoneFillsRound(t *testing.T) {
	t.Parallel()
	d := newRoundDelivery(t)
	b7 := deliver.IssueBranch(7, "Add a thing")
	d.git(t, "branch", "--no-track", b7, "main")
	left := strings.TrimSpace(d.git(t, "rev-parse", b7))
	d.phase(t, "implement", fillsTheADR+handoffDone("Made a.txt say it.", "[]"))
	r, park := d.toGate(t, "auto_merge=true")
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	r = d.result(t, "status", r.ID)
	d.filledAndDelivered(t, r)
	led, err := milestone.ReadLedger(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	events, err := os.ReadFile(filepath.Join(d.result(t, "status", led.Items[0].Child).Dir, audit.EventsFile))
	if err != nil || !strings.Contains(string(events), "moved the branch "+b7+" from "+left+" to origin/"+rcStage6+"'s head ") {
		t.Errorf("#7's events (%v) don't say its branch was moved from %s:\n%s", err, left, events)
	}

	// #7's pull request was merged before #9's child opened its own.
	writes, _ := d.writes(t, r)
	merged7, opened9 := -1, -1
	for i, w := range writes {
		switch {
		case w == milestone.MergeName+": gh api --include -X PUT repos/o/r/pulls/12/merge -f sha="+branchHead(t, d, 7, "Add a thing")+" -f merge_method=merge":
			merged7 = i
		case strings.HasPrefix(w, milestone.DeliverName+": gh pr create") && strings.Contains(w, deliver.IssueBranch(9, "Use the thing")):
			opened9 = i
		}
	}
	if merged7 < 0 || opened9 < 0 || merged7 > opened9 {
		t.Errorf("writes:\n%s\nwant #7's pull request merged at its head before #9's child opened its own", strings.Join(writes, "\n"))
	}
}

// J3b.2 and J5.10 end to end (#319), with auto-merge on: #7 is delivered and
// merged. #9's child leaves a.txt changed and left.txt untracked, with the
// worktree's index locked, and stops blocked: the run sets #9 aside, and,
// unable to clean the worktree, fails with Recover the worktree as its next
// action. Once the lock is gone, `prodcaptain recover` saves the changes in
// #9's child's folder, as milestone.LeftBy names it, never in the milestone
// run's, cleans the checkout and resumes the milestone run, with its ID,
// which completes with #7 still merged in its ledger.
func TestDeliverMilestoneRecoversTheWorktree(t *testing.T) {
	t.Parallel()
	d := newRoundDelivery(t)
	d.gh.On(t, "api --include rate_limit", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"resources": {}}`})
	lock := filepath.Join(d.worktree, ".git", "index.lock")
	d.phase(t, "implement", `if grep -q 'To be filled in by #7' `+roundADR+`; then
`+fillsTheADR+handoffDone("Made a.txt say it.", "[]")+`else
echo changed >> a.txt
echo left > left.txt
: > `+quote(lock)+`
printf '%s' '{"status":"blocked","reason":"no way on","summary":"Stopped.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],"guide_disposition":null,"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null}' > "$handoff"
fi
`)
	r, park := d.toGate(t, "auto_merge=true")
	d.prodcaptain(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, runs.Failed, "", "the worktree can't be cleaned", "`"+runs.RecoverCommand(r.ID)+"`")
	led, err := milestone.ReadLedger(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Items) != 2 || led.Items[0].State != milestone.StateMerged || led.Items[1].Issue != 9 || led.Items[1].State != milestone.StateSetAside || led.Items[1].Left {
		t.Fatalf("ledger items = %+v; want #7 merged and #9 set aside, the worktree not left", led.Items)
	}
	child := d.result(t, "status", led.Items[1].Child)
	if got := milestone.LeftBy(r.Dir); got != child.ID {
		t.Fatalf("LeftBy = %q; want %s, #9's child", got, child.ID)
	}

	// The cause gone, Recover the worktree.
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	out := d.prodcaptain(t, "recover", r.ID, "--wait", "--json")
	var doc struct {
		Result struct {
			runs.Info
			Saved []runs.Saved `json:"saved"`
		}
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("recover: %v\n%s", err, out)
	}
	rec := doc.Result
	if rec.ID != r.ID {
		t.Fatalf("recover resumed run %q; want %s, with its ID", rec.ID, r.ID)
	}
	if len(rec.Saved) != 1 || rec.Saved[0].Run != child.ID || rec.Saved[0].Dir != filepath.Join(child.Dir, runs.RecoveredDir, "1") ||
		!slices.Contains(rec.Saved[0].Unstaged, "a.txt") || !slices.Contains(rec.Saved[0].Untracked, "left.txt") {
		t.Fatalf("saved %+v; want a.txt and left.txt saved once, in %s's folder", rec.Saved, child.ID)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, runs.RecoveredDir)); !os.IsNotExist(err) {
		t.Errorf("the milestone run's folder holds a save (%v); want the child's only", err)
	}

	r = d.result(t, "status", r.ID)
	want(t, r, runs.Completed, "", "", "")
	if led, err = milestone.ReadLedger(r.Dir); err != nil {
		t.Fatal(err)
	}
	if len(led.Items) != 2 || led.Items[0].Issue != 7 || led.Items[0].State != milestone.StateMerged || led.Items[1].State != milestone.StateSetAside || !led.Items[1].Left {
		t.Errorf("ledger items = %+v; want #7 still merged, and #9 set aside, the worktree left", led.Items)
	}
	for _, l := range strings.Split(d.git(t, "status", "--porcelain", "--untracked-files=all"), "\n") {
		if strings.HasSuffix(l, " a.txt") || strings.HasSuffix(l, " left.txt") {
			t.Errorf("the checkout still holds %q; want it clean of the saved changes", l)
		}
	}
}

// J3b.8 across a stop: the run is stopped after the round's gate approved
// it, while its pull request is being opened, and resumed by a new driver.
// The resume never asks the round's question again, neither the designer nor
// the gate, and #7's pull request, which only fills in what the round
// approved for later, is still merged on that approval.
func TestDeliverMilestoneFillsRoundResumed(t *testing.T) {
	t.Parallel()
	d := newRoundDelivery(t)
	d.phase(t, "implement", fillsTheADR+handoffDone("Made a.txt say it.", "[]"))
	if err := os.Remove(filepath.Join(d.stub, "round-pr-go")); err != nil {
		t.Fatal(err)
	}
	r, park := d.toGate(t, "auto_merge=true")
	d.prodcaptain(t, "approve", r.ID, "--sha256", park.ManifestSHA256)
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(d.stub, "round-pr-waiting")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			want(t, d.result(t, "status", r.ID), runs.Running, "round-pr/pr", "", "")
			t.Fatal("the round's pull request was not being opened within 60 s")
		}
	}
	want(t, d.result(t, "stop", r.ID), runs.Stopped, "round-pr/pr", "", "")
	events := filepath.Join(r.Dir, audit.EventsFile)
	info, err := os.Stat(events)
	if err != nil {
		t.Fatal(err)
	}
	stoppedAt := info.Size()

	write(t, filepath.Join(d.stub, "round-pr-go"), "", 0o644)
	r = d.result(t, "resume", r.ID, "--wait")
	d.filledAndDelivered(t, r)

	// After the stop: no step of the round's question started again.
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	after := data[stoppedAt:]
	if stoppedAt > 0 && data[stoppedAt-1] != '\n' {
		_, after, _ = bytes.Cut(after, []byte("\n")) // from the next whole event
	}
	for _, line := range strings.Split(strings.TrimSpace(string(after)), "\n") {
		rec, err := audit.ParseRecord([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if path := strings.Join(rec.Path, "/"); rec.Type == audit.EventStepStart && (path == "round" || strings.HasPrefix(path, "draft/") || path == "draft") {
			t.Errorf("the resumed run started %s again", path)
		}
	}
}

// mainUntouched checks that origin's main is still at the commit the project
// started from, which the worktree's own main keeps: only a promotion moves
// it (J3b.9).
func (d delivery) mainUntouched(t *testing.T) {
	t.Helper()
	start := strings.TrimSpace(d.git(t, "rev-parse", "refs/heads/main"))
	if at := strings.TrimSpace(gittest.Git(t, d.remote, "rev-parse", "refs/heads/main")); at != start {
		t.Errorf("origin's main moved from %s to %s; want it left for the promotion", start, at)
	}
}

// filledAndDelivered checks that the run r of newRoundDelivery's milestone,
// with auto-merge on and its round approved once, completed having delivered
// and merged #7 and #9: #7's pull request on the round's approval, having
// filled in the ADR's results, which are then on main and approved at that
// revision; #9 by a child run within r, once #7 was merged.
func (d delivery) filledAndDelivered(t *testing.T, r result) {
	t.Helper()
	want(t, r, runs.Completed, "", "", "")
	led, err := milestone.ReadLedger(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Items) != 2 {
		t.Fatalf("ledger items = %+v, want #7 and #9", led.Items)
	}
	for i, tc := range []struct {
		issue int
		title string
		pr    int
		fills []string
	}{{7, "Add a thing", 12, []string{roundADR}}, {9, "Use the thing", 13, nil}} {
		it := led.Items[i]
		head := branchHead(t, d, tc.issue, tc.title)
		if it.Issue != tc.issue || it.State != milestone.StateMerged || it.PR == nil || it.PR.Number != tc.pr || it.Head != head ||
			it.Merge == nil || it.Merge.By != "runner" || it.Merge.Head != head || !slices.Equal(it.Filled, tc.fills) {
			t.Errorf("ledger item = %+v (merge %+v), want #%d merged by the runner with pull request #%d at %s, having filled in %v", it, it.Merge, tc.issue, tc.pr, head, tc.fills)
		}
		child := d.result(t, "status", it.Child)
		if child.Status != runs.Completed || child.Within != r.ID || child.Workflow != "develop-issue" || child.Params["issue"] != strconv.Itoa(tc.issue) {
			t.Errorf("child run = %s %s of %s with %v, within %q; want develop-issue issue=%d completed within %s", child.ID, child.Status, child.Workflow, child.Params, child.Within, tc.issue, r.ID)
		}
	}
	// One round question, before both deliveries.
	if got := d.recorded(t, "phases"); got != "interactive milestone-contracts\nimplement\nrepair\nremediate\nimplement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q, want the round, then #7's and #9's deliveries", got)
	}
	d.mainUntouched(t)
	// The branch has #7's filled-in results, and #9 was delivered on top of them.
	if got := gittest.Git(t, d.remote, "show", rcStage6+":"+roundADR); got != roundADRFilled {
		t.Errorf("%s's %s = %q, want the filled-in %q", rcStage6, roundADR, got, roundADRFilled)
	}
	if got := gittest.Git(t, d.remote, "show", rcStage6+":delivered.txt"); got != "delivered\ndelivered\n" {
		t.Errorf("%s's delivered.txt = %q, want #7's line and #9's", rcStage6, got)
	}
	schemas, err := handoff.Content(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := contract.ReadApproved(context.Background(), gitx.Repo{Dir: d.worktree}, schemas, contract.ApprovalsDir(d.envValue("PRODCAPTAIN_HOME"), "demo"))
	if err != nil || approved.Record(roundADR, contract.SHA256([]byte(roundADRFilled))) == "" {
		t.Errorf("approvals = %v, %v; want %s approved at its filled-in revision", approved, err, roundADR)
	}
	if owner := d.claimedBy(t); owner != "" {
		t.Errorf("the completed run left the worktree claimed by %s", owner)
	}
}

// The architecture of TestDeliverMilestoneDescribes: on main before the run,
// as the round approves it with a new member of the technology set, and as
// #7's delivery describes what it built.
const (
	describeArch      = "# Architecture\n\n## Technology set\n\n- Go: the core.\n\n## Components\n\n- a.txt says how things are.\n"
	describeArchRound = "# Architecture\n\n## Technology set\n\n- Go: the core.\n- Lima: the project runtime, for #7.\n\n## Components\n\n- a.txt says how things are.\n"
	describeArchLine  = "- a.txt says fixed, as #7 delivers.\n"
)

// J3b.8, J3b.4 and ADR-027 end to end, with auto-merge on (#288): #7, which
// the report calls ready, and #9, blocked by #7, are both in the round. Its
// designer adds Lima to the technology set for #7, lists #9 as needing no
// change and Lima's install by hand for #7, answered done; the contracts
// gate shows the exact text of the new member, and the round's pull request
// merges it. #7's delivery then adds a line that describes it to the
// architecture: its pull request is merged with no further approval, under
// ADR-027's rule, the architecture is approved at its new revision, and the
// run's result lists the edit. #9 is delivered in the same run.
func TestDeliverMilestoneDescribes(t *testing.T) {
	t.Parallel()
	d := newRoundDelivery(t)
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}, {"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}], "plans_dir": "docs/plans"},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]}`, 0o600)
	write(t, filepath.Join(d.worktree, "docs", "architecture.md"), describeArch, 0o644)
	d.git(t, "add", "docs/architecture.md")
	d.git(t, "commit", "-q", "-m", "architecture")
	d.git(t, "push", "-q", "origin", "main")
	write(t, filepath.Join(d.stub, "drafter.json"), `{"issues": [`+
		`{"issue": 7, "result": "ready", "why": "It names the file and the text."}, `+
		`{"issue": 8, "result": "unclear", "why": "No acceptance criteria."}, `+
		`{"issue": 9, "result": "ready", "why": "It uses the thing."}]}`, 0o644)
	d.phase(t, "milestone-contracts", `printf '%s' `+quote(describeArchRound)+` > docs/architecture.md
`+roundLists(`{"no_change": [9], "by_hand": [{"issue": 7, "kind": "install", "what": "Install Lima 1.0 on the Mac.", "answer": "done"}],
  "explanation": [{"issue": 7, "journey": "J1", "step": "", "change": "contract_only", "today": "Lima isn't in the technology set.", "today_source": "contract", "after": "Lima runs the project runtime.", "why": "#7 needs a VM for its checks."}]}`)+
		handoffDone("Lima joins the technology set for #7.", "[]"))
	// Each delivery describes what it built, once: #7's.
	d.phase(t, "implement", `f=docs/architecture.md
grep -q 'as #7 delivers' "$f" || printf '%s' `+quote(describeArchLine)+` >> "$f"
echo delivered >> delivered.txt
`+implementBroken+handoffDone("Made a.txt say it.", "[]"))

	r, park := d.toGate(t, "auto_merge=true")
	// The round asked about the new member, with its exact text.
	if !strings.Contains(park.Diff, "+- Lima: the project runtime, for #7.\n") {
		t.Errorf("the gate's diff lacks the new member of the technology set:\n%s", park.Diff)
	}
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, runs.Completed, "", "", "")

	round, ok, err := milestone.ReadRound(r.Dir)
	if err != nil || !ok || !round.Merged() || len(round.Issues) != 2 || round.Issues[0].Result != "ready" || !slices.Equal(round.NoChange, []int{9}) ||
		len(round.ByHand) != 1 || round.ByHand[0].Answer != milestone.ByHandDone {
		t.Errorf("round = %+v (%v, %v); want #7 and #9, both reported ready, #9 needing no change, Lima's install done, merged", round, ok, err)
	}
	led, err := milestone.ReadLedger(r.Dir)
	if err != nil || len(led.Items) != 2 {
		t.Fatalf("ledger = %+v, %v; want #7 and #9", led.Items, err)
	}
	for i, tc := range []struct {
		issue     int
		described []string
	}{{7, []string{"docs/architecture.md"}}, {9, nil}} {
		if it := led.Items[i]; it.Issue != tc.issue || it.State != milestone.StateMerged || it.Merge == nil || it.Merge.By != "runner" || !slices.Equal(it.Described, tc.described) {
			t.Errorf("ledger item = %+v, want #%d merged by the runner, with %v merged under ADR-027", it, tc.issue, tc.described)
		}
	}
	if got, want := gittest.Git(t, d.remote, "show", rcStage6+":docs/architecture.md"), describeArchRound+describeArchLine; got != want {
		t.Errorf("%s's architecture = %q, want the round's, with #7's line", rcStage6, got)
	}
	schemas, err := handoff.Content(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := contract.ReadApproved(context.Background(), gitx.Repo{Dir: d.worktree}, schemas, contract.ApprovalsDir(d.envValue("PRODCAPTAIN_HOME"), "demo"))
	if err != nil || approved.Record("docs/architecture.md", contract.SHA256([]byte(describeArchRound+describeArchLine))) == "" {
		t.Errorf("approvals = %v, %v; want the architecture approved at #7's revision", approved, err)
	}
	// One round question, before both deliveries; nothing else asked.
	if got := d.recorded(t, "phases"); got != "interactive milestone-contracts\nimplement\nrepair\nremediate\nimplement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q, want the round, then #7's and #9's deliveries", got)
	}
	status := d.prodcaptain(t, "status", r.ID)
	for _, line := range []string{
		"round #9 Use the thing: ready, needs no contract change",
		"round #7 needs install by hand: Install Lima 1.0 on the Mac. (done)",
		"merged without a separate approval: docs/architecture.md, as it only adds lines that describe the issue, under ADR-027",
	} {
		if !strings.Contains(status, line) {
			t.Errorf("status lacks %q:\n%s", line, status)
		}
	}
}

// ADR-027 end to end: a report whose answer isn't valid stops the run before
// the first issue, with its reason and next action, a resume from the
// report step; no issue and no round starts. Following it, with the report
// valid this time, the run goes on to its round.
func TestDeliverMilestoneReportFails(t *testing.T) {
	t.Parallel()
	d := newMilestoneDelivery(t)
	// #8 is left out: the answer is not valid.
	write(t, filepath.Join(d.stub, "drafter.json"), `{"issues": [{"issue": 7, "result": "ready", "why": "It names the file and the text."}]}`, 0o644)
	r := d.result(t, "run", "deliver-milestone", "milestone=6", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "report-check", "#8 is missing", "prodcaptain resume "+r.ID+" --from report")
	if launches := d.recorded(t, "launches"); strings.Contains(launches, "Skill: develop-gh") || strings.Contains(launches, "Skill: milestone-contracts") {
		t.Errorf("an issue or the round started after a failed report:\n%s", launches)
	}
	if _, ok, _ := milestone.ReadRound(r.Dir); ok {
		t.Errorf("the run decided a round without a valid report")
	}

	write(t, filepath.Join(d.stub, "drafter.json"), `{"issues": [{"issue": 7, "result": "ready", "why": "It names the file and the text."}, {"issue": 8, "result": "unclear", "why": "No acceptance criteria."}]}`, 0o644)
	r = d.result(t, "resume", r.ID, "--from", "report", "--wait")
	want(t, r, string(model.ParkTerminal), "draft/designer", "is interactive", "--attach")
}

// branchHead is the head of the delivery branch of issue n, titled title, on
// origin.
func branchHead(t *testing.T, d delivery, n int, title string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, d.remote, "rev-parse", "refs/heads/"+deliver.IssueBranch(n, title)))
}

// waitReasons are the ledger's waiting issues, as "#<n>: <reason>".
func waitReasons(led milestone.Ledger) []string {
	var out []string
	for _, w := range led.Waiting {
		out = append(out, "#"+strconv.Itoa(w.Issue)+": "+w.Reason)
	}
	return out
}
