package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/profile"
)

// codexModelsList is the list `codex debug models` printed for a ChatGPT
// account with Codex 0.177.4, cut to its slugs and visibility: gpt-reserve is
// hidden, so a refusal doesn't offer it, though a role may name it.
const codexModelsList = `{"models":[{"slug":"gpt-6.3-astra","visibility":"list"},{"slug":"gpt-6.2-sol","visibility":"list"},{"slug":"gpt-reserve","visibility":"hide"},{"slug":"gpt-5.6-luna","visibility":"list"}]}`

// codexModelsStub writes into dir a codex that prints its pinned version, and
// answers debug models with out and exit, writing to calls each time it is
// asked its CODEX_HOME, then "key" when CODEX_API_KEY is set.
func codexModelsStub(t *testing.T, dir, out string, exit int) (calls string) {
	t.Helper()
	calls = filepath.Join(t.TempDir(), "calls")
	script := "#!/bin/sh\ncase \"$*\" in *\"debug models\"*) echo \"$CODEX_HOME ${CODEX_API_KEY:+key}\" >> '" + calls + "'; printf '%s\\n' '" + out + "'; exit " + strconv.Itoa(exit) + ";; esac\necho 'codex-cli " + PinnedCodexVersion + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return calls
}

// writeSettings writes ProdCaptain's settings file as doc, as a setting
// written before a check existed would be.
func writeSettings(t *testing.T, home, doc string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile.SettingsPath(home), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

// #93: each role's model is checked before a run starts and by doctor. A
// Codex role's model Codex doesn't offer the account is a problem naming the
// role, the model, where it comes from, the models offered and the command
// that changes it; following that command clears it. A list that can't be
// read is a warning that the model wasn't checked, and refuses nothing. A
// role with another provider's model is a problem, with the fix for the
// layer the model comes from.
func TestModelsCheck(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, e Env) Result {
		t.Helper()
		results, err := Default.Run(context.Background(), e, []string{ModelsCheck})
		if err != nil {
			t.Fatal(err)
		}
		return results[0]
	}

	t.Run("offered or not", func(t *testing.T) {
		t.Parallel()
		bin := t.TempDir()
		calls := codexModelsStub(t, bin, codexModelsList, 0)
		e := testEnv(t, bin)
		e.Environ = func() []string { return nil } // no CODEX_HOME of the machine's
		if r := check(t, e); r.Status != StatusSkipped {
			t.Errorf("no role sets a model: %+v; want skipped, reading no list", r)
		}
		if err := profile.Set(e.Home, "roles.reviewer.model", "gpt-5.6-terra"); err != nil {
			t.Fatal(err)
		}
		r := check(t, e)
		want := "your settings: roles.reviewer.model gpt-5.6-terra, from your settings, is not a model Codex offers codex account 1; it offers gpt-6.3-astra, gpt-6.2-sol, gpt-5.6-luna"
		if r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Message != want ||
			!strings.HasPrefix(r.Problems[0].Fix, "prodcaptain config set roles.reviewer.model <model>, with one of the models Codex offers") {
			t.Fatalf("a reviewer on gpt-5.6-terra: %+v; want one problem %q, fixed by config set", r, want)
		}
		if data, err := os.ReadFile(calls); err != nil || strings.TrimSpace(string(data)) != "" {
			t.Errorf("codex debug models ran with CODEX_HOME %q (%v); want account 1's default sign-in", data, err)
		}

		// The fix, followed: the role on an offered model, a hidden one too.
		for _, model := range []string{"gpt-6.2-sol", "gpt-reserve"} {
			if err := profile.Set(e.Home, "roles.reviewer.model", model); err != nil {
				t.Fatal(err)
			}
			if r := check(t, e); r.Status != StatusOK {
				t.Errorf("a reviewer on %s: %+v; want ok", model, r)
			}
		}
	})

	// R1-1: a run start checks the roles it pins, from the layer and the
	// settings its pins came from, not the profile and the settings as they
	// are on disk, nor another checkout's profile.
	t.Run("a run start checks the roles it pins", func(t *testing.T) {
		t.Parallel()
		bin := t.TempDir()
		codexModelsStub(t, bin, codexModelsList, 0)
		e := testEnv(t, bin)
		e.Environ = func() []string { return nil }
		// On disk, the reviewer runs an offered model.
		if err := profile.Set(e.Home, "roles.reviewer.model", "gpt-6.2-sol"); err != nil {
			t.Fatal(err)
		}
		e.Worktree = t.TempDir()
		e.Roles = &RunRoles{Project: "sample", Codex: accounts.Default(accounts.Codex),
			Layer: profile.Layer{Roles: map[string]profile.Role{"reviewer": {Model: "gpt-5.6-terra"}}}}
		r := check(t, e)
		want := "project sample: roles.reviewer.model gpt-5.6-terra, from the project, is not a model Codex offers codex account 1; it offers gpt-6.3-astra, gpt-6.2-sol, gpt-5.6-luna"
		if r.Status != StatusProblem || len(r.Problems) != 1 || r.Problems[0].Message != want ||
			!strings.HasPrefix(r.Problems[0].Fix, "prodcaptain profile set --profile sample roles.reviewer.model <model>") {
			t.Fatalf("the pinned reviewer on gpt-5.6-terra: %+v; want one problem %q", r, want)
		}
		// The pinned settings give the model: the one on disk isn't read.
		e.Roles = &RunRoles{Project: "sample", Codex: accounts.Default(accounts.Codex),
			Settings: profile.Layer{Roles: map[string]profile.Role{"reviewer": {Model: "gpt-5.6-terra"}}}}
		if r := check(t, e); r.Status != StatusProblem || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Message, "gpt-5.6-terra, from your settings") {
			t.Errorf("the pinned settings' reviewer on gpt-5.6-terra: %+v; want it refused", r)
		}
	})

	// R1-2: Codex lists the models as a run's launch runs it: with the
	// API-billing variables only when the project allows API billing,
	// whatever the account's label.
	t.Run("the launch's billing", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			allow   bool
			billing string
			want    string
		}{
			{"allowed, on a subscription account", true, accounts.BillingSubscription, "key"},
			{"not allowed, on an API account", false, accounts.BillingAPI, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				bin := t.TempDir()
				calls := codexModelsStub(t, bin, codexModelsList, 0)
				e := testEnv(t, bin)
				e.Environ = func() []string { return []string{"CODEX_API_KEY=sk-test"} }
				acct := accounts.Default(accounts.Codex)
				acct.Billing = tc.billing
				e.Roles = &RunRoles{Project: "sample", Codex: acct, AllowAPIBilling: tc.allow,
					Layer: profile.Layer{Roles: map[string]profile.Role{"reviewer": {Model: "gpt-6.2-sol"}}}}
				if r := check(t, e); r.Status != StatusOK {
					t.Fatalf("%+v; want ok", r)
				}
				if data, err := os.ReadFile(calls); err != nil || strings.TrimSpace(string(data)) != tc.want {
					t.Errorf("codex debug models ran with %q (%v); want %q", data, err, tc.want)
				}
			})
		}

		// Under doctor, each project's own billing.allow_api_billing.
		bin := t.TempDir()
		calls := codexModelsStub(t, bin, codexModelsList, 0)
		e := testEnv(t, bin)
		e.Environ = func() []string { return []string{"CODEX_API_KEY=sk-test"} }
		write(t, filepath.Join(e.Home, "projects"), map[string]string{"sample.json": `{"version": 1, "id": "sample", "worktree": "` + t.TempDir() + `", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
			"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}],
			"billing": {"allow_api_billing": true}, "roles": {"reviewer": {"model": "gpt-6.2-sol"}}, "doc_triage_max_items": 20}`})
		if r := check(t, e); r.Status != StatusOK {
			t.Fatalf("doctor: %+v; want ok", r)
		}
		if data, err := os.ReadFile(calls); err != nil || strings.TrimSpace(string(data)) != "key" {
			t.Errorf("doctor ran codex debug models with %q (%v); want the key the project allows", data, err)
		}
	})

	t.Run("a list that can't be read", func(t *testing.T) {
		t.Parallel()
		for name, stub := range map[string]func(bin string){
			"codex fails":   func(bin string) { codexModelsStub(t, bin, "error: not signed in", 1) },
			"no JSON":       func(bin string) { codexModelsStub(t, bin, "models: gpt-6.2-sol", 0) },
			"no codex":      func(string) {},
			"an empty list": func(bin string) { codexModelsStub(t, bin, `{"models":[]}`, 0) },
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				bin := t.TempDir()
				stub(bin)
				e := testEnv(t, bin)
				if err := profile.Set(e.Home, "roles.reviewer.model", "gpt-5.6-terra"); err != nil {
					t.Fatal(err)
				}
				r := check(t, e)
				if r.Status != StatusWarning || len(r.Problems) != 1 ||
					!strings.HasPrefix(r.Problems[0].Message, "your settings: roles.reviewer.model gpt-5.6-terra, from your settings, wasn't checked: the models Codex offers codex account 1 couldn't be read: ") {
					t.Errorf("%s: %+v; want a warning that the model wasn't checked", name, r)
				}
			})
		}
	})

	t.Run("another provider's model", func(t *testing.T) {
		t.Parallel()
		bin := t.TempDir()
		codexModelsStub(t, bin, codexModelsList, 0)
		e := testEnv(t, bin)
		worktree := t.TempDir()
		write(t, filepath.Join(e.Home, "projects"), map[string]string{"sample.json": `{"version": 1, "id": "sample", "worktree": "` + worktree + `", "lifecycle": "inception", "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]},
			"checks": [{"id": "test", "command": "make test", "required": true, "timeout_s": 60, "not_applicable_reason": null}],
			"roles": {"reviewer": {"cli": "claude"}, "verifier": {"cli": "codex", "model": "claude-opus-5-5"}}, "doc_triage_max_items": 20}`})
		// Written before config set refused it: a Claude reviewer then runs a
		// GPT model from the settings.
		writeSettings(t, e.Home, `{"roles": {"reviewer": {"model": "gpt-5.6-terra"}}}`)
		for _, env := range []Env{e, func() Env { w := e; w.Worktree = worktree; return w }()} {
			r := check(t, env)
			if r.Status != StatusProblem || len(r.Problems) != 2 {
				t.Fatalf("worktree %q: %+v; want two problems", env.Worktree, r)
			}
			reviewer, verifier := r.Problems[0], r.Problems[1]
			if reviewer.Message != "project sample: roles.reviewer runs claude, as the project sets it, but its model gpt-5.6-terra, from your settings, is a codex model" ||
				!strings.HasPrefix(reviewer.Fix, "prodcaptain config set roles.reviewer.model <model>, with a claude model or an empty value for claude's default") {
				t.Errorf("the reviewer: %+v", reviewer)
			}
			if verifier.Message != "project sample: roles.verifier runs codex, as the project sets it, but its model claude-opus-5-5, from the project, is a claude model" ||
				!strings.HasPrefix(verifier.Fix, "prodcaptain profile set --profile sample roles.verifier.model <model>, with a codex model") {
				t.Errorf("the verifier: %+v", verifier)
			}
		}
	})
}
