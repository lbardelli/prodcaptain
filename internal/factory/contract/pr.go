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
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// MergeName is the built-in that merges the pull request whose contract
// changes the gate approved (J3b.7).
const MergeName = "contract.merge"

// PRFile is what contract.manifest records, with with.pr, of the pull request
// whose contract changes an approve-contracts run reviews: the gate and
// Approve read its contract documents from the merge, not the worktree.
const PRFile = "contract-pr.json"

// MergedFile is what contract.merge records once GitHub merged the pull
// request.
const MergedFile = "contract-merge.json"

// PRReview is PRFile: the pull request, the base branch's commit and the
// pull request's head the merge was computed from, the tree the merge would
// leave on the base branch, the contract documents it changes there, and
// those it deletes. ReadyHead is the head its readiness approved, when the
// run was given one.
type PRReview struct {
	PR        int      `json:"pr"`
	URL       string   `json:"url"`
	Repo      string   `json:"repo"`
	Base      string   `json:"base"`
	BaseSHA   string   `json:"base_sha"`
	Head      string   `json:"head"`
	ReadyHead string   `json:"ready_head,omitempty"`
	Tree      string   `json:"tree"`
	Docs      []string `json:"docs"`
	Deleted   []string `json:"deleted"`
}

// changesNone tells whether the merge changes no contract document.
func (p PRReview) changesNone() bool { return len(p.Docs) == 0 && len(p.Deleted) == 0 }

// Merged is MergedFile.
type Merged struct {
	PR     int    `json:"pr"`
	Head   string `json:"head"`
	Commit string `json:"commit,omitempty"`
	At     string `json:"at"`
}

// ReadPRReview reads PRFile in the run folder dir; ok is false for a run
// that reviews no pull request.
func ReadPRReview(dir string) (p PRReview, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(dir, PRFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, false, fmt.Errorf("%s: %w", filepath.Join(dir, PRFile), err)
	}
	return p, true, nil
}

// ReadMerged reads MergedFile in the run folder dir; ok is false until
// contract.merge merged the pull request.
func ReadMerged(dir string) (m Merged, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(dir, MergedFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	return m, true, json.Unmarshal(data, &m)
}

// livePR is a pull request as GitHub has it now.
type livePR struct {
	Number            int    `json:"number"`
	URL               string `json:"url"`
	State             string `json:"state"`
	HeadRefOid        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	MergeCommit       *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

// viewPR reads pull request number of repo.
func (r *run) viewPR(ctx context.Context, repo string, number int) (livePR, error) {
	var pr livePR
	out, err := r.gh.Read(ctx, "pr", "view", strconv.Itoa(number), "--repo", repo,
		"--json", "number,url,state,headRefOid,baseRefName,isCrossRepository,mergeCommit")
	if err != nil {
		return pr, err
	}
	if err := json.Unmarshal(out, &pr); err != nil || pr.Number != number {
		return pr, fmt.Errorf("gh pr view %d printed no pull request", number)
	}
	return pr, nil
}

// errConflicts is a pull request that doesn't merge cleanly into its base.
var errConflicts = errors.New("conflicts")

// reviewPR reads pull request number as the merge would leave it on the base
// branch, computed in git without touching the worktree (J3b.7): it fetches
// the base branch and the pull request's head, merges them with git
// merge-tree, and lists the contract documents the pull request adds,
// changes or deletes, with their sha256 in the merge. A pull request that
// isn't open, targets another base or comes from another repository is
// refused; one that doesn't merge cleanly is errConflicts.
func (r *run) reviewPR(ctx context.Context, number int) (PRReview, map[string]string, error) {
	repo, base, err := r.profile.GitHub()
	if err != nil {
		return PRReview{}, nil, err
	}
	if repo == "" || base == "" {
		return PRReview{}, nil, r.refuse("set github.repo and github.base_branch in "+r.profile.Path, "the profile names no repository or base branch")
	}
	pr, err := r.viewPR(ctx, repo, number)
	if err != nil {
		return PRReview{}, nil, err
	}
	// A milestone run's pull request merges into that run's own
	// release-candidate branch, whatever base it has now: one retargeted since
	// is refused (J3b.7, ADR-028).
	if base, err = runs.PRTarget(r.home, r.profile.ID, number, base); err != nil {
		return PRReview{}, nil, err
	}
	switch {
	case !strings.EqualFold(pr.State, "open"):
		return PRReview{}, nil, &refusal{reason: fmt.Sprintf("pull request #%d is %s", number, strings.ToLower(pr.State)), next: "Approve and merge is only for an open pull request"}
	case pr.BaseRefName != base:
		return PRReview{}, nil, &refusal{reason: fmt.Sprintf("pull request #%d targets %s, not %s", number, pr.BaseRefName, base), next: fmt.Sprintf("set its base branch to %s on GitHub, then try again; or review it and merge it by hand", base)}
	case pr.IsCrossRepository:
		return PRReview{}, nil, &refusal{reason: fmt.Sprintf("pull request #%d comes from another repository", number), next: "review it and merge it by hand"}
	}
	tracking := "refs/remotes/origin/" + base
	if _, err := r.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking, "refs/pull/"+strconv.Itoa(number)+"/head"); err != nil {
		return PRReview{}, nil, err
	}
	if _, err := r.git.Run(ctx, "cat-file", "-e", pr.HeadRefOid+"^{commit}"); err != nil {
		return PRReview{}, nil, fmt.Errorf("pull request #%d's head %s is not on origin: %w", number, pr.HeadRefOid, err)
	}
	baseSHA, err := r.git.Run(ctx, "rev-parse", "--verify", tracking+"^{commit}")
	if err != nil {
		return PRReview{}, nil, err
	}
	baseSHA = strings.TrimSpace(baseSHA)
	tree, err := r.git.Run(ctx, "merge-tree", "--write-tree", "--no-messages", baseSHA, pr.HeadRefOid)
	if err != nil {
		var gitErr *gitx.Error
		if errors.As(err, &gitErr) && strings.TrimSpace(gitErr.Stderr) == "" {
			return PRReview{}, nil, errConflicts // exit 1, with the conflicts on stdout
		}
		return PRReview{}, nil, err
	}
	tree, _, _ = strings.Cut(strings.TrimSpace(tree), "\n")
	mergeBase, err := r.git.Run(ctx, "merge-base", baseSHA, pr.HeadRefOid)
	if err != nil {
		return PRReview{}, nil, err
	}
	out, err := r.git.Run(ctx, "diff", "--name-only", "-z", "--no-renames", strings.TrimSpace(mergeBase), pr.HeadRefOid)
	if err != nil {
		return PRReview{}, nil, err
	}
	rev := PRReview{PR: number, URL: pr.URL, Repo: repo, Base: base, BaseSHA: baseSHA, Head: pr.HeadRefOid, Tree: tree, Docs: []string{}, Deleted: []string{}}
	sums := map[string]string{}
	for _, path := range strings.Split(out, "\x00") {
		if _, ok := RoleOf(r.project, path); path == "" || !ok {
			continue
		}
		sum, err := r.blobSHA256(ctx, tree, path)
		if err != nil {
			return PRReview{}, nil, err
		}
		if sum == "" {
			rev.Deleted = append(rev.Deleted, path)
			continue
		}
		rev.Docs, sums[path] = append(rev.Docs, path), sum
	}
	return rev, sums, nil
}

// blobSHA256 is the sha256 of the file at path in treeish, "" when there is
// none.
func (r *run) blobSHA256(ctx context.Context, treeish, path string) (string, error) {
	kind, err := r.git.Run(ctx, "cat-file", "-t", treeish+":"+path)
	if err != nil || strings.TrimSpace(kind) != "blob" {
		return "", nil
	}
	text, err := r.git.Run(ctx, "cat-file", "blob", treeish+":"+path)
	if err != nil {
		return "", err
	}
	return SHA256([]byte(text)), nil
}

// prNumber is with.pr as a pull request's number, 0 when it is empty.
func (r *run) prNumber() (int, error) {
	text := strings.TrimPrefix(strings.TrimSpace(r.in.With["pr"]), "#")
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("with.pr must be a pull request's number, not %q", r.in.With["pr"])
	}
	return n, nil
}

// conflictsOutcome blocks the run on a pull request that doesn't merge
// cleanly (J3b.7).
func (r *run) conflictsOutcome(number int) steps.Result {
	return steps.Result{Outcome: steps.Blocked(
		fmt.Sprintf("pull request #%d doesn't merge cleanly into its base branch, so its contract documents can't be shown as the merge would leave them", number),
		fmt.Sprintf("resolve the conflicts on pull request #%d's branch, then `prodcaptain resume %s`", number, r.in.RunID()))}
}

// manifestPR is contract.manifest with with.pr (J3b.7): the manifest of the
// contract documents the pull request adds or changes, as the merge would
// leave them on the base branch (reviewPR), with the ones it deletes in
// PRFile. Each document is changed when the merge's revision isn't the base
// branch's. The run records PRFile; with.ready_head, the head the pull
// request's readiness approved, goes in it too. A pull request that changes
// no contract document has nothing to approve: without with.ready_head it
// is refused; with it, as when the milestone run couldn't list its files
// and its issue waits for approval (ADR-020), the run records PRFile and
// writes no manifest, so the workflow skips the gate, and contract.merge
// merges it at that head, as J3b.4 would have (R4-1).
//
// Captures: manifest ("" when there is nothing to approve), sha256,
// changed, unchanged, documents and head.
func (r *run) manifestPR(ctx context.Context, number int) (steps.Result, error) {
	rev, sums, err := r.reviewPR(ctx, number)
	if errors.Is(err, errConflicts) {
		return r.conflictsOutcome(number), nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	rev.ReadyHead = strings.TrimSpace(r.in.With["ready_head"])
	if rev.changesNone() {
		if rev.ReadyHead == "" {
			return steps.Result{}, &refusal{reason: fmt.Sprintf("pull request #%d changes no contract document: there is nothing to approve", number),
				next: "review it and merge it on GitHub"}
		}
		if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, PRFile), rev); err != nil {
			return steps.Result{}, err
		}
		captures := map[string]string{"manifest": "", "sha256": "", "changed": "0", "unchanged": "0", "documents": "", "head": rev.Head}
		return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
	}
	data, changed, err := r.prManifest(ctx, rev, sums)
	if err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, PRFile), rev); err != nil {
		return steps.Result{}, err
	}
	out, err := r.writeChosen(ctx, data)
	if err != nil || out == "" {
		return steps.Result{Outcome: steps.Failed("the agents' run folder in the worktree can't be used", "fix it, then `prodcaptain resume "+r.in.RunID()+"`")}, err
	}
	captures := map[string]string{"manifest": out, "sha256": SHA256(data), "changed": strconv.Itoa(changed),
		"unchanged": strconv.Itoa(len(rev.Docs) - changed), "documents": strings.Join(append(slices.Clone(rev.Docs), rev.Deleted...), ","), "head": rev.Head}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// prManifest is the manifest of rev's contract documents, at sums, and how
// many changed since the base branch. With no document left, as when the
// pull request only deletes them, the first deleted one stands in as the
// brief, at no sha256.
func (r *run) prManifest(ctx context.Context, rev PRReview, sums map[string]string) ([]byte, int, error) {
	m := Manifest{FeatureSlug: "contracts-pr-" + strconv.Itoa(rev.PR), Docs: []ManifestDoc{}, BaseGitSHA: rev.BaseSHA, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	changed := 0
	for _, p := range rev.Docs {
		role, _ := RoleOf(r.project, p)
		blob, err := r.git.Run(ctx, "rev-parse", "--verify", rev.Tree+":"+p)
		if err != nil {
			return nil, 0, err
		}
		was, err := r.blobSHA256(ctx, rev.BaseSHA, p)
		if err != nil {
			return nil, 0, err
		}
		var section *string
		if d, ok := r.project.Doc(role); ok && role != adrRole && d.Section != "" {
			section = &d.Section
		}
		d := ManifestDoc{Role: role, Path: p, Section: section, SHA256: sums[p], GitSHA: strings.TrimSpace(blob), Changed: was != sums[p]}
		if d.Changed {
			changed++
		}
		m.Docs = append(m.Docs, d)
	}
	if len(m.Docs) > 0 {
		m.Brief = ManifestBrief{Path: m.Docs[0].Path, SHA256: m.Docs[0].SHA256}
	} else {
		m.Brief = ManifestBrief{Path: rev.Deleted[0], SHA256: ""}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	data = append(data, '\n')
	if _, err := decodeManifest(r.schemas, data); err != nil {
		return nil, 0, r.refuse("check the profile's context.docs", "the manifest does not satisfy schemas/contract-manifest.json: %v", err)
	}
	return data, changed, nil
}

// writeChosen writes the manifest data where manifestChosen writes its own,
// in the agents' run folder of the worktree, which git ignores, with the
// run's copy, and returns its worktree path; "" when that folder can't be
// used.
func (r *run) writeChosen(ctx context.Context, data []byte) (string, error) {
	if o, err := prompt.CheckWorkDir(ctx, r.in.ProjectRoot, r.in.RunID(), ""); err != nil || o != nil {
		return "", err
	}
	out := filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(r.in.RunID())), ChosenFile))
	if err := stateio.WriteFileDurable(r.abs(out), data); err != nil {
		return "", err
	}
	return out, stateio.WriteFileDurable(filepath.Join(r.in.RunDir, ManifestFile), data)
}

// prGate is what the gate and Approve read in a run that reviews a pull
// request: its review now, the merge's sha256 of each document, and the
// manifest as the merge would leave the documents now.
type prGate struct {
	rev  PRReview
	sums map[string]string
}

// livePR reads the run's pull request again, as PRFile names it: nil, with
// no error, for a run that reviews none.
func (r *run) livePR(ctx context.Context) (*prGate, error) {
	was, ok, err := ReadPRReview(r.in.RunDir)
	if err != nil || !ok {
		return nil, err
	}
	rev, sums, err := r.reviewPR(ctx, was.PR)
	if err != nil {
		return nil, err
	}
	rev.ReadyHead = was.ReadyHead
	return &prGate{rev: rev, sums: sums}, nil
}

// sum is the sha256 of the document at path as the merge would leave it, ""
// when it would leave none.
func (g *prGate) sum(path string) string { return g.sums[path] }

// changes are what a gate on g shows besides the diff: the pull request,
// its head, the documents it deletes, and the commits added since the head
// its readiness approved.
func (r *run) changes(ctx context.Context, g *prGate) (*GatePR, error) {
	p := &GatePR{Number: g.rev.PR, URL: g.rev.URL, Head: g.rev.Head, ReadyHead: g.rev.ReadyHead, Deleted: g.rev.Deleted}
	if g.rev.ReadyHead != "" && g.rev.ReadyHead != g.rev.Head {
		out, err := r.git.Run(ctx, "log", "--no-color", "--format=%h %s", g.rev.ReadyHead+".."+g.rev.Head)
		if err != nil {
			p.Since = []string{"the commits since " + g.rev.ReadyHead + " can't be listed: " + err.Error()}
		} else {
			p.Since = strings.Split(strings.TrimSpace(out), "\n")
		}
	}
	return p, nil
}

// GatePR is, in a gate's park, the pull request whose contract changes it
// approves (J3b.7): its head, which the approval is bound to, the contract
// documents it deletes, and, when its head isn't the one its readiness
// approved, that head and the commits added since.
type GatePR struct {
	Number    int      `json:"number"`
	URL       string   `json:"url"`
	Head      string   `json:"head"`
	ReadyHead string   `json:"ready_head,omitempty"`
	Since     []string `json:"since,omitempty"`
	Deleted   []string `json:"deleted,omitempty"`
}

// prDiff is the diff of the documents paths, and of those deleted, from the
// base branch to the merge.
func (r *run) prDiff(ctx context.Context, g *prGate, paths []string) (string, error) {
	all := append(slices.Clone(paths), g.rev.Deleted...)
	if len(all) == 0 {
		return "", nil
	}
	return r.git.Run(ctx, append([]string{"diff", "--no-color", "--no-ext-diff", "--no-renames", g.rev.BaseSHA, g.rev.Tree, "--"}, all...)...)
}

// mergeStep is contract.merge, after the gate of an approve-contracts run
// with pr=<number> (J3b.7): it merges the pull request through the REST API
// at the head the approval names, with the profile's merge method and
// sha=<head>, so GitHub merges that head or nothing. It reads the pull
// request first: one merged already is recorded and not merged again, so a
// resume never merges twice. A head that moved since the approval is not
// merged. The approval is recorded first, so it stays when GitHub refuses
// the merge, and a resume tries it again. It writes MergedFile. Captures:
// merged (true) and commit.
func (r *run) mergeStep(ctx context.Context) (steps.Result, error) {
	rev, ok, err := ReadPRReview(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !ok {
		return steps.Result{}, r.refuse("run contract.manifest with pr=<number> first", "the run reviews no pull request")
	}
	// A merge that changes no contract document has nothing to approve: it
	// merges at the head its readiness approved (manifestPR).
	nothing := rev.changesNone() && rev.ReadyHead != ""
	var a Approval
	head := rev.ReadyHead
	if !nothing {
		a, err = readApproval(r.schemas, filepath.Join(r.in.RunDir, RunApproval))
		if err != nil || a.Decision != "approve" || a.GitSHA == "" {
			return steps.Result{}, r.refuse("approve the contract changes at the gate first", "the run has no approval of pull request #%d's contract changes", rev.PR)
		}
		head = a.GitSHA
	}
	done := func(pr livePR) (steps.Result, error) {
		// Retargeted after the review, it may have reached another branch.
		if pr.BaseRefName != rev.Base {
			return steps.Result{Outcome: steps.Failed(
				fmt.Sprintf("pull request #%d was merged into %s, not %s, the branch its review was for, so its merge is not recorded", rev.PR, pr.BaseRefName, rev.Base),
				fmt.Sprintf("bring its change to %s with a new pull request, and revert it on %s if it doesn't belong there", rev.Base, pr.BaseRefName))}, nil
		}
		m := Merged{PR: rev.PR, Head: pr.HeadRefOid, At: time.Now().UTC().Format(time.RFC3339)}
		if pr.MergeCommit != nil {
			m.Commit = pr.MergeCommit.Oid
		}
		if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, MergedFile), m); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.OK(), Output: m, Captures: map[string]string{"merged": "true", "commit": m.Commit}}, nil
	}
	pr, err := r.viewPR(ctx, rev.Repo, rev.PR)
	if err != nil {
		return steps.Result{}, err
	}
	again := "approve its contract changes again with `prodcaptain run " + ApproveWorkflow + " pr=" + strconv.Itoa(rev.PR) + "`"
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return done(pr)
	case "CLOSED":
		return steps.Result{Outcome: steps.Failed(fmt.Sprintf("pull request #%d was closed without being merged; the approval stays", rev.PR),
			fmt.Sprintf("reopen it, then `prodcaptain resume %s`", r.in.RunID()))}, nil
	}
	if nothing {
		if res, err := r.mergeNothing(ctx, rev, pr, again); err != nil || res.Outcome.Status != "" {
			return res, err
		}
	} else if pr.HeadRefOid != head {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("pull request #%d moved to %s after its contract changes were approved at %s, so it was not merged", rev.PR, shortSHA(pr.HeadRefOid), shortSHA(head)),
			again)}, nil
	}
	// The base branch may have moved since the approval: the merge must
	// still leave the documents as they were approved. (mergeNothing has
	// checked that a merge with nothing to approve still changes none.)
	if !nothing {
		if same, err := r.mergeApproved(ctx, a.SHA256); err != nil || !same {
			if errors.Is(err, errConflicts) || err == nil {
				return steps.Result{Outcome: steps.Failed(
					fmt.Sprintf("the base branch moved after pull request #%d's contract changes were approved, and the merge would now leave them otherwise, so it was not merged", rev.PR),
					again)}, nil
			}
			return steps.Result{}, err
		}
	}
	method := r.mergeMethod()
	_, mergeErr := r.gh.Write(ctx, "api", "-X", "PUT", "repos/"+rev.Repo+"/pulls/"+strconv.Itoa(rev.PR)+"/merge",
		"-f", "sha="+head, "-f", "merge_method="+method)
	if ctx.Err() != nil {
		return steps.Result{}, ctx.Err()
	}
	after, err := r.viewPR(ctx, rev.Repo, rev.PR)
	if err != nil {
		return steps.Result{}, err
	}
	if strings.EqualFold(after.State, "merged") {
		return done(after)
	}
	why := "GitHub did not merge it"
	if mergeErr != nil {
		why = strings.SplitN(strings.TrimSpace(mergeErr.Error()), "\n", 2)[0]
	}
	return steps.Result{Outcome: steps.Failed(
		fmt.Sprintf("pull request #%d was not merged at %s: %s; its contract changes stay approved", rev.PR, shortSHA(head), why),
		"fix what GitHub reports, then `prodcaptain resume "+r.in.RunID()+"`")}, nil
}

// mergeNothing checks, before contract.merge merges a pull request whose
// merge changed no contract document, that it is still at the head its
// readiness approved, and that its merge, as it would be now, still changes
// none: a result with no Outcome status lets the merge go on.
func (r *run) mergeNothing(ctx context.Context, rev PRReview, pr livePR, again string) (steps.Result, error) {
	if pr.HeadRefOid != rev.ReadyHead {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("pull request #%d is at %s, not at %s, the head its readiness approved, so it was not merged", rev.PR, shortSHA(pr.HeadRefOid), shortSHA(rev.ReadyHead)),
			fmt.Sprintf("review pull request #%d and merge it on GitHub", rev.PR))}, nil
	}
	g, err := r.livePR(ctx)
	if errors.Is(err, errConflicts) {
		return r.conflictsOutcome(rev.PR), nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	if !g.rev.changesNone() {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("pull request #%d's merge now changes the contract documents %s, so it was not merged", rev.PR, strings.Join(append(slices.Clone(g.rev.Docs), g.rev.Deleted...), ", ")),
			again)}, nil
	}
	return steps.Result{}, nil
}

// mergeMethod is the profile's milestone_runner.merge_method, merge by
// default.
func (r *run) mergeMethod() string {
	var shape struct {
		Runner struct {
			MergeMethod string `json:"merge_method"`
		} `json:"milestone_runner"`
	}
	if json.Unmarshal(r.profile.Doc, &shape) != nil || shape.Runner.MergeMethod == "" {
		return "merge"
	}
	return shape.Runner.MergeMethod
}

// shortSHA is a commit's first 12 hex digits.
func shortSHA(sha string) string { return sha[:min(len(sha), 12)] }

// prNow is the manifest of g as the gate would show it now, keeping the
// manifest m's creation time, and its base when the documents are the same,
// so that only a change to a document, or to which documents the pull
// request changes, makes a new one.
func (r *run) prNow(ctx context.Context, g *prGate, m Manifest) ([]byte, error) {
	rev := g.rev
	same := len(m.Docs) == len(rev.Docs)
	for i := 0; same && i < len(m.Docs); i++ {
		same = m.Docs[i].Path == rev.Docs[i] && m.Docs[i].SHA256 == g.sum(rev.Docs[i])
	}
	if same {
		rev.BaseSHA = m.BaseGitSHA
	}
	data, _, err := r.prManifest(ctx, rev, g.sums)
	if err != nil {
		return nil, err
	}
	var now Manifest
	if err := json.Unmarshal(data, &now); err != nil {
		return nil, err
	}
	now.CreatedAt = m.CreatedAt
	out, err := json.MarshalIndent(now, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// prRefresh brings the manifest at path, m with text data, up to the pull
// request as g reads it now, and writes it, with the run's copy and PRFile,
// when it changed; it returns the manifest's text.
func (r *run) prRefresh(ctx context.Context, path string, g *prGate, m Manifest, data []byte) ([]byte, error) {
	now, err := r.prNow(ctx, g, m)
	if err != nil {
		return nil, err
	}
	if err := stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, PRFile), g.rev); err != nil {
		return nil, err
	}
	if string(now) == string(data) {
		return data, nil
	}
	if err := stateio.WriteFileDurable(r.abs(path), now); err != nil {
		return nil, err
	}
	return now, stateio.WriteFileDurable(filepath.Join(r.in.RunDir, ManifestFile), now)
}

// mergeApproved tells whether the merge of the run's pull request, as it
// would be now, leaves its contract documents as the manifest approved at
// sum lists them.
func (r *run) mergeApproved(ctx context.Context, sum string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(r.in.RunDir, ManifestFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return false, err
	}
	m, err := decodeManifest(r.schemas, data)
	if err != nil {
		return false, err
	}
	g, err := r.livePR(ctx)
	if err != nil {
		return false, err
	}
	now, err := r.prNow(ctx, g, m)
	if err != nil {
		return false, err
	}
	return SHA256(now) == sum, nil
}
