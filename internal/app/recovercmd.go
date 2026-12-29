package app

import (
	"context"
	"errors"
	"strings"

	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/runs"
)

// recoverRun runs `prodcaptain recover <run>` (J5.10, #319): it saves the
// changes that block the run in the folder of the run that left them, cleans
// its checkout, frees its branch of a stale registration the operator
// confirmed removing (removeStale), and resumes it. A milestone run's
// changes are its child's, as its record says. What was saved is said, with
// how to restore it, after a refusal too.
func (a *app) recoverRun(home, dir string, removeStale bool, launch runs.LaunchOptions) (any, error) {
	o := runs.RecoverOptions{RemoveStale: removeStale, Launch: launch}
	if info, err := runs.Status(dir); err == nil && info.Workflow == milestone.Workflow {
		if child := milestone.LeftBy(dir); child != "" {
			if childDir, err := runs.Find(home, child); err == nil {
				o.Owner = childDir
			}
		}
	}
	rec, err := runs.Recover(context.Background(), dir, o)
	var refused *runs.RecoverRefusal
	if errors.As(err, &refused) {
		if refused.Recovery != nil {
			a.saved(*refused.Recovery)
		}
		return nil, &Error{Kind: KindControlError, Message: refused.Reason, Next: refused.Next}
	}
	if err != nil {
		return nil, runError(err, a.runID)
	}
	a.saved(rec)
	a.report(rec.Info)
	return rec, nil
}

// saved says what the recovery rec saved, where, and how to restore it.
func (a *app) saved(rec runs.Recovery) {
	if rec.TookClaim != "" {
		a.text("took the worktree claim of run %s, which is no longer live", rec.TookClaim)
	}
	if rec.Removed != "" {
		a.text("removed the stale registration of %s, and no other", rec.Removed)
	}
	for _, s := range rec.Saved {
		how := "saved"
		if s.Earlier {
			how = "found saved by an earlier recovery"
		}
		a.text("%s in run %s's folder, %s:", how, s.Run, s.Dir)
		for _, kind := range []struct {
			name  string
			paths []string
		}{{"staged", s.Staged}, {"unstaged", s.Unstaged}, {"untracked", s.Untracked}} {
			if len(kind.paths) > 0 {
				a.text("  %s: %s", kind.name, strings.Join(kind.paths, ", "))
			}
		}
		if len(s.Restore) > 0 {
			a.text("  to restore them on a clean checkout at the same commit: %s", strings.Join(s.Restore, " && "))
		}
	}
	if len(rec.Saved) == 0 && rec.Checkout != "" {
		a.text("the checkout %s had no change to save", rec.Checkout)
	}
}
