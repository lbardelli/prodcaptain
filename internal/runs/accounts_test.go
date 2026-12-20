package runs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/app"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// onTwoAccounts gives the project's Claude Code a second account, with its
// sign-in folder, and takes the pinned version as qualified for several, so
// a run may use both. It returns account 2's folder.
func (p *project) onTwoAccounts(t *testing.T) string {
	t.Helper()
	folder := accounts.Folder(p.home, accounts.Claude, 2)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	listed, _ := json.Marshal([]accounts.Account{{Provider: accounts.Claude, N: 2, Dir: folder, Billing: accounts.BillingSubscription, Order: 2}})
	write(t, profile.SettingsPath(p.home), `{"accounts": `+string(listed)+`}`, 0o600)
	p.env = append(p.env, multiAccountEnv+"=1")
	return folder
}

// J5.3, ADR-008: resume --account starts the incomplete agent step on that
// account of its provider, in a new session, and records the change in the
// run's pins. An account the run may not use, a step that is not an agent
// step, and --account with a change of provider are refused, and change
// nothing.
func TestResumeOnAccountRecorded(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "roles": {"reviewer": {"cli": "codex", "model": "gpt-5.2-codex"}, "challenger": {"cli": "claude", "model": "opus"}}`)
	folder := p.onTwoAccounts(t)
	write(t, filepath.Join(p.stub, "answer"), handoffJSON("blocked", "Could not read it."), 0o600)
	r := p.start(t, "run-skill", "skill=research-codebase", "class=read-only", "--wait")
	want(t, r, string(model.ParkBlocked), "read-only/handoff", "the inputs are missing")
	pins := p.ok(t, "status", r.ID).Result.Pins
	if got := pins.AccountOrder(accounts.Claude); len(got) != 2 || got[0].N != 1 || got[1].N != 2 {
		t.Fatalf("the run pinned claude's accounts %+v; want 1, then 2", got)
	}
	if got := p.recordedAccounts(t); len(got) != 1 || got[0] != "unset" {
		t.Fatalf("the drafter ran with CLAUDE_CONFIG_DIR %q; want it unset, on account 1", got)
	}

	before := state(t, r)
	for _, refused := range []struct {
		args []string
		says string
	}{
		{[]string{"--account", "2"}, "is not an agent step"},
		{[]string{"--from", "read-only/draft", "--account", "3"}, "may use no claude account 3"},
		{[]string{"--from", "read-only/draft", "--account", "two"}, "takes an account number"},
		{[]string{"--from", "read-only/draft", "--account", "2", "--role", "drafter", "--provider", "codex"}, "in a resume of its own"},
	} {
		e := p.prodcaptain(t, append([]string{"resume", r.ID}, refused.args...)...)
		if e.Error == nil || e.Error.Kind != app.KindInvalidInput || !strings.Contains(e.Error.Message, refused.says) {
			t.Errorf("resume %v = %+v; want an input error with %q", refused.args, e.Error, refused.says)
		}
	}
	if c := p.ok(t, "status", r.ID).Result.Pins.Changes; len(c) != 0 || state(t, r) != before {
		t.Fatalf("refused resumes recorded %+v, or changed the state", c)
	}

	// Account 2 is signed in with an API key while account 1 is on its
	// subscription: account 2's own sign-in check refuses the launch. Once
	// account 2 is back on its subscription, the resume launches on it.
	apiBilled := filepath.Join(folder, "api-billed")
	write(t, apiBilled, "", 0o600)
	refused := p.prodcaptain(t, "resume", r.ID, "--from", "read-only/draft", "--account", "2", "--wait")
	if refused.Error != nil {
		t.Fatalf("resume on an API-billed account 2 = %+v; want the run to fail at the billing check", refused.Error)
	}
	want(t, refused.Result.Info, runs.Failed, "read-only/draft", "authMethod api_key")
	if got := p.recordedAccounts(t); len(got) != 1 {
		t.Fatalf("the drafter ran with CLAUDE_CONFIG_DIR %q while account 2 is API-billed; want no launch", got)
	}
	if log := p.launches(t); !strings.HasPrefix(log[len(log)-1], "status claude\n") || entryAccount(log[len(log)-1]) != folder {
		t.Fatalf("the last entry is %q; want the refusing sign-in status check, on account 2's folder %s", log[len(log)-1], folder)
	}
	if err := os.Remove(apiBilled); err != nil {
		t.Fatal(err)
	}

	again := p.ok(t, "resume", r.ID, "--wait").Result.Info
	want(t, again, string(model.ParkBlocked), "read-only/handoff", "the inputs are missing")
	if got := p.recordedAccounts(t); len(got) != 2 || got[1] != folder {
		t.Fatalf("the drafter ran with CLAUDE_CONFIG_DIR %q; want account 2's folder %s the second time", got, folder)
	}
	pins = p.ok(t, "status", r.ID).Result.Pins
	if c := pins.Changes; len(c) != 1 || c[0].Key != "accounts.claude" || c[0].From != "1" || c[0].To != "2" || c[0].At.IsZero() ||
		!strings.Contains(c[0].Reason, "prodcaptain resume --account 2: read-only/draft runs on claude account 2") {
		t.Fatalf("changes = %+v; want accounts.claude 1 -> 2, by resume --account", c)
	}
	if pins.Effective().Roles["drafter"] != pins.Roles["drafter"] {
		t.Fatalf("the drafter's pin changed with its account: %+v", pins)
	}

	// Already on account 2: nothing more is recorded, and the provider's
	// next launch is on it too.
	p.ok(t, "resume", r.ID, "--from", "read-only/draft", "--account", "2", "--wait")
	if got := p.recordedAccounts(t); len(got) != 3 || got[2] != folder {
		t.Fatalf("the drafter ran with CLAUDE_CONFIG_DIR %q; want account 2's folder again", got)
	}
	if c := p.ok(t, "status", r.ID).Result.Pins.Changes; len(c) != 1 {
		t.Fatalf("changes = %+v; want the one change", c)
	}
	// P9: every launch came right after the billing check on its provider.
	p.wantBillingChecked(t)
}

// recordedAccounts is the CLAUDE_CONFIG_DIR of each stub claude launch, in
// order: "unset" for none.
func (p *project) recordedAccounts(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.stub, "accounts"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}
