package checks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/steps"
)

// A required check that can't run leaves a pending delivery (#332, J3.5,
// J5.11): the patch is saved and the worktree is clean, so the project's next
// run isn't stopped, one outstanding requirement names the run, and, once the
// requirement is met, the same step restores the patch and runs the check.
func TestRequiredCheckThatCannotRunLeavesAPendingDelivery(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.mobileProfile(t)
	f.withLimactl(t)
	f.withSSH(t)
	f.r.Exe = stub(t, passthrough)
	ctx := context.Background()
	writeFile(t, filepath.Join(f.in.ProjectRoot, "feature.txt"), "the patch\n")

	res, err := f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the delivery is pending") {
		t.Fatalf("a required check that can't run: %+v, %v; want blocked with the delivery pending", res.Outcome, err)
	}
	status, err := exec.Command("git", "-C", f.in.ProjectRoot, "status", "--porcelain").Output()
	if err != nil || strings.TrimSpace(string(status)) != "" {
		t.Errorf("the worktree after the park holds %q (%v); want it clean, for the project's next run", status, err)
	}
	if _, err := os.Stat(filepath.Join(f.in.RunDir, pendingDir, pendingPatch)); err != nil {
		t.Errorf("the patch is not saved: %v", err)
	}
	reqs, err := ReadRequirements(f.home, "demo")
	if err != nil || len(reqs) != 1 || reqs[0].Check != "ios-smoke" || len(reqs[0].Deliveries) != 1 || reqs[0].Deliveries[0].Run != f.in.RunID() {
		t.Fatalf("the outstanding requirements %+v, %v; want one for ios-smoke naming this run", reqs, err)
	}

	// The requirement is met: the service runs, and the same step goes on.
	s := f.startService(t)
	access, err := s.Access(ctx, "implement", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := Ask(ctx, envOf(access.Env), KindTask, "backend", nil, os.Stderr); err != nil || reply.Status != StatusPass {
		t.Fatalf("the backend task: %+v, %v", reply, err)
	}
	access.End()
	res, err = f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
		t.Fatalf("the step once the requirement is met: %+v, %v; want the check passed", res, err)
	}
	if got, err := os.ReadFile(filepath.Join(f.in.ProjectRoot, "feature.txt")); err != nil || string(got) != "the patch\n" {
		t.Errorf("the restored patch: %q, %v", got, err)
	}
	if reqs, _ = ReadRequirements(f.home, "demo"); len(reqs) != 0 {
		t.Errorf("the requirements once the delivery continued %+v; want none", reqs)
	}
}
