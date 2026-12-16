package runs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

func TestPinVerify(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, dir string)
		want   string // in the failed reason; "" is ok
	}{
		{"as created", func(*testing.T, string) {}, ""},
		{"a changed snapshot file", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, stateio.SnapshotDir, "skills", "sample", "SKILL.md"), "another skill\n")
		}, "skills/sample/SKILL.md changed"},
		{"an added snapshot file", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, stateio.SnapshotDir, "skills", "sample", "extra.md"), "x")
		}, "skills/sample/extra.md was added"},
		{"a missing snapshot file", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, stateio.SnapshotDir, "schemas", "sample.json")); err != nil {
				t.Fatal(err)
			}
		}, "schemas/sample.json is missing"},
		{"no pins", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, profile.PinsFile)); err != nil {
				t.Fatal(err)
			}
		}, "the pins"},
		{"unreadable pins", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, profile.PinsFile), "{")
		}, "the pins"},
		{"empty pins", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, profile.PinsFile), "{}")
		}, "the pins: role challenger is missing; the pins: role designer is missing; the pins: role drafter is missing; the pins: role implementer is missing; the pins: role reviewer is missing; the pins: role verifier is missing"},
		{"one role's pin gone", func(t *testing.T, dir string) {
			pins, err := profile.ReadPins(dir)
			if err != nil {
				t.Fatal(err)
			}
			delete(pins.Roles, "reviewer")
			data, err := json.Marshal(pins)
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, profile.PinsFile), string(data))
		}, "changed: the pins: role reviewer is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			dir, _, err := Create(f.spec(gateFlow("x"), nil))
			if err != nil {
				t.Fatal(err)
			}
			tc.change(t, dir)
			res, err := pinVerify(context.Background(), steps.Input{StepID: "pin", RunDir: dir, ProjectRoot: f.worktree})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if res.Outcome.Status != steps.StatusOK || res.Captures["implementer.provider"] != "claude" || res.Captures["reviewer.provider"] != "codex" {
					t.Fatalf("pin.verify = %+v %v, want ok with the pinned providers", res.Outcome, res.Captures)
				}
				return
			}
			if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, tc.want) {
				t.Fatalf("pin.verify = %+v, want failed with %q", res.Outcome, tc.want)
			}
			// pin.verify runs after claim.take: a rerun alone would park
			// behind this run's claim, so the run is abandoned first.
			id := filepath.Base(dir)
			if want := "end the run with `prodcaptain abandon " + id + "`, then run it again with `prodcaptain rerun " + id + "`"; res.Outcome.Next != want {
				t.Fatalf("next = %q, want %q", res.Outcome.Next, want)
			}
		})
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
