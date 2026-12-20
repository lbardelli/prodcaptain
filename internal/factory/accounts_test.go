package factory_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// multiAccountEnv makes prodcaptain take Claude Code's pinned version as
// qualified for several accounts (ADR-008), as no pinned version is yet.
const multiAccountEnv = "PRODCAPTAIN_TEST_MULTI_ACCOUNT"

// recordAccount is stub work that appends the sign-in folder variables the
// agent got, "unset" for one it didn't, to $stub/accounts.
const recordAccount = `printf '%s %s\n' "${CLAUDE_CONFIG_DIR-unset}" "${CODEX_HOME-unset}" >> "$stub/accounts"
`

// home is the project's ProdCaptain home.
func (p project) home() string { return filepath.Join(filepath.Dir(p.worktree), "home") }

// withAccounts registers Claude Code accounts 2 and 3, with their sign-in
// folders, in the order given by first, and takes the pinned version as
// qualified for several. It returns the project, and each account's folder
// by number.
func (p project) withAccounts(t *testing.T, first int) (project, map[int]string) {
	t.Helper()
	folders := map[int]string{}
	listed := []accounts.Account{{Provider: accounts.Claude, N: 1, Billing: accounts.BillingSubscription, Order: 2}}
	for n := 2; n <= 3; n++ {
		folders[n] = accounts.Folder(p.home(), accounts.Claude, n)
		if err := os.MkdirAll(folders[n], 0o700); err != nil {
			t.Fatal(err)
		}
		listed = append(listed, accounts.Account{Provider: accounts.Claude, N: n, Dir: folders[n], Billing: accounts.BillingSubscription, Order: n + 1})
	}
	for i := range listed {
		if listed[i].N == first {
			listed[i].Order = 1
		}
	}
	data, err := json.Marshal(map[string]any{"accounts": listed})
	if err != nil {
		t.Fatal(err)
	}
	write(t, profile.SettingsPath(p.home()), string(data), 0o600)
	p.env = append(p.env, multiAccountEnv+"="+"1")
	return p, folders
}

// ADR-008: each step runs under its account. On account 1, the CLI's default
// sign-in, an agent gets neither sign-in folder variable; on account 2, a
// read-only and an edit step each get account 2's folder.
func TestStepRunsUnderItsAccount(t *testing.T) {
	t.Parallel()
	answer := `{"status":"done","reason":null,"summary":"Read the code.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}`
	for _, tc := range []struct {
		name    string
		account int
		class   string
	}{
		{"an edit step on account 1", 1, "edit"},
		{"a read-only step on account 1", 1, "read-only"},
		{"an edit step on account 2", 2, "edit"},
		{"a read-only step on account 2", 2, "read-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, readOnlyStub(recordAccount)+recordAccount+research)
			write(t, filepath.Join(p.stub, "answer"), answer, 0o600)
			p, folders := p.withAccounts(t, tc.account)
			r := p.run(t, "class="+tc.class, "--wait")
			want(t, r, runs.Completed, "", "", "")

			wantEnv := "unset unset\n"
			if tc.account > 1 {
				wantEnv = folders[tc.account] + " unset\n"
			}
			if got := p.recorded(t, "accounts"); got != wantEnv {
				t.Errorf("the %s agent got CLAUDE_CONFIG_DIR and CODEX_HOME %q; want %q", tc.class, got, wantEnv)
			}
			pins, err := profile.ReadPins(r.Dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := pins.Account(accounts.Claude).N; got != tc.account || len(pins.AccountOrder(accounts.Claude)) != 3 {
				t.Errorf("pins give claude account %d of %+v; want %d of three", got, pins.AccountOrder(accounts.Claude), tc.account)
			}
		})
	}
}

// ADR-008, J5.3, P9: an edit step whose account hits its usage limit runs
// again on the next account of its provider, in a new session, with the
// same model and effort: it continues from the partial edits, and is told
// so. The switch is recorded in pins.json and events.jsonl, and the account
// is marked exhausted until its reset in quota.json.
func TestEditStepContinuesAfterSwitch(t *testing.T) {
	t.Parallel()
	reset := time.Now().Add(24 * time.Hour).Unix()
	work := recordAccount + `printf '%s\n' "$@" | grep -A1 -x -e --model -e --effort -e --session-id -e --resume >> "$stub/args-$(wc -l < "$stub/accounts" | tr -d ' ')"
if [ -z "${CLAUDE_CONFIG_DIR+set}" ]; then
  mkdir -p docs/research
  echo '# Partial' > docs/research/topic.md
  echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":` + fmt.Sprint(reset) + `,"rateLimitType":"five_hour"}}'
  echo '{"type":"result","subtype":"error_during_execution","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","result":"limit"}'
  exit 1
fi
grep -qx '# Partial' docs/research/topic.md && echo yes > "$stub/continued"
printf '%s\n' "$@" | grep -q 'was interrupted when the account hit its usage limit' && echo yes > "$stub/noted"
echo '# Topic' >> docs/research/topic.md
` + done
	p := newProject(t, work)
	// P9 compares the model and effort of both launches: pin them, so a
	// launch without them can't pass as the same.
	profilePath := filepath.Join(p.home(), "projects", "demo.json")
	prof, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	const docs = `"context": {"docs": []},`
	write(t, profilePath, strings.Replace(string(prof), docs, docs+` "roles": {"implementer": {"model": "opus", "effort": "high"}},`, 1), 0o600)
	p, folders := p.withAccounts(t, 1)
	r := p.run(t, "--wait")
	want(t, r, runs.Completed, "", "", "")

	if got := p.recorded(t, "accounts"); got != "unset unset\n"+folders[2]+" unset\n" {
		t.Fatalf("the agent ran with %q; want account 1, then account 2", got)
	}
	if p.recorded(t, "continued") != "yes\n" || p.recorded(t, "noted") != "yes\n" {
		t.Errorf("on account 2 the step found the partial edits %q, and was told of them %q; want both", p.recorded(t, "continued"), p.recorded(t, "noted"))
	}
	if got, err := os.ReadFile(filepath.Join(p.worktree, "docs", "research", "topic.md")); err != nil || string(got) != "# Partial\n# Topic\n" {
		t.Errorf("topic.md = %q (%v); want the partial edit continued", got, err)
	}

	// The same model and effort, and a new session that continues none.
	first, second := p.recorded(t, "args-1"), p.recorded(t, "args-2")
	flag := func(args, name string) string {
		lines := strings.Split(args, "\n")
		for i, l := range lines {
			if l == name && i+1 < len(lines) {
				return lines[i+1]
			}
		}
		return ""
	}
	for name, pinned := range map[string]string{"--model": "opus", "--effort": "high"} {
		if flag(first, name) != pinned || flag(second, name) != pinned {
			t.Errorf("%s was %q on account 1 and %q on account 2; want the pinned %q on both", name, flag(first, name), flag(second, name), pinned)
		}
	}
	if s1, s2 := flag(first, "--session-id"), flag(second, "--session-id"); s1 == "" || s2 == "" || s1 == s2 || strings.Contains(second, "--resume") {
		t.Errorf("sessions %q then %q (resume in the second: %t); want a new session on account 2", s1, s2, strings.Contains(second, "--resume"))
	}

	pins, err := profile.ReadPins(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := pins.Changes; len(c) != 1 || c[0].Key != profile.AccountKey(accounts.Claude) || c[0].From != "1" || c[0].To != "2" ||
		!strings.Contains(c[0].Reason, "rate limit five_hour rejected") {
		t.Errorf("pins.json changes = %+v; want accounts.claude 1 -> 2, with the signal", c)
	}
	if eff := pins.Effective(); eff.Roles["implementer"] != pins.Roles["implementer"] {
		t.Errorf("the implementer's pin changed with the switch: %+v -> %+v", pins.Roles["implementer"], eff.Roles["implementer"])
	}

	var switched, calls []audit.Record
	data, err := os.ReadFile(filepath.Join(r.Dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		rec, err := audit.ParseRecord([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		switch rec.Type {
		case audit.EventAccountSwitched:
			switched = append(switched, rec)
		case audit.EventStepStart:
			if strings.Join(rec.Path, "/") == "edit/implement" {
				calls = append(calls, rec)
			}
		}
	}
	if len(switched) != 1 || switched[0].Data["provider"] != "claude" || switched[0].Data["from"] != float64(1) || switched[0].Data["to"] != float64(2) ||
		strings.Join(switched[0].Path, "/") != "edit/implement" || len(calls) != 2 {
		t.Errorf("account_switched events = %+v, starts of edit/implement %d; want one switch, claude 1 -> 2, on that node, between its two starts", switched, len(calls))
	}

	marks, err := accounts.ReadQuota(p.home())
	if err != nil {
		t.Fatal(err)
	}
	if len(marks) != 1 || marks[0].Provider != accounts.Claude || marks[0].N != 1 || marks[0].Until.Unix() != reset || !marks[0].ResetKnown {
		t.Errorf("quota.json = %+v; want claude account 1 exhausted until %d", marks, reset)
	}
}
