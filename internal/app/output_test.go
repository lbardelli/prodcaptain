package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"prodcaptain"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/inception"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/runs"
)

// shippedWorkflows are the names of the workflows ProdCaptain ships.
func shippedWorkflows(t *testing.T) []string {
	t.Helper()
	files, err := fs.Glob(prodcaptain.Content, "workflows/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no shipped workflow: %v", err)
	}
	var names []string
	for _, f := range files {
		name, _, _ := strings.Cut(strings.TrimSuffix(path.Base(f), ".yaml"), "-v")
		names = append(names, name)
	}
	return names
}

// The files each kind of output leaves in a run folder: a summary, a
// publication, and a contracts approval.
var outputFiles = map[string]map[string]string{
	"none":    {},
	"summary": {"summary.json": `{"pr": null, "handoff": {"summary": "Read the code.", "db_changes": [], "operator_actions": []}}`},
	"publication": {
		"publish/publication.json": `{"source": {"kind": "plan", "path": "p.md", "sha256": "x"}, "binding": null, "items": [
			{"item_id": "api", "repo": "o/r", "marker": "<!-- factory-item: a/api -->", "title": "Build the API", "body": "", "labels": [], "milestone": null, "depends_on": []},
			{"item_id": "release-p", "repo": "o/r", "marker": "<!-- factory-item: a/release-p -->", "title": "Verify release readiness", "body": "", "labels": ["release"], "milestone": null, "depends_on": []}]}`,
		"publish/ledger.json": `{"partial": false, "warnings": [], "items": [
			{"item_id": "api", "marker": "<!-- factory-item: a/api -->", "status": "created", "url": "https://github.com/o/r/issues/5", "missing": []},
			{"item_id": "release-p", "marker": "<!-- factory-item: a/release-p -->", "status": "created", "url": "https://github.com/o/r/issues/6", "missing": []}]}`,
	},
	"approval": {}, // written by approvalFiles, whose sha256 must match
	// What onboard-project's publish.structure leaves: no issue drafted.
	"setup": {"publish/structure.json": `{"created": ["label \"release\" in o/r"]}`},
}

// approvalFiles writes a run's contracts approval of a manifest listing one
// document into dir.
func approvalFiles(t *testing.T, dir string) {
	t.Helper()
	manifest := `{"feature_slug": "contracts", "brief": {"path": "docs/adr/ADR-001.md", "sha256": "b"},
		"docs": [{"role": "adr_dir", "path": "docs/adr/ADR-001.md", "section": null, "sha256": "b", "git_sha": "c", "changed": true}],
		"base_git_sha": "d", "created_at": "2026-12-24T00:00:00Z"}`
	approval, err := json.Marshal(contract.Approval{Gate: contract.Gate, Artifact: "m.json", SHA256: contract.SHA256([]byte(manifest)), Decision: "approve",
		DecidedAt: "2026-12-24T00:00:00Z", Choice: json.RawMessage("null")})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{contract.ManifestFile: manifest, filepath.ToSlash(contract.RunApproval): string(approval)})
}

// #190: no completed run of any shipped workflow offers Open output and then
// shows an empty page. Whatever it left in its folder, its next step offers
// Open output only when the Output tab has something to show, and each kind
// of output it can leave is shown.
func TestCompletedRunOffersOutputOnlyWithOne(t *testing.T) {
	t.Parallel()
	for _, workflow := range shippedWorkflows(t) {
		for kind, files := range outputFiles {
			dir := t.TempDir()
			writeFiles(t, dir, files)
			if kind == "approval" {
				approvalFiles(t, dir)
			}
			info := runs.Info{Workflow: workflow, Status: runs.Completed, Dir: dir, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
			f := rowFacts(info)
			n := nextStepOf(info, f)
			offers := n.Main != nil && n.Main.ID == mainOutput
			if offers && !f.hasOutput() {
				t.Errorf("%s with %s: offers Open output with nothing to show", workflow, kind)
			}
			if got, want := f.hasOutput(), kind != "none"; got != want {
				t.Errorf("%s with %s: has output %v, want %v", workflow, kind, got, want)
			}
			if kind != "none" && n.Main == nil {
				t.Errorf("%s with %s: next step %+v offers nothing", workflow, kind, n)
			}
		}
	}
}

// #190: a completed publication says what it published and names the issues
// left to the operator, such as the release-readiness one; a run that
// approved contract documents says how many.
func TestCompletedRunSaysWhatItProduced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, outputFiles["publication"])
	info := runs.Info{Workflow: "plan-to-issues", Status: runs.Completed, Dir: dir, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
	n := nextStepOf(info, rowFacts(info))
	if n.Headline != "Done. 2 issues are published" {
		t.Errorf("headline %q", n.Headline)
	}
	if want := "2 issues are on GitHub. Yours to do: #6 Verify release readiness."; n.Line != want {
		t.Errorf("line %q, want %q", n.Line, want)
	}
	if strings.Contains(n.Line, "Nothing is left") {
		t.Errorf("line %q says nothing is left", n.Line)
	}

	dir = t.TempDir()
	approvalFiles(t, dir)
	info = runs.Info{Workflow: approveContracts, Status: runs.Completed, Dir: dir, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
	f := rowFacts(info)
	if n := nextStepOf(info, f); n.Headline != "Done. 1 document is approved" || n.Main == nil || n.Main.ID != mainOutput {
		t.Errorf("approve-contracts: next step %+v", n)
	}
	if len(f.approvedDocs) != 1 || f.approvedDocs[0].Path != "docs/adr/ADR-001.md" {
		t.Errorf("approved %+v", f.approvedDocs)
	}
}

// #190: a run that stopped after publishing some issues shows them, and says
// which are still missing, in status as on the Output tab.
func TestStatusShowsPartialPublication(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"publish/publication.json": outputFiles["publication"]["publish/publication.json"],
		"publish/ledger.json": `{"partial": true, "warnings": ["GitHub rate limit: resume to go on"], "items": [
			{"item_id": "api", "marker": "<!-- factory-item: a/api -->", "status": "created", "url": "https://github.com/o/r/issues/5", "missing": []}]}`,
		"publish/structure.json": `{"created": ["label \"release\" in o/r"]}`,
	}
	writeFiles(t, dir, files)
	info := runs.Info{ID: "r1", Workflow: "plan-to-issues", Status: runs.Failed, Dir: dir}
	o := outputOf(info)
	if o.publication == nil {
		t.Fatal("no publication read")
	}
	var out strings.Builder
	a := &app{out: &out}
	a.printOutput(runView{Info: info, Publication: o.publication})
	for _, want := range []string{
		"published: 1 created, 0 reused, 0 failed, 1 pending",
		"issue created  https://github.com/o/r/issues/5 Build the API",
		// #190 review R2-1: an issue not on GitHub says which repository it is for.
		"issue pending  release-p Verify release readiness (in o/r)",
		"still missing: release-p Verify release readiness (in o/r)",
		`created in o/r: labels "release"`,
		"warning: GitHub rate limit: resume to go on",
		// #190 review R2-1: as the Output tab says, before publish.place ran.
		"project: not placed in a Project yet",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	if got := len(o.publication.Missing()); got != 1 {
		t.Errorf("%d missing, want 1", got)
	}
}

// #65: before publish.place runs, the Output names the Project the plan chose
// and the Status its issues will get, as placement uses them.
func TestOutputShowsChosenProjectBeforePlacement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	record := strings.Replace(outputFiles["publication"]["publish/publication.json"], `"items"`,
		`"binding": {"plan": "p.md", "sha256": "x", "review": "r.md", "manifest": null, "guide": "", "project": {"owner": "other", "number": 7, "status": "Backlog"}}, "items"`, 1)
	if record == outputFiles["publication"]["publish/publication.json"] {
		t.Fatal("the fixture's record has no items key to add the binding before")
	}
	writeFiles(t, dir, map[string]string{"publish/publication.json": record})
	info := runs.Info{ID: "r1", Workflow: "plan-to-issues", Status: runs.Failed, Dir: dir}
	o := outputOf(info)
	var out strings.Builder
	a := &app{out: &out}
	a.printOutput(runView{Info: info, Publication: o.publication})
	if want := "project: Project 7 of other, Status Backlog"; !strings.Contains(out.String(), want) {
		t.Errorf("status lacks %q:\n%s", want, out.String())
	}
}

// #190 review R1-1: a run that only set up GitHub, as onboarding's
// publish.structure does, drafted no issue. It shows what it created, and no
// issues or Project, in status as on the Output tab.
//
// #190 review R2-1: a setup that found everything in place says so, as the
// Output tab does.
func TestSetupOnlyShowsNoIssues(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, structure, want string
	}{
		{"created", outputFiles["setup"]["publish/structure.json"], `created in o/r: labels "release"`},
		{"nothing created", `{"created": []}`, "set up: nothing, every label, milestone and Status option was there already"},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"publish/structure.json": c.structure})
		info := runs.Info{ID: "r1", Workflow: "onboard-project", Status: runs.Completed, Dir: dir}
		o := outputOf(info)
		if o.publication == nil || o.publication.Drafted {
			t.Fatalf("%s: publication %+v; want one that drafted nothing", c.name, o.publication)
		}
		var out strings.Builder
		(&app{out: &out}).printOutput(runView{Info: info, Publication: o.publication})
		if !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: status lacks %q:\n%s", c.name, c.want, out.String())
		}
		for _, unwanted := range []string{"published:", "project:", "issue "} {
			if strings.Contains(out.String(), unwanted) {
				t.Errorf("%s: status says %q for a run that drafted no issue:\n%s", c.name, unwanted, out.String())
			}
		}
	}
}

// #190 review R2-1: the direct path's one issue is in no Project, and status
// says so as the Output tab does (J2.4).
func TestStatusSaysDirectPathPlacesNoIssue(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"publish/publication.json": strings.Replace(outputFiles["publication"]["publish/publication.json"], `"kind": "plan"`, `"kind": "feature-brief"`, 1),
		"publish/ledger.json":      outputFiles["publication"]["publish/ledger.json"],
	})
	info := runs.Info{ID: "r1", Workflow: "feature-intake", Status: runs.Completed, Dir: dir}
	o := outputOf(info)
	if o.publication == nil {
		t.Fatal("no publication read")
	}
	var out strings.Builder
	(&app{out: &out}).printOutput(runView{Info: info, Publication: o.publication})
	if want := "project: none, as this path doesn't place its issue in a Project"; !strings.Contains(out.String(), want) {
		t.Errorf("status lacks %q:\n%s", want, out.String())
	}
	// #190 review R3-1: it runs no setup step, so it says nothing of one.
	if o.publication.SetUp {
		t.Errorf("--json set_up true on a path with no setup step")
	}
	for _, unwanted := range []string{"set up:", "created in"} {
		if strings.Contains(out.String(), unwanted) {
			t.Errorf("status says %q on a path with no setup step:\n%s", unwanted, out.String())
		}
	}
}

// #190 review R3-2: a New project run's inception.apply creates the labels
// and milestones that its plan-to-issues' publish.structure then finds there
// (J8.11, J8.12). Its output says what the run created, never that it was
// all there already.
func TestNewProjectShowsWhatApplyCreated(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		state inception.State
		files map[string]string
	}{
		{"apply done", inception.State{V: 1, Repo: "o/r", Created: []string{"label release", "milestone v1.0"},
			Applied: &inception.Applied{Created: []string{"label release", "milestone v1.0"}}}, map[string]string{"publish/structure.json": `{"created": []}`}},
		// A run from before each creation was recorded as it happened.
		{"apply done, its last attempt's record only", inception.State{V: 1, Repo: "o/r",
			Applied: &inception.Applied{Created: []string{"label release", "milestone v1.0"}}}, map[string]string{"publish/structure.json": `{"created": []}`}},
		// #190 review R4-1: a first attempt created both, then stopped; the
		// resume found them there and created nothing.
		{"apply resumed", inception.State{V: 1, Repo: "o/r", Created: []string{"label release", "milestone v1.0"},
			Applied: &inception.Applied{Created: []string{}}}, map[string]string{"publish/structure.json": `{"created": []}`}},
		// The attempt stopped, and the run was never resumed.
		{"apply stopped", inception.State{V: 1, Repo: "o/r", Created: []string{"label release", "milestone v1.0"}}, nil},
	} {
		dir := t.TempDir()
		state, err := json.Marshal(c.state)
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, map[string]string{filepath.ToSlash(filepath.Join(inception.Dir, inception.StateFile)): string(state)})
		writeFiles(t, dir, c.files)
		info := runs.Info{ID: "r1", Workflow: "project-inception", Status: runs.Completed, Dir: dir}
		o := outputOf(info)
		if o.publication == nil || !o.publication.SetUp {
			t.Fatalf("%s: publication %+v; want one that set up GitHub", c.name, o.publication)
		}
		want := []publish.ResultSetup{{Where: "o/r", Labels: []string{"release"}, Milestones: []string{"v1.0"}, StatusOptions: []string{}}}
		if !reflect.DeepEqual(o.publication.Setup, want) {
			t.Errorf("%s: setup %+v; want %+v", c.name, o.publication.Setup, want)
		}
		var out strings.Builder
		(&app{out: &out}).printOutput(runView{Info: info, Publication: o.publication})
		for _, line := range []string{`created in o/r: labels "release"`, `created in o/r: milestones "v1.0"`} {
			if !strings.Contains(out.String(), line) {
				t.Errorf("%s: status lacks %q:\n%s", c.name, line, out.String())
			}
		}
		if strings.Contains(out.String(), "set up: nothing") {
			t.Errorf("%s: status says nothing was missing for a run that created it:\n%s", c.name, out.String())
		}
	}
}

// #190 review R1-4: what an approve-contracts run did for the blocked run it
// was started for is in status and its --json, as on the Output tab.
func TestStatusShowsContinuedRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	approvalFiles(t, dir)
	line := "The documents are approved, and run r0 continues: it checks its contracts again."
	writeFiles(t, dir, map[string]string{contract.ContinueFile: `{"for": "r0", "continued": true, "line": "` + line + `"}`})
	info := runs.Info{ID: "r1", Workflow: approveContracts, Status: runs.Completed, Dir: dir}
	o := outputOf(info)
	if o.continued == nil || o.continued.For != "r0" {
		t.Fatalf("continued %+v; want run r0's", o.continued)
	}
	view := runView{Info: info, Approved: o.approved, Continued: o.continued}
	var out strings.Builder
	(&app{out: &out}).printOutput(view)
	if !strings.Contains(out.String(), "continued: "+line) {
		t.Errorf("status lacks the continued run:\n%s", out.String())
	}
	// #190 review R2-1: whether each document changed, as the Output tab marks it.
	if want := "approved: docs/adr/ADR-001.md (adr_dir, changed)"; !strings.Contains(out.String(), want) {
		t.Errorf("status lacks %q:\n%s", want, out.String())
	}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Continued *contract.Continued `json:"continued"`
	}
	if err := json.Unmarshal(data, &back); err != nil || back.Continued == nil || back.Continued.Line != line {
		t.Errorf("--json continued %+v (%v); want its line", back.Continued, err)
	}
}

// J3b: a milestone run's issues, with each one's state, reason, saved
// changes and next action, its warnings and its report are in status and
// its --json; each pull request that waits for approval has Approve and
// merge as a next action, which starts approve-contracts with its pr=.
func TestStatusShowsMilestone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		milestone.LedgerFile: `{"v": 1, "repo": "o/r", "milestone": {"number": 6, "title": "M6", "url": ""}, "waiting": [], "set_aside_in_a_row": 1,
			"warnings": ["the Mac is on battery"],
			"items": [
				{"issue": 3, "title": "Edit the journeys", "state": "waiting_approval", "pr": {"number": 7, "url": "https://github.com/o/r/pull/7"}, "reason": "it changes docs/journeys.md", "next": "Approve and merge: ` + "`prodcaptain run approve-contracts pr=7`" + `", "quota_waits": 0, "resumed": 0},
				{"issue": 4, "title": "Fix the parser", "state": "set_aside", "reason": "the child failed", "patch": "runs/c4/uncommitted.patch", "next": "fix it", "quota_waits": 0, "resumed": 0}]}`,
		milestone.ReportFile: `{"v": 1, "at": "2026-12-25T00:00:00Z", "milestone": {"number": 6, "title": "M6", "url": ""},
			"issues": [{"issue": 3, "title": "Edit the journeys", "result": "contract_approval", "why": "it edits J3"}]}`,
	})
	info := runs.Info{Run: runs.Run{ID: "m1", Workflow: milestone.Workflow}, Status: runs.Completed, Dir: dir}
	o := outputOf(info)
	if o.milestone == nil || len(o.milestone.Issues) != 2 || o.milestone.Report == nil {
		t.Fatalf("milestone %+v; want both issues and the report", o.milestone)
	}
	view := runView{Info: info, Milestone: o.milestone}
	var out strings.Builder
	(&app{out: &out}).printOutput(view)
	for _, want := range []string{
		"warning: the Mac is on battery",
		"report #3 Edit the journeys: will need a contract approval. it edits J3",
		"issue #3 Edit the journeys: waits for approval, pull request #7 https://github.com/o/r/pull/7",
		"next: Approve and merge: `prodcaptain run approve-contracts pr=7`",
		"issue #4 Fix the parser: set aside",
		"uncommitted changes: runs/c4/uncommitted.patch",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	next := runNext(info)
	if len(next) != 1 || next[0].Label != "Approve and merge" || next[0].Workflow != approveContracts || next[0].Values["pr"] != "7" || next[0].command() != "prodcaptain run approve-contracts pr=7" {
		t.Errorf("next %+v; want Approve and merge of #7 only", next)
	}
	if f := (runFacts{next: next}).withOutput(o); !f.hasOutput() {
		t.Error("a milestone run with issues has no output")
	}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Milestone *milestoneOutput `json:"milestone"`
	}
	if err := json.Unmarshal(data, &back); err != nil || back.Milestone == nil || back.Milestone.Report == nil || back.Milestone.Issues[1].Patch == "" {
		t.Errorf("--json milestone %+v (%v); want its issues and report", back.Milestone, err)
	}
}

// #203: a completed milestone run's headline counts the issues it delivered
// and merged; its line says what is left: the pull requests to merge, with
// auto-merge off; the ones that wait for Approve and merge, which is then
// its main action (J3b.7), until Approve and merge merged them; the issues
// set aside or skipped; and the issues that wait. Only a run that leaves
// none of these says nothing is left for you to do. status lists each issue
// with its pull request and result, and each issue that waits with why.
func TestMilestoneDelivered(t *testing.T) {
	t.Parallel()
	item := func(issue int, state string, pr int) string {
		link := ""
		if pr > 0 {
			link = fmt.Sprintf(`"pr": {"number": %d, "url": "https://github.com/o/r/pull/%d"}, `, pr, pr)
		}
		return fmt.Sprintf(`{"issue": %d, "title": "Issue %d", "state": %q, %s"child": "c%d", "reason": "why %d", "quota_waits": 0, "resumed": 0}`, issue, issue, state, link, issue, issue)
	}
	for _, c := range []struct {
		name, autoMerge string
		items, waiting  []string
		// approved is the pull request an approve-contracts run merged with
		// Approve and merge, or 0.
		approved   int
		head, line string
		// pr is the pull request the main action, Approve and merge,
		// starts; "" is Open output.
		pr    string
		lines []string
	}{
		{name: "three merged", autoMerge: "true",
			items: []string{item(4, "merged", 8), item(6, "merged", 9), item(7, "merged", 10)},
			head:  "Done. 3 issues delivered, 3 merged", line: "Nothing is left for you to do.",
			lines: []string{"issue #4 Issue 4: merged, pull request #8 https://github.com/o/r/pull/8", "issue #6 Issue 6: merged, pull request #9 https://github.com/o/r/pull/9",
				"issue #7 Issue 7: merged, pull request #10 https://github.com/o/r/pull/10"}},
		{name: "auto-merge off", autoMerge: "false",
			items: []string{item(4, "ready", 8), item(6, "ready", 9), item(7, "merged", 10)},
			head:  "Done. 3 issues delivered, 1 merged", line: "2 pull requests are left for you to merge.",
			lines: []string{"issue #4 Issue 4: ready to merge, pull request #8 https://github.com/o/r/pull/8"}},
		{name: "auto-merge off, none left", autoMerge: "false",
			items: []string{item(4, "merged", 8)},
			head:  "Done. 1 issue delivered, 1 merged", line: "No pull request is left for you to merge. Nothing is left for you to do."},
		{name: "a skipped issue", autoMerge: "true",
			items: []string{item(4, "merged", 8), item(6, "skipped", 0)},
			head:  "Done. 1 issue delivered, 1 merged", line: "1 issue was skipped. Nothing is left for you to do.",
			lines: []string{"issue #6 Issue 6: skipped", "why: why 6"}},
		{name: "a waiting issue", autoMerge: "true",
			items:   []string{item(4, "merged", 8)},
			waiting: []string{`{"issue": 4, "title": "Issue 4", "reason": "delivered by this run: pull request #8"}`, `{"issue": 5, "title": "Issue 5", "reason": "blocked by #9"}`},
			head:    "Done. 1 issue delivered, 1 merged", line: "1 issue waits: each one's line says why.",
			lines: []string{"waits #5 Issue 5: blocked by #9"}},
		{name: "a closeout with criteria not confirmed", autoMerge: "true",
			items: []string{`{"issue": 4, "title": "Issue 4", "state": "closed", "child": "c4", "reason": "why 4", "criteria": true, "quota_waits": 0, "resumed": 0}`},
			head:  "Done. 1 issue delivered, 0 merged",
			line:  "1 closeout left its report, with no change to make: the issue stays open for the criteria not confirmed, recorded with `prodcaptain criteria`. Nothing is left for you to do."},
		{name: "a closeout closed with its report", autoMerge: "true",
			items: []string{`{"issue": 4, "title": "Issue 4", "state": "closed", "child": "c4", "reason": "why 4", "quota_waits": 0, "resumed": 0}`},
			head:  "Done. 1 issue delivered, 0 merged",
			line:  "1 closeout was closed with its report, with no change to make. Nothing is left for you to do."},
		{name: "a set-aside issue", autoMerge: "true",
			items: []string{item(4, "set_aside", 0)},
			head:  "Done. 0 issues delivered, 0 merged", line: "1 issue was set aside: each one's line says why, and what to do."},
		{name: "a waiting issue that needs you", autoMerge: "true",
			items:   []string{item(4, "merged", 8)},
			waiting: []string{`{"issue": 5, "title": "Issue 5", "reason": "pull request #3 from an earlier run is still open: merge or close it, and a new run delivers #5 only once it is closed"}`},
			head:    "Done. 1 issue delivered, 1 merged", line: "1 issue waits: each one's line says why.",
			lines: []string{"waits #5 Issue 5: pull request #3 from an earlier run is still open"}},
		{name: "a pull request that waits for approval", autoMerge: "true",
			items: []string{item(4, "merged", 8), item(6, "waiting_approval", 9)},
			head:  "Done. 2 issues delivered, 1 merged", line: "1 pull request waits for you to approve its contract changes: Approve and merge.",
			pr: "9", lines: []string{"issue #6 Issue 6: waits for approval, pull request #9 https://github.com/o/r/pull/9"}},
		{name: "a pull request Approve and merge merged", autoMerge: "true",
			items:    []string{item(4, "merged", 8), item(6, "waiting_approval", 9)},
			approved: 9,
			head:     "Done. 2 issues delivered, 2 merged", line: "Nothing is left for you to do.",
			lines: []string{"issue #6 Issue 6: merged, pull request #9 https://github.com/o/r/pull/9"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// The run is in a home, where an approve-contracts run can have
			// merged its pull request.
			home := t.TempDir()
			dir := filepath.Join(runs.RunsDir(home), "demo", "m1")
			writeFiles(t, dir, map[string]string{
				runs.RunFile: `{"run_id": "m1", "workflow": "deliver-milestone", "project": "demo"}`,
				milestone.LedgerFile: `{"v": 1, "repo": "o/r", "milestone": {"number": 6, "title": "M6", "url": ""}, "set_aside_in_a_row": 0,
				"items": [` + strings.Join(c.items, ", ") + `], "waiting": [` + strings.Join(c.waiting, ", ") + `]}`})
			if c.approved > 0 {
				writeFiles(t, filepath.Join(runs.RunsDir(home), "demo", "a1"), map[string]string{
					runs.RunFile:        fmt.Sprintf(`{"run_id": "a1", "workflow": "approve-contracts", "project": "demo", "params": {"pr": "%d"}}`, c.approved),
					contract.MergedFile: fmt.Sprintf(`{"pr": %d, "head": "abc", "at": "2026-12-25T00:00:00Z"}`, c.approved),
				})
			}
			info := runs.Info{Run: runs.Run{ID: "m1", Workflow: milestone.Workflow, Project: "demo", Params: map[string]string{"milestone": "6", "auto_merge": c.autoMerge}},
				Status: runs.Completed, Dir: dir, Actions: []string{runs.ActionRerun, runs.ActionDelete}}
			n := nextStepOf(info, rowFacts(info))
			if n.Headline != c.head || n.Line != c.line {
				t.Errorf("next step %+v; want %q, %q", n, c.head, c.line)
			}
			switch {
			case c.pr == "" && (n.Main == nil || n.Main.ID != mainOutput):
				t.Errorf("main action %+v, want Open output", n.Main)
			case c.pr != "" && (n.Main == nil || n.Main.ID != mainApprove || n.Main.Label != "Approve and merge" || n.Main.Params["pr"] != c.pr):
				t.Errorf("main action %+v, want Approve and merge of #%s", n.Main, c.pr)
			}
			o := outputOf(info)
			var out strings.Builder
			(&app{out: &out}).printOutput(runView{Info: info, Milestone: o.milestone})
			for _, want := range c.lines {
				if !strings.Contains(out.String(), want) {
					t.Errorf("status lacks %q:\n%s", want, out.String())
				}
			}
			// An issue the run picked is on its own line, never among those
			// that wait.
			if strings.Contains(out.String(), "waits #4") {
				t.Errorf("status lists #4, which the run delivered, as waiting:\n%s", out.String())
			}
		})
	}
}

// #203: a milestone run's child whose pull request the milestone run merged
// says it is merged, as milestone.json records it, and so does one merged
// by Approve and merge; one whose pull request is ready, or a run of its
// own, whose state ProdCaptain doesn't know, never says it is open.
func TestChildPRMerged(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	parent := filepath.Join(runs.RunsDir(home), "demo", "m1")
	writeFiles(t, parent, map[string]string{
		runs.RunFile: `{"run_id": "m1", "workflow": "deliver-milestone", "project": "demo"}`,
		milestone.LedgerFile: `{"v": 1, "repo": "o/r", "milestone": {"number": 6, "title": "M6", "url": ""}, "waiting": [], "set_aside_in_a_row": 0, "items": [
			{"issue": 4, "title": "A", "state": "merged", "child": "c4", "pr": {"number": 8, "url": "https://github.com/o/r/pull/8"}, "quota_waits": 0, "resumed": 0},
			{"issue": 5, "title": "B", "state": "ready", "child": "c5", "pr": {"number": 9, "url": "https://github.com/o/r/pull/9"}, "quota_waits": 0, "resumed": 0},
			{"issue": 6, "title": "C", "state": "waiting_approval", "child": "c6", "pr": {"number": 10, "url": "https://github.com/o/r/pull/10"}, "quota_waits": 0, "resumed": 0}]}`,
	})
	// Approve and merge merged #10 since.
	writeFiles(t, filepath.Join(runs.RunsDir(home), "demo", "a1"), map[string]string{
		runs.RunFile:        `{"run_id": "a1", "workflow": "approve-contracts", "project": "demo", "params": {"pr": "10"}}`,
		contract.MergedFile: `{"pr": 10, "head": "abc", "at": "2026-12-25T00:00:00Z"}`,
	})
	child := func(id, within string, pr int) (runs.Info, runFacts) {
		info := runs.Info{Run: runs.Run{ID: id, Workflow: "develop-issue", Project: "demo", Within: within}, Status: runs.Completed,
			Dir: filepath.Join(runs.RunsDir(home), "demo", id)}
		f := runFacts{summary: &review.Summary{PR: &review.PR{Number: pr, URL: fmt.Sprintf("https://github.com/o/r/pull/%d", pr)}}, merged: prMerged(info)}
		return info, f
	}
	for _, c := range []struct {
		id, within string
		pr         int
		head       string
	}{
		{"c4", "m1", 8, "Done. The pull request is merged"},
		{"c6", "m1", 10, "Done. The pull request is merged"},
		{"c5", "m1", 9, "Done. It opened pull request #9"},
		{"own", "", 11, "Done. It opened pull request #11"},
	} {
		info, f := child(c.id, c.within, c.pr)
		n := nextStepOf(info, f)
		if n.Headline != c.head {
			t.Errorf("%s: headline %q, want %q", c.id, n.Headline, c.head)
		}
		if text := strings.ToLower(n.Headline + " " + n.Line + " " + stateLine(info, f)); strings.Contains(text, "is open") {
			t.Errorf("%s: %q says the pull request is open", c.id, text)
		}
	}
}

// #218, J3b.3: while a milestone run waits for its account's usage limit to
// reset, its status, its Output and Home say so, until when, and which issue
// it then resumes, with Stop as the way to end the wait; and the child it
// waits on never tells the operator to resume it by hand, which would race
// the milestone run's own resume. Once the milestone run no longer runs, it
// waits no more: the child's own next action is back.
func TestMilestoneQuotaWait(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	parent := filepath.Join(runs.RunsDir(home), "demo", "m1")
	childDir := filepath.Join(runs.RunsDir(home), "demo", "c24")
	writeFiles(t, parent, map[string]string{
		runs.RunFile: `{"run_id": "m1", "workflow": "deliver-milestone", "project": "demo"}`,
		milestone.LedgerFile: `{"v": 1, "repo": "o/r", "milestone": {"number": 5, "title": "v0.5", "url": ""}, "waiting": [], "set_aside_in_a_row": 0, "items": [
			{"issue": 23, "title": "Done one", "state": "merged", "child": "c23", "pr": {"number": 8, "url": "https://github.com/o/r/pull/8"}, "quota_waits": 0, "resumed": 0},
			{"issue": 24, "title": "Keep the spaces", "state": "delivering", "child": "c24", "quota_waits": 1, "retry_at": "2026-12-25T18:06:20Z", "resumed": 0}]}`,
	})
	writeFiles(t, childDir, map[string]string{
		runs.RunFile: `{"run_id": "c24", "workflow": "develop-issue", "project": "demo", "within": "m1"}`,
		runs.StateFile: `{"workflowFile": "", "workflowName": "develop-issue", "currentStep": "implement", "params": {}, "workflowHash": "",
			"status": "parked", "park": {"kind": "quota", "step": "implement", "reason": "the account hit its usage limit",
			"next": "after 2026-12-25 18:06 WET, run prodcaptain resume c24", "data": {"resets_at": "2026-12-25T18:06:20Z", "structured": true}}}`,
	})
	if _, err := runlock.Acquire(parent); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			runlock.Delete(parent)
			released = true
		}
	}
	t.Cleanup(release)
	at := time.Date(2026, 12, 25, 18, 6, 20, 0, time.UTC).Local().Format("2006-01-02 15:04 MST")

	m, err := runs.Status(parent)
	if err != nil || m.Status != runs.Running {
		t.Fatalf("milestone run %+v (%v); want it running", m, err)
	}
	f := rowFacts(m)
	n := nextStepOf(m, f)
	if want := "It waits, until " + at + ", then resumes #24 Keep the spaces by itself. Nothing for you to do; Stop ends the wait."; n.Headline != "Waiting for the account's usage limit to reset" || n.Line != want || n.Main != nil {
		t.Errorf("milestone run's next step %+v; want the wait, until %s, with #24 and Stop", n, at)
	}
	if got, want := stateLine(m, f), "Waiting for the usage limit to reset, until "+at+", then #24"; got != want {
		t.Errorf("milestone run's state line %q, want %q", got, want)
	}
	var out strings.Builder
	(&app{out: &out}).printOutput(runView{Info: m, Milestone: outputOf(m).milestone})
	for _, want := range []string{
		"issue #24 Keep the spaces: being delivered",
		"why: the run waits for the account's usage limit to reset, until " + at + "; then it resumes c24, which delivers #24, by itself. Stop ends the wait",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	if o := outputOf(m).milestone; o == nil || o.Issues[0].Issue != 23 || strings.Contains(o.Issues[0].Reason, "usage limit") {
		t.Errorf("milestone output %+v; want the merged #23 with no wait in its reason", o)
	}

	c, err := runs.Status(childDir)
	if err != nil || c.Status != "quota" {
		t.Fatalf("child %+v (%v); want it parked on quota", c, err)
	}
	cf := rowFacts(c)
	cn := nextStepOf(c, cf)
	next := (&app{}).parkNext(c)
	g := graphView{runView: runView{Info: c}}
	describeGraph(&g, nil, nil, nil, nil)
	for what, text := range map[string]string{"next step": cn.Headline + " " + cn.Line, "status next": next, "screen next": g.Park.Next, "screen next step": g.NextStep.Line} {
		if strings.Contains(text, "prodcaptain resume") || strings.Contains(strings.ToLower(text), "resume it") || !strings.Contains(text, "m1") {
			t.Errorf("child's %s %q tells to resume it by hand, or doesn't name the milestone run", what, text)
		}
	}
	if !strings.Contains(next, "until "+at) || cn.Main != nil || g.NextStep.Main != nil {
		t.Errorf("child's next %q, main %+v, %+v; want the reset time and no main action", next, cn.Main, g.NextStep.Main)
	}
	if row := rowOf(c, cf); row.DisplayStatus != displayRunning || g.DisplayStatus != displayRunning {
		t.Errorf("child shows as %q and %q, want running: the milestone run resumes it, not you", row.DisplayStatus, g.DisplayStatus)
	} else if row.Inline != "" {
		t.Errorf("child's row offers %q inline: its own Stop stops it, not the wait, and leaves it to be resumed by hand", row.Inline)
	}
	if c.Park.Next != "after 2026-12-25 18:06 WET, run prodcaptain resume c24" {
		t.Errorf("the screen changed the child's own park: %q", c.Park.Next)
	}

	// Stop: the milestone run no longer runs, so nothing waits.
	release()
	if m, err = runs.Status(parent); err != nil || m.Status == runs.Running {
		t.Fatalf("milestone run %+v (%v); want it no longer running", m, err)
	}
	if o := outputOf(m).milestone; o == nil || o.QuotaWait != nil || strings.Contains(o.Issues[1].Reason, "waits") {
		t.Errorf("milestone output %+v; want no wait once the run doesn't run", o)
	}
	if c, err = runs.Status(childDir); err != nil {
		t.Fatal(err)
	}
	if cn := nextStepOf(c, rowFacts(c)); cn.Main == nil || cn.Main.ID != runs.ActionResume || (&app{}).parkNext(c) != c.Park.Next {
		t.Errorf("child of a stopped milestone run: next step %+v; want its own Resume back", cn)
	}
}
