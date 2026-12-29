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

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// roundListsDoc is RoundLists, as the round's designer writes it per
// schemas/round-lists.json.
type roundListsDoc struct {
	NoChange    []int                `json:"no_change"`
	ByHand      []ByHand             `json:"by_hand"`
	Explanation []contract.Explained `json:"explanation"`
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
// worktree path. It also records whether the designer changed any file since
// the round's base, as contract.manifest counts them: with none, no
// contracts gate opens, and milestone.round_save approves the round on the
// lists the operator accepted, with no pull request. The lists' explanation
// (#321) says what each change means for the operator: it names only issues
// of the round, none that needs no change, and isn't empty when the designer
// changed a file. It is recorded in RoundFile, each issue with its title and
// link, and written at contract.ExplanationRel for contract.manifest, which
// keeps it with the manifest for the gate. A redraft writes it again.
// Captures: no_change and not_yet, their numbers, and changed, true when the
// designer changed a file.
func (m *milestoneRun) roundLists(ctx context.Context) (steps.Result, error) {
	r, err := m.readRound()
	if err != nil {
		return steps.Result{}, err
	}
	if !r.Needed {
		return steps.Result{Outcome: steps.OK(), Output: r, Captures: map[string]string{"no_change": "0", "not_yet": "0", "changed": "false"}}, nil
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
	var unneeded []string
	for _, e := range doc.Explanation {
		in(e.Issue)
		if slices.Contains(doc.NoChange, e.Issue) && !slices.Contains(unneeded, "#"+strconv.Itoa(e.Issue)) {
			unneeded = append(unneeded, "#"+strconv.Itoa(e.Issue))
		}
	}
	if len(outside) > 0 {
		return invalid("name "+strings.Join(outside, ", ")+", not an issue of the round", data)
	}
	if len(unneeded) > 0 {
		return invalid("explain a change for "+strings.Join(unneeded, ", ")+", which no_change says needs none", data)
	}
	// A designer that changed nothing has no change for the contracts gate:
	// the operator accepted its lists in the interactive step, and that
	// approves the round (J3b.8).
	changed, err := contract.ChangedSince(ctx, m.git, r.Base)
	if err != nil {
		return steps.Result{}, err
	}
	// Each change is explained before the operator approves it (#321). Lists
	// with no explanation key at all passed a run's older schema, which
	// asked for none: that run's review shows its documents as before.
	if len(changed) > 0 && doc.Explanation != nil && len(doc.Explanation) == 0 {
		return invalid("have no explanation, though the round changed "+strings.Join(changed, ", ")+
			": explain each change with its issue, journey and step, today, after delivery and why", data)
	}
	explained := make([]contract.Explained, 0, len(doc.Explanation))
	for _, e := range doc.Explanation {
		if i := slices.IndexFunc(r.Issues, func(i RoundIssue) bool { return i.Issue == e.Issue }); i >= 0 {
			e.Title, e.URL = r.Issues[i].Title, r.Issues[i].URL
		}
		explained = append(explained, e)
	}
	if err := stateio.WriteJSONDurable(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(contract.ExplanationRel(m.in.RunID()))), explained); err != nil {
		return steps.Result{}, err
	}
	r.Listed, r.NoChange, r.ByHand, r.Explanation = true, doc.NoChange, doc.ByHand, explained
	r.ListsSHA256, r.Unchanged = contract.SHA256(data), len(changed) == 0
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
		Captures: map[string]string{"no_change": strconv.Itoa(len(r.NoChange)), "not_yet": strconv.Itoa(notYet), "changed": strconv.FormatBool(!r.Unchanged)}}, nil
}
