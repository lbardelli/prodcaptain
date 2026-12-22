package runs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
)

// exists reports whether path is there.
func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// gitWorktree makes the fixture's worktree a git checkout, and returns its
// git folder, where the worktree claim lives.
func gitWorktree(t *testing.T, f fixture) string {
	t.Helper()
	if out, err := exec.Command("git", "init", "-q", f.worktree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	gitDir, err := claim.GitDir(f.worktree)
	if err != nil {
		t.Fatal(err)
	}
	return gitDir
}

// Delete removes an abandoned run's folder and nothing else: not another
// run's, not its re-run's, which still names it as its parent, not an
// approval and not the worktree. A deleted run is then not found.
func TestDeleteRemovesOnlyThatRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	gitWorktree(t, f)
	writeFile := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	approval := filepath.Join(f.home, "approvals", "sample", "x.contracts.json")
	writeFile(approval, "{}\n")
	kept := filepath.Join(f.worktree, "kept.txt")
	writeFile(kept, "the worktree's\n")

	dir := f.create(t, gateFlow("x"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	other := f.create(t, gateFlow("y"), nil)
	if _, err := Abandon(dir); err != nil {
		t.Fatal(err)
	}
	rerun, err := Rerun(dir, f.spec(gateFlow("x"), nil), LaunchOptions{Wait: true})
	wantStatus(t, rerun, err, string(model.ParkBlocked))

	deleted, err := Delete(f.home, info.ID)
	if err != nil || deleted.ID != info.ID || deleted.Status != Abandoned {
		t.Fatalf("delete of the abandoned run = %+v, %v", deleted, err)
	}
	if exists(t, dir) {
		t.Error("the run's folder is still there")
	}
	for _, path := range []string{other, rerun.Dir, approval, kept} {
		if !exists(t, path) {
			t.Errorf("%s is gone", path)
		}
	}
	if r, err := ReadRun(rerun.Dir); err != nil || r.Parent != info.ID {
		t.Errorf("the re-run's parent = %q, %v; want it to still name %s", r.Parent, err, info.ID)
	}
	if _, err := Delete(f.home, info.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a second delete = %v, want ErrNotFound", err)
	}
	if _, err := Find(f.home, info.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("find of the deleted run = %v, want ErrNotFound", err)
	}
}

// A run that may still be resumed is refused, parked or stopped, and so is
// one a process holds: each keeps its folder. A completed run is deleted.
func TestDeleteRefusesARunNotClosed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.create(t, gateFlow("x"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	if _, err := Delete(f.home, info.ID); !errors.Is(err, ErrNotClosed) {
		t.Errorf("delete of a parked run = %v, want ErrNotClosed", err)
	}
	info, err = Stop(dir)
	wantStatus(t, info, err, Stopped)
	if _, err := Delete(f.home, info.ID); !errors.Is(err, ErrNotClosed) {
		t.Errorf("delete of a stopped run = %v, want ErrNotClosed", err)
	}
	if !exists(t, filepath.Join(dir, RunFile)) {
		t.Fatal("a refused delete removed the run")
	}

	// Completed, but a process holds its lock: refused as running.
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	if active, err := runlock.Acquire(dir); active != 0 || err != nil {
		t.Fatalf("lock the run: %d, %v", active, err)
	}
	if _, err := Delete(f.home, info.ID); !errors.Is(err, ErrRunning) {
		t.Errorf("delete of a run whose lock is held = %v, want ErrRunning", err)
	}
	runlock.Delete(dir)
	if !exists(t, filepath.Join(dir, RunFile)) {
		t.Fatal("a refused delete removed the run")
	}
	if _, err := Delete(f.home, info.ID); err != nil || exists(t, dir) {
		t.Errorf("delete of the completed run = %v (folder there: %v)", err, exists(t, dir))
	}
}

// A closed run that still records a process group, or whose worktree claim
// names a process still alive, is refused and kept. Once neither holds, the
// claim is released with the run's folder, as abandon releases it.
func TestDeleteRefusesProcessesLeft(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	gitDir := gitWorktree(t, f)
	dir := f.create(t, gateFlow("x"), nil)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	result, err := Abandon(dir)
	wantStatus(t, result.Info, err, Abandoned)

	group := model.ProcessGroup{ProcessIdentity: model.ProcessIdentity{PID: os.Getpid(), StartTime: "x"}, PGID: os.Getpid()}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = []model.ProcessGroup{group} }); err != nil {
		t.Fatal(err)
	}
	if _, err := Delete(f.home, info.ID); !errors.Is(err, ErrProcessesLeft) {
		t.Errorf("delete of a run recording a process group = %v, want ErrProcessesLeft", err)
	}
	if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Groups = nil }); err != nil {
		t.Fatal(err)
	}

	// The claim names this run, with this test's process, alive.
	if err := claim.Take(gitDir, info.ID, claim.Self()); err != nil {
		t.Fatal(err)
	}
	if _, err := Delete(f.home, info.ID); !errors.Is(err, ErrClaimHeld) {
		t.Errorf("delete of a run whose claim records a live process = %v, want ErrClaimHeld", err)
	}
	if !exists(t, filepath.Join(dir, RunFile)) || !exists(t, claim.Dir(gitDir)) {
		t.Fatal("a refused delete removed the run or its claim")
	}
	if err := claim.Track(gitDir, info.ID, claim.Self(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := Delete(f.home, info.ID); err != nil {
		t.Fatalf("delete once the claim records no process = %v", err)
	}
	if exists(t, dir) || exists(t, claim.Dir(gitDir)) {
		t.Errorf("the run's folder (%v) or its claim (%v) is still there", exists(t, dir), exists(t, claim.Dir(gitDir)))
	}
}

// A run ID is one plain name: one that would reach outside the runs folder,
// or match several runs, finds no run, and removes nothing.
func TestDeleteRefusesAPathForAnID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	victim := filepath.Join(f.home, "victim")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, RunFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, gateFlow("x"), nil)
	if _, err := Abandon(dir); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", ".", "..", "../victim", "../../victim", "*", "sample/" + filepath.Base(dir), filepath.Join("..", "runs", "sample", filepath.Base(dir))} {
		if _, err := Delete(f.home, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("delete %q = %v, want ErrNotFound", id, err)
		}
	}
	if !exists(t, filepath.Join(victim, RunFile)) || !exists(t, filepath.Join(dir, RunFile)) {
		t.Error("a delete of a path removed a folder")
	}
}

// A run deleted after the listing found its run.json, whole or half-way, is
// left out of the list rather than failing it; a run.json that is there but
// can't be read still fails it.
func TestListSkipsARunDeletedMeanwhile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	gone := f.create(t, gateFlow("x"), nil)
	half := f.create(t, gateFlow("y"), nil)
	kept := f.create(t, gateFlow("z"), nil)
	found := []string{filepath.Join(gone, RunFile), filepath.Join(half, RunFile), filepath.Join(kept, RunFile)}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(half, RunFile)); err != nil {
		t.Fatal(err)
	}
	infos, err := describeAll(found)
	if err != nil || len(infos) != 1 || infos[0].Dir != kept {
		t.Fatalf("list with two runs deleted meanwhile = %+v, %v; want only %s", infos, err, kept)
	}
	if err := os.WriteFile(filepath.Join(kept, RunFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := describeAll(found); err == nil {
		t.Error("a run.json that can't be read was left out of the list instead of failing it")
	}
}
