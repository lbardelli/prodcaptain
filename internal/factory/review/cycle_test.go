package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The review scenarios of OldFactory's t4-review-cli, with real git: a worktree whose
// HEAD the review was bound to, findings F1 (accepted, with a narrowed
// remedy) and F2 (rejected), and a run folder with this build's schemas
// snapshotted and the remediation budget pinned.

const (
	f1 = "F-1"
	f2 = "F-2"
)

type cycleRun struct {
	in       steps.Input
	worktree string
	reviewed string // the reviewed head
}

func newCycleRun(t *testing.T, budget int) *cycleRun {
	t.Helper()
	worktree, _ := gittest.Clone(t)
	runDir := filepath.Join(t.TempDir(), "run-1")
	snapshot := filepath.Join(runDir, stateio.SnapshotDir, "schemas")
	if err := os.MkdirAll(snapshot, 0o700); err != nil {
		t.Fatal(err)
	}
	shipped, err := fs.Glob(prodcaptain.Content, "schemas/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range shipped {
		data, err := fs.ReadFile(prodcaptain.Content, name)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(snapshot, filepath.Base(name)), string(data))
	}
	data, err := json.Marshal(runs.Run{ID: "run-1", Workflow: "review-pr", Project: "demo", Worktree: worktree})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(runDir, runs.RunFile), string(data))
	pins := profile.Pins{
		Roles: map[string]config.RolePin{
			"reviewer":    {Provider: "codex", Model: "gpt-5.5"},
			"challenger":  {Provider: "claude", Model: "claude-opus-5-5"},
			"implementer": {Provider: "claude", Model: "claude-opus-5-5"},
		},
		Budgets: map[string]int{"remediation": budget},
		Changes: []profile.PinChange{},
	}
	if err := profile.WritePins(runDir, pins); err != nil {
		t.Fatal(err)
	}
	r := &cycleRun{worktree: worktree, in: steps.Input{StepID: "review", ProjectRoot: worktree, WorkingDir: worktree, RunDir: runDir}}
	r.review(t, head(t, worktree))
	r.decide(t, "accepted", "rejected")
	return r
}

// review writes findings F1 and F2 of a review made at head.
func (r *cycleRun) review(t *testing.T, head string) {
	t.Helper()
	r.reviewed = head
	r.record(t, FindingsFile, map[string]any{
		"reviewed": map[string]string{"base_sha": r.reviewed, "head_sha": r.reviewed},
		"findings": []map[string]any{
			{"id": f1, "path": "a.txt", "line": 1, "severity": "high", "evidence": "e1", "contract_ref": nil, "problem": "p1", "remedy": "fix everything"},
			{"id": f2, "path": "b.txt", "line": 2, "severity": "low", "evidence": "e2", "contract_ref": nil, "problem": "p2", "remedy": "r2"},
		},
		"assumptions":       []map[string]any{{"text": "the review covers the CLI", "source": nil}},
		"follow_ups":        []string{"review the docs"},
		"reported_problems": []map[string]any{},
	})
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func head(t *testing.T, worktree string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "HEAD"))
}

// commit commits a change of each file, and returns the new head.
func (r *cycleRun) commit(t *testing.T, files ...string) string {
	t.Helper()
	for _, f := range files {
		writeFile(t, filepath.Join(r.worktree, f), f+" changed at "+head(t, r.worktree)+"\n")
		gittest.Git(t, r.worktree, "add", f)
	}
	gittest.Git(t, r.worktree, "commit", "-q", "-m", "change "+strings.Join(files, " "))
	return head(t, r.worktree)
}

// record writes a record into the run folder.
func (r *cycleRun) record(t *testing.T, name string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.in.RunDir, name), string(data))
}

// decide writes the decisions on F1 and F2.
func (r *cycleRun) decide(t *testing.T, d1, d2 string) {
	t.Helper()
	r.record(t, DecisionsFile, map[string]any{"decisions": []map[string]any{
		{"finding_id": f1, "decision": d1, "rationale": "real", "invariant": "a.txt holds", "narrowed_remedy": "fix only line 1",
			"assumptions": []map[string]any{{"text": "line 1 is the only site", "source": "docs/journeys.md#j3"}}, "follow_ups": []string{}},
		{"finding_id": f2, "decision": d2, "rationale": "outside the issue", "invariant": "b.txt holds", "narrowed_remedy": nil,
			"assumptions": []map[string]any{}, "follow_ups": []string{"look at b.txt"}},
	}})
}

// verify writes cycle n's verification at the worktree's HEAD, with F1's
// verdict, changed by edit.
func (r *cycleRun) verify(t *testing.T, n int, verdict string, edit func(map[string]any)) {
	t.Helper()
	v := map[string]any{
		"baseline_sha": r.reviewed, "head_sha": head(t, r.worktree),
		"results":           []map[string]any{{"finding_id": f1, "verdict": verdict, "evidence": "line 1 still breaks", "criterion": nil}},
		"rejected_acted_on": []string{}, "unexpected_changes": []map[string]any{}, "new_risks": []map[string]any{},
		"assumptions": []map[string]any{{"text": "cycle " + string(rune('0'+n)) + " checked line 1", "source": nil}},
		"follow_ups":  []string{},
	}
	if edit != nil {
		edit(v)
	}
	r.record(t, VerificationFile(n), v)
}

// run runs a registered review built-in.
func (r *cycleRun) run(t *testing.T, name string, with map[string]string) steps.Result {
	t.Helper()
	Register()
	fn, ok := steps.Lookup(name)
	if !ok {
		t.Fatalf("%s is not registered", name)
	}
	in := r.in
	in.With = with
	res, err := fn(context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func (r *cycleRun) ok(t *testing.T, name string, with map[string]string) steps.Result {
	t.Helper()
	res := r.run(t, name, with)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s %v = %+v, want ok", name, with, res.Outcome)
	}
	return res
}

func (r *cycleRun) failed(t *testing.T, name string, with map[string]string, reason string) steps.Result {
	t.Helper()
	res := r.run(t, name, with)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, reason) || res.Outcome.Next == "" {
		t.Fatalf("%s %v = %+v, want failed with %q and a next action", name, with, res.Outcome, reason)
	}
	return res
}

func (r *cycleRun) state(t *testing.T) Cycle {
	t.Helper()
	var c Cycle
	data, err := os.ReadFile(filepath.Join(r.in.RunDir, CycleFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// summaryAt reads a summary record of the run folder, checked against the
// summary schema.
func (r *cycleRun) summaryAt(t *testing.T, name string) Summary {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.in.RunDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(prodcaptain.Content, "summary", data); err != nil {
		t.Fatalf("%s is invalid: %v\n%s", name, err, data)
	}
	var s Summary
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func cycleN(n string) map[string]string { return map[string]string{"cycle": n} }

func TestReviewSelectBindsDecisionsToHead(t *testing.T) {
	r := newCycleRun(t, 2)
	res := r.ok(t, SelectName, nil)
	want := map[string]string{"accepted_count": "1", "rejected_count": "1", "accepted": f1, "forced": "", "budget": "2", "reviewed_head": r.reviewed, "independence": selection.Independent}
	if !reflect.DeepEqual(res.Captures, want) {
		t.Errorf("captures = %v, want %v", res.Captures, want)
	}
	c := r.state(t)
	if !slices.Equal(c.Accepted, []string{f1}) || !slices.Equal(c.Rejected, []string{f2}) || c.Budget != 2 || c.Reviewed.HeadSHA != r.reviewed {
		t.Errorf("review-cycle.json = %+v", c)
	}

	// A resume of the same review keeps the budget it started with.
	if err := profile.AppendPinChange(r.in.RunDir, profile.PinChange{Key: "budgets.remediation", To: "5"}); err != nil {
		t.Fatal(err)
	}
	if got := r.ok(t, SelectName, nil).Captures["budget"]; got != "2" {
		t.Errorf("budget after a resume = %s, want the 2 the review started with", got)
	}

	// Decisions changed after select are refused by every later step.
	r.decide(t, "accepted", "accepted")
	r.failed(t, PromptName, cycleN("1"), "changed after the accepted findings were selected")
	r.failed(t, NextName, cycleN("1"), "changed after the accepted findings were selected")
	r.failed(t, ReadinessName, nil, "changed after the accepted findings were selected")

	// A new review starts from the budget pinned now.
	if got := r.ok(t, SelectName, nil).Captures["budget"]; got != "5" {
		t.Errorf("budget of a new selection = %s, want 5", got)
	}

	// Findings replaced after select, here bound to another commit with the
	// same IDs, are refused by every later step until a new selection.
	reviewed := r.reviewed
	r.review(t, strings.Repeat("1", 40))
	r.failed(t, PromptName, cycleN("1"), FindingsFile+" changed after the accepted findings were selected")
	r.failed(t, NextName, cycleN("1"), FindingsFile+" changed after the accepted findings were selected")
	r.failed(t, ReadinessName, nil, FindingsFile+" changed after the accepted findings were selected")
	r.review(t, reviewed)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))

	// HEAD moved past the reviewed head: the findings are stale.
	r.commit(t, "a.txt")
	r.failed(t, SelectName, nil, "stale findings: HEAD moved")
}

// A new selection never counts an earlier selection's cycle evidence, nor
// the readiness and summary records made from it, even at the same commit
// with the same finding IDs. A resume of the same selection keeps them.
func TestReviewSelectDropsEarlierEvidence(t *testing.T) {
	r := newCycleRun(t, 2)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.record(t, RemediationFile(1), map[string]any{"cycle": 1, "addressed_ids": []string{f1}, "commit": r.reviewed, "checks_ref": "checks/x", "operator_actions": []string{}})
	writeFile(t, filepath.Join(r.in.RunDir, RemediationHandoffFile(1)),
		`{"status":"done","reason":null,"summary":"fixed","addressed_ids":["F-1"],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":["cover line 2"]}`)
	r.verify(t, 1, "resolved", nil)
	r.ok(t, SummaryName, nil)
	ready := r.summaryAt(t, SummaryFile)
	ready.Outcome = "ready"
	r.record(t, ReadinessFile, ready)
	evidence := []string{VerificationFile(1), RemediationFile(1), RemediationHandoffFile(1), ReadinessFile, SummaryFile}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(r.in.RunDir, name))
		return err == nil
	}

	r.ok(t, SelectName, nil)
	for _, name := range evidence {
		if !exists(name) {
			t.Errorf("a resume of the same selection removed %s", name)
		}
	}

	// F-1 is replaced by another problem: a new selection.
	var f map[string]any
	data, err := os.ReadFile(filepath.Join(r.in.RunDir, FindingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	f["findings"].([]any)[0].(map[string]any)["problem"] = "another problem"
	r.record(t, FindingsFile, f)
	r.ok(t, SelectName, nil)
	for _, name := range evidence {
		if exists(name) {
			t.Errorf("the new selection kept %s", name)
		}
	}
	if _, err := Read(r.in.RunDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the run's summary after a new selection: %v, want none", err)
	}
	res := r.ok(t, NextName, cycleN("1"))
	if res.Captures["done"] != "false" || res.Captures["unresolved"] != f1 {
		t.Errorf("cycle 1 of the new selection = %v, want %s unresolved", res.Captures, f1)
	}
	for _, x := range r.ok(t, SummaryName, nil).Output.(Summary).FollowUps {
		if x.Origin == fmt.Sprintf(RemediationOrigin, 1) {
			t.Errorf("the summary carries the earlier selection's note %+v", x)
		}
	}
}

func TestReviewSelectRefusesOtherDecisions(t *testing.T) {
	for name, edit := range map[string]func(*cycleRun, *testing.T){
		// The decision OldFactory's challenger could leave to the operator.
		"needs_human": func(r *cycleRun, t *testing.T) { r.decide(t, "accepted", "needs_human") },
		"deferred":    func(r *cycleRun, t *testing.T) { r.decide(t, "deferred", "rejected") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newCycleRun(t, 2)
			edit(r, t)
			res := r.failed(t, SelectName, nil, "neither accepted nor rejected")
			if !strings.Contains(res.Outcome.Reason, name) {
				t.Errorf("reason %q doesn't name the decision %q", res.Outcome.Reason, name)
			}
			if _, err := os.Stat(filepath.Join(r.in.RunDir, CycleFile)); err == nil {
				t.Error("select recorded a selection it refused")
			}
		})
	}

	t.Run("not every finding decided", func(t *testing.T) {
		r := newCycleRun(t, 2)
		r.record(t, DecisionsFile, map[string]any{"decisions": []map[string]any{
			{"finding_id": f1, "decision": "accepted", "rationale": "real", "invariant": "i", "narrowed_remedy": nil, "assumptions": []any{}, "follow_ups": []any{}},
		}})
		r.failed(t, SelectName, nil, "do not cover exactly the findings")
	})
	t.Run("no decisions", func(t *testing.T) {
		r := newCycleRun(t, 2)
		if err := os.Remove(filepath.Join(r.in.RunDir, DecisionsFile)); err != nil {
			t.Fatal(err)
		}
		r.failed(t, SelectName, nil, "no "+DecisionsFile)
	})
	t.Run("an unbound review", func(t *testing.T) {
		r := newCycleRun(t, 2)
		r.record(t, FindingsFile, map[string]any{"reviewed": nil, "findings": []any{}, "assumptions": []any{}, "follow_ups": []any{}, "reported_problems": []any{}})
		r.failed(t, SelectName, nil, "no bound review")
	})
}

// cite sets a field of F2, the finding the challenge rejects, in the bound
// review.
func (r *cycleRun) cite(t *testing.T, field, value string) {
	t.Helper()
	var f map[string]any
	data, err := os.ReadFile(filepath.Join(r.in.RunDir, FindingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	f["findings"].([]any)[1].(map[string]any)[field] = value
	r.record(t, FindingsFile, f)
}

// wantForced checks that select accepted F2, which the challenge rejected,
// as forced, or left it rejected; and that a forced F2 reaches the
// remediation with its own remedy and invariant, as no rejection narrows it.
func (r *cycleRun) wantForced(t *testing.T, forced bool) {
	t.Helper()
	res := r.ok(t, SelectName, nil)
	c := r.state(t)
	if !forced {
		if !slices.Equal(c.Accepted, []string{f1}) || !slices.Equal(c.Rejected, []string{f2}) || len(c.Forced) != 0 || res.Captures["forced"] != "" {
			t.Fatalf("review-cycle.json = %+v, captures %v; want %s rejected, nothing forced", c, res.Captures, f2)
		}
		return
	}
	if !slices.Equal(c.Accepted, []string{f1, f2}) || len(c.Rejected) != 0 || !slices.Equal(c.Forced, []string{f2}) {
		t.Fatalf("review-cycle.json = %+v; want %s accepted and forced", c, f2)
	}
	if want := map[string]string{"accepted": f1 + " " + f2, "forced": f2, "rejected_count": "0"}; res.Captures["accepted"] != want["accepted"] ||
		res.Captures["forced"] != want["forced"] || res.Captures["rejected_count"] != want["rejected_count"] {
		t.Errorf("captures = %v, want %v", res.Captures, want)
	}
	r.ok(t, PromptName, cycleN("1"))
	data, err := os.ReadFile(filepath.Join(r.worktree, InputRel("run-1", 1)))
	if err != nil {
		t.Fatal(err)
	}
	var input []RemediationInput
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	var f Findings
	if data, err = os.ReadFile(filepath.Join(r.in.RunDir, FindingsFile)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	remedy := f.Findings[1].Remedy
	if len(input) != 2 || input[1].ID != f2 || input[1].Remedy != remedy || input[1].Invariant != "b.txt holds" {
		t.Errorf("cycle 1 input = %+v, want %s with its own remedy %q and its invariant", input, f2, remedy)
	}
}

// OldFactory #127: a rejected finding that cites the architecture's Technology set is
// accepted by review.select, recorded as forced, and reaches the remediation
// with its own remedy. A section that only resembles it keeps the rejection.
// Blocking's table below covers the other citations.
func TestForcedAcceptTechnologySet(t *testing.T) {
	for _, tc := range []struct {
		ref    string
		forced bool
	}{
		{"docs/architecture.md#technology-set", true},
		{"docs/architecture.md#technology-sets", false},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			r := newCycleRun(t, 2)
			r.cite(t, "contract_ref", tc.ref)
			r.wantForced(t, tc.forced)
		})
	}
}

// OldFactory #127: a rejected finding that names a SEC-<n> is accepted the same way.
// Text that only resembles one keeps the rejection.
func TestForcedAcceptSEC(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		forced      bool
	}{
		{"a SEC-<n> in the problem", "the token reaches the log, against SEC-4", true},
		{"a longer word", "CODESEC-4 flags it", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCycleRun(t, 2)
			r.cite(t, "problem", tc.value)
			r.wantForced(t, tc.forced)
		})
	}
}

// OldFactory #127: what keeps a finding blocking: a contract_ref to the
// architecture's #technology-set or #security section, in any case, or a
// SEC-<n> in its contract_ref, problem or remedy. Text that only resembles
// one cites nothing.
func TestBlockingCitations(t *testing.T) {
	for _, tc := range []struct {
		name, field, value, want string
	}{
		{"the Technology set", "contract_ref", "docs/architecture.md#technology-set", "#technology-set"},
		{"the Technology set, in another case", "contract_ref", "docs/architecture.md#Technology-Set", "#technology-set"},
		{"a longer section", "contract_ref", "docs/architecture.md#technology-sets", ""},
		{"a journey step", "contract_ref", "docs/journeys.md#j3", ""},
		{"no section", "contract_ref", "docs/architecture.md", ""},
		{"the Security section", "contract_ref", "docs/architecture.md#security", "#security"},
		{"a SEC-<n> in the contract_ref", "contract_ref", "docs/2026-12-14-security.md SEC-7", "SEC-7"},
		{"a SEC-<n> in the problem", "problem", "the token reaches the log, against SEC-4", "SEC-4"},
		{"a SEC-<n> in the remedy", "remedy", "redact it, as SEC-12 requires", "SEC-12"},
		{"another section", "contract_ref", "docs/architecture.md#security-baseline", ""},
		{"a longer word", "problem", "CODESEC-4 flags it", ""},
		{"no number", "problem", "a SEC- prefix", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Finding{Problem: "p", Remedy: "r"}
			switch tc.field {
			case "contract_ref":
				f.ContractRef = &tc.value
			case "problem":
				f.Problem = tc.value
			case "remedy":
				f.Remedy = tc.value
			}
			if got := Blocking(f); got != tc.want {
				t.Errorf("Blocking(%s %q) = %q, want %q", tc.field, tc.value, got, tc.want)
			}
		})
	}
}

// OldFactory #127: readiness is refused while a blocking finding is unresolved, and
// the refusal names what it cites. Once resolved, the comment shows that it
// was accepted against the challenge. A selection that rejected one, as
// before #25, is refused.
func TestReadinessRefusesUnresolved(t *testing.T) {
	r := newCycleRun(t, 2)
	_, home := r.readyEnv(t)
	r.cite(t, "problem", "the key is logged, against SEC-3")
	r.ok(t, SelectName, nil)
	verdicts := func(f2Verdict string) func(map[string]any) {
		return func(v map[string]any) {
			v["results"] = []map[string]any{
				{"finding_id": f1, "verdict": "resolved", "evidence": "a.txt holds", "criterion": nil},
				{"finding_id": f2, "verdict": f2Verdict, "evidence": "b.txt still logs the key", "criterion": nil},
			}
		}
	}

	r.ok(t, PromptName, cycleN("1"))
	r.commit(t, "a.txt", "b.txt")
	r.verify(t, 1, "resolved", verdicts("unresolved"))
	r.ok(t, NextName, cycleN("1"))
	r.delivered(t, home)
	r.failed(t, ReadinessName, nil, "unresolved: "+f2+" (cites SEC-3)")

	r.ok(t, PromptName, cycleN("2"))
	r.commit(t, "b.txt")
	r.verify(t, 2, "resolved", verdicts("resolved"))
	r.ok(t, NextName, cycleN("2"))
	r.delivered(t, home)
	// The run has no handoff, as when it reviews a PR it did not deliver
	// (J4.3): the comment takes the user guide's disposition and the
	// production evidence from the PR body fetch.pr recorded, and says when
	// the body states none.
	writeFile(t, filepath.Join(r.in.RunDir, fetch.PRBodyFile),
		"Closes #7\r\n\r\n## Summary\r\nRedacts the key.\r\n\r\n## User guide\r\nnot_needed: no\r\ncommand changes\r\n\r\n## DB changes\r\nNone.\r\n")
	comment := r.ok(t, ReadinessName, nil).Captures["comment"]
	for _, want := range []string{
		"- F-2 (low, `b.txt:2`): the key is logged, against SEC-3: accepted although the challenge rejected it, as it cites SEC-3; resolved\n",
		"### User guide\n- PR body: not_needed: no command changes\n\n",
		"### Production evidence\n- PR body: not stated\n\n",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("the readiness comment lacks %q:\n%s", want, comment)
		}
	}
	// A delivered remediation adds its evidence after the PR body's, which
	// stays. With deliver.pr's marked block in the body, only the block is
	// read: the sections of an earlier description around it are not.
	r.record(t, RemediationFile(2), map[string]any{"cycle": 2, "addressed_ids": []string{f2}, "commit": head(t, r.worktree), "checks_ref": "checks/x", "operator_actions": []string{}})
	writeFile(t, filepath.Join(r.in.RunDir, RemediationHandoffFile(2)),
		`{"status":"done","reason":null,"summary":"redacted","addressed_ids":["F-2"],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],
  "guide_disposition":{"status":"not_needed","detail":"no flag changes"},"production_evidence":[{"requirement":"SEC-3","verification":"go-test TestRedacts","result":"the log holds no key"}],"release_checks_due":[]}`)
	writeFile(t, filepath.Join(r.in.RunDir, fetch.PRBodyFile),
		"## User guide\nupdated: an earlier guide\n\n## Production evidence\n- P1 stale: TestOld\n\n"+
			"<!-- prodcaptain:handoff -->\n## User guide\nupdated: Security: redaction\n\n## Production evidence\n- P8 redaction: TestRedacts (go-test)\n<!-- /prodcaptain:handoff -->\n\nOperator notes.\n")
	comment = r.ok(t, ReadinessName, nil).Captures["comment"]
	if want := "### User guide\n- PR body: updated: Security: redaction\n- remediation cycle 2: no change needed: no flag changes\n\n" +
		"### Production evidence\n- PR body: P8 redaction: TestRedacts (go-test)\n- remediation cycle 2: SEC-3: go-test TestRedacts: the log holds no key\n\n"; !strings.Contains(comment, want) {
		t.Errorf("the readiness comment lacks %q:\n%s", want, comment)
	}

	c := r.state(t)
	c.Accepted, c.Rejected, c.Forced = []string{f1}, []string{f2}, nil
	r.record(t, CycleFile, c)
	r.failed(t, ReadinessName, nil, f2+" cites SEC-3 and was not accepted")
}

func TestReviewPromptWritesOnlyAcceptedFindings(t *testing.T) {
	r := newCycleRun(t, 2)
	r.ok(t, SelectName, nil)
	res := r.ok(t, PromptName, map[string]string{"index": "0"}) // a loop's first index is cycle 1
	if res.Captures["cycle"] != "1" || res.Captures["accepted_count"] != "1" {
		t.Errorf("captures = %v, want cycle 1 with one accepted finding", res.Captures)
	}
	input := func(n int) []RemediationInput {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(r.worktree, InputRel("run-1", n)))
		if err != nil {
			t.Fatal(err)
		}
		var in []RemediationInput
		if err := json.Unmarshal(data, &in); err != nil {
			t.Fatal(err)
		}
		return in
	}
	one := 1
	want := RemediationInput{ID: f1, Path: "a.txt", Line: &one, Severity: "high", Problem: "p1", Remedy: "fix only line 1", Invariant: "a.txt holds"}
	if got := input(1); !reflect.DeepEqual(got, []RemediationInput{want}) {
		t.Errorf("cycle 1 input = %+v, want only F1 with its narrowed remedy: %+v", got, want)
	}

	// Cycle 2 starts where cycle 1's verification left HEAD, and carries its
	// verdict and evidence.
	r.commit(t, "a.txt")
	r.verify(t, 1, "unresolved", nil)
	// Cycle 2 starts only once review.next ended cycle 1.
	r.failed(t, PromptName, cycleN("2"), "records no end of cycle 1")
	r.ok(t, NextName, cycleN("1"))
	r.ok(t, PromptName, cycleN("2"))
	want.PreviousVerdict, want.PreviousEvidence = "unresolved", "line 1 still breaks"
	if got := input(2); !reflect.DeepEqual(got, []RemediationInput{want}) {
		t.Errorf("cycle 2 input = %+v, want %+v", got, want)
	}
	r.commit(t, "a.txt")
	r.failed(t, PromptName, cycleN("2"), "stale findings: HEAD moved")
}

// review.prompt checks the agents' run folder before it writes a cycle's
// input, as prompt.compose does: a file git tracks there, or a linked cycle
// folder, is refused and left untouched, and each refusal clears once its
// recovery is done.
func TestReviewPromptChecksTheRunFolder(t *testing.T) {
	r := newCycleRun(t, 2)
	r.ok(t, SelectName, nil)
	rel := InputRel("run-1", 1)
	path := filepath.Join(r.worktree, rel)

	writeFile(t, path, "tracked\n")
	gittest.Git(t, r.worktree, "add", "-f", rel)
	res := r.failed(t, PromptName, cycleN("1"), "git tracks "+rel+",")
	if !strings.Contains(res.Outcome.Next, "`git rm -r -f --cached -- .prodcaptain/runs/run-1`") {
		t.Errorf("next %q; want git rm --cached", res.Outcome.Next)
	}
	if got, _ := os.ReadFile(path); string(got) != "tracked\n" {
		t.Errorf("the tracked file is %q; want it untouched", got)
	}
	gittest.Git(t, r.worktree, "rm", "-r", "-f", "-q", "--cached", "--", ".prodcaptain/runs/run-1")
	r.ok(t, PromptName, cycleN("1"))

	// A cycle folder that links elsewhere gets nothing written through it.
	elsewhere := t.TempDir()
	cycleDir := filepath.Dir(path)
	if err := os.RemoveAll(cycleDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, cycleDir); err != nil {
		t.Fatal(err)
	}
	r.failed(t, PromptName, cycleN("1"), filepath.Dir(rel)+" is a symbolic link")
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Errorf("the link's target holds %v (%v); want nothing written there", entries, err)
	}
	if err := os.Remove(cycleDir); err != nil {
		t.Fatal(err)
	}
	r.ok(t, PromptName, cycleN("1"))
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the cycle's input: %v; want it written", err)
	}
}

// P17: exhaustion fails the run with a next action in the failed outcome.
// The step result and summary.json both record the unresolved finding IDs.
func TestRemediationBudgetExhausted(t *testing.T) {
	r := newCycleRun(t, 1)
	r.ok(t, SelectName, nil)
	r.ok(t, PromptName, cycleN("1"))
	r.commit(t, "a.txt")
	r.verify(t, 1, "unresolved", nil)
	res := r.failed(t, NextName, cycleN("1"), BudgetExhausted)
	failure, ok := res.Output.(Failure)
	if !ok || failure.Outcome != "failed" || !slices.Equal(failure.Unresolved, []string{f1}) || failure.Next != res.Outcome.Next {
		t.Errorf("output = %#v, want the failure with unresolved [%s] and the next action", res.Output, f1)
	}
	if res.Captures["done"] != "false" || res.Captures["unresolved"] != f1 {
		t.Errorf("captures = %v, want not done with %s unresolved, for the loop's break_if", res.Captures, f1)
	}
	s := r.summaryAt(t, SummaryFile)
	if s.Outcome != "failed" || s.Reason == nil || !strings.HasPrefix(*s.Reason, BudgetExhausted) || !slices.Equal(s.UnresolvedIDs, []string{f1}) {
		t.Errorf("summary = outcome %s, reason %v, unresolved %v; want failed, %s, [%s]", s.Outcome, s.Reason, s.UnresolvedIDs, BudgetExhausted, f1)
	}
	if c := r.state(t); c.Outcome == nil || *c.Outcome != "failed" {
		t.Errorf("review-cycle.json outcome = %v, want failed", c.Outcome)
	}
	// No cycle beyond the budget starts, and the run isn't ready.
	r.failed(t, PromptName, cycleN("2"), BudgetExhausted)
	r.failed(t, ReadinessName, nil, "the review cycle failed")

	// A budget of 0 with a finding accepted fails at once.
	zero := newCycleRun(t, 0)
	res = zero.failed(t, SelectName, nil, BudgetExhausted)
	if f := res.Output.(Failure); !slices.Equal(f.Unresolved, []string{f1}) {
		t.Errorf("budget 0: unresolved = %v, want [%s]", f.Unresolved, f1)
	}
}

func TestReviewNextStartsTheNextCycleWhileBudgetRemains(t *testing.T) {
	r := newCycleRun(t, 3)
	r.ok(t, SelectName, nil)

	// Cycle 1 leaves F1 unresolved: cycle 2 starts.
	r.ok(t, PromptName, cycleN("1"))
	r.commit(t, "a.txt")
	r.verify(t, 1, "unresolved", nil)
	res := r.ok(t, NextName, cycleN("1"))
	if want := map[string]string{"cycle": "1", "done": "false", "review": "false", "problems": "", "unresolved": f1, "unresolved_count": "1", "next_cycle": "2"}; !reflect.DeepEqual(res.Captures, want) {
		t.Errorf("cycle 1 captures = %v, want %v", res.Captures, want)
	}

	// Cycle 2 commits a remediation but has no verification: every accepted
	// finding stays unresolved, and cycle 3 starts at the head cycle 2 ended
	// at, not at cycle 1's verification.
	r.ok(t, PromptName, cycleN("2"))
	ended := r.commit(t, "a.txt")
	if got := r.ok(t, NextName, cycleN("2")).Captures["next_cycle"]; got != "3" {
		t.Errorf("next cycle after an unverified cycle 2 = %q, want 3", got)
	}
	if c := r.state(t); c.Cycles[len(c.Cycles)-1].Head != ended {
		t.Errorf("cycle 2 recorded %+v, want it to end at %s", c.Cycles, ended)
	}

	// Cycle 3 resolves F1: the cycle is done, though the budget is spent.
	r.ok(t, PromptName, cycleN("3"))
	r.commit(t, "a.txt")
	r.verify(t, 3, "resolved", nil)
	res = r.ok(t, NextName, cycleN("3"))
	if res.Captures["done"] != "true" || res.Captures["unresolved_count"] != "0" {
		t.Errorf("cycle 3 captures = %v, want done", res.Captures)
	}
	var counted []int
	for _, x := range r.state(t).Cycles {
		counted = append(counted, x.Cycle)
	}
	if !slices.Equal(counted, []int{1, 2, 3}) {
		t.Errorf("counted cycles = %v, want 1 2 3", counted)
	}

	// With nothing accepted, the cycle is done with no verification, and
	// no remediation cycle is recorded, whatever the budget, 0 included.
	for _, budget := range []int{2, 0} {
		none := newCycleRun(t, budget)
		none.decide(t, "rejected", "rejected")
		if got := none.ok(t, SelectName, nil).Captures["accepted_count"]; got != "0" {
			t.Errorf("budget %d: accepted_count = %s, want 0", budget, got)
		}
		if got := none.ok(t, NextName, cycleN("1")).Captures["done"]; got != "true" {
			t.Errorf("budget %d: done with nothing accepted = %s, want true", budget, got)
		}
		if c := none.state(t); len(c.Cycles) != 0 {
			t.Errorf("budget %d: recorded cycles %+v, want none", budget, c.Cycles)
		}
	}
}

// What another cycle can't fix fails the run at once, whatever the budget.
func TestReviewNextFailsWhatACycleCantFix(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       []string // files the remediation changes
		edit         func(map[string]any)
	}{
		// F1's verdict is resolved in each: only a verification of HEAD,
		// from the reviewed head, counts it.
		{"a rejected finding acted on", "rejected findings acted on: " + f2, []string{"a.txt"},
			func(v map[string]any) { v["rejected_acted_on"] = []string{f2} }},
		{"a new high-severity risk", "new high-severity risk: leaks the token", []string{"a.txt"},
			func(v map[string]any) {
				v["new_risks"] = []map[string]any{{"severity": "high", "description": "leaks the token", "path": nil}}
			}},
		{"an unexplained change", "unexplained change c.txt", []string{"a.txt", "c.txt"},
			func(v map[string]any) {
				v["unexpected_changes"] = []map[string]any{{"path": "c.txt", "explanation": " "}}
			}},
		{"a verification of another head", "is for 0000000000000000000000000000000000000000, not HEAD", []string{"a.txt"},
			func(v map[string]any) { v["head_sha"] = strings.Repeat("0", 40) }},
		{"a verification of another baseline", "is not the reviewed head", []string{"a.txt"},
			func(v map[string]any) { v["baseline_sha"] = strings.Repeat("0", 40) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCycleRun(t, 5)
			r.ok(t, SelectName, nil)
			r.ok(t, PromptName, cycleN("1"))
			r.commit(t, tc.change...)
			r.verify(t, 1, "resolved", tc.edit)
			res := r.failed(t, NextName, cycleN("1"), CycleFailed+": ")
			if !strings.Contains(res.Outcome.Reason, tc.reason) {
				t.Errorf("reason %q, want it to name %q", res.Outcome.Reason, tc.reason)
			}
			s := r.summaryAt(t, SummaryFile)
			if s.Outcome != "failed" || s.Reason == nil || !strings.Contains(*s.Reason, tc.reason) {
				t.Errorf("summary = %s, %v; want failed for %q", s.Outcome, s.Reason, tc.reason)
			}
			want := []string{}
			if strings.HasPrefix(tc.name, "a verification of another") {
				want = []string{f1}
			}
			if f := res.Output.(Failure); !slices.Equal(f.Unresolved, want) {
				t.Errorf("unresolved = %v, want %v", f.Unresolved, want)
			}
		})
	}

	// An explained change is no problem.
	r := newCycleRun(t, 5)
	r.ok(t, SelectName, nil)
	r.commit(t, "a.txt", "c.txt")
	r.verify(t, 1, "resolved", func(v map[string]any) {
		v["unexpected_changes"] = []map[string]any{{"path": "c.txt", "explanation": "the fix needs a helper"}}
	})
	if got := r.ok(t, NextName, cycleN("1")).Captures["done"]; got != "true" {
		t.Errorf("done = %s, want true", got)
	}
}

// readyEnv gives the run what review.readiness reads besides the review: a
// recording gh, which nothing may call, and the project's profile, with one
// required check. Its tests can't run in parallel.
func (r *cycleRun) readyEnv(t *testing.T) (*ghtest.Stub, string) {
	t.Helper()
	gh := ghtest.New(t)
	name, value, _ := strings.Cut(gh.Env(), "=")
	t.Setenv(name, value)
	home := t.TempDir()
	t.Setenv("PRODCAPTAIN_HOME", home)
	w, _ := json.Marshal(r.worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "inception",
  "context": {"docs": []}, "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 60},
  {"id": "lint", "command": "go tool staticcheck ./...", "required": false, "timeout_s": 60}]}`)
	return gh, home
}

// delivered records HEAD as pushed to PR #12, and go-test as passed on its
// tree.
func (r *cycleRun) delivered(t *testing.T, home string) {
	t.Helper()
	r.record(t, deliver.LedgerFile, deliver.Ledger{Commits: []deliver.Commit{}, Comments: []deliver.Comment{},
		Pushed: head(t, r.worktree), PR: &deliver.PR{Number: 12, URL: "https://github.com/o/r/pull/12"}})
	p, err := profile.Load(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(gittest.Git(t, r.worktree, "rev-parse", "HEAD^{tree}"))
	exit := 0
	r.record(t, filepath.Join(checks.CertDir, tree, "go-test.json"), checks.Result{ID: "go-test", Command: "go test ./...", Exit: &exit,
		Status: checks.StatusPass, HeadSHA: head(t, r.worktree), TreeSHA: tree, ProfileSHA256: p.CheckSHA256()})
	r.scanned(t, tree, checks.StatusPass, p.CheckSHA256())
}

// scanned records the secret scan on tree with status.
func (r *cycleRun) scanned(t *testing.T, tree, status, profileSHA string) {
	t.Helper()
	exit := 0
	if status != checks.StatusPass {
		exit = secretscan.ExitHits
	}
	r.record(t, filepath.Join(checks.CertDir, tree, secretscan.CheckID+".json"), checks.Result{ID: secretscan.CheckID, Command: secretscan.Command, Exit: &exit,
		Status: status, HeadSHA: head(t, r.worktree), TreeSHA: tree, ProfileSHA256: profileSHA})
}

// The readiness record: the head the operator approves, with the run's
// assumptions and follow-ups, each with its origin. The readiness comment
// shows them, with the check results, the findings, the delivery evidence and
// the independence. The review writes nothing to GitHub.
func TestReviewReadiness(t *testing.T) {
	r := newCycleRun(t, 2)
	gh, home := r.readyEnv(t)
	writeFile(t, filepath.Join(r.in.RunDir, handoff.File),
		`{"status":"done","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[{"text":"a claim lasts a day","source":null}],"follow_ups":["expire claims"],
  "guide_disposition":{"status":"updated","detail":"Runs: claims"},"production_evidence":[{"requirement":"P16","verification":"TestDevelopIssueSecondRunRefused","result":"PASS"}],
  "release_checks_due":[{"requirement":"P19","verification":"the lost-run-folder drill","timing":"end of Phase 2"}]}`)
	r.ok(t, SelectName, nil)

	r.failed(t, ReadinessName, nil, "no verification of the accepted findings")

	r.ok(t, PromptName, cycleN("1"))
	fixed := r.commit(t, "a.txt")
	r.record(t, RemediationFile(1), map[string]any{"cycle": 1, "addressed_ids": []string{f1}, "commit": fixed, "checks_ref": "checks/x", "operator_actions": []string{}})
	writeFile(t, filepath.Join(r.in.RunDir, RemediationHandoffFile(1)),
		`{"status":"done","reason":null,"summary":"fixed","addressed_ids":["F-1"],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":["cover line 2"]}`)
	r.verify(t, 1, "unresolved", nil)
	r.ok(t, NextName, cycleN("1"))
	r.failed(t, ReadinessName, nil, "unresolved: "+f1)

	r.ok(t, PromptName, cycleN("2"))
	r.commit(t, "a.txt")
	r.verify(t, 2, "resolved", nil)
	r.ok(t, NextName, cycleN("2"))

	// A cycle beyond the pinned budget is refused, even one that resolved
	// every finding, and nothing is recorded for it: cycle 2 stays the last
	// cycle, and the stray verification counts for nothing.
	r.verify(t, 3, "resolved", nil)
	r.failed(t, NextName, cycleN("3"), "cycle 3 is beyond the remediation budget of 2 cycles")
	var counted []int
	for _, x := range r.state(t).Cycles {
		counted = append(counted, x.Cycle)
	}
	if !slices.Equal(counted, []int{1, 2}) {
		t.Errorf("recorded cycles = %v, want 1 2", counted)
	}
	r.ok(t, NextName, cycleN("2"))
	// Readiness reads cycle 2's verification, never the stray cycle 3 one,
	// which now disagrees.
	r.verify(t, 3, "unresolved", nil)

	// A PR must be recorded, at HEAD: none recorded is no pass, and neither
	// is a branch pushed before the PR is opened.
	r.failed(t, ReadinessName, nil, "no PR is recorded")
	r.failed(t, ReadinessName, nil, "no head is recorded on the PR")
	ledger := deliver.Ledger{Commits: []deliver.Commit{}, Comments: []deliver.Comment{}, Pushed: head(t, r.worktree)}
	r.record(t, deliver.LedgerFile, ledger)
	r.failed(t, ReadinessName, nil, "no PR is recorded")
	ledger.Pushed, ledger.PR = fixed, &deliver.PR{Number: 12, URL: "https://github.com/o/r/pull/12"}
	r.record(t, deliver.LedgerFile, ledger)
	r.failed(t, ReadinessName, nil, "the head pushed to the PR, "+fixed+", is not HEAD")
	ledger.Pushed = head(t, r.worktree)
	r.record(t, deliver.LedgerFile, ledger)

	// HEAD's tree must be certified by the required checks, as checks.run
	// records them. A resume would read the same records, so the next action
	// is a rerun, which runs them again (#251), and names no internal step.
	missing := r.failed(t, ReadinessName, nil, "go-test missing")
	if next := missing.Outcome.Next; !strings.Contains(next, "`prodcaptain rerun "+r.in.RunID()+"`") || strings.Contains(next, "resume") ||
		strings.Contains(next+missing.Outcome.Reason, "checks.run") {
		t.Errorf("readiness = %+v; want a rerun as the next action, and no resume or internal step", missing.Outcome)
	}
	p, err := profile.Load(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	certify := func() {
		t.Helper()
		tree := strings.TrimSpace(gittest.Git(t, r.worktree, "rev-parse", "HEAD^{tree}"))
		exit := 0
		r.record(t, filepath.Join(checks.CertDir, tree, "go-test.json"), checks.Result{ID: "go-test", Command: "go test ./...", Exit: &exit,
			Status: checks.StatusPass, HeadSHA: head(t, r.worktree), TreeSHA: tree, ProfileSHA256: p.CheckSHA256()})
	}
	certify()
	// The secret scan is always required: readiness is refused while it is
	// missing or found a secret, and the step's next action, running the
	// checks again, clears it once it passes.
	tree := strings.TrimSpace(gittest.Git(t, r.worktree, "rev-parse", "HEAD^{tree}"))
	r.failed(t, ReadinessName, nil, "secret-scan missing")
	r.scanned(t, tree, checks.StatusFail, p.CheckSHA256())
	r.failed(t, ReadinessName, nil, "secret-scan failed (its status is FAIL)")
	r.scanned(t, tree, checks.StatusPass, p.CheckSHA256())
	// An optional check's record made under an earlier profile is no current
	// result: the comment shows it as stale, never as its recorded PASS.
	zero := 0
	r.record(t, filepath.Join(checks.CertDir, tree, "lint.json"), checks.Result{ID: "lint", Command: "go tool staticcheck ./...", Exit: &zero,
		Status: checks.StatusPass, HeadSHA: head(t, r.worktree), TreeSHA: tree, ProfileSHA256: strings.Repeat("0", 64)})

	res := r.ok(t, ReadinessName, nil)
	if res.Captures["outcome"] != "ready" || res.Captures["head_sha"] != ledger.Pushed || res.Captures["independence"] != selection.Independent {
		t.Errorf("captures = %v", res.Captures)
	}
	s := r.summaryAt(t, ReadinessFile)
	if s.Outcome != "ready" || s.PR == nil || s.PR.Number != 12 || s.Independence == nil || *s.Independence != selection.Independent {
		t.Errorf("readiness = outcome %s, pr %+v, independence %v", s.Outcome, s.PR, s.Independence)
	}
	wantRefs := []string{FindingsFile, DecisionsFile, selection.IndependenceFile, CycleFile, VerificationFile(1), VerificationFile(2), VerificationFile(3)}
	if !slices.Equal(s.FindingRefs, wantRefs) {
		t.Errorf("finding_refs = %v, want %v", s.FindingRefs, wantRefs)
	}
	// Cycle 2 delivered no remediation record, so its verification's notes
	// count for nothing.
	wantAssumptions := []Assumption{
		{Origin: HandoffOrigin, Text: "a claim lasts a day"},
		{Origin: ReviewOrigin, Text: "the review covers the CLI"},
		{Origin: f1, Text: "line 1 is the only site", Source: new("docs/journeys.md#j3")},
		{Origin: "verification cycle 1", Text: "cycle 1 checked line 1"},
	}
	wantFollowUps := []FollowUp{
		{Origin: HandoffOrigin, Text: "expire claims"},
		{Origin: ReviewOrigin, Text: "review the docs"},
		{Origin: f2, Text: "look at b.txt"},
		{Origin: "remediation cycle 1", Text: "cover line 2"},
	}
	if !reflect.DeepEqual(s.Assumptions, wantAssumptions) {
		t.Errorf("assumptions = %+v, want %+v", s.Assumptions, wantAssumptions)
	}
	if !reflect.DeepEqual(s.FollowUps, wantFollowUps) {
		t.Errorf("follow_ups = %+v, want %+v", s.FollowUps, wantFollowUps)
	}
	// The comment shows the head and the PR, the check results on its tree,
	// the findings, the handoff's delivery evidence and its assumption and
	// follow-up, each with its origin, and the independence. The remediation
	// that predates the evidence fields recorded no disposition.
	comment := res.Captures["comment"]
	for _, want := range []string{
		"Pull request #12 is ready at `" + ledger.Pushed + "`",
		// A record with no skipped tests beside it has them unknown (#289).
		"### Checks on the head tree `" + tree + "`\n- `go-test`: PASS; skipped tests unknown: its result has no record of them\n- `lint` (optional): stale (it ran under the profile with sha256 " + strings.Repeat("0", 64) + ", and the profile is now ",
		"\n- `secret-scan`: PASS\n",
		"- F-1 (high, `a.txt:1`): p1: accepted; resolved\n- F-2 (low, `b.txt:2`): p2: rejected\n",
		"### User guide\n- handoff: updated: Runs: claims\n- remediation cycle 1: not recorded\n",
		"### Production evidence\n- handoff: P16: TestDevelopIssueSecondRunRefused: PASS\n",
		"### Release checks due\n- handoff: P19: the lost-run-folder drill (due end of Phase 2)\n",
		"- handoff: a claim lasts a day (the documents are silent)\n",
		"- F-1: line 1 is the only site (source: docs/journeys.md#j3)\n",
		"- handoff: expire claims\n",
		"- remediation cycle 1: cover line 2\n",
		"### Independence\nindependent: different model families (reviewer codex gpt-5.5, family ",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("the readiness comment lacks %q:\n%s", want, comment)
		}
	}

	// With no finding accepted, HEAD must be the reviewed head: no
	// verification covers a later commit, even one pushed to the PR and
	// checked. A review of the new head clears it.
	r.review(t, head(t, r.worktree))
	r.decide(t, "rejected", "rejected")
	r.ok(t, SelectName, nil)
	moved := r.commit(t, "c.txt")
	ledger.Pushed = moved
	r.record(t, deliver.LedgerFile, ledger)
	certify()
	r.scanned(t, strings.TrimSpace(gittest.Git(t, r.worktree, "rev-parse", "HEAD^{tree}")), checks.StatusPass, p.CheckSHA256())
	r.failed(t, ReadinessName, nil, "HEAD "+moved+" is not the reviewed head")
	r.review(t, moved)
	r.ok(t, SelectName, nil)
	if got := r.ok(t, ReadinessName, nil).Captures["head_sha"]; got != moved {
		t.Errorf("ready at %s, want %s", got, moved)
	}

	if calls := gh.Calls(t); len(calls) != 0 {
		t.Errorf("the review ran gh: %+v", calls)
	}
}
