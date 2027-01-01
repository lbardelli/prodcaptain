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
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
)

// What a delivery didn't do (#289, J3.8 to J3.10). A step's handoff lists
// each problem it found and didn't fix, and each acceptance criterion it
// couldn't confirm:
//
//   - A reported problem goes to the next review, which makes it a finding or
//     rejects it with a reason: the implementation's to the run's review, a
//     remediation's to the later review the run makes once the accepted
//     findings are resolved (#338). The reviewer also gets the problems
//     that have an outcome, so a reworded one is rejected as decided. In a
//     run pinned before the later review, a remediation's goes to the review
//     of the next run on the pull request. reported-problems.json, in the
//     run folder, keeps each one with its outcome: a new review's binding
//     removes the remediation handoffs that reported them. review.readiness
//     refuses while one has no outcome, and the readiness comment lists each
//     with it.
//   - The criteria not confirmed go to the issue's record under the
//     ProdCaptain home (package criteria), which outlives the run: the run's
//     result lists them as not confirmed, after the merge too, until
//     `prodcaptain criteria` records each one's outcome.

// ReportedFile is the record of the problems the run's steps reported, in
// the run folder.
const ReportedFile = "reported-problems.json"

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
	case *p.Outcome == problemNotRun:
		outcome = "not run, and holds nothing: " + oneLine(p.Reason)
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

// problemNotRun is the outcome, in memory only, of a reported problem that
// names an optional check that couldn't run: the readiness comment shows it,
// and it needs no review (#332).
const problemNotRun = "not_run"

// markNotRun gives each pending problem that names an optional check found
// not run on the head's tree the outcome problemNotRun, with the check's
// reason. A problem that names no such check keeps waiting for a review.
func (s *Reports) markNotRun(found []checks.Finding) {
	for i := range s.Problems {
		p := &s.Problems[i]
		if p.Outcome != nil {
			continue
		}
		for _, f := range found {
			if !f.Optional || !f.NotRun() || !namesID(p.Problem, f.ID) {
				continue
			}
			o := problemNotRun
			p.Outcome, p.Reason = &o, "optional check `"+f.ID+"`: "+f.Detail
			break
		}
	}
}

// namesID reports whether text names the check id as a word of its own.
func namesID(text, id string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], id)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(id)
		word := func(b byte) bool {
			return b == '_' || b == '-' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
		}
		if (start == 0 || !word(text[start-1])) && (end == len(text) || !word(text[end])) {
			return true
		}
		from = end
	}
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
	previous := ""
	if readJSON(runDirPath(runDir, "run.json"), &run) && run.Parent != "" && filepath.Base(run.Parent) == run.Parent {
		previous = run.Parent
	} else if previous, err = earlierOnPR(runDir); err != nil {
		return s, err
	}
	if previous != "" {
		earlier, _, err := collectReported(filepath.Join(filepath.Dir(runDir), previous))
		if err != nil {
			return s, err
		}
		for _, p := range earlier.pending() {
			added = s.add("run "+previous+", "+p.From, p.Problem) || added
		}
	}
	if added {
		if err := stateio.WriteJSONDurable(runDirPath(runDir, ReportedFile), s); err != nil {
			return s, err
		}
	}
	return s, nil
}

// earlierOnPR is the latest run of the project before the run in runDir that
// delivered to the same pull request, "" for none or when the run records no
// pull request yet: a run on it that isn't a re-run, such as review-pr's
// after a run was abandoned, is the next review of the problems that run left
// with no outcome (#326). That run's record holds those it took from the runs
// before it too.
func earlierOnPR(runDir string) (string, error) {
	l, err := deliver.ReadLedger(runDir)
	if err != nil || l.PR == nil || l.PR.Number == 0 {
		return "", err
	}
	entries, err := os.ReadDir(filepath.Dir(runDir))
	if err != nil {
		return "", err
	}
	self, latest := filepath.Base(runDir), ""
	for _, e := range entries {
		// Run IDs start with their creation time, so their order is the
		// runs' order.
		if !e.IsDir() || e.Name() >= self || e.Name() <= latest {
			continue
		}
		other, err := deliver.ReadLedger(filepath.Join(filepath.Dir(runDir), e.Name()))
		if err == nil && other.PR != nil && other.PR.Number == l.PR.Number {
			latest = e.Name()
		}
	}
	return latest, nil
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

// DecidedFile is the reviewer's input of the reported problems that have an
// outcome already, with it (#338).
const DecidedFile = "decided-problems.json"

// decidedInput is the reviewer's input of the problems that have an outcome,
// with their reasons, and the note on them; none when no problem has one.
func decidedInput(s Reports) (*inputFile, string, error) {
	type item struct {
		ID      string `json:"id"`
		From    string `json:"from"`
		Problem string `json:"problem"`
		Outcome string `json:"outcome"`
		Reason  string `json:"reason"`
	}
	items := []item{}
	for _, p := range s.Problems {
		if p.Outcome != nil {
			items = append(items, item{p.ID, p.From, p.Problem, *p.Outcome, p.Reason})
		}
	}
	if len(items) == 0 {
		return nil, "", nil
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return nil, "", err
	}
	note := fmt.Sprintf(" %s lists the problems a review already gave an outcome, with its reason: reject a problem that says the same as one of them, in other words too, as already decided, naming that ID in the reason.", DecidedFile)
	return &inputFile{DecidedFile, data}, note, nil
}

// recordOutcomes checks that the reviewer's answer gives exactly one outcome
// for each problem with none, and records them in reported-problems.json. An
// outcome it recorded already, as before a step that a resume runs again, is
// given again as it was.
func recordOutcomes(runDir string, s Reports, given []ProblemOutcome) error {
	outcomes, err := checkOutcomes(s, given)
	if err != nil || len(outcomes) == 0 {
		return err
	}
	for i, p := range s.Problems {
		if o, ok := outcomes[p.ID]; ok {
			outcome := o.Outcome
			s.Problems[i].Outcome, s.Problems[i].Reason = &outcome, o.Reason
		}
	}
	return stateio.WriteJSONDurable(runDirPath(runDir, ReportedFile), s)
}

// checkOutcomes is recordOutcomes' check: the new outcomes the answer gives,
// by problem ID, one for each problem with none.
func checkOutcomes(s Reports, given []ProblemOutcome) (map[string]ProblemOutcome, error) {
	pending, recorded := map[string]bool{}, map[ProblemOutcome]bool{}
	for _, p := range s.Problems {
		if p.Outcome == nil {
			pending[p.ID] = true
		} else {
			recorded[ProblemOutcome{p.ID, *p.Outcome, p.Reason}] = true
		}
	}
	outcomes := map[string]ProblemOutcome{}
	var unknown []string
	for _, o := range given {
		if recorded[o] {
			continue
		}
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
		return nil, fmt.Errorf("the reviewer must give one outcome for each reported problem with none: missing %s; not asked %s", orNone(sorted(missing)), orNone(unknown))
	}
	return outcomes, nil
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
func whatWasNotDone(s Reports, c criteria.Record) string {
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
		fmt.Fprintf(&b, "The pull request names the issue as `Part of`: its merge leaves the issue open until each outcome is recorded with `prodcaptain criteria %s <n> %s|%s`, which posts it on the issue and closes the issue once every criterion is confirmed.\n", c.Run, criteria.Confirmed, criteria.NotMet)
	}
	for _, x := range c.Criteria {
		b.WriteString("- " + x.Line() + "\n")
	}
	return b.String()
}

// recordCriteria records, at readiness, the criteria the implementation's
// handoff lists as not confirmed, in the issue's record under the ProdCaptain
// home (criteria.Save), as deliver.pr did: a run whose deliver.pr ran before
// the record existed gets it here. It keeps each outcome already recorded for
// the same criterion of the same pull request. The fix rounds' criteria not
// confirmed join them, and so does each accepted finding the cycle c left as
// one, with its finding's ID (#326).
func (r *reviewRun) recordCriteria(issue, pr int, c *Cycle) (criteria.Record, error) {
	if issue <= 0 {
		return criteria.Record{}, nil
	}
	h, err := handoff.Read(r.in.RunDir)
	implemented := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return criteria.Record{}, err
	}
	var items []criteria.Item
	for _, text := range h.CriteriaNotConfirmed {
		items = append(items, criteria.Item{Criterion: text})
	}
	for n := 1; n <= schema.Budgets["remediation"].Ceiling; n++ {
		round, ok, err := handoff.ReadRound(r.in.RunDir, n)
		if err != nil {
			return criteria.Record{}, err
		}
		if ok {
			for _, text := range round.CriteriaNotConfirmed {
				items = append(items, criteria.Item{Criterion: text})
			}
		}
	}
	for _, u := range c.Unconfirmed {
		items = append(items, criteria.Item{Criterion: u.Criterion, Finding: u.FindingID})
	}
	// A criterion the run recorded before the implementation, which the
	// implementation's handoff lists, gets one outcome, whichever fix round
	// or moved finding names it again; it keeps those findings' IDs (#68).
	found, _, err := criteria.ReadCommands(r.in.RunDir)
	if err != nil {
		return criteria.Record{}, err
	}
	items = found.Consolidate(items)
	if !implemented && len(items) == 0 {
		return criteria.Record{}, nil
	}
	run, err := runs.ReadRun(r.in.RunDir)
	if err != nil {
		return criteria.Record{}, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(os.Getenv)
	if err != nil {
		return criteria.Record{}, err
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return criteria.Record{}, err
	}
	repo, _, err := p.GitHub()
	if err != nil {
		return criteria.Record{}, err
	}
	return criteria.SaveItems(home, run.Project, repo, issue, pr, r.in.RunID(), items)
}
