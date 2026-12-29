package review

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"prodcaptain"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/steps"
)

// #338, J3.8: a problem a fix round reports and doesn't fix gets its outcome
// in the same run. Once the accepted findings are resolved, review.next asks
// for a later review; a fresh reviewer gives each problem its outcome, a
// fresh challenger decides the findings it makes, and review.select adds the
// accepted ones for the next cycle, within the same budget. Each scenario
// runs the built-ins from the review to the end of the run, as the review
// cycle does.

// laterNext is review.next's input in a workflow that runs the later review.
func laterNext(n int) map[string]string {
	return map[string]string{"cycle": strconv.Itoa(n), LaterReviewKey: "true"}
}

// reportingRound is fix round n, whose prompt review.prompt wrote: it
// commits each file, reports problems it didn't fix, and is verified with
// each of the resolved IDs resolved. The ledger names main as the base
// branch, which the reviewer's range starts from.
func (r *cycleRun) reportingRound(t *testing.T, n int, home string, problems, resolved []string, files ...string) {
	t.Helper()
	r.round(t, n, home, nil, files...)
	list, err := json.Marshal(append([]string{}, problems...))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.in.RunDir, RemediationHandoffFile(n)), reportingHandoff(string(list), `[]`))
	l, err := deliver.ReadLedger(r.in.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	l.Base = "main"
	r.record(t, deliver.LedgerFile, l)
	var results [][3]string
	for _, id := range resolved {
		results = append(results, [3]string{id, Resolved, ""})
	}
	r.verdicts(t, n, results...)
}

// laterReview runs the later review after cycle n: the reviewer's inputs;
// its answer, with a finding for each {path, problem} and the outcomes;
// the binding, twice, as a resume after it would; the challenger's inputs;
// its decisions, one per finding in order; and the selection. It returns the
// reviewer's inputs, the IDs the findings were bound to and the selection's
// result.
func (r *cycleRun) laterReview(t *testing.T, n int, findings [][2]string, outcomes []map[string]any, decisions ...string) (steps.Result, []string, steps.Result) {
	t.Helper()
	ns := strconv.Itoa(n)
	in := r.ok(t, InputsName, map[string]string{"role": RoleReviewer, "cycle": ns})
	list := []map[string]any{}
	for _, f := range findings {
		list = append(list, map[string]any{"id": nil, "path": f[0], "line": 1, "severity": "high", "evidence": "e", "contract_ref": nil, "problem": f[1], "remedy": "fix: " + f[1]})
	}
	answer := "review-" + ns + ".json"
	r.record(t, filepath.Join(prompt.AnswersDir, answer), map[string]any{"reviewed": nil, "findings": list,
		"assumptions": []map[string]any{{"text": "the later review read the reported problems", "source": nil}}, "follow_ups": []string{}, "reported_problems": outcomes})
	bind := map[string]string{"answer": answer, "base_sha": in.Captures["base_sha"], "head_sha": in.Captures["head_sha"], "cycle": ns}
	r.ok(t, BindName, bind)
	bound, err := os.ReadFile(filepath.Join(r.in.RunDir, LaterFindingsFile(n)))
	if err != nil {
		t.Fatal(err)
	}
	// A resume runs the binding again once it recorded the outcomes: the same
	// review, with the same IDs.
	r.ok(t, BindName, bind)
	if again, err := os.ReadFile(filepath.Join(r.in.RunDir, LaterFindingsFile(n))); err != nil || string(again) != string(bound) {
		t.Fatalf("the binding run again wrote %s (%v); want it unchanged:\n%s", again, err, bound)
	}
	// A rewind to the later review runs review.next again first: until the
	// selection records the outcomes, it still asks for the later review.
	if got := r.ok(t, NextName, laterNext(n)).Captures; got["review"] != "true" {
		t.Fatalf("review.next run again after the later binding = %v; want the later review still asked for", got)
	}
	var f Findings
	if err := json.Unmarshal(bound, &f); err != nil {
		t.Fatal(err)
	}
	var ids []string
	ds := []map[string]any{}
	for i, x := range f.Findings {
		ids = append(ids, *x.ID)
		ds = append(ds, map[string]any{"finding_id": *x.ID, "decision": decisions[i], "rationale": "r", "invariant": "the problem stays fixed",
			"narrowed_remedy": nil, "assumptions": []any{}, "follow_ups": []any{}})
	}
	// The challenger decides the later review's findings only.
	ch := r.ok(t, InputsName, map[string]string{"role": RoleChallenger, "cycle": ns})
	if given := r.readInput(t, ch.Captures["inputs"], FindingsFile); strings.Contains(given, `"`+f1+`"`) || (len(ids) > 0 && !strings.Contains(given, ids[0])) {
		t.Errorf("the later challenger's findings.json:\n%s\nwant the later review's findings %v and no earlier one", given, ids)
	}
	r.record(t, LaterDecisionsFile(n), map[string]any{"decisions": ds})
	return in, ids, r.run(t, SelectName, cycleN(ns))
}

// The shipped review cycle runs the later review as the scenarios below run
// its built-ins: review.next asks for it, every later-review step runs only
// when review.next asks for one, later-bind binds the later reviewer's range
// for the cycle, the later challenge is the step CheckRewind knows, and the
// remediation loop ends when later-select accepts nothing.
func TestTheReviewCycleRunsTheLaterReview(t *testing.T) {
	t.Parallel()
	data, err := fs.ReadFile(prodcaptain.Content, "workflows/review-cycle-v1.0.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var wf model.Workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	index := func(list []model.Step, id string) int {
		t.Helper()
		for i := range list {
			if list[i].ID == id {
				return i
			}
		}
		t.Fatalf("the review cycle has no step %s", id)
		return -1
	}
	remediation := wf.Steps[index(wf.Steps, "remediation")].Steps
	next := remediation[index(remediation, "next")]
	if next.Builtin != NextName || next.With[LaterReviewKey] != "true" || next.Capture != "next" {
		t.Errorf("next = %s with %v, capture %q; want %s with %s \"true\", capture next", next.Builtin, next.With, next.Capture, NextName, LaterReviewKey)
	}
	first, last := index(remediation, "later-review-inputs"), index(remediation, "later-select")
	if first <= index(remediation, "next") || last <= first {
		t.Fatalf("the later review runs from step %d to %d of the loop; want it after next", first, last)
	}
	for _, s := range remediation[first : last+1] {
		if s.SkipIf != "{{next.review}} != true" {
			t.Errorf("%s skip_if = %q; want it to run only when review.next asks for the later review", s.ID, s.SkipIf)
		}
	}
	byID := map[string]model.Step{}
	for _, s := range remediation[first : last+1] {
		byID[s.ID] = s
	}
	in := byID["later-review-inputs"]
	if in.Builtin != InputsName || in.With["role"] != RoleReviewer || in.With["cycle"] != "{{cycle.cycle}}" || in.Capture != "laterin" {
		t.Errorf("later-review-inputs = %s with %v, capture %q; want %s of the reviewer for {{cycle.cycle}}, capture laterin", in.Builtin, in.With, in.Capture, InputsName)
	}
	bind := byID["later-bind"]
	want := map[string]string{"base_sha": "{{laterin.base_sha}}", "head_sha": "{{laterin.head_sha}}", "cycle": "{{cycle.cycle}}"}
	for k, v := range want {
		if bind.With[k] != v {
			t.Errorf("later-bind's with.%s = %q; want %q", k, bind.With[k], v)
		}
	}
	if bind.Builtin != BindName {
		t.Errorf("later-bind runs %s; want %s", bind.Builtin, BindName)
	}
	if ch, ok := byID[LaterChallengeStep]; !ok || ch.Agent != RoleChallenger {
		t.Errorf("the later review's challenge = %+v (%v); want the %s step %s", ch, ok, RoleChallenger, LaterChallengeStep)
	}
	sel := byID["later-select"]
	if sel.Builtin != SelectName || sel.With["cycle"] != "{{cycle.cycle}}" || sel.Capture != "later" || sel.BreakIf != "{{later.done}} == true" {
		t.Errorf("later-select = %s with %v, capture %q, break_if %q; want %s for {{cycle.cycle}}, capture later, break_if {{later.done}} == true",
			sel.Builtin, sel.With, sel.Capture, sel.BreakIf, SelectName)
	}
}

// readiness passes, and its comment holds each of want.
func (r *cycleRun) readyWith(t *testing.T, want ...string) {
	t.Helper()
	comment := r.ok(t, ReadinessName, nil).Captures["comment"]
	for _, w := range want {
		if !strings.Contains(comment, w) {
			t.Errorf("the readiness comment lacks %q:\n%s", w, comment)
		}
	}
}

// A late problem the later review rejects uses no cycle: with the budget of
// one cycle spent, the run goes on to readiness, whose comment lists the
// problem with its reason. A workflow pinned before #338 ends the cycle as
// it did, and readiness waits for the next run's review.
func TestALaterReviewRejectsAProblemWithNoCycleLeft(t *testing.T) {
	r := newCycleRun(t, 1)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.reportingRound(t, 1, home, []string{"lint fails in the sandbox"}, []string{f1}, "a.txt")

	if got := r.ok(t, NextName, cycleN("1")).Captures; got["done"] != "true" || got["review"] != "false" {
		t.Errorf("review.next of a workflow pinned before the later review = %v; want done, and no review", got)
	}
	r.failed(t, ReadinessName, nil, "reported problems with no outcome from a review: P-1 (remediation cycle 1)")

	got := r.ok(t, NextName, laterNext(1)).Captures
	if got["done"] != "false" || got["review"] != "true" || got["problems"] != "P-1" {
		t.Fatalf("review.next = %v; want not done, with a later review of P-1", got)
	}
	in, ids, sel := r.laterReview(t, 1, nil, []map[string]any{{"id": "P-1", "outcome": "rejected", "reason": "the sandbox has no network; the factory's run passes it"}})
	given := r.readInput(t, in.Captures["inputs"], ReportedFile)
	if !strings.Contains(given, `"P-1"`) || !strings.Contains(given, "lint fails in the sandbox") {
		t.Errorf("the later reviewer's %s:\n%s\nwant P-1", ReportedFile, given)
	}
	if note := in.Captures["note"]; !strings.Contains(note, "later review after fix round 1") || !strings.Contains(note, "(P-1)") {
		t.Errorf("the later reviewer's note = %q; want it to ask for P-1's outcome after fix round 1", note)
	}
	if sel.Outcome.Status != steps.StatusOK || sel.Captures["done"] != "true" || sel.Captures["accepted_count"] != "0" || len(ids) != 0 {
		t.Fatalf("the later selection = %+v, %v; want done, nothing accepted", sel.Outcome, sel.Captures)
	}
	if c := r.state(t); len(c.Cycles) != 1 || c.Budget != 1 || len(c.Later) != 1 || c.Outcome != nil {
		t.Errorf("the cycle state = %+v; want one cycle of the budget of 1, the later review, and no outcome", c)
	}
	r.readyWith(t, "- P-1 (remediation cycle 1): lint fails in the sandbox: rejected: the sandbox has no network; the factory's run passes it\n")
}

// #324's case: the later review makes the problem a finding, the challenge
// accepts it, and the next cycle fixes it and its verifier checks it with the
// earlier finding. Cycles count across the run. That cycle reports a second
// problem, which a second later review rejects; the run ends ready, and its
// result keeps every review, decision and outcome. A resume of the selection
// never makes it twice.
func TestALaterFindingIsFixedInTheNextCycle(t *testing.T) {
	r := newCycleRun(t, 3)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.reportingRound(t, 1, home, []string{"criteria can close an issue before its change reaches the base branch"}, []string{f1}, "a.txt")
	if got := r.ok(t, NextName, laterNext(1)).Captures; got["review"] != "true" {
		t.Fatalf("review.next = %v; want a later review", got)
	}
	_, ids, sel := r.laterReview(t, 1, [][2]string{{"c.txt", "criteria close the issue before the merge"}},
		[]map[string]any{{"id": "P-1", "outcome": "finding", "reason": "the later review's first finding"}}, Accepted)
	if sel.Outcome.Status != steps.StatusOK || sel.Captures["done"] != "false" || sel.Captures["accepted_count"] != "1" || len(ids) != 1 {
		t.Fatalf("the later selection = %+v, %v (%v); want one finding accepted, not done", sel.Outcome, sel.Captures, ids)
	}
	late := ids[0]
	// Run again, as on a resume, it reads back the selection it made.
	if again := r.ok(t, SelectName, cycleN("1")); again.Captures["accepted"] != late {
		t.Errorf("the later selection run again = %v; want %s", again.Captures, late)
	}
	c := r.state(t)
	if !slices.Equal(c.Accepted, []string{f1, late}) || !slices.Equal(c.Cycles[0].Unresolved, []string{late}) || c.Budget != 3 {
		t.Fatalf("the cycle state = %+v; want F-1 and %s accepted once, %s left to cycle 2, and the budget of 3 kept", c, late, late)
	}
	r.failed(t, BindName, map[string]string{"answer": "review-1.json", "base_sha": r.reviewed, "head_sha": head(t, r.worktree), "cycle": "1"}, "selected already")
	r.failed(t, ReadinessName, nil, "unresolved: "+late)

	// Cycle 2 fixes both: the new finding has no verdict yet, the earlier
	// one keeps its own.
	r.ok(t, PromptName, cycleN("2"))
	var input []RemediationInput
	data, err := os.ReadFile(filepath.Join(r.worktree, InputRel("run-1", 2)))
	if err != nil || json.Unmarshal(data, &input) != nil || len(input) != 2 {
		t.Fatalf("cycle 2's input = %s (%v); want F-1 and %s", data, err, late)
	}
	if input[0].ID != f1 || input[0].PreviousVerdict != Resolved || input[1].ID != late || input[1].PreviousVerdict != "" || input[1].Remedy != "fix: criteria close the issue before the merge" {
		t.Errorf("cycle 2's input = %+v; want F-1 resolved before, and %s with no verdict yet and its remedy", input, late)
	}
	r.reportingRound(t, 2, home, []string{"the comment names the wrong run"}, []string{f1, late}, "c.txt")

	// The second later review, of what cycle 2 reported.
	if got := r.ok(t, NextName, laterNext(2)).Captures; got["review"] != "true" || got["problems"] != "P-2" {
		t.Fatalf("review.next of cycle 2 = %v; want a later review of P-2", got)
	}
	_, _, sel = r.laterReview(t, 2, nil, []map[string]any{{"id": "P-2", "outcome": "rejected", "reason": "the comment names the run it was asked to"}})
	if sel.Captures["done"] != "true" {
		t.Fatalf("the second later selection = %v; want done", sel.Captures)
	}
	if c := r.state(t); len(c.Cycles) != 2 || len(c.Later) != 2 || c.Budget != 3 {
		t.Errorf("the cycle state = %+v; want 2 cycles of the budget of 3, and both later reviews", c)
	}
	r.readyWith(t,
		f1+" (high, `a.txt:1`): p1: accepted; resolved",
		late+" (high, `c.txt:1`): criteria close the issue before the merge: accepted; resolved",
		f2+" (low, `b.txt:2`): p2: rejected",
		"- P-1 (remediation cycle 1): criteria can close an issue before its change reaches the base branch: made a finding: the later review's first finding\n",
		"- P-2 (remediation cycle 2): the comment names the wrong run: rejected: the comment names the run it was asked to\n",
		"review after cycle 1: the later review read the reported problems")
	s := r.summaryAt(t, ReadinessFile)
	for _, ref := range []string{FindingsFile, LaterFindingsFile(1), LaterFindingsFile(2), LaterDecisionsFile(1), VerificationFile(2)} {
		if !slices.Contains(s.FindingRefs, ref) {
			t.Errorf("the readiness record's finding_refs %v lack %s", s.FindingRefs, ref)
		}
	}
}

// A reworded problem: the review gave the implementation's problem its
// outcome; the fix round reports the same in other words. The later reviewer
// gets the decided problem with its reason, and rejects the reworded one as
// decided, naming it.
func TestALaterReviewRejectsAProblemRewordedAfterItsOutcome(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	first := "the optional check lint fails: the sandbox has no network"
	writeFile(t, filepath.Join(r.in.RunDir, handoff.File), reportingHandoff(`["`+first+`"]`, `[]`))
	rejected := ProblemRejected
	r.record(t, ReportedFile, Reports{Problems: []Reported{{ID: "P-1", From: ImplementationOrigin, Problem: first, Outcome: &rejected, Reason: "an optional check its environment fails"}}})
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.reportingRound(t, 1, home, []string{"lint, an optional check, can't reach the network here"}, []string{f1}, "a.txt")
	if got := r.ok(t, NextName, laterNext(1)).Captures; got["problems"] != "P-2" {
		t.Fatalf("review.next = %v; want a later review of P-2 alone", got)
	}
	in, _, sel := r.laterReview(t, 1, nil, []map[string]any{{"id": "P-2", "outcome": "rejected", "reason": "already decided as P-1"}})
	if given := r.readInput(t, in.Captures["inputs"], ReportedFile); strings.Contains(given, `"P-1"`) || !strings.Contains(given, `"P-2"`) {
		t.Errorf("the later reviewer's %s:\n%s\nwant P-2 alone", ReportedFile, given)
	}
	decided := r.readInput(t, in.Captures["inputs"], DecidedFile)
	for _, want := range []string{`"P-1"`, first, `"rejected"`, "an optional check its environment fails"} {
		if !strings.Contains(decided, want) {
			t.Errorf("the later reviewer's %s lacks %q:\n%s", DecidedFile, want, decided)
		}
	}
	if note := in.Captures["note"]; !strings.Contains(note, DecidedFile) || !strings.Contains(note, "already decided") {
		t.Errorf("the later reviewer's note = %q; want it to say how a reworded problem is rejected", note)
	}
	if sel.Captures["done"] != "true" {
		t.Fatalf("the later selection = %v; want done", sel.Captures)
	}
	r.readyWith(t,
		"- P-1 (implementation): "+first+": rejected: an optional check its environment fails\n",
		"- P-2 (remediation cycle 1): lint, an optional check, can't reach the network here: rejected: already decided as P-1\n")
}

// J5.4 with the later review: a rewind to a challenge passes only at the
// head of the review that challenge reads. Once a later review is bound at
// the head cycle 1 ended on, the first challenge, which reads findings.json
// of the first review's head, is refused; the later challenge passes. A
// commit made after the later review refuses the later challenge too.
func TestCheckRewindOfTheLaterChallenge(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.reportingRound(t, 1, home, []string{"lint fails in the sandbox"}, []string{f1}, "a.txt")
	r.ok(t, NextName, laterNext(1))
	in, _, _ := r.laterReview(t, 1, nil, []map[string]any{{"id": "P-1", "outcome": "rejected", "reason": "the sandbox has no network"}})
	laterHead := in.Captures["head_sha"]
	if laterHead == r.reviewed {
		t.Fatalf("the later review is of the first review's head %s; want the head cycle 1 ended on", laterHead)
	}
	check := func(id string) error {
		return CheckRewind(context.Background(), r.in.RunDir, r.worktree, "run-1", &model.Step{ID: id, Agent: RoleChallenger})
	}
	if err := check("challenge"); err == nil || !strings.Contains(err.Error(), r.reviewed) || !strings.Contains(err.Error(), laterHead) {
		t.Errorf("CheckRewind(challenge) at the later review's head = %v; want a refusal naming the first review's head %s and HEAD %s", err, r.reviewed, laterHead)
	}
	if err := check(LaterChallengeStep); err != nil {
		t.Errorf("CheckRewind(%s) at the later review's head = %v; want nil", LaterChallengeStep, err)
	}
	moved := r.commit(t, "d.txt")
	if err := check(LaterChallengeStep); err == nil || !strings.Contains(err.Error(), laterHead) || !strings.Contains(err.Error(), moved) {
		t.Errorf("CheckRewind(%s) after a commit = %v; want a refusal naming the later review's head %s and HEAD %s", LaterChallengeStep, err, laterHead, moved)
	}
}

// A refused later review is made again with review-pr while the run's PR is
// open, never with a re-run of the whole delivery: the binding of an answer
// that leaves out a problem's outcome, decisions that don't cover the later
// findings, a later finding with an earlier review's ID, and a selected
// review whose outcomes can't be recorded. With no PR recorded, the run is
// run again.
func TestALaterReviewRefusalReviewsThePRAgain(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.reportingRound(t, 1, home, []string{"lint fails in the sandbox"}, []string{f1}, "a.txt")
	r.ok(t, NextName, laterNext(1))
	in := r.ok(t, InputsName, map[string]string{"role": RoleReviewer, "cycle": "1"})
	reviewPR := func(step string, res steps.Result) {
		t.Helper()
		if next := res.Outcome.Next; !strings.Contains(next, "prodcaptain run review-pr pr=12") || strings.Contains(next, "rerun") {
			t.Errorf("%s's refusal names %q; want review-pr of PR #12 and no rerun", step, next)
		}
	}
	answer := func(findings []map[string]any, outcomes []map[string]any) map[string]any {
		return map[string]any{"reviewed": nil, "findings": findings, "assumptions": []any{}, "follow_ups": []string{}, "reported_problems": outcomes}
	}
	r.record(t, filepath.Join(prompt.AnswersDir, "review-1.json"), answer([]map[string]any{}, []map[string]any{}))
	bind := map[string]string{"answer": "review-1.json", "base_sha": in.Captures["base_sha"], "head_sha": in.Captures["head_sha"], "cycle": "1"}
	reviewPR("later-bind", r.failed(t, BindName, bind, "missing P-1"))

	// The later review's own files, as a resume finds them: its findings and
	// its challenger's decisions.
	finding := func(id string) map[string]any {
		return map[string]any{"id": id, "path": "c.txt", "line": 1, "severity": "high", "evidence": "e", "contract_ref": nil, "problem": "p", "remedy": "r"}
	}
	bound := func(findings []map[string]any, outcomes []map[string]any, decided ...string) {
		t.Helper()
		doc := answer(findings, outcomes)
		doc["reviewed"] = map[string]string{"base_sha": in.Captures["base_sha"], "head_sha": in.Captures["head_sha"]}
		r.record(t, LaterFindingsFile(1), doc)
		ds := []map[string]any{}
		for _, id := range decided {
			ds = append(ds, map[string]any{"finding_id": id, "decision": Accepted, "rationale": "r", "invariant": "i",
				"narrowed_remedy": nil, "assumptions": []any{}, "follow_ups": []any{}})
		}
		r.record(t, LaterDecisionsFile(1), map[string]any{"decisions": ds})
	}
	rejected := []map[string]any{{"id": "P-1", "outcome": "rejected", "reason": "r"}}
	bound([]map[string]any{finding("F-later-1")}, rejected)
	reviewPR("later-select", r.failed(t, SelectName, cycleN("1"), "do not cover exactly the findings"))
	bound([]map[string]any{finding(f1)}, rejected, f1)
	reviewPR("later-select", r.failed(t, SelectName, cycleN("1"), "a finding an earlier review made"))
	bound([]map[string]any{}, []map[string]any{})
	reviewPR("later-select", r.failed(t, SelectName, cycleN("1"), "missing P-1"))

	// With no PR recorded, nothing reviews it again but the run's re-run.
	l, err := deliver.ReadLedger(r.in.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	l.PR = nil
	r.record(t, deliver.LedgerFile, l)
	if next := r.failed(t, SelectName, cycleN("1"), "missing P-1").Outcome.Next; !strings.Contains(next, "prodcaptain rerun run-1") {
		t.Errorf("the refusal with no PR names %q; want the run's rerun", next)
	}
}

// A later review that accepts a finding after the last cycle of the budget
// fails the run with remediation_budget_exhausted, naming it, and readiness
// refuses.
func TestALaterFindingWithNoCycleLeftExhaustsTheBudget(t *testing.T) {
	r := newCycleRun(t, 1)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.reportingRound(t, 1, home, []string{"criteria can close an issue early"}, []string{f1}, "a.txt")
	r.ok(t, NextName, laterNext(1))
	_, ids, sel := r.laterReview(t, 1, [][2]string{{"c.txt", "criteria close the issue early"}},
		[]map[string]any{{"id": "P-1", "outcome": "finding", "reason": "made a finding"}}, Accepted)
	if len(ids) != 1 || sel.Outcome.Status != steps.StatusFailed || !strings.Contains(sel.Outcome.Reason, BudgetExhausted) || !strings.Contains(sel.Outcome.Reason, ids[0]) {
		t.Fatalf("the later selection = %+v (%v); want failed with %s, naming the finding", sel.Outcome, ids, BudgetExhausted)
	}
	if s := r.summaryAt(t, SummaryFile); s.Outcome != "failed" || !slices.Equal(s.UnresolvedIDs, ids) {
		t.Errorf("the summary = %s, unresolved %v; want failed with %v", s.Outcome, s.UnresolvedIDs, ids)
	}
	r.failed(t, ReadinessName, nil, "the review cycle failed")
}
