package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// roundListsDoc is RoundLists, as the round's designer writes it per
// schemas/round-lists.json.
type roundListsDoc struct {
	NoChange []int    `json:"no_change"`
	ByHand   []ByHand `json:"by_hand"`
}

// roundLists is milestone.round_lists (J3b.8, #288), after the round's
// designer and its handoff, before the contracts gate: it records the
// designer's lists in RoundFile. They are the issues of the round that need
// no contract change, and each install or proof by hand an issue needs
// before its delivery, which an agent's step can't do, with the operator's
// answer, done or not yet. The answers are input, not approval: an issue
// with one not done yet isn't delivered in this run, and keeps it as its
// reason to wait (milestone.next). Lists that are missing, off
// schemas/round-lists.json or name an issue outside the round go back to the
// designer, as an invalid handoff does (handoff.Invalid). With: agent, the
// designer's step ID in this step's scope, and handoff, its handoff's
// worktree path. Captures: no_change and not_yet, their numbers.
func (m *milestoneRun) roundLists(_ context.Context) (steps.Result, error) {
	r, err := m.readRound()
	if err != nil {
		return steps.Result{}, err
	}
	if !r.Needed {
		return steps.Result{Outcome: steps.OK(), Output: r, Captures: map[string]string{"no_change": "0", "not_yet": "0"}}, nil
	}
	agent := m.in.With["agent"]
	if agent == "" || strings.Contains(agent, "/") {
		return steps.Result{}, fmt.Errorf("with.agent %q must be the ID of the round's designer step, in this step's scope", agent)
	}
	rel := m.in.With["handoff"]
	if rel == "" {
		rel = handoff.Rel(m.in.RunID())
	}
	lists := r.lists()
	invalid := func(problem string, written []byte) (steps.Result, error) {
		return handoff.Invalid(m.in, agent, rel, "the round's lists at "+lists+", which this step writes with its handoff as the milestone-contracts skill says, "+problem, written)
	}
	data, err := os.ReadFile(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(lists))) // #nosec G304 -- the run's agents' folder
	if errors.Is(err, fs.ErrNotExist) {
		return invalid("are missing", nil)
	}
	if err != nil {
		return steps.Result{}, err
	}
	content, err := handoff.Content(m.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if err := schema.Validate(content, "round-lists", data); err != nil {
		var faults schema.Errors
		if !errors.As(err, &faults) && json.Valid(data) {
			return steps.Result{}, err
		}
		return invalid("are not valid: "+err.Error(), data)
	}
	var doc roundListsDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return invalid("can't be read: "+err.Error(), data)
	}
	var outside []string
	in := func(n int) {
		if !slices.ContainsFunc(r.Issues, func(i RoundIssue) bool { return i.Issue == n }) && !slices.Contains(outside, "#"+strconv.Itoa(n)) {
			outside = append(outside, "#"+strconv.Itoa(n))
		}
	}
	for _, n := range doc.NoChange {
		in(n)
	}
	for _, b := range doc.ByHand {
		in(b.Issue)
	}
	if len(outside) > 0 {
		return invalid("name "+strings.Join(outside, ", ")+", not an issue of the round", data)
	}
	r.Listed, r.NoChange, r.ByHand = true, doc.NoChange, doc.ByHand
	if err := m.saveRound(r); err != nil {
		return steps.Result{}, err
	}
	notYet := 0
	for _, b := range r.ByHand {
		if b.Answer != ByHandDone {
			notYet++
		}
	}
	return steps.Result{Outcome: steps.OK(), Output: r,
		Captures: map[string]string{"no_change": strconv.Itoa(len(r.NoChange)), "not_yet": strconv.Itoa(notYet)}}, nil
}
