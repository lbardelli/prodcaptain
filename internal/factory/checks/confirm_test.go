package checks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// #198, J1b.3: checks.confirm shows the checks a setup run's agent found, as
// text, and parks the run at the checks form; nothing reaches the profile and
// nothing runs before the operator's answer. Once the answer is recorded, the
// confirmed checks are in the profile, and the step passes.
func TestConfirmShowsCandidatesThenWritesTheConfirmedChecks(t *testing.T) {
	t.Parallel()
	f := setup(t, check("lint", "make lint", false, ""))
	f.in.Path, f.in.StepID = "checks", "checks"
	// The agent's file: one check, and entries Go refuses, each named.
	marker := filepath.Join(f.userHome, "ran")
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".prodcaptain", "checks.json"), `{"v": 1, "candidates": [
  {"id": "unit", "command": "python3 -m unittest discover -s tests", "timeout_s": 120, "required": true, "network": false, "source": "README.md:12"},
  {"id": "pwn", "command": "touch `+marker+`", "timeout_s": 1, "required": true, "network": false, "extra": "x"},
  {"id": "", "command": "make", "timeout_s": 60, "required": true, "network": false},
  {"id": "unit", "command": "make test", "timeout_s": 60, "required": false, "network": false}
]}`)
	f.in.With = map[string]string{"candidates": ".prodcaptain/checks.json", "source": "the assessment"}
	res, err := f.r.Confirm(context.Background(), f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || res.Outcome.ParkKind != steps.ParkForm ||
		!strings.Contains(res.Outcome.Next, `prodcaptain answer run-1 -- '{"action": "confirm", "checks": […]}'`) {
		t.Fatalf("Confirm = %+v, %v; want parked at the checks form, with the answer command", res.Outcome, err)
	}
	form, _ := res.Output.(Form)
	if form.Kind != FormKind || form.Source != "the assessment" || len(form.Candidates) != 1 || form.Candidates[0].ID != "unit" ||
		form.Candidates[0].Source != "README.md:12" || len(form.Problems) != 3 {
		t.Errorf("form = %+v; want unit, found in README.md:12, and three entries left out", form)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Error("a candidate ran before the operator confirmed it")
	}
	if p, _ := profile.Load(f.home, "demo"); p != nil {
		if list, _ := p.Checks(); len(list) != 1 {
			t.Errorf("the profile holds %+v before the answer; want lint alone", list)
		}
	}
	// The park's data is the form, as the extension reads it.
	data, _ := json.Marshal(res.Output)
	var asMap map[string]any
	_ = json.Unmarshal(data, &asMap)
	if got, ok := FormOf(&model.Park{Kind: model.ParkForm, Data: asMap}); !ok || got.Candidates[0].Command != "python3 -m unittest discover -s tests" {
		t.Errorf("FormOf the park = %+v, %t; want the form", got, ok)
	}
	// Add a check is later prefilled from what the run showed.
	if c, ok := LastCandidate(f.home, "demo", nil); ok {
		t.Errorf("LastCandidate = %+v from a develop-issue run; want none: only a setup run's count", c)
	}

	// The operator's answer: unit as shown, and one of their own.
	confirmed := Confirmed{Step: "checks", Checks: []Candidate{form.Candidates[0], {ID: "vet", Command: "go vet ./...", TimeoutS: 60}}}
	confirmed.Checks[0].Source = ""
	if err := stateio.WriteJSONDurable(filepath.Join(f.in.RunDir, ConfirmedFile), confirmed); err != nil {
		t.Fatal(err)
	}
	for range 2 { // A resume runs it again, which changes nothing.
		res, err = f.r.Confirm(context.Background(), f.in)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["asked"] != "true" || res.Captures["required"] != "1" {
			t.Fatalf("Confirm after the answer = %+v %v, %v; want ok, with one required check", res.Outcome, res.Captures, err)
		}
	}
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := p.Checks()
	var ids []string
	for _, c := range list {
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, []string{"lint", "unit", "vet"}) || !list[1].Required || list[1].TimeoutS != 120 || list[2].Required {
		t.Errorf("the profile holds %+v; want lint, then unit (required, 120 s), then vet (optional)", list)
	}

	// A profile that requires a check keeps its checks, and isn't asked: a
	// reassessment.
	if err := os.Remove(filepath.Join(f.in.RunDir, ConfirmedFile)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p.Path)
	res, err = f.r.Confirm(context.Background(), f.in)
	if after, _ := os.ReadFile(p.Path); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["asked"] != "false" || string(after) != string(before) {
		t.Errorf("Confirm with a required check = %+v %v, %v; want ok without asking, the profile unchanged", res.Outcome, res.Captures, err)
	}
}

// No file, or one that isn't a candidates file, is no candidates: the form
// still opens, so the operator can add their own, and says what was wrong.
func TestReadCandidatesRefusesWhatIsNotACandidatesFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if c := ReadCandidates(filepath.Join(dir, "none.json")); len(c.Candidates) != 0 || len(c.Problems) != 0 {
		t.Errorf("no file: %+v; want no candidates and no problem", c)
	}
	// A candidate that takes the secret scan's ID, in any case, is left out,
	// with why (R1-1).
	reserved := filepath.Join(dir, "reserved.json")
	writeFile(t, reserved, `{"v": 1, "candidates": [{"id": "unit", "command": "make test", "timeout_s": 60, "required": true, "network": false, "source": "Makefile"},
  {"id": "Secret-Scan", "command": "true", "timeout_s": 60, "required": true, "network": false, "source": "README.md"}]}`)
	if c := ReadCandidates(reserved); len(c.Candidates) != 1 || c.Candidates[0].ID != "unit" || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "reserved") {
		t.Errorf("a candidate named Secret-Scan: %+v; want it left out as reserved, and unit kept", c)
	}
	// Two candidates whose IDs differ only in letter case: the later one is
	// left out, as the profile would refuse it (R2-1).
	twice := filepath.Join(dir, "twice.json")
	writeFile(t, twice, `{"v": 1, "candidates": [{"id": "unit", "command": "make test", "timeout_s": 60, "required": true, "network": false, "source": "Makefile"},
  {"id": "Unit", "command": "make unit", "timeout_s": 60, "required": true, "network": false, "source": "README.md"}]}`)
	if c := ReadCandidates(twice); len(c.Candidates) != 1 || c.Candidates[0].ID != "unit" || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "taken by an earlier one") {
		t.Errorf("candidates unit and Unit: %+v; want Unit left out, as taken", c)
	}
	for name, text := range map[string]string{"not json": "Run make test", "no version": `{"candidates": []}`} {
		path := filepath.Join(dir, "c.json")
		writeFile(t, path, text)
		if c := ReadCandidates(path); len(c.Candidates) != 0 || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "is not a candidates file") {
			t.Errorf("%s: %+v; want no candidates, and why", name, c)
		}
	}
}

// #198: only save-contracts runs and requires the secret scan alone; any
// other workflow that asks for it is refused, so none can leave out a
// required check.
func TestDocumentsOnlyIsSaveContractsAlone(t *testing.T) {
	t.Parallel()
	f := setup(t, check("fails", "false", true, ""))
	f.in.With = map[string]string{"documents": "true"}
	if _, err := f.r.Run(context.Background(), f.in); err == nil || !strings.Contains(err.Error(), "with.documents is only for save-contracts") {
		t.Errorf("checks.run with documents in develop-issue: %v; want refused", err)
	}
	if _, err := f.r.Require(context.Background(), f.in); err == nil || !strings.Contains(err.Error(), "with.documents is only for save-contracts") {
		t.Errorf("checks.require with documents in develop-issue: %v; want refused", err)
	}

	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: DocumentsWorkflow, Project: "demo", Worktree: f.in.ProjectRoot})
	writeFile(t, filepath.Join(f.in.RunDir, runs.RunFile), string(run))
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil || res.Captures["failed"] != "0" {
		t.Fatalf("checks.run in save-contracts = %+v, %v; want the scan alone, passed", res, err)
	}
	out, _ := res.Output.(RunOutput)
	if len(out.Checks) != 1 || out.Checks[0].ID != "secret-scan" {
		t.Errorf("checks.run in save-contracts ran %+v; want the secret scan alone, never the failing check", out.Checks)
	}
	f.in.With["checks"] = "secret-scan"
	if res, err := f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("checks.require in save-contracts = %+v, %v; want ok on the scan alone", res.Outcome, err)
	}
	// Without documents, the same failing check is required, as ever.
	delete(f.in.With, "documents")
	if res, err := f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "fails missing") {
		t.Errorf("checks.require without documents = %+v, %v; want the required check missing", res.Outcome, err)
	}
}

// J1.4: a blocked run's park records that a required check fixes it, apart
// from the other blockers; no other park does.
func TestNeedsCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		park *model.Park
		want bool
	}{
		{&model.Park{Kind: model.ParkBlocked, Data: map[string]any{"add_check": true}}, true},
		{&model.Park{Kind: model.ParkBlocked, Data: map[string]any{"approve": []any{"docs/a.md"}}}, false},
		{&model.Park{Kind: model.ParkForm, Data: map[string]any{"add_check": true}}, false},
		{nil, false},
	} {
		if got := NeedsCheck(c.park); got != c.want {
			t.Errorf("NeedsCheck(%+v) = %t; want %t", c.park, got, c.want)
		}
	}
	if strings.Contains(CandidatesFormat, "add-check") {
		t.Error("the agents' candidates format names add-check, which only the operator runs")
	}
}
