package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// J3.10 and J5.7 (#289): a completed run whose criteria are not confirmed is
// listed under Waiting for you, and counted, with Record outcomes. `prodcaptain
// criteria` records an outcome, posts it on the issue as a comment found again
// by its marker, so a retry never posts it twice, and closes the issue once
// every criterion is confirmed; a criterion not met leaves it open. A GitHub
// failure keeps the outcome, and its next action, run again, posts it.
func TestCriteriaOutcomesWaitPostAndClose(t *testing.T) {
	t.Parallel()
	w := newHomeWorld(t)
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	dir := createRun(t, a, bfHome, "doc-triage", nil)
	id := filepath.Base(dir)
	writeFiles(t, dir, map[string]string{fetch.IssueFile: `{"number": 7, "title": "t", "body": "", "url": "https://github.com/o/r/issues/7"}`})
	endRun(t, dir, "2026-12-20T12:00:00Z", true)
	if _, err := criteria.Save(bfHome, "demo", "o/r", 7, 12, id, []string{"The app launches on a real Mac", "The menu opens"}); err != nil {
		t.Fatal(err)
	}

	// waiting is the run's row under Waiting for you, or nil; it checks that
	// the status bar's count and Home's list agree.
	waiting := func(v homeView) *runRow {
		t.Helper()
		var group *runGroup
		for i, g := range v.Sidebar.Groups {
			if g.ID == waitingGroup {
				group = &v.Sidebar.Groups[i]
			}
			if g.ID == "completed" && slices.ContainsFunc(g.Runs, func(r runRow) bool { return r.RunID == id && r.Waiting }) {
				t.Errorf("the run waiting for its outcomes is under Completed too")
			}
		}
		if v.Waiting != len(v.Runs.Waiting) {
			t.Errorf("the status bar counts %d, Home lists %d", v.Waiting, len(v.Runs.Waiting))
		}
		i := slices.IndexFunc(v.Runs.Waiting, func(r runRow) bool { return r.RunID == id })
		inGroup := group != nil && slices.ContainsFunc(group.Runs, func(r runRow) bool { return r.RunID == id })
		if (i >= 0) != inGroup {
			t.Errorf("Home lists the run as waiting: %v; the sidebar's group: %v", i >= 0, inGroup)
		}
		if i < 0 {
			return nil
		}
		return &v.Runs.Waiting[i]
	}
	row := waiting(w.home(t))
	if row == nil || !row.Waiting || row.DisplayStatus != displayCompleted || row.NextStep.Main == nil || row.NextStep.Main.ID != mainRecordOutcomes ||
		row.NextStep.Main.Label != "Record outcomes" || !strings.Contains(row.NextStep.Headline, "2 criteria are not confirmed") {
		t.Fatalf("Waiting for you = %+v; want the completed run, 2 criteria not confirmed, with Record outcomes", row)
	}

	page := func(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }
	const comments = "api --include --paginate repos/o/r/issues/7/comments"
	w.gh.On(t, "api --include --method POST repos/o/r/issues/7/comments", page(`{"id": 9}`))
	posts := func() []string {
		var out []string
		for _, c := range w.gh.Calls(t) {
			if slices.Contains(c.Args, "POST") {
				var body struct {
					Body string `json:"body"`
				}
				if err := json.Unmarshal([]byte(c.Stdin), &body); err != nil {
					t.Fatal(err)
				}
				out = append(out, body.Body)
			}
		}
		return out
	}
	closed := func() bool {
		return slices.ContainsFunc(w.gh.Calls(t), func(c ghtest.Call) bool { return strings.Join(c.Args, " ") == "issue close 7 --repo o/r" })
	}
	record := func(args ...string) doc {
		t.Helper()
		_, stdout, _ := invoke(t, "darwin", "arm64", w.vars, w.repo, append(append([]string{"criteria", id}, args...), "--json")...)
		return decode(t, stdout)
	}

	// GitHub fails: the outcome is kept, and the next action is the same
	// command, which then posts it.
	w.gh.Once(t, comments, ghtest.Reply{Header: ghtest.Head("502 Bad Gateway"), Stdout: `{"message": "bad gateway"}`, Code: 1})
	d := record("1", "not-met", "--note=fails on macOS 26")
	if d.Error == nil || d.Error.Kind != KindGitHubError || !strings.Contains(d.Error.Next, "`prodcaptain criteria "+id+" 1 not-met '--note=fails on macOS 26'` again") {
		t.Fatalf("criteria with GitHub failing = %+v; want github_error, with the same command as the next action", d.Error)
	}
	if r, _, err := criteria.Read(bfHome, "demo", 7); err != nil || r.Criteria[0].Outcome == nil || *r.Criteria[0].Outcome != criteria.NotMet || len(posts()) != 0 {
		t.Fatalf("after the failure: %+v, %v, %d posts; want not-met kept, nothing posted", r, err, len(posts()))
	}
	w.gh.Once(t, comments, page(`[]`))
	if d := record("1", "not-met", "--note=fails on macOS 26"); d.Error != nil {
		t.Fatalf("the retry: %+v", d.Error)
	}
	first := "<!-- prodcaptain-criterion:12:1:1 -->"
	if p := posts(); len(p) != 1 || !strings.HasPrefix(p[0], first+"\n") || !strings.Contains(p[0], "1. The app launches on a real Mac: not-met (fails on macOS 26)") {
		t.Fatalf("posted %q; want criterion 1's outcome once, with its marker", p)
	}
	// Again, with the comment on the issue: nothing is posted twice.
	posted := func(markers ...string) ghtest.Reply {
		var list []map[string]any
		for i, m := range markers {
			list = append(list, map[string]any{"id": i + 1, "body": m + "\nan outcome"})
		}
		data, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		return page(string(data))
	}
	w.gh.Once(t, comments, posted(first))
	if d := record("1", "not-met", "--note=fails on macOS 26"); d.Error != nil || len(posts()) != 1 || closed() {
		t.Fatalf("a second retry: %+v, %d posts, closed %v; want nothing new", d.Error, len(posts()), closed())
	}
	// A criterion not met keeps the issue open, and the run still waits for
	// criterion 2.
	if row := waiting(w.home(t)); row == nil || !strings.Contains(row.NextStep.Headline, "1 criterion is not confirmed") {
		t.Errorf("Waiting for you = %+v; want the run, 1 criterion not confirmed", row)
	}

	// Each confirmed: the issue closes once the last one is.
	w.gh.Once(t, comments, posted(first))
	if d := record("1", "confirmed"); d.Error != nil || len(posts()) != 2 || !strings.HasPrefix(posts()[1], "<!-- prodcaptain-criterion:12:1:2 -->\n") || closed() {
		t.Fatalf("criterion 1 confirmed: %+v, posts %q, closed %v; want its new outcome posted, the issue open", d.Error, posts(), closed())
	}
	w.gh.Once(t, comments, posted(first, "<!-- prodcaptain-criterion:12:1:2 -->"))
	w.gh.Once(t, "api --include repos/o/r/issues/7", page(`{"number": 7, "state": "open"}`))
	d = record("2", "confirmed")
	var result criteriaResult
	if d.Error != nil || json.Unmarshal(d.Result, &result) != nil || !result.IssueClosed || len(posts()) != 3 || !closed() ||
		!strings.Contains(posts()[2], "Every criterion is confirmed: the issue closes.") {
		t.Fatalf("criterion 2 confirmed: %+v, %s, posts %q, closed %v; want it posted and the issue closed", d.Error, d.Result, posts(), closed())
	}
	if row := waiting(w.home(t)); row != nil {
		t.Errorf("Waiting for you = %+v after every outcome; want the run no longer there", row)
	}
}

// J3.10, J3b.9 and J3b.11: confirming the last criterion of an issue whose
// change is only on a milestone's release-candidate branch leaves the issue
// open; once a promotion recorded it there, the same command closes it.
func TestCriteriaWaitForPromotion(t *testing.T) {
	t.Parallel()
	const rc = "RC/stage-6"
	w := newHomeWorld(t)
	bfHome := filepath.Join(w.vars["HOME"], ".prodcaptain")
	a := &app{env: env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return w.vars[k] }, dir: w.repo, content: prodcaptain.Content}}
	child := createRun(t, a, bfHome, "doc-triage", nil)
	id := filepath.Base(child)
	writeFiles(t, child, map[string]string{fetch.IssueFile: `{"number": 7, "title": "t", "body": "", "url": "https://github.com/o/r/issues/7"}`})
	endRun(t, child, "2026-12-20T12:00:00Z", true)
	if err := runs.WriteTarget(child, rc, "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := criteria.Save(bfHome, "demo", "o/r", 7, 12, id, []string{"The menu opens"}); err != nil {
		t.Fatal(err)
	}
	page := func(body string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: body} }
	w.gh.On(t, "api --include --paginate repos/o/r/issues/7/comments", page(`[]`))
	w.gh.On(t, "api --include --method POST repos/o/r/issues/7/comments", page(`{"id": 9}`))
	w.gh.On(t, "api --include repos/o/r/issues/7", page(`{"number": 7, "state": "open"}`))
	confirm := func() criteriaResult {
		t.Helper()
		_, stdout, _ := invoke(t, "darwin", "arm64", w.vars, w.repo, "criteria", id, "1", "confirmed", "--json")
		d := decode(t, stdout)
		var result criteriaResult
		if d.Error != nil || json.Unmarshal(d.Result, &result) != nil {
			t.Fatalf("criteria = %+v, %s", d.Error, d.Result)
		}
		return result
	}
	if confirm().IssueClosed || slices.ContainsFunc(w.gh.Calls(t), func(c ghtest.Call) bool { return c.Args[0] == "issue" }) {
		t.Error("the issue was closed before its promotion")
	}
	if !slices.ContainsFunc(w.gh.Calls(t), func(c ghtest.Call) bool { return strings.Contains(c.Stdin, "closes once "+rc+" is promoted") }) {
		t.Error("the comment doesn't say that the issue waits for the promotion")
	}

	ms := createRun(t, a, bfHome, milestone.Workflow, map[string]string{"milestone": "6"})
	led, err := json.Marshal(milestone.Ledger{V: 1, RC: &milestone.RC{Branch: rc, Base: "main"},
		Promotion: &milestone.Promotion{State: milestone.PromotionMerged, Open: []milestone.Waiting{{Issue: 7, PR: 12}}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, ms, map[string]string{milestone.LedgerFile: string(led)})
	if !confirm().IssueClosed {
		t.Error("the issue stays open after its promotion; want it closed")
	}
}
