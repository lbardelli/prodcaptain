package review

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/steps"
)

// A review finding that no file edit can fix (#326), from the review to
// readiness: a fix round that only corrects the description or proves a
// finding commits nothing and is verified at the head the checks passed on;
// evidence no step can produce, once the fix step and the verifier agree,
// becomes a criterion not confirmed; and a finding only the operator can fix
// parks the run until a resume checks it again.

// round records fix round n as the cycle delivers it: a commit of each file
// given (none for a round that changed no file), its validated handoff with
// review, HEAD pushed to PR #12 and checked, and its remediation record.
func (r *cycleRun) round(t *testing.T, n int, home string, review *handoff.Review, files ...string) {
	t.Helper()
	if len(files) > 0 {
		r.commit(t, files...)
	}
	r.record(t, RemediationHandoffFile(n), handoff.Handoff{Status: "done", Summary: "fix round", AddressedIDs: []string{}, DBChanges: []string{},
		OperatorActions: []string{}, Assumptions: []handoff.Assumption{}, FollowUps: []string{},
		GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded, Detail: "no guide change"}, Review: review})
	r.delivered(t, home)
	r.ok(t, RemediationName, cycleN(strconv.Itoa(n)))
}

// verdicts writes cycle n's verification with these results, each
// "<id> <verdict>[ <criterion>]".
func (r *cycleRun) verdicts(t *testing.T, n int, results ...[3]string) {
	t.Helper()
	r.verify(t, n, "resolved", func(v map[string]any) {
		var list []map[string]any
		for _, x := range results {
			var criterion any
			if x[2] != "" {
				criterion = x[2]
			}
			list = append(list, map[string]any{"finding_id": x[0], "verdict": x[1], "evidence": "checked " + x[0], "criterion": criterion})
		}
		v["results"] = list
	})
}

// delivers makes the run one of issue n, as develop-issue's fetch.issue does.
func (r *cycleRun) delivers(t *testing.T, n int) {
	t.Helper()
	writeFile(t, filepath.Join(r.in.RunDir, fetch.IssueFile), `{"number":`+strconv.Itoa(n)+`,"title":"Guide","body":"","url":"https://github.com/o/r/issues/1","labels":[]}`)
}

func emptyReview() *handoff.Review {
	return &handoff.Review{Proof: []handoff.Proof{}, MissingEvidence: []handoff.MissingEvidence{}, OperatorNeeded: []handoff.OperatorNeed{}}
}

// #87 and #289: the one accepted finding is about the description. The fix
// round gives the description and changes no file: no commit, the verifier
// gets the description as GitHub has it with the round's handoff, and the run
// is ready at the head the checks passed on.
func TestDescriptionOnlyRoundReachesReadiness(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	desc := emptyReview()
	text := "Lists all three mismatches the issue names."
	desc.Description = &text
	r.round(t, 1, home, desc)
	// What deliver.description recorded, as GitHub then had it.
	writeFile(t, filepath.Join(r.in.RunDir, fetch.PRBodyFile), "<!-- prodcaptain:handoff -->\n## Summary\n"+text+"\n<!-- /prodcaptain:handoff -->\n")

	res := r.ok(t, InputsName, map[string]string{"role": RoleVerifier, "cycle": "1"})
	inputs := res.Captures["inputs"]
	if body := r.readInput(t, inputs, fetch.PRBodyFile); !strings.Contains(body, text) {
		t.Errorf("the verifier's pr-body.md = %q; want the description as GitHub has it", body)
	}
	if fix := r.readInput(t, inputs, "fix-handoff.json"); !strings.Contains(fix, text) {
		t.Errorf("the verifier's fix-handoff.json = %q; want the round's description", fix)
	}
	if note := res.Captures["note"]; !strings.Contains(note, "pr-body.md") || !strings.Contains(note, "not_confirmable") {
		t.Errorf("the verifier's note = %q; want it to say how a description finding and not_confirmable are judged", note)
	}
	r.verify(t, 1, "resolved", nil)
	if got := r.ok(t, NextName, cycleN("1")).Captures["done"]; got != "true" {
		t.Fatalf("done = %s; want the description round to resolve the finding", got)
	}
	ready := r.ok(t, ReadinessName, nil)
	if got := ready.Captures["head_sha"]; got != r.reviewed {
		t.Errorf("ready at %s; want the reviewed head %s, as the round committed nothing", got, r.reviewed)
	}
}

// A closeout issue: its last finding needs only the result of a command. The
// fix round runs it, hands it off as proof and changes no file: the verifier
// decides, and the run is ready.
func TestProofOnlyRoundReachesReadiness(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	proof := emptyReview()
	proof.Proof = []handoff.Proof{{FindingID: f1, Evidence: "`make verify` printed: 12 pages current"}}
	r.round(t, 1, home, proof)
	r.verify(t, 1, "resolved", nil)
	if got := r.ok(t, NextName, cycleN("1")).Captures["done"]; got != "true" {
		t.Fatalf("done = %s; want the proof to resolve the finding", got)
	}
	r.ok(t, ReadinessName, nil)
}

// A round with no file change, no proof and no description resolves
// nothing, whatever the verifier says: the finding stays accepted, and the
// round counts within the budget.
func TestEmptyRoundResolvesNothing(t *testing.T) {
	for _, review := range []*handoff.Review{nil, emptyReview()} {
		r := newCycleRun(t, 1)
		_, home := r.readyEnv(t)
		r.ok(t, SelectName, nil)
		r.ok(t, PromptName, cycleN("1"))
		r.round(t, 1, home, review)
		r.verify(t, 1, "resolved", nil)
		res := r.failed(t, NextName, cycleN("1"), BudgetExhausted)
		if f := res.Output.(Failure); !slices.Equal(f.Unresolved, []string{f1}) {
			t.Errorf("review %+v: unresolved = %v; want [%s]", review, f.Unresolved, f1)
		}
		// The next action keeps the open pull request and its checks: it
		// reviews it again, and never re-runs the whole delivery.
		if next := res.Outcome.Next; !strings.Contains(next, "`prodcaptain run review-pr pr=12`") || strings.Contains(next, "rerun") {
			t.Errorf("next = %q; want a review of PR #12 again, and no re-run", next)
		}
	}
}

// A member guide's delivery: F1 is fixed by an edit; all that is left of F2 is a
// screenshot no step of the run can take. The fix step says so, and the
// verifier agrees and names the criterion: F2 becomes a criterion not
// confirmed, in the issue's record with its finding's ID and in the
// readiness comment, and the run is ready.
func TestEvidenceNoStepCanProduceBecomesACriterion(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.delivers(t, 538)
	r.decide(t, "accepted", "accepted")
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	missing := emptyReview()
	missing.MissingEvidence = []handoff.MissingEvidence{{FindingID: f2, Criterion: "each hint is seen on Android",
		Missing: "an Android screenshot of hint 3", Why: "no step of the run can start the Android emulator"}}
	r.round(t, 1, home, missing, "a.txt")
	criterion := "Each step of the guide is seen working on Android"
	r.verdicts(t, 1, [3]string{f1, Resolved}, [3]string{f2, NotConfirmable, criterion})
	if got := r.ok(t, NextName, cycleN("1")).Captures["done"]; got != "true" {
		t.Fatalf("done = %s; want F1 resolved and F2 left as a criterion not confirmed", got)
	}
	if c := r.state(t); len(c.Unconfirmed) != 1 || c.Unconfirmed[0].FindingID != f2 || c.Unconfirmed[0].Criterion != criterion {
		t.Errorf("unconfirmed = %+v; want F-2 with the verifier's criterion", c.Unconfirmed)
	}
	ready := r.ok(t, ReadinessName, nil)
	rec, ok, err := criteria.Read(home, "demo", 538)
	if err != nil || !ok || len(rec.Criteria) != 1 || rec.Criteria[0].Finding != f2 || rec.Criteria[0].Criterion != criterion || rec.PR != 12 {
		t.Fatalf("the issue's record = %+v (%v, %v); want F-2's criterion, open, of PR #12", rec, ok, err)
	}
	comment := ready.Captures["comment"]
	for _, want := range []string{"F-2 (low, `b.txt:2`): p2: accepted; left as a criterion not confirmed", "1. " + criterion + " (finding F-2): not confirmed", "names the issue as `Part of`"} {
		if !strings.Contains(comment, want) {
			t.Errorf("the readiness comment lacks %q:\n%s", want, comment)
		}
	}
}

// Neither the fix step nor the verifier decides it alone: a finding stays
// accepted when the verifier disagrees, when the fix step didn't say what is
// missing, and in a run that delivers no issue, whose record would keep the
// criterion.
func TestACriterionNeedsTheFixStepAndTheVerifier(t *testing.T) {
	missing := []handoff.MissingEvidence{{FindingID: f1, Criterion: "seen on iOS", Missing: "an iOS screenshot", Why: "no simulator"}}
	for _, tc := range []struct {
		name    string
		claims  []handoff.MissingEvidence
		verdict string
		issue   bool
	}{
		{"the verifier disagrees", missing, "unresolved", true},
		{"the verifier alone", []handoff.MissingEvidence{}, NotConfirmable, true},
		{"no issue", missing, NotConfirmable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCycleRun(t, 2)
			_, home := r.readyEnv(t)
			if tc.issue {
				r.delivers(t, 538)
			}
			r.ok(t, SelectName, nil)
			r.ok(t, PromptName, cycleN("1"))
			review := emptyReview()
			review.MissingEvidence = tc.claims
			// A proof keeps the round from resolving nothing for want of
			// any answer.
			review.Proof = []handoff.Proof{{FindingID: f1, Evidence: "ran it"}}
			r.round(t, 1, home, review)
			crit := ""
			if tc.verdict == NotConfirmable {
				crit = "Seen on iOS"
			}
			r.verdicts(t, 1, [3]string{f1, tc.verdict, crit})
			res := r.ok(t, NextName, cycleN("1"))
			if res.Captures["done"] != "false" || res.Captures["unresolved"] != f1 {
				t.Errorf("captures = %v; want F-1 still unresolved", res.Captures)
			}
			if c := r.state(t); len(c.Unconfirmed) != 0 {
				t.Errorf("unconfirmed = %+v; want none", c.Unconfirmed)
			}
		})
	}
}

// One accepted finding no step can fix, and that isn't such a criterion: the
// other is fixed, and the run parks naming the finding and what the operator
// has to do. A resume, even with the budget spent, checks it again in another
// fix round and goes on to readiness: no abandon, no re-run.
func TestAFindingOnlyTheOperatorCanFixParksTheRun(t *testing.T) {
	r := newCycleRun(t, 1)
	_, home := r.readyEnv(t)
	r.decide(t, "accepted", "accepted")
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	action := "grant the bot read access to the staging bucket"
	needs := emptyReview()
	needs.OperatorNeeded = []handoff.OperatorNeed{{FindingID: f2, Action: action}}
	r.round(t, 1, home, needs, "a.txt")
	r.verdicts(t, 1, [3]string{f1, Resolved}, [3]string{f2, "unresolved"})
	res := r.run(t, NextName, cycleN("1"))
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, f2) || !strings.Contains(res.Outcome.Reason, action) ||
		!strings.Contains(res.Outcome.Next, action) || !strings.Contains(res.Outcome.Next, "`prodcaptain resume run-1`") || strings.Contains(res.Outcome.Next, "abandon") {
		t.Fatalf("next = %+v; want the run parked naming F-2 and the action, then a resume", res.Outcome)
	}

	// The resume: cycle 2 starts beyond the budget of 1, with F2 to check.
	resumed := r.ok(t, NextName, cycleN("1"))
	if resumed.Captures["next_cycle"] != "2" || resumed.Captures["done"] != "false" {
		t.Fatalf("captures after the resume = %v; want cycle 2 next", resumed.Captures)
	}
	r.ok(t, PromptName, cycleN("2"))
	proof := emptyReview()
	proof.Proof = []handoff.Proof{{FindingID: f2, Evidence: "`aws s3 ls s3://staging` lists the bucket"}}
	r.round(t, 2, home, proof)
	r.verdicts(t, 2, [3]string{f1, Resolved}, [3]string{f2, Resolved})
	if got := r.ok(t, NextName, cycleN("2")).Captures["done"]; got != "true" {
		t.Fatalf("done = %s; want the operator's work checked and accepted", got)
	}
	r.ok(t, ReadinessName, nil)
	if _, err := os.Stat(filepath.Join(r.in.RunDir, SummaryFile)); err == nil {
		if s := r.summaryAt(t, SummaryFile); s.Outcome == "failed" {
			t.Errorf("summary = failed; want no failure recorded")
		}
	}
}

// Every refusal of a changed or moved review leads to review-pr of the open
// pull request, the first review's too, and never to abandon and re-run
// (J3.8, #326): HEAD moved before the select step or a fix round, or at the
// reviewer's binding, and decisions changed after the selection.
func TestAStaleReviewReviewsThePRAgain(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.delivered(t, home)
	reviewPR := func(step string, res steps.Result) {
		t.Helper()
		if next := res.Outcome.Next; !strings.Contains(next, "`prodcaptain run review-pr pr=12`") || strings.Contains(next, "rerun") {
			t.Errorf("%s's refusal names %q; want review-pr of PR #12 and no rerun", step, next)
		}
	}
	r.ok(t, SelectName, nil)
	decisions, err := os.ReadFile(filepath.Join(r.in.RunDir, DecisionsFile))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.in.RunDir, DecisionsFile), string(decisions)+"\n")
	reviewPR("the changed decisions", r.failed(t, PromptName, cycleN("1"), "changed after the accepted findings were selected"))
	writeFile(t, filepath.Join(r.in.RunDir, DecisionsFile), string(decisions))
	reviewed := r.reviewed
	r.commit(t, "moved.txt")
	reviewPR("select", r.failed(t, SelectName, nil, "stale findings: HEAD moved"))
	reviewPR("the fix prompt", r.failed(t, PromptName, cycleN("1"), "stale findings: HEAD moved"))
	reviewPR("bind", r.failed(t, BindName, map[string]string{"base_sha": reviewed, "head_sha": reviewed}, "is not "+reviewed))
}

// Evidence a registered check can produce is never moved to the criteria not
// confirmed: the verifier is given every registered check, one with no result
// included, beside the fix step's claim, with the rule that such evidence is
// not not_confirmable; and its refusal leaves the finding accepted, for the
// run to produce the evidence.
func TestEvidenceARegisteredCheckCanProduceStays(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.delivers(t, 538)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	claim := emptyReview()
	claim.MissingEvidence = []handoff.MissingEvidence{{FindingID: f1, Criterion: "lint is clean", Missing: "the result of lint", Why: "it didn't run"}}
	r.round(t, 1, home, claim, "a.txt")
	res := r.ok(t, InputsName, map[string]string{"role": RoleVerifier, "cycle": "1"})
	if table := r.readInput(t, res.Captures["inputs"], "checks.json"); !strings.Contains(table, `"lint"`) {
		t.Errorf("the verifier's checks.json = %s; want the registered lint, which has no result", table)
	}
	if fix := r.readInput(t, res.Captures["inputs"], "fix-handoff.json"); !strings.Contains(fix, "the result of lint") {
		t.Errorf("the verifier's fix-handoff.json = %s; want the claim", fix)
	}
	if note := res.Captures["note"]; !strings.Contains(note, "no step of the run, a registered check of checks.json included, can produce the evidence") {
		t.Errorf("the verifier's note = %q; want the rule on registered checks", note)
	}
	r.verdicts(t, 1, [3]string{f1, "unresolved"})
	if next := r.ok(t, NextName, cycleN("1")); next.Captures["done"] != "false" || next.Captures["unresolved"] != f1 {
		t.Errorf("captures = %v; want F-1 still accepted", next.Captures)
	}
	if c := r.state(t); len(c.Unconfirmed) != 0 {
		t.Errorf("unconfirmed = %+v; want none", c.Unconfirmed)
	}
}

// R4-1, ADR-003 (#68): the note of the criteria recorded before the
// implementation is a capture of review.prompt@2 only; review.prompt, which
// the shipped snapshots use, keeps its captures.
func TestPromptCapturesTheNoteAsVersion2Only(t *testing.T) {
	r := newCycleRun(t, 2)
	r.decide(t, "accepted", "accepted")
	r.ok(t, SelectName, nil)
	found := criteria.Commands{Checked: true, Criteria: []criteria.Unrunnable{{Criterion: "The DB test passes.", Command: "make db", Reason: "No check runs it."}}}
	if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, criteria.CommandsFile), found); err != nil {
		t.Fatal(err)
	}
	if note, ok := r.ok(t, PromptName, cycleN("1")).Captures["note"]; ok {
		t.Errorf("review.prompt captures note %q; want none", note)
	}
	if note := r.ok(t, Prompt2Name, cycleN("1")).Captures["note"]; !strings.Contains(note, "- "+found.Criteria[0].Line()) {
		t.Errorf("review.prompt@2 captures note %q; want the recorded criterion", note)
	}
}
