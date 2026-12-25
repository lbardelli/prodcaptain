package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// docIssues is what GitHub's issues endpoint gives for o/r: two open issues
// with the docs label, its case aside; a closed one; an open pull request
// with it; and an open issue without it.
const docIssues = `[{"number": 1, "title": "Guide", "body": "", "html_url": "https://github.com/o/r/issues/1", "state": "open", "labels": [{"name": "docs"}]},
	{"number": 2, "title": "README", "body": null, "html_url": "https://github.com/o/r/issues/2", "state": "open", "labels": [{"name": "core"}, {"name": "Docs"}]},
	{"number": 3, "title": "Old", "body": "", "html_url": "https://github.com/o/r/issues/3", "state": "closed", "labels": [{"name": "docs"}]},
	{"number": 4, "title": "Fix docs", "body": "", "html_url": "https://github.com/o/r/pull/4", "state": "open", "labels": [{"name": "docs"}], "pull_request": {"merged_at": null}},
	{"number": 5, "title": "Feature", "body": "", "html_url": "https://github.com/o/r/issues/5", "state": "open", "labels": [{"name": "core"}]}]`

// endRun records the run at dir as completed or failed, its log ending
// with a run_end of that outcome at ts.
func endRun(t *testing.T, dir, ts string, completed bool) {
	t.Helper()
	r, err := runs.ReadRun(dir)
	if err != nil {
		t.Fatal(err)
	}
	outcome := "success"
	state := model.RunState{RunID: r.ID, WorkflowFile: filepath.Join(dir, stateio.SnapshotDir, filepath.FromSlash(r.WorkflowFile)),
		WorkflowName: r.Workflow, Params: r.Params, Completed: completed}
	if !completed {
		outcome = "failed"
		state.Lifecycle.Status = model.StatusFailed
	}
	if err := stateio.WriteState(&state, dir); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"events.jsonl": `{"seq":1,"ts":"2026-12-01T09:00:00Z","type":"run_start","path":[],"data":{}}` + "\n" +
		`{"seq":2,"ts":"` + ts + `","type":"run_end","path":[],"data":{"outcome":"` + outcome + `"}}` + "\n"})
}

// P29 (D2): Home's Docs progress shows the date of the last completed
// doc-triage run, or never, and counts the open issues with the profile's
// docs label from Home's one read of GitHub. Without a docs label it says
// so, and reads nothing for it.
func TestHomeShowsLastTriageDate(t *testing.T) {
	t.Parallel()
	w := newHomeWorldOf(t, homeJourneysDoc, `, "docs_label": "docs"`)
	w.gh.On(t, "api --include --paginate repos/o/r/issues?state=all&per_page=100", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: docIssues})
	v := w.home(t)
	if d := v.Docs; d == nil || d.LastTriage != "never" || d.LastTriageRun != "" || d.Label != "docs" || d.OpenIssues == nil || *d.OpenIssues != 2 || d.Problem != "" ||
		!slices.Equal(d.Cards, []string{"doc-triage"}) {
		t.Fatalf("docs = %+v; want never triaged, 2 open docs issues, and the Doc triage card", d)
	}
	if !slices.ContainsFunc(v.Workflows, func(wf homeWorkflow) bool { return wf.Name == "doc-triage" && wf.Title == "Doc triage" }) {
		t.Error("workflows lack the Doc triage card")
	}

	// Two completed runs, the one created first ending last, and a failed
	// one created after both: the date is the latest completed run's end.
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	last := createRun(t, a, bfHome, "doc-triage", nil)
	endRun(t, last, "2026-12-20T12:00:00Z", true)
	earlier := createRun(t, a, bfHome, "doc-triage", nil)
	endRun(t, earlier, "2026-12-10T12:00:00Z", true)
	failed := createRun(t, a, bfHome, "doc-triage", nil)
	endRun(t, failed, "2026-12-24T12:00:00Z", false)
	v = w.home(t)
	// The run ended at noon UTC: its local date in any zone within 11 hours.
	if d := v.Docs; d == nil || d.LastTriage != "2026-12-20" || d.LastTriageRun != filepath.Base(last) {
		t.Errorf("docs = %+v; want the last completed run %s, ended 2026-12-20", d, filepath.Base(last))
	}
	if code, stdout, _ := invoke(t, "darwin", "arm64", w.vars, w.repo, "home"); code != 0 || !strings.Contains(stdout, "docs: 2 open documentation issues; last doc triage: 2026-12-20\n") {
		t.Errorf("home: exit %d\n%s\nwant the docs line", code, stdout)
	}

	// Without a docs label, the issues aren't counted, and Home says why.
	none := newHomeWorld(t)
	none.gh.On(t, "api", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: docIssues})
	if d := none.home(t).Docs; d == nil || d.OpenIssues != nil || d.Problem != "the profile names no docs label (github.docs_label)" || d.LastTriage != "never" {
		t.Errorf("docs = %+v; want no count, the missing docs label, and never triaged", d)
	}
	// With no journeys to cite either, Home doesn't read GitHub.
	bare := newHomeWorldWith(t, "# Demo — User journeys\n")
	bare.home(t)
	for _, c := range bare.gh.Calls(t) {
		if len(c.Args) > 0 && c.Args[0] == "api" {
			t.Errorf("gh %v ran; want no read with no journeys and no docs label", c.Args)
		}
	}
}
