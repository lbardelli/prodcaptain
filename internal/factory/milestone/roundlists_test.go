package milestone

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/stateio"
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

// explained is an entry of the round's explanation for issue, on step, with
// change, as the designer writes it (#321).
func explained(issue int, step, change string) string {
	return fmt.Sprintf(`{"issue": %d, "journey": "J3 - Read the cache", "step": %q, "change": %q, "today": "Each run reads GitHub again.", "today_source": "verified", "after": "A run reads the cache first.", "why": "Issue %d asks for fewer reads."}`,
		issue, step, change, issue)
}

// TestRoundListsExplanation (#321): the round's explanation, here a new step
// for #3 and a changed one for #4 on the same journey, is recorded in the
// round, each issue with its title and link from the round's input, and
// written for contract.manifest to keep with the manifest. A redraft writes
// both again: the gate never shows the explanation of the draft before.
func TestRoundListsExplanation(t *testing.T) {
	f, path := listsRound(t)
	write(t, filepath.Join(f.worktree, "docs", "journeys.md"), roundJourneys)
	write(t, path, `{"no_change": [], "by_hand": [], "explanation": [`+explained(3, "J3.4 (new), after J3.3 - Cache the reads", "added")+`, `+explained(4, "J3.2 - Use the cache", "changed")+`]}`)
	if res := f.lists(t); res.Outcome.Status != steps.StatusOK || res.Captures["changed"] != "true" {
		t.Fatalf("round_lists = %+v %v, want ok, with a file changed", res.Outcome, res.Captures)
	}
	summary := func(es []contract.Explained) []string {
		var out []string
		for _, e := range es {
			out = append(out, fmt.Sprintf("#%d %s %s | %s | %s | %s", e.Issue, e.Title, e.URL, e.Journey, e.Step, e.Change))
		}
		return out
	}
	written := func() []contract.Explained {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(f.worktree, filepath.FromSlash(contract.ExplanationRel("m-1"))))
		if err != nil {
			t.Fatal(err)
		}
		var es []contract.Explained
		if err := json.Unmarshal(data, &es); err != nil {
			t.Fatal(err)
		}
		return es
	}
	want := []string{
		"#3 Issue 3 https://github.com/o/r/issues/3 | J3 - Read the cache | J3.4 (new), after J3.3 - Cache the reads | added",
		"#4 Issue 4 https://github.com/o/r/issues/4 | J3 - Read the cache | J3.2 - Use the cache | changed",
	}
	if got := summary(f.readRound(t).Explanation); !slices.Equal(got, want) {
		t.Errorf("the round's explanation = %q, want %q", got, want)
	}
	if got := summary(written()); !slices.Equal(got, want) {
		t.Errorf("the explanation written for the manifest = %q, want %q", got, want)
	}
	if got := summary(f.readRound(t).Explained(4)); !slices.Equal(got, want[1:]) {
		t.Errorf("#4's part = %q, want %q", got, want[1:])
	}

	// The operator asks for a change: the designer drafts #4's step again, and
	// #3 needs none after all.
	write(t, path, `{"no_change": [3], "by_hand": [], "explanation": [`+explained(4, "J3.2 - Use the cache, or GitHub when it is stale", "changed")+`]}`)
	if res := f.lists(t); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("round_lists after the redraft = %+v", res.Outcome)
	}
	want = []string{"#4 Issue 4 https://github.com/o/r/issues/4 | J3 - Read the cache | J3.2 - Use the cache, or GitHub when it is stale | changed"}
	if got := summary(f.readRound(t).Explanation); !slices.Equal(got, want) {
		t.Errorf("the round's explanation after the redraft = %q, want %q", got, want)
	}
	if got := summary(written()); !slices.Equal(got, want) {
		t.Errorf("the explanation written after the redraft = %q, want %q", got, want)
	}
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
  {"issue": 3, "kind": "proof", "what": "Run ADR-023's proof on a real Mac.", "answer": "not_yet"}], "explanation": []}`)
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
		"off the schema":          {`{"no_change": [], "by_hand": [{"issue": 3, "kind": "proof", "what": "Run it.", "answer": "maybe"}], "explanation": []}`, "are not valid"},
		"not JSON":                {`{"no_change": [`, "are not valid"},
		"an issue outside it":     {`{"no_change": [9], "by_hand": [], "explanation": []}`, "name #9, not an issue of the round"},
		"by hand outside it, too": {`{"no_change": [], "by_hand": [{"issue": 8, "kind": "install", "what": "x", "answer": "done"}], "explanation": []}`, "name #8, not an issue of the round"},
		// #321: the explanation names issues of the round that need a change.
		"no explanation key":           {`{"no_change": [3, 4], "by_hand": []}`, "are not valid"},
		"an explanation outside it":    {`{"no_change": [], "by_hand": [], "explanation": [` + explained(8, "J3.2 - Use the cache", "changed") + `]}`, "name #8, not an issue of the round"},
		"an explanation of no change":  {`{"no_change": [4], "by_hand": [], "explanation": [` + explained(4, "J3.2 - Use the cache", "changed") + `]}`, "explain a change for #4, which no_change says needs none"},
		"an explanation with no today": {`{"no_change": [], "by_hand": [], "explanation": [{"issue": 3, "journey": "J3", "step": "J3.2", "change": "changed", "today": " ", "today_source": "verified", "after": "a", "why": "b"}]}`, "are not valid"},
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
			write(t, path, `{"no_change": [3, 4], "by_hand": [], "explanation": []}`)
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
			write(t, path, `{"no_change": [4], "by_hand": [], "explanation": [`+explained(3, "J3.2 - Use the cache", "changed")+`]}`)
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

	// #321: a designer that changed a document explains it; lists that don't
	// go back to it, and its lists written again with the explanation clear it.
	t.Run("a change with no explanation", func(t *testing.T) {
		f, path := listsRound(t)
		write(t, path, `{"no_change": [4], "by_hand": [], "explanation": []}`)
		write(t, filepath.Join(f.worktree, "docs", "journeys.md"), roundJourneys)
		res := f.lists(t)
		if want := "have no explanation, though the round changed docs/journeys.md"; res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, want) {
			t.Fatalf("round_lists = %+v, want the lists sent back to the designer, saying %q", res.Outcome, want)
		}
		write(t, path, `{"no_change": [4], "by_hand": [], "explanation": [`+explained(3, "J3.2 - Use the cache", "changed")+`]}`)
		if res := f.lists(t); res.Outcome.Status != steps.StatusOK || res.Captures["changed"] != "true" {
			t.Errorf("round_lists once explained = %+v %v, want ok, with a file changed", res.Outcome, res.Captures)
		}
	})

	// A run whose snapshot holds the schema from before the explanation
	// (#321) wrote lists with none: they are recorded as before, and its gate
	// shows its documents with no explanation.
	t.Run("an older run's lists", func(t *testing.T) {
		f, path := listsRound(t)
		write(t, filepath.Join(f.dir, stateio.SnapshotDir, "schemas", "round-lists.json"), `{"type": "object", "additionalProperties": false, "required": ["no_change", "by_hand"],
  "properties": {"no_change": {"type": "array", "items": {"type": "integer"}}, "by_hand": {"type": "array"}}}`)
		write(t, path, `{"no_change": [4], "by_hand": []}`)
		write(t, filepath.Join(f.worktree, "docs", "journeys.md"), roundJourneys)
		if res := f.lists(t); res.Outcome.Status != steps.StatusOK || res.Captures["changed"] != "true" {
			t.Fatalf("round_lists = %+v %v, want ok, with a file changed", res.Outcome, res.Captures)
		}
		if r := f.readRound(t); !r.Listed || len(r.Explanation) != 0 {
			t.Errorf("round = %+v, want the lists recorded, with no explanation", r)
		}
	})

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
