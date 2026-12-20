package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/rogpeppe/go-internal/lockedfile"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
)

// QuotaFile is quota.json in ProdCaptain's folder home: each account exhausted
// until its reset, shared by every run (ADR-008).
func QuotaFile(home string) string { return filepath.Join(absPath(home), "state", "quota.json") }

// UnknownReset is how long an account whose CLI reported no reset time
// counts as exhausted. It is then tried again: a limit that still holds
// reports itself again, and marks the account again.
const UnknownReset = time.Hour

// Exhausted is an account that hit its usage limit, as quota.json records it.
type Exhausted struct {
	Provider string    `json:"provider"`
	N        int       `json:"n"`
	Until    time.Time `json:"until"`
	// ResetKnown is whether the CLI reported Until; when it didn't, Until is
	// UnknownReset after the limit was hit.
	ResetKnown bool `json:"reset_known"`
}

// quotaDoc is quota.json.
type quotaDoc struct {
	Accounts []Exhausted `json:"accounts"`
}

// Limit is a usage limit an agent stopped on, as its CLI reported it.
type Limit struct {
	// Structured is a limit the CLI reported in a structured field, or the
	// account confirmed. Only such a limit marks an account or switches; a
	// text-only one stops the run (ADR-008, P18).
	Structured bool
	// ResetsAt is when the limit resets; zero when the CLI didn't say.
	ResetsAt time.Time
	// Evidence names the signal.
	Evidence string
}

// Switch is the outcome of a usage limit on an account of a run.
type Switch struct {
	Provider string
	// From is the account that hit the limit; To the account the run goes on
	// with, 0 when none is left.
	From, To int
	// ResetsAt, when no account is left, is the earliest known reset of the
	// accounts the run may use; zero when none is known.
	ResetsAt time.Time
	// Reason says what happened, as pins.json and events.jsonl record it.
	Reason string
}

// SwitchAccount handles a usage limit that account from of provider hit in
// the run in runDir (ADR-008). A text-only limit changes nothing. A
// structured one:
//
//   - marks the account exhausted until its reset, in quota.json under its
//     flock, so every run sees it;
//   - picks the next account of the same provider in the run's pinned order
//     that is not exhausted, skipping an API-billed one unless
//     allowAPIBilling;
//   - records the switch in the run's pins.json, as a change of
//     accounts.<provider>. The roles' providers, models and efforts are not
//     touched.
//
// With no account left, it switches nothing, and names the earliest known
// reset of the accounts the run may use.
func SwitchAccount(home string, getenv func(string) string, runDir, provider string, from int, limit Limit, allowAPIBilling bool, now time.Time) (Switch, error) {
	sw := Switch{Provider: provider, From: from}
	if !limit.Structured {
		sw.Reason = fmt.Sprintf("%s account %d reported a usage limit its CLI could not confirm: no account switch", provider, from)
		return sw, nil
	}
	pins, err := profile.ReadPins(runDir)
	if err != nil {
		return sw, err
	}
	order := pins.AccountOrder(provider)
	// A reset that has already passed when the limit is handled tells
	// nothing: the limit still held, so it counts as one with no reset time.
	mark := Exhausted{Provider: provider, N: from, Until: limit.ResetsAt.UTC(), ResetKnown: limit.ResetsAt.After(now)}
	if !mark.ResetKnown {
		mark.Until = now.Add(UnknownReset).UTC()
	}
	var exhausted []Exhausted
	err = updateQuota(home, getenv, func(doc *quotaDoc) {
		doc.Accounts = slices.DeleteFunc(doc.Accounts, func(e Exhausted) bool { return !e.Until.After(now) })
		i := slices.IndexFunc(doc.Accounts, func(e Exhausted) bool { return e.Provider == provider && e.N == from })
		switch {
		case i < 0:
			doc.Accounts = append(doc.Accounts, mark)
		case doc.Accounts[i].ResetKnown && !mark.ResetKnown:
			// A limit with no reset time doesn't shorten a reset the CLI
			// reported for the account, maybe in another run.
			mark = doc.Accounts[i]
		default:
			doc.Accounts[i] = mark
		}
		exhausted = slices.Clone(doc.Accounts)
	})
	if err != nil {
		return sw, err
	}
	usable := func(a profile.AccountPin) bool { return a.Billing != BillingAPI || allowAPIBilling }
	until := func(a profile.AccountPin) (Exhausted, bool) {
		i := slices.IndexFunc(exhausted, func(e Exhausted) bool { return e.Provider == provider && e.N == a.N })
		if i < 0 {
			return Exhausted{}, false
		}
		return exhausted[i], true
	}
	start := slices.IndexFunc(order, func(a profile.AccountPin) bool { return a.N == from })
	for i := 1; i <= len(order); i++ {
		next := order[(start+i+len(order))%len(order)]
		if _, out := until(next); next.N == from || out || !usable(next) {
			continue
		}
		sw.To = next.N
		sw.Reason = fmt.Sprintf("%s account %d hit its usage limit (%s), %s: the step runs again on account %d, with the same model and effort",
			provider, from, limit.Evidence, resetText(mark), next.N)
		err := profile.AppendPinChange(runDir, profile.PinChange{Key: profile.AccountKey(provider), To: strconv.Itoa(next.N), Reason: sw.Reason})
		if err != nil {
			return Switch{Provider: provider, From: from}, err
		}
		return sw, nil
	}
	for _, a := range order {
		if e, out := until(a); out && e.ResetKnown && usable(a) && (sw.ResetsAt.IsZero() || e.Until.Before(sw.ResetsAt)) {
			sw.ResetsAt = e.Until
		}
	}
	sw.Reason = fmt.Sprintf("%s account %d hit its usage limit (%s), %s, and no other %s account the run may use is left", provider, from, limit.Evidence, resetText(mark), provider)
	return sw, nil
}

func resetText(e Exhausted) string {
	if e.ResetKnown {
		return "which resets at " + e.Until.Format(time.RFC3339)
	}
	return "with no reset time, so it is tried again after " + e.Until.Format(time.RFC3339)
}

// ReadQuota is every account quota.json marks exhausted, expired marks
// included; none when there is no file.
func ReadQuota(home string) ([]Exhausted, error) {
	data, err := os.ReadFile(QuotaFile(home)) // #nosec G304 -- ProdCaptain's own state
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc quotaDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", QuotaFile(home), err)
	}
	return doc.Accounts, nil
}

// updateQuota changes quota.json under its flock, shared across runs: the
// read and the write are one step, so no run's mark is lost. The guard
// refuses first when quota.json, its lock or their folder is in a sign-in
// folder.
func updateQuota(home string, getenv func(string) string, change func(*quotaDoc)) error {
	path := QuotaFile(home)
	guard := NewGuard(home, getenv)
	for _, p := range []string{filepath.Dir(path), path, path + ".lock"} {
		if err := guard.CheckWrite(p); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	unlock, err := lockedfile.MutexAt(path + ".lock").Lock()
	if err != nil {
		return err
	}
	defer unlock()
	var doc quotaDoc
	data, err := os.ReadFile(path) // #nosec G304 -- ProdCaptain's own state
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	change(&doc)
	if doc.Accounts == nil {
		doc.Accounts = []Exhausted{}
	}
	data, err = json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return stateio.WriteFileDurable(path, append(data, '\n'))
}
