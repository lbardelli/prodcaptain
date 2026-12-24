package contract

import (
	"context"
	"fmt"
	"io/fs"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
)

// Source is where a project's contract documents are read (#182): the
// checkout that holds them, the approvals of the project whose they are, and
// its roles. For a project whose profile names the project that holds its
// contracts (context.contracts_project), that is the linked project's, and
// Linked is true: a run of this project reads them, and approves or changes
// them only through a run of that project.
type Source struct {
	Holder profile.Holder
}

// SourceOf is the source of the contract documents of the project p, whose
// settings are pr, under ProdCaptain's home. A link that can't be followed is an
// error wrapping profile.ErrHolder, with its fix.
func SourceOf(home string, p *profile.Profile, pr profile.Project) (Source, error) {
	h, err := profile.Contracts(home, p, pr)
	if err != nil {
		return Source{}, err
	}
	return Source{Holder: h}, nil
}

// Worktree is the checkout that holds the documents.
func (s Source) Worktree() string { return s.Holder.Worktree() }

// Project is the settings that map the documents' roles.
func (s Source) Project() profile.Project { return s.Holder.Project }

// Linked tells whether the documents are another project's.
func (s Source) Linked() bool { return s.Holder.Linked }

// ID is the id of the project whose documents they are.
func (s Source) ID() string { return s.Holder.ID() }

// Mapped tells whether any contract role is mapped.
func (s Source) Mapped() bool { return s.Holder.Mapped() }

// ApprovalsDir is where the documents' approvals are kept.
func (s Source) ApprovalsDir(home string) string { return ApprovalsDir(home, s.ID()) }

// Git is git in the checkout that holds the documents, with env.
func (s Source) Git(env []string) gitx.Repo {
	return gitx.Repo{Dir: s.Worktree(), Env: env, NoHooks: true}
}

// Documents are the documents with their approval states (ReadDocuments).
func (s Source) Documents(ctx context.Context, home string, env []string, schemas fs.FS) []Doc {
	return ReadDocuments(ctx, s.Git(env), schemas, s.ApprovalsDir(home), s.Worktree(), s.Project())
}

// Where names the project that holds linked documents, for a sentence: "in
// project <id> (<worktree>)".
func (s Source) Where() string {
	return fmt.Sprintf("in project %s (%s)", s.ID(), s.Worktree())
}

// ApproveThere is the next action that approves path, a linked document, in
// the project that holds it: only a run there approves it (#182). For the run
// runID, that run approves the documents it is blocked on, and then continues
// it (J11.3).
func (s Source) ApproveThere(path, runID string) string {
	if runID != "" {
		return "approve " + path + " " + s.Where() + ": open that project, and run `" + ApproveCommand(runID) + "` there, which then continues this run"
	}
	return "approve " + path + " " + s.Where() + ": open that project, and run `prodcaptain run " + ApproveWorkflow + " documents=" + path + "` there"
}

// Elsewhere makes each blocker an approval resolves, of linked documents, one
// whose action is approving it in the project that holds it, for the run
// runID: an approve-contracts run of this project can't approve another
// project's documents. Linked keeps the document, which that approval
// resolves (#182). Blockers of a project's own documents are kept as they
// are.
func (s Source) Elsewhere(blockers []Blocker, runID string) []Blocker {
	if !s.Linked() {
		return blockers
	}
	out := make([]Blocker, 0, len(blockers))
	for _, b := range blockers {
		if b.Approve != "" {
			b = Blocker{Reason: b.Reason + " " + s.Where(), Next: s.ApproveThere(b.Approve, runID), Linked: b.Approve}
		}
		out = append(out, b)
	}
	return out
}
