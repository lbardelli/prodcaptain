package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/factory/contract"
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
// Note then says why a changed one opens without its diff. The journeys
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
	Note          string   `json:"note,omitempty"`
	OpenQuestions []string `json:"open_questions,omitempty"`
	NotCovered    []string `json:"not_covered,omitempty"`
}

// pending adds the open questions and what no journey covers to a journeys
// document the gate lists, read from its file as it stands: what the
// operator approves.
func (d *gateDoc) pending() {
	if d.Role != "user_journey" {
		return
	}
	data, err := os.ReadFile(d.File) // #nosec G304 -- a document the run's gate lists
	if err != nil {
		return
	}
	doc := journeys.ReadDocument(data, nil)
	d.OpenQuestions, d.NotCovered = doc.OpenQuestions, doc.NotCovered
}

// noBase is the note of a changed document whose base text can't be read.
const noBase = "Its version before this run can't be read, so this opens the current text, not a diff."

// maxBase is the most of a document's base text the gate view carries.
const maxBase = 1 << 20

// gateViewOf is the gate view of a run parked at the contracts gate; nil for
// any other run. The base commit comes from the manifest the gate names; a
// manifest or a base that can't be read leaves the documents without their
// base text, and a changed one then opens as a file, with the reason.
func gateViewOf(info runs.Info, allowed []action) *gateView {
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
	ctx := context.Background()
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
	object := base + ":" + p
	size, err := git.Run(ctx, "cat-file", "-s", object)
	if err != nil || len(strings.TrimSpace(size)) > 7 { // over 9,999,999 bytes
		return "", nil, false
	}
	blob, err := git.Run(ctx, "cat-file", "blob", object)
	if err != nil || len(blob) > maxBase {
		return "", nil, false
	}
	return docChanged, &blob, true
}
