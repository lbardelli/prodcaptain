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
	"prodcaptain/internal/factory/criteria"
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

// The review cycle's built-ins. The read-only review,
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
//     lets the next cycle start. With every accepted finding resolved and a
//     problem a fix round reported with no outcome yet, it asks for a later
//     review instead (#338, J3.8).
//   - the later review, after cycle n: review.inputs, review.bind and
//     review.select with the cycle. A fresh reviewer gives each such problem
//     its outcome, a fresh challenger decides the findings it makes, and
//     review.select adds the accepted ones to the selection: the next cycle,
//     within the same budget, fixes them. The earlier findings, decisions,
//     verifications and problem outcomes all stay.
//   - review.readiness: writes readiness.json, the head the operator approves
//     by merging the PR: the PR's recorded head, its tree certified by the
//     required checks, after a cycle within the budget resolved every
//     accepted finding there.
//
// The review never asks the operator a question:
// a decision is accepted or rejected, and an unresolved finding goes to the
// next cycle while budget remains. There are no deferred findings.
//
// A finding that cites the architecture's technology set or a Security
// requirement stays blocking: review.select accepts it whatever the
// challenge decided, and review.readiness refuses while one is unresolved.

// The built-ins this file registers.
const (
	SelectName    = "review.select"
	PromptName    = "review.prompt"
	NextName      = "review.next"
	ReadinessName = "review.readiness"
	// Prompt2Name is PromptName with the capture note, what the fix step is
	// told of the criteria recorded before the implementation (#68): only
	// it captures it (ADR-003), so the shipped snapshots keep their
	// captures.
	Prompt2Name = "review.prompt@2"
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

// LaterFindingsFile is the bound later review after cycle n (schema
// findings), in the run folder (#338).
func LaterFindingsFile(n int) string { return fmt.Sprintf("findings-%d.json", n) }

// LaterDecisionsFile is the challenger's decisions on the later review after
// cycle n (schema challenge), its answer, in the run folder.
func LaterDecisionsFile(n int) string { return fmt.Sprintf(prompt.AnswersDir+"/decisions-%d.json", n) }

// LaterReviewKey is review.next's input that says the workflow runs a later
// review: a snapshot from before #338 has none, and readiness then waits for
// the next run's review, as it did.
const LaterReviewKey = "later_review"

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
	// Later is each later review, of the problems fix rounds reported
	// (#338). Accepted, Rejected and Forced hold its findings too, and the
	// record of the cycle it followed holds the ones it accepted as
	// unresolved: the next cycle fixes them.
	Later []LaterReview `json:"later,omitempty"`
}

// LaterReview is the later review after cycle Cycle: the head it reviewed,
// the SHA-256 of its bound findings (LaterFindingsFile) and decisions
// (LaterDecisionsFile) when they were selected, and what it accepted, forced
// and rejected.
type LaterReview struct {
	Cycle           int      `json:"cycle"`
	Reviewed        Reviewed `json:"reviewed"`
	FindingsSHA256  string   `json:"findings_sha256"`
	DecisionsSHA256 string   `json:"decisions_sha256"`
	Accepted        []string `json:"accepted"`
	Rejected        []string `json:"rejected"`
	Forced          []string `json:"forced"`
}

// laterAt is the later review after cycle n, or nil.
func laterAt(c *Cycle, n int) *LaterReview {
	for i := range c.Later {
		if c.Later[i].Cycle == n {
			return &c.Later[i]
		}
	}
	return nil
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

// Blocking is what a finding cites that keeps it blocking, or ""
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
func (r *reviewRun) findings() (*Findings, error) { return r.findingsAt(FindingsFile) }

// findingsAt reads the bound review in the run folder's file name.
func (r *reviewRun) findingsAt(name string) (*Findings, error) {
	var f Findings
	next := r.resumeAfter("run the review step")
	err := r.read(name, "findings", &f, next)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && f.Reviewed == nil) {
		return nil, r.refuse(next, "no bound review in %s", name)
	}
	return &f, err
}

// decisions reads the effective decisions, each accepted or rejected. Any
// other decision is refused before the schema is applied, so a run whose
// snapshot still allows one is refused too: nothing would show such a
// finding.
func (r *reviewRun) decisions() (*Decisions, error) { return r.decisionsAt(DecisionsFile) }

// decisionsAt reads the decisions in the run folder's file name, as
// decisions does.
func (r *reviewRun) decisionsAt(name string) (*Decisions, error) {
	again := r.challengeAgain(name)
	data, err := os.ReadFile(r.path(name)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, r.refuse(r.resumeAfter("run the challenge step"), "no %s", name)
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
	if err := r.read(name, "challenge", &d, again); err != nil {
		return nil, err
	}
	return &d, nil
}

// load reads the bound review and the effective decisions, which must cover
// exactly the findings' IDs.
func (r *reviewRun) load() (*Findings, *Decisions, error) {
	return r.loadAt(FindingsFile, DecisionsFile)
}

// all reads every review of the selection c and its decisions: the first
// review's, then each later review's (#338), in the order they were made.
// The findings keep the first review's reviewed range, from which every
// cycle's verification starts.
func (r *reviewRun) all(c *Cycle) (*Findings, *Decisions, error) {
	f, d, err := r.load()
	if err != nil {
		return nil, nil, err
	}
	for _, l := range c.Later {
		lf, ld, err := r.loadAt(LaterFindingsFile(l.Cycle), LaterDecisionsFile(l.Cycle))
		if err != nil {
			return nil, nil, err
		}
		f.Findings = append(f.Findings, lf.Findings...)
		d.Decisions = append(d.Decisions, ld.Decisions...)
	}
	return f, d, nil
}

// loadAt is load of the review and decisions in the run folder's files
// findings and decisions.
func (r *reviewRun) loadAt(findings, decisions string) (*Findings, *Decisions, error) {
	f, err := r.findingsAt(findings)
	if err != nil {
		return nil, nil, err
	}
	d, err := r.decisionsAt(decisions)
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
		return nil, nil, r.refuse(r.challengeAgain(decisions),
			"the decisions (%s) do not cover exactly the findings (%s)", orNone(got), orNone(ids))
	}
	return f, d, nil
}

// challengeAgain is the next action that has the challenge whose decisions
// are the run folder's file name made again, a later review's (#338) or the
// first one's.
func (r *reviewRun) challengeAgain(name string) string {
	if name != DecisionsFile {
		return "run the later review again: " + r.reviewAgain()
	}
	return "run the challenge again: " + r.reviewAgain()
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
	selected := map[string]string{FindingsFile: c.FindingsSHA256, DecisionsFile: c.DecisionsSHA256}
	for _, l := range c.Later {
		selected[LaterFindingsFile(l.Cycle)], selected[LaterDecisionsFile(l.Cycle)] = l.FindingsSHA256, l.DecisionsSHA256
	}
	for name, want := range selected {
		sum, err := fileSHA256(r.path(name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if sum != want {
			return nil, r.refuse("run the review again: "+r.reviewAgain(),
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

// decide splits d's decisions on f's findings into the accepted, the forced
// among them and the rejected. A blocking finding the challenge rejected is
// accepted all the same, with its own remedy: a rejection narrows none.
func decide(f *Findings, d *Decisions) (accepted, forced, rejected []string) {
	accepted, forced, rejected = []string{}, []string{}, []string{}
	why := blocking(f)
	for _, x := range d.Decisions {
		switch {
		case x.Decision == Accepted:
			accepted = append(accepted, x.FindingID)
		case why[x.FindingID] != "":
			accepted = append(accepted, x.FindingID)
			forced = append(forced, x.FindingID)
		default:
			rejected = append(rejected, x.FindingID)
		}
	}
	return accepted, forced, rejected
}

// selectFindings is review.select. It runs after the challenge, at the
// reviewed head. A finding that cites the technology set or a SEC-<n> is
// accepted whatever the challenge decided, and recorded as forced. With
// with.cycle, it selects the later review after that cycle (selectLater).
func (r *reviewRun) selectFindings() (steps.Result, error) {
	if r.in.With["cycle"] != "" {
		return r.selectLater()
	}
	f, d, err := r.load()
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	if head != f.Reviewed.HeadSHA {
		return steps.Result{}, r.refuse(r.resumeAfter("restore HEAD to "+f.Reviewed.HeadSHA)+"; or "+r.reviewAgain(),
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
	c := Cycle{V: 1, Reviewed: *f.Reviewed, FindingsSHA256: fsum, DecisionsSHA256: sum, Cycles: []CycleRecord{}}
	c.Accepted, c.Forced, c.Rejected = decide(f, d)
	// A resume of the same review keeps the budget, the cycles it counted,
	// the later reviews and their evidence. A new selection starts with none:
	// an earlier selection's evidence is removed before review-cycle.json
	// names the new one, so an interrupted select removes it again on resume.
	var old Cycle
	if data, err := os.ReadFile(r.path(CycleFile)); err == nil && json.Unmarshal(data, &old) == nil && // #nosec G304 -- the run's own folder
		old.Reviewed == c.Reviewed && old.FindingsSHA256 == c.FindingsSHA256 && old.DecisionsSHA256 == c.DecisionsSHA256 {
		c.Budget, c.Cycles, c.Outcome = old.Budget, old.Cycles, old.Outcome
		c.Unconfirmed, c.Parked, c.Extra, c.Later = old.Unconfirmed, old.Parked, old.Extra, old.Later
		for _, l := range c.Later {
			c.Accepted = append(c.Accepted, l.Accepted...)
			c.Forced = append(c.Forced, l.Forced...)
			c.Rejected = append(c.Rejected, l.Rejected...)
		}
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

// selectLater is review.select of the later review after cycle n (#338),
// which review.next asked for when cycle n resolved every accepted finding
// and a fix round reported a problem with no outcome. It runs after that
// review's challenge, at the head cycle n ended on, and adds its findings to
// the selection, decided as the first review's are: the next cycle fixes the
// accepted ones, within the same budget, and every cycle's verification
// checks them with the earlier ones. It records the outcomes the review gave
// the reported problems. The earlier findings, decisions, verifications and
// problem outcomes stay. It is done when it accepted none:
// a rejection uses no cycle. It fails the run with
// remediation_budget_exhausted, naming them, when it accepted some and cycle
// n was the last the budget allows. A resume after it recorded the selection
// reads it back, so it is never made twice.
func (r *reviewRun) selectLater() (steps.Result, error) {
	n, err := cycle(r.in)
	if err != nil {
		return steps.Result{}, err
	}
	c, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	if l := laterAt(c, n); l != nil {
		f, err := r.findingsAt(LaterFindingsFile(n))
		if err != nil {
			return steps.Result{}, err
		}
		if err := r.recordLater(f); err != nil {
			return steps.Result{}, err
		}
		return r.laterSelected(c, *l)
	}
	if len(c.Cycles) == 0 || c.Cycles[len(c.Cycles)-1].Cycle != n {
		return steps.Result{}, r.refuse(r.resumeAfter(fmt.Sprintf("run review.next for cycle %d", n)),
			"no later review follows cycle %d: it is not the last cycle %s records", n, CycleFile)
	}
	f, d, err := r.loadAt(LaterFindingsFile(n), LaterDecisionsFile(n))
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	if head != f.Reviewed.HeadSHA {
		return steps.Result{}, r.refuse(r.resumeAfter("restore HEAD to "+f.Reviewed.HeadSHA)+"; or "+r.reviewAgain(),
			"stale findings: HEAD moved (reviewed %s, now %s)", f.Reviewed.HeadSHA, head)
	}
	for _, x := range f.Findings {
		if x.ID != nil && (slices.Contains(c.Accepted, *x.ID) || slices.Contains(c.Rejected, *x.ID)) {
			return steps.Result{}, r.refuse("run the later review again: "+r.reviewAgain(),
				"%s of %s is a finding an earlier review made", *x.ID, LaterFindingsFile(n))
		}
	}
	l := LaterReview{Cycle: n, Reviewed: *f.Reviewed}
	if l.FindingsSHA256, err = fileSHA256(r.path(LaterFindingsFile(n))); err != nil {
		return steps.Result{}, err
	}
	if l.DecisionsSHA256, err = fileSHA256(r.path(LaterDecisionsFile(n))); err != nil {
		return steps.Result{}, err
	}
	l.Accepted, l.Forced, l.Rejected = decide(f, d)
	c.Later = append(c.Later, l)
	c.Accepted = append(c.Accepted, l.Accepted...)
	c.Forced = append(c.Forced, l.Forced...)
	c.Rejected = append(c.Rejected, l.Rejected...)
	// Cycle n leaves them unresolved: the next cycle starts with them.
	last := &c.Cycles[len(c.Cycles)-1]
	last.Unresolved = append(nonNil(last.Unresolved), l.Accepted...)
	if err := r.writeState(c); err != nil {
		return steps.Result{}, err
	}
	if err := r.recordLater(f); err != nil {
		return steps.Result{}, err
	}
	return r.laterSelected(c, l)
}

// recordLater records the problem outcomes the later review f gives, once it
// is selected; a resume records them again as they were.
func (r *reviewRun) recordLater(f *Findings) error {
	if ok, err := r.reportsProblems(); err != nil || !ok {
		return err
	}
	s, err := gatherReported(r.in.RunDir)
	if err != nil {
		return err
	}
	if err := recordOutcomes(r.in.RunDir, s, f.ReportedProblems); err != nil {
		return r.refuse("run the later review again: "+r.reviewAgain(), "%v", err)
	}
	return nil
}

// laterSelected is the result of the later review l's selection.
func (r *reviewRun) laterSelected(c *Cycle, l LaterReview) (steps.Result, error) {
	if len(l.Accepted) > 0 && l.Cycle >= budgetOf(c) {
		return steps.Result{}, r.exhausted(c, l.Accepted)
	}
	captures := map[string]string{
		"cycle":          strconv.Itoa(l.Cycle),
		"done":           strconv.FormatBool(len(l.Accepted) == 0),
		"accepted_count": strconv.Itoa(len(l.Accepted)),
		"rejected_count": strconv.Itoa(len(l.Rejected)),
		"accepted":       strings.Join(l.Accepted, " "),
		"forced":         strings.Join(l.Forced, " "),
		"budget":         strconv.Itoa(budgetOf(c)),
		"reviewed_head":  l.Reviewed.HeadSHA,
	}
	return steps.Result{Outcome: steps.OK(), Output: l, Captures: captures}, nil
}

// removeEvidence removes every cycle's verification, remediation and
// remediation handoff, every later review and its decisions, and the
// readiness and summary records made from them: they count only for the
// selection that produced them. The step that ends the new selection writes
// the records again.
func (r *reviewRun) removeEvidence() error {
	names := []string{ReadinessFile, SummaryFile}
	for n := 1; n <= schema.Budgets["remediation"].Ceiling; n++ {
		names = append(names, VerificationFile(n), RemediationFile(n), RemediationHandoffFile(n), LaterFindingsFile(n), LaterDecisionsFile(n))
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

// prompt1 is review.prompt: prompt without the capture note.
func (r *reviewRun) prompt1() (steps.Result, error) {
	res, err := r.prompt()
	delete(res.Captures, "note")
	return res, err
}

// prompt is review.prompt@2: it writes cycle n's remediation input, and
// captures note, what the fix step is told of the criteria the run recorded
// before the implementation. Cycle n must start at its recorded head, so the
// findings describe the code the remediation changes.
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
	f, d, err := r.all(c)
	if err != nil {
		return steps.Result{}, err
	}
	// The findings the later review after cycle n-1 accepted have no
	// verdict yet: no cycle has fixed them.
	var fresh []string
	if l := laterAt(c, n-1); l != nil {
		fresh = l.Accepted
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
		return steps.Result{}, r.refuse(r.resumeAfter("restore HEAD to "+start)+"; or "+r.reviewAgain(),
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
		if n > 1 && !slices.Contains(fresh, *x.ID) {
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
	// The criteria the run found before the implementation to need a
	// command no step can execute: a finding that asks only for that proof
	// leaves its criterion not confirmed, never parks the run (#68).
	found, _, err := criteria.ReadCommands(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"cycle": strconv.Itoa(n), "input": rel, "accepted_count": strconv.Itoa(len(input)), "note": found.FixNote()}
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
//
// With every accepted finding resolved, a problem a step reported with no
// outcome yet, which only a fix round can have reported since the first
// review, makes the cycle not done: the captured review is true, and the
// workflow's later review gives each its outcome (#338, J3.8). That needs no
// cycle of the budget. Only a workflow that runs a later review says so,
// with LaterReviewKey: one pinned before it ends the cycle, and readiness
// waits for the next run's review.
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
		captures := map[string]string{"cycle": strconv.Itoa(n), "done": "true", "review": "false", "unresolved": "", "unresolved_count": "0"}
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
	f, _, err := r.all(c)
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
	}
	// Before any park for the operator: a finding left to its criterion
	// needs none (#68). A round that said nothing has no missing evidence,
	// so only a recorded criterion's can be left so.
	if verified && len(problems) == 0 {
		if unresolved, err = r.leaveUnconfirmed(f, c, &v, h.Review, unresolved); err != nil {
			return steps.Result{}, err
		}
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
	var reported []string
	if done && r.in.With[LaterReviewKey] == "true" {
		if reported, err = r.pendingProblems(); err != nil {
			return steps.Result{}, err
		}
	}
	later := len(reported) > 0
	c.Outcome = nil
	if err := r.writeState(c); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{
		"cycle":            strconv.Itoa(n),
		"done":             strconv.FormatBool(done && !later),
		"review":           strconv.FormatBool(later),
		"problems":         strings.Join(reported, " "),
		"unresolved":       strings.Join(unresolved, " "),
		"unresolved_count": strconv.Itoa(len(unresolved)),
	}
	if !done {
		captures["next_cycle"] = strconv.Itoa(n + 1)
	}
	return steps.Result{Outcome: steps.OK(), Output: rec, Captures: captures}, nil
}

// pendingProblems is the IDs of the reported problems with no outcome yet,
// none when the run's snapshot has no place for an outcome.
func (r *reviewRun) pendingProblems() ([]string, error) {
	ok, err := r.reportsProblems()
	if err != nil || !ok {
		return nil, err
	}
	s, err := gatherReported(r.in.RunDir)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, p := range s.pending() {
		ids = append(ids, p.ID)
	}
	return ids, nil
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
// stays blocking.
//
// For a criterion the run recorded before the implementation, as needing a
// command no step can execute (criteria.CommandsFile, #68), the run's own
// record says that no step can produce its proof: a fix step that asked the
// operator for it (review.operator_needed) said so as well, and the
// verifier's agreement, naming that criterion, leaves the finding to it, so
// the run never parks on that proof.
func (r *reviewRun) leaveUnconfirmed(f *Findings, c *Cycle, v *Verification, review *handoff.Review, unresolved []string) ([]string, error) {
	if review == nil || len(review.MissingEvidence)+len(review.OperatorNeeded) == 0 || r.issue() == 0 {
		return unresolved, nil
	}
	found, _, err := criteria.ReadCommands(r.in.RunDir)
	if err != nil {
		return unresolved, err
	}
	claims := map[string]handoff.MissingEvidence{}
	for _, x := range review.MissingEvidence {
		claims[x.FindingID] = x
	}
	asked := map[string]bool{}
	for _, x := range review.OperatorNeeded {
		asked[x.FindingID] = true
	}
	why := blocking(f)
	for _, x := range v.Results {
		claim, said := claims[x.FindingID]
		if !said && asked[x.FindingID] && x.Criterion != nil {
			if i := found.Which(*x.Criterion); i >= 0 {
				claim, said = handoff.MissingEvidence{FindingID: x.FindingID, Criterion: *x.Criterion, Missing: "the result of " + found.Criteria[i].Command}, true
			}
		}
		if x.Verdict != NotConfirmable || !said || x.Criterion == nil || strings.TrimSpace(*x.Criterion) == "" ||
			why[x.FindingID] != "" || !slices.Contains(unresolved, x.FindingID) || moved(c, x.FindingID) {
			continue
		}
		c.Unconfirmed = append(c.Unconfirmed, deliver.Unconfirmed{FindingID: x.FindingID, Criterion: strings.TrimSpace(*x.Criterion), Missing: claim.Missing})
		unresolved = slices.DeleteFunc(unresolved, func(id string) bool { return id == x.FindingID })
	}
	return unresolved, nil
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
	captures := map[string]string{"cycle": strconv.Itoa(n), "done": "false", "review": "false", "unresolved": strings.Join(unresolved, " "), "unresolved_count": strconv.Itoa(len(unresolved))}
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
		"cycle": strconv.Itoa(n), "done": "false", "review": "false", "next_cycle": strconv.Itoa(n + 1),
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

// reviewAgain is the next action that has a refused review made again, the
// first one or a later one (#338). The pull request is open by then: it is
// reviewed again with review-pr, which runs only its checks and review
// again, never the whole delivery (J3.8, #326). With no pull request
// recorded, the run is run again.
func (r *reviewRun) reviewAgain() string {
	l, err := deliver.ReadLedger(r.in.RunDir)
	if err != nil || l.PR == nil || l.PR.Number == 0 {
		return r.in.AbandonThenRerun()
	}
	n := strconv.Itoa(l.PR.Number)
	return "end this run with `prodcaptain abandon " + r.in.RunID() + "`, then `prodcaptain run review-pr pr=" + n +
		"`, which runs only the checks and the review of pull request #" + n + " again"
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
	captures := map[string]string{"done": "false", "review": "false", "unresolved": strings.Join(unresolved, ","), "unresolved_count": strconv.Itoa(len(unresolved))}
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
	f, _, err := r.all(c)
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
	// gives it (J3.8). The later review gives one a fix round reported its
	// outcome (#338); in a run pinned before it, one reported by the last
	// remediation has none yet.
	var reports Reports
	if ok, err := r.reportsProblems(); err != nil {
		return steps.Result{}, err
	} else if ok {
		if reports, err = gatherReported(r.in.RunDir); err != nil {
			return steps.Result{}, err
		}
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
	// An optional check that couldn't run is shown as not run and holds
	// nothing, a fix step's report of it after the last review included
	// (#332): it needs no review's outcome.
	reports.markNotRun(found)
	var pendingIDs []string
	for _, p := range reports.pending() {
		pendingIDs = append(pendingIDs, p.ID+" ("+p.From+")")
	}
	if len(pendingIDs) > 0 {
		problems = append(problems, "reported problems with no outcome from a review: "+strings.Join(pendingIDs, ", "))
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
		// No review followed the remediation in this run, as in a run pinned
		// before the later review (#338). The next run on the pull request
		// reviews it and receives each problem this run left with no outcome
		// (#289, gatherReported). With its checks passed, that is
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
