package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
// docs label in every profile repository doc triage publishes to: github.repo,
// from Home's one read of GitHub, and each github.repos[]. A repository it
// couldn't read leaves no count, and says which. Without a docs label it says
// so, and reads nothing for it.
func TestHomeShowsLastTriageDate(t *testing.T) {
	t.Parallel()
	// The docs label as the profile spells it, trimmed and in any case, as
	// the publication's steps match it.
	const second = `, "docs_label": "docs ", "repos": [{"repo": "o/r"}, {"repo": "o/s"}]`
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	w := newHomeWorldOf(t, homeJourneysDoc, second)
	w.gh.On(t, "api --include --paginate repos/o/r/issues?state=all&per_page=100", page(docIssues))
	w.gh.On(t, "api --include --paginate repos/o/s/issues?state=all&per_page=100", page(`[{"number": 7, "title": "API", "body": "", "html_url": "https://github.com/o/s/issues/7", "state": "open", "labels": [{"name": "docs"}]}]`))
	v := w.home(t)
	if d := v.Docs; d == nil || d.LastTriage != "never" || d.LastTriageRun != "" || d.Label != "docs" || d.OpenIssues == nil || *d.OpenIssues != 3 || d.Problem != "" ||
		!slices.Equal(d.Cards, []string{"doc-triage"}) {
		t.Fatalf("docs = %+v; want never triaged, 3 open docs issues (2 in o/r, 1 in o/s), and the Doc triage card", d)
	}
	var reads []string
	for _, c := range w.gh.Calls(t) {
		if len(c.Args) > 0 && c.Args[0] == "api" {
			reads = append(reads, c.Args[len(c.Args)-1])
		}
	}
	if !slices.Equal(reads, []string{"repos/o/r/issues?state=all&per_page=100", "repos/o/s/issues?state=all&per_page=100"}) {
		t.Errorf("gh reads %q; want o/r once, shared with the citations, then o/s", reads)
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
	// The date is the end's in the machine's zone, as Home shows it.
	ended, err := time.Parse(time.RFC3339, "2026-12-20T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	date := ended.Local().Format(time.DateOnly)
	if d := v.Docs; d == nil || d.LastTriage != date || d.LastTriageRun != filepath.Base(last) {
		t.Errorf("docs = %+v; want the last completed run %s, ended %s", d, filepath.Base(last), date)
	}
	if code, stdout, _ := invoke(t, "darwin", "arm64", w.vars, w.repo, "home"); code != 0 || !strings.Contains(stdout, "docs: 3 open documentation issues; last doc triage: "+date+"\n") {
		t.Errorf("home: exit %d\n%s\nwant the docs line", code, stdout)
	}

	// A repository that couldn't be read leaves no count, and the problem
	// names it: the count never leaves one out.
	split := newHomeWorldOf(t, homeJourneysDoc, second)
	split.gh.On(t, "api --include --paginate repos/o/r/issues?state=all&per_page=100", page(docIssues))
	split.gh.On(t, "api --include --paginate repos/o/s/issues", ghtest.Reply{Header: ghtest.Head("404 Not Found"), Stdout: `{"message": "Not Found"}`, Code: 1})
	if d := split.home(t).Docs; d == nil || d.OpenIssues != nil || !strings.Contains(d.Problem, "gh could not read repos/o/s/issues") {
		t.Errorf("docs = %+v; want no count, and the problem naming o/s", d)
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
