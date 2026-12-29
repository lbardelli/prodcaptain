package milestone

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/steps"
)

// listsRound is a fixture whose run decided a round of #3 and #4, with the
// round-lists schema in its snapshot; it returns where the designer writes
// its lists.
func listsRound(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newRound(t)
	f.schemas(t, "round-lists")
	return f, filepath.Join(f.worktree, filepath.FromSlash(f.readRound(t).lists()))
}

// lists runs milestone.round_lists as the workflow does, after the designer
// step "designer" of the group "draft".
func (f *fixture) lists(t *testing.T) steps.Result {
	t.Helper()
	res, err := f.runner.builtins()[RoundListsName](context.Background(), steps.Input{StepID: "lists", Path: "draft/lists",
		With: map[string]string{"agent": "designer", "handoff": handoff.Rel("m-1")}, WorkingDir: f.worktree, ProjectRoot: f.worktree, RunDir: f.dir})
	if err != nil {
		t.Fatalf("round_lists: %v", err)
	}
	return res
}

// TestRoundLists: the round's designer lists the issues that need no
// contract change, and each install or proof by hand an issue needs before
// its delivery, with the operator's answer; the run records them in its
// round (J3b.8, #288). An issue with one not done yet isn't delivered in this
// run, and keeps it as its reason to wait; one done is delivered. Lists that
// are missing, invalid or name an issue outside the round go back to the
// designer as an invalid handoff does, and lists written again clear it.
func TestRoundLists(t *testing.T) {
	t.Run("recorded, and an issue not ready waits", func(t *testing.T) {
		f, path := listsRound(t)
		write(t, path, `{"no_change": [4], "by_hand": [
  {"issue": 3, "kind": "install", "what": "Install Lima 1.0 on the Mac.", "answer": "done"},
  {"issue": 3, "kind": "proof", "what": "Run ADR-023's proof on a real Mac.", "answer": "not_yet"}]}`)
		res := f.lists(t)
		if res.Outcome.Status != steps.StatusOK || res.Captures["no_change"] != "1" || res.Captures["not_yet"] != "1" || res.Captures["changed"] != "false" {
			t.Fatalf("round_lists = %+v %v, want ok, with one issue needing no change, one answer not yet, and no file changed", res.Outcome, res.Captures)
		}
		r := f.readRound(t)
		if !r.Listed || !slices.Equal(r.NoChange, []int{4}) || len(r.ByHand) != 2 || len(r.NotYet(3)) != 1 || r.NotYet(3)[0].Kind != "proof" || len(r.NotYet(4)) != 0 {
			t.Fatalf("round = %+v, want the lists recorded", r)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !r.Unchanged || r.ListsSHA256 != contract.SHA256(data) {
			t.Errorf("round = %+v, want it unchanged, with the sha256 of the lists the operator accepted", r)
		}

		// The round approved and done: #3 waits for its proof, and #4 is
		// picked.
		r.Approved = true
		f.setRound(t, r)
		res, err = f.call(t, context.Background(), NextName, map[string]string{"milestone": "6"})
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["issue"] != "4" {
			t.Fatalf("next = %+v %v, %v; want #4 picked, #3 waiting", res.Outcome, res.Captures, err)
		}
		got := waitReasons(f.ledger(t))
		if len(got) == 0 || !strings.HasPrefix(got[0], "#3: not done yet, as you answered in the round: proof by hand: Run ADR-023's proof on a real Mac.") {
			t.Errorf("waiting = %q, want #3 waiting for its proof by hand", got)
		}
	})

	for name, tt := range map[string]struct {
		lists, want string
	}{
		"missing":                 {"", "are missing"},
		"off the schema":          {`{"no_change": [], "by_hand": [{"issue": 3, "kind": "proof", "what": "Run it.", "answer": "maybe"}]}`, "are not valid"},
		"not JSON":                {`{"no_change": [`, "are not valid"},
		"an issue outside it":     {`{"no_change": [9], "by_hand": []}`, "name #9, not an issue of the round"},
		"by hand outside it, too": {`{"no_change": [], "by_hand": [{"issue": 8, "kind": "install", "what": "x", "answer": "done"}]}`, "name #8, not an issue of the round"},
	} {
		t.Run(name, func(t *testing.T) {
			f, path := listsRound(t)
			if tt.lists != "" {
				write(t, path, tt.lists)
			}
			res := f.lists(t)
			if res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, tt.want) || res.Outcome.Next != "ask its agent to fix it: `prodcaptain resume m-1 --fix-handoff`" {
				t.Fatalf("round_lists = %+v, want blocked, sending the lists back to the designer, saying %q", res.Outcome, tt.want)
			}
			retry, ok, err := handoff.ReadRetry(f.dir)
			if err != nil || !ok || retry.Agent != "draft/designer" || retry.Path != handoff.Rel("m-1") || !strings.Contains(retry.Errors, tt.want) {
				t.Errorf("retry = %+v (%v, %v), want the designer sent back, told what is wrong", retry, ok, err)
			}
			if r := f.readRound(t); r.Listed {
				t.Errorf("round = %+v, want no lists recorded", r)
			}
			// The designer writes them again: they are recorded.
			write(t, path, `{"no_change": [3, 4], "by_hand": []}`)
			if res := f.lists(t); res.Outcome.Status != steps.StatusOK || res.Captures["no_change"] != "2" {
				t.Errorf("round_lists after the designer wrote them again = %+v %v, want ok", res.Outcome, res.Captures)
			}
		})
	}

	// A designer that changed a document, or wrote a new ADR, has a change for
	// the contracts gate; then, once it undid it, none (J3b.8).
	for name, file := range map[string]string{"a document changed": "docs/journeys.md", "a new ADR": roundADR} {
		t.Run(name, func(t *testing.T) {
			f, path := listsRound(t)
			write(t, path, `{"no_change": [4], "by_hand": []}`)
			write(t, filepath.Join(f.worktree, filepath.FromSlash(file)), roundJourneys)
			if res := f.lists(t); res.Outcome.Status != steps.StatusOK || res.Captures["changed"] != "true" {
				t.Fatalf("round_lists = %+v %v, want ok, with a file changed", res.Outcome, res.Captures)
			}
			if r := f.readRound(t); r.Unchanged {
				t.Errorf("round = %+v, want it changed", r)
			}
			gittest.Git(t, f.worktree, "checkout", "-q", "--", "docs")
			gittest.Git(t, f.worktree, "clean", "-q", "-fd", "--", "docs")
			if res := f.lists(t); res.Captures["changed"] != "false" || !f.readRound(t).Unchanged {
				t.Errorf("round_lists after the change was undone = %v, want no file changed", res.Captures)
			}
		})
	}

	t.Run("no round", func(t *testing.T) {
		f := newFixture(t, roundDocs, nil)
		f.setRound(t, Round{V: 1, Why: "no open issue of the milestone is one the run may deliver"})
		if res := f.lists(t); res.Outcome.Status != steps.StatusOK {
			t.Errorf("round_lists = %+v, want ok: there is nothing to list", res.Outcome)
		}
		if _, err := os.Stat(filepath.Join(f.dir, handoff.RetryFile)); err == nil {
			t.Errorf("a retry was recorded with no round")
		}
	})
}
