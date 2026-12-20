package accounts_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/profile"
)

var (
	now     = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	resetAt = now.Add(3 * time.Hour)
	limit   = accounts.Limit{Structured: true, ResetsAt: resetAt, Evidence: "claude: rate limit seven_day rejected"}
)

// newRun is a run folder whose pins give claude the accounts order, and
// codex its account 1.
func newRun(t *testing.T, order ...profile.AccountPin) string {
	t.Helper()
	dir := t.TempDir()
	pins := profile.NewPins(profile.Defaults(), []byte(`{"id": "p"}`))
	pins.Accounts = map[string][]profile.AccountPin{accounts.Claude: order, accounts.Codex: {{N: 1, Billing: accounts.BillingSubscription}}}
	if err := profile.WritePins(dir, pins); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sub(n int) profile.AccountPin {
	return profile.AccountPin{N: n, Billing: accounts.BillingSubscription}
}
func api(n int) profile.AccountPin { return profile.AccountPin{N: n, Billing: accounts.BillingAPI} }

func readPins(t *testing.T, dir string) profile.Pins {
	t.Helper()
	pins, err := profile.ReadPins(dir)
	if err != nil {
		t.Fatal(err)
	}
	return pins
}

func switchFrom(t *testing.T, m machine, run string, from int, l accounts.Limit, allowAPI bool) accounts.Switch {
	t.Helper()
	sw, err := accounts.SwitchAccount(m.prodcaptain, m.getenv, run, accounts.Claude, from, l, allowAPI, now)
	if err != nil {
		t.Fatal(err)
	}
	return sw
}

// P9: a quota switch moves the provider to its next account and changes
// nothing else: every role keeps its provider, model and effort, and the
// other provider keeps its account.
func TestSwitchKeepsModelAndEffort(t *testing.T) {
	m := newMachine(t)
	run := newRun(t, sub(1), sub(2), sub(3))
	before := readPins(t, run).Effective()

	sw := switchFrom(t, m, run, 1, limit, false)
	if sw.From != 1 || sw.To != 2 || !strings.Contains(sw.Reason, "same model and effort") {
		t.Fatalf("switch = %+v; want claude account 1 -> 2", sw)
	}
	after := readPins(t, run).Effective()
	if !maps.Equal(after.Roles, before.Roles) {
		t.Fatalf("roles after the switch = %v; want them as they were: %v", after.Roles, before.Roles)
	}
	if got := after.Account(accounts.Claude).N; got != 2 {
		t.Fatalf("claude runs on account %d after the switch, want 2", got)
	}
	if got := after.Account(accounts.Codex).N; got != 1 {
		t.Fatalf("codex runs on account %d after claude's switch, want 1", got)
	}
}

// P9: the switch is recorded: pins.json gets one change of accounts.claude,
// with the account it replaces, the time and why, and the pins the run
// started with stay as written; quota.json marks the account exhausted
// until its reset.
func TestSwitchRecorded(t *testing.T) {
	m := newMachine(t)
	run := newRun(t, sub(1), sub(2))
	first := readPins(t, run)

	sw := switchFrom(t, m, run, 1, limit, false)
	pins := readPins(t, run)
	if len(pins.Changes) != 1 {
		t.Fatalf("changes = %+v; want the switch", pins.Changes)
	}
	c := pins.Changes[0]
	if c.Key != profile.AccountKey(accounts.Claude) || c.From != "1" || c.To != "2" || c.At.IsZero() || c.Reason != sw.Reason ||
		!strings.Contains(c.Reason, limit.Evidence) || !strings.Contains(c.Reason, resetAt.Format(time.RFC3339)) {
		t.Fatalf("change = %+v; want accounts.claude 1 -> 2, with the signal and the reset", c)
	}
	if !maps.Equal(pins.Roles, first.Roles) || len(pins.Accounts[accounts.Claude]) != 2 {
		t.Fatalf("pins after the switch = %+v; want the first pins kept", pins)
	}
	marks, err := accounts.ReadQuota(m.prodcaptain)
	if err != nil {
		t.Fatal(err)
	}
	known := accounts.Exhausted{Provider: accounts.Claude, N: 1, Until: resetAt, ResetKnown: true}
	if len(marks) != 1 || marks[0] != known {
		t.Fatalf("quota.json = %+v; want claude account 1 exhausted until %s", marks, resetAt)
	}

	// Another run then hits a limit on account 1 with no reset time: the
	// known reset is kept, not shortened to UnknownReset, and it is the one
	// that run's switch names.
	other := newRun(t, sub(1), sub(2))
	sw = switchFrom(t, m, other, 1, accounts.Limit{Structured: true, Evidence: "limit"}, false)
	if sw.To != 2 || !strings.Contains(sw.Reason, "resets at "+resetAt.Format(time.RFC3339)) {
		t.Fatalf("switch after a limit with no reset = %+v; want account 2, naming account 1's known reset %s", sw, resetAt)
	}
	if marks, err = accounts.ReadQuota(m.prodcaptain); err != nil || len(marks) != 1 || marks[0] != known {
		t.Fatalf("quota.json after a limit with no reset = %+v (%v); want the known mark %+v kept", marks, err, known)
	}
}

// P18: no switch without a confirmed quota, and no switch with no account
// left. A text-only limit marks nothing and switches nothing. With every
// other account exhausted, the run stays on its account and parks: the
// switch names the earliest known reset of its accounts, and nothing is
// recorded in its pins.
func TestNoAccountLeftParks(t *testing.T) {
	m := newMachine(t)
	run := newRun(t, sub(1), sub(2), sub(3))

	textOnly := switchFrom(t, m, run, 1, accounts.Limit{Evidence: "claude: exit 1 with no result: You've hit your limit"}, false)
	if textOnly.To != 0 || !textOnly.ResetsAt.IsZero() {
		t.Fatalf("a text-only limit gave %+v; want no switch", textOnly)
	}
	if _, err := os.Stat(accounts.QuotaFile(m.prodcaptain)); !errors.Is(err, fs.ErrNotExist) || len(readPins(t, run).Changes) != 0 {
		t.Fatalf("a text-only limit marked an account (%v) or changed the pins %+v", err, readPins(t, run).Changes)
	}

	// Another run found account 2 exhausted until an hour from now, and
	// account 3 with no reset time.
	other := newRun(t, sub(2), sub(3), sub(1))
	earlier := now.Add(time.Hour)
	if sw := switchFrom(t, m, other, 2, accounts.Limit{Structured: true, ResetsAt: earlier, Evidence: "limit"}, false); sw.To != 3 {
		t.Fatalf("the other run's switch = %+v; want account 3", sw)
	}
	if sw := switchFrom(t, m, other, 3, accounts.Limit{Structured: true, Evidence: "limit"}, false); sw.To != 1 {
		t.Fatalf("the other run's second switch = %+v; want account 1", sw)
	}

	sw := switchFrom(t, m, run, 1, limit, false)
	if sw.To != 0 || !sw.ResetsAt.Equal(earlier) || !strings.Contains(sw.Reason, "no other claude account") {
		t.Fatalf("switch with none left = %+v; want none, resetting at %s, account 2's", sw, earlier)
	}
	if c := readPins(t, run).Changes; len(c) != 0 {
		t.Fatalf("a run with no account left recorded %+v", c)
	}

	// With only unknown resets left, none is named. (On this machine account
	// 1 keeps its known reset, so a machine of its own.)
	fresh := newMachine(t)
	unknown := accounts.Limit{Structured: true, Evidence: "limit"}
	if sw := switchFrom(t, fresh, newRun(t, sub(3), sub(1)), 3, unknown, false); sw.To != 1 {
		t.Fatalf("the first switch on a fresh machine = %+v; want account 1", sw)
	}
	lone := newRun(t, sub(1), sub(3))
	if sw := switchFrom(t, fresh, lone, 1, unknown, false); sw.To != 0 || !sw.ResetsAt.IsZero() {
		t.Fatalf("switch with only unknown resets = %+v; want none and no reset", sw)
	}

	// A reset already past when the limit is handled counts as none: the
	// mark holds UnknownReset from now, and the park names no reset.
	past := accounts.Limit{Structured: true, ResetsAt: now.Add(-time.Minute), Evidence: "limit"}
	late := newMachine(t)
	if sw := switchFrom(t, late, newRun(t, sub(1)), 1, past, false); sw.To != 0 || !sw.ResetsAt.IsZero() {
		t.Fatalf("switch on a reset already past = %+v; want none and no reset", sw)
	}
	want := accounts.Exhausted{Provider: accounts.Claude, N: 1, Until: now.Add(accounts.UnknownReset), ResetKnown: false}
	if marks, err := accounts.ReadQuota(late.prodcaptain); err != nil || len(marks) != 1 || marks[0] != want {
		t.Fatalf("quota.json after a reset already past = %+v (%v); want %+v", marks, err, want)
	}
}

// An API-billed account is used only when the profile allows API billing:
// without it the switch skips to the next subscription account.
func TestAPIBilledSkippedWithoutAllow(t *testing.T) {
	m := newMachine(t)
	if sw := switchFrom(t, m, newRun(t, sub(1), api(2), sub(3)), 1, limit, false); sw.To != 3 {
		t.Fatalf("switch without allow_api_billing = %+v; want account 3, past the API-billed 2", sw)
	}
	if sw := switchFrom(t, m, newRun(t, sub(1), api(2), sub(3)), 1, limit, true); sw.To != 2 {
		t.Fatalf("switch with allow_api_billing = %+v; want account 2", sw)
	}
	if sw := switchFrom(t, newMachine(t), newRun(t, sub(1), api(2)), 1, limit, false); sw.To != 0 {
		t.Fatalf("switch with only an API-billed account left = %+v; want none", sw)
	}
}

// quota.json is shared across runs under its flock: runs that mark accounts
// at once each keep their mark, a mark of an account no run touches is kept
// while it holds, and one that has expired is dropped.
func TestQuotaJSONSharedLock(t *testing.T) {
	m := newMachine(t)
	path := accounts.QuotaFile(m.prodcaptain)
	last := accounts.MaxPerProvider
	// The workers mark accounts 1 to last-1 only: codex's last account has
	// expired, and claude's holds for last hours.
	held := accounts.Exhausted{Provider: accounts.Claude, N: last, Until: now.Add(time.Duration(last) * time.Hour), ResetKnown: true}
	seed := `{"accounts": [{"provider": "codex", "n": ` + strconv.Itoa(last) + `, "until": "` + now.Add(-time.Minute).Format(time.RFC3339) + `", "reset_known": true},
  {"provider": "claude", "n": ` + strconv.Itoa(last) + `, "until": "` + held.Until.Format(time.RFC3339) + `", "reset_known": true}]}`
	write(t, path, seed)

	var wg sync.WaitGroup
	errs := make(chan error, 2*accounts.MaxPerProvider*5)
	for _, provider := range accounts.Providers {
		for n := 1; n < last; n++ {
			for range 5 {
				run := newRun(t, sub(1), sub(2), sub(3))
				wg.Go(func() {
					l := accounts.Limit{Structured: true, ResetsAt: now.Add(time.Duration(n) * time.Hour), Evidence: "limit"}
					_, err := accounts.SwitchAccount(m.prodcaptain, m.getenv, run, provider, n, l, false, now)
					errs <- err
				})
			}
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	marks, err := accounts.ReadQuota(m.prodcaptain)
	if err != nil {
		t.Fatal(err)
	}
	if len(marks) != 2*(last-1)+1 {
		t.Fatalf("quota.json = %+v; want each of the %d marked accounts once, and claude account %d's held mark", marks, 2*(last-1), last)
	}
	for _, e := range marks {
		if e.Provider == accounts.Codex && e.N == last {
			t.Errorf("quota.json kept %+v; want the expired mark dropped", e)
		}
		if !e.Until.Equal(now.Add(time.Duration(e.N)*time.Hour)) || !e.ResetKnown {
			t.Errorf("mark %+v; want until %d h from now", e, e.N)
		}
	}
	if !slices.Contains(marks, held) {
		t.Errorf("quota.json = %+v; want the held mark %+v kept", marks, held)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("the lock beside quota.json: %v", err)
	}
	var doc map[string]any
	if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &doc) != nil {
		t.Fatalf("quota.json is not one JSON document: %v", err)
	}
	if rel, err := filepath.Rel(m.prodcaptain, path); err != nil || rel != filepath.Join("state", "quota.json") {
		t.Fatalf("quota.json at %s; want <home>/state/quota.json", path)
	}
}
