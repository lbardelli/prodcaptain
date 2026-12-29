package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/runs"
)

// #320: the Run screen's header names the issue a run works on, from local
// files only: the title fetch.issue saved, else a milestone child's title
// from its milestone run's ledger, else the number alone, as for a run that
// blocked at preflight. A run without a single issue names none.
func TestRunHeaderIssue(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := func(id string) string { return filepath.Join(runs.RunsDir(home), "demo", id) }
	run := func(id, workflow, within string, params map[string]string) runs.Info {
		return runs.Info{Run: runs.Run{ID: id, Workflow: workflow, Project: "demo", Within: within, Params: params}, Dir: dir(id)}
	}
	for _, id := range []string{"fetched", "preflight", "m-1", "child", "child-fetched", "other"} {
		if err := os.MkdirAll(dir(id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, dir("fetched"), map[string]string{fetch.IssueFile: `{"number": 319, "title": "Recover runs blocked by dirty worktrees", "body": "", "url": "https://github.com/o/r/issues/319"}`})
	writeFiles(t, dir("child-fetched"), map[string]string{fetch.IssueFile: `{"number": 4, "title": "Saved title", "body": "", "url": "https://github.com/o/r/issues/4"}`})
	led := milestone.Ledger{V: 1, Items: []milestone.Item{{Issue: 4, Title: "From the milestone", State: milestone.StateMerged}}}
	if err := stateio.WriteJSONDurable(filepath.Join(dir("m-1"), milestone.LedgerFile), led); err != nil {
		t.Fatal(err)
	}
	parent := run("m-1", milestone.Workflow, "", map[string]string{"milestone": "v0.2"})
	all := []runs.Info{parent}
	for _, c := range []struct {
		name string
		info runs.Info
		want *runIssue
	}{
		{"the saved issue snapshot", run("fetched", "develop-issue", "", map[string]string{"issue": "319"}), &runIssue{Number: 319, Title: "Recover runs blocked by dirty worktrees"}},
		{"blocked before fetch.issue", run("preflight", "develop-issue", "", map[string]string{"issue": "#12"}), &runIssue{Number: 12}},
		{"a milestone child before fetch.issue", run("child", "develop-issue", "m-1", map[string]string{"issue": "4"}), &runIssue{Number: 4, Title: "From the milestone"}},
		{"a milestone child after fetch.issue", run("child-fetched", "develop-issue", "m-1", map[string]string{"issue": "4"}), &runIssue{Number: 4, Title: "Saved title"}},
		{"a child whose milestone run is gone", run("other", "develop-issue", "m-gone", map[string]string{"issue": "4"}), &runIssue{Number: 4}},
		{"the milestone run", parent, nil},
		{"a run with no issue parameter", run("other", "journey-builder", "", map[string]string{"setup": "false"}), nil},
		{"an empty issue parameter", run("other", "feature-intake", "", map[string]string{"issue": ""}), nil},
	} {
		got := issueOf(c.info, all)
		switch {
		case c.want == nil && got != nil:
			t.Errorf("%s: issue = %+v, want none", c.name, *got)
		case c.want != nil && got == nil:
			t.Errorf("%s: no issue, want %+v", c.name, *c.want)
		case c.want != nil && *got != *c.want:
			t.Errorf("%s: issue = %+v, want %+v", c.name, *got, *c.want)
		}
	}
}

// #320: the header's start time is the run's first start; a resume, which
// records another run_start, keeps it. A run whose driver hasn't started has
// none, and the header falls back to created_at.
func TestRunHeaderStartedAt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, audit.EventsFile)
	emit := func(events ...audit.Event) []byte {
		t.Helper()
		log, err := audit.NewLogger(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			log.Emit(e)
		}
		log.Close()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if got := startedAt(nil); got != "" {
		t.Errorf("no event log: started at %q, want none", got)
	}
	if got := startedAt(emit(audit.Event{Type: audit.EventWarning, Timestamp: "2026-12-29T08:25:00Z"})); got != "" {
		t.Errorf("a log with no run_start: started at %q, want none", got)
	}
	first := "2026-12-29T08:26:00Z"
	emit(audit.Event{Type: audit.EventRunStart, Timestamp: first, Data: map[string]any{"workflow_name": "develop-issue"}},
		audit.Event{Type: audit.EventStepEnd, Prefix: audit.BuildPrefix(nil, "claim"), Data: map[string]any{"outcome": "success"}})
	resumed := emit(audit.Event{Type: audit.EventRunStart, Timestamp: "2026-12-29T14:02:00Z", Data: map[string]any{"resumed": true, "resume_from": "implement"}})
	if got := startedAt(resumed); got != first {
		t.Errorf("after a resume: started at %q, want the first start %q", got, first)
	}
}

// #320: the graph `status <run> --json --graph` answers, which the Run
// screen's header reads, carries the run's first start, from the run's own
// event log, after a resume too; a run whose log records no start carries
// none.
func TestRunHeaderStartedAtInGraph(t *testing.T) {
	t.Parallel()
	w := newViewWorld(t)
	home := filepath.Join(w.vars["HOME"], ".prodcaptain")
	startedOf := func(name string) (string, bool) {
		t.Helper()
		d := decode(t, w.call(t, w.repo, "status", w.ids[name], "--graph"))
		var g map[string]json.RawMessage
		if d.Error != nil || json.Unmarshal(d.Result, &g) != nil {
			t.Fatalf("status %s --graph: %+v", name, d.Error)
		}
		raw, ok := g["started_at"]
		if !ok {
			return "", false
		}
		var at string
		if err := json.Unmarshal(raw, &at); err != nil {
			t.Fatalf("%s: started_at %s is not a string", name, raw)
		}
		return at, true
	}
	resumed, err := runs.Find(home, w.ids["stopped"])
	if err != nil {
		t.Fatal(err)
	}
	log, err := audit.NewLogger(filepath.Join(resumed, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	first := "2026-12-29T08:26:00Z"
	log.Emit(audit.Event{Type: audit.EventRunStart, Timestamp: first, Data: map[string]any{"workflow_name": "develop-issue"}})
	log.Emit(audit.Event{Type: audit.EventStepEnd, Prefix: audit.BuildPrefix(nil, "claim"), Data: map[string]any{"outcome": "success"}})
	log.Emit(audit.Event{Type: audit.EventRunStart, Timestamp: "2026-12-29T14:02:00Z", Data: map[string]any{"resumed": true, "resume_from": "implement"}})
	log.Close()
	if got, ok := startedOf("stopped"); got != first {
		t.Errorf("a resumed run: started_at %q (present %t), want the first start %q", got, ok, first)
	}
	// The failed run's log records its steps' ends but no run_start.
	failed, err := runs.Find(home, w.ids["failed"])
	if err != nil {
		t.Fatal(err)
	}
	logEnd(t, failed, nil, "claim", "success")
	if got, ok := startedOf("failed"); ok {
		t.Errorf("a run with no run_start: started_at %q, want none", got)
	}
}
