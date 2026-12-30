package checks

import (
	"strings"
	"testing"

	"prodcaptain/internal/factory/handoff"
)

// #357: a block's run continues only once its cause is gone. A preflight
// block resumes (the preflight checks again); a pending delivery, once its
// requirement is met; an agent step, once no check still needs a repair or
// the operator.
func TestSetupBlockFixable(t *testing.T) {
	t.Parallel()
	ready := Diagnosis{Checks: []CheckDiagnosis{{ID: "a", State: StateReady}, {ID: "b", State: StateCode}}}
	stuck := Diagnosis{Checks: []CheckDiagnosis{{ID: "a", State: StateReady}, {ID: "b", State: StateOperator}}}
	for _, c := range []struct {
		kind string
		d    Diagnosis
		met  bool
		want bool
	}{
		{BlockPreflight, stuck, true, true},
		{BlockChecks, ready, false, false},
		{BlockChecks, ready, true, true},
		{BlockAgent, ready, true, true},
		{BlockAgent, stuck, true, false},
	} {
		if got := (SetupBlock{Kind: c.kind}).Fixable(c.d, c.met); got != c.want {
			t.Errorf("%s fixable with met=%v, diagnosis %+v = %v; want %v", c.kind, c.met, c.d.Checks, got, c.want)
		}
	}
}

// #357: the note is shown only to the prompt of the agent step it was written
// for, not to a step of another scope, and not when it names no agent.
func TestFixedNoteIsForItsAgentStepOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		agent, prompt string
		want          bool
	}{
		{"implement", "prompt", true},
		{"review/remediation/remediate", "review/remediation/prompt", true},
		{"implement", "review/remediation/prompt", false},
		{"review/remediation/remediate", "prompt", false},
		{"", "prompt", false},
	} {
		if got := (handoff.Fixed{Agent: c.agent}).For(c.prompt); got != c.want {
			t.Errorf("record for agent %q shown to prompt %q = %v; want %v", c.agent, c.prompt, got, c.want)
		}
	}
}

// #357: the agent step that runs again is told what it couldn't run and what
// changed, and its edits stay; the record is read once.
func TestFixedNoteTellsTheAgentWhatChanged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rep := FixReport{Fixed: []FixedCheck{{ID: "build", Repair: "temp-folder", State: StateReady}}}
	if err := handoff.WriteFixed(dir, handoff.Fixed{Agent: "implement", Reason: "gradle could not download", Changes: FixedLines(rep)}); err != nil {
		t.Fatal(err)
	}
	f, ok, err := handoff.ReadFixed(dir)
	if err != nil || !ok {
		t.Fatalf("read fixed = %+v, %v, %v", f, ok, err)
	}
	note := f.Note()
	for _, want := range []string{"gradle could not download", "check build can run now, by ProdCaptain's repair temp-folder", "edits are kept"} {
		if !strings.Contains(note, want) {
			t.Errorf("note %q lacks %q", note, want)
		}
	}
	if err := handoff.ClearFixed(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := handoff.ReadFixed(dir); ok {
		t.Error("the record is still there after it was cleared")
	}
}
