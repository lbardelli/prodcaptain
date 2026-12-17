// Package review holds the review built-ins. So far it has review.summary,
// which writes a run's summary.json; selection, the cycle and readiness come
// with Stage 2.
package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/handoff"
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

	// Handoff is what the skill produced, from the run's validated handoff;
	// absent when the run has none.
	Handoff *HandoffOutput `json:"handoff,omitempty"`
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
// the run's handoff.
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

// summary is review.summary. It writes <run>/summary.json from the run's
// run.json, the worktree's HEAD and the run's validated handoff, whose
// summary, database changes, operator actions, assumptions and follow-ups it
// carries. Its input
// outcome (optional) is the run's outcome; by default it is the handoff's
// status, and "unknown" with no handoff. The summary is written in the format
// of the summary schema of the run's snapshot, checked against it before it is
// written, and written again whole on each run of the step.
func summary(ctx context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" {
		return steps.Result{}, errors.New("review.summary needs a run folder")
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return steps.Result{}, fmt.Errorf("read the run: %w", err)
	}
	s := Summary{
		Run:       RunRef{RunID: run.ID, ProjectID: run.Project, Workflow: run.Workflow},
		CheckRefs: []string{}, FindingRefs: []string{}, ApprovalRefs: []string{}, UnresolvedIDs: []string{},
		Usage:   "unavailable",
		Outcome: in.With["outcome"],
	}
	schemas, err := handoff.Content(in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	// A snapshot from before #103 has a summary schema that refuses them.
	notes, err := schema.Declares(schemas, "summary", "assumptions", "follow_ups")
	if err != nil {
		return steps.Result{}, err
	}
	if notes {
		s.Assumptions, s.FollowUps = []Assumption{}, []FollowUp{}
	}
	if pos, err := guard.Where(ctx, in.ProjectRoot); err != nil {
		return steps.Result{}, err
	} else if pos.Head != "" {
		s.HeadSHA = &pos.Head
	}
	h, err := handoff.Read(in.RunDir)
	switch {
	case err == nil:
		if s.Outcome == "" {
			s.Outcome = h.Status
		}
		s.Reason = h.Reason
		s.Handoff = &HandoffOutput{Summary: h.Summary, DBChanges: nonNil(h.DBChanges), OperatorActions: nonNil(h.OperatorActions)}
		// Without notes, the snapshot's handoff schema refused them too, so
		// the handoff has none to drop.
		if notes {
			for _, a := range h.Assumptions {
				s.Assumptions = append(s.Assumptions, Assumption{Origin: HandoffOrigin, Text: a.Text, Source: a.Source})
			}
			for _, f := range h.FollowUps {
				s.FollowUps = append(s.FollowUps, FollowUp{Origin: HandoffOrigin, Text: f})
			}
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return steps.Result{}, err
	}
	if s.Outcome == "" {
		s.Outcome = "unknown"
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return steps.Result{}, err
	}
	data = append(data, '\n')
	if err := schema.Validate(schemas, "summary", data); err != nil {
		return steps.Result{}, fmt.Errorf("the run's summary: %w", err)
	}
	path := filepath.Join(in.RunDir, SummaryFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return steps.Result{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"outcome": s.Outcome, "file": path}
	if s.HeadSHA != nil {
		captures["head_sha"] = *s.HeadSHA
	}
	return steps.Result{Outcome: steps.OK(), Output: s, Captures: captures}, nil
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
