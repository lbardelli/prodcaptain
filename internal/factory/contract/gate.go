package contract

import (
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
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// GateName is the one gate (SA, Human input): it approves the contract
// documents a run's manifest lists, bound to each one's sha256 and HEAD.
const GateName = "gate.contracts"

// maxDiff is the most of the documents' diff a gate's park carries: the park
// is kept in the run's state, and the node panel shows it.
const maxDiff = 256 << 10

// Errors of Approve, which the CLI gives their kinds.
var (
	// ErrNotWaiting refuses an approval of a run that doesn't wait at the
	// contracts gate.
	ErrNotWaiting = errors.New("the run is not waiting at the contracts gate")
	// ErrStale refuses an approval of a revision other than the one the
	// gate shows: a document, the manifest or HEAD changed since.
	ErrStale = errors.New("approval stale")
)

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// GatePark is what gate.contracts parks with, as the approval park's data:
// the manifest it waits on, at its sha256 and HEAD, each document it lists
// and the diff of the changed ones since the manifest's base, or, with Since
// "approved", since each one's last approved revision.
type GatePark struct {
	Gate           string    `json:"gate"`
	Manifest       string    `json:"manifest"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	GitSHA         string    `json:"git_sha"`
	Since          string    `json:"since,omitempty"`
	Docs           []GateDoc `json:"docs"`
	Diff           string    `json:"diff"`
	DiffTruncated  bool      `json:"diff_truncated,omitempty"`
	// PR is the pull request whose contract changes the gate approves, as
	// the merge would leave them on the base branch (J3b.7); GitSHA is then
	// its head.
	PR *GatePR `json:"pr,omitempty"`
}

// GateDoc is one document the gate approves. BaseBlob, with Since
// "approved", is the git blob of its last approved revision the diff starts
// from; empty when git doesn't have it, and the diff then is the whole
// document.
type GateDoc struct {
	Role     string `json:"role"`
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Changed  bool   `json:"changed"`
	BaseBlob string `json:"base_blob,omitempty"`
}

// gate is gate.contracts, with.manifest the manifest contract.manifest wrote,
// and with.since (optional) "approved" to show each changed document's diff
// since its last approved revision rather than since the manifest's base
// (J9.7).
//
// The manifest is first brought up to the documents as they are: a listed
// document edited since gets its new sha256 (and the manifest a new one), so
// an edit made after an approval reopens the gate on resume. The gate then
// passes when an approval of the contracts gate matches: of this manifest, at
// its current sha256 and at HEAD. The run's own approval counts, and so does
// the project's record of that sha256, kept across runs, which is then copied
// to the run. Otherwise the run parks as approval{manifest, manifest_sha256,
// git_sha} until `prodcaptain approve` records one.
//
// Captures: manifest, sha256 and git_sha.
func (r *run) gate(ctx context.Context) (steps.Result, error) {
	if err := r.local(); err != nil {
		return steps.Result{}, err
	}
	manifest, ok := localPath(r.in.With["manifest"])
	if !ok {
		return steps.Result{}, fmt.Errorf("with.manifest %q must be a path inside the worktree", r.in.With["manifest"])
	}
	data, err := os.ReadFile(r.abs(manifest)) // #nosec G304 -- a worktree file
	if err != nil {
		return steps.Result{}, r.refuse("write the manifest with contract.manifest first", "cannot read the manifest %s: %v", manifest, err)
	}
	since := r.in.With["since"]
	if since != "" && since != SinceApproved {
		return steps.Result{}, fmt.Errorf("with.since must be %q or empty, not %q", SinceApproved, since)
	}
	m, err := decodeManifest(r.schemas, data)
	if err != nil {
		return steps.Result{}, r.refuse("rebuild the manifest with contract.manifest", "%s does not satisfy schemas/contract-manifest.json: %v", manifest, err)
	}
	g, err := r.livePR(ctx)
	if errors.Is(err, errConflicts) {
		was, _, _ := ReadPRReview(r.in.RunDir)
		return r.conflictsOutcome(was.PR), nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	var head string
	if g != nil {
		// The pull request's contract changes, as the merge would leave them
		// now: a new head or merge result shows its new changes (J3b.7).
		if data, err = r.prRefresh(ctx, manifest, g, m, data); err != nil {
			return steps.Result{}, err
		}
		if m, err = decodeManifest(r.schemas, data); err != nil {
			return steps.Result{}, err
		}
		head = g.rev.Head
	} else {
		if data, err = r.refresh(ctx, manifest, &m, data, since); err != nil {
			return steps.Result{}, err
		}
		if head, err = r.head(ctx); err != nil {
			return steps.Result{}, err
		}
	}
	sum := SHA256(data)
	if a, ok := r.matching(manifest, sum, head); ok {
		if err := writeApproval(filepath.Join(r.in.RunDir, RunApproval), a); err != nil {
			return steps.Result{}, err
		}
		// Which step passed, by its full path, for Reopen.
		if err := stateio.WriteFileDurable(filepath.Join(r.in.RunDir, GateStep), []byte(r.in.Path+"\n")); err != nil {
			return steps.Result{}, err
		}
		captures := map[string]string{"manifest": manifest, "sha256": sum, "git_sha": head}
		return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
	}
	park := GatePark{Gate: Gate, Manifest: manifest, ManifestSHA256: sum, GitSHA: head, Since: since, Docs: []GateDoc{}}
	var changed []string
	for _, d := range m.Docs {
		park.Docs = append(park.Docs, GateDoc{Role: d.Role, Path: d.Path, SHA256: d.SHA256, Changed: d.Changed})
		if d.Changed {
			changed = append(changed, d.Path)
		}
	}
	if g != nil {
		if park.Diff, err = r.prDiff(ctx, g, changed); err != nil {
			return steps.Result{}, err
		}
		if park.PR, err = r.changes(ctx, g); err != nil {
			return steps.Result{}, err
		}
	} else if since == SinceApproved {
		var bases map[string]string
		if park.Diff, bases, err = r.diffSinceApproved(ctx, m.Docs); err != nil {
			return steps.Result{}, err
		}
		for i := range park.Docs {
			park.Docs[i].BaseBlob = bases[park.Docs[i].Path]
		}
	} else if park.Diff, err = r.diff(ctx, m.BaseGitSHA, changed); err != nil {
		return steps.Result{}, err
	}
	if len(park.Diff) > maxDiff {
		park.Diff, park.DiffTruncated = park.Diff[:maxDiff], true
	}
	o := steps.Blocked("the contract documents in "+manifest+" wait for approval at the contracts gate",
		"read the diff, then approve them with `prodcaptain approve "+r.in.RunID()+" --sha256 "+sum+"`")
	o.ParkKind = steps.ParkApproval
	return steps.Result{Outcome: o, Output: park}, nil
}

// refresh brings the manifest m, whose text is data, up to its documents as
// the worktree holds them: each listed document whose sha256 changed gets
// its new sha256 and git blob, and whether it differs from the manifest's
// base, or, with mode "approved", from its last approved revision. A changed
// manifest is written back, with the run's copy, and its new text returned. A
// listed document that is gone parks nothing: it fails the step, as the
// manifest can't be approved without it.
func (r *run) refresh(ctx context.Context, manifest string, m *Manifest, data []byte, mode string) ([]byte, error) {
	var since []string
	edited := false
	for i := range m.Docs {
		d := &m.Docs[i]
		sum, err := fileSHA256(r.abs(d.Path))
		if err != nil {
			return nil, err
		}
		switch {
		case sum == "":
			return nil, r.refuse("restore "+d.Path+", or rebuild the manifest with contract.manifest", "the contract document %s that %s lists is gone", d.Path, manifest)
		case sum == d.SHA256:
			continue
		case mode == SinceApproved:
			blob, err := r.git.Run(ctx, "hash-object", "--", d.Path)
			if err != nil {
				return nil, err
			}
			_, differs, err := r.lastApproved(ctx, d.Path, sum)
			if err != nil {
				return nil, err
			}
			d.SHA256, d.GitSHA, d.Changed, edited = sum, strings.TrimSpace(blob), differs, true
			continue
		}
		if since == nil {
			if since, err = r.changedSince(ctx, m.BaseGitSHA); err != nil {
				return nil, err
			}
		}
		blob, err := r.git.Run(ctx, "hash-object", "--", d.Path)
		if err != nil {
			return nil, err
		}
		d.SHA256, d.GitSHA, d.Changed, edited = sum, strings.TrimSpace(blob), slices.Contains(since, d.Path), true
	}
	if sum, err := fileSHA256(r.abs(m.Brief.Path)); err != nil {
		return nil, err
	} else if sum == "" {
		return nil, r.refuse("restore the brief "+m.Brief.Path, "the brief %s that %s names is gone", m.Brief.Path, manifest)
	} else if sum != m.Brief.SHA256 {
		m.Brief.SHA256, edited = sum, true
	}
	if !edited {
		return data, nil
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	if err := stateio.WriteFileDurable(r.abs(manifest), out); err != nil {
		return nil, err
	}
	if err := stateio.WriteFileDurable(filepath.Join(r.in.RunDir, ManifestFile), out); err != nil {
		return nil, err
	}
	return out, nil
}

// head is the worktree's HEAD commit.
func (r *run) head(ctx context.Context) (string, error) {
	out, err := r.git.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	return strings.TrimSpace(out), err
}

// matching is an approval of manifest at sum and HEAD head: the run's own,
// else the project's record of that sha256.
func (r *run) matching(manifest, sum, head string) (Approval, bool) {
	for _, path := range []string{
		filepath.Join(r.in.RunDir, RunApproval),
		filepath.Join(ApprovalsDir(r.home, r.profile.ID), sum+"."+Gate+".json"),
	} {
		a, err := readApproval(r.schemas, path)
		if err == nil && a.Gate == Gate && a.Decision == "approve" && a.Artifact == manifest && a.SHA256 == sum && a.GitSHA == head {
			return a, true
		}
	}
	return Approval{}, false
}

// diff is the diff of the changed documents paths since base: git's for a
// tracked one, and the whole text, added, for one git doesn't track yet.
func (r *run) diff(ctx context.Context, base string, paths []string) (string, error) {
	var b strings.Builder
	for _, p := range paths {
		out, err := r.git.Run(ctx, "diff", "--no-color", "--no-ext-diff", "--no-renames", base, "--", p)
		if err != nil {
			return "", err
		}
		if out != "" {
			b.WriteString(out)
			continue
		}
		if _, err := r.git.Run(ctx, "ls-files", "--error-unmatch", "--", p); err == nil {
			continue // tracked, and the same as at base
		}
		text, err := os.ReadFile(r.abs(p)) // #nosec G304 -- a contract document of the worktree
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file\n--- /dev/null\n+++ b/%s\n", p, p, p)
		for _, line := range strings.SplitAfter(strings.TrimSuffix(string(text), "\n"), "\n") {
			b.WriteString("+" + strings.TrimSuffix(line, "\n") + "\n")
		}
	}
	return b.String(), nil
}

// writeApproval writes an approval record at path, after checking it against
// schemas/approval.json's shape.
func writeApproval(path string, a Approval) error {
	if a.Choice == nil {
		a.Choice = json.RawMessage("null")
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return stateio.WriteFileDurable(path, append(data, '\n'))
}

// ApproveResult is what Approve recorded.
type ApproveResult struct {
	Approval Approval `json:"approval"`
	// Path is the run's approval, and Record the project's, kept across runs.
	Path   string `json:"path"`
	Record string `json:"record"`
	// Already is true when the run had passed the gate on this approval, so
	// nothing changed (a second approve is a no-op).
	Already bool `json:"already"`
	// Seen is the run at the state the approval left, which runs.ResumeAt
	// continues; it is the run as read when Already.
	Seen runs.Info `json:"-"`
}

// Approve approves the contracts gate the run in runDir waits at, at the
// manifest sha256 sum the operator saw (`prodcaptain approve`; ports OldFactory
// approve.go:87-266). It checks that the run waits at that gate, that sum is
// the gate's and the manifest's current sha256, that every document the
// manifest lists, and its brief, still has the sha256 it gives, and that HEAD
// is the gate's. It then writes the project's record,
// ~/.prodcaptain/approvals/<project>/<sum>.contracts.json, with a copy of the
// manifest beside it, and the run's, <run>/approvals/contracts.json. It never
// records a rejection: there is none (SA, No Reject button). The records are
// written under the run lock, only while the run still waits at the gate as
// it was read (runs.Record). Starting the driver is the caller's, from Seen.
func (c Checker) Approve(ctx context.Context, runDir, sum string) (ApproveResult, error) {
	if !sha256Re.MatchString(sum) {
		return ApproveResult{}, fmt.Errorf("--sha256 must be the 64-hex sha256 of the manifest the gate shows, not %q", sum)
	}
	info, err := runs.Status(runDir)
	if err != nil {
		return ApproveResult{}, err
	}
	r, err := c.open(steps.Input{RunDir: runDir, ProjectRoot: info.Worktree})
	if err != nil {
		return ApproveResult{}, err
	}
	own := filepath.Join(runDir, RunApproval)
	park, waiting := gateParkOf(info)
	if !waiting {
		if a, err := readApproval(r.schemas, own); err == nil && a.Gate == Gate && a.Decision == "approve" && a.SHA256 == sum {
			return ApproveResult{Approval: a, Path: own, Record: filepath.Join(ApprovalsDir(r.home, r.profile.ID), sum+"."+Gate+".json"), Already: true, Seen: info}, nil
		}
		return ApproveResult{}, fmt.Errorf("%w: run %s is %s", ErrNotWaiting, info.ID, info.Status)
	}
	if sum != park.ManifestSHA256 {
		return ApproveResult{}, fmt.Errorf("%w: the gate shows %s at sha256 %s, not %s", ErrStale, park.Manifest, park.ManifestSHA256, sum)
	}
	manifest, ok := localPath(park.Manifest)
	if !ok {
		return ApproveResult{}, fmt.Errorf("the gate names the manifest %q, which is not inside the worktree", park.Manifest)
	}
	data, err := os.ReadFile(r.abs(manifest)) // #nosec G304 -- a worktree file
	if err != nil {
		return ApproveResult{}, fmt.Errorf("%w: cannot read the manifest %s: %v", ErrStale, manifest, err)
	}
	if got := SHA256(data); got != sum {
		return ApproveResult{}, fmt.Errorf("%w: %s changed after the gate opened (sha256 %s now)", ErrStale, manifest, got)
	}
	m, err := decodeManifest(r.schemas, data)
	if err != nil {
		return ApproveResult{}, fmt.Errorf("%s does not satisfy schemas/contract-manifest.json: %w", manifest, err)
	}
	// A pull request's contract changes are checked against the merge as it
	// would be now, and its head in place of the worktree's (J3b.7).
	g, err := r.livePR(ctx)
	if errors.Is(err, errConflicts) {
		return ApproveResult{}, fmt.Errorf("%w: the pull request no longer merges cleanly", ErrStale)
	}
	if err != nil {
		return ApproveResult{}, err
	}
	docSum := func(path string) (string, error) { return fileSHA256(r.abs(path)) }
	var head string
	if g != nil {
		docSum = func(path string) (string, error) { return g.sum(path), nil }
		now, err := r.prNow(ctx, g, m)
		if err != nil {
			return ApproveResult{}, err
		}
		if SHA256(now) != sum {
			return ApproveResult{}, fmt.Errorf("%w: the pull request's contract changes, as the merge would leave them, changed after the gate opened", ErrStale)
		}
		head = g.rev.Head
	} else if head, err = r.head(ctx); err != nil {
		return ApproveResult{}, err
	}
	for _, d := range append(slices.Clone(m.Docs), ManifestDoc{Path: m.Brief.Path, SHA256: m.Brief.SHA256}) {
		got, err := docSum(d.Path)
		if err != nil {
			return ApproveResult{}, err
		}
		if got != d.SHA256 {
			return ApproveResult{}, fmt.Errorf("%w: %s changed after the gate opened", ErrStale, d.Path)
		}
	}
	if head != park.GitSHA {
		what := "HEAD"
		if g != nil {
			what = "the pull request's head"
		}
		return ApproveResult{}, fmt.Errorf("%w: %s moved after the gate opened (shown %s, now %s)", ErrStale, what, park.GitSHA, head)
	}
	blob, err := r.git.Run(ctx, "hash-object", "--", manifest)
	if err != nil {
		return ApproveResult{}, err
	}
	id := info.ID
	a := Approval{Gate: Gate, Artifact: manifest, SHA256: sum, GitBlob: strings.TrimSpace(blob), GitSHA: head,
		Decision: "approve", DecidedAt: time.Now().UTC().Format(time.RFC3339), RunID: &id, Global: true}
	dir := ApprovalsDir(r.home, r.profile.ID)
	record := filepath.Join(dir, sum+"."+Gate+".json")
	info, err = runs.Record(info, func() error {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		// The copy first: ReadApproved counts a record only with the text it
		// approved.
		if err := stateio.WriteFileDurable(filepath.Join(dir, sum+"."+Gate+".artifact"), data); err != nil {
			return err
		}
		if err := writeApproval(record, a); err != nil {
			return err
		}
		if err := writeApproval(own, a); err != nil {
			return err
		}
		_, err := readApproval(r.schemas, own)
		return err
	})
	if err != nil {
		return ApproveResult{}, err
	}
	return ApproveResult{Approval: a, Path: own, Record: record, Seen: info}, nil
}

// Reopen is the full path of the contracts gate the run in dir must go back to
// before it continues (J8.9): the gate passed in this run, the run is past
// it, and the manifest the run approved, a document it lists or its brief
// changed since. It is "" otherwise, and once the run recorded its approved
// documents as settled (SettledFile). HEAD alone reopens nothing: the steps
// after the gate commit. A gone document reopens the gate, which then fails
// the run on it.
func Reopen(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, GateStep)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if _, pr, err := ReadPRReview(dir); err != nil || pr {
		// A pull request's documents are not the worktree's: contract.merge
		// merges only at the head the approval names.
		return "", err
	}
	if err != nil {
		return "", err
	}
	if done, err := settled(dir); err != nil || done {
		// Merged to the base branch, as a milestone run's round is (J3b.8):
		// a later change to them is another approval's, never this gate's.
		return "", err
	}
	step := strings.TrimSpace(string(data))
	if step == "" {
		return "", fmt.Errorf("%s names no step", filepath.Join(dir, GateStep))
	}
	stateFile := filepath.Join(dir, runs.StateFile)
	state, err := stateio.ReadState(stateFile)
	if err != nil || state.Completed {
		return "", err
	}
	// A run at the gate runs it again anyway: the same step, by its full
	// path, as a step ID is unique only in its scope.
	if pos, err := runner.IncompleteStep(stateFile, &state); err != nil {
		return "", err
	} else if pos.Path == step && pos.Step != nil && pos.Step.Builtin == GateName && !pos.Completed {
		return "", nil
	}
	schemas, err := handoff.Content(dir)
	if err != nil {
		return "", err
	}
	a, err := readApproval(schemas, filepath.Join(dir, RunApproval))
	if err != nil {
		return "", fmt.Errorf("the contracts gate %s passed, but the run's approval can't be read: %w", step, err)
	}
	rec, err := runs.ReadRun(dir)
	if err != nil {
		return "", err
	}
	abs := func(p string) string { return filepath.Join(rec.Worktree, filepath.FromSlash(p)) }
	if sum, err := fileSHA256(abs(a.Artifact)); err != nil || sum != a.SHA256 {
		return step, err
	}
	text, err := os.ReadFile(abs(a.Artifact)) // #nosec G304 -- a worktree file
	if err != nil {
		return "", err
	}
	m, err := decodeManifest(schemas, text)
	if err != nil {
		return "", err
	}
	for _, d := range append(slices.Clone(m.Docs), ManifestDoc{Path: m.Brief.Path, SHA256: m.Brief.SHA256}) {
		if sum, err := fileSHA256(abs(d.Path)); err != nil || sum != d.SHA256 {
			return step, err
		}
	}
	return "", nil
}

// gateParkOf is the contracts gate's park of a run parked at it.
func gateParkOf(info runs.Info) (GatePark, bool) {
	if info.Status != string(model.ParkApproval) || info.Park == nil || info.Park.Kind != model.ParkApproval {
		return GatePark{}, false
	}
	data, err := json.Marshal(info.Park.Data)
	if err != nil {
		return GatePark{}, false
	}
	var p GatePark
	if json.Unmarshal(data, &p) != nil || p.Gate != Gate || p.Manifest == "" || p.ManifestSHA256 == "" {
		return GatePark{}, false
	}
	return p, true
}
