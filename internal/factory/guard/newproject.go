package guard

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"prodcaptain/internal/profile"
)

// NewProjectProblem is one New project prerequisite the checkout fails, and
// its fix (J8.1).
type NewProjectProblem struct {
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

// OnboardFix is the fix of a checkout New project is not for: no fix in this
// checkout makes New project pass, so a run of it can't continue.
const OnboardFix = "pick Onboard existing project instead: it assesses a project that has a profile, software, history or a backlog"

// NewProject checks the prerequisites of New project (J8.1) for the git
// checkout that holds dir, with ProdCaptain's home: a git checkout with at least
// one commit, which no profile names. Missing contract documents never decide
// it: a checkout a profile names goes to Onboard existing project, whatever
// documents it lacks. The one profile it allows is an inception already
// under way in this checkout, so a re-run can continue it: one at lifecycle
// inception whose greenfield selection record (SelectionRecord) passes the
// greenfield guard. It returns the checkout's root, "" when there is none.
//
// The operator's confirmation that no product is built and there is no
// delivery history is the workflow's to ask: nothing here can see it.
func NewProject(ctx context.Context, home, dir string) (string, []NewProjectProblem) {
	top, err := profile.Toplevel(dir)
	if err != nil {
		return "", []NewProjectProblem{{Message: dir + " is not in a git checkout", Fix: "open the new project's git checkout, or make one there with `git init`"}}
	}
	if _, err := gitIn(ctx, top, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return top, []NewProjectProblem{{Message: "the checkout " + top + " has no commit", Fix: "commit once there, as with `git commit --allow-empty -m init`"}}
	}
	p, err := profile.ForWorktree(home, top)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return top, nil
	case err != nil:
		return top, []NewProjectProblem{{Message: err.Error(), Fix: "correct or remove the profile the error names"}}
	}
	if pr, err := p.Project(); err == nil && pr.Lifecycle == profile.LifecycleInception && Greenfield(ctx, top, p.Path) == nil {
		return top, nil // an inception of this checkout, under way
	}
	return top, []NewProjectProblem{{Message: fmt.Sprintf("the profile %s names the checkout %s: New project is for a checkout no profile names", p.ID, top), Fix: OnboardFix}}
}
