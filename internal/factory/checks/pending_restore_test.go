package checks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/steps"
)

// pendingRepo is a project checkout with a real remote, a run whose base is
// main, and a second clone to move the base with.
type pendingRepo struct {
	in    steps.Input
	home  string
	other string
}

func newPendingRepo(t *testing.T) pendingRepo {
	t.Helper()
	worktree, remote := gittest.Clone(t)
	other := filepath.Join(t.TempDir(), "other")
	gittest.Git(t, "", "clone", "-q", remote, other)
	runDir := filepath.Join(t.TempDir(), "run-1")
	writeFile(t, filepath.Join(runDir, "delivery.json"), `{"base": "main"}`)
	return pendingRepo{
		in:    steps.Input{StepID: "checks", RunDir: runDir, ProjectRoot: worktree, WorkingDir: worktree},
		home:  filepath.Join(t.TempDir(), ".prodcaptain"),
		other: other,
	}
}

// moveBase commits file with text on main of the second clone and pushes it.
func (p pendingRepo) moveBase(t *testing.T, file, text string) {
	t.Helper()
	writeFile(t, filepath.Join(p.other, file), text)
	gittest.Git(t, p.other, "add", file)
	gittest.Git(t, p.other, "commit", "-q", "-m", "base moves")
	gittest.Git(t, p.other, "push", "-q", "origin", "main")
}

func (p pendingRepo) save(t *testing.T) {
	t.Helper()
	saved, err := savePatch(context.Background(), p.in, filepath.Join(p.in.RunDir, pendingDir), "ios-smoke", "no device")
	if err != nil || !saved {
		t.Fatalf("savePatch: %v, %v; want the patch saved", saved, err)
	}
}

func (p pendingRepo) restore(t *testing.T) steps.Result {
	t.Helper()
	res, done, err := Runner{}.restorePending(context.Background(), p.in, p.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Outcome.Status == steps.StatusBlocked; got != done {
		t.Fatalf("restore: done %v with outcome %+v; want done exactly when blocked", done, res.Outcome)
	}
	return res
}

func (p pendingRepo) wantClean(t *testing.T) {
	t.Helper()
	if out := gittest.Git(t, p.in.ProjectRoot, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Errorf("the worktree holds %q; want it clean", out)
	}
}

func (p pendingRepo) wantPatchKept(t *testing.T) {
	t.Helper()
	for _, name := range []string{pendingPatch, pendingRecord} {
		if _, err := os.Stat(filepath.Join(p.in.RunDir, pendingDir, name)); err != nil {
			t.Errorf("%s is not kept: %v", name, err)
		}
	}
}

// The base moved before resume: the patch is restored on the new base tree.
func TestRestorePendingMovesToTheBaseAsItIsNow(t *testing.T) {
	t.Parallel()
	p := newPendingRepo(t)
	writeFile(t, filepath.Join(p.in.ProjectRoot, "feature.txt"), "the patch\n")
	p.save(t)
	p.moveBase(t, "base.txt", "new base\n")
	if res := p.restore(t); res.Outcome.Status == steps.StatusBlocked {
		t.Fatalf("restore blocked: %+v", res.Outcome)
	}
	for file, want := range map[string]string{"base.txt": "new base\n", "feature.txt": "the patch\n"} {
		if got, err := os.ReadFile(filepath.Join(p.in.ProjectRoot, file)); err != nil || string(got) != want {
			t.Errorf("%s after the restore: %q, %v; want %q", file, got, err, want)
		}
	}
}

// A patch that conflicts with the moved base blocks the run, keeps the patch
// and leaves the worktree clean.
func TestRestorePendingBlocksOnAConflictingBase(t *testing.T) {
	t.Parallel()
	p := newPendingRepo(t)
	writeFile(t, filepath.Join(p.in.ProjectRoot, "README.md"), "patched\n")
	p.save(t)
	p.moveBase(t, "README.md", "rewritten on the base\n")
	res := p.restore(t)
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "conflicts with the base branch") {
		t.Fatalf("restore: %+v; want blocked on the conflict", res.Outcome)
	}
	p.wantClean(t)
	p.wantPatchKept(t)
}

// A worktree with changes of its own at resume blocks the run and keeps the
// patch; the changes stay as they are.
func TestRestorePendingBlocksOnADirtyWorktree(t *testing.T) {
	t.Parallel()
	p := newPendingRepo(t)
	writeFile(t, filepath.Join(p.in.ProjectRoot, "feature.txt"), "the patch\n")
	p.save(t)
	writeFile(t, filepath.Join(p.in.ProjectRoot, "mine.txt"), "mine\n")
	res := p.restore(t)
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "changes of its own") {
		t.Fatalf("restore: %+v; want blocked on the dirty worktree", res.Outcome)
	}
	p.wantPatchKept(t)
	if got, err := os.ReadFile(filepath.Join(p.in.ProjectRoot, "mine.txt")); err != nil || string(got) != "mine\n" {
		t.Errorf("the worktree's own change: %q, %v; want it untouched", got, err)
	}
	if _, err := os.Stat(filepath.Join(p.in.ProjectRoot, "feature.txt")); err == nil {
		t.Error("the patch was applied over a dirty worktree")
	}
}

// A branch with commits of its own is never reset to the new base: the run
// is blocked and the commits stay.
func TestRestorePendingKeepsTheCommitsOfTheBranch(t *testing.T) {
	t.Parallel()
	p := newPendingRepo(t)
	gittest.Git(t, p.in.ProjectRoot, "switch", "-q", "-c", "feat")
	writeFile(t, filepath.Join(p.in.ProjectRoot, "own.txt"), "own\n")
	gittest.Git(t, p.in.ProjectRoot, "add", "own.txt")
	gittest.Git(t, p.in.ProjectRoot, "commit", "-q", "-m", "own commit")
	writeFile(t, filepath.Join(p.in.ProjectRoot, "feature.txt"), "the patch\n")
	p.save(t)
	before := strings.TrimSpace(gittest.Git(t, p.in.ProjectRoot, "rev-parse", "HEAD"))
	p.moveBase(t, "base.txt", "new base\n")
	res := p.restore(t)
	if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "commits of its own") {
		t.Fatalf("restore: %+v; want blocked on the branch's own commits", res.Outcome)
	}
	if after := strings.TrimSpace(gittest.Git(t, p.in.ProjectRoot, "rev-parse", "HEAD")); after != before {
		t.Errorf("the branch moved from %s to %s; want its commits kept", before, after)
	}
	p.wantClean(t)
	p.wantPatchKept(t)
}

// A park with no patch has nothing to clean, so the run keeps its claim.
func TestParkPendingWithoutAPatchKeepsTheClaim(t *testing.T) {
	t.Parallel()
	p := newPendingRepo(t)
	gitDir, err := claim.GitDir(p.in.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, p.in.RunID()); err != nil {
		t.Fatal(err)
	}
	ref := &lima.Refusal{Reason: "no device", Next: "plug one in"}
	res, err := Runner{}.parkPending(context.Background(), p.in, p.home, "demo", "ios-smoke", ref)
	if err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("park: %+v, %v; want blocked", res.Outcome, err)
	}
	if owner, err := claim.Holder(gitDir); err != nil || owner.RunID != p.in.RunID() {
		t.Errorf("the claim holder %+v, %v; want run %s to keep it", owner, err, p.in.RunID())
	}
	if _, err := os.Stat(filepath.Join(p.in.RunDir, pendingDir, pendingPatch)); err == nil {
		t.Error("a patch was saved for a clean worktree")
	}
}
