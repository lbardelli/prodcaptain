package claim

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/steps"
)

// gitWorktree is a new git repository in its own temporary folder.
func gitWorktree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return dir
}

// input is a step input for the run with the given ID on worktree.
func input(t *testing.T, worktree, runID string) steps.Input {
	return steps.Input{StepID: "claim", ProjectRoot: worktree, WorkingDir: worktree, RunDir: filepath.Join(t.TempDir(), runID)}
}

// TestConcurrentClaim: of runs that start on one worktree at once, one holds
// the claim and every other is refused with the owner's run ID (P16).
func TestConcurrentClaim(t *testing.T) {
	worktree := gitWorktree(t)
	const runs = 8
	results := make([]steps.Result, runs)
	errs := make([]error, runs)
	var start, done sync.WaitGroup
	start.Add(1)
	for i := range runs {
		done.Add(1)
		go func() {
			defer done.Done()
			start.Wait()
			results[i], errs[i] = TakeFor(context.Background(), input(t, worktree, "run-"+string(rune('a'+i))))
		}()
	}
	start.Done()
	done.Wait()

	var owner string
	for i, res := range results {
		if errs[i] != nil {
			t.Fatalf("run %d: claim.take error: %v", i, errs[i])
		}
		if res.Outcome.Status == steps.StatusOK {
			if owner != "" {
				t.Fatalf("two runs hold the claim: %s and %s", owner, res.Captures["owner"])
			}
			owner = res.Captures["owner"]
		}
	}
	if owner == "" {
		t.Fatal("no run holds the claim")
	}
	for i, res := range results {
		if res.Outcome.Status == steps.StatusOK {
			continue
		}
		if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, owner) || res.Captures["owner"] != owner {
			t.Errorf("run %d: outcome %+v captures %v, want blocked naming the owner %s", i, res.Outcome, res.Captures, owner)
		}
	}

	gitDir, err := GitDir(worktree)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(Dir(gitDir), "owner.json"))
	if err != nil {
		t.Fatalf("the claim has no owner.json: %v", err)
	}
	var written Owner
	if err := json.Unmarshal(data, &written); err != nil || written.RunID != owner {
		t.Fatalf("owner.json = %s (%v), want run_id %s", data, err, owner)
	}
	if leftovers, _ := filepath.Glob(Dir(gitDir) + ".taking-*"); len(leftovers) > 0 {
		t.Errorf("claim leftovers in the git folder: %v", leftovers)
	}
}

// TestClaimTakeAndReleaseAreIdempotent: each step may re-run on resume.
func TestClaimTakeAndReleaseAreIdempotent(t *testing.T) {
	worktree := gitWorktree(t)
	first, other := input(t, worktree, "run-1"), input(t, worktree, "run-2")
	for range 2 {
		if res, err := TakeFor(context.Background(), first); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("claim.take by the owner = %+v, %v; want ok", res.Outcome, err)
		}
	}
	if res, err := release(context.Background(), other); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["released"] != "false" {
		t.Fatalf("claim.release by another run = %+v %v, %v; want ok, not released", res.Outcome, res.Captures, err)
	}
	if res, err := TakeFor(context.Background(), other); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("claim.take by another run = %+v, %v; want blocked", res.Outcome, err)
	}
	for i, want := range []string{"true", "false"} {
		if res, err := release(context.Background(), first); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["released"] != want {
			t.Fatalf("claim.release %d by the owner = %+v %v, %v; want released=%s", i+1, res.Outcome, res.Captures, err, want)
		}
	}
	if res, err := TakeFor(context.Background(), other); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("claim.take after the release = %+v, %v; want ok", res.Outcome, err)
	}
}

func TestClaimNeedsARunAndAWorktree(t *testing.T) {
	worktree := gitWorktree(t)
	for name, in := range map[string]steps.Input{
		"no run folder": {ProjectRoot: worktree},
		"no worktree":   {RunDir: filepath.Join(t.TempDir(), "run-1")},
		"not a repo":    {RunDir: filepath.Join(t.TempDir(), "run-1"), ProjectRoot: t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := TakeFor(context.Background(), in); err == nil {
				t.Fatal("claim.take decided an outcome")
			}
		})
	}
}

func TestRegisterAddsTheClaimBuiltins(t *testing.T) {
	Register()
	Register()
	for _, name := range []string{TakeName, ReleaseName} {
		if _, ok := steps.Lookup(name); !ok {
			t.Errorf("%s is not registered", name)
		}
	}
}

// A lost run's claim is not released while a process of a group it recorded
// still runs, though the group's leader has exited: the member may still edit
// the worktree. Once the group has ended, abandon's release goes through.
func TestReleaseEndedWaitsForTheWholeGroup(t *testing.T) {
	gitDir := filepath.Join(gitWorktree(t), ".git")
	leader := exec.Command("sh", "-c", "sleep 60 & read x")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := leader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := leader.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	started, err := interactive.ReadProcessIdentity(pgid)
	if err != nil {
		t.Fatal(err)
	}
	if err := Take(gitDir, "run-1", Process{PID: pgid, StartTime: started}); err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	_ = leader.Wait() // the leader has exited; its sleep still runs
	if released, err := ReleaseEnded(gitDir, "run-1"); released || !errors.Is(err, ErrAlive) {
		t.Fatalf("ReleaseEnded with the group's sleep running = %v, %v; want refused with ErrAlive", released, err)
	}
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the group did not end")
		}
	}
	if released, err := ReleaseEnded(gitDir, "run-1"); !released || err != nil {
		t.Fatalf("ReleaseEnded once the group ended = %v, %v; want released", released, err)
	}
}

// TestLendLetsTheChildWork: a run that holds the claim lends it to one child
// run at a time, as a milestone run does (J3b.2): the child's claim.take
// keeps the claim, its processes are recorded in it, and its claim.release
// leaves it; a run the claim isn't lent to is still refused, and only the
// holder lends it or releases it.
func TestLendLetsTheChildWork(t *testing.T) {
	worktree := gitWorktree(t)
	gitDir := filepath.Join(worktree, ".git")
	milestone, child, next := input(t, worktree, "m-1"), input(t, worktree, "child-1"), input(t, worktree, "child-2")
	if res, err := TakeFor(context.Background(), milestone); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("claim.take by the milestone run = %+v, %v; want ok", res.Outcome, err)
	}
	if res, err := TakeFor(context.Background(), child); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("claim.take by a child before the lend = %+v, %v; want blocked", res.Outcome, err)
	}
	if err := Lend(gitDir, "child-1", "child-2"); !errors.Is(err, ErrNotHolder) {
		t.Fatalf("Lend by a run that doesn't hold the claim = %v, want ErrNotHolder", err)
	}
	if err := Lend(gitDir, "m-1", "child-1"); err != nil {
		t.Fatal(err)
	}
	if res, err := TakeFor(context.Background(), child); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("claim.take by the child = %+v, %v; want ok", res.Outcome, err)
	}
	if res, err := TakeFor(context.Background(), next); err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("claim.take by a run it isn't lent to = %+v, %v; want blocked", res.Outcome, err)
	}
	p := Process{PID: 4242, StartTime: "s"}
	if err := Track(gitDir, "child-1", p, true); err != nil {
		t.Fatal(err)
	}
	owner, err := Holder(gitDir)
	if err != nil || owner.RunID != "m-1" || owner.Child != "child-1" || !owner.Works("child-1") || owner.Works("child-2") {
		t.Fatalf("claim = %+v, %v; want held by m-1, lent to child-1", owner, err)
	}
	if !slices.ContainsFunc(owner.Processes, func(x Process) bool { return x.PID == p.PID }) {
		t.Errorf("the child's process is not recorded in the claim: %+v", owner.Processes)
	}
	// The child runs in its holder's process, as a milestone run's child
	// does, and the end of its drive removes its own record of that process,
	// not the holder's: the holder's lost run folder still waits for it.
	if err := Track(gitDir, "child-1", Self(), false); err != nil {
		t.Fatal(err)
	}
	if released, err := ReleaseEnded(gitDir, "m-1"); released || !errors.Is(err, ErrAlive) {
		t.Errorf("ReleaseEnded while the holder's driver runs = %v, %v; want ErrAlive", released, err)
	}
	if owner, _ := Holder(gitDir); slices.ContainsFunc(owner.Processes, func(x Process) bool { return x.Run == "child-1" && x.PID == os.Getpid() }) {
		t.Errorf("the child's record of the process is kept after its drive ended: %+v", owner.Processes)
	}
	if res, err := release(context.Background(), child); err != nil || res.Captures["released"] != "false" {
		t.Fatalf("claim.release by the child = %+v %v, %v; want ok, not released", res.Outcome, res.Captures, err)
	}
	// The next child takes the lend over.
	if err := Lend(gitDir, "m-1", "child-2"); err != nil {
		t.Fatal(err)
	}
	if res, err := TakeFor(context.Background(), next); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("claim.take by the next child = %+v, %v; want ok", res.Outcome, err)
	}
	if owner, _ := Holder(gitDir); owner.Works("child-1") {
		t.Errorf("the first child still works under the claim after the lend moved on")
	}
	if res, err := release(context.Background(), milestone); err != nil || res.Captures["released"] != "true" {
		t.Fatalf("claim.release by the milestone run = %+v %v, %v; want released", res.Outcome, res.Captures, err)
	}
}
