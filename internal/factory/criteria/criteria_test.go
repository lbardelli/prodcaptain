package criteria

import (
	"strings"
	"testing"
)

// J3.10 (#289): the record of an issue's criteria not confirmed follows its
// deliveries. A re-run of the same pull request keeps each outcome; a new
// pull request's criteria are tried again; a delivery of the same pull
// request with none removes the record, as its body closes the issue again.
func TestSaveFollowsTheDeliveries(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	mac := []string{"The app launches on a real Mac", "The menu opens"}
	r, err := Save(home, "demo", "o/r", 7, 12, "run-1", mac)
	if err != nil || len(r.Open()) != 2 || r.Run != "run-1" {
		t.Fatalf("Save = %+v, %v; want two criteria open, of run-1", r, err)
	}
	if _, err := SetOutcome(home, "demo", 7, "run-1", 1, NotMet, "fails on macOS 26"); err != nil {
		t.Fatal(err)
	}

	// A re-run reusing pull request #12 keeps the outcome, and carries them.
	r, err = Save(home, "demo", "o/r", 7, 12, "run-2", mac)
	if err != nil || r.Run != "run-2" || len(r.Open()) != 1 || r.Criteria[0].Outcome == nil || *r.Criteria[0].Outcome != NotMet {
		t.Fatalf("Save of the same pull request = %+v, %v; want criterion 1 not met, run-2's", r, err)
	}
	if _, ok, err := ForRun(home, "demo", 7, "run-1"); err != nil || ok {
		t.Errorf("run-1 still has the record a later run carries (%v, %v)", ok, err)
	}
	if _, err := SetOutcome(home, "demo", 7, "run-1", 2, Confirmed, ""); err == nil || !strings.Contains(err.Error(), "run run-2's now") {
		t.Errorf("run-1 recorded an outcome of run-2's criteria (%v)", err)
	}

	// A new pull request: its criteria are tried again.
	if r, err = Save(home, "demo", "o/r", 7, 13, "run-3", mac[:1]); err != nil || len(r.Open()) != 1 || r.PR != 13 {
		t.Fatalf("Save of a new pull request = %+v, %v; want its criterion open", r, err)
	}
	// Another pull request's delivery with none leaves the record alone.
	if _, err := Save(home, "demo", "o/r", 7, 12, "run-4", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := Read(home, "demo", 7); err != nil || !ok {
		t.Fatalf("another pull request's delivery removed the record (%v, %v)", ok, err)
	}
	// Its own pull request's delivery with none removes it.
	if _, err := Save(home, "demo", "o/r", 7, 13, "run-5", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := Read(home, "demo", 7); err != nil || ok {
		t.Errorf("the record is still there after its pull request's delivery listed none (%v, %v)", ok, err)
	}
	// A delivery with none, of an issue with no record, writes nothing.
	if _, err := Save(home, "other", "o/r", 8, 14, "run-6", nil); err != nil {
		t.Fatal(err)
	}
	if list, err := List(home, "other"); err != nil || len(list) != 0 {
		t.Errorf("List = %+v, %v; want no record", list, err)
	}
}

// An outcome is confirmed or not-met, of a criterion the run lists; the same
// outcome again is a retry, no new outcome, and so no new comment's marker.
func TestSetOutcome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if _, err := SetOutcome(home, "demo", 7, "run-1", 1, Confirmed, ""); err == nil || !strings.Contains(err.Error(), "no criterion") {
		t.Errorf("SetOutcome with no record: %v; want a refusal", err)
	}
	if _, err := Save(home, "demo", "o/r", 7, 12, "run-1", []string{"The app launches on a real Mac"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		n       int
		outcome string
		want    string
	}{{1, "done", "must be confirmed or not-met"}, {2, Confirmed, "criteria 1 to 1, not 2"}, {0, Confirmed, "criteria 1 to 1, not 0"}} {
		if _, err := SetOutcome(home, "demo", 7, "run-1", c.n, c.outcome, ""); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("SetOutcome(%d, %q) = %v; want %q", c.n, c.outcome, err, c.want)
		}
	}
	r, err := SetOutcome(home, "demo", 7, "run-1", 1, NotMet, " fails ")
	if err != nil || r.Criteria[0].Recorded != 1 || r.Criteria[0].Note != "fails" {
		t.Fatalf("SetOutcome = %+v, %v; want recorded 1, note trimmed", r, err)
	}
	first := r.Marker(r.Criteria[0])
	if r, err = SetOutcome(home, "demo", 7, "run-1", 1, NotMet, "fails"); err != nil || r.Marker(r.Criteria[0]) != first {
		t.Errorf("a retry gives the marker %q, want %q (%v)", r.Marker(r.Criteria[0]), first, err)
	}
	if r, err = SetOutcome(home, "demo", 7, "run-1", 1, Confirmed, "seen on a Mac"); err != nil || r.Marker(r.Criteria[0]) == first || !r.AllConfirmed() {
		t.Errorf("a new outcome gives the marker %q, the first one's %q (%v); want a new one, all confirmed", r.Marker(r.Criteria[0]), first, err)
	}
	if body := r.Comment(r.Criteria[0], ""); !strings.HasPrefix(body, r.Marker(r.Criteria[0])+"\n") || !strings.Contains(body, "the issue closes") {
		t.Errorf("Comment = %q; want the marker first, and that the issue closes", body)
	}
}

// R1-6 (#68): a criterion as the readiness comment and status list it keeps
// the spaces of the command it names, on one line.
func TestCriterionLineKeepsTheSpaces(t *testing.T) {
	t.Parallel()
	x := Criterion{N: 1, Criterion: "The DB test passes.: needs `grep -q \"a  b\" out.txt`,\n  which no step runs."}
	if got, want := x.Line(), "1. The DB test passes.: needs `grep -q \"a  b\" out.txt`, which no step runs.: not confirmed"; got != want {
		t.Errorf("Line() = %q; want %q", got, want)
	}
}

// R4-3 (#68): a recorded criterion that gains a moved finding's ID, as one
// item, keeps the outcome the operator already recorded for it.
func TestSaveItemsKeepsTheOutcomeOfACriterionThatGainsAFinding(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	line := "The DB test passes.: needs `make db`, which the implementer can't execute: r"
	if _, err := SaveItems(home, "demo", "o/r", 7, 12, "run-1", []Item{{Criterion: line}, {Criterion: "The menu opens"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := SetOutcome(home, "demo", 7, "run-1", 1, NotMet, "fails on the CI box"); err != nil {
		t.Fatal(err)
	}
	r, err := SaveItems(home, "demo", "o/r", 7, 12, "run-1", []Item{{Criterion: line, Finding: "F-1"}, {Criterion: "The menu opens"}})
	if err != nil || len(r.Criteria) != 2 || r.Criteria[0].Finding != "F-1" || r.Criteria[0].Outcome == nil || *r.Criteria[0].Outcome != NotMet ||
		r.Criteria[0].Note != "fails on the CI box" || r.Criteria[1].Outcome != nil {
		t.Fatalf("SaveItems = %+v, %v; want criterion 1 with F-1, still not met with its note, and criterion 2 open", r, err)
	}
	// Another finding joins it: the outcome stays.
	r, err = SaveItems(home, "demo", "o/r", 7, 12, "run-1", []Item{{Criterion: line, Finding: "F-1, F-2"}, {Criterion: "The menu opens"}})
	if err != nil || r.Criteria[0].Outcome == nil || *r.Criteria[0].Outcome != NotMet {
		t.Fatalf("SaveItems = %+v, %v; want criterion 1 still not met", r, err)
	}
}
