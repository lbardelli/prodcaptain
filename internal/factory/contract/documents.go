package contract

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
)

// The approval states of a contract document (J9.7, J11.1).
const (
	StateApproved    = "approved"     // approved at its current revision
	StateChanged     = "changed"      // an earlier revision is approved, not this one
	StateNotApproved = "not_approved" // no revision of it is approved
	StateUnknown     = "unknown"      // it, or the approvals, can't be read
)

// adrRole is the role of the files under the adr_dir folder.
const adrRole = "adr_dir"

// Doc is one contract document of a project: a document of the profile's
// context.docs, adr_dir aside, or a regular file under the adr_dir folder.
// State is its approval state at SHA256, its current revision ("" when it is
// missing or can't be read, with Problem saying why).
type Doc struct {
	Role    string  `json:"role"`
	Path    string  `json:"path"`
	Section *string `json:"section,omitempty"`
	SHA256  string  `json:"sha256,omitempty"`
	State   string  `json:"state"`
	Problem string  `json:"problem,omitempty"`
	// Missing marks a mapped document that doesn't exist: onboarding drafts
	// it (#182).
	Missing bool `json:"missing,omitempty"`
}

// NeedsApproval tells whether the document exists and isn't approved at its
// current revision: what an approval can change.
func (d Doc) NeedsApproval() bool {
	return d.SHA256 != "" && (d.State == StateChanged || d.State == StateNotApproved)
}

// Documents are the project's contract documents in worktree, in the
// profile's order, each ADR at the adr_dir's place, by path: the documents
// approve-contracts accepts (J11.1). Their states come from approved, which
// may be nil when the approvals can't be read: each existing document is
// then unknown, with that problem.
func Documents(worktree string, pr profile.Project, approved Approved, approvalsProblem string) []Doc {
	var out []Doc
	add := func(d Doc) {
		if !slices.ContainsFunc(out, func(x Doc) bool { return x.Path == d.Path }) {
			out = append(out, d)
		}
	}
	state := func(d Doc) Doc {
		data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(d.Path))) // #nosec G304 -- a contract document of the worktree
		switch {
		case errors.Is(err, fs.ErrNotExist):
			d.State, d.Problem, d.Missing = StateUnknown, d.Path+" does not exist", true
			return d
		case err != nil:
			d.State, d.Problem = StateUnknown, d.Path+" can't be read: "+err.Error()
			return d
		}
		d.SHA256 = SHA256(data)
		switch {
		case approved == nil:
			d.State, d.Problem = StateUnknown, approvalsProblem
		case approved.Record(d.Path, d.SHA256) != "":
			d.State = StateApproved
		case len(approved[d.Path]) > 0:
			d.State = StateChanged
		default:
			d.State = StateNotApproved
		}
		return d
	}
	for _, pd := range pr.Docs {
		if pd.Role == adrRole {
			files, err := adrFiles(worktree, pd.Path)
			if err != nil {
				add(Doc{Role: adrRole, Path: strings.TrimRight(pd.Path, "/") + "/", State: StateUnknown, Problem: "the ADR folder can't be read: " + err.Error()})
			}
			for _, f := range files {
				add(state(Doc{Role: adrRole, Path: f}))
			}
			continue
		}
		p, ok := localPath(pd.Path)
		if !ok {
			add(Doc{Role: pd.Role, Path: pd.Path, State: StateUnknown, Problem: pd.Path + " is not a path inside the worktree"})
			continue
		}
		d := Doc{Role: pd.Role, Path: p}
		if pd.Section != "" {
			section := pd.Section
			d.Section = &section
		}
		add(state(d))
	}
	return out
}

// RoleOf is the role of path among the project's contract documents: its
// context.docs role, or adr_dir for a file under the adr_dir folder. ok is
// false for any other path, which no approval outside a design run covers.
func RoleOf(pr profile.Project, path string) (string, bool) {
	p, ok := localPath(path)
	if !ok {
		return "", false
	}
	for _, d := range pr.Docs {
		if d.Role == adrRole {
			if dir, ok := localPath(d.Path); ok && strings.HasPrefix(p, dir+"/") {
				return adrRole, true
			}
			continue
		}
		if dp, ok := localPath(d.Path); ok && dp == p {
			return d.Role, true
		}
	}
	return "", false
}

// adrFiles are the regular files under the adr_dir folder dir of worktree,
// as worktree paths in slash form, sorted; none when there is no folder.
func adrFiles(worktree, dir string) ([]string, error) {
	rel, ok := localPath(dir)
	if !ok {
		return nil, errors.New(dir + " is not a path inside the worktree")
	}
	root := filepath.Join(worktree, filepath.FromSlash(rel))
	var out []string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == root {
			return fs.SkipAll
		}
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		r, err := filepath.Rel(worktree, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(r))
		return nil
	})
	slices.Sort(out)
	return out, err
}

// ReadDocuments is Documents with the project's approvals read from git and
// dir (ApprovalsDir).
func ReadDocuments(ctx context.Context, git gitx.Repo, schemas fs.FS, dir, worktree string, pr profile.Project) []Doc {
	approved, err := ReadApproved(ctx, git, schemas, dir)
	if err != nil {
		return Documents(worktree, pr, nil, "the contract approvals can't be read: "+err.Error())
	}
	return Documents(worktree, pr, approved, "")
}
