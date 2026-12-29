package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The review cycle's built-ins (OldFactory review.go). The read-only review,
// challenge and verify agents and the remediation are steps of their own;
// these decide what the remediation acts on and when the cycle ends:
//
//   - review.select, after the challenge: binds the decisions to HEAD, records
//     the accepted and rejected finding IDs and the remediation budget in
//     review-cycle.json, and writes independence.json. A resumed run keeps the
//     budget and the cycles it counted.
//   - review.prompt, at the start of cycle n: writes the remediation's input,
//     the accepted findings with their narrowed remedies and nothing else.
//   - review.next, after cycle n's verification: ends the cycle when every
//     accepted finding is resolved, fails the run when the verifier found
//     what another cycle can't fix or when the budget is spent, and otherwise
//     lets the next cycle start.
//   - review.readiness: writes readiness.json, the head the operator approves
//     by merging the PR: the PR's recorded head, its tree certified by the
//     required checks, after a cycle within the budget resolved every
//     accepted finding there.
//
// The review never asks the operator a question (OldFactory #251):
// a decision is accepted or rejected, and an unresolved finding goes to the
// next cycle while budget remains. There are no deferred findings.
//
// A finding that cites the architecture's technology set or a Security
// requirement stays blocking (OldFactory #127): review.select accepts it whatever the
// challenge decided, and review.readiness refuses while one is unresolved.

// The built-ins this file registers.
const (
	SelectName    = "review.select"
	PromptName    = "review.prompt"
	NextName      = "review.next"
	ReadinessName = "review.readiness"
)

// The review's records in the run folder: the bound review (schema findings),
// the effective decisions (schema challenge, the challenger's answer), the
// cycle state and the readiness record (in the summary's format).
const (
	FindingsFile  = "findings.json"
	DecisionsFile = prompt.AnswersDir + "/decisions.json"
	CycleFile     = deliver.ReviewCycleFile
	ReadinessFile = "readiness.json"
)

// The verdicts of a verification. NotConfirmable is the verifier's agreement
// that all that is left of a finding is evidence no step of the run can
// produce for the acceptance criterion it names (#326).
const (
	Resolved       = "resolved"
	NotConfirmable = "not_confirmable"
)

// VerificationFile is cycle n's verification (schema verification), the
// verifier's answer, in the run folder.
func VerificationFile(n int) string { return fmt.Sprintf(prompt.AnswersDir+"/verification-%d.json", n) }

// RemediationFile is the name of cycle n's delivered remediation (schema
// remediation) in the run folder.
func RemediationFile(n int) string { return fmt.Sprintf("remediation-%d.json", n) }

// RemediationHandoffFile is the name of cycle n's remediation handoff in the
// run folder.
func RemediationHandoffFile(n int) string { return handoff.RoundRecord(n) }

// InputRel is where review.prompt writes cycle n's remediation input, relative
// to the worktree: the remediating agent reads it there.
func InputRel(runID string, n int) string {
	return filepath.Join(handoff.WorkDir, "runs", runID, fmt.Sprintf("remediate-%d", n), "accepted.json")
}

// The reasons a review cycle fails the run.
const (
	BudgetExhausted = "remediation_budget_exhausted"
	CycleFailed     = "review_cycle_failed"
)

// Finding is one bound finding.
type Finding struct {
	ID          *string `json:"id"`
	Path        string  `json:"path"`
	Line        *int    `json:"line"`
	Severity    string  `json:"severity"`
	ContractRef *string `json:"contract_ref"`
	Problem     string  `json:"problem"`
	Remedy      string  `json:"remedy"`
}

// Reviewed is the base and head a review was made at.
type Reviewed struct {
	BaseSHA string `json:"base_sha"`
	HeadSHA string `json:"head_sha"`
}

// Findings is the bound review, findings.json.
type Findings struct {
	Reviewed    *Reviewed            `json:"reviewed"`
	Findings    []Finding            `json:"findings"`
	Assumptions []handoff.Assumption `json:"assumptions"`
	FollowUps   []string             `json:"follow_ups"`
	// The reviewer's outcome of each problem a step reported and didn't fix
	// (#289); a review of a run whose snapshot predates it has none.
	ReportedProblems []ProblemOutcome `json:"reported_problems"`
}

// Decision is the challenge's decision on one finding.
type Decision struct {
	FindingID      string               `json:"finding_id"`
	Decision       string               `json:"decision"`
	Invariant      string               `json:"invariant"`
	NarrowedRemedy *string              `json:"narrowed_remedy"`
	Assumptions    []handoff.Assumption `json:"assumptions"`
	FollowUps      []string             `json:"follow_ups"`
}

// Decisions are the effective decisions, decisions.json.
type Decisions struct {
	Decisions []Decision `json:"decisions"`
}

// The two decisions. No other is offered: nothing is left to the operator.
const (
	Accepted = "accepted"
	Rejected = "rejected"
)

// Verification is one cycle's verification.
type Verification struct {
	BaselineSHA string `json:"baseline_sha"`
	HeadSHA     string `json:"head_sha"`
	Results     []struct {
		FindingID string `json:"finding_id"`
		Verdict   string `json:"verdict"`
		Evidence  string `json:"evidence"`
		// The acceptance criterion a not_confirmable finding leaves
		// unproven; a snapshot from before #326 has none.
		Criterion *string `json:"criterion"`
	} `json:"results"`
	RejectedActedOn   []string `json:"rejected_acted_on"`
	UnexpectedChanges []struct {
		Path        string  `json:"path"`
		Explanation *string `json:"explanation"`
	} `json:"unexpected_changes"`
	NewRisks []struct {
		Severity    string `json:"severity"`
		Description string `json:"description"`
	} `json:"new_risks"`
	Assumptions []handoff.Assumption `json:"assumptions"`
	FollowUps   []string             `json:"follow_ups"`
}

// CycleRecord is what review.next found after one cycle.
type CycleRecord struct {
	Cycle      int      `json:"cycle"`
	Head       string   `json:"head"`
	Unresolved []string `json:"unresolved_ids"`
}

// Cycle is review-cycle.json. Forced are the accepted findings the challenge
// rejected, accepted because each cites what keeps a finding blocking
// (Blocking); a selection made before #25 has none.
type Cycle struct {
	V               int           `json:"v"`
	Reviewed        Reviewed      `json:"reviewed"`
	FindingsSHA256  string        `json:"findings_sha256"`
	DecisionsSHA256 string        `json:"decisions_sha256"`
	Accepted        []string      `json:"accepted"`
	Rejected        []string      `json:"rejected"`
	Forced          []string      `json:"forced"`
	Budget          int           `json:"budget"`
	Cycles          []CycleRecord `json:"cycles"`
	Outcome         *string       `json:"outcome"`
	// The accepted findings left as criteria not confirmed (#326), which no
	// later cycle fixes or verifies again.
	Unconfirmed []deliver.Unconfirmed `json:"unconfirmed,omitempty"`
	// Parked is the cycle that parked the run for the operator, 0 when none
	// did; Extra, the cycles added to the budget by a resume after such a
	// park, so the operator's work is checked again (#326).
	Parked int `json:"parked,omitempty"`
	Extra  int `json:"extra,omitempty"`
}

// budgetOf is the cycles c allows: the pinned budget, and those a resume
// after a park for the operator added.
func budgetOf(c *Cycle) int { return c.Budget + c.Extra }

// moved tells whether the accepted finding id was left as a criterion not
// confirmed.
func moved(c *Cycle, id string) bool {
	return slices.ContainsFunc(c.Unconfirmed, func(u deliver.Unconfirmed) bool { return u.FindingID == id })
}

// open is the accepted findings a cycle still fixes and verifies: all but
// those left as criteria not confirmed.
func open(c *Cycle) []string {
	return slices.DeleteFunc(slices.Clone(c.Accepted), func(id string) bool { return moved(c, id) })
}

// secRequirement is a Security requirement's ID, as the architecture's
// ## Security section numbers them.
var secRequirement = regexp.MustCompile(`\bSEC-[0-9]+\b`)

// Blocking is what a finding cites that keeps it blocking (OldFactory #127), or ""
// when it cites nothing that does: a contract_ref to the architecture's
// #technology-set, or to its #security section, where every finding breaks a
// SEC-<n>; or a SEC-<n> in its contract_ref, problem or remedy. Such a finding
// is always accepted.
func Blocking(f Finding) string {
	ref := ""
	if f.ContractRef != nil {
		ref = *f.ContractRef
	}
	if _, section, ok := strings.Cut(ref, "#"); ok {
		switch section = strings.ToLower(strings.TrimSpace(section)); section {
		case "technology-set", "security":
			return "#" + section
		}
	}
	for _, text := range []string{ref, f.Problem, f.Remedy} {
		if id := secRequirement.FindString(text); id != "" {
			return id
		}
	}
	return ""
}

// blocking maps each bound finding that is blocking to what it cites.
func blocking(f *Findings) map[string]string {
	out := map[string]string{}
	for _, x := range f.Findings {
		if x.ID == nil {
			continue
		}
		if why := Blocking(x); why != "" {
			out[*x.ID] = why
		}
	}
	return out
}

// cites lists ids, each blocking one with what it cites.
func cites(ids []string, why map[string]string) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if w := why[id]; w != "" {
			id += " (cites " + w + ")"
		}
		out = append(out, id)
	}
	return orNone(out)
}

// RemediationInput is one accepted finding in a cycle's remediation input:
// its narrowed remedy (else its own), the invariant it restores, and from
// cycle 2 the previous verifier's verdict and evidence, so a cycle never
// retries blind. Rejected findings and the challenger's rationale never enter
// it.
type RemediationInput struct {
	ID               string `json:"id"`
	Path             string `json:"path"`
	Line             *int   `json:"line"`
	Severity         string `json:"severity"`
	Problem          string `json:"problem"`
	Remedy           string `json:"remedy"`
	Invariant        string `json:"invariant"`
	PreviousVerdict  string `json:"previous_verdict,omitempty"`
	PreviousEvidence string `json:"previous_evidence,omitempty"`
}

// stop ends a built-in with a failed outcome: a refusal the operator fixes
// before a resume, or a review cycle that failed the run. Output is the
// step's result, when it has one; captures are its captures, so a loop's
// break_if on the step reads them rather than failing on a missing one.
type stop struct {
	reason, next string
	output       any
	captures     map[string]string
}

func (s *stop) Error() string { return s.reason + "; " + s.next }

// reviewRun is one run of a review built-in.
type reviewRun struct {
	ctx     context.Context
	in      steps.Input
	git     gitx.Repo
	schemas fs.FS
}

// cycleStep makes op a built-in: it opens the run's review and turns a stop
// into a failed outcome with the next action.
func cycleStep(op func(*reviewRun) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		if in.RunDir == "" || in.ProjectRoot == "" {
			return steps.Result{}, errors.New("a review step needs a run and its worktree")
		}
		schemas, err := handoff.Content(in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		r := &reviewRun{ctx: ctx, in: in, schemas: schemas, git: gitx.Repo{Dir: in.ProjectRoot}}
		res, err := op(r)
		var s *stop
		if errors.As(err, &s) {
			return steps.Result{Outcome: steps.Failed(s.reason, s.next), Output: s.output, Captures: s.captures}, nil
		}
		return res, err
	}
}

func (r *reviewRun) path(name string) string { return filepath.Join(r.in.RunDir, name) }

// resumeAfter is the next action that fixes something, then resumes the run.
func (r *reviewRun) resumeAfter(action string) string {
	return action + ", then `prodcaptain resume " + r.in.RunID() + "`"
}

func (r *reviewRun) refuse(next, format string, a ...any) error {
	return &stop{reason: fmt.Sprintf(format, a...), next: next}
}

func (r *reviewRun) head() (string, error) {
	out, err := r.git.Run(r.ctx, "rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(out), err
}

// read reads a record of the run folder, which must be a valid document of
// kind in the run's snapshot. A missing record is an fs.ErrNotExist.
func (r *reviewRun) read(name, kind string, v any, next string) error {
	data, err := os.ReadFile(r.path(name)) // #nosec G304 -- the run's own folder
	if err != nil {
		return err
	}
	if err := schema.Validate(r.schemas, kind, data); err != nil {
		var faults schema.Errors
		if !errors.As(err, &faults) {
			return err
		}
		return r.refuse(next, "%s is invalid: %v", name, faults)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return r.refuse(next, "%s: %v", name, err)
	}
	return nil
}

// findings reads the bound review.
func (r *reviewRun) findings() (*Findings, error) {
	var f Findings
	next := r.resumeAfter("run the review step")
	err := r.read(FindingsFile, "findings", &f, next)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && f.Reviewed == nil) {
		return nil, r.refuse(next, "no bound review in %s", FindingsFile)
	}
	return &f, err
}

// decisions reads the effective decisions, each accepted or rejected. Any
// other decision is refused before the schema is applied, so a run whose
// snapshot still allows one is refused too: nothing would show such a
// finding.
func (r *reviewRun) decisions() (*Decisions, error) {
	again := "run the challenge step again: " + r.in.AbandonThenRerun()
	data, err := os.ReadFile(r.path(DecisionsFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, r.refuse(r.resumeAfter("run the challenge step"), "no %s", DecisionsFile)
	}
	if err != nil {
		return nil, err
	}
	var loose Decisions
	if json.Unmarshal(data, &loose) == nil {
		for _, x := range loose.Decisions {
			if x.Decision != Accepted && x.Decision != Rejected {
				return nil, r.refuse(again, "%s is decided %q, neither %s nor %s: the review leaves no finding to you",
					x.FindingID, x.Decision, Accepted, Rejected)
			}
		}
	}
	var d Decisions
	if err := r.read(DecisionsFile, "challenge", &d, again); err != nil {
		return nil, err
	}
	return &d, nil
}

// load reads the bound review and the effective decisions, which must cover
// exactly the findings' IDs.
func (r *reviewRun) load() (*Findings, *Decisions, error) {
	f, err := r.findings()
	if err != nil {
		return nil, nil, err
	}
	d, err := r.decisions()
	if err != nil {
		return nil, nil, err
	}
	var ids, got []string
	for _, x := range f.Findings {
		if x.ID != nil {
			ids = append(ids, *x.ID)
		}
	}
	for _, x := range d.Decisions {
		got = append(got, x.FindingID)
	}
	slices.Sort(ids)
	slices.Sort(got)
	if !slices.Equal(ids, got) {
		return nil, nil, r.refuse("run the challenge step again: "+r.in.AbandonThenRerun(),
			"the decisions (%s) do not cover exactly the findings (%s)", orNone(got), orNone(ids))
	}
	return f, d, nil
}

// budget is the run's pinned remediation budget, with every later pin change
// applied.
func (r *reviewRun) budget() (int, error) {
	pins, err := profile.ReadPins(r.in.RunDir)
	if err != nil {
		return 0, fmt.Errorf("read the run's pins: %w", err)
	}
	limits := schema.Budgets["remediation"]
	n, ok := pins.Effective().Budgets["remediation"]
	if !ok {
		return limits.Default, nil
	}
	if n < 0 || n > limits.Ceiling {
		return 0, r.refuse(r.resumeAfter("set budgets.remediation from 0 to "+strconv.Itoa(limits.Ceiling)),
			"the remediation budget must be from 0 to %d, not %d", limits.Ceiling, n)
	}
	return n, nil
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// state reads review-cycle.json and checks that the findings and decisions it
// was selected from have not changed since.
func (r *reviewRun) state() (*Cycle, error) {
	var c Cycle
	data, err := os.ReadFile(r.path(CycleFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, r.refuse(r.resumeAfter("run the select step"), "no %s", CycleFile)
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", r.path(CycleFile), err)
	}
	for name, want := range map[string]string{FindingsFile: c.FindingsSHA256, DecisionsFile: c.DecisionsSHA256} {
		sum, err := fileSHA256(r.path(name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if sum != want {
			return nil, r.refuse("run the review cycle again from the select step: "+r.in.AbandonThenRerun(),
				"%s changed after the accepted findings were selected", name)
		}
	}
	return &c, nil
}

func (r *reviewRun) writeState(c *Cycle) error {
	return stateio.WriteJSONDurable(r.path(CycleFile), c)
}

// cycle is the cycle a built-in acts on: with.cycle, counted from 1, or
// with.index, a loop's index, counted from 0.
func cycle(in steps.Input) (int, error) {
	if text := in.With["cycle"]; text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 {
			return 0, fmt.Errorf("with.cycle must be a positive number, not %q", text)
		}
		return n, nil
	}
	if text := in.With["index"]; text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("with.index must be a loop's index, from 0, not %q", text)
		}
		return n + 1, nil
	}
	return 0, errors.New("give the cycle as with.cycle (from 1) or with.index (a loop's index, from 0)")
}

// selectFindings is review.select. It runs after the challenge, at the
// reviewed head. A finding that cites the technology set or a SEC-<n> is
// accepted whatever the challenge decided, and recorded as forced.
func (r *reviewRun) selectFindings() (steps.Result, error) {
	f, d, err := r.load()
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	if head != f.Reviewed.HeadSHA {
		return steps.Result{}, r.refuse(r.resumeAfter("restore HEAD to "+f.Reviewed.HeadSHA)+"; or "+r.in.AbandonThenRerun(),
			"stale findings: HEAD moved (reviewed %s, now %s)", f.Reviewed.HeadSHA, head)
	}
	fsum, err := fileSHA256(r.path(FindingsFile))
	if err != nil {
		return steps.Result{}, err
	}
	sum, err := fileSHA256(r.path(DecisionsFile))
	if err != nil {
		return steps.Result{}, err
	}
	c := Cycle{V: 1, Reviewed: *f.Reviewed, FindingsSHA256: fsum, DecisionsSHA256: sum, Accepted: []string{}, Rejected: []string{}, Forced: []string{}, Cycles: []CycleRecord{}}
	// A blocking finding the challenge rejected is accepted all the same,
	// with its own remedy: a rejection narrows none.
	why := blocking(f)
	for _, x := range d.Decisions {
		switch {
		case x.Decision == Accepted:
			c.Accepted = append(c.Accepted, x.FindingID)
		case why[x.FindingID] != "":
			c.Accepted = append(c.Accepted, x.FindingID)
			c.Forced = append(c.Forced, x.FindingID)
		default:
			c.Rejected = append(c.Rejected, x.FindingID)
		}
	}
	// A resume of the same review keeps the budget, the cycles it counted and
	// their evidence. A new selection starts with none: an earlier
	// selection's evidence is removed before review-cycle.json names the new
	// one, so an interrupted select removes it again on resume.
	var old Cycle
	if data, err := os.ReadFile(r.path(CycleFile)); err == nil && json.Unmarshal(data, &old) == nil && // #nosec G304 -- the run's own folder
		old.Reviewed == c.Reviewed && old.FindingsSHA256 == c.FindingsSHA256 && old.DecisionsSHA256 == c.DecisionsSHA256 {
		c.Budget, c.Cycles, c.Outcome = old.Budget, old.Cycles, old.Outcome
		c.Unconfirmed, c.Parked, c.Extra = old.Unconfirmed, old.Parked, old.Extra
	} else {
		if c.Budget, err = r.budget(); err != nil {
			return steps.Result{}, err
		}
		if err := r.removeEvidence(); err != nil {
			return steps.Result{}, err
		}
	}
	if err := r.writeState(&c); err != nil {
		return steps.Result{}, err
	}
	pins, err := profile.ReadPins(r.in.RunDir)
	if err != nil {
		return steps.Result{}, fmt.Errorf("read the run's pins: %w", err)
	}
	ind, err := selection.WriteIndependence(r.in.RunDir, pins)
	if err != nil {
		return steps.Result{}, err
	}
	if len(c.Accepted) > 0 && c.Budget == 0 {
		return steps.Result{}, r.exhausted(&c, c.Accepted)
	}
	captures := map[string]string{
		"accepted_count": strconv.Itoa(len(c.Accepted)),
		"rejected_count": strconv.Itoa(len(c.Rejected)),
		"accepted":       strings.Join(c.Accepted, " "),
		"forced":         strings.Join(c.Forced, " "),
		"budget":         strconv.Itoa(c.Budget),
		"reviewed_head":  c.Reviewed.HeadSHA,
		"independence":   ind.Status,
	}
	return steps.Result{Outcome: steps.OK(), Output: c, Captures: captures}, nil
}

// removeEvidence removes every cycle's verification, remediation and
// remediation handoff, and the readiness and summary records made from them:
// they count only for the selection that produced them. The step that ends
// the new selection writes the records again.
func (r *reviewRun) removeEvidence() error {
	names := []string{ReadinessFile, SummaryFile}
	for n := 1; n <= schema.Budgets["remediation"].Ceiling; n++ {
		names = append(names, VerificationFile(n), RemediationFile(n), RemediationHandoffFile(n))
	}
	for _, name := range names {
		if err := os.Remove(r.path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// cycleStart is the head cycle n starts from: the head review.next recorded
// when cycle n-1 ended, whether or not that cycle was verified; for cycle 1,
// the reviewed head.
func (r *reviewRun) cycleStart(c *Cycle, n int) (string, error) {
	if n == 1 {
		return c.Reviewed.HeadSHA, nil
	}
	for _, x := range c.Cycles {
		if x.Cycle == n-1 {
			return x.Head, nil
		}
	}
	return "", r.refuse(r.resumeAfter(fmt.Sprintf("run the review.next step for cycle %d", n-1)),
		"cycle %d can't start: %s records no end of cycle %d", n, CycleFile, n-1)
}

// unresolvedSoFar is what the latest cycle left unresolved, or every accepted
// finding before the first cycle.
func unresolvedSoFar(c *Cycle) []string {
	if len(c.Cycles) > 0 {
		return c.Cycles[len(c.Cycles)-1].Unresolved
	}
	return c.Accepted
}

// prompt is review.prompt: it writes cycle n's remediation input. Cycle n
// must start at its recorded head, so the findings describe the code the
// remediation changes.
func (r *reviewRun) prompt() (steps.Result, error) {
	n, err := cycle(r.in)
	if err != nil {
		return steps.Result{}, err
	}
	c, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	if n > budgetOf(c) {
		return steps.Result{}, r.exhausted(c, unresolvedSoFar(c))
	}
	f, d, err := r.load()
	if err != nil {
		return steps.Result{}, err
	}
	start, err := r.cycleStart(c, n)
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	if head != start {
		return steps.Result{}, r.refuse(r.resumeAfter("restore HEAD to "+start)+"; or "+r.in.AbandonThenRerun(),
			"stale findings: HEAD moved (cycle %d starts at %s, now %s)", n, start, head)
	}
	narrowed, invariant := map[string]string{}, map[string]string{}
	for _, x := range d.Decisions {
		invariant[x.FindingID] = x.Invariant
		if x.Decision == Accepted && x.NarrowedRemedy != nil && strings.TrimSpace(*x.NarrowedRemedy) != "" {
			narrowed[x.FindingID] = *x.NarrowedRemedy
		}
	}
	verdicts, evidence := map[string]string{}, map[string]string{}
	if n > 1 {
		var v Verification
		err := r.read(VerificationFile(n-1), "verification", &v, r.resumeAfter(fmt.Sprintf("run the verify step for cycle %d", n-1)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, err
		}
		for _, x := range v.Results {
			verdicts[x.FindingID], evidence[x.FindingID] = x.Verdict, x.Evidence
		}
	}
	input := []RemediationInput{}
	for _, x := range f.Findings {
		if x.ID == nil || !slices.Contains(open(c), *x.ID) {
			continue
		}
		e := RemediationInput{ID: *x.ID, Path: x.Path, Line: x.Line, Severity: x.Severity, Problem: x.Problem, Remedy: x.Remedy, Invariant: invariant[*x.ID]}
		if s, ok := narrowed[*x.ID]; ok {
			e.Remedy = s
		}
		if n > 1 {
			e.PreviousVerdict, e.PreviousEvidence = verdicts[*x.ID], evidence[*x.ID]
			if e.PreviousVerdict == "" {
				e.PreviousVerdict = "missing"
			}
		}
		input = append(input, e)
	}
	rel := InputRel(r.in.RunID(), n)
	// The run folder's checks come first, so the input never changes a file
	// git tracks; it is written by rename, which replaces a link.
	if o, err := prompt.CheckWorkDir(r.ctx, r.in.ProjectRoot, r.in.RunID(), filepath.Base(filepath.Dir(rel))); err != nil || o != nil {
		if err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: *o}, nil
	}
	if err := stateio.WriteJSONDurable(filepath.Join(r.in.ProjectRoot, rel), input); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"cycle": strconv.Itoa(n), "input": rel, "accepted_count": strconv.Itoa(len(input))}
	return steps.Result{Outcome: steps.OK(), Output: map[string]any{"cycle": n, "input": rel, "accepted": c.Accepted}, Captures: captures}, nil
}

// check is what a verification says about the accepted findings at HEAD: the
// IDs it leaves unresolved, and the problems another cycle, which sees only
// the accepted findings, can't fix. A verification of another baseline or
// head says nothing about this one, so every accepted ID stays unresolved.
func (r *reviewRun) check(f *Findings, c *Cycle, head, name string, v *Verification) (unresolved, problems []string, err error) {
	if v.BaselineSHA != c.Reviewed.HeadSHA {
		problems = append(problems, fmt.Sprintf("%s: baseline %s is not the reviewed head %s", name, v.BaselineSHA, c.Reviewed.HeadSHA))
	}
	if v.HeadSHA != head {
		problems = append(problems, fmt.Sprintf("%s is for %s, not HEAD %s", name, v.HeadSHA, head))
	}
	if len(problems) > 0 {
		return open(c), problems, nil
	}
	verdicts := map[string]string{}
	for _, x := range v.Results {
		verdicts[x.FindingID] = x.Verdict
	}
	unresolved = []string{}
	for _, id := range open(c) {
		if verdicts[id] != Resolved {
			unresolved = append(unresolved, id)
		}
	}
	if len(v.RejectedActedOn) > 0 {
		problems = append(problems, "rejected findings acted on: "+strings.Join(v.RejectedActedOn, " "))
	}
	for _, x := range v.NewRisks {
		if x.Severity == "high" {
			problems = append(problems, "new high-severity risk: "+x.Description)
		}
	}
	un, err := r.unexplained(f, c, head, v)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range un {
		problems = append(problems, "unexplained change "+p)
	}
	return unresolved, problems, nil
}

// unexplained lists the paths changed since the reviewed head that no
// accepted finding names and the verifier did not explain.
func (r *reviewRun) unexplained(f *Findings, c *Cycle, head string, v *Verification) ([]string, error) {
	out, err := r.git.Run(r.ctx, "diff", "--no-renames", "--name-only", "-z", c.Reviewed.HeadSHA, head, "--")
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	for _, x := range f.Findings {
		if x.ID != nil && slices.Contains(c.Accepted, *x.ID) {
			named[x.Path] = true
		}
	}
	for _, x := range v.UnexpectedChanges {
		if x.Explanation != nil && strings.TrimSpace(*x.Explanation) != "" {
			named[x.Path] = true
		}
	}
	var un []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" && !named[p] {
			un = append(un, p)
		}
	}
	return un, nil
}

// next is review.next, after cycle n's verification. With every accepted
// finding resolved the cycle is done. It fails the run when the verification
// found what another cycle can't fix (a verification of another baseline or
// head, a rejected finding acted on, an unexplained change, a new
// high-severity risk), and when cycle n was the last the budget allows.
// Otherwise the next cycle starts, whatever the findings left unresolved.
// With no finding accepted, the cycle is done whatever the budget, and no
// remediation cycle is recorded. A cycle beyond the budget is refused, and
// nothing is recorded for it.
func (r *reviewRun) next() (steps.Result, error) {
	n, err := cycle(r.in)
	if err != nil {
		return steps.Result{}, err
	}
	c, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	if len(c.Accepted) == 0 {
		captures := map[string]string{"cycle": strconv.Itoa(n), "done": "true", "unresolved": "", "unresolved_count": "0"}
		return steps.Result{Outcome: steps.OK(), Output: map[string]any{"cycle": n, "done": true}, Captures: captures}, nil
	}
	if n > budgetOf(c) {
		return steps.Result{}, r.refuse(r.resumeAfter(fmt.Sprintf("run review.next for a cycle from 1 to %d", budgetOf(c))),
			"cycle %d is beyond the remediation budget of %d cycles", n, budgetOf(c))
	}
	// A resume of the cycle that parked for the operator: the next fix round
	// and its verifier check the finding again.
	if c.Parked == n {
		return r.afterOperator(c, n)
	}
	f, _, err := r.load()
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	unresolved, problems := open(c), []string(nil)
	var v Verification
	name := VerificationFile(n)
	err = r.read(name, "verification", &v, r.resumeAfter(fmt.Sprintf("run the verify step for cycle %d again", n)))
	verified := err == nil
	switch {
	case err == nil:
		if unresolved, problems, err = r.check(f, c, head, name, &v); err != nil {
			return steps.Result{}, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return steps.Result{}, err
	}
	h, _, err := handoff.ReadRound(r.in.RunDir, n)
	if err != nil {
		return steps.Result{}, err
	}
	start, err := r.cycleStart(c, n)
	if err != nil {
		return steps.Result{}, err
	}
	if start == head && !h.Review.Answers() {
		// A round with no file change, no proof and no description resolves
		// nothing (#326): what it started with stays unresolved, whatever the
		// verifier said.
		for _, id := range r.unresolvedAt(c, n) {
			if !slices.Contains(unresolved, id) && !moved(c, id) {
				unresolved = append(unresolved, id)
			}
		}
	} else if verified && len(problems) == 0 {
		unresolved = r.leaveUnconfirmed(f, c, &v, h.Review, unresolved)
	}
	rec := CycleRecord{Cycle: n, Head: head, Unresolved: unresolved}
	c.Cycles = append(slices.DeleteFunc(c.Cycles, func(x CycleRecord) bool { return x.Cycle >= n }), rec)
	if len(problems) > 0 {
		next := "read " + VerificationFile(n) + " and " + r.byHand()
		return steps.Result{}, r.fail(c, CycleFailed+": "+strings.Join(problems, "; "), unresolved, next)
	}
	done := len(unresolved) == 0
	if !done {
		if res, parked, err := r.parkForOperator(c, n, h.Review, unresolved); err != nil || parked {
			return res, err
		}
	}
	if !done && n >= budgetOf(c) {
		return steps.Result{}, r.exhausted(c, unresolved)
	}
	c.Outcome = nil
	if err := r.writeState(c); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{
		"cycle":            strconv.Itoa(n),
		"done":             strconv.FormatBool(done),
		"unresolved":       strings.Join(unresolved, " "),
		"unresolved_count": strconv.Itoa(len(unresolved)),
	}
	if !done {
		captures["next_cycle"] = strconv.Itoa(n + 1)
	}
	return steps.Result{Outcome: steps.OK(), Output: rec, Captures: captures}, nil
}

// unresolvedAt is what cycle n started with: what cycle n-1 left unresolved,
// or every open finding for cycle 1.
func (r *reviewRun) unresolvedAt(c *Cycle, n int) []string {
	for _, x := range c.Cycles {
		if x.Cycle == n-1 {
			return x.Unresolved
		}
	}
	return open(c)
}

// leaveUnconfirmed takes out of unresolved each finding the cycle leaves as a
// criterion not confirmed (J3.10, #326), and records it in c. It must be all
// three: the fix step said what evidence is missing and why no step can
// produce it (review.missing_evidence); the verifier agreed (not_confirmable)
// and named the acceptance criterion it leaves unproven; and the run delivers
// an issue, whose record keeps the criterion. Neither alone decides it. A
// finding that cites the technology set or a SEC-<n> is never left so: it
// stays blocking (OldFactory #127).
func (r *reviewRun) leaveUnconfirmed(f *Findings, c *Cycle, v *Verification, review *handoff.Review, unresolved []string) []string {
	if review == nil || len(review.MissingEvidence) == 0 || r.issue() == 0 {
		return unresolved
	}
	claims := map[string]handoff.MissingEvidence{}
	for _, x := range review.MissingEvidence {
		claims[x.FindingID] = x
	}
	why := blocking(f)
	for _, x := range v.Results {
		claim, said := claims[x.FindingID]
		if x.Verdict != NotConfirmable || !said || x.Criterion == nil || strings.TrimSpace(*x.Criterion) == "" ||
			why[x.FindingID] != "" || !slices.Contains(unresolved, x.FindingID) || moved(c, x.FindingID) {
			continue
		}
		c.Unconfirmed = append(c.Unconfirmed, deliver.Unconfirmed{FindingID: x.FindingID, Criterion: strings.TrimSpace(*x.Criterion), Missing: claim.Missing})
		unresolved = slices.DeleteFunc(unresolved, func(id string) bool { return id == x.FindingID })
	}
	return unresolved
}

// issue is the issue the run delivers, 0 for none, as in a review of a pull
// request.
func (r *reviewRun) issue() int {
	if x, err := fetch.ReadIssue(r.in.RunDir); err == nil {
		return x.Number
	}
	return 0
}

// parkForOperator parks the run when every finding cycle n left unresolved is
// one its fix step said no step of the run can fix, with what the operator
// has to do (#326): the other findings were fixed, and another fix round
// can't do it. The next action is that work, then a resume, whose next fix
// round and verifier check the findings again (afterOperator).
func (r *reviewRun) parkForOperator(c *Cycle, n int, review *handoff.Review, unresolved []string) (steps.Result, bool, error) {
	if review == nil || len(review.OperatorNeeded) == 0 {
		return steps.Result{}, false, nil
	}
	actions := map[string]string{}
	for _, x := range review.OperatorNeeded {
		actions[x.FindingID] = oneLine(x.Action)
	}
	var named, todo []string
	for _, id := range unresolved {
		if actions[id] == "" {
			return steps.Result{}, false, nil
		}
		named = append(named, id+": "+actions[id])
		todo = append(todo, actions[id])
	}
	c.Parked, c.Outcome = n, nil
	if err := r.writeState(c); err != nil {
		return steps.Result{}, false, err
	}
	reason := "no step of the run can fix " + strings.Join(unresolved, " ") + ", which needs the operator: " + strings.Join(named, "; ")
	next := strings.Join(todo, "; ") + "; then `prodcaptain resume " + r.in.RunID() + "`: the next fix round and its verifier check " + strings.Join(unresolved, " ") + " again, and the run goes on"
	captures := map[string]string{"cycle": strconv.Itoa(n), "done": "false", "unresolved": strings.Join(unresolved, " "), "unresolved_count": strconv.Itoa(len(unresolved))}
	return steps.Result{Outcome: steps.Blocked(reason, next), Output: CycleRecord{Cycle: n, Unresolved: unresolved}, Captures: captures}, true, nil
}

// afterOperator is review.next resumed after cycle n parked for the operator:
// cycle n+1 starts, beyond the budget if need be, up to its ceiling, so the
// operator's work is checked again and the run never needs to start over.
func (r *reviewRun) afterOperator(c *Cycle, n int) (steps.Result, error) {
	var rec CycleRecord
	for _, x := range c.Cycles {
		if x.Cycle == n {
			rec = x
		}
	}
	c.Parked = 0
	if n >= budgetOf(c) {
		if budgetOf(c) >= schema.Budgets["remediation"].Ceiling {
			return steps.Result{}, r.exhausted(c, rec.Unresolved)
		}
		c.Extra++
	}
	if err := r.writeState(c); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{
		"cycle": strconv.Itoa(n), "done": "false", "next_cycle": strconv.Itoa(n + 1),
		"unresolved": strings.Join(rec.Unresolved, " "), "unresolved_count": strconv.Itoa(len(rec.Unresolved)),
	}
	return steps.Result{Outcome: steps.OK(), Output: rec, Captures: captures}, nil
}

// byHand is the rest of the next action of a review cycle that can't go on
// by itself. The pull request stays open with its checks: the operator
// corrects it by hand and has it reviewed again, which repeats only its
// checks and review, never the whole delivery (#326).
func (r *reviewRun) byHand() string {
	what, review := "the pull request", "`prodcaptain run review-pr pr=<number>`"
	if l, err := deliver.ReadLedger(r.in.RunDir); err == nil && l.PR != nil && l.PR.Number > 0 {
		n := strconv.Itoa(l.PR.Number)
		what, review = "pull request #"+n, "`prodcaptain run review-pr pr="+n+"`"
	}
	return SummaryFile + " in the run folder; correct " + what + " by hand, then end this run with `prodcaptain abandon " + r.in.RunID() +
		"` and review it again with " + review + ", which runs only its checks and review again"
}

// exhausted fails the run: the budget is spent with findings unresolved.
func (r *reviewRun) exhausted(c *Cycle, unresolved []string) error {
	next := "read " + r.byHand()
	return r.fail(c, fmt.Sprintf("%s: the remediation budget of %d cycles is spent; unresolved: %s", BudgetExhausted, budgetOf(c), orNone(unresolved)), unresolved, next)
}

// Failure is the result of a review cycle that failed the run.
type Failure struct {
	Outcome    string   `json:"outcome"`
	Reason     string   `json:"reason"`
	Unresolved []string `json:"unresolved"`
	Next       string   `json:"next"`
}

// fail records the failed outcome in review-cycle.json and summary.json, and
// is the stop that fails the step. An exhausted budget is never a success.
func (r *reviewRun) fail(c *Cycle, reason string, unresolved []string, next string) error {
	outcome := "failed"
	c.Outcome = &outcome
	if err := r.writeState(c); err != nil {
		return err
	}
	unresolved = nonNil(unresolved)
	if _, err := writeSummary(r.ctx, r.in, summaryOptions{outcome: outcome, reason: reason, unresolved: unresolved, file: SummaryFile}); err != nil {
		return err
	}
	captures := map[string]string{"done": "false", "unresolved": strings.Join(unresolved, ","), "unresolved_count": strconv.Itoa(len(unresolved))}
	return &stop{reason: reason, next: next, output: Failure{Outcome: outcome, Reason: reason, Unresolved: unresolved, Next: next}, captures: captures}
}

// lastCycleProblems is what keeps the last cycle review.next recorded from
// counting for readiness: a cycle beyond the pinned budget, one that left
// findings unresolved or ended at another head, or a verification that no
// longer passes as review.next found it. A verification of a cycle
// review.next never recorded counts for nothing.
func (r *reviewRun) lastCycleProblems(f *Findings, c *Cycle, head string) ([]string, error) {
	if len(c.Cycles) == 0 {
		return []string{"no verification of the accepted findings"}, nil
	}
	why := blocking(f)
	last := c.Cycles[len(c.Cycles)-1]
	switch {
	case last.Cycle > budgetOf(c):
		return []string{fmt.Sprintf("cycle %d is beyond the remediation budget of %d cycles", last.Cycle, budgetOf(c))}, nil
	case len(last.Unresolved) > 0:
		return []string{"unresolved: " + cites(last.Unresolved, why)}, nil
	case last.Head != head:
		return []string{fmt.Sprintf("cycle %d ended at %s, not HEAD %s", last.Cycle, last.Head, head)}, nil
	}
	name := VerificationFile(last.Cycle)
	var v Verification
	err := r.read(name, "verification", &v, r.resumeAfter(fmt.Sprintf("run the verify step for cycle %d again", last.Cycle)))
	if errors.Is(err, fs.ErrNotExist) {
		return []string{"no verification of the accepted findings in cycle " + strconv.Itoa(last.Cycle)}, nil
	}
	if err != nil {
		return nil, err
	}
	unresolved, problems, err := r.check(f, c, head, name, &v)
	if err != nil {
		return nil, err
	}
	if len(problems) == 0 && len(unresolved) > 0 {
		problems = append(problems, "unresolved: "+cites(unresolved, why))
	}
	return problems, nil
}

// readiness is review.readiness. It writes readiness.json, in the summary's
// format with the outcome ready, only when:
//
//   - the last cycle review.next recorded, within the pinned budget, ended at
//     HEAD with every accepted finding resolved, by a verification that
//     found nothing else. With no finding accepted, no cycle is needed, and
//     HEAD must be the reviewed head: no verification covers a later commit;
//   - a PR is recorded, and HEAD is the head recorded on it (delivery.json's
//     pr and pushed: a missing record is never a pass);
//   - the profile's required checks passed on HEAD's tree (checks.require's
//     rule).
//
// A finding that cites the technology set or a SEC-<n> must be among the
// accepted ones, resolved like any other: a selection made before #25, which
// could reject one, is refused.
//
// Assumptions, follow-ups and a reduced independence don't block readiness:
// the record shows them. So does the readiness comment, captured as comment
// for comment.post (Comment).
func (r *reviewRun) readiness() (steps.Result, error) {
	c, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	if c.Outcome != nil && *c.Outcome == "failed" {
		return steps.Result{}, r.refuse("read "+r.byHand(), "not ready: the review cycle failed")
	}
	f, _, err := r.load()
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	var problems []string
	why := blocking(f)
	for _, x := range f.Findings {
		if x.ID != nil && why[*x.ID] != "" && !slices.Contains(c.Accepted, *x.ID) {
			problems = append(problems, fmt.Sprintf("%s cites %s and was not accepted, which such a finding always is: select the findings again", *x.ID, why[*x.ID]))
		}
	}
	if len(c.Accepted) > 0 {
		found, err := r.lastCycleProblems(f, c, head)
		if err != nil {
			return steps.Result{}, err
		}
		problems = append(problems, found...)
	} else if head != c.Reviewed.HeadSHA {
		problems = append(problems, fmt.Sprintf("HEAD %s is not the reviewed head %s, and with no finding accepted no verification covers it", head, c.Reviewed.HeadSHA))
	}
	ledger, err := deliver.ReadLedger(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if ledger.PR == nil || ledger.PR.Number == 0 {
		problems = append(problems, fmt.Sprintf("no PR is recorded (%s has none): open the PR", deliver.LedgerFile))
	}
	switch ledger.Pushed {
	case "":
		problems = append(problems, fmt.Sprintf("no head is recorded on the PR (%s has none): push HEAD to the PR", deliver.LedgerFile))
	case head:
	default:
		problems = append(problems, fmt.Sprintf("the head pushed to the PR, %s, is not HEAD %s", ledger.Pushed, head))
	}
	// Each problem a step reported and didn't fix needs the outcome a review
	// gives it (J3.8): one reported by the last remediation has none yet.
	var reports Reports
	if ok, err := r.reportsProblems(); err != nil {
		return steps.Result{}, err
	} else if ok {
		if reports, err = gatherReported(r.in.RunDir); err != nil {
			return steps.Result{}, err
		}
	}
	var pendingIDs []string
	for _, p := range reports.pending() {
		pendingIDs = append(pendingIDs, p.ID+" ("+p.From+")")
	}
	if len(pendingIDs) > 0 {
		problems = append(problems, "reported problems with no outcome from a review: "+strings.Join(pendingIDs, ", "))
	}
	tree, err := r.git.Run(r.ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return steps.Result{}, err
	}
	tree = strings.TrimSpace(tree)
	found, failed, err := checks.Runner{}.Certify(r.in.RunDir, tree)
	if err != nil {
		return steps.Result{}, err
	}
	next := r.resumeAfter("resolve them")
	if len(failed) > 0 {
		// The checks ran at earlier steps, which a resume doesn't run again:
		// it would read the same results. A new run, which a failed run's
		// rerun starts, checks the PR's head again, and settles every other
		// problem with it (#251).
		problems = append(problems, "the required checks did not all pass on HEAD's tree "+tree+": "+strings.Join(failed, "; "))
		next = "read each failed check's output in the run folder's " + checks.CertDir + "/" + tree + "/ and fix its cause, then run it again with `prodcaptain rerun " + r.in.RunID() + "`"
	}
	if len(pendingIDs) > 0 && len(failed) == 0 {
		// No review follows a remediation in this run. The next run on the
		// pull request reviews it and receives each problem this run left with
		// no outcome (#289, gatherReported). With its checks passed, that is
		// review-pr, which runs only the checks and the review again, never the
		// whole delivery (J3.8, #326); with no pull request, the re-run.
		next = "the problems are in " + ReportedFile + " in the run folder; `prodcaptain rerun " + r.in.RunID() + "` starts a run whose review gives each one its outcome"
		if ledger.PR != nil && ledger.PR.Number > 0 {
			n := strconv.Itoa(ledger.PR.Number)
			next = "the problems are in " + ReportedFile + " in the run folder; end this run with `prodcaptain abandon " + r.in.RunID() +
				"`, then `prodcaptain run review-pr pr=" + n + "`: its review gives each one its outcome, and it runs only the checks and the review of pull request #" + n + " again"
		}
	}
	if len(problems) > 0 {
		return steps.Result{}, r.refuse(next, "not ready: %s", strings.Join(problems, "; "))
	}
	// In Local CI, the head is ready only with its passing local result on
	// GitHub, which the base branch's required check reads (ADR-029). A head
	// whose checks didn't all pass never gets there.
	local, err := (deliver.Deliverer{}).LocalResult(r.ctx, r.in, head, tree)
	if err != nil {
		return steps.Result{}, err
	}
	if local.Status != steps.StatusOK {
		return steps.Result{}, r.refuse(local.Next, "not ready: the local result is not on %s: %s", head, local.Reason)
	}
	s, err := writeSummary(r.ctx, r.in, summaryOptions{outcome: "ready", unresolved: []string{}, file: ReadinessFile})
	if err != nil {
		return steps.Result{}, err
	}
	// The criteria the implementation couldn't confirm are the run's result,
	// after the merge too, until each has its outcome (J3.10): kept in the
	// issue's record, which outlives the run.
	issue := 0
	if x, err := fetch.ReadIssue(r.in.RunDir); err == nil {
		issue = x.Number
	}
	unconfirmed, err := r.recordCriteria(issue, ledger.PR.Number, c)
	if err != nil {
		return steps.Result{}, err
	}
	comment := Comment(r.in.RunDir, s, f, c, tree, found) + whatWasNotDone(reports, unconfirmed)
	captures := map[string]string{"outcome": s.Outcome, "file": r.path(ReadinessFile), "head_sha": head, "comment": comment}
	if s.Independence != nil {
		captures["independence"] = *s.Independence
	}
	return steps.Result{Outcome: steps.OK(), Output: s, Captures: captures}, nil
}

func orNone(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, " ")
}
