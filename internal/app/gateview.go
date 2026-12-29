package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/runs"
)

// gateView is the contracts gate a run waits at, as the Run screen's This
// step shows it (J8.9): the version the operator approves, and each document
// with its kind (contract or reference) and its change (changed, new or
// unchanged). The diff editor opens each changed one against its base: Base
// is its text at the manifest's base commit, which a new document lacks.
type gateView struct {
	Title          string    `json:"title"`
	Line           string    `json:"line"`
	Manifest       string    `json:"manifest"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	GitSHA         string    `json:"git_sha"`
	BaseGitSHA     string    `json:"base_git_sha,omitempty"`
	Documents      []gateDoc `json:"documents"`
	// PR is the pull request whose contract changes the gate approves, as
	// the merge would leave them on the base branch (J3b.7): its head, the
	// commits added since the head its readiness approved, and the
	// documents it deletes.
	PR *contract.GatePR `json:"pr,omitempty"`
	// Explanation says, above the diffs, what the changes mean for the
	// operator, as a milestone round wrote it (J3b.8, #321): for each change,
	// its issue with its title and link, the journey and step, and Today and
	// After delivery. ExplanationLine introduces it. A gate with none, as a
	// run's that saved none, or Approve and merge on a pull request whose
	// round's explanation can't be found, shows its documents as before.
	Explanation     []contract.Explained `json:"explanation,omitempty"`
	ExplanationLine string               `json:"explanation_line,omitempty"`
	// Approve is the action that approves exactly this version; absent when
	// the run doesn't allow approving.
	Approve *action `json:"approve,omitempty"`
	Footer  string  `json:"footer"`
}

// The kinds and changes of a gate's documents.
const (
	docContract  = "contract"
	docReference = "reference"
	docChanged   = "changed"
	docNew       = "new"
	docUnchanged = "unchanged"
)

// gateDoc is one document the gate lists. File is its path on disk, which
// Open diff shows on the right; Open is "diff" only when Base holds its real
// text at the manifest's base commit (empty for a new one), else "file", and
// Note then says why a changed one opens without its diff. In a pull
// request's gate, Text is its text as the merge would leave it, which is
// shown in place of File, which is then empty; Open is "none" when that
// text can't be read, and Note says why. The journeys
// document also has its open questions and what no journey covers, as the
// document says them, beside it (#192).
type gateDoc struct {
	Path          string   `json:"path"`
	Name          string   `json:"name"`
	Role          string   `json:"role"`
	Kind          string   `json:"kind"`
	Change        string   `json:"change"`
	File          string   `json:"file"`
	Open          string   `json:"open"`
	Base          *string  `json:"base,omitempty"`
	Text          *string  `json:"text,omitempty"`
	Note          string   `json:"note,omitempty"`
	OpenQuestions []string `json:"open_questions,omitempty"`
	NotCovered    []string `json:"not_covered,omitempty"`
}

// pending adds the open questions and what no journey covers to a journeys
// document the gate lists, read from what the operator approves: its text
// as the merge would leave it in a pull request's gate, else its file as it
// stands.
func (d *gateDoc) pending() {
	if d.Role != "user_journey" {
		return
	}
	var data []byte
	switch {
	case d.Text != nil:
		data = []byte(*d.Text)
	case d.File != "":
		read, err := os.ReadFile(d.File) // #nosec G304 -- a document the run's gate lists
		if err != nil {
			return
		}
		data = read
	default:
		return
	}
	doc := journeys.ReadDocument(data, nil)
	d.OpenQuestions, d.NotCovered = doc.OpenQuestions, doc.NotCovered
}

// noBase is the note of a changed document whose base text can't be read.
const noBase = "Its version before this run can't be read, so this opens the current text, not a diff."

// maxBase is the most of a document's base text the gate view carries.
const maxBase = 1 << 20

// The lines that introduce a gate's explanation (#321).
const (
	explainedLine   = "What changes for you, issue by issue. The documents below say it exactly, and you approve them."
	explainedPRLine = "What the milestone's round said issue #%d changes for you. The documents below are what this pull request changes, and you approve them."
)

// gateViewOf is the gate view of a run parked at the contracts gate; nil for
// any other run. The base commit comes from the manifest the gate names; a
// manifest or a base that can't be read leaves the documents without their
// base text, and a changed one then opens as a file, with the reason. The
// explanation is the one the run kept for the manifest at the sha256 the gate
// approves; for Approve and merge, the one the round of the milestone run
// that delivered the pull request wrote for its issue, among all.
func gateViewOf(info runs.Info, allowed []action, all []runs.Info) *gateView {
	docs := gateParkDocs(info.Park)
	if docs == nil {
		return nil
	}
	data, _ := info.Park.Data.(map[string]any)
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	g := &gateView{
		Title:    "Approve the contracts",
		Line:     "Read what changed. You approve exactly this version.",
		Manifest: str(data, "manifest"), ManifestSHA256: str(data, "manifest_sha256"), GitSHA: str(data, "git_sha"),
		Documents: []gateDoc{},
		Footer:    "Not ready? Stop keeps this gate open for later. Abandon closes the run for good.",
	}
	for i := range allowed {
		if allowed[i].ID == runs.ActionApprove {
			g.Approve = &allowed[i]
		}
	}
	worktree := info.Worktree
	git := gitx.Repo{Dir: worktree, Env: append(os.Environ(), "LC_ALL=C"), NoHooks: true}
	if g.Manifest != "" && worktree != "" {
		if raw, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(g.Manifest))); err == nil { // #nosec G304 -- the run's own manifest
			var m struct {
				Base string `json:"base_git_sha"`
			}
			if json.Unmarshal(raw, &m) == nil {
				g.BaseGitSHA = m.Base
			}
		}
	}
	if g.Explanation = contract.ReadExplanation(info.Dir, g.ManifestSHA256); len(g.Explanation) > 0 {
		g.ExplanationLine = explainedLine
	}
	ctx := context.Background()
	if rev, ok, err := contract.ReadPRReview(info.Dir); ok || err != nil {
		// Approve and merge (J3b.7): each document as the merge would leave
		// it on the base branch, against the base branch, never the
		// worktree's file, which is the milestone run's.
		g.Line = "Read what the pull request changes in the contracts, as the merge would leave them. You approve exactly this version."
		g.BaseGitSHA = rev.BaseSHA
		g.PR = gatePROf(data)
		g.Explanation, g.ExplanationLine = milestone.ExplainedFor(all, info.Project, rev.PR), ""
		if len(g.Explanation) > 0 {
			g.ExplanationLine = fmt.Sprintf(explainedPRLine, g.Explanation[0].Issue)
		}
		for _, d := range docs {
			doc := prDoc(ctx, git, rev, d)
			doc.pending()
			g.Documents = append(g.Documents, doc)
		}
		return g
	}
	if str(data, "since") == contract.SinceApproved {
		// approve-contracts (J9.7, J11.2): each changed document against its last
		// approved revision, from its blob in git, not the manifest's base.
		g.Line = "Read what changed since you last approved it. You approve exactly this version."
		g.BaseGitSHA = ""
		for _, d := range docs {
			doc := sinceApprovedDoc(ctx, git, worktree, d)
			doc.pending()
			g.Documents = append(g.Documents, doc)
		}
		return g
	}
	// A base commit this checkout doesn't have tells nothing of any document.
	if g.BaseGitSHA != "" {
		if _, err := git.Run(ctx, "cat-file", "-e", g.BaseGitSHA+"^{commit}"); err != nil {
			g.BaseGitSHA = ""
		}
	}
	for _, d := range docs {
		p := str(d, "path")
		changed, _ := d["changed"].(bool)
		doc := gateDoc{Path: p, Name: docName(p), Role: str(d, "role"), Kind: docReference, Change: docUnchanged, File: filepath.Join(worktree, filepath.FromSlash(p)), Open: "file"}
		if changed {
			doc.Kind, doc.Change, doc.Note = docContract, docChanged, noBase
			if g.BaseGitSHA != "" {
				if change, base, ok := baseOf(ctx, git, g.BaseGitSHA, p); ok {
					doc.Change, doc.Base, doc.Open, doc.Note = change, base, "diff", ""
				}
			}
		}
		doc.pending()
		g.Documents = append(g.Documents, doc)
	}
	return g
}

// gatePROf is the pull request a gate's park records; nil when it records
// none or it can't be read.
func gatePROf(data map[string]any) *contract.GatePR {
	raw, err := json.Marshal(data["pr"])
	if err != nil {
		return nil
	}
	var pr *contract.GatePR
	if json.Unmarshal(raw, &pr) != nil {
		return nil
	}
	return pr
}

// The notes of a pull request's gate document.
const (
	noMerge  = "Its text as the merge would leave it can't be read, or is too long to show: read it in the version you approve, below."
	noPRBase = "Its text on the base branch can't be read, so this opens it as the merge would leave it, not a diff."
)

// prDoc is a document of a pull request's gate: its text in the merge's
// tree, against its text at the base branch's commit when it changed.
func prDoc(ctx context.Context, git gitx.Repo, rev contract.PRReview, d map[string]any) gateDoc {
	str := func(k string) string { s, _ := d[k].(string); return s }
	p := str("path")
	doc := gateDoc{Path: p, Name: docName(p), Role: str("role"), Kind: docReference, Change: docUnchanged, Open: "none", Note: noMerge}
	changed, _ := d["changed"].(bool)
	if changed {
		doc.Kind, doc.Change = docContract, docChanged
	}
	if rev.Tree == "" {
		return doc
	}
	text, ok := blobOf(ctx, git, rev.Tree+":"+p)
	if !ok {
		return doc
	}
	doc.Text, doc.Open, doc.Note = text, "file", ""
	if !changed {
		return doc
	}
	doc.Note = noPRBase
	if rev.BaseSHA != "" {
		if change, base, ok := baseOf(ctx, git, rev.BaseSHA, p); ok {
			doc.Change, doc.Base, doc.Open, doc.Note = change, base, "diff", ""
		}
	}
	return doc
}

// noApproved is the note of a changed document no approved revision of
// which is in git.
const noApproved = "No approved version of it is in git, so this opens the whole document."

// noApprovedText is the note of a changed document whose approved revision
// the park names, but whose text can't be read now or is too long to carry.
const noApprovedText = "Its approved version can't be read, or is too long to show, so this opens the whole document."

// sinceApprovedDoc is a document of a gate that shows each changed one since
// its last approved revision: against that revision's blob, when the park
// names one git has, else opened whole, with the reason.
func sinceApprovedDoc(ctx context.Context, git gitx.Repo, worktree string, d map[string]any) gateDoc {
	str := func(k string) string { s, _ := d[k].(string); return s }
	p := str("path")
	doc := gateDoc{Path: p, Name: docName(p), Role: str("role"), Kind: docReference, Change: docUnchanged, File: filepath.Join(worktree, filepath.FromSlash(p)), Open: "file"}
	if changed, _ := d["changed"].(bool); !changed {
		return doc
	}
	doc.Kind, doc.Change, doc.Note = docContract, docChanged, noApproved
	if blob := str("base_blob"); blob != "" {
		doc.Note = noApprovedText
		if text, err := git.Run(ctx, "cat-file", "blob", blob); err == nil && len(text) <= maxBase {
			doc.Base, doc.Open, doc.Note = &text, "diff", ""
		}
	}
	return doc
}

// baseOf is a changed document's change and its text at the commit base:
// new, with an empty base, only when git lists no such path in base; changed,
// with its text, otherwise. ok is false when git can't tell, or the text is
// too long to carry or can't be read.
func baseOf(ctx context.Context, git gitx.Repo, base, p string) (change string, text *string, ok bool) {
	listed, err := git.Run(ctx, "ls-tree", "--full-tree", base, "--", p)
	if err != nil {
		return "", nil, false
	}
	if strings.TrimSpace(listed) == "" {
		empty := ""
		return docNew, &empty, true
	}
	blob, ok := blobOf(ctx, git, base+":"+p)
	if !ok {
		return "", nil, false
	}
	return docChanged, blob, true
}

// blobOf is the text of a git object such as <commit>:<path>; ok is false
// when it can't be read or is too long to carry.
func blobOf(ctx context.Context, git gitx.Repo, object string) (*string, bool) {
	size, err := git.Run(ctx, "cat-file", "-s", object)
	if err != nil || len(strings.TrimSpace(size)) > 7 { // over 9,999,999 bytes
		return nil, false
	}
	blob, err := git.Run(ctx, "cat-file", "blob", object)
	if err != nil || len(blob) > maxBase {
		return nil, false
	}
	return &blob, true
}
