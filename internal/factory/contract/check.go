package contract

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
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/steps"
)

// RefState is a cited contract as the check found it: its current sha256
// (nil when the file is gone), and the approval of that revision, if any.
type RefState struct {
	Ref
	Current  *string `json:"current_sha256"`
	Approval string  `json:"approval,omitempty"`
}

// Blocker is one reason a contract is not usable, with the action that
// resolves it.
type Blocker struct {
	Reason string `json:"reason"`
	Next   string `json:"next"`
}

// approveNext is the action that approves a contract document's current
// revision: the one gate, in a design run.
func approveNext(path string) string {
	return "approve the current revision of " + path + " at the contracts gate of a design run (prodcaptain approve)"
}

// Evaluate checks each of refs in worktree against approved: every cited
// contract must be approved at its current revision (J3.1), the cited one
// too. A cited file that is gone, or whose current revision is neither the
// cited one nor approved, is a blocker with its own action.
func Evaluate(worktree string, refs []Ref, approved Approved) ([]RefState, []Blocker, error) {
	states := []RefState{}
	var blockers []Blocker
	for _, ref := range refs {
		st := RefState{Ref: ref}
		path, ok := localPath(ref.Path)
		if !ok {
			blockers = append(blockers, Blocker{"the cited contract " + ref.Path + " is not a path inside the worktree", "correct the issue's Contract refs"})
			states = append(states, st)
			continue
		}
		sum, err := fileSHA256(filepath.Join(worktree, filepath.FromSlash(path)))
		if err != nil {
			return nil, nil, err
		}
		if sum != "" {
			st.Current = &sum
			st.Approval = approved.Record(path, sum)
		}
		switch {
		case sum == "":
			blockers = append(blockers, Blocker{"the cited contract " + path + " no longer exists", "restore " + path})
		case st.Approval != "":
		case sum != ref.Cited:
			blockers = append(blockers, Blocker{"contract changed since planning: " + path, approveNext(path)})
		default:
			blockers = append(blockers, Blocker{"the cited contract " + path + " is not approved at its current revision", approveNext(path)})
		}
		states = append(states, st)
	}
	return states, blockers, nil
}

// Given is a contract the check was given in with.contract: a worktree file,
// its revision, and that revision's approval, if any.
type Given struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	GitBlob  string `json:"git_blob"`
	Approval string `json:"approval,omitempty"`
}

// CheckOutput is contract.json: what contract.check found.
type CheckOutput struct {
	V         int        `json:"v"`
	CheckedAt string     `json:"checked_at"`
	Contract  *Given     `json:"contract"`
	Refs      []RefState `json:"contract_refs"`
	Blocked   *Blocker   `json:"blocked"`
}

// check is contract.check. It reads the run's issue (fetch.issue), or the
// issues its pull request closes (fetch.pr), and checks every contract they
// cite in their Contract refs sections (Evaluate),
// and the contract with.contract names, if any, against the project's
// approved manifests (ReadApproved). Every cited contract must be approved
// at its current revision, as preflight's contracts.approved has it, since
// the issue may have changed since preflight read it. The profile's
// require_contract_approval decides only that an issue must cite at least
// one contract, and that with.contract must be approved too.
//
// It never asks: the contracts pass, or the run parks as blocked, with one
// action per blocker. A resume runs the check again.
//
// With implemented "true" (the check before the commit), the contracts must
// be the ones the first check gave the implementer, each still at that
// revision (<run>/contract-staged.json, written by a passing check without
// it); a later revision blocks even when it is approved, and so does a
// contract only one of the two checks has.
//
// It writes <run>/contract.json (CheckOutput). Captures: refs, the number of
// contracts the issue cites.
func (r *run) check(ctx context.Context) (steps.Result, error) {
	issues, closing, err := r.issues()
	if err != nil {
		return steps.Result{}, err
	}
	implemented := r.in.With["implemented"] == "true"
	approved, err := ReadApproved(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID))
	if err != nil {
		return steps.Result{}, err
	}
	strict := r.project.RequireContractApproval
	var refs []Ref
	var uncited []string
	for _, issue := range issues {
		cited := Refs(issue.Body)
		if len(cited) == 0 {
			uncited = append(uncited, "#"+strconv.Itoa(issue.Number))
		}
		for _, ref := range cited {
			if !slices.ContainsFunc(refs, func(x Ref) bool { return x.Path == ref.Path && x.Cited == ref.Cited }) {
				refs = append(refs, ref)
			}
		}
	}
	states, blockers, err := Evaluate(r.in.ProjectRoot, refs, approved)
	if err != nil {
		return steps.Result{}, err
	}
	out := CheckOutput{V: 1, CheckedAt: time.Now().UTC().Format(time.RFC3339), Refs: states}

	if given := r.in.With["contract"]; given != "" {
		path, ok := localPath(given)
		if !ok {
			return steps.Result{}, fmt.Errorf("with.contract %q must be a path inside the worktree", given)
		}
		file := filepath.Join(r.in.ProjectRoot, filepath.FromSlash(path))
		sum, err := fileSHA256(file)
		if err != nil {
			return steps.Result{}, err
		}
		if sum == "" {
			return steps.Result{}, r.refuse("pass an existing contract path", "there is no contract file %s", path)
		}
		blob, err := r.git.Run(ctx, "hash-object", "--", path)
		if err != nil {
			return steps.Result{}, err
		}
		out.Contract = &Given{Path: path, SHA256: sum, GitBlob: strings.TrimSpace(blob), Approval: approved.Record(path, sum)}
		if strict && out.Contract.Approval == "" {
			blockers = append(blockers, Blocker{"the contract " + path + " is not approved at its current revision", approveNext(path)})
		}
	}
	// with.contract is checked besides the issue's refs, never in their place.
	switch {
	case strict && !closing && len(uncited) > 0:
		blockers = append(blockers, Blocker{"missing contract: the issue cites none, and " + r.profile.Path + " requires an approved one",
			"plan the issue from approved contracts and cite them in its Contract refs section"})
	case strict && len(uncited) > 0:
		blockers = append(blockers, Blocker{"missing contract: issue " + strings.Join(uncited, ", ") + ", which the pull request closes, cites none, and " +
			r.profile.Path + " requires an approved one", "plan each issue from approved contracts and cite them in its Contract refs section"})
	}

	staged := filepath.Join(r.in.RunDir, StagedFile)
	if implemented {
		drift, err := r.drift(staged, out)
		if err != nil {
			return steps.Result{}, err
		}
		blockers = append(blockers, drift...)
	}

	res := steps.Result{Outcome: steps.OK(), Output: &out, Captures: map[string]string{"refs": strconv.Itoa(len(refs))}}
	if len(blockers) > 0 {
		reasons, actions := make([]string, len(blockers)), make([]string, len(blockers))
		for i, b := range blockers {
			reasons[i], actions[i] = b.Reason, b.Next
		}
		res.Outcome = r.blocked(reasons, actions)
		out.Blocked = &Blocker{Reason: res.Outcome.Reason, Next: res.Outcome.Next}
	}
	if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, CheckFile), out); err != nil {
		return steps.Result{}, err
	}
	// The revisions the implementer is given, for the check before the commit.
	if !implemented && out.Blocked == nil {
		if err := stateio.WriteJSONDurable(staged, out); err != nil {
			return steps.Result{}, err
		}
	}
	return res, nil
}

// issues are the issues whose contracts the run checks: its issue
// (fetch.issue), or else every issue its pull request closes (fetch.pr),
// none for a pull request that closes none. closing tells which.
func (r *run) issues() (issues []fetch.Issue, closing bool, err error) {
	if _, err := os.Stat(filepath.Join(r.in.RunDir, fetch.IssueFile)); !errors.Is(err, fs.ErrNotExist) {
		issue, err := fetch.ReadIssue(r.in.RunDir)
		if err != nil {
			return nil, false, r.refuse("run fetch.issue first", "%v", err)
		}
		return []fetch.Issue{issue}, false, nil
	}
	issues, ok, err := fetch.ReadClosingIssues(r.in.RunDir)
	switch {
	case err != nil:
		return nil, false, err
	case !ok:
		return nil, false, r.refuse("run fetch.issue or fetch.pr first", "the run has no issue: neither %s nor %s exists", fetch.IssueFile, fetch.ClosingIssuesFile)
	}
	return issues, true, nil
}

// drift names each contract that is not the one the staged check gave the
// implementer: a revision that changed, and a contract (with.contract or a
// cited ref) that only one of the two checks has.
func (r *run) drift(staged string, now CheckOutput) ([]Blocker, error) {
	data, err := os.ReadFile(staged) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, r.refuse("run contract.check before the implementer, or "+r.in.AbandonThenRerun(), "there is no %s: no contract check ran before the implementer", StagedFile)
	}
	if err != nil {
		return nil, err
	}
	var was CheckOutput
	if err := json.Unmarshal(data, &was); err != nil {
		return nil, fmt.Errorf("%s: %w", staged, err)
	}
	var blockers []Blocker
	changed := func(path, from string) {
		blockers = append(blockers, Blocker{
			Reason: fmt.Sprintf("the contract %s changed while the implementer worked (it worked from sha256 %s)", path, short(from)),
			Next:   "restore " + path + " to that revision, or " + r.in.AbandonThenRerun(),
		})
	}
	other := func(what, path, reason string) {
		blockers = append(blockers, Blocker{
			Reason: fmt.Sprintf("the %s %s %s", what, path, reason),
			Next:   "check the same contracts before the implementer and before the commit, or " + r.in.AbandonThenRerun(),
		})
	}
	switch {
	case was.Contract == nil && now.Contract != nil:
		other("contract", now.Contract.Path, "was not given to the implementer")
	case was.Contract != nil && now.Contract == nil:
		other("contract", was.Contract.Path, "the implementer was given is not checked before the commit")
	case was.Contract != nil && was.Contract.Path != now.Contract.Path:
		other("contract", was.Contract.Path, "the implementer was given is not checked before the commit")
		other("contract", now.Contract.Path, "was not given to the implementer")
	case was.Contract != nil && was.Contract.SHA256 != now.Contract.SHA256:
		changed(now.Contract.Path, was.Contract.SHA256)
	}
	given := map[string]*string{}
	for _, ref := range was.Refs {
		given[ref.Path] = ref.Current
	}
	current := map[string]bool{}
	for _, ref := range now.Refs {
		current[ref.Path] = true
		old, ok := given[ref.Path]
		switch {
		case !ok:
			other("cited contract", ref.Path, "was not given to the implementer")
		case !sameSHA(old, ref.Current):
			from := "none"
			if old != nil {
				from = *old
			}
			changed(ref.Path, from)
		}
	}
	for _, ref := range was.Refs {
		if !current[ref.Path] {
			other("cited contract", ref.Path, "the implementer was given is not checked before the commit")
			current[ref.Path] = true // named once
		}
	}
	return blockers, nil
}

func sameSHA(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func short(sum string) string { return sum[:min(len(sum), 7)] }
