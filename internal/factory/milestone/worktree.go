package milestone

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// PatchFile is the patch of the changes a child set aside left uncommitted,
// in the child's run folder.
const PatchFile = "uncommitted.patch"

// leave leaves the worktree after the issue it: clean, and at origin/<base>,
// detached, so the next child checks its contracts at the base branch's
// revisions (ADR-021). The changes left uncommitted, untracked files
// included and ignored ones left alone, are first saved as PatchFile in the
// child's run folder dir, and only then cleaned; with no folder, a dirty
// worktree is not cleaned. It records it.Left and it.Patch. A worktree whose
// changes can't be saved, or that can't be cleaned, fails the step: going on
// would lose them, or start the next issue on them.
func (m *milestoneRun) leave(ctx context.Context, it *Item, dir string) (steps.Result, error) {
	fail := func(what string, err error) (steps.Result, error) {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("after #%d, %s: %v", it.Issue, what, err),
			"make the worktree "+m.in.ProjectRoot+" clean by hand, keeping what you need of its changes, then `"+m.resume()+"`, which goes on with the next issue"),
			Output: it}, nil
	}
	// A worktree that can't be cleaned is recovered (J3b.2, J5.10): its
	// changes are saved in the child's run folder, and the run resumes.
	recoverable := func(what string, err error) (steps.Result, error) {
		owner := "this run's"
		if dir != "" {
			owner = "run " + it.Child + "'s"
		}
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("after #%d, %s: %v", it.Issue, what, err),
			fmt.Sprintf("Recover the worktree (`%s`), which saves its changes in %s folder, cleans the worktree %s and resumes this run, which goes on with the next issue, the completed ones kept; or make it clean by hand, keeping what you need of its changes, then `%s`",
				runs.RecoverCommand(m.in.RunID()), owner, m.in.ProjectRoot, m.resume())),
			Output: it}, nil
	}
	status, err := m.git.Run(ctx, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return fail("the worktree's changes can't be read", err)
	}
	if strings.TrimSpace(status) != "" {
		if dir == "" {
			return recoverable("its changes can't be saved", fmt.Errorf("the run %q that made them has no run folder", it.Child))
		}
		patch, err := m.savePatch(ctx, dir)
		if err != nil {
			return recoverable("its changes can't be saved", err)
		}
		it.Patch = patch
		if err := m.save(); err != nil {
			return steps.Result{}, err
		}
		for _, args := range [][]string{{"reset", "--hard", "--quiet"}, {"clean", "-fd", "--quiet"}} {
			if _, err := m.git.Run(ctx, args...); err != nil {
				return recoverable("the worktree can't be cleaned", err)
			}
		}
	}
	base := m.settings.GitHub.BaseBranch
	tracking := "refs/remotes/origin/" + base
	if _, err := m.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking); err != nil {
		return fail("origin/"+base+" can't be fetched", err)
	}
	if _, err := m.git.Run(ctx, "checkout", "--quiet", "--detach", tracking); err != nil {
		return fail("the worktree can't be put at origin/"+base, err)
	}
	if status, err := m.git.Run(ctx, "status", "--porcelain", "--untracked-files=all"); err != nil || strings.TrimSpace(status) != "" {
		if err == nil {
			err = fmt.Errorf("it still has changes:\n%s", status)
			return recoverable("the worktree can't be cleaned", err)
		}
		return fail("the worktree can't be cleaned", err)
	}
	it.Left = true
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK()}, nil
}

// LeftBy is the child run whose changes the worktree holds, as the milestone
// run in runDir records it: the last issue whose delivery ended and that the
// run didn't leave the worktree after (leave), so Recover the worktree saves
// them in that child's folder (J5.10). A child still delivering, as one its
// preflight refused, made none of them. "" when there is none.
func LeftBy(runDir string) string {
	led, err := ReadLedger(runDir)
	if err != nil {
		return ""
	}
	child := ""
	for _, it := range led.Items {
		if it.Child != "" && !it.Left && it.State != StateDelivering {
			child = it.Child
		}
	}
	return child
}

// savePatch writes the worktree's changes against HEAD, untracked files
// included and ignored ones left out, as PatchFile in dir, and returns its
// path. It reads them as gitx.WorktreeTree does, in an index of its own with
// no filter, so the worktree's index is left alone.
func (m *milestoneRun) savePatch(ctx context.Context, dir string) (string, error) {
	tree, err := m.git.WorktreeTree(ctx)
	if err != nil {
		return "", err
	}
	diff, err := m.git.Run(ctx, "diff", "--binary", "--no-color", "--no-ext-diff", "--no-textconv", "HEAD", strings.TrimSpace(tree))
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, PatchFile)
	return path, stateio.WriteFileDurable(path, []byte(diff))
}
