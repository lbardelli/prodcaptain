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

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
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
// resolves it. Approve is the document whose approval at its current
// revision resolves it (J11.3); empty for a blocker an approval can't fix,
// such as a cited file that is gone, which keeps its own action.
//
// Linked is, in its place, the document of the project that holds this
// project's contracts whose approval there resolves it (#182): a run of that
// project approves it, and then continues the blocked run.
type Blocker struct {
	Reason  string `json:"reason"`
	Next    string `json:"next"`
	Approve string `json:"approve,omitempty"`
	Linked  string `json:"linked,omitempty"`
}

// ApproveWorkflow approves chosen contract documents at the one gate, outside
// a design or setup run (J9.7, J11): with documents=<path>,…, with for=<run>
// the documents that block that run, or every document that needs it.
const ApproveWorkflow = "approve-contracts"

// ApproveCommand is the command that approves the contract documents the run
// id is blocked on, and then continues that run (J11.3).
func ApproveCommand(runID string) string {
	return "prodcaptain run " + ApproveWorkflow + " for=" + runID
}

// ApproveNext is the next action of a blocker an approval resolves, for the
// run id: one command for all of them, which continues the run once they are
// approved. Outside a run, it approves the documents that need it.
func ApproveNext(runID string) string {
	if runID == "" {
		return "review and approve it with `prodcaptain run " + ApproveWorkflow + "`"
	}
	return "review and approve them with `" + ApproveCommand(runID) + "`, which then continues this run"
}

// Approvable are the documents whose approval would unblock the run parked
// with p: what contract.check and preflight's contracts.approved recorded in
// a blocked park's data, apart from the other blockers (J11.3). It is nil for
// any other park.
func Approvable(p *model.Park) []string { return parkDocs(p).Approve }

// Linked are the documents of the project that holds the contracts of the
// run parked with p, whose approval there would unblock it (#182): as
// Approvable, for a project whose contracts another project holds. It is nil
// for any other park.
func Linked(p *model.Park) []string { return parkDocs(p).Linked }

// parkDocs are the documents a blocked park's data records for approval.
func parkDocs(p *model.Park) (d struct {
	Approve []string `json:"approve"`
	Linked  []string `json:"linked"`
}) {
	if p == nil || p.Kind != model.ParkBlocked || p.Data == nil {
		return d
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return d
	}
	if json.Unmarshal(data, &d) != nil {
		d.Approve, d.Linked = nil, nil
	}
	return d
}

// Pending are the documents of approve that still need approval, by docs
// (ReadDocuments), in order: a blocked run's park keeps the documents it was
// blocked on, and one may have been approved since, at another gate (J11.3).
// A document approved at its current revision, gone, or no longer one of the
// project's is left out; one whose state can't be told stays, so the
// approval says why.
func Pending(approve []string, docs []Doc) []string {
	var out []string
	for _, path := range approve {
		i := slices.IndexFunc(docs, func(d Doc) bool { return d.Path == path })
		if i >= 0 && (docs[i].NeedsApproval() || docs[i].State == StateUnknown) {
			out = append(out, path)
		}
	}
	return out
}

// Approvals are the documents blockers name for approval, each once, in order.
func Approvals(blockers []Blocker) []string {
	return docsOf(blockers, func(b Blocker) string { return b.Approve })
}

// LinkedApprovals are the documents blockers name for approval in the project
// that holds the contracts (Blocker.Linked), each once, in order.
func LinkedApprovals(blockers []Blocker) []string {
	return docsOf(blockers, func(b Blocker) string { return b.Linked })
}

func docsOf(blockers []Blocker, doc func(Blocker) string) []string {
	var out []string
	for _, b := range blockers {
		if d := doc(b); d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// Evaluate checks each of refs in worktree against approved: every cited
// contract must be approved at its current revision (J3.1), the cited one
// too. A cited file that is gone, or whose current revision is neither the
// cited one nor approved, is a blocker with its own action. A contract
// document of pr (RoleOf) that exists but isn't approved at its current
// revision is one an approval resolves: its action is ApproveNext for runID,
// the run the check is for. Any other file, such as a design run's plan,
// only a design run's gate approves.
func Evaluate(worktree string, refs []Ref, approved Approved, runID string, pr profile.Project) ([]RefState, []Blocker, error) {
	return EvaluateAt(func(path string) (string, error) {
		return fileSHA256(filepath.Join(worktree, filepath.FromSlash(path)))
	}, refs, approved, runID, pr)
}

// EvaluateAt is Evaluate with each cited file's sha256 read by sum, "" when
// there is no such file: such as at a revision of git rather than in the
// worktree.
func EvaluateAt(sum func(path string) (string, error), refs []Ref, approved Approved, runID string, pr profile.Project) ([]RefState, []Blocker, error) {
	states := []RefState{}
	var blockers []Blocker
	for _, ref := range refs {
		st := RefState{Ref: ref}
		path, ok := localPath(ref.Path)
		if !ok {
			blockers = append(blockers, Blocker{Reason: "the cited contract " + ref.Path + " is not a path inside the worktree", Next: "correct the issue's Contract refs"})
			states = append(states, st)
			continue
		}
		at, err := sum(path)
		if err != nil {
			return nil, nil, err
		}
		if at != "" {
			st.Current = &at
			st.Approval = approved.Record(path, at)
		}
		switch {
		case at == "":
			blockers = append(blockers, Blocker{Reason: "the cited contract " + path + " no longer exists", Next: "restore " + path})
		case st.Approval != "":
		case at != ref.Cited:
			blockers = append(blockers, unapproved(pr, "contract changed since planning: "+path, path, runID))
		default:
			blockers = append(blockers, unapproved(pr, "the cited contract "+path+" is not approved at its current revision", path, runID))
		}
		states = append(states, st)
	}
	return states, blockers, nil
}

// unapproved is the blocker of path, which isn't approved at its current
// revision: one an approval resolves when it is a contract document of pr,
// else one a design run's gate must approve.
func unapproved(pr profile.Project, reason, path, runID string) Blocker {
	if _, ok := RoleOf(pr, path); ok {
		return Blocker{Reason: reason, Next: ApproveNext(runID), Approve: path}
	}
	return Blocker{Reason: reason, Next: "approve the current revision of " + path + " at the contracts gate of a design run (prodcaptain approve)"}
}

// Given is a contract the check was given in with.contract: a worktree file,
// its revision, and that revision's approval, if any.
type Given struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	GitBlob  string `json:"git_blob"`
	Approval string `json:"approval,omitempty"`
}

// CheckOutput is contract.json: what contract.check found. Approve are the
// documents whose approval would resolve a blocker, apart from the blockers
// an approval can't resolve; a blocked run's park carries them (J11.3).
// Linked are those of the project that holds the contracts, which a run of
// that project approves (#182).
type CheckOutput struct {
	V         int        `json:"v"`
	CheckedAt string     `json:"checked_at"`
	Contract  *Given     `json:"contract"`
	Refs      []RefState `json:"contract_refs"`
	Blocked   *Blocker   `json:"blocked"`
	Approve   []string   `json:"approve,omitempty"`
	Linked    []string   `json:"linked,omitempty"`
	// Head is the commit the worktree was at when the check ran, which the
	// check before the commit reads the contracts at (ADR-020).
	Head string `json:"head,omitempty"`
}

// ReadCheck reads contract.json, what contract.check found, in the run folder
// runDir; ok is false when it hasn't run.
func ReadCheck(runDir string) (CheckOutput, bool, error) {
	var c CheckOutput
	data, err := os.ReadFile(filepath.Join(runDir, CheckFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	return c, true, json.Unmarshal(data, &c)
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
// contract only one of the two checks has. They are read in git, not in the
// worktree: at the commit the first check ran at, or where the branch now
// leaves origin/<base> when that is later, as when the branch merged the
// base branch since. This run's own edit of a contract document is then
// part of the change, which milestone.merge, or the operator, approves
// before it is merged (J3.6, ADR-020); a contract the base branch changed
// since still blocks. A project whose contracts another project holds reads
// them there, as without it.
//
// With approvable "true" (the onboarding hand-off's check, J1b.8), it
// captures approve, the number of documents an approval resolves, and
// documents, their paths separated by commas, for the gate that follows; and
// linked, those of the project that holds the contracts, which no gate here
// approves (#182).
// The other blockers are left to the run that delivers the issue. It parks
// only when another run of the project already approves one of those
// documents (ApprovalRunFor): blocked on them, with no second gate listing
// them (J11.2), so that Go leads to that run while it approves them; a
// resume checks again.
//
// It writes <run>/contract.json (CheckOutput). Captures: refs, the number of
// contracts the issue cites.
func (r *run) check(ctx context.Context) (steps.Result, error) {
	issues, closing, err := r.issues()
	if err != nil {
		return steps.Result{}, err
	}
	implemented := r.in.With["implemented"] == "true"
	// The documents are read where they are: the project's own checkout, or
	// the project that holds its contracts (#182), with its approvals.
	src, err := r.source()
	if err != nil {
		return steps.Result{}, err
	}
	docsGit := r.git
	if src.Linked() {
		docsGit = src.Git(r.git.Env)
	}
	approved, err := ReadApproved(ctx, docsGit, r.schemas, src.ApprovalsDir(r.home))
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
	read := func(path string) (string, error) {
		return fileSHA256(filepath.Join(src.Worktree(), filepath.FromSlash(path)))
	}
	if implemented && !src.Linked() {
		if read, err = r.atStaged(ctx); err != nil {
			return steps.Result{}, err
		}
	}
	states, blockers, err := EvaluateAt(read, refs, approved, r.in.RunID(), src.Project())
	if err != nil {
		return steps.Result{}, err
	}
	blockers = src.Elsewhere(blockers, r.in.RunID())
	out := CheckOutput{V: 1, CheckedAt: time.Now().UTC().Format(time.RFC3339), Refs: states}

	if given := r.in.With["contract"]; given != "" {
		path, ok := localPath(given)
		if !ok {
			return steps.Result{}, fmt.Errorf("with.contract %q must be a path inside the worktree", given)
		}
		sum, err := read(path)
		if err != nil {
			return steps.Result{}, err
		}
		if sum == "" {
			return steps.Result{}, r.refuse("pass an existing contract path", "there is no contract file %s", path)
		}
		blob, err := docsGit.Run(ctx, "hash-object", "--", path)
		if err != nil {
			return steps.Result{}, err
		}
		out.Contract = &Given{Path: path, SHA256: sum, GitBlob: strings.TrimSpace(blob), Approval: approved.Record(path, sum)}
		if strict && out.Contract.Approval == "" {
			blockers = append(blockers, src.Elsewhere([]Blocker{unapproved(src.Project(), "the contract "+path+" is not approved at its current revision", path, r.in.RunID())}, r.in.RunID())...)
		}
	}
	// with.contract is checked besides the issue's refs, never in their place.
	switch {
	case strict && !closing && len(uncited) > 0:
		blockers = append(blockers, Blocker{Reason: "missing contract: the issue cites none, and " + r.profile.Path + " requires an approved one",
			Next: "plan the issue from approved contracts and cite them in its Contract refs section"})
	case strict && len(uncited) > 0:
		blockers = append(blockers, Blocker{Reason: "missing contract: issue " + strings.Join(uncited, ", ") + ", which the pull request closes, cites none, and " +
			r.profile.Path + " requires an approved one", Next: "plan each issue from approved contracts and cite them in its Contract refs section"})
	}

	staged := filepath.Join(r.in.RunDir, StagedFile)
	if implemented {
		drift, drifted, err := r.drift(staged, out)
		if err != nil {
			return steps.Result{}, err
		}
		// A contract that changed while the implementer worked, or that it
		// was not given, goes back to its revision: approving the new one
		// would not let the commit through.
		blockers = slices.DeleteFunc(blockers, func(b Blocker) bool {
			return b.Approve != "" && drifted[b.Approve] || b.Linked != "" && drifted[b.Linked]
		})
		blockers = append(blockers, drift...)
	}

	out.Approve, out.Linked = Approvals(blockers), LinkedApprovals(blockers)
	res := steps.Result{Outcome: steps.OK(), Output: &out, Captures: map[string]string{"refs": strconv.Itoa(len(refs))}}
	if r.in.With["approvable"] == "true" {
		// The hand-off's check (J1b.8): it names the documents an approval
		// resolves, for the gate that follows, unless another run already
		// approves one of them.
		under, err := r.underWay(out.Approve)
		if err != nil {
			return steps.Result{}, err
		}
		if under {
			// Parked as on any blocker an approval resolves, with no run
			// named in it: Go names the run that already approves a
			// document while it does (J11.2), and this run's approval once
			// it doesn't.
			var reasons []string
			for _, b := range blockers {
				if b.Approve != "" {
					reasons = append(reasons, b.Reason)
				}
			}
			res.Outcome = steps.Blocked(strings.Join(reasons, "; "), ApproveNext(r.in.RunID()))
			out.Blocked = &Blocker{Reason: res.Outcome.Reason, Next: res.Outcome.Next}
			return res, stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, CheckFile), out)
		}
		res.Captures["approve"] = strconv.Itoa(len(out.Approve))
		res.Captures["documents"] = strings.Join(out.Approve, ",")
		res.Captures["linked"] = strings.Join(out.Linked, ",")
		return res, stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, CheckFile), out)
	}
	if len(blockers) > 0 {
		res.Outcome = r.blockedOn(blockers)
		out.Blocked = &Blocker{Reason: res.Outcome.Reason, Next: res.Outcome.Next}
	}
	if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, CheckFile), out); err != nil {
		return steps.Result{}, err
	}
	// The revisions the implementer is given, for the check before the commit.
	if !implemented && out.Blocked == nil {
		if head, err := r.git.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
			out.Head = strings.TrimSpace(head)
		}
		if err := stateio.WriteJSONDurable(staged, out); err != nil {
			return steps.Result{}, err
		}
	}
	return res, nil
}

// atStaged reads a file's sha256 where the check before the commit reads
// the contracts: at the commit the staged check ran at, or at the merge base
// of HEAD and origin/<base>, as the worktree last fetched it, when that is a
// later commit; "" for a file that isn't there. Without a staged check, the
// worktree, as drift then refuses the check.
func (r *run) atStaged(ctx context.Context) (func(string) (string, error), error) {
	was, ok, err := readStaged(filepath.Join(r.in.RunDir, StagedFile))
	if err != nil || !ok {
		return func(path string) (string, error) { return fileSHA256(r.abs(path)) }, err
	}
	_, base, err := r.profile.GitHub()
	if err != nil {
		return nil, err
	}
	if base == "" {
		return nil, r.refuse("set github.base_branch in "+r.profile.Path, "the profile has no github.base_branch")
	}
	// A milestone's child branches from its release-candidate branch (J3b.9).
	if base, err = runs.TargetBranch(r.in.RunDir, base); err != nil {
		return nil, err
	}
	point, err := r.git.Run(ctx, "merge-base", "HEAD", "refs/remotes/origin/"+base)
	if err != nil {
		return nil, err
	}
	point = strings.TrimSpace(point)
	// The staged commit, unless the branch point is the same or later, or
	// HEAD no longer has it.
	if s := was.Head; s != "" && s != point {
		_, later := r.git.Run(ctx, "merge-base", "--is-ancestor", s, point)
		_, kept := r.git.Run(ctx, "merge-base", "--is-ancestor", s, "HEAD")
		if later != nil && kept == nil {
			point = s
		}
	}
	return func(path string) (string, error) { return r.blobSHA256(ctx, point, path) }, nil
}

// readStaged reads the staged check at path; ok is false when there is none.
func readStaged(path string) (CheckOutput, bool, error) {
	var was CheckOutput
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return was, false, nil
	}
	if err != nil {
		return was, false, err
	}
	if err := json.Unmarshal(data, &was); err != nil {
		return was, false, fmt.Errorf("%s: %w", path, err)
	}
	return was, true, nil
}

// underWay tells whether a run of the project, this one aside, already
// approves one of docs (ApprovalRunFor).
func (r *run) underWay(docs []string) (bool, error) {
	if len(docs) == 0 {
		return false, nil
	}
	all, err := runs.List(r.home)
	if err != nil {
		return false, err
	}
	var mine []runs.Info
	for _, x := range all {
		if x.Project == r.profile.ID && x.ID != r.in.RunID() {
			mine = append(mine, x)
		}
	}
	for _, d := range docs {
		if ApprovalRunFor(mine, d) != nil {
			return true, nil
		}
	}
	return false, nil
}

// blockedOn is the outcome that parks the run on blockers: each reason, and
// each action once. The approval's action continues the run by itself, so a
// resume follows only the other actions (J11.3).
func (r *run) blockedOn(blockers []Blocker) steps.Outcome {
	var reasons, approve, other []string
	for _, b := range blockers {
		reasons = append(reasons, b.Reason)
		list := &other
		if b.Approve != "" || b.Linked != "" {
			list = &approve
		}
		if !slices.Contains(*list, b.Next) {
			*list = append(*list, b.Next)
		}
	}
	if len(other) == 0 {
		return steps.Blocked(strings.Join(reasons, "; "), strings.Join(approve, "; "))
	}
	o := r.blocked(reasons, other)
	if len(approve) > 0 {
		o.Next = strings.Join(approve, "; ") + "; " + o.Next
	}
	return o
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
func (r *run) drift(staged string, now CheckOutput) ([]Blocker, map[string]bool, error) {
	was, ok, err := readStaged(staged)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, r.refuse("run contract.check before the implementer, or "+r.in.AbandonThenRerun(), "there is no %s: no contract check ran before the implementer", StagedFile)
	}
	var blockers []Blocker
	drifted := map[string]bool{}
	changed := func(path, from string) {
		drifted[path] = true
		blockers = append(blockers, Blocker{
			Reason: fmt.Sprintf("the contract %s changed while the implementer worked (it worked from sha256 %s)", path, short(from)),
			Next:   "restore " + path + " to that revision, or " + r.in.AbandonThenRerun(),
		})
	}
	other := func(what, path, reason string) {
		drifted[path] = true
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
	return blockers, drifted, nil
}

func sameSHA(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func short(sum string) string { return sum[:min(len(sum), 7)] }
