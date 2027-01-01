// Package review holds the review built-ins: the review cycle's
// review.select, review.prompt, review.next and review.readiness (cycle.go),
// and review.summary, which writes a run's summary.json.
package review

import (
	"bytes"
	"context"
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
	"sync"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// SummaryName is the built-in that writes a run's summary.
const SummaryName = "review.summary"

// SummaryFile is the summary's name in the run folder.
const SummaryFile = "summary.json"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(SummaryName, summary)
		steps.Register(SelectName, cycleStep((*reviewRun).selectFindings))
		steps.Register(PromptName, cycleStep((*reviewRun).prompt1))
		steps.Register(Prompt2Name, cycleStep((*reviewRun).prompt))
		steps.Register(NextName, cycleStep((*reviewRun).next))
		steps.Register(ReadinessName, cycleStep((*reviewRun).readiness))
		steps.Register(InputsName, cycleStep((*reviewRun).inputs))
		steps.Register(BindName, cycleStep((*reviewRun).bind))
		steps.Register(RemediationName, cycleStep((*reviewRun).remediationRecord))
		steps.Register(RepairName, cycleStep((*reviewRun).repair))
	})
}

// Summary is a run's summary.json, per schemas/summary.json.
type Summary struct {
	Run           RunRef   `json:"run"`
	PR            *PR      `json:"pr"`
	HeadSHA       *string  `json:"head_sha"`
	CheckRefs     []string `json:"check_refs"`
	FindingRefs   []string `json:"finding_refs"`
	ApprovalRefs  []string `json:"approval_refs"`
	Usage         any      `json:"usage"`
	Outcome       string   `json:"outcome"`
	Reason        *string  `json:"reason"`
	UnresolvedIDs []string `json:"unresolved_ids"`
	// Assumptions and FollowUps are the run's, each with its origin. Both are
	// nil, and absent, when the run's snapshot schema predates them (#103):
	// [] is written when there are none.
	Assumptions []Assumption `json:"assumptions,omitzero"`
	FollowUps   []FollowUp   `json:"follow_ups,omitzero"`
	// Independence is the review's independence.json status: independent or
	// reduced. It is absent before the review.
	Independence *string `json:"independence,omitempty"`

	// Handoff is what the skill produced, from the run's validated handoff;
	// absent when the run has none.
	Handoff *HandoffOutput `json:"handoff,omitempty"`
	// Answer is what a read-only skill produced when its answer is not a
	// handoff; absent otherwise, and when the run's snapshot schema predates
	// it.
	Answer *AnswerOutput `json:"answer,omitempty"`
}

// AnswerOutput is a read-only skill's answer, for the operator: its file in
// the run folder and the JSON document it holds.
type AnswerOutput struct {
	Path     string          `json:"path"`
	Document json.RawMessage `json:"document"`
}

// HandoffOutput is a handoff's output, for the operator: its summary, the
// database changes to apply and the operator's actions.
type HandoffOutput struct {
	Summary         string   `json:"summary"`
	DBChanges       []string `json:"db_changes"`
	OperatorActions []string `json:"operator_actions"`
}

// Assumption is a choice an agent made where the project documents are silent
// or ambiguous, with where it was recorded and the section it rests on (nil
// when the documents are silent).
type Assumption struct {
	Origin string  `json:"origin"`
	Text   string  `json:"text"`
	Source *string `json:"source"`
}

// FollowUp is work an agent left out of the change, with where it was
// recorded.
type FollowUp struct {
	Origin string `json:"origin"`
	Text   string `json:"text"`
}

// HandoffOrigin is the origin of the assumptions and follow-ups that come from
// the run's handoff: the implementation's.
const HandoffOrigin = "handoff"

// RunRef names the run a summary is of.
type RunRef struct {
	RunID     string `json:"run_id"`
	ProjectID string `json:"project_id"`
	Workflow  string `json:"workflow"`
}

// PR is the pull request a run delivered.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// summary is review.summary. It writes <run>/summary.json. Its input outcome
// (optional) is the run's outcome; by default it is the handoff's status, and
// "unknown" with no handoff. Its input answer (optional) names a read-only
// skill's answer in the run's answers folder, which the summary shows when
// the run has no handoff.
func summary(ctx context.Context, in steps.Input) (steps.Result, error) {
	s, err := writeSummary(ctx, in, summaryOptions{outcome: in.With["outcome"], answer: in.With["answer"], file: SummaryFile})
	if err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"outcome": s.Outcome, "file": filepath.Join(in.RunDir, SummaryFile)}
	if s.HeadSHA != nil {
		captures["head_sha"] = *s.HeadSHA
	}
	return steps.Result{Outcome: steps.OK(), Output: s, Captures: captures}, nil
}

// summaryOptions say what writeSummary writes: the outcome ("" for the
// handoff's status), the reason ("" for the handoff's), the unresolved IDs and
// the file in the run folder, and the read-only answer's file name in the
// answers folder ("" for none).
type summaryOptions struct {
	outcome, reason, answer string
	unresolved              []string
	file                    string
}

// writeSummary writes a summary of the run into its folder, as summary.json
// or readiness.json: from the run's run.json, the worktree's HEAD and its
// tree's check records, the PR in the delivery ledger, the review's records
// and independence, and the run's validated handoff, whose summary, database
// changes and operator actions it carries. Its assumptions and follow-ups are
// the handoff's, the review's, each decision's (with the finding ID as the
// origin), and each delivered remediation's and its verification's. The
// summary is written in the format of the summary schema of the run's
// snapshot, checked against it before it is written, and written again whole
// each time.
func writeSummary(ctx context.Context, in steps.Input, o summaryOptions) (Summary, error) {
	if in.RunDir == "" {
		return Summary{}, errors.New("a run summary needs a run folder")
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return Summary{}, fmt.Errorf("read the run: %w", err)
	}
	s := Summary{
		Run:       RunRef{RunID: run.ID, ProjectID: run.Project, Workflow: run.Workflow},
		CheckRefs: []string{}, FindingRefs: refs(in.RunDir, findingRecords...), ApprovalRefs: []string{},
		UnresolvedIDs: nonNil(o.unresolved),
		Usage:         "unavailable",
		Outcome:       o.outcome,
	}
	if o.reason != "" {
		s.Reason = &o.reason
	}
	schemas, err := handoff.Content(in.RunDir)
	if err != nil {
		return Summary{}, err
	}
	// A snapshot from before #103 has a summary schema that refuses them.
	notes, err := schema.Declares(schemas, "summary", "assumptions", "follow_ups")
	if err != nil {
		return Summary{}, err
	}
	if notes {
		s.Assumptions, s.FollowUps = []Assumption{}, []FollowUp{}
	}
	if pos, err := guard.Where(ctx, in.ProjectRoot); err != nil {
		return Summary{}, err
	} else if pos.Head != "" {
		s.HeadSHA = &pos.Head
		tree, err := (gitx.Repo{Dir: in.ProjectRoot}).Run(ctx, "rev-parse", "--verify", pos.Head+"^{tree}")
		if err != nil {
			return Summary{}, err
		}
		s.CheckRefs = refs(in.RunDir, filepath.Join(checks.CertDir, strings.TrimSpace(tree), "*.json"))
	}
	ledger, err := deliver.ReadLedger(in.RunDir)
	if err != nil {
		return Summary{}, err
	}
	if ledger.PR != nil {
		s.PR = &PR{Number: ledger.PR.Number, URL: ledger.PR.URL}
	}
	if ok, err := schema.Declares(schemas, "summary", "independence"); err != nil {
		return Summary{}, err
	} else if ok {
		var ind selection.Independence
		if readJSON(filepath.Join(in.RunDir, selection.IndependenceFile), &ind) && ind.Status != "" {
			s.Independence = &ind.Status
		}
	}
	h, err := handoff.Read(in.RunDir)
	switch {
	case err == nil:
		if s.Outcome == "" {
			s.Outcome = h.Status
		}
		if s.Reason == nil {
			s.Reason = h.Reason
		}
		s.Handoff = &HandoffOutput{Summary: h.Summary, DBChanges: nonNil(h.DBChanges), OperatorActions: nonNil(h.OperatorActions)}
		// Without notes, the snapshot's handoff schema refused them too, so
		// the handoff has none to drop.
		if notes {
			s.addNotes(HandoffOrigin, h.Assumptions, h.FollowUps)
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return Summary{}, err
	}
	if s.Handoff == nil && o.answer != "" {
		if s.Answer, err = readAnswer(in.RunDir, schemas, o.answer); err != nil {
			return Summary{}, err
		}
	}
	if notes {
		s.addReviewNotes(in.RunDir)
	}
	if s.Outcome == "" {
		s.Outcome = "unknown"
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return Summary{}, err
	}
	data = append(data, '\n')
	if err := schema.Validate(schemas, "summary", data); err != nil {
		return Summary{}, fmt.Errorf("the run's summary: %w", err)
	}
	path := filepath.Join(in.RunDir, o.file)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return Summary{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return Summary{}, err
	}
	return s, nil
}

// readAnswer is the read-only answer named in the run's answers folder, or
// nil when the run's snapshot schema has no place for it. The engine saved it
// only once it met its schema, so a missing one is an error.
func readAnswer(runDir string, schemas fs.FS, name string) (*AnswerOutput, error) {
	if name != filepath.Base(name) || !filepath.IsLocal(name) {
		return nil, fmt.Errorf("with.answer %q must be a file name in the run's %s folder", name, prompt.AnswersDir)
	}
	if ok, err := schema.Declares(schemas, "summary", "answer"); err != nil || !ok {
		return nil, err
	}
	rel := prompt.AnswersDir + "/" + name
	data, err := os.ReadFile(filepath.Join(runDir, rel)) // #nosec G304 -- a file of the run's own folder
	if err != nil {
		return nil, fmt.Errorf("the read-only answer: %w", err)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("the read-only answer %s is not one JSON document", rel)
	}
	return &AnswerOutput{Path: rel, Document: json.RawMessage(bytes.TrimSpace(data))}, nil
}

// The origins of the review's assumptions and follow-ups, besides a
// decision's finding ID.
const (
	ReviewOrigin = "review"
	// RemediationOrigin, VerificationOrigin and LaterReviewOrigin take the
	// cycle's number.
	RemediationOrigin  = "remediation cycle %d"
	VerificationOrigin = "verification cycle %d"
	LaterReviewOrigin  = "review after cycle %d"
)

func (s *Summary) addNotes(origin string, as []handoff.Assumption, fs []string) {
	for _, a := range as {
		s.Assumptions = append(s.Assumptions, Assumption{Origin: origin, Text: a.Text, Source: a.Source})
	}
	for _, f := range fs {
		s.FollowUps = append(s.FollowUps, FollowUp{Origin: origin, Text: f})
	}
}

// addReviewNotes adds the review's assumptions and follow-ups, as its records
// hold them: the review's, each decision's, and each delivered remediation's
// and its verification's. A record that is missing or unreadable adds none.
func (s *Summary) addReviewNotes(runDir string) {
	var f Findings
	if readJSON(filepath.Join(runDir, FindingsFile), &f) {
		s.addNotes(ReviewOrigin, f.Assumptions, f.FollowUps)
	}
	var d Decisions
	if readJSON(filepath.Join(runDir, DecisionsFile), &d) {
		for _, x := range d.Decisions {
			s.addNotes(x.FindingID, x.Assumptions, x.FollowUps)
		}
	}
	// Each later review the selection holds, and its decisions (#338).
	var c Cycle
	if readJSON(filepath.Join(runDir, CycleFile), &c) {
		for _, l := range c.Later {
			var f Findings
			if readJSON(filepath.Join(runDir, LaterFindingsFile(l.Cycle)), &f) {
				s.addNotes(fmt.Sprintf(LaterReviewOrigin, l.Cycle), f.Assumptions, f.FollowUps)
			}
			var d Decisions
			if readJSON(filepath.Join(runDir, LaterDecisionsFile(l.Cycle)), &d) {
				for _, x := range d.Decisions {
					s.addNotes(x.FindingID, x.Assumptions, x.FollowUps)
				}
			}
		}
	}
	for n := 1; n <= schema.Budgets["remediation"].Ceiling; n++ {
		if _, err := os.Stat(filepath.Join(runDir, RemediationFile(n))); err != nil {
			continue
		}
		var h handoff.Handoff
		if readJSON(filepath.Join(runDir, RemediationHandoffFile(n)), &h) {
			s.addNotes(fmt.Sprintf(RemediationOrigin, n), h.Assumptions, h.FollowUps)
		}
		var v Verification
		if readJSON(filepath.Join(runDir, VerificationFile(n)), &v) {
			s.addNotes(fmt.Sprintf(VerificationOrigin, n), v.Assumptions, v.FollowUps)
		}
	}
}

// readJSON reads a JSON record into v, and reports whether it could.
func readJSON(path string, v any) bool {
	data, err := os.ReadFile(path) // #nosec G304 -- a record of the run's own folder
	return err == nil && json.Unmarshal(data, v) == nil
}

// findingRecords are the review's records, as the summary refers to them.
var findingRecords = []string{FindingsFile, DecisionsFile, "findings-*.json", prompt.AnswersDir + "/decisions-*.json",
	selection.IndependenceFile, CycleFile, prompt.AnswersDir + "/verification-*.json"}

var numbered = regexp.MustCompile(`-([0-9]+)\.json$`)

// refs lists the run's records that match the patterns, as paths relative to
// the run folder: in pattern order, then by name, numbered records by number.
func refs(runDir string, patterns ...string) []string {
	out := []string{}
	for _, p := range patterns {
		m, _ := filepath.Glob(filepath.Join(runDir, p))
		slices.SortFunc(m, func(a, b string) int {
			x, y := numbered.FindStringSubmatch(a), numbered.FindStringSubmatch(b)
			if x != nil && y != nil && strings.TrimSuffix(a, x[0]) == strings.TrimSuffix(b, y[0]) {
				i, _ := strconv.Atoi(x[1])
				j, _ := strconv.Atoi(y[1])
				return i - j
			}
			return strings.Compare(a, b)
		})
		for _, f := range m {
			if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() {
				if rel, err := filepath.Rel(runDir, f); err == nil {
					out = append(out, filepath.ToSlash(rel))
				}
			}
		}
	}
	return out
}

// Read reads the summary in a run folder; a run without one is an
// fs.ErrNotExist.
func Read(runDir string) (Summary, error) {
	var s Summary
	path := filepath.Join(runDir, SummaryFile)
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
