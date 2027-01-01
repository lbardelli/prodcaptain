// Package handoff holds where an agent writes its handoff, and
// handoff.validate, which checks it. A blocked handoff is the blocked
// outcome of handoff.validate, which parks the run: no condition reads a
// blocker, and nothing skips on it (architecture, Built-in steps).
package handoff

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
	"strings"
	"sync"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// ValidateName is the built-in that checks an agent's handoff.
const ValidateName = "handoff.validate"

// File is the name of a validated handoff in the run folder.
const File = "handoff.json"

// Rel is where the agent of the run runID writes its handoff, relative to the
// worktree: inside it, where an edit role may write, under .prodcaptain/, which
// git is told to ignore (ExcludeWorkDir).
func Rel(runID string) string { return filepath.Join(WorkDir, "runs", runID, File) }

// WorkDir is the folder of the worktree that holds the agents' run files.
const WorkDir = ".prodcaptain"

// Discard removes the handoff at Rel(runID) in the worktree, if there is one.
// The driver calls it before every agent launch: the handoff validated after
// an agent step is then never one an earlier session left.
func Discard(worktree, runID string) error {
	rel := Rel(runID)
	if err := os.Remove(filepath.Join(worktree, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("discard the handoff an earlier session left: %w; remove %s from the worktree, then `prodcaptain resume %s`", err, rel, runID)
	}
	return nil
}

// Handoff is an agent's handoff, per schemas/handoff.json.
type Handoff struct {
	Status          string   `json:"status"`
	Reason          *string  `json:"reason"`
	Summary         string   `json:"summary"`
	AddressedIDs    []string `json:"addressed_ids"`
	DBChanges       []string `json:"db_changes"`
	OperatorActions []string `json:"operator_actions"`
	// Assumptions are the choices the agent made where the project documents
	// are silent or ambiguous; FollowUps, the work it left out of scope.
	Assumptions []Assumption `json:"assumptions"`
	FollowUps   []string     `json:"follow_ups"`
	// The delivery evidence: what happened to the user guide, the
	// evidence of each production requirement the change met, and the checks
	// still due later, at a phase's end or before release. A handoff of a run
	// whose snapshot predates them (#25) has none: nil.
	GuideDisposition   *GuideDisposition `json:"guide_disposition"`
	ProductionEvidence []Evidence        `json:"production_evidence"`
	ReleaseChecksDue   []ReleaseCheck    `json:"release_checks_due"`
	// What the step didn't do (#289): each problem it found and didn't fix,
	// which the review cycle takes up (J3.8), and each acceptance criterion
	// it couldn't confirm, which keeps the issue open (J3.7, J3.10). A
	// handoff of a run whose snapshot predates them has none: nil.
	UnfixedProblems      []string `json:"unfixed_problems"`
	CriteriaNotConfirmed []string `json:"criteria_not_confirmed"`
	// A fix round's answer to the review cycle (#326), nil elsewhere and in a
	// handoff whose snapshot predates it.
	Review *Review `json:"review,omitempty"`
}

// Review is what a fix round says besides its file changes: the Summary of
// ProdCaptain's block of the pull request's description as it must read
// (nil leaves it), the proof it produced for a finding, the evidence no step
// of the run can produce for an acceptance criterion, and what only the
// operator can do. ProdCaptain writes the description; the agent never does.
type Review struct {
	Description     *string           `json:"description"`
	Proof           []Proof           `json:"proof"`
	MissingEvidence []MissingEvidence `json:"missing_evidence"`
	OperatorNeeded  []OperatorNeed    `json:"operator_needed"`
	// Corrections replace or remove one exact line of a section of
	// ProdCaptain's block, for an accepted finding (#344). Optional: a
	// handoff without it has none.
	Corrections []Correction `json:"corrections,omitempty"`
}

// Correction is an edit of one exact line of a section of ProdCaptain's block
// of the pull request's description, for the accepted finding FindingID:
// Replacement is the new line, nil to remove it (#344).
type Correction struct {
	FindingID   string  `json:"finding_id"`
	Section     string  `json:"section"`
	Line        string  `json:"line"`
	Replacement *string `json:"replacement"`
}

// Proof is evidence a fix round produced for a finding, such as a command and
// its result.
type Proof struct {
	FindingID string `json:"finding_id"`
	Evidence  string `json:"evidence"`
}

// MissingEvidence is all that is left of a finding: evidence for an
// acceptance criterion of the issue that no step of the run can produce, and
// why.
type MissingEvidence struct {
	FindingID string `json:"finding_id"`
	Criterion string `json:"criterion"`
	Missing   string `json:"missing"`
	Why       string `json:"why"`
}

// OperatorNeed is a finding no step can fix, and what the operator has to do.
type OperatorNeed struct {
	FindingID string `json:"finding_id"`
	Action    string `json:"action"`
}

// Answers tells whether the round said anything besides its file changes: a
// description, a proof or evidence no step can produce.
func (r *Review) Answers() bool {
	return r != nil && (r.Description != nil || len(r.Proof) > 0 || len(r.MissingEvidence) > 0 || len(r.Corrections) > 0)
}

// Marshal is h as a handoff document of the schema in schemas, a run's
// snapshot: with review null when that schema has the field and h none,
// without it when the schema predates it (#326).
func Marshal(schemas fs.FS, h Handoff) ([]byte, error) {
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return data, err
	}
	if h.Review != nil {
		// A schema that declares corrections requires the key (#344).
		raw, rerr := fs.ReadFile(schemas, "schemas/handoff.json")
		if rerr != nil || h.Review.Corrections != nil || !bytes.Contains(raw, []byte(`"corrections"`)) {
			return data, nil
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
		if review, ok := doc["review"].(map[string]any); ok {
			review["corrections"] = []any{}
		}
		return json.MarshalIndent(doc, "", "  ")
	}
	declared, err := schema.Declares(schemas, "handoff", "review")
	if err != nil || !declared {
		return data, err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	doc["review"] = nil
	return json.MarshalIndent(doc, "", "  ")
}

// RoundRecord is where handoff.validate records fix round n's handoff in the
// run folder: never the implementation's handoff.json.
func RoundRecord(n int) string { return filepath.Join(fmt.Sprintf("remediate-%d", n), File) }

// roundRecord matches RoundRecord's paths.
var roundRecord = regexp.MustCompile(`^remediate-[1-9][0-9]*/` + regexp.QuoteMeta(File) + `$`)

// IsRoundRecord tells whether record, relative to the run folder, is a fix
// round's handoff record (RoundRecord).
func IsRoundRecord(record string) bool { return roundRecord.MatchString(filepath.ToSlash(record)) }

// ReadRound reads fix round n's validated handoff; ok is false when the run
// recorded none.
func ReadRound(runDir string, n int) (h Handoff, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, RoundRecord(n))) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return h, false, nil
	}
	if err != nil {
		return h, false, err
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return h, false, fmt.Errorf("%s: %w", filepath.Join(runDir, RoundRecord(n)), err)
	}
	return h, true, nil
}

// GuideDisposition says whether the change updated the user guide (status
// updated, detail the sections), or why it needs no change (status
// not_needed, detail the reason).
type GuideDisposition struct {
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// The guide dispositions.
const (
	GuideUpdated   = "updated"
	GuideNotNeeded = "not_needed"
)

// Line is the disposition on one line, for the PR body and the readiness
// comment; nil is a handoff that recorded none.
func (g *GuideDisposition) Line() string {
	switch {
	case g == nil:
		return "not recorded"
	case g.Status == GuideUpdated:
		return "updated: " + flat(g.Detail)
	default:
		return "no change needed: " + flat(g.Detail)
	}
}

// Line is the assumption on one line, with the section it rests on.
func (a Assumption) Line() string {
	if a.Source == nil {
		return flat(a.Text) + " (the documents are silent)"
	}
	return flat(a.Text) + " (source: " + flat(*a.Source) + ")"
}

// flat is text on one line, so it can't end a Markdown list item early.
func flat(text string) string { return strings.Join(strings.Fields(text), " ") }

// Evidence is how a production requirement was shown to be met: the
// requirement, the verification that ran and its result.
type Evidence struct {
	Requirement  string `json:"requirement"`
	Verification string `json:"verification"`
	Result       string `json:"result"`
}

// Line is the evidence on one line.
func (e Evidence) Line() string {
	return flat(e.Requirement) + ": " + flat(e.Verification) + ": " + flat(e.Result)
}

// ReleaseCheck is a production requirement's verification that is due later
// than this change: at the phase's end, or before release.
type ReleaseCheck struct {
	Requirement  string `json:"requirement"`
	Verification string `json:"verification"`
	Timing       string `json:"timing"`
}

// Line is the check on one line.
func (r ReleaseCheck) Line() string {
	return flat(r.Requirement) + ": " + flat(r.Verification) + " (due " + flat(r.Timing) + ")"
}

// Assumption is a choice an agent made under the decision rules: its text,
// and the document section it rests on, or nil when the documents are silent.
type Assumption struct {
	Text   string  `json:"text"`
	Source *string `json:"source"`
}

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(ValidateName, validate)
	})
}

// Content is where a run's schemas are read: its snapshot, and only there, so
// a run's documents get the same result after an upgrade. A snapshot with no
// readable schemas folder is an error, never a fall back to the schemas this
// binary ships.
func Content(runDir string) (fs.FS, error) {
	if runDir == "" {
		return nil, errors.New("no run folder to read the schemas from")
	}
	snap := filepath.Join(runDir, stateio.SnapshotDir)
	dir := filepath.Join(snap, "schemas")
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("the run's snapshot schemas: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("the run's snapshot schemas: %s is not a folder", dir)
	}
	return os.DirFS(snap), nil
}

// validate is handoff.validate. Its input path (optional) is the handoff,
// relative to the worktree; by default the one Rel names. The handoff is
// checked against the handoff schema from the run's snapshot, and a valid one
// is copied to the run folder, at record (optional, relative to the run
// folder; handoff.json by default, the implementation's: a remediation's
// goes elsewhere, so it never replaces that one). A done implementation's
// record also lists, as not confirmed, each criterion the run found before it
// to need a command the implementer can't execute (#68):
//
//   - done is ok;
//   - blocked parks the run as blocked, with the agent's reason: an
//     out-of-set technology among others, with no gate to pass it. With
//     rerun "true", or for a fix round of the review cycle (record a
//     RoundRecord, #326), a resume runs the agent step, agent, again from the steps
//     that compose its prompt, so it works again on the project as it is
//     then, such as a profile whose missing contract roles were mapped
//     (Rerun, #182); without it, a resume reads the same handoff again;
//   - a missing or invalid handoff parks the run as blocked too, with the
//     agent step that wrote it, agent (a step ID of this step's scope), in
//     the park's data (Park) and in the run folder's RetryFile: the driver
//     sends it back to that step once on its own, and resume --fix-handoff
//     again (#175). Without agent, it fails the step.
func validate(_ context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" {
		return steps.Result{}, errors.New("handoff.validate needs a run folder")
	}
	rel := in.With["path"]
	if rel == "" {
		rel = Rel(in.RunID())
	}
	if !filepath.IsLocal(rel) {
		return steps.Result{}, fmt.Errorf("with.path %q must be a path inside the worktree", rel)
	}
	record := in.With["record"]
	if record == "" {
		record = File
	}
	if !filepath.IsLocal(record) {
		return steps.Result{}, fmt.Errorf("with.record %q must be a path inside the run folder", record)
	}
	agent := in.With["agent"]
	if agent != "" && (strings.Contains(agent, "/") || strings.TrimSpace(agent) != agent) {
		return steps.Result{}, fmt.Errorf("with.agent %q must be the ID of the agent step, in this step's scope, that writes the handoff", agent)
	}
	rerun := in.With["rerun"]
	if rerun != "" && (rerun != "true" || agent == "") {
		return steps.Result{}, fmt.Errorf("with.rerun %q must be true, with with.agent naming the agent step that runs again", rerun)
	}
	// A fix round of the review cycle runs its agent step again too (#326):
	// its pull request is open, and abandon and re-run would repeat the whole
	// delivery (J3.8).
	if agent != "" && IsRoundRecord(record) {
		rerun = "true"
	}
	path := filepath.Join(in.ProjectRoot, rel)
	again := in.AbandonThenRerun()

	data, err := os.ReadFile(path) // #nosec G304 -- a file in the run's worktree
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fmt.Errorf("read the handoff: %w", err)
	}
	invalid := func(problem string, written []byte) (steps.Result, error) {
		if agent == "" {
			fix := "write a valid handoff at " + rel + ", then `prodcaptain resume " + in.RunID() + "`; or " + again
			return steps.Result{Outcome: steps.Failed(problem, fix)}, nil
		}
		return Invalid(in, agent, rel, problem, written)
	}
	if err != nil {
		return invalid("the agent wrote no handoff at "+rel, nil)
	}
	schemas, err := Content(in.RunDir)
	if err != nil {
		// Unless the document isn't JSON, which no schema reads.
		var doc any
		if json.Unmarshal(data, &doc) != nil {
			return invalid("the handoff at "+rel+" is invalid: not a JSON document", data)
		}
		return steps.Result{}, err
	}
	h, fault, err := Check(schemas, data)
	if err != nil {
		return steps.Result{}, err
	}
	if fault != nil {
		return invalid("the handoff at "+rel+" is invalid: "+fault.Error(), data)
	}
	if err := ClearRetry(in.RunDir); err != nil {
		return steps.Result{}, err
	}
	if h.Status == "done" && record == File {
		if data, err = withUnrunnable(in.RunDir, data, &h); err != nil {
			return steps.Result{}, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(in.RunDir, record)), 0o700); err != nil {
		return steps.Result{}, err
	}
	if err := writeFile(filepath.Join(in.RunDir, record), data); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"status": h.Status}
	if h.Status == "blocked" {
		reason := ""
		if h.Reason != nil {
			reason = *h.Reason
		}
		captures["reason"] = reason
		if rerun != "" {
			r := Rerun{Agent: agentPath(in.Path, agent), Reason: reason}
			return steps.Result{
				Outcome: steps.Blocked("the agent is blocked: "+reason,
					"resolve the blocker, then `prodcaptain resume "+in.RunID()+"`: step "+r.Agent+" runs again, with the project as it is then, and the run keeps its earlier steps"),
				Output: BlockedPark{Handoff: h, Rerun: &r}, Captures: captures,
			}, nil
		}
		return steps.Result{
			Outcome: steps.Blocked("the agent is blocked: "+reason, "resolve the blocker, then "+again),
			Output:  h, Captures: captures,
		}, nil
	}
	return steps.Result{Outcome: steps.OK(), Output: h, Captures: captures}, nil
}

// withUnrunnable is the implementation's handoff data, h, with each acceptance
// criterion the run found before the implementation to need a command the
// implementer can't execute (criteria.CommandsFile, #68) added to its
// criteria not confirmed, once: the run reports it as not confirmed, whatever
// the agent listed. An entry of the agent's own that holds the criterion's
// text, in whatever words around it, is that criterion, so the operator
// records one outcome for it (J3.10). Each entry is one criterion only, and
// the longest criteria are matched first, so a recorded criterion that holds
// another's text never takes that other's entry. Without such a criterion,
// data is returned unchanged.
func withUnrunnable(runDir string, data []byte, h *Handoff) ([]byte, error) {
	c, ok, err := criteria.ReadCommands(runDir)
	if err != nil || !ok {
		return data, err
	}
	own := h.CriteriaNotConfirmed
	taken := make([]bool, len(own))
	named := make([]bool, len(c.Criteria))
	order := make([]int, len(c.Criteria))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(flat(c.Criteria[b].Criterion)) - len(flat(c.Criteria[a].Criterion)) })
	for _, i := range order {
		criterion := flat(c.Criteria[i].Criterion)
		for j, s := range own {
			if !taken[j] && strings.Contains(flat(s), criterion) {
				taken[j], named[i] = true, true
				break
			}
		}
	}
	added := false
	for i, u := range c.Criteria {
		if !named[i] {
			h.CriteriaNotConfirmed = append(h.CriteriaNotConfirmed, u.Line())
			added = true
		}
	}
	if !added {
		return data, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	doc["criteria_not_confirmed"] = h.CriteriaNotConfirmed
	return json.MarshalIndent(doc, "", "  ")
}

// Invalid is the blocked outcome of a step, in, that found the output of the
// agent step agent (a step ID of in's scope) invalid: problem says what is
// wrong, and written is what the agent wrote, nil for nothing. It records the
// retry (RetryFile) with rel, the agent's handoff path, so the driver sends
// the step back to its agent once on its own, and resume --fix-handoff again
// (#175); the agent's new session is told problem. handoff.validate uses it
// for the handoff itself, and a step that checks another file the same agent
// writes, such as a milestone round's lists, for that file.
func Invalid(in steps.Input, agent, rel, problem string, written []byte) (steps.Result, error) {
	r := Retry{Agent: agentPath(in.Path, agent), Path: rel, Errors: problem, Handoff: shown(written)}
	// A handoff the step's agent was sent back for once already is not
	// sent again on its own.
	if prev, ok, err := ReadRetry(in.RunDir); err != nil {
		return steps.Result{}, err
	} else if ok && prev.Agent == r.Agent {
		r.Sent = prev.Sent
	}
	if err := writeRetry(in.RunDir, r); err != nil {
		return steps.Result{}, err
	}
	o := steps.Blocked("the handoff of step "+r.Agent+" is invalid: "+problem,
		"ask its agent to fix it: `prodcaptain resume "+in.RunID()+" --fix-handoff`")
	return steps.Result{Outcome: o, Output: Park{InvalidHandoff: &r}}, nil
}

// Blocked reports whether the handoff the run's last agent session left in
// the worktree is a valid one with status blocked, and its reason. A missing
// or invalid handoff is not blocked: handoff.validate fails it later.
func Blocked(in steps.Input) (reason string, blocked bool, err error) {
	data, err := os.ReadFile(filepath.Join(in.ProjectRoot, Rel(in.RunID()))) // #nosec G304 -- a file in the run's worktree
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read the handoff: %w", err)
	}
	var h Handoff
	if json.Unmarshal(data, &h) != nil || h.Status != "blocked" {
		return "", false, nil
	}
	schemas, err := Content(in.RunDir)
	if err != nil {
		return "", false, err
	}
	if err := schema.Validate(schemas, "handoff", data); err != nil {
		var faults schema.Errors
		if !errors.As(err, &faults) {
			return "", false, err
		}
		return "", false, nil
	}
	if h.Reason != nil {
		reason = *h.Reason
	}
	return reason, true, nil
}

// Read reads the validated handoff in a run folder.
func Read(runDir string) (Handoff, error) {
	var h Handoff
	data, err := os.ReadFile(filepath.Join(runDir, File)) // #nosec G304 -- the run's own folder
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return h, fmt.Errorf("%s: %w", filepath.Join(runDir, File), err)
	}
	return h, nil
}

// writeFile writes data to path whole: a temporary file, then a rename.
func writeFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
