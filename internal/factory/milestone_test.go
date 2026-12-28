package factory_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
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

// The round's documents: the journeys and the ADR as the designer drafts
// them, the ADR with a part the work fills in later.
const (
	roundJourneysDoc = "# Journeys\n\n## J1\n\n- J1.1: a.txt says fixed, for #7 and #9\n"
	roundADRDoc      = "# ADR-001: Say fixed\n\n## Results\n\n<!-- prodcaptain:later results -->\nTo be filled in by #7: what a.txt says.\n<!-- prodcaptain:end results -->\n"
)

// J3b.8 end to end: a milestone in which two issues need contract changes,
// #7 an edit of J1 and #9, unclear, settled by the same journey, opens one
// round before the first issue starts. The round's designer, interactive,
// reads both issues with what the report said of them; the contracts gate
// shows the exact text of every document it changed, the ADR's part to be
// filled in later included; once approved, one pull request with all of them
// is merged to main, with auto-merge off, before #7's child starts from it.
// #9, blocked by #7, which stays open, is never delivered, and the run's
// result says that its contract change is merged though it wasn't
// delivered. The release issue is in no round.
func TestDeliverMilestoneRound(t *testing.T) {
	t.Parallel()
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
	d.gh.On(t, "api --include --paginate repos/o/r/issues?milestone=6&state=open&per_page=100", ok(`[
	  {"number": 7, "title": "Add a thing", "body": "Make a.txt say fixed.", "html_url": "https://github.com/o/r/issues/7", "state": "open", "labels": []},
	  {"number": 8, "title": "Verify release readiness", "body": "", "html_url": "https://github.com/o/r/issues/8", "state": "open", "labels": [{"name": "release"}]},
	  {"number": 9, "title": "Use the thing", "body": "Use it.\n\n## Dependencies\n\n- Blocked by #7\n", "html_url": "https://github.com/o/r/issues/9", "state": "open", "labels": []}]`))
	d.gh.On(t, "api --include repos/o/r/issues/7", ok(`{"number": 7, "state": "open"}`))
	d.gh.On(t, "api --include --paginate repos/o/r/pulls?state=open&per_page=100", ok(`[]`))
	d.gh.On(t, "api --include -X PUT repos/o/r/pulls/30/merge", ok(`{"merged": true}`))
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
`+handoffDone("J1: a.txt says fixed, for #7 and #9; ADR-001, its results to be filled in by #7.", "[]"))

	// The round's pull request, #30, as GitHub has it: open at its branch's
	// head, and merged into main once the merge is asked for.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	merged := filepath.Join(d.stub, "round-merged")
	remote := quote(realGit) + " --git-dir=" + quote(d.remote)
	view := "pr view 30 --repo o/r --json number,url,state,headRefOid,baseRefName,isCrossRepository,mergeCommit"
	pr := `round() { ` + remote + ` for-each-ref --format='%(objectname)' 'refs/heads/docs/milestone-*'; }
case "$*" in
"pr create --repo o/r --base main --head docs/milestone-"*) cat >/dev/null; echo https://github.com/o/r/pull/30; exit 0 ;;
` + quote(view) + `)
  head=$(round); state=OPEN; merge=null
  if [ -e ` + quote(merged) + ` ]; then state=MERGED; merge='{"oid":"'"$head"'"}'; fi
  printf '{"number":30,"url":"https://github.com/o/r/pull/30","state":"%s","headRefOid":"%s","baseRefName":"main","isCrossRepository":false,"mergeCommit":%s}' "$state" "$head" "$merge"
  exit 0 ;;
"api --include -X PUT repos/o/r/pulls/30/merge "*) ` + remote + ` update-ref refs/heads/main "$(round)" && : > ` + quote(merged) + ` ;;
esac
`
	gh := strings.Replace(fmt.Sprintf(recorder, "gh", quote(filepath.Join(d.stub, "calls")), quote(d.gh.Path)), "exec ", pr+"exec ", 1)
	write(t, filepath.Join(filepath.Dir(d.stub), "bin", "gh"), gh, 0o755)

	r := d.result(t, "run", "deliver-milestone", "milestone=6", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	// Before any issue: the round's interactive step.
	want(t, r, string(model.ParkTerminal), "draft/designer", "is interactive", "--attach")
	if launches := d.recorded(t, "launches"); strings.Contains(launches, "Skill: develop-gh") {
		t.Fatalf("an issue started before the round:\n%s", launches)
	}
	r = d.attach(t, r)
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

	// One gate, with the exact text of each document the round changed.
	want(t, r, string(model.ParkApproval), "draft/gate", "", "prodcaptain approve")
	data, _ := json.Marshal(r.Park.Data)
	var park contract.GatePark
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	var docs []string
	for _, doc := range park.Docs {
		if doc.Changed {
			docs = append(docs, doc.Path)
		}
	}
	if !slices.Equal(docs, []string{"docs/journeys.md", "docs/adr/ADR-001-fixed.md"}) {
		t.Errorf("the gate shows %v changed; want the journeys and the new ADR", docs)
	}
	for _, line := range []string{"+- J1.1: a.txt says fixed, for #7 and #9", "+<!-- prodcaptain:later results -->", "+To be filled in by #7: what a.txt says."} {
		if !strings.Contains(park.Diff, line+"\n") {
			t.Errorf("the gate's diff lacks %q:\n%s", line, park.Diff)
		}
	}
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, runs.Completed, "", "", "")

	// The approved text is on main, from one pull request merged before #7's
	// child started; the child then delivered #7.
	for path, text := range map[string]string{"docs/journeys.md": roundJourneysDoc, "docs/adr/ADR-001-fixed.md": roundADRDoc} {
		if got := gittest.Git(t, d.remote, "show", "main:"+path); got != text {
			t.Errorf("main's %s = %q, want the approved %q", path, got, text)
		}
	}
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

// waitReasons are the ledger's waiting issues, as "#<n>: <reason>".
func waitReasons(led milestone.Ledger) []string {
	var out []string
	for _, w := range led.Waiting {
		out = append(out, "#"+strconv.Itoa(w.Issue)+": "+w.Reason)
	}
	return out
}
