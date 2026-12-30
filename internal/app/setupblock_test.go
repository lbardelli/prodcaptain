package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/profile"
)

func writeSetupFile(t *testing.T, w approveWorld, body string) {
	t.Helper()
	dir := filepath.Join(w.vars["PRODCAPTAIN_HOME"], "setup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"demo.json": body})
}

// J1.7, J5.11, #357: a run that stops on a setup failure, at its preflight
// or at its agent's handoff, offers Fix setup as its main action, with the
// reason in one plain sentence; a delivery pending on an outstanding
// requirement at its checks offers Answer in setup (J5.7, #350); a run
// blocked for any other cause says so and keeps its own action.
func TestBlockedRunOffersFixSetup(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	wantFix := func(t *testing.T, id, sentence string) {
		t.Helper()
		s := w.stepOf(t, id)
		if m := s.Main; m == nil || m.ID != mainFixSetup || m.Label != "Fix setup" || !slices.Equal(m.Argv, []string{"setup", "--fix"}) || m.Params["for"] != id {
			t.Fatalf("next step %+v (main %+v); want Fix setup for run %s", s, s.Main, id)
		}
		if !strings.Contains(s.Line, sentence) || !strings.Contains(s.Line, "prodcaptain setup --fix --for="+id) {
			t.Errorf("line %q; want the reason %q and the terminal command", s.Line, sentence)
		}
	}

	// At the preflight: a tool is missing.
	pre := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "tool.claude: the claude CLI is not installed", Next: "install it",
			Data: map[string]any{"setup": true}}
	})
	wantFix(t, pre, "the claude CLI is not installed")

	// At the checks: a delivery is pending on a requirement. Its reason is
	// the question, and its main action opens the setup view at it (J5.7,
	// #350); the terminal command stays in its line.
	chk := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "checks", Reason: "the check build can't run", Next: "install Gradle"}
	})
	writeSetupFile(t, w, `{"version": 1, "requirements": [{"text": "Gradle is not installed.", "check": "build",
  "deliveries": [{"run": "`+chk+`", "since": "2026-12-30T00:00:00Z"}]}]}`)
	s := w.stepOf(t, chk)
	if m := s.Main; m == nil || m.ID != mainAnswerSetup || m.Label != "Answer in setup" || m.Question != "build" || len(m.Argv) != 0 {
		t.Fatalf("pending delivery: main %+v; want Answer in setup, opening the setup view at build's question and running nothing", s.Main)
	}
	if !strings.HasPrefix(s.Line, "Gradle is not installed.") || !strings.Contains(s.Line, "prodcaptain setup --fix --for="+chk) || s.Tone != toneAttention {
		t.Errorf("pending delivery: line %q, tone %q; want the question first, the terminal command, and the operator's turn", s.Line, s.Tone)
	}
	// It is listed under Waiting for you on Home and in the sidebar, and
	// counted for the status bar, with the same main action.
	var home homeView
	if d := w.call(t, "home"); d.Error != nil || json.Unmarshal(d.Result, &home) != nil {
		t.Fatalf("home: %+v", d.Error)
	}
	listed := func(rows []runRow) bool {
		return slices.ContainsFunc(rows, func(r runRow) bool {
			return r.RunID == chk && r.NextStep.Main != nil && r.NextStep.Main.ID == mainAnswerSetup && r.NextStep.Main.Question == "build"
		})
	}
	inSidebar := slices.ContainsFunc(home.Sidebar.Groups, func(g runGroup) bool { return g.ID == "waiting" && listed(g.Runs) })
	if !listed(home.Runs.Waiting) || !inSidebar || home.Waiting < 1 {
		t.Errorf("home: waiting %d, rows %+v, sidebar %+v; want the pending delivery under Waiting for you in both, counted, with Answer in setup", home.Waiting, home.Runs.Waiting, home.Sidebar.Groups)
	}

	// At the agent's handoff: it stopped as blocked on something it couldn't
	// run, and the project has a check that can't run here.
	agent := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "implement", Reason: "the tests can't run: gradle is missing",
			Data: map[string]any{"rerun": map[string]any{"agent": "implement", "reason": "the tests can't run: gradle is missing"}}}
	})
	if s := w.stepOf(t, agent); s.Main == nil || s.Main.ID == mainFixSetup {
		t.Errorf("an agent block with no diagnosis of a check that can't run: %+v; want its own action, not Fix setup", s)
	}
	writeSetupFile(t, w, `{"version": 1, "requirements": [], "diagnosis": {"at": "2026-12-30T00:00:00Z",
  "checks": [{"id": "build", "required": true, "state": "operator", "reason": "gradle is not installed"}], "uncovered": []}}`)
	wantFix(t, agent, "the tests can't run: gradle is missing.")

	// Not setup: a contract waiting for approval keeps its own action.
	docs := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "contracts.approved: docs/architecture.md is not approved",
			Data: map[string]any{"approve": []any{"docs/architecture.md"}}}
	})
	if m := w.mainOf(t, docs); m == nil || m.ID == mainFixSetup {
		t.Errorf("a run blocked on documents to approve: main %+v; want the review, never Fix setup", m)
	}
}

// #357: `setup --fix --for=<run>` of a run that isn't waiting for setup is
// refused, naming the command that shows its action, and changes nothing.
func TestSetupFixForARunNotWaitingForSetup(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	id := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "worktree.clean: the worktree has changes"}
	})
	d := w.call(t, "setup", "--fix", "--for="+id)
	if d.Error == nil || d.Error.Kind != KindInvalidInput || !strings.Contains(d.Error.Message, "not waiting for setup") || !strings.Contains(d.Error.Message, "prodcaptain status "+id) {
		t.Errorf("fix for a run blocked on another cause = %+v; want a refusal pointing to its status", d.Error)
	}
	if d := w.call(t, "setup", "--review", "--for="+id); d.Error == nil {
		t.Error("--for with --review was accepted; want it refused")
	}
}

// #357: when the resume of a fixed agent block fails (here the run never
// reached its agent step), the Setup fixed record is removed, so it can't be
// shown later to another step.
func TestSetupFixRemovesItsRecordWhenTheResumeFails(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	t.Setenv("PRODCAPTAIN_HOME", w.vars["PRODCAPTAIN_HOME"])
	writeSetupFile(t, w, `{"version": 1, "requirements": [], "diagnosis": {"at": "2026-12-30T00:00:00Z",
  "checks": [{"id": "build", "required": true, "state": "operator", "reason": "gradle is not installed"}], "uncovered": []}}`)
	agent := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "implement", Reason: "the tests can't run: gradle is missing",
			Data: map[string]any{"rerun": map[string]any{"agent": "implement", "reason": "the tests can't run: gradle is missing"}}}
	})
	d := w.call(t, "setup", "--fix", "--for="+agent)
	if d.Error != nil {
		t.Fatalf("fix = %+v", d.Error)
	}
	r := setupResult(t, d)
	if len(r.Continued) != 1 || !strings.Contains(r.Continued[0], "could not continue") || !strings.Contains(r.Continued[0], "prodcaptain resume "+agent) {
		t.Errorf("continued = %q; want the run said not to continue, with the command to resume it", r.Continued)
	}
	if _, err := os.Stat(filepath.Join(w.runDirOf(t, agent), handoff.FixedFile)); err == nil {
		t.Error("a Setup fixed record outlived the failed resume")
	}
}

// #357: a blocked run holds the claim but edits nothing, so it doesn't count
// as a run in progress: its own fix, and every other, goes on at once.
func TestBlockedRunIsNotInProgress(t *testing.T) {
	w := newApproveWorld(t, profile.LifecycleActive)
	id := w.parked(t, "develop-issue", func(string) *model.Park {
		return &model.Park{Kind: model.ParkBlocked, Step: "preflight", Reason: "tool.claude: missing", Data: map[string]any{"setup": true}}
	})
	gitDir, err := claim.GitDir(w.repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, id, claim.Self()); err != nil {
		t.Fatal(err)
	}
	run, err := checks.RunInProgress(w.vars["PRODCAPTAIN_HOME"], w.repo)
	if err != nil || run != "" {
		t.Errorf("run in progress with only a blocked run holding the claim = %q, %v; want none", run, err)
	}
}
