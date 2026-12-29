package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/schema"
)

// What a delivery didn't do (#289, J3.8 to J3.10). A step's handoff lists
// each problem it found and didn't fix, and each acceptance criterion it
// couldn't confirm:
//
//   - A reported problem goes to the next review, which makes it a finding or
//     rejects it with a reason: the implementation's to the run's review, a
//     remediation's to the review of the run's re-run, as no review follows
//     a remediation in the run. reported-problems.json, in the run folder,
//     keeps each one with its outcome: a new review's binding removes the
//     remediation handoffs that reported them. review.readiness refuses while
//     one has no outcome, and the readiness comment lists each with it.
//   - The criteria not confirmed go to criteria.json, in the run folder, the
//     run's result, which lists them as not confirmed, after the merge too,
//     until `prodcaptain criteria` records each one's outcome.

// The records of what a delivery didn't do, in the run folder.
const (
	ReportedFile = "reported-problems.json"
	CriteriaFile = "criteria.json"
)

// The outcomes a review gives a reported problem.
const (
	ProblemFinding  = "finding"
	ProblemRejected = "rejected"
)

// ProblemOutcome is the reviewer's outcome of one reported problem, as its
// answer gives it.
type ProblemOutcome struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

// Reported is one problem a step reported and didn't fix: the step it came
// from, and once a review took it up, its outcome and reason.
type Reported struct {
	ID      string  `json:"id"`
	From    string  `json:"from"`
	Problem string  `json:"problem"`
	Outcome *string `json:"outcome"`
	Reason  string  `json:"reason"`
}

// Line is a reported problem as the readiness comment lists it.
func (p Reported) Line() string {
	outcome := "no outcome yet"
	switch {
	case p.Outcome == nil:
	case *p.Outcome == ProblemFinding:
		outcome = "made a finding: " + oneLine(p.Reason)
	default:
		outcome = "rejected: " + oneLine(p.Reason)
	}
	return fmt.Sprintf("%s (%s): %s: %s", p.ID, p.From, oneLine(p.Problem), outcome)
}

// Reports is reported-problems.json.
type Reports struct {
	Problems []Reported `json:"problems"`
}

// pending is the problems with no outcome yet.
func (s Reports) pending() []Reported {
	var out []Reported
	for _, p := range s.Problems {
		if p.Outcome == nil {
			out = append(out, p)
		}
	}
	return out
}

// ImplementationOrigin is the step the implementation's handoff reports from.
const ImplementationOrigin = "implementation"

// gatherReported reads reported-problems.json and adds each problem it
// doesn't hold yet, and records them: those the run's handoffs report, the
// implementation's and each remediation cycle's on hand, and, in a re-run,
// those its earlier run left with no outcome, which a re-run is the next
// review of. A problem is the same when the same step reports the same text.
func gatherReported(runDir string) (Reports, error) {
	s, added, err := collectReported(runDir)
	if err != nil {
		return s, err
	}
	var run struct {
		Parent string `json:"parent"`
	}
	if readJSON(runDirPath(runDir, "run.json"), &run) && run.Parent != "" && filepath.Base(run.Parent) == run.Parent {
		earlier, _, err := collectReported(filepath.Join(filepath.Dir(runDir), run.Parent))
		if err != nil {
			return s, err
		}
		for _, p := range earlier.pending() {
			added = s.add("run "+run.Parent+", "+p.From, p.Problem) || added
		}
	}
	if added {
		if err := stateio.WriteJSONDurable(runDirPath(runDir, ReportedFile), s); err != nil {
			return s, err
		}
	}
	return s, nil
}

// collectReported is runDir's reported-problems.json, with each problem its
// handoffs on hand report that it doesn't hold yet added; it writes nothing.
func collectReported(runDir string) (s Reports, added bool, err error) {
	data, err := os.ReadFile(runDirPath(runDir, ReportedFile)) // #nosec G304 -- a run's own folder
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &s); err != nil {
			return s, false, fmt.Errorf("%s: %w", runDirPath(runDir, ReportedFile), err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return s, false, err
	}
	var h handoff.Handoff
	if readJSON(runDirPath(runDir, handoff.File), &h) {
		for _, text := range h.UnfixedProblems {
			added = s.add(ImplementationOrigin, text) || added
		}
	}
	for n := 1; n <= schema.Budgets["remediation"].Ceiling; n++ {
		var h handoff.Handoff
		if !readJSON(runDirPath(runDir, RemediationHandoffFile(n)), &h) {
			continue
		}
		for _, text := range h.UnfixedProblems {
			added = s.add(fmt.Sprintf("remediation cycle %d", n), text) || added
		}
	}
	return s, added, nil
}

// add adds the problem text from reported, with no outcome, unless it is
// blank or s holds it already; it says whether it did.
func (s *Reports) add(from, text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, p := range s.Problems {
		if p.From == from && p.Problem == text {
			return false
		}
	}
	s.Problems = append(s.Problems, Reported{ID: "P-" + strconv.Itoa(len(s.Problems)+1), From: from, Problem: text})
	return true
}

func runDirPath(runDir, name string) string { return filepath.Join(runDir, name) }

// pendingInput is the reviewer's input of the problems with no outcome, and
// the note that asks for their outcomes; none when every problem has one.
func pendingInput(s Reports) (*inputFile, string, error) {
	type item struct {
		ID      string `json:"id"`
		From    string `json:"from"`
		Problem string `json:"problem"`
	}
	items := []item{}
	var ids []string
	for _, p := range s.pending() {
		items = append(items, item{p.ID, p.From, p.Problem})
		ids = append(ids, p.ID)
	}
	if len(items) == 0 {
		return nil, " Return `reported_problems: []`: no step reported a problem it didn't fix.", nil
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return nil, "", err
	}
	note := fmt.Sprintf(" %s lists the problems the run's steps reported and didn't fix (%s): return one `reported_problems` entry for each ID and no other, with outcome `finding` when you make it a finding of this review, its reason naming the finding, or `rejected` with the reason.",
		ReportedFile, strings.Join(ids, " "))
	return &inputFile{ReportedFile, data}, note, nil
}

// recordOutcomes checks that the reviewer's answer gives exactly one outcome
// for each problem with none, and records them in reported-problems.json.
func recordOutcomes(runDir string, s Reports, given []ProblemOutcome) error {
	pending := map[string]bool{}
	for _, p := range s.pending() {
		pending[p.ID] = true
	}
	outcomes := map[string]ProblemOutcome{}
	var unknown []string
	for _, o := range given {
		if !pending[o.ID] {
			unknown = append(unknown, o.ID)
			continue
		}
		outcomes[o.ID] = o
	}
	var missing []string
	for id := range pending {
		if _, ok := outcomes[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(unknown) > 0 || len(missing) > 0 {
		return fmt.Errorf("the reviewer must give one outcome for each reported problem with none: missing %s; not asked %s", orNone(sorted(missing)), orNone(unknown))
	}
	if len(outcomes) == 0 {
		return nil
	}
	for i, p := range s.Problems {
		if o, ok := outcomes[p.ID]; ok {
			outcome := o.Outcome
			s.Problems[i].Outcome, s.Problems[i].Reason = &outcome, o.Reason
		}
	}
	return stateio.WriteJSONDurable(runDirPath(runDir, ReportedFile), s)
}

func sorted(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// reportsProblems is whether the run's snapshot lets a review give reported
// problems their outcome: a run started before #289 has no such field, and
// its handoffs report none.
func (r *reviewRun) reportsProblems() (bool, error) {
	return schema.Declares(r.schemas, "findings", "reported_problems")
}

// whatWasNotDone is the readiness comment's sections of what the delivery
// didn't do: each reported problem with its outcome, and the criteria not
// confirmed (J3.9).
func whatWasNotDone(s Reports, c Criteria) string {
	var b strings.Builder
	b.WriteString("\n### Reported problems\n")
	if len(s.Problems) == 0 {
		b.WriteString("None: no step reported a problem it didn't fix.\n")
	}
	for _, p := range s.Problems {
		b.WriteString("- " + p.Line() + "\n")
	}
	b.WriteString("\n### Criteria not confirmed\n")
	if len(c.Criteria) == 0 {
		b.WriteString("None.\n")
	} else {
		fmt.Fprintf(&b, "The pull request names the issue as `Part of`: its merge leaves the issue open until each outcome is recorded with `prodcaptain criteria <run> <n> %s|%s`.\n", CriterionConfirmed, CriterionNotMet)
	}
	for _, x := range c.Criteria {
		b.WriteString("- " + x.Line() + "\n")
	}
	return b.String()
}

// Criterion is one acceptance criterion the run couldn't confirm, and its
// outcome once recorded: confirmed or not met, with the operator's note.
type Criterion struct {
	N         int     `json:"n"`
	Criterion string  `json:"criterion"`
	Outcome   *string `json:"outcome"`
	Note      string  `json:"note"`
}

// The outcomes of a criterion not confirmed (J3.10).
const (
	CriterionConfirmed = "confirmed"
	CriterionNotMet    = "not-met"
)

// Criteria is criteria.json: the criteria the run's implementation couldn't
// confirm, with the issue and the pull request.
type Criteria struct {
	Issue    int         `json:"issue"`
	PR       int         `json:"pr"`
	Criteria []Criterion `json:"criteria"`
}

// Open is the criteria with no outcome yet.
func (c Criteria) Open() []Criterion {
	var out []Criterion
	for _, x := range c.Criteria {
		if x.Outcome == nil {
			out = append(out, x)
		}
	}
	return out
}

// Line is a criterion as the readiness comment and status list it.
func (x Criterion) Line() string {
	if x.Outcome == nil {
		return fmt.Sprintf("%d. %s: not confirmed", x.N, oneLine(x.Criterion))
	}
	line := fmt.Sprintf("%d. %s: %s", x.N, oneLine(x.Criterion), *x.Outcome)
	if strings.TrimSpace(x.Note) != "" {
		line += " (" + oneLine(x.Note) + ")"
	}
	return line
}

// ReadCriteria reads the run's criteria.json; ok is false when the run has
// none.
func ReadCriteria(runDir string) (c Criteria, ok bool, err error) {
	data, err := os.ReadFile(runDirPath(runDir, CriteriaFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, false, fmt.Errorf("%s: %w", runDirPath(runDir, CriteriaFile), err)
	}
	return c, true, nil
}

// recordCriteria writes criteria.json from the implementation's handoff, at
// readiness, keeping each outcome already recorded for the same criterion.
func recordCriteria(runDir string, issue, pr int) (Criteria, error) {
	h, err := handoff.Read(runDir)
	if errors.Is(err, fs.ErrNotExist) {
		return Criteria{}, nil
	}
	if err != nil {
		return Criteria{}, err
	}
	old, _, err := ReadCriteria(runDir)
	if err != nil {
		return Criteria{}, err
	}
	c := Criteria{Issue: issue, PR: pr, Criteria: []Criterion{}}
	for i, text := range h.CriteriaNotConfirmed {
		x := Criterion{N: i + 1, Criterion: text}
		for _, o := range old.Criteria {
			if o.Criterion == text {
				x.Outcome, x.Note = o.Outcome, o.Note
			}
		}
		c.Criteria = append(c.Criteria, x)
	}
	if len(c.Criteria) == 0 {
		return c, nil
	}
	return c, stateio.WriteJSONDurable(runDirPath(runDir, CriteriaFile), c)
}

// RecordCriterion records criterion n's outcome, confirmed or not-met, with
// the operator's note, in the run's criteria.json (J3.10). An outcome is
// input, never an approval.
func RecordCriterion(runDir string, n int, outcome, note string) (Criteria, error) {
	if outcome != CriterionConfirmed && outcome != CriterionNotMet {
		return Criteria{}, fmt.Errorf("the outcome must be %s or %s, not %q", CriterionConfirmed, CriterionNotMet, outcome)
	}
	c, ok, err := ReadCriteria(runDir)
	if err != nil {
		return c, err
	}
	if !ok || len(c.Criteria) == 0 {
		return c, errors.New("the run lists no criterion as not confirmed")
	}
	if n < 1 || n > len(c.Criteria) {
		return c, fmt.Errorf("the run lists criteria 1 to %d, not %d", len(c.Criteria), n)
	}
	c.Criteria[n-1].Outcome, c.Criteria[n-1].Note = &outcome, strings.TrimSpace(note)
	return c, stateio.WriteJSONDurable(runDirPath(runDir, CriteriaFile), c)
}
