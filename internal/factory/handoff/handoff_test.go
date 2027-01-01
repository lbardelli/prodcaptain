package handoff

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/steps"
)

// setup is a worktree and a run folder, each in its own temporary folder, and
// the handoff the agent wrote, unless doc is empty. The run's snapshot holds
// the handoff schema this build ships, as runs.Create snapshots it.
func setup(t *testing.T, doc string) steps.Input {
	t.Helper()
	worktree := t.TempDir()
	runDir := filepath.Join(t.TempDir(), "run-1")
	schemas := filepath.Join(runDir, stateio.SnapshotDir, "schemas")
	if err := os.MkdirAll(schemas, 0o700); err != nil {
		t.Fatal(err)
	}
	shipped, err := fs.ReadFile(prodcaptain.Content, "schemas/handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(schemas, "handoff.json"), shipped, 0o600); err != nil {
		t.Fatal(err)
	}
	if doc != "" {
		path := filepath.Join(worktree, Rel("run-1"))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return steps.Input{StepID: "handoff", ProjectRoot: worktree, WorkingDir: worktree, RunDir: runDir}
}

// evidence is a handoff's delivery evidence fields, after its follow-ups.
const evidence = `"guide_disposition":{"status":"not_needed","detail":"no user-facing change"},"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null`

const (
	done    = `{"status":"done","reason":null,"summary":"go test: PASS","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}`
	blocked = `{"status":"blocked","reason":"unapproved contract change: docs/brief.md","summary":"stopped","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],"guide_disposition":null,"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null}`
	// outOfSet is how develop-gh and implement-cr stop on a technology outside
	// the architecture's technology set.
	outOfSet = `{"status":"blocked","reason":"out-of-set technology: Redis","summary":"the cache needs Redis","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],"guide_disposition":null,"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null}`
)

// Discard leaves no handoff for handoff.validate to find. One it can't remove
// is an error, whose recovery step clears it.
func TestHandoffDiscard(t *testing.T) {
	in := setup(t, done)
	path := filepath.Join(in.ProjectRoot, Rel("run-1"))
	for _, state := range []string{"with a handoff", "with none"} {
		if err := Discard(in.ProjectRoot, "run-1"); err != nil {
			t.Fatalf("Discard %s: %v", state, err)
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("Discard %s left %s (%v)", state, path, err)
		}
	}

	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := Discard(in.ProjectRoot, "run-1")
	if err == nil || !strings.Contains(err.Error(), "remove "+Rel("run-1")+" from the worktree, then `prodcaptain resume run-1`") {
		t.Fatalf("Discard of a folder = %v, want an error with the recovery step", err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := Discard(in.ProjectRoot, "run-1"); err != nil {
		t.Fatalf("Discard after the recovery step: %v", err)
	}
}

func TestHandoffValidate(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		status    steps.Status
		reason    string // in the outcome's reason
		copied    bool
	}{
		{"done", done, steps.StatusOK, "", true},
		{"blocked parks the run", blocked, steps.StatusBlocked, "unapproved contract change: docs/brief.md", true},
		{"an out-of-set technology parks the run", outOfSet, steps.StatusBlocked, "out-of-set technology: Redis", true},
		{"done without the guide's disposition", strings.Replace(done, `{"status":"not_needed","detail":"no user-facing change"}`, "null", 1), steps.StatusFailed, "$.guide_disposition", false},
		{"missing", "", steps.StatusFailed, "wrote no handoff", false},
		{"not JSON", "{", steps.StatusFailed, "is invalid: not a JSON document", false},
		{"text after the JSON", done + " done", steps.StatusFailed, "is invalid: not a JSON document", false},
		{"blank", "\n", steps.StatusFailed, "is invalid: not a JSON document", false},
		{"a repeated key of the wrong type", `{"status":1,` + done[1:], steps.StatusFailed, "is invalid", false},
		{"schema fault", `{"status":"finished","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}`, steps.StatusFailed, "$.status", false},
		{"done with a reason", `{"status":"done","reason":"r","summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}`, steps.StatusFailed, "$.reason", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setup(t, tc.doc)
			res, err := validate(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome.Status != tc.status || !strings.Contains(res.Outcome.Reason, tc.reason) {
				t.Fatalf("outcome = %+v, want %s with %q", res.Outcome, tc.status, tc.reason)
			}
			if res.Outcome.Status != steps.StatusOK {
				// The run holds the worktree's claim: a rerun alone would be
				// parked behind it, so the run is abandoned first.
				next := res.Outcome.Next
				if !strings.Contains(next, "`prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`") {
					t.Errorf("next = %q, want abandon, then rerun", next)
				}
				// A missing or invalid handoff can also be fixed in place; a
				// blocked one would be read again as blocked on resume.
				resume := "write a valid handoff at " + Rel("run-1") + ", then `prodcaptain resume run-1`"
				if fixable := res.Outcome.Status == steps.StatusFailed; strings.Contains(next, resume) != fixable {
					t.Errorf("next = %q, offers %q: %v, want %v", next, resume, !fixable, fixable)
				}
			}
			copied, err := os.ReadFile(filepath.Join(in.RunDir, File))
			if tc.copied != (err == nil) {
				t.Fatalf("copied into the run folder = %v, want %v", err == nil, tc.copied)
			}
			if tc.copied && string(copied) != tc.doc {
				t.Errorf("the run's handoff = %s, want %s", copied, tc.doc)
			}
			if tc.copied && res.Captures["status"] == "" {
				t.Errorf("captures = %v, want the status", res.Captures)
			}
			if res.Outcome.Status == steps.StatusFailed {
				// Following the next action: a valid handoff, then the step
				// again, as a resume runs it.
				path := filepath.Join(in.ProjectRoot, Rel("run-1"))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(done), 0o600); err != nil {
					t.Fatal(err)
				}
				if again, err := validate(context.Background(), in); err != nil || again.Outcome.Status != steps.StatusOK {
					t.Fatalf("handoff.validate after the fix = %+v, %v; want ok", again.Outcome, err)
				}
			}
		})
	}
}

func TestHandoffValidateTakesAPathInsideTheWorktree(t *testing.T) {
	in := setup(t, "")
	if err := os.WriteFile(filepath.Join(in.ProjectRoot, "out.json"), []byte(done), 0o600); err != nil {
		t.Fatal(err)
	}
	in.With = map[string]string{"path": "out.json"}
	if res, err := validate(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("handoff.validate = %+v, %v; want ok", res.Outcome, err)
	}
	in.With = map[string]string{"path": "../out.json"}
	if _, err := validate(context.Background(), in); err == nil {
		t.Fatal("handoff.validate read a handoff outside the worktree")
	}
}

// A remediation's handoff is recorded where with.record says, and never
// replaces the implementation's; a record outside the run folder is refused.
func TestHandoffValidateRecordsWhereTold(t *testing.T) {
	in := setup(t, done)
	in.With = map[string]string{"record": "remediate-1/handoff.json"}
	if res, err := validate(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("handoff.validate = %+v, %v; want ok", res.Outcome, err)
	}
	if got, err := os.ReadFile(filepath.Join(in.RunDir, "remediate-1", File)); err != nil || string(got) != done {
		t.Errorf("the remediation's record = %q (%v), want the handoff", got, err)
	}
	if _, err := os.Stat(filepath.Join(in.RunDir, File)); !os.IsNotExist(err) {
		t.Errorf("the implementation's record was written too: %v", err)
	}
	in.With = map[string]string{"record": "../handoff.json"}
	if _, err := validate(context.Background(), in); err == nil {
		t.Fatal("handoff.validate recorded a handoff outside the run folder")
	}
}

// #68: a done implementation's record lists, as not confirmed, each
// criterion the run found before it to need a command the implementer can't
// execute, once, after the agent's own, and keeps the rest of what the agent
// wrote. A fix round's record, a blocked handoff and a run with no such
// criterion are recorded as written.
func TestHandoffValidateAddsTheCriteriaFoundBefore(t *testing.T) {
	found := criteria.Commands{Checked: true, Criteria: []criteria.Unrunnable{
		{Criterion: "The DB test passes.", Command: "docker compose run --rm db-test", Reason: "No check runs it."},
		{Criterion: "The  page\nis saved.", Command: "make save", Reason: "No task runs it."},
	}}
	line := found.NotConfirmed()
	own := strings.Replace(done, `"criteria_not_confirmed":[]`, `"criteria_not_confirmed":["The app opens on a real Mac.","`+line[1]+`"]`, 1)
	// R1-4: the agent names a criterion the run found in words of its own.
	named := strings.Replace(done, `"criteria_not_confirmed":[]`, `"criteria_not_confirmed":["Not run: The  DB test\npasses. It needs Docker."]`, 1)
	for _, tc := range []struct {
		name, doc, record string
		found             bool
		want              []string
	}{
		{"the implementation", own, "", true, []string{"The app opens on a real Mac.", line[1], line[0]}},
		{"the agent named one in its own words", named, "", true, []string{"Not run: The  DB test\npasses. It needs Docker.", line[1]}},
		{"a fix round", own, RoundRecord(1), true, []string{"The app opens on a real Mac.", line[1]}},
		{"no criterion found", own, "", false, []string{"The app opens on a real Mac.", line[1]}},
		{"blocked", blocked, "", true, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setupWith(t, tc.doc, map[string]string{"record": tc.record})
			if tc.found {
				if err := stateio.WriteJSONDurable(filepath.Join(in.RunDir, criteria.CommandsFile), found); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := validate(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			record := tc.record
			if record == "" {
				record = File
			}
			data, err := os.ReadFile(filepath.Join(in.RunDir, record))
			if err != nil {
				t.Fatal(err)
			}
			var h Handoff
			if err := json.Unmarshal(data, &h); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.CriteriaNotConfirmed, tc.want) {
				t.Errorf("criteria not confirmed = %q; want %q", h.CriteriaNotConfirmed, tc.want)
			}
			if h.Summary != "go test: PASS" && tc.doc == own {
				t.Errorf("summary = %q; want the agent's", h.Summary)
			}
		})
	}
}

// R1-4, J3.10: recorded criteria that hold each other's text are each
// reported once. A line the run adds never stands for another criterion, and
// one entry of the agent's stands for one criterion only, the longest whose
// text it holds.
func TestHandoffValidateReportsNestedCriteriaOnce(t *testing.T) {
	found := criteria.Commands{Checked: true, Criteria: []criteria.Unrunnable{
		// The longer first, as the review found: added first, its line
		// held the shorter one's text.
		{Criterion: "The smoke test passes on Linux", Command: "make smoke-linux", Reason: "No runtime."},
		{Criterion: "The smoke test passes", Command: "make smoke", Reason: "No check runs it."},
	}}
	line := found.NotConfirmed()
	listed := func(entries ...string) string {
		quoted, _ := json.Marshal(append([]string{}, entries...))
		return strings.Replace(done, `"criteria_not_confirmed":[]`, `"criteria_not_confirmed":`+string(quoted), 1)
	}
	// R1-4: an entry for another criterion that holds the recorded one's
	// text is not that criterion.
	shorter := criteria.Commands{Checked: true, Criteria: found.Criteria[1:]}
	period := criteria.Commands{Checked: true, Criteria: []criteria.Unrunnable{{Criterion: "The page is saved.", Command: "make e2e", Reason: "No check runs it."}}}
	for _, tc := range []struct {
		name, doc string
		want      []string
		found     *criteria.Commands
	}{
		{"none listed", listed(), []string{line[0], line[1]}, nil},
		{"only another criterion holding it listed", listed("The smoke test passes on Linux: not run."),
			[]string{"The smoke test passes on Linux: not run.", shorter.NotConfirmed()[0]}, &shorter},
		{"listed without its period", listed("The page is saved: not run."), []string{"The page is saved: not run."}, &period},
		{"listed in quotes", listed(`"The page is saved." — not run.`), []string{`"The page is saved." — not run.`}, &period},
		{"the longer listed", listed("The smoke test passes on Linux: not run."), []string{"The smoke test passes on Linux: not run.", line[1]}, nil},
		{"both listed", listed("The smoke test passes on Linux: not run.", "The smoke test passes: not run."),
			[]string{"The smoke test passes on Linux: not run.", "The smoke test passes: not run."}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setupWith(t, tc.doc, map[string]string{"record": ""})
			recorded := found
			if tc.found != nil {
				recorded = *tc.found
			}
			if err := stateio.WriteJSONDurable(filepath.Join(in.RunDir, criteria.CommandsFile), recorded); err != nil {
				t.Fatal(err)
			}
			if _, err := validate(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(in.RunDir, File))
			if err != nil {
				t.Fatal(err)
			}
			var h Handoff
			if err := json.Unmarshal(data, &h); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.CriteriaNotConfirmed, tc.want) {
				t.Errorf("criteria not confirmed = %q; want %q", h.CriteriaNotConfirmed, tc.want)
			}
		})
	}
}

// The run's own schema is the one its snapshot holds.
func TestHandoffValidateUsesTheSnapshotSchema(t *testing.T) {
	in := setup(t, done)
	schemas := filepath.Join(in.RunDir, stateio.SnapshotDir, "schemas")
	// A snapshot schema that requires a field the handoff lacks.
	strict := `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","required":["status","extra"]}`
	if err := os.WriteFile(filepath.Join(schemas, "handoff.json"), []byte(strict), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := validate(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "extra") {
		t.Fatalf("handoff.validate = %+v, %v; want failed on the snapshot's required field", res.Outcome, err)
	}
}

// A run whose snapshot lacks the schema, or whose schemas can't be read, is an
// error: never a fall back to the schema this binary ships.
func TestHandoffValidateNeedsTheSnapshotSchema(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, schemas string){
		"no schemas folder": func(t *testing.T, schemas string) { remove(t, schemas) },
		"no handoff schema": func(t *testing.T, schemas string) { remove(t, filepath.Join(schemas, "handoff.json")) },
		"schemas not a folder": func(t *testing.T, schemas string) {
			remove(t, schemas)
			if err := os.WriteFile(schemas, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := setup(t, done)
			schemas := filepath.Join(in.RunDir, stateio.SnapshotDir, "schemas")
			change(t, schemas)
			if res, err := validate(context.Background(), in); err == nil {
				t.Fatalf("handoff.validate decided %+v without the run's schema", res.Outcome)
			} else if !strings.Contains(err.Error(), "schema") {
				t.Fatalf("handoff.validate: %v, want an error naming the schema", err)
			}
			if _, err := os.Stat(filepath.Join(in.RunDir, File)); err == nil {
				t.Error("the handoff was copied into the run folder")
			}
		})
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// #175: what the contract block shows of the handoff holds the snapshot's
// schema, and the done and blocked examples, each valid by that schema.
func TestHandoffInstructions(t *testing.T) {
	in := setup(t, "")
	schemas, err := Content(in.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	text, err := Instructions(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, ex := range []string{ExampleDone, ExampleBlocked} {
		if _, fault, err := Check(schemas, []byte(ex)); err != nil || fault != nil {
			t.Errorf("the example %s is invalid: %v %v", ex, fault, err)
		}
		if !strings.Contains(text, ex) {
			t.Errorf("the instructions lack the example %s", ex)
		}
	}
	for _, part := range []string{`"required":[`, `"guide_disposition"`, "never a string"} {
		if !strings.Contains(text, part) {
			t.Errorf("the instructions lack %q:\n%s", part, text)
		}
	}
}

// #182: with rerun, a blocked handoff parks the run with the agent step to
// run again on resume, and says so; a done one passes as before. rerun needs
// the agent step, and is true or absent.
func TestHandoffValidateRerunsFromThePrompt(t *testing.T) {
	t.Parallel()
	in := setup(t, blocked)
	in.Path = "design/contracts-handoff"
	in.With = map[string]string{"agent": "contracts", "rerun": "true"}
	res, err := validate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "unapproved contract change: docs/brief.md") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain resume run-1`: step design/contracts runs again") || strings.Contains(res.Outcome.Next, "abandon") {
		t.Fatalf("outcome = %+v; want blocked, resumed by running design/contracts again", res.Outcome)
	}
	data, _ := json.Marshal(res.Output)
	var park map[string]any
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	r, ok := RerunOf(&model.Park{Kind: model.ParkBlocked, Data: park})
	if !ok || r.Agent != "design/contracts" || r.Reason != "unapproved contract change: docs/brief.md" {
		t.Fatalf("RerunOf = %+v, %v; want the agent step, and the agent's reason", r, ok)
	}
	if park["status"] != "blocked" {
		t.Errorf("the park data %v; want the handoff in it, as without rerun", park)
	}
	if _, ok := RerunOf(&model.Park{Kind: model.ParkApproval, Data: park}); ok {
		t.Error("an approval park reruns a step")
	}

	if res, err := validate(context.Background(), setupWith(t, done, in.With)); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("a done handoff with rerun: %+v, %v; want ok", res.Outcome, err)
	}
	for _, with := range []map[string]string{{"rerun": "true"}, {"agent": "contracts", "rerun": "yes"}} {
		if _, err := validate(context.Background(), setupWith(t, blocked, with)); err == nil || !strings.Contains(err.Error(), "with.rerun") {
			t.Errorf("with %v: %v; want rerun refused", with, err)
		}
	}
}

// #326, J3.8: a fix round of the review cycle, recorded under remediate-<n>/,
// runs its agent step again on resume without with.rerun: its pull request is
// open, so its next action is never abandon and re-run. Another record keeps
// the abandon and re-run it had.
func TestHandoffValidateRerunsAFixRound(t *testing.T) {
	t.Parallel()
	in := setup(t, blocked)
	in.Path = "review/remediation/handoff"
	in.With = map[string]string{"agent": "remediate", "record": RoundRecord(2)}
	res, err := validate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if next := res.Outcome.Next; res.Outcome.Status != steps.StatusBlocked || !strings.Contains(next, "`prodcaptain resume run-1`: step review/remediation/remediate runs again") ||
		strings.Contains(next, "abandon") || strings.Contains(next, "rerun") {
		t.Fatalf("outcome = %+v; want blocked, resumed by running the fix step again", res.Outcome)
	}
	data, _ := json.Marshal(res.Output)
	var park map[string]any
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	if r, ok := RerunOf(&model.Park{Kind: model.ParkBlocked, Data: park}); !ok || r.Agent != "review/remediation/remediate" {
		t.Fatalf("RerunOf = %+v, %v; want the fix step", r, ok)
	}

	for _, record := range []string{File, "remediation-2.json", "remediate-x/handoff.json"} {
		other := setupWith(t, blocked, map[string]string{"agent": "implement", "record": record})
		res, err := validate(context.Background(), other)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Outcome.Next, "prodcaptain abandon run-1") {
			t.Errorf("record %s: next = %q; want abandon and re-run, as before", record, res.Outcome.Next)
		}
	}
}

// setupWith is setup, with the step's with.
func setupWith(t *testing.T, doc string, with map[string]string) steps.Input {
	t.Helper()
	in := setup(t, doc)
	in.Path = "design/contracts-handoff"
	in.With = with
	return in
}

// #175: with the agent step that wrote it, a missing or invalid handoff
// parks the run as blocked, records what was wrong for that step's next
// session, and keeps the count of its sendings across another invalid one;
// a valid handoff clears the record.
func TestHandoffValidateSendsAnInvalidHandoffBack(t *testing.T) {
	// assumptions as strings: the third failure of #67.
	stringAssumptions := strings.Replace(done, `"assumptions":[]`, `"assumptions":["the CLI is the entry point"]`, 1)
	for _, tc := range []struct{ name, doc, problem, held string }{
		{"missing", "", "the agent wrote no handoff at " + Rel("run-1"), ""},
		{"invalid", stringAssumptions, "$.assumptions[0]", stringAssumptions},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setup(t, tc.doc)
			in.Path = "onboarding/research-handoff"
			in.With = map[string]string{"agent": "research"}
			res, err := validate(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the handoff of step onboarding/research is invalid: ") ||
				!strings.Contains(res.Outcome.Reason, tc.problem) || res.Outcome.Next != "ask its agent to fix it: `prodcaptain resume run-1 --fix-handoff`" {
				t.Fatalf("outcome = %+v, want blocked, sent back to onboarding/research", res.Outcome)
			}
			data, _ := json.Marshal(res.Output)
			var park map[string]any
			if err := json.Unmarshal(data, &park); err != nil {
				t.Fatal(err)
			}
			pending, ok := Pending(&model.Park{Kind: model.ParkBlocked, Data: park})
			if !ok || pending.Agent != "onboarding/research" || pending.Path != Rel("run-1") || pending.Handoff != tc.held {
				t.Fatalf("Pending = %+v, %v; want the agent step, path and what the handoff held", pending, ok)
			}
			if _, ok := Pending(&model.Park{Kind: model.ParkApproval, Data: park}); ok {
				t.Error("an approval park is pending an invalid handoff")
			}

			r, err := SendBack(in.RunDir)
			if err != nil || r.Sent != 1 {
				t.Fatalf("SendBack = %+v, %v; want it sent once", r, err)
			}
			note := r.Note(false)
			if !strings.Contains(note, tc.problem) || !strings.Contains(note, "Write the handoff again at "+Rel("run-1")) {
				t.Errorf("the note:\n%s\nwant the problem and where to write it", note)
			}
			if ro := r.Note(true); !strings.Contains(ro, "Answer again") || strings.Contains(ro, "Write the handoff again") {
				t.Errorf("a read-only role's note:\n%s\nwant it to answer again, writing no file", ro)
			}
			// Still invalid: the count stays, so the driver doesn't send it
			// back on its own again.
			if _, err := validate(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			if again, ok, err := ReadRetry(in.RunDir); err != nil || !ok || again.Sent != 1 {
				t.Fatalf("the record after another invalid handoff = %+v, %v, %v; want it sent once", again, ok, err)
			}

			// A valid handoff, from the agent or the operator, passes and
			// clears the record.
			path := filepath.Join(in.ProjectRoot, Rel("run-1"))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(done), 0o600); err != nil {
				t.Fatal(err)
			}
			if res, err := validate(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("handoff.validate of a valid handoff = %+v, %v", res.Outcome, err)
			}
			if _, ok, err := ReadRetry(in.RunDir); ok || err != nil {
				t.Errorf("a valid handoff left the record (%v)", err)
			}
		})
	}
	in := setup(t, done)
	in.With = map[string]string{"agent": "a/b"}
	if _, err := validate(context.Background(), in); err == nil {
		t.Error("with.agent a/b is accepted, a path of another scope")
	}
}
