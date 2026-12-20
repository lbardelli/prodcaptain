// Package accounts is the account registry (ADR-008): up to three sign-ins
// per provider, each a sign-in folder that only the provider's own CLI reads
// and writes, and the path guard that keeps ProdCaptain out of those folders
// except for the reads change E5 names. Tokens are never stored.
package accounts

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/profile"
)

// The providers an account can belong to.
const (
	Claude = "claude"
	Codex  = "codex"
)

// Providers are the providers, in the order accounts are listed.
var Providers = []string{Claude, Codex}

// MaxPerProvider is the most accounts one provider can have.
const MaxPerProvider = 3

// The billing of an account. An API-billed account is used only when the
// profile allows API billing.
const (
	BillingSubscription = "subscription"
	BillingAPI          = "api"
)

// Account is one sign-in of a provider, as config.json stores it. Account 1
// is the CLI's default sign-in and has no Dir; accounts 2 and 3 have
// <prodcaptain home>/accounts/<provider>/<n>/. Order is the order of use.
type Account struct {
	Provider string `json:"provider"`
	N        int    `json:"n"`
	Label    string `json:"label,omitempty"`
	Dir      string `json:"dir,omitempty"`
	Billing  string `json:"billing"`
	Order    int    `json:"order"`
}

// Variable is the variable that selects provider's sign-in folder.
func Variable(provider string) string {
	if provider == Codex {
		return "CODEX_HOME"
	}
	return "CLAUDE_CONFIG_DIR"
}

// Folder is the sign-in folder of account n (2 or 3) of provider, in
// ProdCaptain's folder home.
func Folder(home, provider string, n int) string {
	return filepath.Join(home, "accounts", provider, strconv.Itoa(n))
}

// Env is what the account adds to a child CLI's environment: nothing for
// account 1, whose CLI then uses its default sign-in, else the provider's
// variable set to the account's folder. Claude Code keys its saved sign-in by
// CLAUDE_CONFIG_DIR, so setting it to ~/.claude would select a different,
// signed-out one: account 1 never sets it.
func (a Account) Env() []string {
	if a.N == 1 || a.Dir == "" {
		return nil
	}
	return []string{Variable(a.Provider) + "=" + a.Dir}
}

// ChildEnv is env for a child CLI that runs on account a: without either
// sign-in folder variable, whatever env had, and with the account's own.
func ChildEnv(env []string, a Account) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == Variable(Claude) || name == Variable(Codex)
	})
	return append(out, a.Env()...)
}

// Default is account 1 of provider, as it is when config.json doesn't list
// it.
func Default(provider string) Account {
	return Account{Provider: provider, N: 1, Billing: BillingSubscription, Order: 1}
}

// Load is every account in ProdCaptain's folder home, by provider then order.
// Each provider has its account 1, listed or not.
func Load(home string) ([]Account, error) {
	home = absPath(home)
	raw, err := profile.SettingsValue(home, "accounts")
	if err != nil {
		return nil, err
	}
	var listed []Account
	if raw != nil {
		if err := json.Unmarshal(raw, &listed); err != nil {
			return nil, fmt.Errorf("accounts in %s: %w", profile.SettingsPath(home), err)
		}
	}
	return complete(home, listed)
}

// complete checks listed, adds each provider's account 1 when it is
// missing, and sorts.
func complete(home string, listed []Account) ([]Account, error) {
	all := slices.Clone(listed)
	for _, a := range listed {
		if a.N > 1 && filepath.Clean(a.Dir) != Folder(home, a.Provider, a.N) {
			return nil, fmt.Errorf("accounts in %s: %s account %d names the folder %s; its sign-in folder is %s", profile.SettingsPath(home), a.Provider, a.N, a.Dir, Folder(home, a.Provider, a.N))
		}
	}
	for _, p := range Providers {
		if !slices.ContainsFunc(all, func(a Account) bool { return a.Provider == p && a.N == 1 }) {
			all = append(all, Default(p))
		}
	}
	slices.SortStableFunc(all, func(a, b Account) int {
		return cmp.Or(cmp.Compare(slices.Index(Providers, a.Provider), slices.Index(Providers, b.Provider)), cmp.Compare(a.Order, b.Order), cmp.Compare(a.N, b.N))
	})
	return all, nil
}

// Of is provider's accounts in all, in order.
func Of(all []Account, provider string) []Account {
	var out []Account
	for _, a := range all {
		if a.Provider == provider {
			out = append(out, a)
		}
	}
	return out
}

// Find is account n of provider in all.
func Find(all []Account, provider string, n int) (Account, bool) {
	i := slices.IndexFunc(all, func(a Account) bool { return a.Provider == provider && a.N == n })
	if i < 0 {
		return Account{}, false
	}
	return all[i], true
}

// UnqualifiedError refuses a second or third account for a provider whose
// pinned CLI isn't qualified for several (multi_account false, P31).
type UnqualifiedError struct{ Provider string }

func (e *UnqualifiedError) Error() string {
	return fmt.Sprintf("%s stays at one account: its pinned CLI is not qualified for several (multi_account is false, ADR-008); it can have a second account once a pinned version passes the account spike", e.Provider)
}

// ErrFull is a provider that already has MaxPerProvider accounts.
var ErrFull = errors.New("already has three accounts, the most a provider can have")

// Add adds the next account of provider in ProdCaptain's folder home: the
// lowest free number from 2, last in the order. multiAccount reports
// whether a provider's pinned CLI is qualified for several accounts; when it
// isn't, Add refuses. The account's sign-in folder is created empty, or kept
// as it is when it is already there.
func Add(home string, getenv func(string) string, provider, label, billing string, multiAccount func(string) bool) (Account, error) {
	if !slices.Contains(Providers, provider) {
		return Account{}, fmt.Errorf("unknown provider %q: an account is claude or codex", provider)
	}
	if billing == "" {
		billing = BillingSubscription
	}
	if billing != BillingSubscription && billing != BillingAPI {
		return Account{}, fmt.Errorf("unknown billing %q: an account bills its subscription or the api", billing)
	}
	if !multiAccount(provider) {
		return Account{}, &UnqualifiedError{Provider: provider}
	}
	home = absPath(home)
	guard := NewGuard(home, getenv)
	var added Account
	err := update(home, guard, func(listed []Account) ([]Account, error) {
		all, err := complete(home, listed)
		if err != nil {
			return nil, err
		}
		mine := Of(all, provider)
		if len(mine) >= MaxPerProvider {
			return nil, fmt.Errorf("%s %w", provider, ErrFull)
		}
		n := 2
		for ; n <= MaxPerProvider; n++ {
			if _, taken := Find(mine, provider, n); !taken {
				break
			}
		}
		dir, err := guard.MakeAccountFolder(provider, n)
		if err != nil {
			return nil, err
		}
		added = Account{Provider: provider, N: n, Label: label, Dir: dir, Billing: billing, Order: mine[len(mine)-1].Order + 1}
		return append(listed, added), nil
	})
	return added, err
}

// Remove takes account n (2 or 3) of provider out of the registry, and
// renumbers the order of the provider's other accounts. Its sign-in folder
// stays as it is: ProdCaptain never deletes inside a sign-in folder, so the
// operator removes it, and the sign-in in it, with the CLI or by hand.
func Remove(home string, getenv func(string) string, provider string, n int) (Account, error) {
	if n == 1 {
		return Account{}, fmt.Errorf("%s account 1 is the CLI's default sign-in and can't be removed; sign out with the CLI instead", provider)
	}
	home = absPath(home)
	var removed Account
	err := update(home, NewGuard(home, getenv), func(listed []Account) ([]Account, error) {
		i := slices.IndexFunc(listed, func(a Account) bool { return a.Provider == provider && a.N == n })
		if i < 0 {
			return nil, fmt.Errorf("%s has no account %d", provider, n)
		}
		removed = listed[i]
		listed = slices.Delete(listed, i, i+1)
		all, err := complete(home, listed)
		if err != nil {
			return nil, err
		}
		order := map[int]int{}
		for i, a := range Of(all, provider) {
			order[a.N] = i + 1
		}
		for i, a := range listed {
			if a.Provider == provider {
				listed[i].Order = order[a.N]
			}
		}
		return listed, nil
	})
	return removed, err
}

// SetOrder sets the order in which runs use provider's accounts: order names
// each of its accounts once, first to last. Account 1 is listed in config.json
// when it no longer comes first. It returns provider's accounts in their new
// order.
func SetOrder(home string, getenv func(string) string, provider string, order []int) ([]Account, error) {
	if !slices.Contains(Providers, provider) {
		return nil, fmt.Errorf("unknown provider %q: an account is claude or codex", provider)
	}
	home = absPath(home)
	var mine []Account
	err := update(home, NewGuard(home, getenv), func(listed []Account) ([]Account, error) {
		all, err := complete(home, listed)
		if err != nil {
			return nil, err
		}
		mine = Of(all, provider)
		have := make([]int, len(mine))
		for i, a := range mine {
			have[i] = a.N
		}
		if !slices.Equal(slices.Sorted(slices.Values(order)), slices.Sorted(slices.Values(have))) {
			return nil, fmt.Errorf("%s has the accounts %s: name each of them once, in the order to use them, not %s", provider, numbers(have), numbers(order))
		}
		for i := range mine {
			mine[i].Order = slices.Index(order, mine[i].N) + 1
		}
		slices.SortFunc(mine, func(a, b Account) int { return cmp.Compare(a.Order, b.Order) })
		out := slices.DeleteFunc(slices.Clone(listed), func(a Account) bool { return a.Provider == provider })
		for _, a := range mine {
			// Account 1 first needs no entry: that is its default.
			if a.N == 1 && a.Order == 1 && !slices.ContainsFunc(listed, func(l Account) bool { return l.Provider == provider && l.N == 1 }) {
				continue
			}
			out = append(out, a)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return mine, nil
}

// numbers is ns, comma-separated.
func numbers(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

// update changes the listed accounts in config.json, under its lock. The
// guard refuses first when config.json, its lock or their folder is in a
// sign-in folder, so a refused change creates nothing there.
func update(home string, guard *Guard, change func([]Account) ([]Account, error)) error {
	settings := profile.SettingsPath(home)
	for _, path := range []string{filepath.Dir(settings), settings, settings + ".lock"} {
		if err := guard.CheckWrite(path); err != nil {
			return err
		}
	}
	return profile.UpdateSettings(home, func(doc map[string]json.RawMessage) error {
		var listed []Account
		if raw, ok := doc["accounts"]; ok {
			if err := json.Unmarshal(raw, &listed); err != nil {
				return err
			}
		}
		listed, err := change(listed)
		if err != nil {
			return err
		}
		if len(listed) == 0 {
			delete(doc, "accounts")
			return nil
		}
		data, err := json.Marshal(listed)
		if err != nil {
			return err
		}
		doc["accounts"] = data
		return nil
	})
}
