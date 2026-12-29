package runs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
)

// Recovering the worktree (J5.10, #319), below the command: the run's own
// recovery steps, without the resume, which the end-to-end test of the
// command covers (internal/factory, runskill_test.go).

// recoverFixture is a run fixture whose worktree is a git checkout with a
// committed file and an ignore rule, and whose worktree changes are staged,
// unstaged and untracked, beside an ignored file.
func recoverFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	f.worktree, _ = gittest.Clone(t)
	writeIn(t, f.worktree, ".gitignore", "*.log\n")
	writeIn(t, f.worktree, "a.txt", "one\n")
	gittest.Git(t, f.worktree, "add", "-A")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "second")
	return f
}

// makeDirty gives the worktree a change of each kind, and an ignored file.
func makeDirty(t *testing.T, worktree string) {
	t.Helper()
	writeIn(t, worktree, "a.txt", "staged\n")
	gittest.Git(t, worktree, "add", "a.txt")
	writeIn(t, worktree, "a.txt", "unstaged\n")
	writeIn(t, worktree, "README.md", "edited\n")
	writeIn(t, worktree, "new/stray.txt", "stray\n")
	writeIn(t, worktree, "build.log", "kept\n")
}

func writeIn(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readIn(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// withStatus makes the run in dir show the lifecycle change records.
func withStatus(t *testing.T, dir string, change func(*model.Lifecycle)) Info {
	t.Helper()
	if err := stateio.UpdateLifecycle(dir, change); err != nil {
		t.Fatal(err)
	}
	info, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// blockedRun is a run of the fixture parked as blocked by its worktree, with
// the park's data the step gave.
func blockedRun(t *testing.T, f fixture, data any) Info {
	t.Helper()
	dir := f.create(t, gateFlow("x"), nil)
	return withStatus(t, dir, func(l *model.Lifecycle) {
		l.Status, l.Park = model.StatusParked, &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "the worktree isn't clean", Data: data}
	})
}

func repo(dir string) gitx.Repo {
	return gitx.Repo{Dir: dir, Env: gittest.Env(os.Environ()), NoHooks: true}
}

func saveNumbers(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, RecoveredDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A recovery stopped after its save, and again half-way through cleaning,
// is run again: it finds what it saved and saves nothing twice. Every staged,
// unstaged and untracked change can be restored from the save, the ignored
// file stays, and a change made later is saved anew.
func TestRecoverInterruptedSavesNothingTwice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := recoverFixture(t)
	makeDirty(t, f.worktree)
	info := blockedRun(t, f, map[string]any{"recover": true})
	block, ok := BlockerOf(info)
	if !ok || !slices.Contains(info.Actions, ActionRecover) {
		t.Fatalf("blocker %+v, %v, actions %v; want the run recoverable", block, ok, info.Actions)
	}

	// Stopped once its save was written, before cleaning.
	s, err := readCheckout(ctx, repo(f.worktree))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := save(ctx, repo(f.worktree), info, info.Dir, s, 0); err != nil {
		t.Fatal(err)
	}
	// And again with the index and the tracked files reset, the untracked
	// file still there.
	gittest.Git(t, f.worktree, "reset", "--hard", "-q")

	rec, err := recoverLocked(ctx, info, block, RecoverOptions{})
	if err != nil {
		t.Fatalf("recovery run again: %v", err)
	}
	if got := saveNumbers(t, info.Dir); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("saves %v; want only the first, found again", got)
	}
	if len(rec.Saved) != 1 || !rec.Saved[0].Earlier || rec.Saved[0].Run != info.ID {
		t.Fatalf("saved %+v; want the earlier save, in run %s's folder", rec.Saved, info.ID)
	}
	saved := rec.Saved[0]
	if !slices.Equal(saved.Staged, []string{"a.txt"}) || !slices.Equal(saved.Unstaged, []string{"README.md", "a.txt"}) || !slices.Equal(saved.Untracked, []string{"new/stray.txt"}) {
		t.Errorf("saved staged %v, unstaged %v, untracked %v; want a.txt; README.md and a.txt; new/stray.txt", saved.Staged, saved.Unstaged, saved.Untracked)
	}
	if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("status after the recovery %q; want clean", status)
	}
	if got := readIn(t, f.worktree, "build.log"); got != "kept\n" {
		t.Errorf("the ignored file holds %q; want it as it was", got)
	}
	if _, err := os.Stat(filepath.Join(f.worktree, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder the untracked file emptied: %v; want it gone", err)
	}

	// Nothing left to save: a third run saves nothing.
	if rec, err := recoverLocked(ctx, info, block, RecoverOptions{}); err != nil || len(rec.Saved) != 0 {
		t.Fatalf("recovery of a clean checkout = %+v, %v; want nothing saved", rec.Saved, err)
	}

	// The save restores every change on the clean checkout.
	for _, c := range saved.Restore {
		cmd := exec.Command("/bin/sh", "-c", c)
		cmd.Env = gittest.Env(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", c, err, out)
		}
	}
	if got := gittest.Git(t, f.worktree, "show", ":a.txt"); got != "staged\n" {
		t.Errorf("restored index a.txt %q; want staged", got)
	}
	for name, want := range map[string]string{"a.txt": "unstaged\n", "README.md": "edited\n", "new/stray.txt": "stray\n", "build.log": "kept\n"} {
		if got := readIn(t, f.worktree, name); got != want {
			t.Errorf("restored %s %q; want %q", name, got, want)
		}
	}
	if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != " M README.md\nMM a.txt\n?? new/stray.txt\n" {
		t.Errorf("restored status %q; want a.txt staged and unstaged, README.md unstaged, new/stray.txt untracked", status)
	}

	// A change the saves don't hold is saved anew, and the earlier save stays.
	writeIn(t, f.worktree, "README.md", "edited again\n")
	rec, err = recoverLocked(ctx, info, block, RecoverOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := saveNumbers(t, info.Dir); !slices.Equal(got, []string{"1", "2"}) || len(rec.Saved) != 1 || rec.Saved[0].Earlier {
		t.Fatalf("saves %v, saved %+v; want a second save of the new change", got, rec.Saved)
	}
}

// The claim of a run that is no longer live, as an interrupted one, is taken
// over: the changes it left are saved in its own folder, and its resume is
// refused, offering a re-run. A run the operator stopped keeps its claim and
// its changes.
func TestRecoverTakesTheClaimOfARunNoLongerLive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := recoverFixture(t)
	writeIn(t, f.worktree, "left.txt", "the interrupted run's\n")
	gitDir, err := claim.GitDir(f.worktree)
	if err != nil {
		t.Fatal(err)
	}

	stoppedDir := f.create(t, gateFlow("y"), nil)
	stopped := withStatus(t, stoppedDir, func(l *model.Lifecycle) { l.Status = model.StatusStopped })
	if err := claim.Take(gitDir, stopped.ID); err != nil {
		t.Fatal(err)
	}
	info := blockedRun(t, f, map[string]any{"recover": true})
	_, err = recoverLocked(ctx, info, Blocker{Recover: true}, RecoverOptions{})
	var refused *RecoverRefusal
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, stopped.ID) || !strings.Contains(refused.Next, "prodcaptain abandon "+stopped.ID) {
		t.Fatalf("recovery under a stopped run's claim = %v; want refused, naming it", err)
	}
	if owner, err := claim.Holder(gitDir); err != nil || owner.RunID != stopped.ID {
		t.Errorf("claim %+v, %v; want the stopped run's still", owner, err)
	}
	if got := readIn(t, f.worktree, "left.txt"); got != "the interrupted run's\n" || saveNumbers(t, stoppedDir) != nil {
		t.Errorf("the stopped run's change %q, saves %v; want it left as it is", got, saveNumbers(t, stoppedDir))
	}
	if _, err := claim.Release(gitDir, stopped.ID); err != nil {
		t.Fatal(err)
	}

	// An interrupted run: its driver died while the state says running.
	leftDir := f.create(t, gateFlow("z"), nil)
	left := withStatus(t, leftDir, func(l *model.Lifecycle) { l.Status = model.StatusRunning })
	if left.Status != Interrupted {
		t.Fatalf("the run shows %s; want interrupted", left.Status)
	}
	if err := claim.Take(gitDir, left.ID); err != nil {
		t.Fatal(err)
	}
	rec, err := recoverLocked(ctx, info, Blocker{Recover: true}, RecoverOptions{})
	if err != nil {
		t.Fatalf("recovery under an interrupted run's claim: %v", err)
	}
	if rec.TookClaim != left.ID || len(rec.Saved) != 1 || rec.Saved[0].Run != left.ID || !slices.Equal(rec.Saved[0].Untracked, []string{"left.txt"}) {
		t.Fatalf("recovery %+v; want the claim of %s taken, and left.txt saved in its folder", rec, left.ID)
	}
	if got := saveNumbers(t, leftDir); !slices.Equal(got, []string{"1"}) || saveNumbers(t, info.Dir) != nil {
		t.Errorf("saves of the interrupted run %v, of the blocked run %v; want its own only", got, saveNumbers(t, info.Dir))
	}
	if owner, err := claim.Holder(gitDir); err != nil || owner.RunID != info.ID {
		t.Errorf("claim %+v, %v; want the recovered run's", owner, err)
	}

	// Its resume would go on without the changes: refused, with a re-run.
	left, err = Status(leftDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeAt(left, Changes{}, LaunchOptions{}); !errors.Is(err, ErrRecovered) || !strings.Contains(err.Error(), "prodcaptain stop "+left.ID) {
		t.Fatalf("resume of the run whose changes were saved away = %v; want ErrRecovered, saying to stop it first", err)
	}
}

// A recovery that took over an interrupted run's claim is stopped and run
// again: stopped after releasing that claim, before taking it; after taking
// it, before its save; and after its save, before the clean. Each time, the
// recovery run again saves the changes once, in that run's folder, never in
// the blocked run's, cleans the checkout, and forgets the claim it took over;
// that run's resume is still refused.
func TestRecoverStoppedAfterTakingOverAClaim(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		released, saved bool
	}{
		{"before taking the claim", true, false},
		{"before the save", false, false},
		{"before the clean", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := recoverFixture(t)
			writeIn(t, f.worktree, "left.txt", "the interrupted run's\n")
			gitDir, err := claim.GitDir(f.worktree)
			if err != nil {
				t.Fatal(err)
			}
			leftDir := f.create(t, gateFlow("z"), nil)
			left := withStatus(t, leftDir, func(l *model.Lifecycle) { l.Status = model.StatusRunning })
			if err := claim.Take(gitDir, left.ID); err != nil {
				t.Fatal(err)
			}
			info := blockedRun(t, f, map[string]any{"recover": true})

			// The first recovery takes the claim over, and stops.
			owner, took, err := takeClaim(info)
			if err != nil || filepath.Base(owner) != left.ID || took != left.ID {
				t.Fatalf("takeClaim = %q, %q, %v; want the interrupted run %s's folder and claim", owner, took, err, left.ID)
			}
			if tc.released {
				if _, err := claim.Release(gitDir, info.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.saved {
				s, err := readCheckout(ctx, repo(f.worktree))
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := save(ctx, repo(f.worktree), info, owner, s, 0); err != nil {
					t.Fatal(err)
				}
			}

			rec, err := recoverLocked(ctx, info, Blocker{Recover: true}, RecoverOptions{})
			if err != nil {
				t.Fatalf("recovery run again: %v", err)
			}
			if rec.TookClaim != left.ID || len(rec.Saved) != 1 || rec.Saved[0].Run != left.ID || rec.Saved[0].Earlier != tc.saved ||
				!slices.Equal(rec.Saved[0].Untracked, []string{"left.txt"}) {
				t.Fatalf("recovery run again: took %q, saved %+v; want left.txt saved once, in run %s's folder (found again: %v)", rec.TookClaim, rec.Saved, left.ID, tc.saved)
			}
			if got := saveNumbers(t, leftDir); !slices.Equal(got, []string{"1"}) || saveNumbers(t, info.Dir) != nil {
				t.Errorf("saves of the interrupted run %v, of the blocked run %v; want one, in the interrupted run's folder", got, saveNumbers(t, info.Dir))
			}
			if status := gittest.Git(t, f.worktree, "status", "--porcelain", "--untracked-files=all"); status != "" {
				t.Errorf("status after the recovery %q; want clean", status)
			}
			if h, err := claim.Holder(gitDir); err != nil || h.RunID != info.ID {
				t.Errorf("claim %+v, %v; want the recovered run's", h, err)
			}

			// The checkout clean, a later recovery's changes are the blocked
			// run's own.
			writeIn(t, f.worktree, "later.txt", "the recovered run's\n")
			if rec, err := recoverLocked(ctx, info, Blocker{Recover: true}, RecoverOptions{}); err != nil || rec.TookClaim != "" || len(rec.Saved) != 1 || rec.Saved[0].Run != info.ID {
				t.Fatalf("a later recovery = took %q, saved %+v, %v; want later.txt saved in run %s's folder", rec.TookClaim, rec.Saved, err, info.ID)
			}

			left, err = Status(leftDir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ResumeAt(left, Changes{}, LaunchOptions{}); !errors.Is(err, ErrRecovered) {
				t.Fatalf("resume of the run whose changes were saved away = %v; want ErrRecovered", err)
			}
		})
	}
}

// A live checkout on the run's branch is named and never moved. A stale
// registration of one whose folder is gone is removed only once the
// operator confirms it, and no other registration is.
func TestRecoverBranchHeldByAnotherCheckout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := recoverFixture(t)
	branch := "feat/issue-7-x"
	other := filepath.Join(t.TempDir(), "other")
	gittest.Git(t, f.worktree, "worktree", "add", "-q", "-b", branch, other)
	unrelated := filepath.Join(t.TempDir(), "unrelated")
	gittest.Git(t, f.worktree, "worktree", "add", "-q", "-b", "feat/other", unrelated)
	if err := os.RemoveAll(unrelated); err != nil {
		t.Fatal(err)
	}

	regs, err := Registrations(ctx, repo(f.worktree))
	if err != nil {
		t.Fatal(err)
	}
	live := HolderOf(regs, branch, f.worktree)
	if live == nil || live.Stale || !strings.HasSuffix(live.Path, "other") {
		t.Fatalf("holder %+v; want the live checkout", live)
	}
	info := blockedRun(t, f, Blocker{Recover: true, Branch: branch, Checkout: live.Path})
	_, err = recoverLocked(ctx, info, Blocker{Recover: true, Branch: branch}, RecoverOptions{RemoveStale: true})
	var refused *RecoverRefusal
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "which is live") || !strings.Contains(refused.Next, "switch --detach") {
		t.Fatalf("recovery with a live checkout on the branch = %v; want refused, naming it", err)
	}
	if got := strings.TrimSpace(gittest.Git(t, other, "branch", "--show-current")); got != branch {
		t.Errorf("the live checkout is on %q; want it left on %s", got, branch)
	}

	// Its folder gone, the registration is stale. The first run, blocked,
	// lets go of the worktree.
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	gitDir, err := claim.GitDir(f.worktree)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claim.Release(gitDir, info.ID); err != nil {
		t.Fatal(err)
	}
	stale := blockedRun(t, f, Blocker{Recover: true, Branch: branch, Checkout: live.Path, Stale: true})
	if !slices.Contains(stale.Actions, ActionRemoveStale) || slices.Contains(stale.Actions, ActionRecover) {
		t.Errorf("actions %v; want removing the stale registration, which the operator confirms", stale.Actions)
	}
	block := Blocker{Recover: true, Branch: branch, Stale: true}
	if _, err := recoverLocked(ctx, stale, block, RecoverOptions{}); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "whose folder is gone") || !strings.Contains(refused.Next, "--remove-stale") {
		t.Fatalf("recovery unconfirmed = %v; want refused, asking for the confirmation", err)
	}
	if regs, _ := Registrations(ctx, repo(f.worktree)); HolderOf(regs, branch, f.worktree) == nil {
		t.Fatal("the stale registration is gone before the operator confirmed it")
	}
	rec, err := recoverLocked(ctx, stale, block, RecoverOptions{RemoveStale: true})
	if err != nil || rec.Removed == "" {
		t.Fatalf("recovery confirmed = %+v, %v; want the stale registration removed", rec, err)
	}
	regs, err = Registrations(ctx, repo(f.worktree))
	if err != nil {
		t.Fatal(err)
	}
	if h := HolderOf(regs, branch, f.worktree); h != nil {
		t.Errorf("the branch is still held by %+v", h)
	}
	if h := HolderOf(regs, "feat/other", f.worktree); h == nil || !h.Stale {
		t.Errorf("the unrelated stale registration: %+v; want it kept", h)
	}
}
