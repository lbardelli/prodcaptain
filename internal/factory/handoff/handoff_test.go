package handoff

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/steps"
)

// setup is a worktree and a run folder, each in its own temporary folder, and
// the handoff the agent wrote, unless doc is empty.
func setup(t *testing.T, doc string) steps.Input {
	t.Helper()
	worktree := t.TempDir()
	runDir := filepath.Join(t.TempDir(), "run-1")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if doc != "" {
		path := filepath.Join(worktree, Rel("run-1"))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return steps.Input{StepID: "handoff", ProjectRoot: worktree, WorkingDir: worktree, RunDir: runDir}
}

const (
	done    = `{"status":"done","reason":null,"summary":"go test: PASS","addressed_ids":[],"db_changes":[],"operator_actions":[]}`
	blocked = `{"status":"blocked","reason":"unapproved contract change: docs/brief.md","summary":"stopped","addressed_ids":[],"db_changes":[],"operator_actions":[]}`
)

func TestHandoffValidate(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		status    steps.Status
		reason    string // in the outcome's reason
		copied    bool
	}{
		{"done", done, steps.StatusOK, "", true},
		{"blocked parks the run", blocked, steps.StatusBlocked, "unapproved contract change: docs/brief.md", true},
		{"missing", "", steps.StatusFailed, "wrote no handoff", false},
		{"not JSON", "{", steps.StatusFailed, "", false},
		{"schema fault", `{"status":"finished","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[]}`, steps.StatusFailed, "$.status", false},
		{"done with a reason", `{"status":"done","reason":"r","summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[]}`, steps.StatusFailed, "$.reason", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := setup(t, tc.doc)
			res, err := validate(context.Background(), in)
			if tc.name == "not JSON" {
				if err == nil {
					t.Fatalf("handoff.validate decided %+v on a file that is not JSON", res.Outcome)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome.Status != tc.status || !strings.Contains(res.Outcome.Reason, tc.reason) {
				t.Fatalf("outcome = %+v, want %s with %q", res.Outcome, tc.status, tc.reason)
			}
			if res.Outcome.Status != steps.StatusOK && res.Outcome.Next == "" {
				t.Errorf("outcome %+v has no next action", res.Outcome)
			}
			copied, err := os.ReadFile(filepath.Join(in.RunDir, File))
			if tc.copied != (err == nil) {
				t.Fatalf("copied into the run folder = %v, want %v", err == nil, tc.copied)
			}
			if tc.copied && string(copied) != tc.doc {
				t.Errorf("the run's handoff = %s, want %s", copied, tc.doc)
			}
			if tc.copied && res.Captures["status"] == "" {
				t.Errorf("captures = %v, want the status", res.Captures)
			}
		})
	}
}

func TestHandoffValidateTakesAPathInsideTheWorktree(t *testing.T) {
	in := setup(t, "")
	if err := os.WriteFile(filepath.Join(in.ProjectRoot, "out.json"), []byte(done), 0o600); err != nil {
		t.Fatal(err)
	}
	in.With = map[string]string{"path": "out.json"}
	if res, err := validate(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("handoff.validate = %+v, %v; want ok", res.Outcome, err)
	}
	in.With = map[string]string{"path": "../out.json"}
	if _, err := validate(context.Background(), in); err == nil {
		t.Fatal("handoff.validate read a handoff outside the worktree")
	}
}

// The run's own schema is the one its snapshot holds.
func TestHandoffValidateUsesTheSnapshotSchema(t *testing.T) {
	in := setup(t, done)
	schemas := filepath.Join(in.RunDir, "snapshot", "schemas")
	if err := os.MkdirAll(schemas, 0o700); err != nil {
		t.Fatal(err)
	}
	// A snapshot schema that requires a field the handoff lacks.
	strict := `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","required":["status","extra"]}`
	if err := os.WriteFile(filepath.Join(schemas, "handoff.json"), []byte(strict), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := validate(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "extra") {
		t.Fatalf("handoff.validate = %+v, %v; want failed on the snapshot's required field", res.Outcome, err)
	}
}
