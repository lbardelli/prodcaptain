package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
)

// reportingHandoff is a done handoff that reports problems and criteria not
// confirmed, each given as a JSON list.
func reportingHandoff(problems, criteria string) string {
	return `{"status":"done","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` +
		`"guide_disposition":{"status":"not_needed","detail":"none"},"production_evidence":[],"release_checks_due":[],` +
		`"unfixed_problems":` + problems + `,"criteria_not_confirmed":` + criteria + `,"review":null}`
}

// answerWith writes the reviewer's answer: one finding, and the outcomes of
// the reported problems.
func (r *cycleRun) answerWith(t *testing.T, outcomes []map[string]any) {
	t.Helper()
	r.record(t, reviewAnswer, map[string]any{
		"reviewed": nil,
		"findings": []map[string]any{
			{"id": nil, "path": "a.txt", "line": 1, "severity": "low", "evidence": "e", "contract_ref": nil, "problem": "the log keeps the token", "remedy": "drop it"},
		},
		"assumptions": []map[string]any{}, "follow_ups": []string{}, "reported_problems": outcomes,
	})
}

// #289, J3.8 to J3.10: a problem the implementation or a remediation reports
// and doesn't fix goes to the next review, which makes it a finding or
// rejects it with a reason, and readiness waits for each one's outcome. The
// readiness comment lists each with its outcome, and the criteria not
// confirmed, which stay the run's result until an outcome is recorded.
func TestReportedProblemsGoToTheReviewAndReadinessWaits(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	writeFile(t, filepath.Join(r.in.RunDir, handoff.File),
		reportingHandoff(`["the copy follows a linked folder out of the worktree"]`, `["the app launches on a real Mac"]`))
	writeFile(t, filepath.Join(r.in.RunDir, fetch.IssueFile), `{"number": 7, "title": "t", "body": "", "url": "https://github.com/o/r/issues/7"}`)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.commit(t, "a.txt")
	r.verify(t, 1, "resolved", nil)
	r.ok(t, NextName, cycleN("1"))
	r.delivered(t, home)
	writeFile(t, filepath.Join(r.in.RunDir, RemediationHandoffFile(1)), reportingHandoff(`["the log keeps the token"]`, `[]`))

	// Readiness waits for an outcome of each. The pull request is open and
	// its checks passed, so its next action keeps the delivery (#326, J3.8):
	// a review of the pull request, whose review is the next one, never
	// abandon and re-run.
	refused := r.failed(t, ReadinessName, nil, "reported problems with no outcome from a review: P-1 (implementation), P-2 (remediation cycle 1)")
	if next, want := refused.Outcome.Next, "end this run with `prodcaptain abandon run-1`, then `prodcaptain run review-pr pr=12`: its review gives each one its outcome"; !strings.Contains(next, want) || strings.Contains(next, "rerun") {
		t.Errorf("next = %q, want it to say %q and no re-run", next, want)
	}
	// That review of the pull request, which is no re-run, receives each
	// problem the run left with no outcome: the run is the latest earlier one
	// on pull request #12. A run on another pull request receives none.
	for _, tc := range []struct {
		id     string
		pr     int
		wanted bool
	}{{"run-5", 12, true}, {"run-6", 13, false}} {
		dir := filepath.Join(filepath.Dir(r.in.RunDir), tc.id)
		writeFile(t, filepath.Join(dir, "run.json"), `{"id": "`+tc.id+`"}`)
		data, _ := json.Marshal(deliver.Ledger{Commits: []deliver.Commit{}, Comments: []deliver.Comment{}, PR: &deliver.PR{Number: tc.pr, URL: "u"}})
		writeFile(t, filepath.Join(dir, deliver.LedgerFile), string(data))
		s, err := gatherReported(dir)
		if err != nil {
			t.Fatal(err)
		}
		file, _, err := pendingInput(s)
		if got := err == nil && file != nil && strings.Contains(string(file.data), `"from": "run run-1, remediation cycle 1"`) &&
			strings.Contains(string(file.data), "the log keeps the token"); got != tc.wanted {
			t.Errorf("%s on PR #%d: the reviewer's %s holds run-1's problems: %v; want %v (%v)", tc.id, tc.pr, ReportedFile, got, tc.wanted, err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	// The re-run's review receives each problem the run left with no outcome.
	rerun := filepath.Join(filepath.Dir(r.in.RunDir), "run-2")
	writeFile(t, filepath.Join(rerun, "run.json"), `{"id": "run-2", "parent": "run-1"}`)
	s, err := gatherReported(rerun)
	if err != nil {
		t.Fatal(err)
	}
	file, note, err := pendingInput(s)
	if err != nil || file == nil {
		t.Fatalf("the re-run's reviewer gets no %s (%v)", ReportedFile, err)
	}
	for _, want := range []string{`"from": "run run-1, implementation"`, `"from": "run run-1, remediation cycle 1"`, "the log keeps the token"} {
		if !strings.Contains(string(file.data), want) {
			t.Errorf("the re-run's %s lacks %q:\n%s", ReportedFile, want, file.data)
		}
	}
	if !strings.Contains(note, "(P-1 P-2)") {
		t.Errorf("the re-run's note = %q, want it to ask for P-1 and P-2", note)
	}

	// A review receives them, and must give each an outcome.
	r.record(t, deliver.LedgerFile, deliver.Ledger{Commits: []deliver.Commit{}, Comments: []deliver.Comment{}, Base: "main"})
	in := r.ok(t, InputsName, map[string]string{"role": RoleReviewer})
	given := r.readInput(t, in.Captures["inputs"], ReportedFile)
	for _, want := range []string{`"P-1"`, "the copy follows a linked folder out of the worktree", `"P-2"`, "the log keeps the token", "remediation cycle 1"} {
		if !strings.Contains(given, want) {
			t.Errorf("the reviewer's %s lacks %q:\n%s", ReportedFile, want, given)
		}
	}
	if note := in.Captures["note"]; !strings.Contains(note, "(P-1 P-2)") {
		t.Errorf("note = %q, want it to ask for the outcomes of P-1 and P-2", note)
	}
	with := map[string]string{"base_sha": in.Captures["base_sha"], "head_sha": in.Captures["head_sha"]}
	r.answerWith(t, []map[string]any{{"id": "P-1", "outcome": "rejected", "reason": "the copy checks the link first"}})
	r.failed(t, BindName, with, "missing P-2")
	r.answerWith(t, []map[string]any{
		{"id": "P-1", "outcome": "rejected", "reason": "the copy checks the link first"},
		{"id": "P-2", "outcome": "finding", "reason": "the first finding"},
		{"id": "P-9", "outcome": "rejected", "reason": "no such problem"},
	})
	r.failed(t, BindName, with, "not asked P-9")
	r.answerWith(t, []map[string]any{
		{"id": "P-1", "outcome": "rejected", "reason": "the copy checks the link first"},
		{"id": "P-2", "outcome": "finding", "reason": "the first finding"},
	})
	r.ok(t, BindName, with)
	if s, err := gatherReported(r.in.RunDir); err != nil || len(s.pending()) != 0 {
		t.Errorf("pending after the review = %+v (%v), want none", s.pending(), err)
	}
	// A re-run of a run that left none with no outcome takes none up.
	later := filepath.Join(filepath.Dir(r.in.RunDir), "run-3")
	writeFile(t, filepath.Join(later, "run.json"), `{"id": "run-3", "parent": "run-1"}`)
	if s, err := gatherReported(later); err != nil || len(s.Problems) != 0 {
		t.Errorf("a re-run of a run with every outcome given takes up %+v (%v), want none", s.Problems, err)
	}

	// The new review's finding is rejected here; readiness then passes, and
	// its comment lists each problem with its outcome and the criteria not
	// confirmed.
	headSHA := in.Captures["head_sha"]
	r.record(t, DecisionsFile, map[string]any{"decisions": []map[string]any{
		{"finding_id": findingID(headSHA, 1), "decision": "rejected", "rationale": "minor", "invariant": "i", "narrowed_remedy": nil, "assumptions": []any{}, "follow_ups": []any{}},
	}})
	r.ok(t, SelectName, nil)
	r.delivered(t, home)
	comment := r.ok(t, ReadinessName, nil).Captures["comment"]
	for _, want := range []string{
		"### Reported problems\n- P-1 (implementation): the copy follows a linked folder out of the worktree: rejected: the copy checks the link first\n" +
			"- P-2 (remediation cycle 1): the log keeps the token: made a finding: the first finding\n",
		"### Criteria not confirmed\n",
		"- 1. the app launches on a real Mac: not confirmed\n",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("the readiness comment lacks %q:\n%s", want, comment)
		}
	}

	// The criteria stay the run's result until an outcome is recorded, in
	// the issue's record under the ProdCaptain home.
	c, ok, err := criteria.Read(home, "demo", 7)
	if err != nil || !ok || c.PR != 12 || c.Run != "run-1" || len(c.Open()) != 1 {
		t.Fatalf("%s = %+v (%v, %v), want criterion 1 open, of PR 12 and run-1", criteria.Path(home, "demo", 7), c, ok, err)
	}
	if c, err = criteria.SetOutcome(home, "demo", 7, "run-1", 1, criteria.Confirmed, "seen on a Mac"); err != nil || len(c.Open()) != 0 {
		t.Fatalf("SetOutcome = %+v, %v; want no criterion open", c, err)
	}
	// A readiness after the outcome keeps it.
	if comment := r.ok(t, ReadinessName, nil).Captures["comment"]; !strings.Contains(comment, "- 1. the app launches on a real Mac: confirmed (seen on a Mac)\n") {
		t.Errorf("the readiness comment after the outcome:\n%s", comment)
	}
	// The record is outside the run folder: deleting the run keeps it.
	if err := os.RemoveAll(r.in.RunDir); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := criteria.ForRun(home, "demo", 7, "run-1"); err != nil || !ok {
		t.Errorf("the record after the run folder is deleted: %v, %v; want it kept", ok, err)
	}
}

// A run with nothing reported says so, and its comment says none.
func TestNothingReported(t *testing.T) {
	r := newCycleRun(t, 2)
	if s, err := gatherReported(r.in.RunDir); err != nil || len(s.Problems) != 0 {
		t.Errorf("gathered %+v (%v), want nothing", s.Problems, err)
	}
	if _, err := os.Stat(filepath.Join(r.in.RunDir, ReportedFile)); !os.IsNotExist(err) {
		t.Errorf("%s: %v; want none written", ReportedFile, err)
	}
	text := whatWasNotDone(Reports{}, criteria.Record{})
	if !strings.Contains(text, "### Reported problems\nNone: no step reported a problem it didn't fix.\n") || !strings.Contains(text, "### Criteria not confirmed\nNone.\n") {
		t.Errorf("whatWasNotDone = %q", text)
	}
	var s Reports
	if json.Unmarshal([]byte(`{"problems":[]}`), &s) != nil || len(s.pending()) != 0 {
		t.Error("an empty record has a pending problem")
	}
}

// A problem a fix step reported that names an optional check found not run
// needs no review's outcome and is listed as not run; one that names a
// required check, a check that ran, or no check keeps waiting (#332).
func TestMarkNotRun(t *testing.T) {
	t.Parallel()
	s := Reports{Problems: []Reported{
		{ID: "P-1", From: "remediation cycle 1", Problem: "the check `gradle-build` could not download its wrapper"},
		{ID: "P-2", From: "remediation cycle 1", Problem: "the check gradle-build-extra failed"},
		{ID: "P-3", From: "remediation cycle 1", Problem: "the check unit failed to run"},
		{ID: "P-4", From: "remediation cycle 1", Problem: "the check ui-tests could not run"},
	}}
	s.markNotRun([]checks.Finding{
		{ID: "gradle-build", State: "not run", Detail: "no network", Optional: true},
		{ID: "unit", State: "not run", Detail: "tool missing"},
		{ID: "ui-tests", State: "pass", Optional: true},
	})
	var left []string
	for _, p := range s.pending() {
		left = append(left, p.ID)
	}
	if strings.Join(left, " ") != "P-2 P-3 P-4" {
		t.Errorf("pending problems %v; want only P-1 given its outcome", left)
	}
	if line := s.Problems[0].Line(); !strings.Contains(line, "not run, and holds nothing: optional check `gradle-build`: no network") {
		t.Errorf("the problem's line %q; want it shown as not run with the reason", line)
	}
}
