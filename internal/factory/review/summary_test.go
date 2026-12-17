package review

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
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
	// The run's snapshot holds the summary schema this build ships, as
	// runs.Create snapshots it.
	schemas := filepath.Join(runDir, stateio.SnapshotDir, "schemas")
	if err := os.MkdirAll(schemas, 0o700); err != nil {
		t.Fatal(err)
	}
	shipped, err := fs.ReadFile(prodcaptain.Content, "schemas/summary.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(schemas, "summary.json"), shipped, 0o600); err != nil {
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
		output                       *HandoffOutput // the handoff's output in the summary
		assumptions                  []Assumption
		followUps                    []FollowUp
	}{
		{"from a done handoff", `{"status":"done","reason":null,"summary":"go test: PASS; added the claim","addressed_ids":[],"db_changes":["migrations/001.sql — adds runs — psql -f migrations/001.sql"],"operator_actions":["rotate the token"],"assumptions":[{"text":"a claim lasts a day","source":"docs/journeys.md#claims"},{"text":"no retry","source":null}],"follow_ups":["expire old claims"]}`, "", "done", false,
			&HandoffOutput{Summary: "go test: PASS; added the claim", DBChanges: []string{"migrations/001.sql — adds runs — psql -f migrations/001.sql"}, OperatorActions: []string{"rotate the token"}},
			[]Assumption{{Origin: "handoff", Text: "a claim lasts a day", Source: new("docs/journeys.md#claims")}, {Origin: "handoff", Text: "no retry"}},
			[]FollowUp{{Origin: "handoff", Text: "expire old claims"}}},
		{"from a blocked handoff", `{"status":"blocked","reason":"r","summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[]}`, "", "blocked", true,
			&HandoffOutput{Summary: "s", DBChanges: []string{}, OperatorActions: []string{}}, []Assumption{}, []FollowUp{}},
		{"no handoff", "", "", "unknown", false, nil, []Assumption{}, []FollowUp{}},
		{"given outcome", "", "completed", "completed", false, nil, []Assumption{}, []FollowUp{}},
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
			if !reflect.DeepEqual(s.Handoff, tc.output) {
				t.Errorf("handoff = %+v, want %+v", s.Handoff, tc.output)
			}
			if !reflect.DeepEqual(s.Assumptions, tc.assumptions) || !reflect.DeepEqual(s.FollowUps, tc.followUps) {
				t.Errorf("assumptions = %+v, follow_ups = %+v; want %+v, %+v", s.Assumptions, s.FollowUps, tc.assumptions, tc.followUps)
			}
		})
	}
}

// A run started before #103 and resumed on this build: its snapshot's closed
// summary schema has no assumptions or follow-ups, so the summary has none.
func TestReviewSummaryKeepsAnEarlierSnapshotsFormat(t *testing.T) {
	in := setup(t)
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/summary.json")
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	delete(s["properties"].(map[string]any), "assumptions")
	delete(s["properties"].(map[string]any), "follow_ups")
	s["required"] = slices.DeleteFunc(s["required"].([]any), func(r any) bool { return r == "assumptions" || r == "follow_ups" })
	if s["additionalProperties"] != false {
		t.Fatalf("the summary schema is not closed: %s", data)
	}
	earlier, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(in.RunDir, stateio.SnapshotDir)
	if err := os.WriteFile(filepath.Join(snapshot, "schemas", "summary.json"), earlier, 0o600); err != nil {
		t.Fatal(err)
	}
	// That snapshot's handoff schema refused notes, so its handoff has none.
	h := `{"status":"done","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[]}`
	if err := os.WriteFile(filepath.Join(in.RunDir, handoff.File), []byte(h), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := summary(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("review.summary = %+v, %v", res.Outcome, err)
	}
	written, err := os.ReadFile(filepath.Join(in.RunDir, SummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(os.DirFS(snapshot), "summary", written); err != nil {
		t.Errorf("summary.json is invalid against the run's snapshot: %v\n%s", err, written)
	}
	if strings.Contains(string(written), "assumptions") || strings.Contains(string(written), "follow_ups") {
		t.Errorf("summary.json has notes its snapshot refuses:\n%s", written)
	}
}

// A run whose snapshot lacks the summary schema is an error: never a fall
// back to the schema this binary ships.
func TestReviewSummaryNeedsTheSnapshotSchema(t *testing.T) {
	for name, path := range map[string]string{"no schemas folder": "schemas", "no summary schema": "schemas/summary.json"} {
		t.Run(name, func(t *testing.T) {
			in := setup(t)
			if err := os.RemoveAll(filepath.Join(in.RunDir, stateio.SnapshotDir, path)); err != nil {
				t.Fatal(err)
			}
			if res, err := summary(context.Background(), in); err == nil || !strings.Contains(err.Error(), "schema") {
				t.Fatalf("review.summary = %+v, %v; want an error naming the schema", res.Outcome, err)
			}
			if _, err := os.Stat(filepath.Join(in.RunDir, SummaryFile)); err == nil {
				t.Error("review.summary wrote a summary it could not validate")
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
