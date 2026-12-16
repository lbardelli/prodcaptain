package review

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// setup is a run folder with its run.json and a git worktree with one
// commit, each in its own temporary folder.
func setup(t *testing.T) steps.Input {
	t.Helper()
	worktree := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = worktree
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	runDir := filepath.Join(t.TempDir(), "run-1")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(runs.Run{ID: "run-1", Workflow: "run-skill", Project: "demo", Worktree: worktree})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, runs.RunFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return steps.Input{StepID: "summary", ProjectRoot: worktree, WorkingDir: worktree, RunDir: runDir}
}

func TestReviewSummaryWritesSummary(t *testing.T) {
	for _, tc := range []struct {
		name, handoff, with, outcome string
		reason                       bool
	}{
		{"from a done handoff", `{"status":"done","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[]}`, "", "done", false},
		{"from a blocked handoff", `{"status":"blocked","reason":"r","summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[]}`, "", "blocked", true},
		{"no handoff", "", "", "unknown", false},
		{"given outcome", "", "completed", "completed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setup(t)
			if tc.handoff != "" {
				if err := os.WriteFile(filepath.Join(in.RunDir, handoff.File), []byte(tc.handoff), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.with != "" {
				in.With = map[string]string{"outcome": tc.with}
			}
			for range 2 { // idempotent: a re-run writes the same summary again
				res, err := summary(context.Background(), in)
				if err != nil || res.Outcome.Status != steps.StatusOK {
					t.Fatalf("review.summary = %+v, %v", res.Outcome, err)
				}
			}
			data, err := os.ReadFile(filepath.Join(in.RunDir, SummaryFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(prodcaptain.Content, "summary", data); err != nil {
				t.Fatalf("summary.json is invalid: %v\n%s", err, data)
			}
			var s Summary
			if err := json.Unmarshal(data, &s); err != nil {
				t.Fatal(err)
			}
			if s.Run != (RunRef{RunID: "run-1", ProjectID: "demo", Workflow: "run-skill"}) || s.Outcome != tc.outcome || (s.Reason != nil) != tc.reason {
				t.Errorf("summary = %+v, want run-1 of demo, outcome %s, a reason: %v", s, tc.outcome, tc.reason)
			}
			if s.HeadSHA == nil || len(*s.HeadSHA) < 40 {
				t.Errorf("head_sha = %v, want the worktree's HEAD", s.HeadSHA)
			}
		})
	}
}

func TestReviewSummaryNeedsTheRun(t *testing.T) {
	in := setup(t)
	if err := os.Remove(filepath.Join(in.RunDir, runs.RunFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := summary(context.Background(), in); err == nil {
		t.Fatal("review.summary wrote a summary with no run.json")
	}
}
